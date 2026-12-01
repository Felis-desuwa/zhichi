# 咫尺远程（zhichi）

自用的远程控制软件：Windows 被控，iPhone 主控，画面和操作经自己的 VPS 中转。功能和信息结构参照网易 UU远程，完整方案见 [docs/plan.html](docs/plan.html)。

| 组件 | 位置 | 说明 |
|---|---|---|
| `zhichi-server` | VPS | WSS 信令 + TURN 中转 + 网页版，Go 单文件 |
| `zhichi-host` | Windows | 被控端：FFmpeg（DXGI 采集 → NVENC）→ WebRTC，键鼠注入 |
| `zhichi-probe` | 任意 | 无界面测试主控，验证链路和中转 |
| `web/static` | 由服务端托管 | 网页版主控（测试用，也是 App 过期时的应急入口） |
| iOS App | — | M2，Flutter，GitHub Actions 编译 |

## 当前进度：M1 链路打通

已在本机验证（被控端用测试图案，因为电脑锁屏时无法采集桌面）：

- 局域网 / 自动 / 始终中转三种线路都能连上，强制中转时确认走的是 TURN；
- 1080p 60 帧 NVENC，约 15 Mbps；网页版从点击连接到出画面：直连约 1.0 秒，中转约 2.0 秒；
- 设备密码错误、服务器口令错误都会被拒绝。

还没验证、需要你在电脑前确认的：真实桌面采集、键鼠操作、部署到 VPS 后的跨网络中转。

## 部署

需要：一个指向 VPS 的域名（没有域名可以用 `你的IP用横线连起来.sslip.io`），电脑上装好 FFmpeg（`winget install Gyan.FFmpeg`）。

**1. 编译**（Windows，需要 Go 1.24+）

```powershell
powershell -ExecutionPolicy Bypass -File scripts\build.ps1
```

**2. 装到 VPS**

```powershell
scp bin\zhichi-server-linux-amd64 bin\install-server.sh root@你的VPS:/tmp/
ssh root@你的VPS "bash /tmp/install-server.sh 你的域名 你的邮箱"
```

脚本会打印服务器口令。云厂商的安全组要放行：TCP 80、443、3478、5349；UDP 3478、49160–49200。

**3. 电脑上运行被控端**

```powershell
bin\zhichi-host.exe -init            # 生成 config\host.json 和设备 ID
notepad config\host.json             # 填 server（wss://你的域名/ws）和 token
bin\zhichi-host.exe -set-password    # 设备密码，只保存派生密钥
bin\zhichi-host.exe
```

**4. 连接**：手机或电脑浏览器打开 `https://你的域名/`，输入服务器口令，点设备，输入设备密码。

**自检**：在任意电脑上测一次强制中转：

```powershell
bin\zhichi-probe.exe -server wss://你的域名/ws -token 服务器口令 -password 设备密码 -mode relay
```

## 不上 VPS 的本地测试

`config\server.json` 写成 `"domain": "127.0.0.1", "public_ip": "127.0.0.1", "tls": "off", "listen": "127.0.0.1:8080"`，被控端 `server` 填 `ws://127.0.0.1:8080/ws`，浏览器打开 `http://127.0.0.1:8080/`。锁屏时把被控端 `source` 设为 `test` 用测试图案。

## 安全

- 设备密码只在两端派生密钥，服务器拿不到；双方的 DTLS 指纹用这把密钥签名，服务器无法中间人。
- 服务器口令错 10 次锁 IP 10 分钟；设备密码错 5 次被控端锁 5 分钟。
- TURN 凭证每个会话临时签发；中转不允许访问 VPS 本机和内网地址。
- **仓库是公开的，VPS 信息只放在 `config/*.json`（已被 .gitignore 忽略）**。启用提交前检查，拦截真实配置、本地配置里的域名/口令/密钥、公网 IP：

```powershell
git config core.hooksPath .githooks
```

## M1 的已知限制

- 锁屏、UAC 弹窗时采集不到画面，被控端会在 6 秒后提示（M3 改成系统服务后解决）。
- 以管理员身份运行的窗口收不到键鼠（Windows 的权限隔离），临时办法是用管理员身份运行被控端。
- 关键帧每 2 秒一个，丢包严重时最多花屏 2 秒（M4 换进程内编码后可按需补关键帧）。
- 还没有声音、剪贴板、文件传输、多显示器切换。
