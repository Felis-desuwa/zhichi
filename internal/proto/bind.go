package proto

import (
	"encoding/base64"
	"errors"
	"net/url"
)

// 扫码绑定：被控端把服务器地址、口令、设备 ID 和设备密钥编进一个链接显示成二维码，
// 手机扫一下就能直接连，不用再输密码。谁拍到这个二维码谁就能控制电脑，只在本机临时显示。

const bindPrefix = "zhichi://bind?"

type Bind struct {
	Server string // wss://域名/ws
	Token  string
	ID     string
	Name   string
	Key    []byte
}

func (b Bind) URL() string {
	q := url.Values{}
	q.Set("v", "1")
	q.Set("s", b.Server)
	q.Set("t", b.Token)
	q.Set("i", b.ID)
	q.Set("n", b.Name)
	q.Set("k", base64.RawURLEncoding.EncodeToString(b.Key))
	return bindPrefix + q.Encode()
}

func ParseBind(s string) (Bind, error) {
	if len(s) < len(bindPrefix) || s[:len(bindPrefix)] != bindPrefix {
		return Bind{}, errors.New("不是咫尺远程的绑定码")
	}
	q, err := url.ParseQuery(s[len(bindPrefix):])
	if err != nil {
		return Bind{}, err
	}
	key, err := base64.RawURLEncoding.DecodeString(q.Get("k"))
	if err != nil || len(key) != 32 {
		return Bind{}, errors.New("绑定码里的密钥无效")
	}
	b := Bind{Server: q.Get("s"), Token: q.Get("t"), ID: q.Get("i"), Name: q.Get("n"), Key: key}
	if b.Server == "" || b.ID == "" {
		return Bind{}, errors.New("绑定码不完整")
	}
	return b, nil
}
