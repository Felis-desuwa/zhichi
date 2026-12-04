//go:build !windows

package host

import (
	"errors"
	"io"
	"os/exec"
)

// 非 Windows 平台只用于编译检查和单元测试，被控端只支持 Windows。

func hideWindow(*exec.Cmd) {}

func SetDPIAware() {}

type Rect struct{ Left, Top, Right, Bottom int32 }

func (r Rect) W() int32 { return r.Right - r.Left }
func (r Rect) H() int32 { return r.Bottom - r.Top }

func Output(int) (Rect, int, error) {
	return Rect{0, 0, 1920, 1080}, 60, errors.New("仅支持 Windows")
}

func CursorPos() (x, y int32, ok bool) { return 0, 0, false }

type Injector struct{}

func NewInjector(Rect) *Injector { return &Injector{} }
func (*Injector) Handle([]byte)  {}
func (*Injector) Close()         {}
func (*Injector) Do(func()) bool { return false }
func (*Injector) SetRect(Rect)   {}
func (*Injector) Unlock(string)  {}
func (*Injector) LockScreen()    {}

func InputDesktop() string { return "Default" }

func SessionLocked() bool { return false }

func startOnDesktop(string, []string, string, io.Writer) (proc, error) {
	return nil, errors.New("仅支持 Windows")
}

func Displays() []Display { return []Display{{Rect: Rect{0, 0, 1920, 1080}, Hz: 60}} }
