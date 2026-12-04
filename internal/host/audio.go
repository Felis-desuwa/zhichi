package host

import (
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os/exec"
	"strings"
	"sync"
)

// 电脑声音：WASAPI 回环采集（系统正在播放的声音）→ ffmpeg 编成 Opus → RTP → WebRTC 音频轨。

// pcmFormat 是采集到的原始音频格式。
type pcmFormat struct {
	Rate, Channels, Bits int
	Float                bool
}

func (f pcmFormat) ffmpegFormat() string {
	switch {
	case f.Float && f.Bits == 32:
		return "f32le"
	case f.Bits == 16:
		return "s16le"
	case f.Bits == 24:
		return "s24le"
	case f.Bits == 32:
		return "s32le"
	}
	return ""
}

// loopback 是一路正在运行的回环采集。
type loopback interface {
	Format() pcmFormat
	Stop()
}

type AudioStream struct {
	cap    loopback
	cmd    *exec.Cmd
	conn   *net.UDPConn
	pw     *io.PipeWriter
	stderr *tail
	done   chan struct{}
	once   sync.Once
}

// StartAudio 开始采集电脑声音，把 Opus RTP 包交给 sink。
func StartAudio(cfg *Config, sink func([]byte), onExit func(error)) (*AudioStream, error) {
	pr, pw := io.Pipe()
	capt, err := startLoopback(pw)
	if err != nil {
		pw.Close()
		return nil, err
	}
	f := capt.Format()
	ff := f.ffmpegFormat()
	if ff == "" {
		capt.Stop()
		pw.Close()
		return nil, fmt.Errorf("不支持的声音格式 %d 位", f.Bits)
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		capt.Stop()
		pw.Close()
		return nil, err
	}
	port := conn.LocalAddr().(*net.UDPAddr).Port
	cmd := exec.Command(cfg.FFmpeg, "-hide_banner", "-loglevel", "error",
		"-f", ff, "-ar", fmt.Sprint(f.Rate), "-ac", fmt.Sprint(f.Channels), "-i", "pipe:0",
		"-c:a", "libopus", "-b:a", "96k", "-ar", "48000", "-ac", "2",
		"-application", "lowdelay", "-frame_duration", "10",
		"-f", "rtp", "-payload_type", "111", fmt.Sprintf("rtp://127.0.0.1:%d?pkt_size=1200", port))
	hideWindow(cmd)
	a := &AudioStream{cap: capt, cmd: cmd, conn: conn, pw: pw, stderr: &tail{max: 2048}, done: make(chan struct{})}
	cmd.Stdin = pr
	cmd.Stderr = a.stderr
	if err := cmd.Start(); err != nil {
		capt.Stop()
		pw.Close()
		conn.Close()
		return nil, fmt.Errorf("启动 ffmpeg: %w", err)
	}
	log.Printf("声音开始: %s %dHz %d 声道", ff, f.Rate, f.Channels)
	go func() {
		buf := make([]byte, 1600)
		for {
			n, _, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			sink(buf[:n])
		}
	}()
	go func() {
		err := cmd.Wait()
		select {
		case <-a.done:
		default:
			msg := strings.TrimSpace(a.stderr.String())
			if msg == "" && err != nil {
				msg = err.Error()
			}
			log.Printf("声音编码退出: %s", msg)
			if onExit != nil {
				onExit(errors.New(msg))
			}
			a.Stop()
		}
	}()
	return a, nil
}

func (a *AudioStream) Stop() {
	a.once.Do(func() {
		close(a.done)
		a.cap.Stop()
		a.pw.Close()
		if a.cmd.Process != nil {
			a.cmd.Process.Kill()
		}
		a.conn.Close()
	})
}
