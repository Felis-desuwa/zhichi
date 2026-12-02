package host

import (
	"cmp"
	"encoding/binary"
	"encoding/json"
	"errors"
	"log"
	"regexp"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"

	"zhichi/internal/proto"
)

// playout-delay 扩展：告诉接收端「收到就显示，别为了平滑攒帧」（min=max=0）。
// iOS 原生 WebRTC 没有 jitterBufferTarget 可调，只能靠这个。
const playoutDelayURI = "http://www.webrtc.org/experiments/rtp-hdrext/playout-delay"

var playoutExtRe = regexp.MustCompile(`(?m)^a=extmap:(\d+)(?:/\w+)? ` + regexp.QuoteMeta(playoutDelayURI))

// H.264 的 SDP 参数。profile-level-id 写基线档兼容性最好；实际码流是 High 档，浏览器和 VideoToolbox 都能解。
const h264Fmtp = "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f"

// Session 是一个主控端的连接。
type Session struct {
	h       *Host
	sid     string
	mode    string
	ice     []proto.ICEServer
	nonce   string
	peer    string    // 主控端名字，如「iPhone」
	peerID  string    // 主控端安装 ID，同一台手机重连时用来替换旧会话
	want    EncParams // 主控端在 auth 里要求的画质，0 表示用配置默认值
	created time.Time

	rtp       rtpStream
	sent      atomic.Int64 // 累计发出的视频字节
	lastInput atomic.Int64 // 最近一次收到键鼠输入的时间（UnixNano）

	mu        sync.Mutex
	authed    bool
	pc        *webrtc.PeerConnection
	track     *webrtc.TrackLocalStaticRTP
	enc       *Encoder
	encGen    int
	params    EncParams
	inj       *Injector
	ctl       *webrtc.DataChannel
	remoteSet bool
	pending   []webrtc.ICECandidateInit
	closed    bool
	stopStats chan struct{}
}

func newAPI() (*webrtc.API, error) {
	m := &webrtc.MediaEngine{}
	if err := m.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{
			MimeType: webrtc.MimeTypeH264, ClockRate: 90000, SDPFmtpLine: h264Fmtp,
			RTCPFeedback: []webrtc.RTCPFeedback{{Type: "goog-remb"}, {Type: "ccm", Parameter: "fir"}, {Type: "nack"}, {Type: "nack", Parameter: "pli"}, {Type: "transport-cc"}},
		},
		PayloadType: 102,
	}, webrtc.RTPCodecTypeVideo); err != nil {
		return nil, err
	}
	if err := m.RegisterHeaderExtension(webrtc.RTPHeaderExtensionCapability{URI: playoutDelayURI}, webrtc.RTPCodecTypeVideo); err != nil {
		return nil, err
	}
	ir := &interceptor.Registry{}
	// NACK 重传、RTCP 报告、TWCC：中转链路丢包时靠这些恢复
	if err := webrtc.RegisterDefaultInterceptors(m, ir); err != nil {
		return nil, err
	}
	return webrtc.NewAPI(webrtc.WithMediaEngine(m), webrtc.WithInterceptorRegistry(ir)), nil
}

func iceConfig(mode string, servers []proto.ICEServer) webrtc.Configuration {
	cfg := webrtc.Configuration{}
	if mode == proto.ModeLAN {
		return cfg // 仅局域网：不用 STUN/TURN，只有本机地址候选
	}
	for _, s := range servers {
		cfg.ICEServers = append(cfg.ICEServers, webrtc.ICEServer{URLs: s.URLs, Username: s.Username, Credential: s.Credential})
	}
	return cfg
}

// start 在认证通过后建立 PeerConnection 并发出 offer。
func (s *Session) start() error {
	api, err := newAPI()
	if err != nil {
		return err
	}
	pc, err := api.NewPeerConnection(iceConfig(s.mode, s.ice))
	if err != nil {
		return err
	}
	track, err := webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000, SDPFmtpLine: h264Fmtp},
		"video", "zhichi")
	if err != nil {
		pc.Close()
		return err
	}
	sender, err := pc.AddTrack(track)
	if err != nil {
		pc.Close()
		return err
	}
	go func() { // 读走 RTCP，拦截器才能处理 NACK
		buf := make([]byte, 1500)
		for {
			if _, _, err := sender.Read(buf); err != nil {
				return
			}
		}
	}()

	// input：可靠有序，按键、点击、文字、控制消息；move：不重传，只放绝对坐标移动
	ordered, unordered, zero := true, false, uint16(0)
	ctl, err := pc.CreateDataChannel("input", &webrtc.DataChannelInit{Ordered: &ordered})
	if err != nil {
		pc.Close()
		return err
	}
	move, err := pc.CreateDataChannel("move", &webrtc.DataChannelInit{Ordered: &unordered, MaxRetransmits: &zero})
	if err != nil {
		pc.Close()
		return err
	}

	s.mu.Lock()
	s.pc, s.track, s.ctl = pc, track, ctl
	s.rtp.track = track
	s.params = s.clamp(EncParams{FPS: cmp.Or(s.want.FPS, s.h.cfg.FPS), Kbps: cmp.Or(s.want.Kbps, s.h.cfg.BitrateKbps)})
	if s.h.cfg.InjectEnabled() {
		s.inj = NewInjector(s.h.rect)
	}
	s.mu.Unlock()

	onInput := func(msg webrtc.DataChannelMessage) {
		if msg.IsString {
			s.handleCtl(msg.Data)
		} else if s.inj != nil {
			s.lastInput.Store(time.Now().UnixNano())
			s.inj.Handle(msg.Data)
		}
	}
	ctl.OnMessage(onInput)
	move.OnMessage(onInput)
	ctl.OnOpen(func() { s.sendInfo() })

	pc.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c == nil {
			return
		}
		b, _ := json.Marshal(c.ToJSON())
		s.h.send(proto.Msg{T: proto.TCand, SID: s.sid, Cand: b})
	})
	pc.OnConnectionStateChange(func(st webrtc.PeerConnectionState) {
		log.Printf("会话 %s: %s", s.sid, st)
		switch st {
		case webrtc.PeerConnectionStateConnected:
			s.onConnected()
		case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed:
			s.close("连接" + st.String())
		}
	})

	offer, err := pc.CreateOffer(nil)
	if err != nil {
		pc.Close()
		return err
	}
	if err := pc.SetLocalDescription(offer); err != nil {
		pc.Close()
		return err
	}
	fp := proto.Fingerprint(offer.SDP)
	if fp == "" {
		pc.Close()
		return errors.New("offer 里没有 DTLS 指纹")
	}
	s.h.send(proto.Msg{T: proto.TOffer, SID: s.sid, SDP: offer.SDP, MAC: proto.Sign(s.h.key, "offer", s.sid, s.nonce, fp)})
	return nil
}

// answer 校验主控端对其 DTLS 指纹的签名，防止服务器中间人替换。
func (s *Session) answer(sdp, mac string) error {
	fp := proto.Fingerprint(sdp)
	if fp == "" || !proto.Verify(s.h.key, mac, "answer", s.sid, s.nonce, fp) {
		return errors.New("answer 签名校验失败")
	}
	s.mu.Lock()
	pc := s.pc
	s.mu.Unlock()
	if pc == nil {
		return errors.New("会话未就绪")
	}
	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: sdp}); err != nil {
		return err
	}
	if m := playoutExtRe.FindStringSubmatch(sdp); m != nil {
		id, _ := strconv.Atoi(m[1])
		s.rtp.setPlayoutExt(uint8(id))
	}
	s.mu.Lock()
	s.remoteSet = true
	pending := s.pending
	s.pending = nil
	s.mu.Unlock()
	for _, c := range pending {
		pc.AddICECandidate(c)
	}
	return nil
}

func (s *Session) addCandidate(raw json.RawMessage) {
	var c webrtc.ICECandidateInit
	if json.Unmarshal(raw, &c) != nil {
		return
	}
	s.mu.Lock()
	if !s.remoteSet || s.pc == nil {
		s.pending = append(s.pending, c)
		s.mu.Unlock()
		return
	}
	pc := s.pc
	s.mu.Unlock()
	pc.AddICECandidate(c)
}

func (s *Session) onConnected() {
	s.mu.Lock()
	if s.enc != nil || s.closed {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	if err := s.restartEncoder(); err != nil {
		return
	}
	s.h.updateNotice()
	s.mu.Lock()
	if s.stopStats == nil && !s.closed {
		s.stopStats = make(chan struct{})
		go s.statsLoop(s.stopStats)
		if s.inj != nil {
			go s.cursorLoop(s.stopStats)
		}
	}
	s.mu.Unlock()
}

// restartEncoder 按当前参数（重新）启动编码进程。
func (s *Session) restartEncoder() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("会话已结束")
	}
	old := s.enc
	s.enc = nil
	s.encGen++
	gen, p := s.encGen, s.params
	s.mu.Unlock()
	if old != nil {
		old.Stop()
	}

	enc, err := StartEncoder(s.h.cfg, s.h.encoder, p, func(pkt []byte) {
		s.sent.Add(int64(len(pkt)))
		s.rtp.write(gen, pkt)
	}, func(err error) {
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

// setQuality 改帧率和码率。ffmpeg 子进程不支持中途改参数，只能重启，画面会停顿约半秒。
func (s *Session) setQuality(fps, kbps int) {
	p := s.clamp(EncParams{FPS: fps, Kbps: kbps})
	s.mu.Lock()
	same := s.params == p
	running := s.enc != nil
	s.params = p
	s.mu.Unlock()
	if !same && running {
		s.restartEncoder()
	}
	s.sendInfo()
}

// clamp 把帧率限制在显示器刷新率以内（采集不到更多帧），码率限制在 0.5–80 Mbps。
func (s *Session) clamp(p EncParams) EncParams {
	maxFPS := 240
	if s.h.cfg.Source != "test" {
		maxFPS = max(s.h.hz, 30)
	}
	return EncParams{FPS: min(max(p.FPS, 10), maxFPS), Kbps: min(max(p.Kbps, 500), 80000)}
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
			// 锁屏时 DXGI 桌面复制拿不到帧，ffmpeg 不报错只是干等，这里主动告诉主控端
			if n == 0 && !warned && time.Since(start) > 6*time.Second {
				warned = true
				s.sendCtl(map[string]any{"t": "error", "msg": "6 秒内没有采集到画面：电脑可能处于锁屏或 UAC 安全桌面，当前版本还不能采集这两种画面（M3 改为系统服务后支持）"})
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
	r := s.h.rect
	lx, ly := int32(-1), int32(-1)
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			if time.Since(time.Unix(0, s.lastInput.Load())) < 300*time.Millisecond {
				continue
			}
			x, y, ok := CursorPos()
			if !ok || (x == lx && y == ly) || r.W() <= 1 || r.H() <= 1 {
				continue
			}
			lx, ly = x, y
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
	r := s.h.rect
	s.mu.Lock()
	p := s.params
	s.mu.Unlock()
	s.sendCtl(map[string]any{
		"t": "info", "name": s.h.cfg.Name, "w": r.W(), "h": r.H(), "hz": s.h.hz,
		"fps": p.FPS, "kbps": p.Kbps, "enc": s.h.encoder,
		"source": s.h.cfg.Source, "inject": s.h.cfg.InjectEnabled(),
	})
}

func (s *Session) sendCtl(v any) {
	s.mu.Lock()
	ctl := s.ctl
	s.mu.Unlock()
	if ctl == nil || ctl.ReadyState() != webrtc.DataChannelStateOpen {
		return
	}
	b, _ := json.Marshal(v)
	ctl.SendText(string(b))
}

func (s *Session) handleCtl(data []byte) {
	var m struct {
		T    string  `json:"t"`
		TS   float64 `json:"ts"`
		FPS  int     `json:"fps"`
		Kbps int     `json:"kbps"`
	}
	if json.Unmarshal(data, &m) != nil {
		return
	}
	switch m.T {
	case "ping":
		s.sendCtl(map[string]any{"t": "pong", "ts": m.TS})
	case "quality":
		go s.setQuality(m.FPS, m.Kbps)
	case "bye":
		go s.close("对方断开")
	}
}

func (s *Session) close(reason string) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	enc, inj, pc, stop := s.enc, s.inj, s.pc, s.stopStats
	s.mu.Unlock()

	if stop != nil {
		close(stop)
	}
	// 先在数据通道里说一声，主控端据此判断是对方主动结束而不是网络断了，不去自动重连
	s.sendCtl(map[string]any{"t": "bye", "msg": reason})
	if enc != nil {
		enc.Stop()
	}
	if inj != nil {
		inj.ReleaseAll()
	}
	if pc != nil {
		time.Sleep(60 * time.Millisecond) // 让上面的 bye 发出去
		pc.Close()
	}
	s.h.removeSession(s.sid)
	s.h.send(proto.Msg{T: proto.TBye, SID: s.sid, Err: reason})
	log.Printf("会话 %s 结束: %s", s.sid, reason)
}

// streaming 表示正在推流（用于被控提示条）。
func (s *Session) streaming() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.enc != nil && !s.closed
}

// active 表示会话已连上或已在推流。
func (s *Session) active() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.enc != nil || (s.pc != nil && s.pc.ConnectionState() == webrtc.PeerConnectionStateConnected)
}

func (s *Session) connected() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pc != nil && s.pc.ConnectionState() == webrtc.PeerConnectionStateConnected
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
	if gen < r.gen { // 已经被替换的旧进程还没退干净
		r.mu.Unlock()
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
	track := r.track
	be.PutUint16(pkt[2:], seq)
	be.PutUint32(pkt[4:], ts)
	if r.playout != 0 && r.pkt.Unmarshal(pkt) == nil {
		r.pkt.SetExtension(r.playout, []byte{0, 0, 0}) // min=0, max=0
		track.WriteRTP(&r.pkt)
		r.mu.Unlock()
		return
	}
	r.mu.Unlock()
	track.Write(pkt)
}

func (r *rtpStream) setPlayoutExt(id uint8) {
	r.mu.Lock()
	r.playout = id
	r.mu.Unlock()
}
