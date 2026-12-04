// zhichi-host 是 Windows 被控端。
//
//	zhichi-host -init                 生成 config/host.json（随机设备 ID）
//	zhichi-host -set-password         设置设备密码（只保存派生密钥）
//	zhichi-host -qr                   显示绑定二维码，手机扫码添加这台电脑
//	zhichi-host                       以普通程序运行，上线等待连接
//	zhichi-host -install              安装为系统服务（开机自启，能操作锁屏和 UAC），会弹 UAC 确认
//	zhichi-host -uninstall            卸载系统服务
//	zhichi-host -status               查看系统服务状态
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

	"github.com/skip2/go-qrcode"

	"zhichi/internal/host"
	"zhichi/internal/proto"
)

func main() {
	cfgPath := flag.String("config", filepath.Join("config", "host.json"), "配置文件路径")
	doInit := flag.Bool("init", false, "生成配置文件")
	setPw := flag.Bool("set-password", false, "设置设备密码")
	password := flag.String("password", "", "配合 -set-password，不填则从命令行读入")
	showQR := flag.Bool("qr", false, "显示绑定二维码")
	install := flag.Bool("install", false, "安装为系统服务")
	uninstall := flag.Bool("uninstall", false, "卸载系统服务")
	status := flag.Bool("status", false, "查看系统服务状态")
	asService := flag.Bool("service", false, "由服务管理器调用，不要手动使用")
	asAgent := flag.Bool("agent", false, "由系统服务拉起，不要手动使用")
	resultFile := flag.String("result", "", "提权运行时把结果写到这个文件")
	flag.Parse()

	if abs, err := filepath.Abs(*cfgPath); err == nil {
		*cfgPath = abs
	}
	if platformCommand(*cfgPath, cmdFlags{install: *install, uninstall: *uninstall, status: *status, service: *asService, agent: *asAgent, result: *resultFile}) {
		return
	}

	switch {
	case *doInit:
		initConfig(*cfgPath)
		return
	case *setPw:
		setPassword(*cfgPath, *password)
		return
	case *showQR:
		bindQR(*cfgPath)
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
	release := waitSingleInstance()
	defer release()

	enc, err := host.PickEncoder(cfg.FFmpeg, cfg.Encoder)
	if err != nil {
		log.Fatalf("%v", err)
	}
	displays := host.Displays()
	if len(displays) == 0 && cfg.Source != "test" {
		log.Fatalf("找不到显示器")
	}
	for i, d := range displays {
		log.Printf("显示器 %d: (%d,%d) %dx%d %dHz", i, d.Left, d.Top, d.W(), d.H(), d.Hz)
	}
	capture := "ddagrab"
	if cfg.Source != "test" {
		capture = host.PickCapture(cfg.FFmpeg, cfg.Capture)
	}
	log.Printf("编码器 %s，采集 %s/%s，默认显示器 %d，系统服务模式 %v", enc, cfg.Source, capture, cfg.Output, host.AgentMode)

	h, err := host.New(cfg, enc, capture, displays)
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

// bindQR 在终端和一张临时图片里显示绑定二维码，按回车后删除图片。
func bindQR(path string) {
	cfg, err := host.LoadConfig(path)
	if err != nil {
		log.Fatalf("读取配置: %v", err)
	}
	if err := cfg.Validate(); err != nil {
		log.Fatalf("配置: %v", err)
	}
	key, err := cfg.KeyBytes()
	if err != nil {
		log.Fatal(err)
	}
	link := proto.Bind{Server: cfg.Server, Token: cfg.Token, ID: cfg.DeviceID, Name: cfg.Name, Key: key}.URL()
	q, err := qrcode.New(link, qrcode.Medium)
	if err != nil {
		log.Fatal(err)
	}
	// 终端一般是深色背景，反色打印才是「白底黑码」
	fmt.Println(q.ToSmallString(true))
	png := filepath.Join(os.TempDir(), "zhichi-bind.png")
	if err := q.WriteFile(512, png); err == nil {
		defer os.Remove(png)
		openFile(png)
	}
	fmt.Println("用咫尺远程 App「设备 → ＋ → 扫码绑定」扫描上面的二维码（或弹出的图片）。")
	fmt.Println("注意：二维码里有服务器口令和设备密钥，拍到它的人都能控制这台电脑，不要截图外传。")
	fmt.Print("绑定完成后按回车，临时图片会被删除…")
	bufio.NewReader(os.Stdin).ReadString(10) // 回车
}
