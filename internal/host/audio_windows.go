//go:build windows

package host

import (
	"errors"
	"fmt"
	"io"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// WASAPI 回环采集：用共享模式打开默认播放设备，带 LOOPBACK 标志读出正在播放的混音。
// 没有声音播放时 WASAPI 不给数据，这里按时间补静音，保证 Opus 时间戳连续；
// 采集比实际时间超前太多时丢掉一些，避免延迟越积越大。

var (
	ole32                = windows.NewLazySystemDLL("ole32.dll")
	procCoInitializeEx   = ole32.NewProc("CoInitializeEx")
	procCoUninitialize   = ole32.NewProc("CoUninitialize")
	procCoCreateInstance = ole32.NewProc("CoCreateInstance")
	procCoTaskMemFree    = ole32.NewProc("CoTaskMemFree")

	clsidMMDeviceEnumerator = windows.GUID{Data1: 0xBCDE0395, Data2: 0xE52F, Data3: 0x467C, Data4: [8]byte{0x8E, 0x3D, 0xC4, 0x57, 0x92, 0x91, 0x69, 0x2E}}
	iidIMMDeviceEnumerator  = windows.GUID{Data1: 0xA95664D2, Data2: 0x9614, Data3: 0x4F35, Data4: [8]byte{0xA7, 0x46, 0xDE, 0x8D, 0xB6, 0x36, 0x17, 0xE6}}
	iidIAudioClient         = windows.GUID{Data1: 0x1CB9AD4C, Data2: 0xDBFA, Data3: 0x4C32, Data4: [8]byte{0xB1, 0x78, 0xC2, 0xF5, 0x68, 0xA7, 0x03, 0xB2}}
	iidIAudioCaptureClient  = windows.GUID{Data1: 0xC8ADBD64, Data2: 0xE71E, Data3: 0x48A0, Data4: [8]byte{0xA4, 0xDE, 0x18, 0x5C, 0x39, 0x5C, 0xD3, 0x17}}
	subtypeIEEEFloat        = windows.GUID{Data1: 0x00000003, Data2: 0x0000, Data3: 0x0010, Data4: [8]byte{0x80, 0x00, 0x00, 0xAA, 0x00, 0x38, 0x9B, 0x71}}
)

type waveFormatEx struct {
	FormatTag      uint16
	Channels       uint16
	SamplesPerSec  uint32
	AvgBytesPerSec uint32
	BlockAlign     uint16
	BitsPerSample  uint16
	Size           uint16
}

type wasapiLoopback struct {
	fmt  pcmFormat
	stop chan struct{}
	done chan struct{}
}

func (w *wasapiLoopback) Format() pcmFormat { return w.fmt }

func (w *wasapiLoopback) Stop() {
	select {
	case <-w.stop:
	default:
		close(w.stop)
	}
	<-w.done
}

func hrErr(what string, hr int32) error { return fmt.Errorf("%s 失败 0x%08x", what, uint32(hr)) }

// toPtr 把 COM 调用写出的地址转成指针（地址来自系统分配，不归 Go 管）。
func toPtr(u uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&u)) }

func startLoopback(out io.Writer) (loopback, error) {
	w := &wasapiLoopback{stop: make(chan struct{}), done: make(chan struct{})}
	ready := make(chan error, 1)
	go w.run(out, ready)
	if err := <-ready; err != nil {
		<-w.done
		return nil, err
	}
	return w, nil
}

func (w *wasapiLoopback) run(out io.Writer, ready chan<- error) {
	defer close(w.done)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	procCoInitializeEx.Call(0, 0) // COINIT_MULTITHREADED
	defer procCoUninitialize.Call()

	var enum, dev, client, capture unsafe.Pointer
	defer func() {
		for _, p := range []unsafe.Pointer{capture, client, dev, enum} {
			if p != nil {
				vcall(p, 2)
			}
		}
	}()
	if hr, _, _ := procCoCreateInstance.Call(uintptr(unsafe.Pointer(&clsidMMDeviceEnumerator)), 0, 0x17, uintptr(unsafe.Pointer(&iidIMMDeviceEnumerator)), uintptr(unsafe.Pointer(&enum))); int32(hr) < 0 {
		ready <- hrErr("创建音频设备枚举器", int32(hr))
		return
	}
	if hr := vcall(enum, 4, 0, 0, uintptr(unsafe.Pointer(&dev))); hr < 0 { // GetDefaultAudioEndpoint(eRender, eConsole)
		ready <- errors.New("电脑没有可用的播放设备")
		return
	}
	if hr := vcall(dev, 3, uintptr(unsafe.Pointer(&iidIAudioClient)), 0x17, 0, uintptr(unsafe.Pointer(&client))); hr < 0 { // Activate
		ready <- hrErr("打开播放设备", hr)
		return
	}
	var wfxAddr uintptr
	if hr := vcall(client, 8, uintptr(unsafe.Pointer(&wfxAddr))); hr < 0 { // GetMixFormat
		ready <- hrErr("读取声音格式", hr)
		return
	}
	defer procCoTaskMemFree.Call(wfxAddr)
	wfx := (*waveFormatEx)(toPtr(wfxAddr))
	f := pcmFormat{Rate: int(wfx.SamplesPerSec), Channels: int(wfx.Channels), Bits: int(wfx.BitsPerSample), Float: wfx.FormatTag == 3}
	if wfx.FormatTag == 0xFFFE && wfx.Size >= 22 {
		// WAVEFORMATEXTENSIBLE 是按 1 字节对齐的：SubFormat 在第 24 字节（Go 结构体会多出填充，不能直接套）
		sub := *(*windows.GUID)(unsafe.Add(toPtr(wfxAddr), 24))
		f.Float = sub == subtypeIEEEFloat
	}
	block := int(wfx.BlockAlign)
	// 共享模式 + 回环，缓冲 200 ms
	if hr := vcall(client, 3, 0, 0x00020000, 2000000, 0, wfxAddr, 0); hr < 0 {
		ready <- hrErr("初始化回环采集", hr)
		return
	}
	if hr := vcall(client, 14, uintptr(unsafe.Pointer(&iidIAudioCaptureClient)), uintptr(unsafe.Pointer(&capture))); hr < 0 {
		ready <- hrErr("获取采集接口", hr)
		return
	}
	if hr := vcall(client, 10); hr < 0 { // Start
		ready <- hrErr("开始采集", hr)
		return
	}
	defer vcall(client, 11) // Stop
	w.fmt = f
	ready <- nil

	silence := make([]byte, block*f.Rate/10) // 最多一次补 100 ms
	start := time.Now()
	var written int64 // 已写出的帧数
	for {
		select {
		case <-w.stop:
			return
		case <-time.After(10 * time.Millisecond):
		}
		for {
			var n uint32
			if hr := vcall(capture, 5, uintptr(unsafe.Pointer(&n))); hr < 0 || n == 0 { // GetNextPacketSize
				break
			}
			var data uintptr
			var frames, flags uint32
			if hr := vcall(capture, 3, uintptr(unsafe.Pointer(&data)), uintptr(unsafe.Pointer(&frames)), uintptr(unsafe.Pointer(&flags)), 0, 0); hr < 0 {
				break
			}
			expect := int64(time.Since(start).Seconds() * float64(f.Rate))
			if written < expect+int64(f.Rate)*6/100 { // 超前 60 ms 以上就丢
				var chunk []byte
				if flags&0x2 != 0 || data == 0 { // AUDCLNT_BUFFERFLAGS_SILENT
					chunk = silence[:min(int(frames)*block, len(silence))]
				} else {
					chunk = unsafe.Slice((*byte)(toPtr(data)), int(frames)*block)
				}
				if _, err := out.Write(chunk); err != nil {
					vcall(capture, 4, uintptr(frames))
					return
				}
				written += int64(len(chunk) / block)
			}
			vcall(capture, 4, uintptr(frames)) // ReleaseBuffer
		}
		// 没有声音在播放时补静音
		expect := int64(time.Since(start).Seconds() * float64(f.Rate))
		if lag := expect - written; lag > int64(f.Rate)*4/100 {
			n := min(int(lag)*block, len(silence))
			if _, err := out.Write(silence[:n]); err != nil {
				return
			}
			written += int64(n / block)
		}
	}
}
