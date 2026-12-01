// zhichi-probe 是无界面的测试主控端：按真实流程连上被控端，统计收到的画面，验证链路和中转。
//
//	zhichi-probe -server wss://域名/ws -token 口令 -device 设备ID -password 设备密码 -mode relay
//
// 只收画面、只发 ping，不会动被控端的键鼠。成功时退出码 0。
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"sync/atomic"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/webrtc/v4"

	"zhichi/internal/proto"
	"zhichi/internal/sigclient"
)

func main() {
	server := flag.String("server", "", "信令地址，如 wss://域名/ws")
	token := flag.String("token", os.Getenv("ZHICHI_TOKEN"), "服务器口令（也可用环境变量 ZHICHI_TOKEN）")
	device := flag.String("device", "", "设备 ID，留空则连第一台在线设备")
	password := flag.String("password", os.Getenv("ZHICHI_PASSWORD"), "设备密码（也可用环境变量 ZHICHI_PASSWORD）")
	mode := flag.String("mode", proto.ModeAuto, "线路：auto | relay | lan")
	dur := flag.Duration("t", 8*time.Second, "收流时长")
	flag.Parse()
	if *server == "" || *token == "" || *password == "" {
		flag.Usage()
		os.Exit(2)
	}

	ctx, cancel := context.WithTimeout(context.Background(), *dur+30*time.Second)
	defer cancel()
	t0 := time.Now()
	step := func(s string) { log.Printf("[%5d ms] %s", time.Since(t0).Milliseconds(), s) }

	c, err := sigclient.Dial(ctx, *server, proto.Msg{Role: proto.RoleViewer, Token: *token, Name: "zhichi-probe"})
	if err != nil {
		log.Fatalf("登录服务器: %v", err)
	}
	defer c.Close()
	step("已登录服务器")

	var key []byte
	var sid, nonce string
	var pc *webrtc.PeerConnection
	var pending []webrtc.ICECandidateInit
	var packets, frames, bytes atomic.Int64
	var firstFrame atomic.Int64
	connected := make(chan struct{})
	var connOnce, pongOnce atomic.Bool
	var pongRTT atomic.Int64
	pongCh := make(chan struct{})

	connect := func(id string) {
		k, err := proto.DeriveKey(id, *password)
		if err != nil {
			log.Fatal(err)
		}
		key = k
		c.Send(proto.Msg{T: proto.TConnect, ID: id, Mode: *mode})
		step("请求连接 " + id + "，模式 " + *mode)
	}
	if *device != "" {
		connect(*device)
	}

	var ice []proto.ICEServer
	for pc == nil || !connOnce.Load() {
		var m proto.Msg
		select {
		case m = <-c.In:
		case <-c.Done():
			log.Fatal("信令断开")
		case <-ctx.Done():
			log.Fatal("超时，没能建立连接")
		}
		switch m.T {
		case proto.TDevices:
			if key == nil {
				if len(m.Devices) == 0 {
					log.Fatal("没有在线设备")
				}
				connect(m.Devices[0].ID)
			}
		case proto.TError:
			log.Fatalf("服务器: %s", m.Err)
		case proto.TSession:
			sid, ice = m.SID, m.ICE
			step("会话 " + sid)
		case proto.TChallenge:
			nonce = m.Nonce
			c.Send(proto.Msg{T: proto.TAuth, SID: sid, Proof: proto.Sign(key, "auth", sid, nonce)})
			step("已发送认证")
		case proto.TDeny:
			log.Fatalf("被拒绝: %s", m.Err)
		case proto.TBye:
			log.Fatalf("会话结束: %s", m.Err)
		case proto.TCand:
			var ci webrtc.ICECandidateInit
			json.Unmarshal(m.Cand, &ci)
			if pc != nil && pc.RemoteDescription() != nil {
				pc.AddICECandidate(ci)
			} else {
				pending = append(pending, ci)
			}
		case proto.TOffer:
			fp := proto.Fingerprint(m.SDP)
			if !proto.Verify(key, m.MAC, "offer", sid, nonce, fp) {
				log.Fatal("offer 签名校验失败")
			}
			step("offer 签名校验通过")
			pc = newPC(*mode, ice, &packets, &frames, &bytes, &firstFrame, t0)
			pc.OnICECandidate(func(ci *webrtc.ICECandidate) {
				if ci != nil {
					b, _ := json.Marshal(ci.ToJSON())
					c.Send(proto.Msg{T: proto.TCand, SID: sid, Cand: b})
				}
			})
			pc.OnConnectionStateChange(func(s webrtc.PeerConnectionState) {
				step("连接状态 " + s.String())
				if s == webrtc.PeerConnectionStateConnected && connOnce.CompareAndSwap(false, true) {
					close(connected)
				}
				if s == webrtc.PeerConnectionStateFailed {
					log.Fatal("ICE 失败：网络打不通")
				}
			})
			pc.OnDataChannel(func(dc *webrtc.DataChannel) {
				if dc.Label() != "input" {
					return
				}
				dc.OnOpen(func() {
					step("数据通道已打开")
					dc.SendText(fmt.Sprintf(`{"t":"ping","ts":%d}`, time.Now().UnixMicro()))
				})
				dc.OnMessage(func(msg webrtc.DataChannelMessage) {
					var v struct {
						T   string `json:"t"`
						TS  int64  `json:"ts"`
						Msg string `json:"msg"`
					}
					json.Unmarshal(msg.Data, &v)
					switch v.T {
					case "pong":
						pongRTT.Store(time.Now().UnixMicro() - v.TS)
						if pongOnce.CompareAndSwap(false, true) {
							close(pongCh)
						}
					case "error":
						log.Printf("被控端错误: %s", v.Msg)
					case "info":
						step("被控端信息 " + string(msg.Data))
					}
				})
			})
			if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: m.SDP}); err != nil {
				log.Fatal(err)
			}
			for _, ci := range pending {
				pc.AddICECandidate(ci)
			}
			ans, err := pc.CreateAnswer(nil)
			if err != nil {
				log.Fatal(err)
			}
			pc.SetLocalDescription(ans)
			c.Send(proto.Msg{T: proto.TAnswer, SID: sid, SDP: ans.SDP, MAC: proto.Sign(key, "answer", sid, nonce, proto.Fingerprint(ans.SDP))})
			step("已回 answer")
		}
		if pc != nil {
			select {
			case <-connected:
			case <-time.After(100 * time.Millisecond):
			}
		}
	}

	select {
	case <-pongCh:
	case <-time.After(5 * time.Second):
	}
	time.Sleep(*dur)

	local, remote := "?", "?"
	if pair, err := pc.SCTP().Transport().ICETransport().GetSelectedCandidatePair(); err == nil && pair != nil {
		local, remote = pair.Local.Typ.String(), pair.Remote.Typ.String()
	}
	pc.Close()
	secs := dur.Seconds()
	res := map[string]any{
		"mode": *mode, "local_candidate": local, "remote_candidate": remote,
		"first_frame_ms": firstFrame.Load(), "packets": packets.Load(), "frames": frames.Load(),
		"fps": float64(frames.Load()) / secs, "mbps": float64(bytes.Load()) * 8 / secs / 1e6,
		"datachannel_rtt_ms": float64(pongRTT.Load()) / 1000,
	}
	b, _ := json.MarshalIndent(res, "", "  ")
	fmt.Println(string(b))
	if frames.Load() == 0 {
		os.Exit(1)
	}
	if *mode == proto.ModeRelay && local != "relay" && remote != "relay" {
		log.Print("警告：要求中转，但选中的候选不是 relay")
		os.Exit(1)
	}
}

func newPC(mode string, ice []proto.ICEServer, packets, frames, bytes, firstFrame *atomic.Int64, t0 time.Time) *webrtc.PeerConnection {
	m := &webrtc.MediaEngine{}
	if err := m.RegisterDefaultCodecs(); err != nil {
		log.Fatal(err)
	}
	ir := &interceptor.Registry{}
	webrtc.RegisterDefaultInterceptors(m, ir)
	api := webrtc.NewAPI(webrtc.WithMediaEngine(m), webrtc.WithInterceptorRegistry(ir))
	cfg := webrtc.Configuration{}
	if mode != proto.ModeLAN {
		for _, s := range ice {
			cfg.ICEServers = append(cfg.ICEServers, webrtc.ICEServer{URLs: s.URLs, Username: s.Username, Credential: s.Credential})
		}
	}
	if mode == proto.ModeRelay {
		cfg.ICETransportPolicy = webrtc.ICETransportPolicyRelay
	}
	pc, err := api.NewPeerConnection(cfg)
	if err != nil {
		log.Fatal(err)
	}
	pc.OnTrack(func(tr *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		log.Printf("收到视频轨 %s", tr.Codec().MimeType)
		for {
			p, _, err := tr.ReadRTP()
			if err != nil {
				return
			}
			packets.Add(1)
			bytes.Add(int64(len(p.Payload)))
			if p.Marker {
				if frames.Add(1) == 1 {
					firstFrame.Store(time.Since(t0).Milliseconds())
				}
			}
		}
	})
	return pc
}
