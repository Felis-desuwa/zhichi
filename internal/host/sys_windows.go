//go:build windows

package host

import (
	"encoding/binary"
	"fmt"
	"os/exec"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

var (
	user32                        = syscall.NewLazyDLL("user32.dll")
	procSendInput                 = user32.NewProc("SendInput")
	procGetSystemMetrics          = user32.NewProc("GetSystemMetrics")
	procSetProcessDpiAwarenessCtx = user32.NewProc("SetProcessDpiAwarenessContext")
	procSetProcessDPIAware        = user32.NewProc("SetProcessDPIAware")
	procEnumDisplaySettingsW      = user32.NewProc("EnumDisplaySettingsW")
	procGetCursorPos              = user32.NewProc("GetCursorPos")
	procLockWorkStation           = user32.NewProc("LockWorkStation")
	dxgi                          = syscall.NewLazyDLL("dxgi.dll")
	procCreateDXGIFactory1        = dxgi.NewProc("CreateDXGIFactory1")
	iidIDXGIFactory1              = syscall.GUID{Data1: 0x770aae78, Data2: 0xf26f, Data3: 0x4dba, Data4: [8]byte{0xa8, 0x29, 0x25, 0x3c, 0x83, 0xd1, 0xb3, 0x87}}
)

func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
}

// SetDPIAware 让坐标都按物理像素算，和 DXGI 采集的画面一致。
func SetDPIAware() {
	if procSetProcessDpiAwarenessCtx.Find() == nil {
		r, _, _ := procSetProcessDpiAwarenessCtx.Call(^uintptr(3)) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = -4
		if r != 0 {
			return
		}
	}
	procSetProcessDPIAware.Call()
}

type Rect struct{ Left, Top, Right, Bottom int32 }

func (r Rect) W() int32 { return r.Right - r.Left }
func (r Rect) H() int32 { return r.Bottom - r.Top }

// vcall 调用 COM 对象虚表第 idx 个方法。
func vcall(obj unsafe.Pointer, idx int, args ...uintptr) int32 {
	vtbl := *(*unsafe.Pointer)(obj)
	fn := *(*uintptr)(unsafe.Add(vtbl, uintptr(idx)*unsafe.Sizeof(uintptr(0))))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{uintptr(obj)}, args...)...)
	return int32(r)
}

// Displays 列出默认显卡上的所有显示器，下标和 ffmpeg ddagrab 的 output_idx 一一对应。
func Displays() []Display {
	var ds []Display
	for i := 0; i < 16; i++ {
		r, hz, err := Output(i)
		if err != nil {
			break
		}
		ds = append(ds, Display{Rect: r, Hz: hz})
	}
	return ds
}

// Output 取默认显卡第 idx 个输出在虚拟桌面上的位置和刷新率，和 ffmpeg ddagrab 的 output_idx 一一对应。
func Output(idx int) (Rect, int, error) {
	r, name, err := outputDesc(idx)
	if err != nil {
		return r, 60, err
	}
	return r, refreshRate(name), nil
}

func outputDesc(idx int) (Rect, [32]uint16, error) {
	var none [32]uint16
	var factory unsafe.Pointer
	if hr, _, _ := procCreateDXGIFactory1.Call(uintptr(unsafe.Pointer(&iidIDXGIFactory1)), uintptr(unsafe.Pointer(&factory))); int32(hr) < 0 {
		return Rect{}, none, fmt.Errorf("CreateDXGIFactory1: 0x%08x", uint32(hr))
	}
	defer vcall(factory, 2) // Release
	var adapter unsafe.Pointer
	if hr := vcall(factory, 12, 0, uintptr(unsafe.Pointer(&adapter))); hr < 0 { // EnumAdapters1
		return Rect{}, none, fmt.Errorf("EnumAdapters1: 0x%08x", uint32(hr))
	}
	defer vcall(adapter, 2)
	var output unsafe.Pointer
	if hr := vcall(adapter, 7, uintptr(idx), uintptr(unsafe.Pointer(&output))); hr < 0 { // EnumOutputs
		return Rect{}, none, fmt.Errorf("显示器 %d 不存在（EnumOutputs 0x%08x）", idx, uint32(hr))
	}
	defer vcall(output, 2)
	var desc struct {
		Name     [32]uint16
		R        Rect
		Attached int32
		Rotation uint32
		Monitor  uintptr
	}
	if hr := vcall(output, 7, uintptr(unsafe.Pointer(&desc))); hr < 0 { // GetDesc
		return Rect{}, none, fmt.Errorf("GetDesc: 0x%08x", uint32(hr))
	}
	return desc.R, desc.Name, nil
}

// refreshRate 读显示器当前刷新率，取不到按 60。
func refreshRate(name [32]uint16) int {
	var dm [220]byte // DEVMODEW
	binary.LittleEndian.PutUint16(dm[68:], uint16(len(dm)))
	const enumCurrent = 0xFFFFFFFF
	if r, _, _ := procEnumDisplaySettingsW.Call(uintptr(unsafe.Pointer(&name[0])), enumCurrent, uintptr(unsafe.Pointer(&dm[0]))); r == 0 {
		return 60
	}
	if hz := int(binary.LittleEndian.Uint32(dm[184:])); hz > 1 { // dmDisplayFrequency
		return hz
	}
	return 60
}

// CursorPos 返回鼠标在虚拟桌面上的物理像素坐标。
func CursorPos() (x, y int32, ok bool) {
	var pt struct{ X, Y int32 }
	r, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	return pt.X, pt.Y, r != 0
}

func metric(i int) int32 {
	r, _, _ := procGetSystemMetrics.Call(uintptr(i))
	return int32(r)
}

// ---- 输入注入 ----
//
// 数据通道里的二进制事件（小端）：
//   0x01 绝对移动  u16 x, u16 y   画面内归一化坐标 0..65535
//   0x02 相对移动  i16 dx, i16 dy
//   0x03 鼠标按键  u8 键(0左 1右 2中 3后退 4前进), u8 按下
//   0x04 滚轮      i16 dy, i16 dx 以 120 为一格，dy 正数向上
//   0x05 键盘      u16 扫描码(0xE0xx 为扩展键), u8 按下
//   0x06 文字      UTF-8，用于输入法和手机软键盘
//   0x07 全部松开

const (
	inputMouse    = 0
	inputKeyboard = 1

	mouseMove        = 0x0001
	mouseLeftDown    = 0x0002
	mouseLeftUp      = 0x0004
	mouseRightDown   = 0x0008
	mouseRightUp     = 0x0010
	mouseMiddleDown  = 0x0020
	mouseMiddleUp    = 0x0040
	mouseXDown       = 0x0080
	mouseXUp         = 0x0100
	mouseWheel       = 0x0800
	mouseHWheel      = 0x1000
	mouseVirtualDesk = 0x4000
	mouseAbsolute    = 0x8000

	keyExtended = 0x0001
	keyUp       = 0x0002
	keyUnicode  = 0x0004
	keyScancode = 0x0008
)

// 与 Win32 INPUT 结构（x64 下 40 字节）布局一致
type mouseInput struct {
	Type      uint32
	_         uint32
	Dx, Dy    int32
	MouseData uint32
	Flags     uint32
	Time      uint32
	_         uint32
	Extra     uintptr
}

type keybdInput struct {
	Type  uint32
	_     uint32
	Vk    uint16
	Scan  uint16
	Flags uint32
	Time  uint32
	_     uint32
	Extra uintptr
	_     [8]byte
}

func sendInputs[T mouseInput | keybdInput](in []T) {
	if len(in) == 0 {
		return
	}
	procSendInput.Call(uintptr(len(in)), uintptr(unsafe.Pointer(&in[0])), unsafe.Sizeof(in[0]))
}

// Injector 在一个固定的系统线程上执行所有注入。agent 模式下这个线程跟着输入桌面走，
// 锁屏、UAC 弹窗上也能操作（SendInput 只对调用线程所在的桌面生效）。
type Injector struct {
	rect    Rect
	keys    map[uint16]bool
	buttons map[byte]bool
	desk    uintptr // 注入线程当前挂着的桌面
	gen     int64

	mu     sync.RWMutex
	ops    chan func()
	closed bool
}

func NewInjector(r Rect) *Injector {
	in := &Injector{rect: r, keys: map[uint16]bool{}, buttons: map[byte]bool{}, ops: make(chan func(), 2048)}
	go in.loop()
	return in
}

func (in *Injector) loop() {
	runtime.LockOSThread() // 线程挂了桌面，不再还给调度器
	in.gen = -1
	defer func() { closeDesktop(in.desk) }()
	for f := range in.ops {
		if g := deskGen.Load(); g != in.gen {
			in.syncDesktop()
			in.gen = g
		}
		f()
	}
}

// syncDesktop 把注入线程挂到当前输入桌面（只在 agent 模式下有意义）。只能在注入线程上调用。
func (in *Injector) syncDesktop() {
	if !AgentMode {
		return
	}
	if h, err := attachInputDesktop(); err == nil {
		closeDesktop(in.desk)
		in.desk = h
	}
}

// Do 在注入线程上执行 f，不等待完成。
func (in *Injector) Do(f func()) bool {
	in.mu.RLock()
	defer in.mu.RUnlock()
	if in.closed {
		return false
	}
	in.ops <- f
	return true
}

func (in *Injector) Handle(b []byte) {
	if len(b) == 0 {
		return
	}
	cp := append([]byte(nil), b...)
	f := func() { in.handle(cp) }
	in.mu.RLock()
	defer in.mu.RUnlock()
	if in.closed {
		return
	}
	if cp[0] == 0x01 || cp[0] == 0x02 {
		select { // 鼠标移动来不及处理时丢掉，不能堵住按键
		case in.ops <- f:
		default:
		}
		return
	}
	in.ops <- f
}

func (in *Injector) SetRect(r Rect) { in.Do(func() { in.rect = r }) }

func (in *Injector) handle(b []byte) {
	le := binary.LittleEndian
	switch b[0] {
	case 0x01:
		if len(b) >= 5 {
			in.moveAbs(le.Uint16(b[1:]), le.Uint16(b[3:]))
		}
	case 0x02:
		if len(b) >= 5 {
			sendInputs([]mouseInput{{Type: inputMouse, Dx: int32(int16(le.Uint16(b[1:]))), Dy: int32(int16(le.Uint16(b[3:]))), Flags: mouseMove}})
		}
	case 0x03:
		if len(b) >= 3 {
			in.button(b[1], b[2] != 0)
		}
	case 0x04:
		if len(b) >= 5 {
			var ev []mouseInput
			if dy := int16(le.Uint16(b[1:])); dy != 0 {
				ev = append(ev, mouseInput{Type: inputMouse, MouseData: uint32(int32(dy)), Flags: mouseWheel})
			}
			if dx := int16(le.Uint16(b[3:])); dx != 0 {
				ev = append(ev, mouseInput{Type: inputMouse, MouseData: uint32(int32(dx)), Flags: mouseHWheel})
			}
			sendInputs(ev)
		}
	case 0x05:
		if len(b) >= 4 {
			in.key(le.Uint16(b[1:]), b[3] != 0)
		}
	case 0x06:
		in.text(string(b[1:]))
	case 0x07:
		in.releaseAll()
	}
}

func (in *Injector) moveAbs(x, y uint16) {
	r := in.rect
	px := int64(r.Left) + int64(x)*int64(max(r.W()-1, 1))/65535
	py := int64(r.Top) + int64(y)*int64(max(r.H()-1, 1))/65535
	vx, vy := int64(metric(76)), int64(metric(77)) // SM_XVIRTUALSCREEN / SM_YVIRTUALSCREEN
	vw, vh := int64(max(metric(78)-1, 1)), int64(max(metric(79)-1, 1))
	sendInputs([]mouseInput{{
		Type:  inputMouse,
		Dx:    int32((px - vx) * 65535 / vw),
		Dy:    int32((py - vy) * 65535 / vh),
		Flags: mouseMove | mouseAbsolute | mouseVirtualDesk,
	}})
}

func (in *Injector) button(btn byte, down bool) {
	var flags, data uint32
	switch btn {
	case 0:
		flags = pick(down, mouseLeftDown, mouseLeftUp)
	case 1:
		flags = pick(down, mouseRightDown, mouseRightUp)
	case 2:
		flags = pick(down, mouseMiddleDown, mouseMiddleUp)
	case 3, 4:
		flags, data = pick(down, mouseXDown, mouseXUp), uint32(btn-2) // XBUTTON1=1, XBUTTON2=2
	default:
		return
	}
	if down {
		in.buttons[btn] = true
	} else {
		delete(in.buttons, btn)
	}
	sendInputs([]mouseInput{{Type: inputMouse, MouseData: data, Flags: flags}})
}

func (in *Injector) key(sc uint16, down bool) {
	flags := uint32(keyScancode)
	if sc&0xFF00 == 0xE000 {
		flags |= keyExtended
	}
	if !down {
		flags |= keyUp
		delete(in.keys, sc)
	} else {
		in.keys[sc] = true
	}
	sendInputs([]keybdInput{{Type: inputKeyboard, Scan: sc & 0xFF, Flags: flags}})
}

func (in *Injector) text(s string) {
	units := utf16.Encode([]rune(s))
	ev := make([]keybdInput, 0, len(units)*2)
	for _, u := range units {
		ev = append(ev,
			keybdInput{Type: inputKeyboard, Scan: u, Flags: keyUnicode},
			keybdInput{Type: inputKeyboard, Scan: u, Flags: keyUnicode | keyUp})
	}
	sendInputs(ev)
}

func (in *Injector) releaseAll() {
	for sc := range in.keys {
		in.key(sc, false)
	}
	for b := range in.buttons {
		in.button(b, false)
	}
}

// Close 松开所有按键并停止注入线程，会话结束时调用，防止按键卡住。
func (in *Injector) Close() {
	in.Do(in.releaseAll)
	in.mu.Lock()
	if !in.closed {
		in.closed = true
		close(in.ops)
	}
	in.mu.Unlock()
}

func (in *Injector) tap(sc uint16) {
	in.key(sc, true)
	in.key(sc, false)
}

// typeASCII 用扫描码输入美式键盘字符（锁屏密码框对 Unicode 注入支持不稳定），其余字符用 Unicode。
func (in *Injector) typeASCII(s string) {
	for _, r := range s {
		sc, shift, ok := asciiScancode(r)
		if !ok {
			in.text(string(r))
			continue
		}
		if shift {
			in.key(0x2a, true)
		}
		in.tap(sc)
		if shift {
			in.key(0x2a, false)
		}
	}
}

// Unlock 在锁屏界面输入开机密码（或 PIN）：按一下 Ctrl 唤出密码框，清空后输入，回车。
func (in *Injector) Unlock(pw string) {
	in.Do(func() {
		in.tap(0x1d)
		time.Sleep(900 * time.Millisecond)
		in.syncDesktop() // 封面收起后密码框可能在另一个桌面上
		in.key(0x1d, true)
		in.tap(0x1e) // Ctrl+A
		in.key(0x1d, false)
		in.tap(0x0e) // 退格
		in.typeASCII(pw)
		time.Sleep(80 * time.Millisecond)
		in.tap(0x1c)
	})
}

// LockScreen 锁定电脑。LockWorkStation 要在交互桌面的线程上调用，所以放到注入线程里。
func (in *Injector) LockScreen() {
	in.Do(func() { procLockWorkStation.Call() })
}

func pick(c bool, a, b uint32) uint32 {
	if c {
		return a
	}
	return b
}
