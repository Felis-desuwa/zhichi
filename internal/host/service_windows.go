//go:build windows

package host

import (
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// 系统服务模式：
//
//	服务进程（会话 0，LocalSystem）只做两件事：在当前控制台会话里以 SYSTEM 身份拉起
//	「zhichi-host -agent」并看护它（崩溃重启、切换用户时换会话），以及代发 Ctrl+Alt+Del。
//	agent 就是平常的被控端，只是有 SYSTEM 权限，能采集和操作锁屏、登录界面、UAC 弹窗。

const ServiceName = "ZhichiHost"

// IsAdmin 判断当前进程是否已提升为管理员。
func IsAdmin() bool { return windows.GetCurrentProcessToken().IsElevated() }

// RunElevated 用 UAC 提权重新运行自己（带上 args），等它结束并返回退出码。
func RunElevated(args []string) (int, error) {
	exe, err := os.Executable()
	if err != nil {
		return -1, err
	}
	type shellExecuteInfo struct {
		Size       uint32
		Mask       uint32
		Hwnd       uintptr
		Verb       *uint16
		File       *uint16
		Parameters *uint16
		Directory  *uint16
		Show       int32
		InstApp    uintptr
		IDList     uintptr
		Class      *uint16
		KeyClass   uintptr
		HotKey     uint32
		Icon       uintptr
		Process    windows.Handle
	}
	verb, _ := windows.UTF16PtrFromString("runas")
	file, _ := windows.UTF16PtrFromString(exe)
	params, _ := windows.UTF16PtrFromString(windows.ComposeCommandLine(args))
	wd, _ := os.Getwd()
	dir, _ := windows.UTF16PtrFromString(wd)
	info := shellExecuteInfo{Mask: 0x40 /* SEE_MASK_NOCLOSEPROCESS */, Verb: verb, File: file, Parameters: params, Directory: dir, Show: 0}
	info.Size = uint32(unsafe.Sizeof(info))
	r, _, e := windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW").Call(uintptr(unsafe.Pointer(&info)))
	if r == 0 {
		return -1, fmt.Errorf("没有获得管理员权限：%v", e)
	}
	defer windows.CloseHandle(info.Process)
	windows.WaitForSingleObject(info.Process, windows.INFINITE)
	var code uint32
	windows.GetExitCodeProcess(info.Process, &code)
	return int(code), nil
}

// Install 把被控端注册成开机自启的系统服务（需要管理员）。cfgPath 必须是绝对路径。
func Install(cfgPath string) error {
	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		return err
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	// 服务以 SYSTEM 运行，看不到用户 PATH 里的 ffmpeg，这里换成绝对路径写回配置
	if !filepath.IsAbs(cfg.FFmpeg) {
		p, err := exec.LookPath(cfg.FFmpeg)
		if err != nil {
			return fmt.Errorf("找不到 ffmpeg：%v", err)
		}
		if p, err = filepath.Abs(p); err == nil {
			cfg.FFmpeg = p
			if err := cfg.Save(cfgPath); err != nil {
				return err
			}
		}
	}
	// 允许服务调用 SendSAS 发送 Ctrl+Alt+Del
	k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System`, registry.SET_VALUE)
	if err == nil {
		k.SetDWordValue("SoftwareSASGeneration", 1)
		k.Close()
	}

	exe, err := os.Executable()
	if err != nil {
		return err
	}
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	if s, err := m.OpenService(ServiceName); err == nil {
		s.Control(svc.Stop)
		waitStopped(s)
		s.Delete()
		s.Close()
		time.Sleep(time.Second)
	}
	s, err := m.CreateService(ServiceName, exe, mgr.Config{
		DisplayName:  "咫尺远程被控端",
		Description:  "让手机远程控制这台电脑，包括锁屏和登录界面。配置文件：" + cfgPath,
		StartType:    mgr.StartAutomatic,
		ErrorControl: mgr.ErrorNormal,
	}, "-service", "-config", cfgPath)
	if err != nil {
		return err
	}
	defer s.Close()
	s.SetRecoveryActions([]mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: 5 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 10 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 30 * time.Second},
	}, 3600)
	return s.Start()
}

// Uninstall 停止并删除系统服务（需要管理员）。
func Uninstall() error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(ServiceName)
	if err != nil {
		return errors.New("系统服务没有安装")
	}
	defer s.Close()
	s.Control(svc.Stop)
	waitStopped(s)
	return s.Delete()
}

func waitStopped(s *mgr.Service) {
	for i := 0; i < 20; i++ {
		st, err := s.Query()
		if err != nil || st.State == svc.Stopped {
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// ServiceStatus 返回服务状态的中文描述（普通用户也能查）。
func ServiceStatus() string {
	h, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return "无法查询"
	}
	defer windows.CloseServiceHandle(h)
	name, _ := windows.UTF16PtrFromString(ServiceName)
	sh, err := windows.OpenService(h, name, windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return "未安装"
	}
	defer windows.CloseServiceHandle(sh)
	var st windows.SERVICE_STATUS
	if err := windows.QueryServiceStatus(sh, &st); err != nil {
		return "无法查询"
	}
	switch st.CurrentState {
	case windows.SERVICE_RUNNING:
		return "运行中"
	case windows.SERVICE_STOPPED:
		return "已停止"
	}
	return "启动或停止中"
}

// RunService 由服务控制管理器调用（-service）。
func RunService(cfgPath string) error {
	return svc.Run(ServiceName, &service{cfgPath: cfgPath})
}

type service struct{ cfgPath string }

func (sv *service) Execute(_ []string, req <-chan svc.ChangeRequest, st chan<- svc.Status) (bool, uint32) {
	st <- svc.Status{State: svc.StartPending}
	stop := make(chan struct{})
	poke := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() { sv.supervise(stop, poke); close(done) }()
	go serveSAS(stop)
	st <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown | svc.AcceptSessionChange}
	for c := range req {
		switch c.Cmd {
		case svc.Interrogate:
			st <- c.CurrentStatus
		case svc.SessionChange:
			select {
			case poke <- struct{}{}:
			default:
			}
		case svc.Stop, svc.Shutdown:
			st <- svc.Status{State: svc.StopPending}
			close(stop)
			<-done
			return false, 0
		}
	}
	return false, 0
}

// supervise 保证当前控制台会话里始终有一个 agent 在跑。
func (sv *service) supervise(stop <-chan struct{}, poke <-chan struct{}) {
	var cur windows.Handle
	var curSession uint32 = 0xFFFFFFFF
	kill := func() {
		if cur != 0 {
			windows.TerminateProcess(cur, 0)
			windows.WaitForSingleObject(cur, 3000)
			windows.CloseHandle(cur)
			cur = 0
		}
	}
	defer kill()
	backoff := time.Second
	for {
		sid := windows.WTSGetActiveConsoleSessionId()
		if cur != 0 {
			if ev, _ := windows.WaitForSingleObject(cur, 0); ev == windows.WAIT_OBJECT_0 {
				windows.CloseHandle(cur)
				cur = 0 // agent 退出了，下面重启
			} else if sid != curSession {
				kill() // 换了控制台会话（切换用户、注销）
			}
		}
		if cur == 0 && sid != 0xFFFFFFFF {
			h, err := launchAgent(sid, sv.cfgPath)
			if err != nil {
				log.Printf("启动 agent 失败: %v", err)
				backoff = min(backoff*2, 30*time.Second)
			} else {
				cur, curSession, backoff = h, sid, time.Second
			}
		}
		wait := 2 * time.Second
		if cur == 0 {
			wait = backoff
		}
		select {
		case <-stop:
			return
		case <-poke:
		case <-time.After(wait):
		}
	}
}

// launchAgent 用服务自己的 SYSTEM 令牌、改成目标会话号后启动 agent。
func launchAgent(session uint32, cfgPath string) (windows.Handle, error) {
	var self windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ALL_ACCESS, &self); err != nil {
		return 0, err
	}
	defer self.Close()
	var tok windows.Token
	if err := windows.DuplicateTokenEx(self, windows.MAXIMUM_ALLOWED, nil, windows.SecurityImpersonation, windows.TokenPrimary, &tok); err != nil {
		return 0, err
	}
	defer tok.Close()
	if err := windows.SetTokenInformation(tok, windows.TokenSessionId, (*byte)(unsafe.Pointer(&session)), 4); err != nil {
		return 0, err
	}
	exe, err := os.Executable()
	if err != nil {
		return 0, err
	}
	cmd, _ := windows.UTF16PtrFromString(windows.ComposeCommandLine([]string{exe, "-agent", "-config", cfgPath}))
	desk, _ := windows.UTF16PtrFromString(`winsta0\default`)
	si := windows.StartupInfo{Cb: uint32(unsafe.Sizeof(windows.StartupInfo{})), Desktop: desk, Flags: windows.STARTF_USESHOWWINDOW, ShowWindow: windows.SW_HIDE}
	var pi windows.ProcessInformation
	dir, _ := windows.UTF16PtrFromString(filepath.Dir(exe))
	if err := windows.CreateProcessAsUser(tok, nil, cmd, nil, nil, false, windows.CREATE_NO_WINDOW|windows.CREATE_UNICODE_ENVIRONMENT, nil, dir, &si, &pi); err != nil {
		return 0, err
	}
	windows.CloseHandle(pi.Thread)
	log.Printf("agent 已在会话 %d 启动（pid %d）", session, pi.ProcessId)
	return pi.Process, nil
}

// SingleInstance 防止系统服务的 agent 和手动运行的被控端同时在线（同一设备 ID 会互相踢下线）。
// 返回 false 表示已经有一个在运行。
func SingleInstance() (release func(), ok bool) {
	name, _ := windows.UTF16PtrFromString(`Global\ZhichiHostRunning`)
	h, err := windows.CreateMutex(nil, false, name)
	if err != nil {
		if h != 0 {
			windows.CloseHandle(h)
		}
		return nil, false // ERROR_ALREADY_EXISTS 或者是服务创建的、我们没权限打开
	}
	return func() { windows.CloseHandle(h) }, true
}

// LogFile 把日志写到配置文件旁边（agent 和服务没有控制台）。超过 4 MB 时从头写。
func LogFile(cfgPath, name string) *os.File {
	p := filepath.Join(filepath.Dir(cfgPath), name)
	if st, err := os.Stat(p); err == nil && st.Size() > 4<<20 {
		os.Remove(p)
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil
	}
	fmt.Fprintf(f, "\n==== %s %s ====\n", time.Now().Format("2006-01-02 15:04:05"), strings.Join(os.Args[1:], " "))
	return f
}
