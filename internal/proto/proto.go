// Package proto 定义信令消息和端到端认证，服务器、被控端、测试工具共用。
//
// 连接流程（服务器只转发，看不到设备密码，也伪造不了任何一端）：
//
//	viewer → server  connect{id, mode}
//	server → viewer  session{sid, ice}          server → host connect{sid, mode, ice}
//	host   → viewer  challenge{sid, nonce}
//	viewer → host    auth{sid, proof}           proof = Sign(key, "auth", sid, nonce)
//	host   → viewer  offer{sid, sdp, mac}       mac   = Sign(key, "offer", sid, nonce, fingerprint)
//	viewer → host    answer{sid, sdp, mac}      mac   = Sign(key, "answer", sid, nonce, fingerprint)
//	两边互发 cand{sid, cand}，任一方 bye{sid} 结束
//
// 主控端 hello 里的 id 是本机安装 ID（随机生成），服务器把它带进发给被控端的 connect，
// 被控端据此在同一主控端重连成功后关掉它留下的旧会话。
// ping{nonce} → pong{nonce} 由服务器直接回复，用于显示到服务器的延迟。
package proto

import "encoding/json"

const Version = 1

// 消息类型
const (
	THello     = "hello"
	TWelcome   = "welcome"
	TError     = "error"
	TDevices   = "devices"
	TConnect   = "connect"
	TSession   = "session"
	TChallenge = "challenge"
	TAuth      = "auth"
	TOffer     = "offer"
	TAnswer    = "answer"
	TCand      = "cand"
	TDeny      = "deny"
	TBye       = "bye"
	TPing      = "ping"
	TPong      = "pong"
)

// 角色
const (
	RoleHost   = "host"
	RoleViewer = "viewer"
)

// 线路模式
const (
	ModeAuto  = "auto"  // 先直连，失败走中转
	ModeRelay = "relay" // 始终经 VPS 中转
	ModeLAN   = "lan"   // 仅局域网
)

// Msg 是所有信令消息共用的信封，按 T 区分类型，未用到的字段省略。
type Msg struct {
	T       string          `json:"t"`
	Ver     int             `json:"ver,omitempty"`
	Role    string          `json:"role,omitempty"`
	Token   string          `json:"token,omitempty"`
	ID      string          `json:"id,omitempty"`
	Name    string          `json:"name,omitempty"`
	SID     string          `json:"sid,omitempty"`
	Mode    string          `json:"mode,omitempty"`
	Nonce   string          `json:"nonce,omitempty"`
	Proof   string          `json:"proof,omitempty"`
	SDP     string          `json:"sdp,omitempty"`
	MAC     string          `json:"mac,omitempty"`
	Cand    json.RawMessage `json:"cand,omitempty"`
	ICE     []ICEServer     `json:"ice,omitempty"`
	Devices []Device        `json:"devices,omitempty"`
	Err     string          `json:"err,omitempty"`
	// auth 里附带主控端想要的帧率和码率，被控端第一次启动编码就用它，省一次重启。
	// 不在签名范围内：服务器改了也只影响画质。
	FPS  int `json:"fps,omitempty"`
	Kbps int `json:"kbps,omitempty"`
	// auth 里的会话用途：空 = 远程桌面，"file" = 只传文件 / 电源操作，不采集画面。
	Purpose string `json:"purpose,omitempty"`
}

const PurposeFile = "file"

type ICEServer struct {
	URLs       []string `json:"urls"`
	Username   string   `json:"username,omitempty"`
	Credential string   `json:"credential,omitempty"`
}

type Device struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Online bool   `json:"online"`
}
