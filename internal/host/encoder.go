package host

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// M1 的采集编码交给 FFmpeg 子进程：ddagrab（DXGI 桌面复制，帧留在显存）→ 硬件编码 → RTP 发到本机 UDP，
// 再原样转进 WebRTC 视频轨。M4 换成进程内原生模块后，这个文件整体替换。

var encoderOrder = []string{"h264_nvenc", "h264_amf", "h264_qsv", "libx264"}

// PickEncoder 按优先级试编一帧，返回第一个能用的编码器。
func PickEncoder(ffmpeg, want string) (string, error) {
	cands := encoderOrder
	if want != "" && want != "auto" {
		cands = []string{want}
	}
	var errs []string
	for _, enc := range cands {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		cmd := exec.CommandContext(ctx, ffmpeg, "-hide_banner", "-loglevel", "error", "-nostdin",
			"-f", "lavfi", "-i", "color=c=black:s=640x360:r=30", "-frames:v", "3",
			"-pix_fmt", pixFmtFor(enc), "-c:v", enc, "-f", "null", "-")
		hideWindow(cmd)
		out, err := cmd.CombinedOutput()
		cancel()
		if err == nil {
			return enc, nil
		}
		errs = append(errs, fmt.Sprintf("%s: %s", enc, firstLine(string(out), err)))
	}
	return "", errors.New("没有可用的编码器: " + strings.Join(errs, "; "))
}

func pixFmtFor(enc string) string {
	if enc == "h264_qsv" {
		return "nv12"
	}
	return "yuv420p"
}

func firstLine(s string, err error) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return err.Error()
	}
	if i := strings.IndexByte(s, '\n'); i > 0 {
		s = s[:i]
	}
	return s
}

// PickCapture 决定采集方式：优先 ddagrab（DXGI 桌面复制，帧留在显存，最快）；
// 虚拟机、没装显卡驱动的电脑建不了 D3D11 设备，自动退回 gdigrab（GDI 截屏，吃 CPU 但到处能用）。
func PickCapture(ffmpeg, want string) string {
	if want == "ddagrab" || want == "gdigrab" {
		return want
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffmpeg, "-hide_banner", "-loglevel", "error", "-nostdin",
		"-f", "lavfi", "-i", "ddagrab=output_idx=0:framerate=10", "-frames:v", "1", "-f", "null", "-")
	hideWindow(cmd)
	out, _ := cmd.CombinedOutput()
	if strings.Contains(string(out), "D3D11") {
		return "gdigrab"
	}
	return "ddagrab" // 其他错误（比如正好锁屏）不代表显卡不能用
}

// Encoder 是一路编码进程。
type Encoder struct {
	proc   proc
	conn   *net.UDPConn
	stderr *tail
	bytes  atomic.Int64
	done   chan struct{}
	once   sync.Once
}

// EncParams 是可以在会话中途调整的编码参数（改了要重启 ffmpeg）。
type EncParams struct {
	FPS    int
	Kbps   int
	Output int // 显示器序号，对应 ddagrab 的 output_idx
}

// execProc 把 exec.Cmd 包成 proc。
type execProc struct{ cmd *exec.Cmd }

func (p execProc) Wait() error { return p.cmd.Wait() }
func (p execProc) Kill() error { return p.cmd.Process.Kill() }

// StartEncoder 启动 ffmpeg，把每个 RTP 包交给 sink（sink 不能持有这块内存）。ffmpeg 意外退出时调用 onExit。
// desktop 是要采集的桌面（Default / Winlogon），只在 agent 模式下生效。
func StartEncoder(cfg *Config, enc, capture string, p EncParams, rect Rect, desktop string, sink func([]byte), onExit func(error)) (*Encoder, error) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return nil, err
	}
	conn.SetReadBuffer(8 << 20) // 4K 关键帧一次几百个包，缓冲给足避免本机丢包
	port := conn.LocalAddr().(*net.UDPAddr).Port

	args := ffmpegArgs(cfg, enc, capture, p, rect, port)
	e := &Encoder{conn: conn, stderr: &tail{max: 4096}, done: make(chan struct{})}
	if AgentMode && cfg.Source != "test" {
		pr, err := startOnDesktop(cfg.FFmpeg, args, desktop, e.stderr)
		if err != nil {
			conn.Close()
			return nil, fmt.Errorf("启动 ffmpeg: %w", err)
		}
		e.proc = pr
	} else {
		cmd := exec.Command(cfg.FFmpeg, args...)
		hideWindow(cmd)
		cmd.Stderr = e.stderr
		if err := cmd.Start(); err != nil {
			conn.Close()
			return nil, fmt.Errorf("启动 ffmpeg: %w", err)
		}
		e.proc = execProc{cmd}
	}
	log.Printf("编码开始: %s %s/%s 屏幕 %d 桌面 %s %dfps %dkbps", enc, cfg.Source, capture, p.Output, desktop, p.FPS, p.Kbps)

	go func() {
		buf := make([]byte, 1600)
		for {
			n, _, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			e.bytes.Add(int64(n))
			sink(buf[:n])
		}
	}()
	go func() {
		err := e.proc.Wait()
		select {
		case <-e.done: // 主动停止
		default:
			msg := strings.TrimSpace(e.stderr.String())
			if msg == "" && err != nil {
				msg = err.Error()
			}
			log.Printf("ffmpeg 退出: %s", msg)
			if onExit != nil {
				onExit(errors.New(explainFFmpeg(msg)))
			}
		}
		conn.Close()
	}()
	return e, nil
}

// Bytes 返回累计输出字节数，用于估算实际码率。
func (e *Encoder) Bytes() int64 { return e.bytes.Load() }

func (e *Encoder) Stop() {
	e.once.Do(func() {
		close(e.done)
		e.proc.Kill()
		e.conn.Close()
	})
}

func ffmpegArgs(cfg *Config, enc, capture string, p EncParams, rect Rect, port int) []string {
	fps, br := p.FPS, p.Kbps
	gop := fmt.Sprint(fps * cfg.GOPSeconds)
	rate := fmt.Sprintf("%dk", br)
	// 码率缓冲只留约 2 帧，避免编码器攒数据造成延迟
	bufsize := fmt.Sprintf("%dk", max(br*2/fps, 200))

	a := []string{"-hide_banner", "-loglevel", "warning", "-nostdin"}
	switch {
	case cfg.Source == "test":
		a = append(a, "-re", "-f", "lavfi", "-i", fmt.Sprintf("testsrc2=size=1920x1080:rate=%d", fps), "-pix_fmt", pixFmtFor(enc))
	case capture == "gdigrab":
		a = append(a, "-f", "gdigrab", "-framerate", fmt.Sprint(fps), "-draw_mouse", "1",
			"-offset_x", fmt.Sprint(rect.Left), "-offset_y", fmt.Sprint(rect.Top),
			"-video_size", fmt.Sprintf("%dx%d", rect.W(), rect.H()), "-i", "desktop",
			"-vf", "crop=trunc(iw/2)*2:trunc(ih/2)*2", "-pix_fmt", pixFmtFor(enc))
	default:
		a = append(a, "-f", "lavfi", "-i",
			fmt.Sprintf("ddagrab=output_idx=%d:framerate=%d:draw_mouse=1:dup_frames=1", p.Output, fps))
		switch enc {
		case "libx264":
			a = append(a, "-vf", "hwdownload,format=bgra,format=yuv420p")
		case "h264_qsv":
			a = append(a, "-vf", "hwmap=derive_device=qsv,format=qsv")
		}
	}
	switch enc {
	case "h264_nvenc":
		a = append(a, "-c:v", enc, "-preset", cfg.NVENCPreset, "-tune", "ull", "-zerolatency", "1", "-delay", "0",
			"-rc", "cbr", "-b:v", rate, "-maxrate", rate, "-bufsize", bufsize, "-g", gop, "-bf", "0",
			"-profile:v", "high", "-forced-idr", "1")
	case "h264_amf":
		a = append(a, "-c:v", enc, "-usage", "ultralowlatency", "-quality", "speed",
			"-rc", "cbr", "-b:v", rate, "-maxrate", rate, "-bufsize", bufsize, "-g", gop, "-bf", "0", "-profile:v", "high")
	case "h264_qsv":
		a = append(a, "-c:v", enc, "-preset", "veryfast", "-look_ahead", "0", "-async_depth", "1",
			"-b:v", rate, "-maxrate", rate, "-bufsize", bufsize, "-g", gop, "-bf", "0", "-profile:v", "high")
	default:
		a = append(a, "-c:v", "libx264", "-preset", "ultrafast", "-tune", "zerolatency",
			"-b:v", rate, "-maxrate", rate, "-bufsize", bufsize, "-g", gop, "-bf", "0", "-profile:v", "high")
	}
	return append(a,
		// 开头 3 秒每 1/4 秒一个关键帧：浏览器刚连上时可能丢掉第一帧，不必等满一个 GOP 才出画面
		"-force_key_frames", fmt.Sprintf("expr:lt(n,%d)*not(mod(n,%d))", fps*3, max(fps/4, 1)),
		"-bsf:v", "dump_extra=freq=keyframe", // 每个关键帧前都带 SPS/PPS，中途加入也能解码
		"-an", "-f", "rtp", "-payload_type", "96",
		fmt.Sprintf("rtp://127.0.0.1:%d?pkt_size=1200", port))
}

// explainFFmpeg 把常见错误翻成人话，原文附在后面。
func explainFFmpeg(msg string) string {
	switch {
	case strings.Contains(msg, "DuplicateOutput") || strings.Contains(msg, "ddagrab") && strings.Contains(msg, "Access"):
		return "无法采集桌面：电脑可能处于锁屏或 UAC 安全桌面（M3 改为系统服务后可用）。原始信息: " + msg
	case strings.Contains(msg, "output_idx") || strings.Contains(msg, "Failed to get output"):
		return "找不到指定的显示器，检查 output 配置。原始信息: " + msg
	}
	return msg
}

// tail 只保留最后 max 字节的输出。
type tail struct {
	mu  sync.Mutex
	buf []byte
	max int
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.max {
		t.buf = t.buf[len(t.buf)-t.max:]
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}
