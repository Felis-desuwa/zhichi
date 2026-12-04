package host

import (
	"encoding/binary"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

// restartEncoder 按当前参数（重新）启动编码进程：改画质、换显示器、桌面切换时都走这里。
func (s *Session) restartEncoder() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("会话已结束")
	}
	old := s.enc
	s.enc = nil
	s.encGen++
	gen, p, desk := s.encGen, s.params, s.desktop
	s.mu.Unlock()
	if old != nil {
		old.Stop()
	}

	s.mu.Lock()
	rect := s.rect
	s.mu.Unlock()
	enc, err := StartEncoder(s.h.cfg, s.h.encoder, s.h.capture, p, rect, desk, func(pkt []byte) {
		s.sent.Add(int64(len(pkt)))
		s.rtp.write(gen, pkt)
	}, func(err error) {
		s.mu.Lock()
		stale := s.encGen != gen || s.closed
		s.mu.Unlock()
		if stale { // 桌面切换时旧进程被杀掉不算错误
			return
		}
		// 锁屏、解锁切换的瞬间采集常会失败（拒绝访问），自动重启；10 秒内失败太多次才报错
		if s.encoderFailed() {
			go func() {
				time.Sleep(700 * time.Millisecond)
				s.restartEncoder()
			}()
			return
		}
		s.sendCtl(map[string]any{"t": "error", "msg": err.Error()})
	})
	if err != nil {
		log.Printf("会话 %s 编码失败: %v", s.sid, err)
		s.sendCtl(map[string]any{"t": "error", "msg": err.Error()})
		return err
	}
	s.mu.Lock()
	if s.closed || s.encGen != gen {
		s.mu.Unlock()
		enc.Stop()
		return errors.New("会话已变化")
	}
	s.enc = enc
	s.mu.Unlock()
	return nil
}

// encoderFailed 记一次采集进程意外退出，返回是否还应该自动重试。
func (s *Session) encoderFailed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	keep := s.encFails[:0]
	for _, t := range s.encFails {
		if now.Sub(t) < 10*time.Second {
			keep = append(keep, t)
		}
	}
	s.encFails = append(keep, now)
	return len(s.encFails) <= 5
}

// setQuality 改帧率和码率。ffmpeg 子进程不支持中途改参数，只能重启，画面会停顿约半秒。
func (s *Session) setQuality(fps, kbps int) {
	s.mu.Lock()
	p := s.clamp(EncParams{FPS: fps, Kbps: kbps, Output: s.params.Output})
	same := s.params == p
	running := s.enc != nil
	s.params = p
	s.mu.Unlock()
	if !same && running {
		s.restartEncoder()
	}
	s.sendInfo()
}

// setDisplay 切换采集的显示器：键鼠坐标、指针同步都跟着换。
func (s *Session) setDisplay(i int) {
	if i < 0 || i >= len(s.h.displays) {
		return
	}
	d := s.h.displays[i]
	s.mu.Lock()
	changed := s.params.Output != i
	s.params.Output = i
	s.rect = d.Rect
	s.params = s.clamp(s.params)
	running := s.enc != nil
	inj := s.inj
	s.mu.Unlock()
	if inj != nil {
		inj.SetRect(d.Rect)
	}
	if changed && running {
		s.restartEncoder()
	}
	s.sendInfo()
}

// onDesktop 在输入桌面或锁定状态变化（锁屏、解锁、UAC 弹窗）时调用。
func (s *Session) onDesktop(name string, locked bool) {
	s.mu.Lock()
	changed := s.desktop != name
	s.desktop = name
	running := s.enc != nil
	s.mu.Unlock()
	s.sendCtl(map[string]any{"t": "desktop", "name": name, "locked": locked || name != "Default", "agent": AgentMode})
	if !changed {
		return // 只是锁定状态变了，采集的桌面没变
	}
	if s.isFile() || !running || s.h.cfg.Source == "test" {
		return
	}
	if AgentMode {
		s.restartEncoder() // 采集进程要在新桌面上重新启动
	} else if name != "Default" {
		s.sendCtl(map[string]any{"t": "error", "msg": "电脑进入了锁屏或 UAC 安全桌面。被控端以系统服务运行（zhichi-host -install）后才能看到并操作这些界面。"})
	}
}

// clamp 把帧率限制在显示器刷新率以内（采集不到更多帧），码率限制在 0.5–80 Mbps。调用方持有 s.mu。
func (s *Session) clamp(p EncParams) EncParams {
	maxFPS := 240
	if s.h.cfg.Source != "test" {
		maxFPS = max(s.h.display(p.Output).Hz, 30)
	}
	return EncParams{FPS: min(max(p.FPS, 10), maxFPS), Kbps: min(max(p.Kbps, 500), 80000), Output: p.Output}
}

func (s *Session) statsLoop(stop chan struct{}) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	last := s.sent.Load()
	start, warned := time.Now(), false
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			n := s.sent.Load()
			// 锁屏时普通进程拿不到帧，ffmpeg 不报错只是干等，这里主动告诉主控端
			if n == 0 && !warned && time.Since(start) > 6*time.Second {
				warned = true
				msg := "6 秒内没有采集到画面"
				if !AgentMode {
					msg += "：电脑可能处于锁屏或 UAC 安全桌面，被控端以系统服务运行（zhichi-host -install）后才能采集"
				}
				s.sendCtl(map[string]any{"t": "error", "msg": msg})
			}
			s.sendCtl(map[string]any{"t": "stat", "kbps": (n - last) * 8 / 2000})
			last = n
		}
	}
}

// cursorLoop 把电脑上的鼠标位置同步给主控端：触控板模式在手机上维护一个指针位置，
// 电脑本地有人动了鼠标时要跟上。主控端正在操作时不发，避免两边互相拉扯。
func (s *Session) cursorLoop(stop chan struct{}) {
	t := time.NewTicker(100 * time.Millisecond)
	defer t.Stop()
	lx, ly := int32(-1), int32(-1)
	var lr Rect
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			if time.Since(time.Unix(0, s.lastInput.Load())) < 300*time.Millisecond {
				continue
			}
			s.mu.Lock()
			r := s.rect
			s.mu.Unlock()
			x, y, ok := CursorPos()
			if !ok || (x == lx && y == ly && r == lr) || r.W() <= 1 || r.H() <= 1 {
				continue
			}
			lx, ly, lr = x, y, r
			if x < r.Left || x >= r.Right || y < r.Top || y >= r.Bottom {
				s.sendCtl(map[string]any{"t": "cursor", "in": false})
				continue
			}
			s.sendCtl(map[string]any{"t": "cursor", "in": true,
				"x": int64(x-r.Left) * 65535 / int64(r.W()-1), "y": int64(y-r.Top) * 65535 / int64(r.H()-1)})
		}
	}
}

func (s *Session) sendInfo() {
	s.mu.Lock()
	p, r, desk := s.params, s.rect, s.desktop
	audioOn := s.audio != nil
	s.mu.Unlock()
	ds := make([]map[string]any, 0, len(s.h.displays))
	for i, d := range s.h.displays {
		ds = append(ds, map[string]any{"i": i, "w": d.W(), "h": d.H(), "hz": d.Hz, "primary": d.Left == 0 && d.Top == 0})
	}
	s.sendCtl(map[string]any{
		"t": "info", "name": s.h.cfg.Name, "w": r.W(), "h": r.H(), "hz": s.h.display(p.Output).Hz,
		"fps": p.FPS, "kbps": p.Kbps, "enc": s.h.encoder, "capture": s.h.capture, "display": p.Output, "displays": ds,
		"source": s.h.cfg.Source, "inject": s.h.cfg.InjectEnabled(), "agent": AgentMode,
		"desktop": desk, "locked": s.h.isLocked(), "audio": audioOn, "purpose": s.purpose,
	})
}

// setAudio 开关电脑声音。
func (s *Session) setAudio(on bool) {
	s.mu.Lock()
	cur, trk, closed := s.audio, s.audioTrk, s.closed
	s.mu.Unlock()
	if closed || trk == nil || on == (cur != nil) {
		return
	}
	if !on {
		s.mu.Lock()
		s.audio = nil
		s.mu.Unlock()
		cur.Stop()
		s.sendInfo()
		return
	}
	a, err := StartAudio(s.h.cfg, func(pkt []byte) { trk.Write(pkt) }, func(err error) {
		s.sendCtl(map[string]any{"t": "error", "msg": "电脑声音中断：" + err.Error()})
	})
	if err != nil {
		log.Printf("会话 %s 声音: %v", s.sid, err)
		s.sendCtl(map[string]any{"t": "error", "msg": "无法采集电脑声音：" + err.Error()})
		return
	}
	s.mu.Lock()
	if s.closed || s.audio != nil {
		s.mu.Unlock()
		a.Stop()
		return
	}
	s.audio = a
	s.mu.Unlock()
	s.sendInfo()
}

// rtpStream 让多次重启的编码进程在接收端看起来是同一条连续的流：改画质要重启 ffmpeg，
// 新进程的序号和时间戳从随机值开始，不改写的话接收端会当成大段丢包或乱序。
type rtpStream struct {
	mu      sync.Mutex
	track   *webrtc.TrackLocalStaticRTP
	playout uint8 // playout-delay 扩展的 ID，0 表示对端不支持
	pkt     rtp.Packet
	gen     int
	seqOff  uint16
	tsOff   uint32
	lastSeq uint16
	lastTS  uint32
	lastAt  time.Time
}

func (r *rtpStream) write(gen int, pkt []byte) {
	if len(pkt) < 12 {
		return
	}
	be := binary.BigEndian
	seq, ts := be.Uint16(pkt[2:]), be.Uint32(pkt[4:])
	r.mu.Lock()
	defer r.mu.Unlock()
	if gen < r.gen { // 已经被替换的旧进程还没退干净
		return
	}
	if gen > r.gen {
		if r.gen > 0 {
			gap := uint32(time.Since(r.lastAt).Seconds()*90000) + 1
			r.seqOff = r.lastSeq + 1 - seq
			r.tsOff = r.lastTS + gap - ts
		}
		r.gen = gen
	}
	seq += r.seqOff
	ts += r.tsOff
	r.lastSeq, r.lastTS, r.lastAt = seq, ts, time.Now()
	be.PutUint16(pkt[2:], seq)
	be.PutUint32(pkt[4:], ts)
	if r.playout != 0 && r.pkt.Unmarshal(pkt) == nil {
		r.pkt.SetExtension(r.playout, []byte{0, 0, 0}) // min=0, max=0
		r.track.WriteRTP(&r.pkt)
		return
	}
	r.track.Write(pkt)
}

func (r *rtpStream) setPlayoutExt(id uint8) {
	r.mu.Lock()
	r.playout = id
	r.mu.Unlock()
}
