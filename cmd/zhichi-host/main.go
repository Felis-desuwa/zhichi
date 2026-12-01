// zhichi-host 是 Windows 被控端（M1：普通进程运行，M3 改为系统服务）。
//
//	zhichi-host -init                 生成 config/host.json（随机设备 ID）
//	zhichi-host -set-password         设置设备密码（只保存派生密钥）
//	zhichi-host                       上线等待连接
package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"zhichi/internal/host"
	"zhichi/internal/proto"
)

func main() {
	cfgPath := flag.String("config", filepath.Join("config", "host.json"), "配置文件路径")
	doInit := flag.Bool("init", false, "生成配置文件")
	setPw := flag.Bool("set-password", false, "设置设备密码")
	password := flag.String("password", "", "配合 -set-password，不填则从命令行读入")
	flag.Parse()

	switch {
	case *doInit:
		initConfig(*cfgPath)
		return
	case *setPw:
		setPassword(*cfgPath, *password)
		return
	}

	cfg, err := host.LoadConfig(*cfgPath)
	if err != nil {
		log.Fatalf("读取配置: %v（先运行 zhichi-host -init）", err)
	}
	if err := cfg.Validate(); err != nil {
		log.Fatalf("配置: %v", err)
	}
	host.SetDPIAware()

	enc, err := host.PickEncoder(cfg.FFmpeg, cfg.Encoder)
	if err != nil {
		log.Fatalf("%v", err)
	}
	rect, err := host.OutputRect(cfg.Output)
	if err != nil {
		if cfg.Source != "test" {
			log.Fatalf("显示器: %v", err)
		}
		log.Printf("显示器: %v（测试图案模式，忽略）", err)
	}
	log.Printf("编码器 %s，采集 %s，显示器 %d 位置 (%d,%d) %dx%d",
		enc, cfg.Source, cfg.Output, rect.Left, rect.Top, rect.W(), rect.H())

	h, err := host.New(cfg, enc, rect)
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	h.Run(ctx)
}

func initConfig(path string) {
	if _, err := os.Stat(path); err == nil {
		log.Fatalf("%s 已存在，不覆盖", path)
	}
	os.MkdirAll(filepath.Dir(path), 0o700)
	cfg := &host.Config{Server: "wss://your.domain.example/ws", DeviceID: proto.RandomDigits(9)}
	if err := cfg.Save(path); err != nil {
		log.Fatal(err)
	}
	cfg, _ = host.LoadConfig(path)
	cfg.Save(path)
	fmt.Printf("已生成 %s，设备 ID %s。\n接下来：填好 server 和 token，再运行 zhichi-host -set-password。\n", path, cfg.DeviceID)
}

func setPassword(path, pw string) {
	cfg, err := host.LoadConfig(path)
	if err != nil {
		log.Fatalf("读取配置: %v", err)
	}
	if pw == "" {
		fmt.Print("设备密码（至少 8 位）: ")
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		pw = strings.TrimSpace(line)
	}
	if len([]rune(pw)) < 8 {
		log.Fatal("密码至少 8 位")
	}
	key, err := proto.DeriveKey(cfg.DeviceID, pw)
	if err != nil {
		log.Fatal(err)
	}
	cfg.Key = base64.StdEncoding.EncodeToString(key)
	if err := cfg.Save(path); err != nil {
		log.Fatal(err)
	}
	fmt.Println("已保存。配置里只存派生密钥，不存密码。")
}
