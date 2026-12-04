//go:build windows

package host

import (
	"errors"
	"io"
	"os/exec"
	"strconv"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 桌面切换：Windows 的锁屏、登录界面和 UAC 弹窗在单独的「Winlogon」安全桌面上，
// 只有 SYSTEM 身份的进程、而且线程挂在这个桌面上才能采集画面和注入键鼠。
// 以系统服务运行时（agent 模式），桌面一变就把采集进程重启到新桌面、把注入线程切过去。

var (
	procOpenInputDesktop            = user32.NewProc("OpenInputDesktop")
	procCloseDesktop                = user32.NewProc("CloseDesktop")
	procGetUserObjectInformationW   = user32.NewProc("GetUserObjectInformationW")
	procSetThreadDesktop            = user32.NewProc("SetThreadDesktop")
	wtsapi32                        = windows.NewLazySystemDLL("wtsapi32.dll")
	procWTSQuerySessionInformationW = wtsapi32.NewProc("WTSQuerySessionInformationW")
	procWTSFreeMemory               = wtsapi32.NewProc("WTSFreeMemory")
)

const (
	genericAll         = 0x10000000
	desktopReadObjects = 0x0001
	uoiName            = 2
)

func desktopName(h uintptr) string {
	var buf [128]uint16
	var need uint32
	r, _, _ := procGetUserObjectInformationW.Call(h, uoiName, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)*2), uintptr(unsafe.Pointer(&need)))
	if r == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:])
}

// InputDesktop 返回当前接收键鼠的桌面：Default（正常桌面）、Winlogon（锁屏 / 登录 / UAC）、Screen-saver。
// 普通用户进程打不开安全桌面，打不开时按 Winlogon 算。
func InputDesktop() string {
	h, _, _ := procOpenInputDesktop.Call(0, 0, desktopReadObjects)
	if h == 0 {
		return "Winlogon"
	}
	defer procCloseDesktop.Call(h)
	if n := desktopName(h); n != "" {
		return n
	}
	return "Default"
}

// SessionLocked 判断控制台会话是否处于锁定状态。Win10/11 的锁屏封面（LockApp）显示在普通桌面上，
// 只看输入桌面的名字判断不出来，要问终端服务。
func SessionLocked() bool {
	var buf *byte
	var n uint32
	sid := windows.WTSGetActiveConsoleSessionId()
	r, _, _ := procWTSQuerySessionInformationW.Call(0, uintptr(sid), 25 /* WTSSessionInfoEx */, uintptr(unsafe.Pointer(&buf)), uintptr(unsafe.Pointer(&n)))
	if r == 0 || buf == nil {
		return false
	}
	defer procWTSFreeMemory.Call(uintptr(unsafe.Pointer(buf)))
	if n < 20 {
		return false
	}
	// WTSINFOEXW：Level(4) + 对齐(4) + WTSINFOEX_LEVEL1_W{SessionId(4), SessionState(4), SessionFlags(4)…}
	flags := *(*int32)(unsafe.Add(unsafe.Pointer(buf), 16))
	return flags == 0 // WTS_SESSIONSTATE_LOCK
}

// attachInputDesktop 把当前线程挂到输入桌面上。调用方必须 LockOSThread，且线程上没有窗口。
// 返回新桌面句柄（调用方在下次切换后关闭旧的）。
func attachInputDesktop() (uintptr, error) {
	h, _, err := procOpenInputDesktop.Call(0, 0, genericAll)
	if h == 0 {
		return 0, err
	}
	if r, _, err := procSetThreadDesktop.Call(h); r == 0 {
		procCloseDesktop.Call(h)
		return 0, err
	}
	return h, nil
}

func closeDesktop(h uintptr) {
	if h != 0 {
		procCloseDesktop.Call(h)
	}
}

// deskProc 是在指定桌面上启动的子进程（os/exec 不能指定 STARTUPINFO.lpDesktop）。
type deskProc struct {
	h    windows.Handle
	once sync.Once
}

// startOnDesktop 在 winsta0\<desktop> 上启动 exe，stdout 和 stderr 都写进 out。
func startOnDesktop(exe string, args []string, desktop string, out io.Writer) (proc, error) {
	if p, err := exec.LookPath(exe); err == nil { // CreateProcess 的程序名不会去 PATH 里找
		exe = p
	}
	var r, w windows.Handle
	sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), InheritHandle: 1}
	if err := windows.CreatePipe(&r, &w, &sa, 0); err != nil {
		return nil, err
	}
	windows.SetHandleInformation(r, windows.HANDLE_FLAG_INHERIT, 0)
	defer windows.CloseHandle(w)

	desk, _ := windows.UTF16PtrFromString(`winsta0\` + desktop)
	si := windows.StartupInfo{
		Cb:         uint32(unsafe.Sizeof(windows.StartupInfo{})),
		Desktop:    desk,
		Flags:      windows.STARTF_USESTDHANDLES | windows.STARTF_USESHOWWINDOW,
		ShowWindow: windows.SW_HIDE,
		StdOutput:  w,
		StdErr:     w,
	}
	cmd, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{exe}, args...)))
	if err != nil {
		windows.CloseHandle(r)
		return nil, err
	}
	app, _ := windows.UTF16PtrFromString(exe)
	var pi windows.ProcessInformation
	if err := windows.CreateProcess(app, cmd, nil, nil, true, windows.CREATE_NO_WINDOW, nil, nil, &si, &pi); err != nil {
		windows.CloseHandle(r)
		return nil, err
	}
	windows.CloseHandle(pi.Thread)
	go func() {
		f := newHandleReader(r)
		io.Copy(out, f)
		windows.CloseHandle(r)
	}()
	return &deskProc{h: pi.Process}, nil
}

func (p *deskProc) Wait() error {
	if _, err := windows.WaitForSingleObject(p.h, windows.INFINITE); err != nil {
		return err
	}
	var code uint32
	windows.GetExitCodeProcess(p.h, &code)
	p.once.Do(func() { windows.CloseHandle(p.h) })
	if code != 0 {
		return errors.New("退出码 " + strconv.Itoa(int(code)))
	}
	return nil
}

func (p *deskProc) Kill() error { return windows.TerminateProcess(p.h, 1) }

type handleReader struct{ h windows.Handle }

func newHandleReader(h windows.Handle) io.Reader { return &handleReader{h} }

func (r *handleReader) Read(b []byte) (int, error) {
	var n uint32
	if err := windows.ReadFile(r.h, b, &n, nil); err != nil {
		if err == windows.ERROR_BROKEN_PIPE {
			return 0, io.EOF
		}
		return 0, err
	}
	if n == 0 {
		return 0, io.EOF
	}
	return int(n), nil
}
