package host

import "sync/atomic"

// AgentMode 表示被控端由系统服务以 SYSTEM 身份拉起（-agent），能访问锁屏、UAC 所在的安全桌面。
var AgentMode bool

// deskGen 每次输入桌面变化加一，注入线程据此判断要不要重新挂到新桌面上。
var deskGen atomic.Int64

// proc 是一个可等待、可结束的子进程。
type proc interface {
	Wait() error
	Kill() error
}

// Display 是一块显示器：在虚拟桌面上的位置和刷新率。
type Display struct {
	Rect
	Hz int
}
