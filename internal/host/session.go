package host

import (
	"cmp"
	"encoding/json"
	"errors"
	"log"
	"regexp"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/webrtc/v4"

	"zhichi/internal/proto"
)

// playout-delay 扩展：告诉接收端「收到就显示，别为了平滑攒帧」（min=max=0）。
// iOS 原生 WebRTC 没有 jitterBufferTarget 可调，只能靠这个。
const playoutDelayURI = "http://www.webrtc.org/experiments/rtp-hdrext/playout-delay"

var playoutExtRe = regexp.MustCompile(`(?m)^a=extmap:(\d+)(?:/\w+)? ` + regexp.QuoteMeta(playoutDelayURI))

// H.264 的 SDP 参数。profile-level-id 写基线档兼容性最好；实际码流是 High 档，浏览器和 VideoToolbox 都能解。
const h264Fmtp = "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f"

const opusFmtp = "minptime=10;useinbandfec=1;stereo=1;sprop-stereo=1"

// sessionOpts 是主控端随时可以改的会话选项（opts 消息）。
type sessionOpts struct {
	ViewOnly  bool `json:"view"`      // 观看模式：不接受键鼠
	Clip      bool `json:"clip"`      // 剪贴板同步
	Audio     bool `json:"audio"`     // 传电脑声音
	LockOnEnd bool `json:"lockOnEnd"` // 结束后锁屏
}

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
	purpose string    // "" = 远程桌面，"file" = 只传文件
	created time.Time

	rtp       rtpStream
	sent      atomic.Int64 // 累计发出的视频字节
	lastInput atomic.Int64 // 最近一次收到键鼠输入的时间（UnixNano）
	opts      atomic.Pointer[sessionOpts]

	mu        sync.Mutex
	authed    bool
	pc        *webrtc.PeerConnection
	track     *webrtc.TrackLocalStaticRTP
	audioTrk  *webrtc.TrackLocalStaticRTP
	audio     *AudioStream
	enc       *Encoder
	encGen    int
	encFails  []time.Time // 最近采集进程意外退出的时间
	params    EncParams
	rect      Rect   // 当前采集的显示器
	desktop   string // 当前输入桌面
	inj       *Injector
	ctl       *webrtc.DataChannel
	files     *fileSvc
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
	if err := m.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2, SDPFmtpLine: opusFmtp},
		PayloadType:        111,
	}, webrtc.RTPCodecTypeAudio); err != nil {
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

func (s *Session) isFile() bool { return s.purpose == proto.PurposeFile }

func (s *Session) getOpts() sessionOpts {
	if o := s.opts.Load(); o != nil {
		return *o
	}
	return sessionOpts{}
}

func addSendTrack(pc *webrtc.PeerConnection, codec webrtc.RTPCodecCapability, id string) (*webrtc.TrackLocalStaticRTP, error) {
	track, err := webrtc.NewTrackLocalStaticRTP(codec, id, "zhichi")
	if err != nil {
		return nil, err
	}
	sender, err := pc.AddTrack(track)
	if err != nil {
		return nil, err
	}
	go func() { // 读走 RTCP，拦截器才能处理 NACK
		buf := make([]byte, 1500)
		for {
			if _, _, err := sender.Read(buf); err != nil {
				return
			}
		}
	}()
	return track, nil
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
	fail := func(err error) error { pc.Close(); return err }

	var track, audioTrk *webrtc.TrackLocalStaticRTP
	if !s.isFile() {
		if track, err = addSendTrack(pc, webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000, SDPFmtpLine: h264Fmtp}, "video"); err != nil {
			return fail(err)
		}
		if audioTrk, err = addSendTrack(pc, webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2, SDPFmtpLine: opusFmtp}, "audio"); err != nil {
			return fail(err)
		}
	}

	// input：可靠有序，按键、点击、文字、控制消息；move：不重传，只放绝对坐标移动；file：文件传输
	ordered, unordered, zero := true, false, uint16(0)
	ctl, err := pc.CreateDataChannel("input", &webrtc.DataChannelInit{Ordered: &ordered})
	if err != nil {
		return fail(err)
	}
	move, err := pc.CreateDataChannel("move", &webrtc.DataChannelInit{Ordered: &unordered, MaxRetransmits: &zero})
	if err != nil {
		return fail(err)
	}
	fileDC, err := pc.CreateDataChannel("file", &webrtc.DataChannelInit{Ordered: &ordered})
	if err != nil {
		return fail(err)
	}

	d := s.h.display(s.h.cfg.Output)
	s.mu.Lock()
	s.pc, s.track, s.audioTrk, s.ctl = pc, track, audioTrk, ctl
	s.rtp.track = track
	s.rect, s.desktop = d.Rect, s.h.currentDesktop()
	s.params = s.clamp(EncParams{FPS: cmp.Or(s.want.FPS, s.h.cfg.FPS), Kbps: cmp.Or(s.want.Kbps, s.h.cfg.BitrateKbps), Output: s.h.cfg.Output})
	if s.h.cfg.InjectEnabled() {
		s.inj = NewInjector(d.Rect)
	}
	s.files = newFileSvc(s, fileDC)
	s.mu.Unlock()

	onInput := func(msg webrtc.DataChannelMessage) {
		if msg.IsString {
			s.handleCtl(msg.Data)
			return
		}
		if s.inj == nil || s.getOpts().ViewOnly || s.isFile() {
			return
		}
		s.lastInput.Store(time.Now().UnixNano())
		s.inj.Handle(msg.Data)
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
		return fail(err)
	}
	if err := pc.SetLocalDescription(offer); err != nil {
		return fail(err)
	}
	fp := proto.Fingerprint(offer.SDP)
	if fp == "" {
		return fail(errors.New("offer 里没有 DTLS 指纹"))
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
	if s.stopStats != nil || s.closed {
		s.mu.Unlock()
		return
	}
	s.stopStats = make(chan struct{})
	stop := s.stopStats
	s.mu.Unlock()
	if s.isFile() {
		s.h.updateNotice()
		return
	}
	if err := s.restartEncoder(); err != nil {
		return
	}
	s.h.updateNotice()
	go s.statsLoop(stop)
	if s.inj != nil {
		go s.cursorLoop(stop)
	}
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

func (s *Session) close(reason string) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	enc, inj, pc, stop, audio, files := s.enc, s.inj, s.pc, s.stopStats, s.audio, s.files
	s.mu.Unlock()

	if stop != nil {
		close(stop)
	}
	// 先在数据通道里说一声，主控端据此判断是对方主动结束而不是网络断了，不去自动重连
	s.sendCtl(map[string]any{"t": "bye", "msg": reason})
	if enc != nil {
		enc.Stop()
	}
	if audio != nil {
		audio.Stop()
	}
	if files != nil {
		files.stop()
	}
	if inj != nil {
		if s.getOpts().LockOnEnd && !s.isFile() && !s.h.otherStreaming(s) {
			inj.LockScreen()
		}
		inj.Close()
	}
	if pc != nil {
		time.Sleep(60 * time.Millisecond) // 让上面的 bye 发出去
		pc.Close()
	}
	s.h.removeSession(s.sid)
	s.h.send(proto.Msg{T: proto.TBye, SID: s.sid, Err: reason})
	log.Printf("会话 %s 结束: %s", s.sid, reason)
}

// streaming 表示正在推流或传文件（用于被控提示条）。
func (s *Session) streaming() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	if s.isFile() {
		return s.stopStats != nil
	}
	return s.enc != nil
}

// active 表示会话已连上或已在推流。
func (s *Session) active() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.enc != nil || s.stopStats != nil || (s.pc != nil && s.pc.ConnectionState() == webrtc.PeerConnectionStateConnected)
}

func (s *Session) connected() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pc != nil && s.pc.ConnectionState() == webrtc.PeerConnectionStateConnected
}
