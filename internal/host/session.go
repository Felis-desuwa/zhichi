package host

import (
	"encoding/json"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/webrtc/v4"

	"zhichi/internal/proto"
)

// H.264 的 SDP 参数。profile-level-id 写基线档兼容性最好；实际码流是 High 档，浏览器和 VideoToolbox 都能解。
const h264Fmtp = "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f"

// Session 是一个主控端的连接。
type Session struct {
	h       *Host
	sid     string
	mode    string
	ice     []proto.ICEServer
	nonce   string
	peer    string
	created time.Time

	mu        sync.Mutex
	authed    bool
	pc        *webrtc.PeerConnection
	track     *webrtc.TrackLocalStaticRTP
	enc       *Encoder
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
	if s.h.cfg.InjectEnabled() {
		s.inj = NewInjector(s.h.rect)
	}
	s.mu.Unlock()

	onInput := func(msg webrtc.DataChannelMessage) {
		if msg.IsString {
			s.handleCtl(msg.Data)
		} else if s.inj != nil {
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
	track := s.track
	s.mu.Unlock()

	enc, err := StartEncoder(s.h.cfg, s.h.encoder, track, func(err error) {
		s.sendCtl(map[string]any{"t": "error", "msg": err.Error()})
	})
	if err != nil {
		log.Printf("会话 %s 编码失败: %v", s.sid, err)
		s.sendCtl(map[string]any{"t": "error", "msg": err.Error()})
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		enc.Stop()
		return
	}
	s.enc = enc
	s.stopStats = make(chan struct{})
	stop := s.stopStats
	s.mu.Unlock()
	go s.statsLoop(enc, stop)
}

func (s *Session) statsLoop(enc *Encoder, stop chan struct{}) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	last := enc.Bytes()
	start, warned := time.Now(), false
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			n := enc.Bytes()
			// 锁屏时 DXGI 桌面复制拿不到帧，ffmpeg 不报错只是干等，这里主动告诉主控端
			if n == 0 && !warned && time.Since(start) > 6*time.Second {
				warned = true
				s.sendCtl(map[string]any{"t": "error", "msg": "6 秒内没有采集到画面：电脑可能处于锁屏或 UAC 安全桌面，M1 版本还不能采集这两种画面（M3 改为系统服务后支持）"})
			}
			s.sendCtl(map[string]any{"t": "stat", "kbps": (n - last) * 8 / 2000})
			last = n
		}
	}
}

func (s *Session) sendInfo() {
	r := s.h.rect
	s.sendCtl(map[string]any{
		"t": "info", "name": s.h.cfg.Name, "w": r.W(), "h": r.H(),
		"fps": s.h.cfg.FPS, "kbps": s.h.cfg.BitrateKbps, "enc": s.h.encoder,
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
		T  string  `json:"t"`
		TS float64 `json:"ts"`
	}
	if json.Unmarshal(data, &m) != nil {
		return
	}
	switch m.T {
	case "ping":
		s.sendCtl(map[string]any{"t": "pong", "ts": m.TS})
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
	if enc != nil {
		enc.Stop()
	}
	if inj != nil {
		inj.ReleaseAll()
	}
	if pc != nil {
		pc.Close()
	}
	s.h.removeSession(s.sid)
	s.h.send(proto.Msg{T: proto.TBye, SID: s.sid, Err: reason})
	log.Printf("会话 %s 结束: %s", s.sid, reason)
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
