package proto

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"
)

// KDFIterations 和网页端 / App 端必须一致。
const KDFIterations = 100000

// DeriveKey 由设备 ID 和设备密码派生 32 字节密钥。被控端只保存这把密钥，不保存密码。
func DeriveKey(deviceID, password string) ([]byte, error) {
	return pbkdf2.Key(sha256.New, password, []byte("zhichi/v1/"+deviceID), KDFIterations, 32)
}

// Sign 计算 HMAC-SHA256(key, parts 用 "|" 连接)，输出无填充 base64url。
func Sign(key []byte, parts ...string) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(strings.Join(parts, "|")))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// Verify 常数时间比较签名。
func Verify(key []byte, sig string, parts ...string) bool {
	return hmac.Equal([]byte(Sign(key, parts...)), []byte(sig))
}

// Fingerprint 取 SDP 里第一条 a=fingerprint 的值（如 "SHA-256 AB:CD:..."），统一大写。
// 签名绑定这个值，服务器替换 DTLS 证书就会验签失败。
func Fingerprint(sdp string) string {
	for _, line := range strings.Split(sdp, "\n") {
		line = strings.TrimSpace(line)
		if v, ok := strings.CutPrefix(line, "a=fingerprint:"); ok {
			return strings.ToUpper(strings.Join(strings.Fields(v), " "))
		}
	}
	return ""
}

// RandomHex 返回 n 字节随机数的十六进制串。
func RandomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// RandomDigits 生成 n 位数字 ID（首位非 0）。
func RandomDigits(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	out := make([]byte, n)
	for i := range b {
		out[i] = '0' + b[i]%10
	}
	if out[0] == '0' {
		out[0] = '1' + b[0]%9
	}
	return string(out)
}
