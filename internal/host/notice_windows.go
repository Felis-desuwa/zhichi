//go:build windows

package host

import (
	"fmt"
	"os"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// Notice 是被控时电脑屏幕顶部的提示条：谁在控制、连了多久、一键断开。
// 窗口设了 WDA_EXCLUDEFROMCAPTURE，不会出现在传给手机的画面里；也不抢焦点。

var (
	gdi32                        = syscall.NewLazyDLL("gdi32.dll")
	dwmapi                       = syscall.NewLazyDLL("dwmapi.dll")
	kernel32                     = syscall.NewLazyDLL("kernel32.dll")
	procGetModuleHandleW         = kernel32.NewProc("GetModuleHandleW")
	procRegisterClassExW         = user32.NewProc("RegisterClassExW")
	procCreateWindowExW          = user32.NewProc("CreateWindowExW")
	procDefWindowProcW           = user32.NewProc("DefWindowProcW")
	procGetMessageW              = user32.NewProc("GetMessageW")
	procTranslateMessage         = user32.NewProc("TranslateMessage")
	procDispatchMessageW         = user32.NewProc("DispatchMessageW")
	procPostMessageW             = user32.NewProc("PostMessageW")
	procShowWindow               = user32.NewProc("ShowWindow")
	procSetWindowPos             = user32.NewProc("SetWindowPos")
	procSetLayeredWindowAttrs    = user32.NewProc("SetLayeredWindowAttributes")
	procSetWindowDisplayAffinity = user32.NewProc("SetWindowDisplayAffinity")
	procBeginPaint               = user32.NewProc("BeginPaint")
	procEndPaint                 = user32.NewProc("EndPaint")
	procFillRect                 = user32.NewProc("FillRect")
	procDrawTextW                = user32.NewProc("DrawTextW")
	procInvalidateRect           = user32.NewProc("InvalidateRect")
	procGetClientRect            = user32.NewProc("GetClientRect")
	procSetTimer                 = user32.NewProc("SetTimer")
	procLoadCursorW              = user32.NewProc("LoadCursorW")
	procGetDpiForWindow          = user32.NewProc("GetDpiForWindow")
	procCreateSolidBrush         = gdi32.NewProc("CreateSolidBrush")
	procCreateFontW              = gdi32.NewProc("CreateFontW")
	procSelectObject             = gdi32.NewProc("SelectObject")
	procSetTextColor             = gdi32.NewProc("SetTextColor")
	procSetBkMode                = gdi32.NewProc("SetBkMode")
	procDeleteObject             = gdi32.NewProc("DeleteObject")
	procDwmSetWindowAttribute    = dwmapi.NewProc("DwmSetWindowAttribute")
)

const (
	wmPaint     = 0x000F
	wmTimer     = 0x0113
	wmLButtonUp = 0x0202
	wmAppShow   = 0x8001
	wmAppHide   = 0x8002

	wsPopup          = 0x80000000
	wsExTopmost      = 0x00000008
	wsExToolWindow   = 0x00000080
	wsExLayered      = 0x00080000
	wsExNoActivate   = 0x08000000
	swHide           = 0
	swShowNoActivate = 4
	swpNoActivate    = 0x0010
	hwndTopmost      = ^uintptr(0) // -1

	dtLeft        = 0x0000
	dtRight       = 0x0002
	dtVCenter     = 0x0004
	dtSingleLine  = 0x0020
	dtEndEllipsis = 0x8000
)

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type winMsg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      struct{ X, Y int32 }
	_       uint32
}

type paintStruct struct {
	Hdc       uintptr
	Erase     int32
	Rc        Rect
	Restore   int32
	IncUpdate int32
	Reserved  [32]byte
}

type Notice struct {
	rect         Rect
	onDisconnect func()
	hwnd         uintptr
	mu           sync.Mutex
	who          string
	since        time.Time
	shown        bool
}

var theNotice *Notice // 窗口过程是全局回调，只支持一个提示条

// StartNotice 在独立线程上创建（隐藏的）提示条窗口。rect 是被采集的显示器。
func StartNotice(rect Rect, onDisconnect func()) *Notice {
	n := &Notice{rect: rect, onDisconnect: onDisconnect}
	theNotice = n
	ready := make(chan struct{})
	go n.loop(ready)
	<-ready
	return n
}

// Show 显示或更新提示条。
func (n *Notice) Show(who string) {
	if n == nil {
		return
	}
	n.mu.Lock()
	if !n.shown || n.who != who {
		n.since = time.Now()
	}
	n.who, n.shown = who, true
	n.mu.Unlock()
	if n.hwnd != 0 {
		procPostMessageW.Call(n.hwnd, wmAppShow, 0, 0)
	}
}

func (n *Notice) Hide() {
	if n == nil {
		return
	}
	n.mu.Lock()
	n.shown = false
	n.mu.Unlock()
	if n.hwnd != 0 {
		procPostMessageW.Call(n.hwnd, wmAppHide, 0, 0)
	}
}

func (n *Notice) loop(ready chan struct{}) {
	runtime.LockOSThread()
	defer close(ready)
	inst, _, _ := procGetModuleHandleW.Call(0)
	cls, _ := syscall.UTF16PtrFromString("ZhichiNotice")
	cursor, _, _ := procLoadCursorW.Call(0, 32512) // IDC_ARROW
	wc := wndClassEx{WndProc: syscall.NewCallback(noticeProc), Instance: inst, Cursor: cursor, ClassName: cls}
	wc.Size = uint32(unsafe.Sizeof(wc))
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	title, _ := syscall.UTF16PtrFromString("咫尺远程")
	hwnd, _, _ := procCreateWindowExW.Call(wsExTopmost|wsExToolWindow|wsExLayered|wsExNoActivate,
		uintptr(unsafe.Pointer(cls)), uintptr(unsafe.Pointer(title)), wsPopup,
		0, 0, 100, 30, 0, 0, inst, 0)
	if hwnd == 0 {
		return
	}
	n.hwnd = hwnd
	procSetLayeredWindowAttrs.Call(hwnd, 0, 235, 2) // LWA_ALPHA
	if os.Getenv("ZHICHI_NOTICE_DEBUG") == "" {     // 调试时设这个环境变量，提示条才能被截图
		procSetWindowDisplayAffinity.Call(hwnd, 0x11) // WDA_EXCLUDEFROMCAPTURE（Win10 2004+）
	}
	round := uint32(2) // DWMWCP_ROUND（Win11 圆角）
	procDwmSetWindowAttribute.Call(hwnd, 33, uintptr(unsafe.Pointer(&round)), 4)
	procSetTimer.Call(hwnd, 1, 1000, 0)
	ready <- struct{}{}

	var m winMsg
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			return
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
}

func (n *Notice) scale() float64 {
	if procGetDpiForWindow.Find() == nil {
		if d, _, _ := procGetDpiForWindow.Call(n.hwnd); d > 0 {
			return float64(d) / 96
		}
	}
	return 1
}

func (n *Notice) place() {
	s := n.scale()
	w, h := int32(440*s), int32(38*s)
	x := n.rect.Left + (n.rect.W()-w)/2
	y := n.rect.Top + int32(10*s)
	procSetWindowPos.Call(n.hwnd, hwndTopmost, uintptr(x), uintptr(y), uintptr(w), uintptr(h), swpNoActivate)
}

func noticeProc(hwnd, msg, wp, lp uintptr) uintptr {
	n := theNotice
	if n == nil || n.hwnd != hwnd && n.hwnd != 0 {
		r, _, _ := procDefWindowProcW.Call(hwnd, msg, wp, lp)
		return r
	}
	switch msg {
	case wmAppShow:
		n.place()
		procShowWindow.Call(hwnd, swShowNoActivate)
		procInvalidateRect.Call(hwnd, 0, 1)
		return 0
	case wmAppHide:
		procShowWindow.Call(hwnd, swHide)
		return 0
	case wmTimer:
		n.mu.Lock()
		shown := n.shown
		n.mu.Unlock()
		if shown {
			procInvalidateRect.Call(hwnd, 0, 0)
		}
		return 0
	case wmLButtonUp:
		x := int32(int16(lp & 0xffff))
		var rc Rect
		procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
		if x > rc.Right-int32(80*n.scale()) && n.onDisconnect != nil {
			go n.onDisconnect()
		}
		return 0
	case wmPaint:
		n.paint(hwnd)
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, msg, wp, lp)
	return r
}

func rgb(r, g, b uint32) uintptr { return uintptr(r | g<<8 | b<<16) }

func (n *Notice) paint(hwnd uintptr) {
	var ps paintStruct
	hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	defer procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	var rc Rect
	procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
	s := n.scale()

	bg, _, _ := procCreateSolidBrush.Call(rgb(28, 31, 38))
	procFillRect.Call(hdc, uintptr(unsafe.Pointer(&rc)), bg)
	procDeleteObject.Call(bg)

	face, _ := syscall.UTF16PtrFromString("Microsoft YaHei UI")
	font, _, _ := procCreateFontW.Call(uintptr(-int32(15*s)), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(face)))
	old, _, _ := procSelectObject.Call(hdc, font)
	defer func() {
		procSelectObject.Call(hdc, old)
		procDeleteObject.Call(font)
	}()
	procSetBkMode.Call(hdc, 1) // TRANSPARENT

	n.mu.Lock()
	who, since := n.who, n.since
	n.mu.Unlock()
	d := time.Since(since).Round(time.Second)
	text := fmt.Sprintf("%s 正在远程控制本机 · %02d:%02d:%02d", who, int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60)

	pad := int32(14 * s)
	dot := Rect{rc.Left + pad, rc.Top, rc.Left + pad + int32(16*s), rc.Bottom}
	procSetTextColor.Call(hdc, rgb(76, 217, 100))
	drawText(hdc, "●", &dot, dtLeft|dtVCenter|dtSingleLine)

	main := Rect{dot.Right + int32(4*s), rc.Top, rc.Right - int32(80*s), rc.Bottom}
	procSetTextColor.Call(hdc, rgb(255, 255, 255))
	drawText(hdc, text, &main, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)

	btn := Rect{rc.Right - int32(80*s), rc.Top, rc.Right - pad, rc.Bottom}
	procSetTextColor.Call(hdc, rgb(255, 120, 110))
	drawText(hdc, "断开", &btn, dtRight|dtVCenter|dtSingleLine)
}

func drawText(hdc uintptr, s string, r *Rect, flags uintptr) {
	p, _ := syscall.UTF16FromString(s)
	procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(&p[0])), uintptr(len(p)-1), uintptr(unsafe.Pointer(r)), flags)
}
