// zhichi-probe 是无界面的测试主控端：按真实流程连上被控端，统计收到的画面，验证链路和中转。
//
//	zhichi-probe -server wss://域名/ws -token 口令 -device 设备ID -password 设备密码 -mode relay
//
// 只收画面、只发 ping，不会动被控端的键鼠。成功时退出码 0。
package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media/h264writer"

	"zhichi/internal/proto"
	"zhichi/internal/sigclient"
)

func main() {
	server := flag.String("server", "", "信令地址，如 wss://域名/ws")
	token := flag.String("token", os.Getenv("ZHICHI_TOKEN"), "服务器口令（也可用环境变量 ZHICHI_TOKEN）")
	device := flag.String("device", "", "设备 ID，留空则连第一台在线设备")
	password := flag.String("password", os.Getenv("ZHICHI_PASSWORD"), "设备密码（也可用环境变量 ZHICHI_PASSWORD）")
	mode := flag.String("mode", proto.ModeAuto, "线路：auto | relay | lan")
	keyB64 := flag.String("key", os.Getenv("ZHICHI_KEY"), "直接给派生好的设备密钥（base64，代替 -password，也可用环境变量 ZHICHI_KEY）")
	dur := flag.Duration("t", 8*time.Second, "收流时长")
	lsPath := flag.String("ls", "", "文件模式：列出被控端目录（\"/\" 表示常用位置）")
	getPath := flag.String("get", "", "文件模式：下载被控端文件")
	outPath := flag.String("out", "", "配合 -get：保存到本地的路径（已存在的半截文件会续传）")
	putPath := flag.String("put", "", "文件模式：把本地文件上传到被控端的「下载/咫尺远程」")
	dumpPath := flag.String("dump", "", "把收到的视频存成 H.264 文件，用来检查画面内容")
	tapKeys := flag.String("tap", "", "连上后依次按这些键（十六进制扫描码，逗号分隔，如 01 表示 Esc），测试键鼠注入")
	ctlJSON := flag.String("ctl", "", "连上后在控制通道发一条 JSON（如 {\"t\":\"power\",\"op\":\"cancel\"}），打印 3 秒内的回复")
	flag.Parse()
	fileMode := *lsPath != "" || *getPath != "" || *putPath != ""
	if *server == "" || *token == "" || (*password == "" && *keyB64 == "") {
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
	fileOpen := make(chan struct{})
	var fileDC, inputDC *webrtc.DataChannel

	connect := func(id string) {
		if *keyB64 != "" {
			k, err := base64.StdEncoding.DecodeString(*keyB64)
			if err != nil || len(k) != 32 {
				log.Fatal("-key 不是有效的密钥")
			}
			key = k
		} else {
			k, err := proto.DeriveKey(id, *password)
			if err != nil {
				log.Fatal(err)
			}
			key = k
		}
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
			purpose := ""
			if fileMode {
				purpose = proto.PurposeFile
			}
			c.Send(proto.Msg{T: proto.TAuth, SID: sid, Proof: proto.Sign(key, "auth", sid, nonce), Purpose: purpose})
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
			dumpFile = *dumpPath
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
				if dc.Label() == "file" {
					fileDC = dc
					dc.OnOpen(func() { close(fileOpen) })
					return
				}
				if dc.Label() != "input" {
					return
				}
				inputDC = dc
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
					default:
						if *ctlJSON != "" {
							step("控制通道回复 " + string(msg.Data))
						}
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
	if *tapKeys != "" {
		for _, k := range strings.Split(*tapKeys, ",") {
			sc, err := strconv.ParseUint(strings.TrimSpace(k), 16, 16)
			if err != nil {
				log.Fatalf("-tap: %v", err)
			}
			for _, down := range []byte{1, 0} {
				inputDC.Send([]byte{5, byte(sc), byte(sc >> 8), down})
				time.Sleep(60 * time.Millisecond)
			}
		}
		step("已按键 " + *tapKeys)
		if *ctlJSON == "" {
			time.Sleep(time.Second)
			pc.Close()
			return
		}
	}
	if *ctlJSON != "" {
		for _, m := range strings.Split(*ctlJSON, "||") { // 多条消息用 || 分开
			inputDC.SendText(m)
			time.Sleep(300 * time.Millisecond)
		}
		time.Sleep(3 * time.Second)
		log.Printf("3 秒内收到音频包 %d 个", audioPackets.Load())
		pc.Close()
		return
	}
	if fileMode {
		select {
		case <-fileOpen:
		case <-time.After(5 * time.Second):
			log.Fatal("文件通道没有打开")
		}
		err := runFileOps(fileDC, *lsPath, *getPath, *outPath, *putPath, step)
		pc.Close()
		if err != nil {
			log.Fatal(err)
		}
		return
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

var audioPackets atomic.Int64

// dumpFile 非空时把视频写成 H.264 裸流
var dumpFile string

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
		log.Printf("收到%s轨 %s", map[bool]string{true: "音频", false: "视频"}[tr.Kind() == webrtc.RTPCodecTypeAudio], tr.Codec().MimeType)
		if tr.Kind() == webrtc.RTPCodecTypeAudio {
			for {
				if _, _, err := tr.ReadRTP(); err != nil {
					return
				}
				audioPackets.Add(1)
			}
		}
		var w *h264writer.H264Writer
		if dumpFile != "" && tr.Kind() == webrtc.RTPCodecTypeVideo {
			var err error
			if w, err = h264writer.New(dumpFile); err != nil {
				log.Printf("-dump: %v", err)
			} else {
				defer w.Close()
			}
		}
		for {
			p, _, err := tr.ReadRTP()
			if err != nil {
				return
			}
			packets.Add(1)
			bytes.Add(int64(len(p.Payload)))
			if w != nil {
				w.WriteRTP(p)
			}
			if p.Marker {
				if frames.Add(1) == 1 {
					firstFrame.Store(time.Since(t0).Milliseconds())
				}
			}
		}
	})
	return pc
}
