package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"

	"zhichi/internal/proto"
)

// Config 是 VPS 端配置。真实配置只放在 VPS 上，不入库。
type Config struct {
	// Domain 是手机和电脑访问 VPS 用的域名（或 IP），用于申请证书和生成 ICE 地址。
	Domain string `json:"domain"`
	// PublicIP 是 TURN 中转对外宣告的地址，留空则自动探测本机出口 IP。
	PublicIP string `json:"public_ip"`
	// TLS: "acme" 自动申请 Let's Encrypt 证书；"file" 用现成证书；"off" 明文（仅本地测试或前面有反代）。
	TLS       string `json:"tls"`
	ACMEEmail string `json:"acme_email"`
	CertFile  string `json:"cert_file"`
	KeyFile   string `json:"key_file"`
	CertDir   string `json:"cert_dir"`
	// Listen 是 HTTPS/WSS 端口；HTTPListen 只在 acme 模式下用于证书验证和跳转。
	Listen     string `json:"listen"`
	HTTPListen string `json:"http_listen"`
	// Token 是服务器口令，所有设备登记和连接都要带上。
	Token string     `json:"token"`
	TURN  TURNConfig `json:"turn"`
}

type TURNConfig struct {
	Port     int    `json:"port"`      // UDP+TCP，默认 3478
	TLSPort  int    `json:"tls_port"`  // TURN over TLS，默认 5349，0 关闭
	RelayMin int    `json:"relay_min"` // 中转端口段
	RelayMax int    `json:"relay_max"`
	Secret   string `json:"secret"`    // 签发临时凭证的密钥
	TTLHours int    `json:"ttl_hours"` // 凭证有效期
}

func LoadConfig(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c := &Config{}
	if err := json.Unmarshal(b, c); err != nil {
		return nil, fmt.Errorf("解析 %s: %w", path, err)
	}
	c.defaults()
	return c, c.validate()
}

// ExampleConfig 生成一份带随机口令和密钥的配置，用于 -init。
func ExampleConfig() *Config {
	c := &Config{
		Domain:    "your.domain.example",
		TLS:       "acme",
		ACMEEmail: "",
		Token:     proto.RandomHex(16),
		TURN:      TURNConfig{Secret: proto.RandomHex(24)},
	}
	c.defaults()
	return c
}

func (c *Config) defaults() {
	if c.TLS == "" {
		c.TLS = "acme"
	}
	if c.Listen == "" {
		if c.TLS == "off" {
			c.Listen = ":8080"
		} else {
			c.Listen = ":443"
		}
	}
	if c.HTTPListen == "" && c.TLS == "acme" {
		c.HTTPListen = ":80"
	}
	if c.CertDir == "" {
		c.CertDir = "certs"
	}
	t := &c.TURN
	if t.Port == 0 {
		t.Port = 3478
	}
	if t.TLSPort == 0 && c.TLS != "off" {
		t.TLSPort = 5349
	}
	if t.RelayMin == 0 {
		t.RelayMin = 49160
	}
	if t.RelayMax == 0 {
		t.RelayMax = 49200
	}
	if t.TTLHours == 0 {
		t.TTLHours = 12
	}
}

func (c *Config) validate() error {
	switch {
	case c.Domain == "":
		return errors.New("domain 不能为空")
	case len(c.Token) < 12:
		return errors.New("token（服务器口令）至少 12 个字符")
	case len(c.TURN.Secret) < 16:
		return errors.New("turn.secret 至少 16 个字符")
	case c.TURN.RelayMin > c.TURN.RelayMax:
		return errors.New("turn.relay_min 不能大于 relay_max")
	case c.TLS != "acme" && c.TLS != "file" && c.TLS != "off":
		return errors.New(`tls 只能是 "acme"、"file" 或 "off"`)
	case c.TLS == "file" && (c.CertFile == "" || c.KeyFile == ""):
		return errors.New("tls=file 时要填 cert_file 和 key_file")
	}
	if c.PublicIP == "" {
		ip, err := outboundIP()
		if err != nil {
			return fmt.Errorf("探测公网 IP 失败，请在配置里填 public_ip: %w", err)
		}
		c.PublicIP = ip
	}
	if net.ParseIP(c.PublicIP) == nil {
		return fmt.Errorf("public_ip 不是合法 IP: %q", c.PublicIP)
	}
	return nil
}

// outboundIP 取默认路由的本机地址。VPS 上通常就是公网 IP；云厂商 NAT 环境要手动填。
func outboundIP() (string, error) {
	conn, err := net.Dial("udp4", "1.1.1.1:53")
	if err != nil {
		return "", err
	}
	defer conn.Close()
	return conn.LocalAddr().(*net.UDPAddr).IP.String(), nil
}
