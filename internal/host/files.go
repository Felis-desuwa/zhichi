package host

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pion/webrtc/v4"
)

// 文件传输走单独的「file」数据通道（可靠有序）。
//
// 主控端 → 被控端（文字）：
//	ls{id, path}                        列目录，path 为空时返回常用位置和磁盘
//	get{id, path, off}                  下载，从 off 字节续传
//	put{id, name, size, dir}            上传，dir 为空时放到「下载\咫尺远程」；同名同大小的半截文件会续传
//	put-end{id} / cancel{id}
// 被控端 → 主控端（文字）：
//	ls{id, path, parent, items[{n, p, d, s, m}]}  get{id, name, size, off}  get-end{id}
//	put{id, off}  put-done{id, path}  err{id, msg}
// 二进制消息：前 4 字节是小端 id，后面是数据，上下行都一样。

const fileChunk = 32 << 10

type fileReq struct {
	T    string `json:"t"`
	ID   uint32 `json:"id"`
	Path string `json:"path"`
	Off  int64  `json:"off"`
	Name string `json:"name"`
	Size int64  `json:"size"`
	Dir  string `json:"dir"`
}

type fileItem struct {
	N string `json:"n"`           // 名字
	P string `json:"p"`           // 完整路径
	D bool   `json:"d,omitempty"` // 是目录
	S int64  `json:"s,omitempty"` // 大小
	M int64  `json:"m,omitempty"` // 修改时间（Unix 秒）
}

type upload struct {
	f         *os.File
	part, dir string
	name      string
	size, got int64
}

type fileSvc struct {
	s   *Session
	dc  *webrtc.DataChannel
	low chan struct{}

	mu     sync.Mutex
	ups    map[uint32]*upload
	downs  map[uint32]chan struct{}
	closed bool
}

func newFileSvc(s *Session, dc *webrtc.DataChannel) *fileSvc {
	f := &fileSvc{s: s, dc: dc, low: make(chan struct{}, 1), ups: map[uint32]*upload{}, downs: map[uint32]chan struct{}{}}
	dc.SetBufferedAmountLowThreshold(1 << 20)
	dc.OnBufferedAmountLow(func() {
		select {
		case f.low <- struct{}{}:
		default:
		}
	})
	dc.OnMessage(f.onMessage)
	return f
}

func (f *fileSvc) send(v any) {
	b, _ := json.Marshal(v)
	f.dc.SendText(string(b))
}

func (f *fileSvc) fail(id uint32, err error) {
	f.send(map[string]any{"t": "err", "id": id, "msg": err.Error()})
}

func (f *fileSvc) onMessage(msg webrtc.DataChannelMessage) {
	if !msg.IsString {
		f.onChunk(msg.Data)
		return
	}
	var r fileReq
	if json.Unmarshal(msg.Data, &r) != nil {
		return
	}
	switch r.T {
	case "ls":
		go f.list(r)
	case "get":
		go f.download(r)
	case "put":
		f.beginUpload(r)
	case "put-end":
		f.endUpload(r.ID)
	case "cancel":
		f.mu.Lock()
		if c, ok := f.downs[r.ID]; ok {
			close(c)
			delete(f.downs, r.ID)
		}
		if u, ok := f.ups[r.ID]; ok {
			u.f.Close() // 留着半截文件，下次续传
			delete(f.ups, r.ID)
		}
		f.mu.Unlock()
	}
}

func (f *fileSvc) list(r fileReq) {
	if r.Path == "" {
		f.send(map[string]any{"t": "ls", "id": r.ID, "path": "", "parent": "", "items": places()})
		return
	}
	p := filepath.Clean(r.Path)
	ents, err := os.ReadDir(p)
	if err != nil {
		f.fail(r.ID, friendlyErr(err))
		return
	}
	items := make([]fileItem, 0, len(ents))
	for _, e := range ents {
		info, err := e.Info()
		if err != nil {
			continue
		}
		full := filepath.Join(p, e.Name())
		if hiddenFile(full, info) {
			continue
		}
		it := fileItem{N: e.Name(), P: full, D: info.IsDir(), M: info.ModTime().Unix()}
		if !it.D {
			it.S = info.Size()
		}
		items = append(items, it)
		if len(items) >= 5000 {
			break
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].D != items[j].D {
			return items[i].D
		}
		return strings.ToLower(items[i].N) < strings.ToLower(items[j].N)
	})
	parent := filepath.Dir(p)
	if parent == p {
		parent = "" // 已经是磁盘根目录，上一级是「常用位置」
	}
	f.send(map[string]any{"t": "ls", "id": r.ID, "path": p, "parent": parent, "items": items})
}

func (f *fileSvc) download(r fileReq) {
	cancel := make(chan struct{})
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return
	}
	f.downs[r.ID] = cancel
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		if f.downs[r.ID] == cancel {
			delete(f.downs, r.ID)
		}
		f.mu.Unlock()
	}()

	file, err := os.Open(filepath.Clean(r.Path))
	if err != nil {
		f.fail(r.ID, friendlyErr(err))
		return
	}
	defer file.Close()
	st, err := file.Stat()
	if err != nil || st.IsDir() {
		f.fail(r.ID, errors.New("只能下载文件，不能下载文件夹"))
		return
	}
	off := min(max(r.Off, 0), st.Size())
	if _, err := file.Seek(off, io.SeekStart); err != nil {
		f.fail(r.ID, err)
		return
	}
	f.send(map[string]any{"t": "get", "id": r.ID, "name": st.Name(), "size": st.Size(), "off": off})
	buf := make([]byte, 4+fileChunk)
	binary.LittleEndian.PutUint32(buf, r.ID)
	for {
		select {
		case <-cancel:
			return
		default:
		}
		// 发送缓冲超过 4 MB 就等对端消化，避免内存暴涨、拖慢同一连接上的键鼠
		for f.dc.BufferedAmount() > 4<<20 {
			select {
			case <-f.low:
			case <-cancel:
				return
			case <-time.After(5 * time.Second):
				if f.isClosed() {
					return
				}
			}
		}
		n, err := file.Read(buf[4:])
		if n > 0 {
			if err := f.dc.Send(buf[:4+n]); err != nil {
				return
			}
		}
		if err == io.EOF {
			f.send(map[string]any{"t": "get-end", "id": r.ID})
			return
		}
		if err != nil {
			f.fail(r.ID, err)
			return
		}
	}
}

func (f *fileSvc) isClosed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closed
}

// safeName 去掉路径和 Windows 不允许的字符。
func safeName(n string) string {
	n = filepath.Base(strings.ReplaceAll(n, "\\", "/"))
	n = strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, n)
	n = strings.Trim(n, " .")
	if n == "" {
		n = "未命名"
	}
	return n
}

// uniquePath 在同名文件已存在时加「 (1)」「 (2)」。
func uniquePath(dir, name string) string {
	p := filepath.Join(dir, name)
	if _, err := os.Stat(p); err != nil {
		return p
	}
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	for i := 1; ; i++ {
		p = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", base, i, ext))
		if _, err := os.Stat(p); err != nil {
			return p
		}
	}
}

func (f *fileSvc) beginUpload(r fileReq) {
	dir := r.Dir
	if dir == "" {
		dir = uploadDir()
	}
	dir = filepath.Clean(dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		f.fail(r.ID, friendlyErr(err))
		return
	}
	name := safeName(r.Name)
	part := filepath.Join(dir, fmt.Sprintf("%s.%d.zhichi-part", name, r.Size))
	file, err := os.OpenFile(part, os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		f.fail(r.ID, friendlyErr(err))
		return
	}
	st, _ := file.Stat()
	off := st.Size()
	if off > r.Size {
		off = 0
		file.Truncate(0)
	}
	file.Seek(off, io.SeekStart)
	f.mu.Lock()
	if old, ok := f.ups[r.ID]; ok {
		old.f.Close()
	}
	f.ups[r.ID] = &upload{f: file, part: part, dir: dir, name: name, size: r.Size, got: off}
	f.mu.Unlock()
	f.send(map[string]any{"t": "put", "id": r.ID, "off": off})
}

func (f *fileSvc) onChunk(b []byte) {
	if len(b) < 4 {
		return
	}
	id := binary.LittleEndian.Uint32(b)
	f.mu.Lock()
	u := f.ups[id]
	f.mu.Unlock()
	if u == nil {
		return
	}
	if _, err := u.f.Write(b[4:]); err != nil {
		f.fail(id, friendlyErr(err))
		f.mu.Lock()
		delete(f.ups, id)
		f.mu.Unlock()
		u.f.Close()
		return
	}
	u.got += int64(len(b) - 4)
}

func (f *fileSvc) endUpload(id uint32) {
	f.mu.Lock()
	u := f.ups[id]
	delete(f.ups, id)
	f.mu.Unlock()
	if u == nil {
		return
	}
	if err := u.f.Close(); err != nil {
		f.fail(id, err)
		return
	}
	if u.got != u.size {
		f.fail(id, fmt.Errorf("文件不完整：收到 %d / %d 字节", u.got, u.size))
		return
	}
	final := uniquePath(u.dir, u.name)
	if err := os.Rename(u.part, final); err != nil {
		f.fail(id, friendlyErr(err))
		return
	}
	log.Printf("会话 %s: 收到文件 %s", f.s.sid, final)
	f.send(map[string]any{"t": "put-done", "id": id, "path": final})
}

func (f *fileSvc) stop() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	for id, c := range f.downs {
		close(c)
		delete(f.downs, id)
	}
	for id, u := range f.ups {
		u.f.Close()
		delete(f.ups, id)
	}
}

func friendlyErr(err error) error {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return errors.New("文件或文件夹不存在")
	case errors.Is(err, os.ErrPermission):
		return errors.New("没有权限访问")
	}
	return err
}
