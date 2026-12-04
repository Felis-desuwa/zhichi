//go:build windows

package host

import (
	"errors"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Shutdown 重启 / 关机 / 取消定时关机。delay 秒后执行，0 为立即（会强制关闭未保存的程序）。
func Shutdown(op string, delay int) error {
	delay = min(max(delay, 0), 315360000)
	t := strconv.Itoa(delay)
	var args []string
	switch op {
	case "restart":
		args = []string{"/r", "/f", "/t", t, "/c", "咫尺远程：远程重启"}
	case "shutdown":
		args = []string{"/s", "/f", "/t", t, "/c", "咫尺远程：远程关机"}
	case "cancel":
		args = []string{"/a"}
	default:
		return errors.New("不支持的操作")
	}
	cmd := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "shutdown.exe"), args...)
	hideWindow(cmd)
	if err := cmd.Run(); err != nil {
		if op == "cancel" {
			return errors.New("没有正在等待的定时关机")
		}
		return errors.New("执行 shutdown 失败：" + err.Error())
	}
	return nil
}

// Ctrl+Alt+Del 只有服务进程能发（SendSAS），agent 通过一个全局事件请求服务代发。
const sasEventName = `Global\ZhichiSendSAS`

// RequestSAS 请求系统服务发送 Ctrl+Alt+Del。
func RequestSAS() error {
	if !AgentMode {
		return errors.New("需要被控端以系统服务运行（zhichi-host -install）")
	}
	name, _ := windows.UTF16PtrFromString(sasEventName)
	h, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, name)
	if err != nil {
		return errors.New("找不到系统服务：" + err.Error())
	}
	defer windows.CloseHandle(h)
	return windows.SetEvent(h)
}

// serveSAS 在服务进程里等待 agent 的请求，代为调用 SendSAS。
func serveSAS(stop <-chan struct{}) {
	name, _ := windows.UTF16PtrFromString(sasEventName)
	h, err := windows.CreateEvent(nil, 0, 0, name)
	if err != nil {
		log.Printf("创建 SAS 事件失败: %v", err)
		return
	}
	defer windows.CloseHandle(h)
	sendSAS := windows.NewLazySystemDLL("sas.dll").NewProc("SendSAS")
	for {
		select {
		case <-stop:
			return
		default:
		}
		ev, _ := windows.WaitForSingleObject(h, 1000)
		if ev == windows.WAIT_OBJECT_0 {
			if err := sendSAS.Find(); err != nil {
				log.Printf("系统没有 SendSAS: %v", err)
				continue
			}
			sendSAS.Call(0)
			log.Printf("已发送 Ctrl+Alt+Del")
		}
	}
}

// ---- 剪贴板（只同步文字）----

var (
	procOpenClipboard              = user32.NewProc("OpenClipboard")
	procCloseClipboard             = user32.NewProc("CloseClipboard")
	procEmptyClipboard             = user32.NewProc("EmptyClipboard")
	procGetClipboardData           = user32.NewProc("GetClipboardData")
	procSetClipboardData           = user32.NewProc("SetClipboardData")
	procIsClipboardFormatAvailable = user32.NewProc("IsClipboardFormatAvailable")
	procGetClipboardSequenceNumber = user32.NewProc("GetClipboardSequenceNumber")
	procGlobalAlloc                = kernel32.NewProc("GlobalAlloc")
	procGlobalFree                 = kernel32.NewProc("GlobalFree")
	procGlobalLock                 = kernel32.NewProc("GlobalLock")
	procGlobalUnlock               = kernel32.NewProc("GlobalUnlock")
	procGlobalSize                 = kernel32.NewProc("GlobalSize")
)

const cfUnicodeText = 13

// maxClipText 限制同步的文字大小，数据通道单条消息不能太大。
const maxClipText = 100 << 10

// clipboard 在一个固定线程上轮询剪贴板序号，变了就回调；Set 也在同一线程上执行。
type clipboard struct {
	ops      chan func()
	onChange func(string)
	self     uint32 // 自己写入后的序号，不回传
}

func startClipboard(onChange func(string)) *clipboard {
	c := &clipboard{ops: make(chan func(), 16), onChange: onChange}
	go c.loop()
	return c
}

func (c *clipboard) loop() {
	runtime.LockOSThread()
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	last, _, _ := procGetClipboardSequenceNumber.Call()
	for {
		select {
		case f := <-c.ops:
			f()
		case <-t.C:
			seq, _, _ := procGetClipboardSequenceNumber.Call()
			if seq == last {
				continue
			}
			last = seq
			if uint32(seq) == c.self {
				continue
			}
			if txt, ok := readClipText(); ok && c.onChange != nil {
				c.onChange(txt)
			}
		}
	}
}

// Get 读出当前剪贴板文字（同步）。
func (c *clipboard) Get() (string, bool) {
	type res struct {
		s  string
		ok bool
	}
	ch := make(chan res, 1)
	c.ops <- func() { s, ok := readClipText(); ch <- res{s, ok} }
	r := <-ch
	return r.s, r.ok
}

func (c *clipboard) Set(text string) {
	c.ops <- func() {
		if writeClipText(text) {
			seq, _, _ := procGetClipboardSequenceNumber.Call()
			c.self = uint32(seq)
		}
	}
}

func openClipboard() bool {
	for i := 0; i < 5; i++ { // 别的程序正占着剪贴板时稍等再试
		if r, _, _ := procOpenClipboard.Call(0); r != 0 {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

func readClipText() (string, bool) {
	if r, _, _ := procIsClipboardFormatAvailable.Call(cfUnicodeText); r == 0 {
		return "", false
	}
	if !openClipboard() {
		return "", false
	}
	defer procCloseClipboard.Call()
	h, _, _ := procGetClipboardData.Call(cfUnicodeText)
	if h == 0 {
		return "", false
	}
	p, _, _ := procGlobalLock.Call(h)
	if p == 0 {
		return "", false
	}
	defer procGlobalUnlock.Call(h)
	size, _, _ := procGlobalSize.Call(h)
	n := int(size / 2)
	u := unsafe.Slice((*uint16)(toPtr(p)), n)
	for i, c := range u {
		if c == 0 {
			u = u[:i]
			break
		}
	}
	s := syscall.UTF16ToString(u)
	if len(s) > maxClipText {
		s = s[:maxClipText]
	}
	return s, true
}

func writeClipText(s string) bool {
	u, err := syscall.UTF16FromString(s)
	if err != nil {
		return false
	}
	if !openClipboard() {
		return false
	}
	defer procCloseClipboard.Call()
	procEmptyClipboard.Call()
	h, _, _ := procGlobalAlloc.Call(0x0002, uintptr(len(u)*2)) // GMEM_MOVEABLE
	if h == 0 {
		return false
	}
	p, _, _ := procGlobalLock.Call(h)
	if p == 0 {
		procGlobalFree.Call(h)
		return false
	}
	copy(unsafe.Slice((*uint16)(toPtr(p)), len(u)), u)
	procGlobalUnlock.Call(h)
	if r, _, _ := procSetClipboardData.Call(cfUnicodeText, h); r == 0 {
		procGlobalFree.Call(h)
		return false
	}
	return true
}
