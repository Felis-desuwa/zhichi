package server

import (
	"crypto/subtle"
	"encoding/json"
	"log"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"zhichi/internal/proto"
)

const (
	writeWait  = 10 * time.Second
	pongWait   = 60 * time.Second
	pingPeriod = 25 * time.Second
	maxMsgSize = 64 << 10
)

type client struct {
	hub  *Hub
	conn *websocket.Conn
	send chan []byte
	ip   string
	role string
	id   string // host: 设备 ID；viewer: 安装 ID
	name string
	once sync.Once
}

type session struct {
	sid    string
	viewer *client
	host   *client
}

// Hub 管理在线设备和会话，只转发信令。
type Hub struct {
	cfg  *Config
	turn *TURN

	mu       sync.Mutex
	hosts    map[string]*client
	viewers  map[*client]struct{}
	sessions map[string]*session
	fails    map[string]*failRecord
}

type failRecord struct {
	n     int
	until time.Time
}

func NewHub(cfg *Config, t *TURN) *Hub {
	return &Hub{
		cfg: cfg, turn: t,
		hosts:    map[string]*client{},
		viewers:  map[*client]struct{}{},
		sessions: map[string]*session{},
		fails:    map[string]*failRecord{},
	}
}

var upgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
	// 原生 App 没有 Origin；浏览器跨站连接也拿不到口令，口令才是门槛。
	CheckOrigin: func(r *http.Request) bool { return true },
}

func (h *Hub) ServeWS(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if h.locked(ip) {
		http.Error(w, "too many failures", http.StatusTooManyRequests)
		return
	}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	c := &client{hub: h, conn: conn, send: make(chan []byte, 64), ip: ip}
	go c.writePump()
	c.readPump()
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// locked: 同一 IP 10 分钟内口令错 10 次就锁 10 分钟。
func (h *Hub) locked(ip string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	f := h.fails[ip]
	return f != nil && f.n >= 10 && time.Now().Before(f.until)
}

func (h *Hub) recordFail(ip string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	f := h.fails[ip]
	if f == nil || time.Now().After(f.until) {
		f = &failRecord{}
		h.fails[ip] = f
	}
	f.n++
	f.until = time.Now().Add(10 * time.Minute)
}

func (c *client) readPump() {
	defer c.close()
	c.conn.SetReadLimit(maxMsgSize)
	c.conn.SetReadDeadline(time.Now().Add(pongWait))
	c.conn.SetPongHandler(func(string) error {
		c.conn.SetReadDeadline(time.Now().Add(pongWait))
		return nil
	})
	for {
		_, data, err := c.conn.ReadMessage()
		if err != nil {
			return
		}
		var m proto.Msg
		if json.Unmarshal(data, &m) != nil {
			c.sendMsg(proto.Msg{T: proto.TError, Err: "bad json"})
			continue
		}
		if c.role == "" {
			if !c.hub.hello(c, &m) {
				// 给客户端一点时间读到错误再断开
				time.Sleep(200 * time.Millisecond)
				return
			}
			continue
		}
		c.hub.route(c, &m)
	}
}

func (c *client) writePump() {
	ticker := time.NewTicker(pingPeriod)
	defer func() {
		ticker.Stop()
		c.conn.Close()
	}()
	for {
		select {
		case b, ok := <-c.send:
			c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if !ok {
				c.conn.WriteMessage(websocket.CloseMessage, nil)
				return
			}
			if err := c.conn.WriteMessage(websocket.TextMessage, b); err != nil {
				return
			}
		case <-ticker.C:
			c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}

func (c *client) sendMsg(m proto.Msg) {
	b, _ := json.Marshal(m)
	select {
	case c.send <- b:
	default: // 对端太慢，丢弃；信令有重试和超时兜底
	}
}

func (c *client) close() {
	c.once.Do(func() {
		c.hub.unregister(c)
		close(c.send)
	})
}

func (h *Hub) hello(c *client, m *proto.Msg) bool {
	if m.T != proto.THello {
		c.sendMsg(proto.Msg{T: proto.TError, Err: "需要先 hello"})
		return false
	}
	if subtle.ConstantTimeCompare([]byte(m.Token), []byte(h.cfg.Token)) != 1 {
		h.recordFail(c.ip)
		log.Printf("口令错误 %s", c.ip)
		c.sendMsg(proto.Msg{T: proto.TError, Err: "服务器口令错误"})
		return false
	}
	switch m.Role {
	case proto.RoleHost:
		if !validID(m.ID) {
			c.sendMsg(proto.Msg{T: proto.TError, Err: "设备 ID 无效"})
			return false
		}
		c.role, c.id, c.name = proto.RoleHost, m.ID, trim(m.Name, 40)
		h.mu.Lock()
		old := h.hosts[c.id]
		h.hosts[c.id] = c
		h.mu.Unlock()
		if old != nil {
			old.conn.Close() // 同一设备重连，踢掉旧连接
		}
		log.Printf("被控上线 %s(%s) %s", c.id, c.name, c.ip)
		c.sendMsg(proto.Msg{T: proto.TWelcome, Ver: proto.Version})
		h.broadcastDevices()
	case proto.RoleViewer:
		c.role, c.id, c.name = proto.RoleViewer, trim(m.ID, 64), trim(m.Name, 40)
		h.mu.Lock()
		h.viewers[c] = struct{}{}
		h.mu.Unlock()
		c.sendMsg(proto.Msg{T: proto.TWelcome, Ver: proto.Version})
		c.sendMsg(proto.Msg{T: proto.TDevices, Devices: h.deviceList()})
	default:
		c.sendMsg(proto.Msg{T: proto.TError, Err: "role 无效"})
		return false
	}
	return true
}

func validID(id string) bool {
	if len(id) < 6 || len(id) > 16 {
		return false
	}
	for _, r := range id {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func trim(s string, n int) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func (h *Hub) deviceList() []proto.Device {
	h.mu.Lock()
	defer h.mu.Unlock()
	list := make([]proto.Device, 0, len(h.hosts))
	for id, c := range h.hosts {
		list = append(list, proto.Device{ID: id, Name: c.name, Online: true})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	return list
}

func (h *Hub) broadcastDevices() {
	list := h.deviceList()
	h.mu.Lock()
	vs := make([]*client, 0, len(h.viewers))
	for v := range h.viewers {
		vs = append(vs, v)
	}
	h.mu.Unlock()
	for _, v := range vs {
		v.sendMsg(proto.Msg{T: proto.TDevices, Devices: list})
	}
}

func (h *Hub) unregister(c *client) {
	h.mu.Lock()
	var ended []*session
	for sid, s := range h.sessions {
		if s.viewer == c || s.host == c {
			ended = append(ended, s)
			delete(h.sessions, sid)
		}
	}
	wasHost := c.role == proto.RoleHost && h.hosts[c.id] == c
	if wasHost {
		delete(h.hosts, c.id)
	}
	delete(h.viewers, c)
	h.mu.Unlock()

	// 信令断了不等于媒体断了：P2P/TURN 通道可能还通，所以只通知对端信令会话结束，
	// 由两端自己根据 WebRTC 状态决定是否断开。
	for _, s := range ended {
		peer := s.host
		if c == s.host {
			peer = s.viewer
		}
		peer.sendMsg(proto.Msg{T: proto.TBye, SID: s.sid, Err: "对端信令断开"})
	}
	if wasHost {
		log.Printf("被控下线 %s", c.id)
		h.broadcastDevices()
	}
}

func (h *Hub) route(c *client, m *proto.Msg) {
	switch {
	case m.T == proto.TConnect && c.role == proto.RoleViewer:
		h.connect(c, m)
	case m.T == proto.TDevices && c.role == proto.RoleViewer:
		c.sendMsg(proto.Msg{T: proto.TDevices, Devices: h.deviceList()})
	case m.T == proto.TPing:
		c.sendMsg(proto.Msg{T: proto.TPong, Nonce: trim(m.Nonce, 32)})
	case m.SID != "":
		h.forward(c, m)
	default:
		c.sendMsg(proto.Msg{T: proto.TError, Err: "未知消息 " + m.T})
	}
}

func (h *Hub) connect(v *client, m *proto.Msg) {
	h.mu.Lock()
	host := h.hosts[m.ID]
	h.mu.Unlock()
	if host == nil {
		v.sendMsg(proto.Msg{T: proto.TError, ID: m.ID, Err: "设备不在线"})
		return
	}
	mode := m.Mode
	if mode != proto.ModeRelay && mode != proto.ModeLAN {
		mode = proto.ModeAuto
	}
	s := &session{sid: proto.RandomHex(12), viewer: v, host: host}
	h.mu.Lock()
	h.sessions[s.sid] = s
	h.mu.Unlock()

	// 每个会话两端各发一份临时 TURN 凭证
	v.sendMsg(proto.Msg{T: proto.TSession, SID: s.sid, ID: host.id, Name: host.name, Mode: mode, ICE: h.iceServers()})
	host.sendMsg(proto.Msg{T: proto.TConnect, SID: s.sid, ID: v.id, Name: v.name, Mode: mode, ICE: h.iceServers()})
	log.Printf("会话 %s: %s → %s 模式 %s", s.sid, v.ip, host.id, mode)
}

// forward 只在会话两端之间转发，消息类型按角色限定。
func (h *Hub) forward(c *client, m *proto.Msg) {
	h.mu.Lock()
	s := h.sessions[m.SID]
	h.mu.Unlock()
	if s == nil || (s.viewer != c && s.host != c) {
		c.sendMsg(proto.Msg{T: proto.TBye, SID: m.SID, Err: "会话不存在"})
		return
	}
	allowed := map[string]bool{proto.TCand: true, proto.TBye: true}
	var to *client
	if c == s.viewer {
		to = s.host
		allowed[proto.TAuth], allowed[proto.TAnswer] = true, true
	} else {
		to = s.viewer
		allowed[proto.TChallenge], allowed[proto.TOffer], allowed[proto.TDeny] = true, true, true
	}
	if !allowed[m.T] {
		return
	}
	out := proto.Msg{T: m.T, SID: m.SID, Nonce: m.Nonce, Proof: m.Proof, SDP: m.SDP, MAC: m.MAC, Cand: m.Cand, Err: m.Err, FPS: m.FPS, Kbps: m.Kbps, Purpose: m.Purpose}
	to.sendMsg(out)
	if m.T == proto.TBye || m.T == proto.TDeny {
		h.mu.Lock()
		delete(h.sessions, m.SID)
		h.mu.Unlock()
	}
}

func (h *Hub) iceServers() []proto.ICEServer {
	d := h.cfg.Domain
	if strings.Contains(d, ":") && !strings.HasPrefix(d, "[") {
		d = "[" + d + "]" // IPv6
	}
	port := h.cfg.TURN.Port
	user, pass := h.turn.Credentials()
	urls := []string{
		turnURL("turn", d, port, "udp"),
		turnURL("turn", d, port, "tcp"),
	}
	if h.cfg.TURN.TLSPort > 0 && h.turn.HasTLS() {
		urls = append(urls, turnURL("turns", d, h.cfg.TURN.TLSPort, "tcp"))
	}
	return []proto.ICEServer{
		{URLs: []string{"stun:" + d + ":" + itoa(port)}},
		{URLs: urls, Username: user, Credential: pass},
	}
}

func turnURL(scheme, host string, port int, transport string) string {
	return scheme + ":" + host + ":" + itoa(port) + "?transport=" + transport
}
