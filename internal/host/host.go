// Package host 是 Windows 被控端：保持与 VPS 的信令连接，按需为主控端建立 WebRTC 会话。
package host

import (
	"cmp"
	"context"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"zhichi/internal/proto"
	"zhichi/internal/sigclient"
)

type Host struct {
	cfg      *Config
	key      []byte
	encoder  string
	capture  string    // ddagrab 或 gdigrab
	displays []Display // 可采集的显示器，下标就是 ddagrab 的 output_idx
	notice   *Notice
	clip     *clipboard

	mu        sync.Mutex
	desktop   string // 当前输入桌面
	locked    bool   // 控制台会话已锁定
	sig       *sigclient.Client
	sessions  map[string]*Session
	fails     int
	lockUntil time.Time
}

func New(cfg *Config, encoder, capture string, displays []Display) (*Host, error) {
	key, err := cfg.KeyBytes()
	if err != nil {
		return nil, err
	}
	if len(displays) == 0 {
		displays = []Display{{Rect: Rect{0, 0, 1920, 1080}, Hz: 60}}
	}
	h := &Host{cfg: cfg, key: key, encoder: encoder, capture: capture, displays: displays, sessions: map[string]*Session{}, desktop: InputDesktop()}
	if cfg.NoticeEnabled() {
		h.notice = StartNotice(h.display(cfg.Output).Rect, func() { h.closeAll("电脑端断开了连接") })
	}
	h.clip = startClipboard(h.onClipboard)
	return h, nil
}

// display 返回第 i 个显示器，越界时返回第一个。
func (h *Host) display(i int) Display {
	if i >= 0 && i < len(h.displays) {
		return h.displays[i]
	}
	return h.displays[0]
}

func (h *Host) currentDesktop() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.desktop
}

func (h *Host) isLocked() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.locked || h.desktop != "Default"
}

// watchDesktop 每 0.4 秒看一次输入桌面，锁屏、解锁、UAC 弹窗时通知所有会话。
func (h *Host) watchDesktop(ctx context.Context) {
	t := time.NewTicker(400 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		d, lk := InputDesktop(), SessionLocked()
		h.mu.Lock()
		changed := d != h.desktop || lk != h.locked
		h.desktop, h.locked = d, lk
		var all []*Session
		if changed {
			for _, s := range h.sessions {
				all = append(all, s)
			}
		}
		h.mu.Unlock()
		if !changed {
			continue
		}
		deskGen.Add(1)
		log.Printf("输入桌面 %s，锁定 %v", d, lk)
		for _, s := range all {
			go s.onDesktop(d, lk)
		}
	}
}

// onClipboard 电脑剪贴板变了，发给开了剪贴板同步的会话。
func (h *Host) onClipboard(text string) {
	h.mu.Lock()
	var to []*Session
	for _, s := range h.sessions {
		if o := s.getOpts(); o.Clip && !s.isFile() {
			to = append(to, s)
		}
	}
	h.mu.Unlock()
	for _, s := range to {
		s.sendCtl(map[string]any{"t": "clip", "text": text})
	}
}

func (h *Host) clipSet(text string) { h.clip.Set(text) }

// clipSendCurrent 刚打开剪贴板同步时，把电脑上现有的内容发一次。
func (h *Host) clipSendCurrent(s *Session) {
	go func() {
		if t, ok := h.clip.Get(); ok {
			s.sendCtl(map[string]any{"t": "clip", "text": t})
		}
	}()
}

// otherStreaming 表示除 s 以外还有别的远程桌面会话在推流（决定结束时要不要锁屏）。
func (h *Host) otherStreaming(s *Session) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, o := range h.sessions {
		if o != s && !o.isFile() && o.streaming() {
			return true
		}
	}
	return false
}

// Run 一直保持在线，断线后指数退避重连。已建立的会话不受信令断线影响。
func (h *Host) Run(ctx context.Context) {
	go h.watchDesktop(ctx)
	backoff := time.Second
	for ctx.Err() == nil {
		c, err := sigclient.Dial(ctx, h.cfg.Server, proto.Msg{Role: proto.RoleHost, Token: h.cfg.Token, ID: h.cfg.DeviceID, Name: h.cfg.Name})
		if err != nil {
			log.Printf("连接服务器失败: %v，%v 后重试", err, backoff)
			select {
			case <-time.After(backoff):
			case <-ctx.Done():
				return
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		backoff = time.Second
		log.Printf("已上线，设备 ID %s", h.cfg.DeviceID)
		h.mu.Lock()
		h.sig = c
		h.mu.Unlock()
		h.loop(ctx, c)
		h.mu.Lock()
		h.sig = nil
		h.mu.Unlock()
		log.Printf("与服务器断开，准备重连")
	}
	h.closeAll("被控端退出")
	h.notice.Hide()
}

func (h *Host) closeAll(reason string) {
	h.mu.Lock()
	all := make([]*Session, 0, len(h.sessions))
	for _, s := range h.sessions {
		all = append(all, s)
	}
	h.mu.Unlock()
	for _, s := range all {
		s.close(reason)
	}
}

// updateNotice 根据正在推流的会话刷新屏幕顶部的提示条。
func (h *Host) updateNotice() {
	if h.notice == nil {
		return
	}
	h.mu.Lock()
	var who []string
	for _, s := range h.sessions {
		if s.streaming() {
			n := cmp.Or(s.peer, "主控端")
			if s.isFile() {
				n += "（传文件）"
			}
			who = append(who, n)
		}
	}
	h.mu.Unlock()
	if len(who) == 0 {
		h.notice.Hide()
		return
	}
	slices.Sort(who)
	h.notice.Show(strings.Join(slices.Compact(who), "、"))
}

func (h *Host) loop(ctx context.Context, c *sigclient.Client) {
	janitor := time.NewTicker(10 * time.Second)
	defer janitor.Stop()
	for {
		select {
		case m := <-c.In:
			h.handle(m)
		case <-janitor.C:
			h.reap()
		case <-c.Done():
			return
		case <-ctx.Done():
			c.Close()
			return
		}
	}
}

func (h *Host) send(m proto.Msg) {
	h.mu.Lock()
	c := h.sig
	h.mu.Unlock()
	if c != nil {
		c.Send(m)
	}
}

func (h *Host) session(sid string) *Session {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.sessions[sid]
}

func (h *Host) removeSession(sid string) {
	h.mu.Lock()
	delete(h.sessions, sid)
	h.mu.Unlock()
	h.updateNotice()
}

func (h *Host) handle(m proto.Msg) {
	switch m.T {
	case proto.TConnect:
		s := &Session{h: h, sid: m.SID, mode: m.Mode, ice: m.ICE, nonce: proto.RandomHex(16), peer: m.Name, peerID: m.ID, created: time.Now()}
		h.mu.Lock()
		h.sessions[s.sid] = s
		h.mu.Unlock()
		log.Printf("会话 %s: 收到连接请求（%s，模式 %s）", s.sid, s.peer, s.mode)
		h.send(proto.Msg{T: proto.TChallenge, SID: s.sid, Nonce: s.nonce})

	case proto.TAuth:
		s := h.session(m.SID)
		if s == nil || s.authed {
			return
		}
		if !h.checkAuth(s, m.Proof) {
			return
		}
		s.authed = true
		s.want = EncParams{FPS: m.FPS, Kbps: m.Kbps}
		s.purpose = m.Purpose
		h.replaceOld(s)
		if err := s.start(); err != nil {
			log.Printf("会话 %s 建立失败: %v", s.sid, err)
			h.deny(s, "被控端建立连接失败: "+err.Error())
		}

	case proto.TAnswer:
		if s := h.session(m.SID); s != nil && s.authed {
			if err := s.answer(m.SDP, m.MAC); err != nil {
				log.Printf("会话 %s: %v", s.sid, err)
				h.deny(s, err.Error())
			}
		}

	case proto.TCand:
		if s := h.session(m.SID); s != nil && s.authed {
			s.addCandidate(m.Cand)
		}

	case proto.TBye:
		if s := h.session(m.SID); s != nil {
			// 只是对端信令断了而媒体通道还在时，保留会话
			if s.connected() && m.Err == "对端信令断开" {
				return
			}
			s.close("对方结束")
		}
	}
}

// checkAuth 校验设备密码证明。连续错 5 次锁 5 分钟，防止暴力猜密码。
func (h *Host) checkAuth(s *Session, proof string) bool {
	h.mu.Lock()
	locked := time.Now().Before(h.lockUntil)
	h.mu.Unlock()
	if locked {
		h.deny(s, "密码错误次数过多，请 5 分钟后再试")
		return false
	}
	if proto.Verify(h.key, proof, "auth", s.sid, s.nonce) {
		h.mu.Lock()
		h.fails = 0
		h.mu.Unlock()
		return true
	}
	h.mu.Lock()
	h.fails++
	if h.fails >= 5 {
		h.lockUntil = time.Now().Add(5 * time.Minute)
		h.fails = 0
	}
	h.mu.Unlock()
	log.Printf("会话 %s: 设备密码错误", s.sid)
	h.deny(s, "设备密码错误")
	return false
}

// replaceOld 关掉同一主控端之前留下的会话。手机切网络后旧连接要等 ICE 超时（约 30 秒）才断，
// 这期间新旧两路编码会同时跑；认证通过后再关，别人拿不到密钥就踢不掉现有会话。
func (h *Host) replaceOld(cur *Session) {
	if cur.peerID == "" {
		return
	}
	h.mu.Lock()
	var old []*Session
	for _, s := range h.sessions {
		if s != cur && s.peerID == cur.peerID && s.purpose == cur.purpose {
			old = append(old, s)
		}
	}
	h.mu.Unlock()
	for _, s := range old {
		log.Printf("会话 %s 被同一主控端的新会话 %s 替换", s.sid, cur.sid)
		go s.close("被新连接替换")
	}
}

func (h *Host) deny(s *Session, reason string) {
	h.send(proto.Msg{T: proto.TDeny, SID: s.sid, Err: reason})
	s.close(reason)
}

// reap 清理迟迟没认证或没连上的会话。
func (h *Host) reap() {
	h.mu.Lock()
	var stale []*Session
	for _, s := range h.sessions {
		age := time.Since(s.created)
		if (!s.authed && age > 30*time.Second) || (age > 60*time.Second && !s.active()) {
			stale = append(stale, s)
		}
	}
	h.mu.Unlock()
	for _, s := range stale {
		s.close("超时")
	}
}
