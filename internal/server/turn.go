package server

import (
	"crypto/tls"
	"fmt"
	"log"
	"net"
	"strconv"
	"time"

	"github.com/pion/logging"
	"github.com/pion/turn/v4"
)

// TURN 是内置的中转服务：UDP/TCP 3478 + TLS 5349，凭证按 TURN REST 规范临时签发。
type TURN struct {
	cfg    *Config
	srv    *turn.Server
	hasTLS bool
}

func itoa(n int) string { return strconv.Itoa(n) }

func StartTURN(cfg *Config, tlsCfg *tls.Config) (*TURN, error) {
	t := &TURN{cfg: cfg}
	relayIP := net.ParseIP(cfg.PublicIP)
	gen := func() turn.RelayAddressGenerator {
		return &turn.RelayAddressGeneratorPortRange{
			RelayAddress: relayIP,
			Address:      "0.0.0.0",
			MinPort:      uint16(cfg.TURN.RelayMin),
			MaxPort:      uint16(cfg.TURN.RelayMax),
		}
	}
	perm := t.permission(relayIP)

	addr := ":" + itoa(cfg.TURN.Port)
	udp, err := net.ListenPacket("udp4", addr)
	if err != nil {
		return nil, fmt.Errorf("TURN UDP %s: %w", addr, err)
	}
	tcp, err := net.Listen("tcp4", addr)
	if err != nil {
		return nil, fmt.Errorf("TURN TCP %s: %w", addr, err)
	}
	listeners := []turn.ListenerConfig{{Listener: tcp, RelayAddressGenerator: gen(), PermissionHandler: perm}}
	if tlsCfg != nil && cfg.TURN.TLSPort > 0 {
		taddr := ":" + itoa(cfg.TURN.TLSPort)
		tl, err := tls.Listen("tcp4", taddr, tlsCfg)
		if err != nil {
			return nil, fmt.Errorf("TURN TLS %s: %w", taddr, err)
		}
		listeners = append(listeners, turn.ListenerConfig{Listener: tl, RelayAddressGenerator: gen(), PermissionHandler: perm})
		t.hasTLS = true
	}

	lf := logging.NewDefaultLoggerFactory()
	lf.DefaultLogLevel = logging.LogLevelWarn
	t.srv, err = turn.NewServer(turn.ServerConfig{
		Realm:             "zhichi",
		AuthHandler:       turn.NewLongTermAuthHandler(cfg.TURN.Secret, lf.NewLogger("turn")),
		PacketConnConfigs: []turn.PacketConnConfig{{PacketConn: udp, RelayAddressGenerator: gen(), PermissionHandler: perm}},
		ListenerConfigs:   listeners,
		LoggerFactory:     lf,
	})
	if err != nil {
		return nil, err
	}
	log.Printf("TURN 就绪: udp/tcp %s, tls %v, 中转端口 %d-%d, 对外地址 %s",
		addr, t.hasTLS, cfg.TURN.RelayMin, cfg.TURN.RelayMax, relayIP)
	return t, nil
}

// permission 拒绝把中转当跳板访问 VPS 本机和内网（如云厂商元数据地址）。
// 本地测试时 public_ip 是回环或内网地址，相应放开。
func (t *TURN) permission(relayIP net.IP) func(net.Addr, net.IP) bool {
	allowLoop := relayIP.IsLoopback()
	allowPrivate := allowLoop || relayIP.IsPrivate()
	return func(_ net.Addr, peer net.IP) bool {
		switch {
		case peer.IsUnspecified(), peer.IsMulticast(), peer.IsLinkLocalUnicast(), peer.IsLinkLocalMulticast():
			return false
		case peer.IsLoopback():
			return allowLoop
		case peer.IsPrivate():
			return allowPrivate
		}
		return true
	}
}

// Credentials 签发一组临时凭证（用户名是过期时间戳）。
func (t *TURN) Credentials() (string, string) {
	u, p, err := turn.GenerateLongTermCredentials(t.cfg.TURN.Secret, time.Duration(t.cfg.TURN.TTLHours)*time.Hour)
	if err != nil {
		log.Printf("生成 TURN 凭证失败: %v", err)
	}
	return u, p
}

func (t *TURN) HasTLS() bool { return t.hasTLS }

func (t *TURN) Close() error { return t.srv.Close() }
