// zhichi-server 跑在 VPS 上：WSS 信令 + TURN 中转 + 托管网页版。
//
//	zhichi-server -init server.json   生成带随机口令的配置
//	zhichi-server -config server.json 启动
package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"golang.org/x/crypto/acme/autocert"

	"zhichi/internal/server"
	"zhichi/web"
)

func main() {
	cfgPath := flag.String("config", "server.json", "配置文件路径")
	initPath := flag.String("init", "", "生成示例配置到该路径后退出")
	flag.Parse()

	if *initPath != "" {
		writeExample(*initPath)
		return
	}
	cfg, err := server.LoadConfig(*cfgPath)
	if err != nil {
		log.Fatalf("配置: %v", err)
	}

	tlsCfg, httpHandler := setupTLS(cfg)
	t, err := server.StartTURN(cfg, tlsCfg)
	if err != nil {
		log.Fatalf("TURN: %v", err)
	}
	defer t.Close()

	hub := server.NewHub(cfg, t)
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", hub.ServeWS)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	mux.Handle("/", noCache(http.FileServerFS(web.FS())))

	srv := &http.Server{Addr: cfg.Listen, Handler: mux, TLSConfig: tlsCfg, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		var err error
		if tlsCfg != nil {
			log.Printf("信令与网页: https://%s%s", cfg.Domain, portSuffix(cfg.Listen, ":443"))
			err = srv.ListenAndServeTLS("", "")
		} else {
			log.Printf("信令与网页（明文，仅测试用）: http://%s%s", cfg.Domain, portSuffix(cfg.Listen, ":80"))
			err = srv.ListenAndServe()
		}
		if err != nil && err != http.ErrServerClosed {
			log.Fatalf("HTTP: %v", err)
		}
	}()
	if httpHandler != nil && cfg.HTTPListen != "" {
		go func() {
			if err := http.ListenAndServe(cfg.HTTPListen, httpHandler); err != nil {
				log.Printf("HTTP 80 端口（证书验证）: %v", err)
			}
		}()
	}

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	srv.Shutdown(ctx)
}

func setupTLS(cfg *server.Config) (*tls.Config, http.Handler) {
	switch cfg.TLS {
	case "acme":
		m := &autocert.Manager{
			Prompt:     autocert.AcceptTOS,
			HostPolicy: autocert.HostWhitelist(cfg.Domain),
			Cache:      autocert.DirCache(cfg.CertDir),
			Email:      cfg.ACMEEmail,
		}
		tc := m.TLSConfig()
		get := tc.GetCertificate
		// TURN over TLS 的客户端不一定带 SNI，补上域名
		tc.GetCertificate = func(h *tls.ClientHelloInfo) (*tls.Certificate, error) {
			if h.ServerName == "" {
				h.ServerName = cfg.Domain
			}
			return get(h)
		}
		return tc, m.HTTPHandler(nil)
	case "file":
		cert, err := tls.LoadX509KeyPair(cfg.CertFile, cfg.KeyFile)
		if err != nil {
			log.Fatalf("加载证书: %v", err)
		}
		return &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}, nil
	}
	return nil, nil
}

func noCache(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		h.ServeHTTP(w, r)
	})
}

func portSuffix(listen, def string) string {
	if strings.HasSuffix(listen, def) {
		return ""
	}
	if i := strings.LastIndex(listen, ":"); i >= 0 {
		return listen[i:]
	}
	return ""
}

func writeExample(path string) {
	if _, err := os.Stat(path); err == nil {
		log.Fatalf("%s 已存在，不覆盖", path)
	}
	b, _ := json.MarshalIndent(server.ExampleConfig(), "", "  ")
	if err := os.WriteFile(path, append(b, '\n'), 0o600); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("已生成 %s：改好 domain（和 acme_email）后启动。\n服务器口令在 token 字段，手机和电脑都要填它。\n", path)
}
