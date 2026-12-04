package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"zhichi/internal/host"
)

type cmdFlags struct {
	install, uninstall, status, service, agent bool
	result                                     string
}

// platformCommand 处理系统服务相关的命令，处理了返回 true。
func platformCommand(cfgPath string, f cmdFlags) bool {
	switch {
	case f.install, f.uninstall:
		manageService(cfgPath, f)
		return true
	case f.status:
		fmt.Println("系统服务：" + host.ServiceStatus())
		return true
	case f.service:
		if lf := host.LogFile(cfgPath, "zhichi-service.log"); lf != nil {
			log.SetOutput(lf)
		}
		if err := host.RunService(cfgPath); err != nil {
			log.Printf("服务退出: %v", err)
			os.Exit(1)
		}
		return true
	case f.agent:
		host.AgentMode = true
		if lf := host.LogFile(cfgPath, "zhichi-agent.log"); lf != nil {
			log.SetOutput(lf)
		}
		return false // 接着走普通的被控端流程
	}
	return false
}

// manageService 安装或卸载服务。没有管理员权限时弹 UAC 提权重跑自己，结果经临时文件带回来。
func manageService(cfgPath string, f cmdFlags) {
	verb := "安装"
	if f.uninstall {
		verb = "卸载"
	}
	if !host.IsAdmin() {
		tmp := filepath.Join(os.TempDir(), fmt.Sprintf("zhichi-%d.txt", time.Now().UnixNano()))
		defer os.Remove(tmp)
		args := []string{"-config", cfgPath, "-result", tmp}
		if f.install {
			args = append(args, "-install")
		} else {
			args = append(args, "-uninstall")
		}
		fmt.Printf("正在请求管理员权限%s系统服务，请在弹出的窗口里点「是」…\n", verb)
		code, err := host.RunElevated(args)
		if err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		out, _ := os.ReadFile(tmp)
		fmt.Println(strings.TrimSpace(string(out)))
		os.Exit(code)
	}

	var err error
	if f.install {
		err = host.Install(cfgPath)
	} else {
		err = host.Uninstall()
	}
	msg := ""
	switch {
	case err != nil:
		msg = verb + "失败：" + err.Error()
	case f.install:
		msg = "已安装并启动系统服务「咫尺远程被控端」，开机自动运行，锁屏和 UAC 界面也能远程操作。\n" +
			"日志：" + filepath.Join(filepath.Dir(cfgPath), "zhichi-agent.log") + "\n" +
			"之后不用再手动运行 zhichi-host；要停用请运行 zhichi-host -uninstall。"
	default:
		msg = "已卸载系统服务。"
	}
	if f.result != "" {
		os.WriteFile(f.result, []byte(msg), 0o644)
	} else {
		fmt.Println(msg)
	}
	if err != nil {
		os.Exit(1)
	}
}

// waitSingleInstance 保证同一台电脑上只有一个被控端在线：agent 等手动运行的那个退出；
// 手动运行时发现系统服务在跑就直接退出。
func waitSingleInstance() func() {
	for {
		if release, ok := host.SingleInstance(); ok {
			return release
		}
		if !host.AgentMode {
			fmt.Println("已经有一个被控端在运行（可能是系统服务）。查看：zhichi-host -status")
			os.Exit(1)
		}
		log.Printf("手动运行的被控端还开着，等它退出…")
		time.Sleep(5 * time.Second)
	}
}
