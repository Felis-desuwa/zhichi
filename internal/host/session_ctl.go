package host

import (
	"encoding/json"
	"log"
	"time"
)

// 主控端经 input 数据通道发来的文字控制消息（二进制的是键鼠事件）。
type ctlMsg struct {
	T     string          `json:"t"`
	TS    float64         `json:"ts"`
	FPS   int             `json:"fps"`
	Kbps  int             `json:"kbps"`
	I     int             `json:"i"`
	Op    string          `json:"op"`
	Delay int             `json:"delay"`
	PW    string          `json:"pw"`
	Text  string          `json:"text"`
	Opts  json.RawMessage `json:"opts"`
}

func (s *Session) handleCtl(data []byte) {
	var m ctlMsg
	if json.Unmarshal(data, &m) != nil {
		return
	}
	switch m.T {
	case "ping":
		s.sendCtl(map[string]any{"t": "pong", "ts": m.TS})
	case "quality":
		go s.setQuality(m.FPS, m.Kbps)
	case "display":
		go s.setDisplay(m.I)
	case "opts":
		var o sessionOpts
		if json.Unmarshal(m.Opts, &o) == nil {
			prev := s.getOpts()
			s.opts.Store(&o)
			if !s.isFile() && o.Audio != prev.Audio {
				go s.setAudio(o.Audio)
			}
			if o.Clip && !prev.Clip {
				s.h.clipSendCurrent(s)
			}
		}
	case "unlock":
		go s.unlock(m.PW)
	case "power":
		go s.power(m.Op, m.Delay)
	case "sas":
		if err := RequestSAS(); err != nil {
			s.sendCtl(map[string]any{"t": "error", "msg": "Ctrl+Alt+Del：" + err.Error()})
		}
	case "clip":
		if s.getOpts().Clip && !s.getOpts().ViewOnly {
			s.h.clipSet(m.Text)
		}
	case "bye":
		go s.close("对方断开")
	}
}

// unlock 在锁屏界面输入开机密码，然后等桌面切回来判断成没成功。密码不落盘、不写日志。
func (s *Session) unlock(pw string) {
	reply := func(ok bool, msg string) { s.sendCtl(map[string]any{"t": "unlock", "ok": ok, "msg": msg}) }
	switch {
	case s.inj == nil:
		reply(false, "被控端关闭了键鼠控制")
		return
	case InputDesktop() == "Default" && !SessionLocked():
		reply(true, "电脑没有锁屏")
		return
	case !AgentMode:
		reply(false, "被控端需要以系统服务运行（zhichi-host -install）才能操作锁屏界面")
		return
	case pw == "":
		reply(false, "没有密码")
		return
	}
	log.Printf("会话 %s: 远程解锁", s.sid)
	s.inj.Unlock(pw)
	for i := 0; i < 16; i++ {
		time.Sleep(500 * time.Millisecond)
		if InputDesktop() == "Default" && !SessionLocked() {
			reply(true, "已解锁")
			return
		}
	}
	reply(false, "还在锁屏界面：密码可能不对，或者需要先在画面上选择用户")
}

func (s *Session) power(op string, delay int) {
	reply := func(err error, msg string) {
		if err != nil {
			s.sendCtl(map[string]any{"t": "power", "ok": false, "msg": err.Error()})
			return
		}
		s.sendCtl(map[string]any{"t": "power", "ok": true, "msg": msg})
	}
	log.Printf("会话 %s: 电源操作 %s %d", s.sid, op, delay)
	switch op {
	case "lock":
		if s.inj == nil {
			reply(errString("被控端关闭了键鼠控制，无法锁屏"), "")
			return
		}
		s.inj.LockScreen()
		reply(nil, "已锁屏")
	case "restart", "shutdown", "cancel":
		reply(Shutdown(op, delay), map[string]string{"restart": "电脑即将重启", "shutdown": "电脑即将关机", "cancel": "已取消定时关机"}[op])
	default:
		reply(errString("不支持的操作 "+op), "")
	}
}

type errString string

func (e errString) Error() string { return string(e) }
