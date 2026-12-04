package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/pion/webrtc/v4"
)

// runFileOps 用文件通道测一遍列目录 / 下载 / 上传（协议见 internal/host/files.go）。
func runFileOps(dc *webrtc.DataChannel, ls, get, out, put string, step func(string)) error {
	text := make(chan map[string]any, 64)
	chunks := make(chan []byte, 1024)
	dc.OnMessage(func(m webrtc.DataChannelMessage) {
		if m.IsString {
			var v map[string]any
			if json.Unmarshal(m.Data, &v) == nil {
				text <- v
			}
			return
		}
		chunks <- append([]byte(nil), m.Data...)
	})
	send := func(v any) { b, _ := json.Marshal(v); dc.SendText(string(b)) }
	wait := func(id uint32, want ...string) (map[string]any, error) {
		for {
			select {
			case v := <-text:
				if uint32(v["id"].(float64)) != id {
					continue
				}
				if v["t"] == "err" {
					return nil, fmt.Errorf("被控端：%v", v["msg"])
				}
				for _, w := range want {
					if v["t"] == w {
						return v, nil
					}
				}
			case <-time.After(15 * time.Second):
				return nil, errors.New("等待回复超时")
			}
		}
	}

	if ls != "" {
		p := ls
		if p == "/" {
			p = ""
		}
		send(map[string]any{"t": "ls", "id": 1, "path": p})
		v, err := wait(1, "ls")
		if err != nil {
			return err
		}
		items := v["items"].([]any)
		step(fmt.Sprintf("目录 %q（上一级 %q）共 %d 项", v["path"], v["parent"], len(items)))
		for i, it := range items {
			if i >= 12 {
				fmt.Println("  …")
				break
			}
			m := it.(map[string]any)
			kind := "文件"
			if m["d"] == true {
				kind = "目录"
			}
			fmt.Printf("  %s  %v  %v\n", kind, m["n"], m["s"])
		}
	}

	if get != "" {
		if out == "" {
			out = filepath.Base(get)
		}
		f, err := os.OpenFile(out, os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		defer f.Close()
		st, _ := f.Stat()
		off := st.Size()
		f.Seek(off, io.SeekStart)
		t0 := time.Now()
		send(map[string]any{"t": "get", "id": 2, "path": get, "off": off})
		v, err := wait(2, "get")
		if err != nil {
			return err
		}
		size := int64(v["size"].(float64))
		step(fmt.Sprintf("开始下载 %v，%d 字节，从 %d 续传", v["name"], size, off))
		got := off
		for got < size {
			select {
			case c := <-chunks:
				if binary.LittleEndian.Uint32(c) != 2 {
					continue
				}
				f.Write(c[4:])
				got += int64(len(c) - 4)
			case v := <-text:
				if v["t"] == "err" {
					return fmt.Errorf("被控端：%v", v["msg"])
				}
			case <-time.After(15 * time.Second):
				return fmt.Errorf("下载卡住：%d / %d", got, size)
			}
		}
		if _, err := wait(2, "get-end"); err != nil {
			return err
		}
		sec := time.Since(t0).Seconds()
		step(fmt.Sprintf("下载完成 %d 字节，%.1f MB/s", got-off, float64(got-off)/sec/1e6))
	}

	if put != "" {
		f, err := os.Open(put)
		if err != nil {
			return err
		}
		defer f.Close()
		st, _ := f.Stat()
		t0 := time.Now()
		send(map[string]any{"t": "put", "id": 3, "name": st.Name(), "size": st.Size()})
		v, err := wait(3, "put")
		if err != nil {
			return err
		}
		off := int64(v["off"].(float64))
		step(fmt.Sprintf("开始上传 %s，%d 字节，从 %d 续传", st.Name(), st.Size(), off))
		f.Seek(off, io.SeekStart)
		buf := make([]byte, 4+32<<10)
		binary.LittleEndian.PutUint32(buf, 3)
		for {
			for dc.BufferedAmount() > 4<<20 {
				time.Sleep(5 * time.Millisecond)
			}
			n, err := f.Read(buf[4:])
			if n > 0 {
				if err := dc.Send(buf[:4+n]); err != nil {
					return err
				}
			}
			if err == io.EOF {
				break
			}
			if err != nil {
				return err
			}
		}
		send(map[string]any{"t": "put-end", "id": 3})
		v, err = wait(3, "put-done")
		if err != nil {
			return err
		}
		sec := time.Since(t0).Seconds()
		step(fmt.Sprintf("上传完成，保存为 %v，%.1f MB/s", v["path"], float64(st.Size()-off)/sec/1e6))
	}
	return nil
}
