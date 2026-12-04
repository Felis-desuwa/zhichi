# 咫尺远程（zhichi）

自用的远程控制软件：Windows 被控，iPhone 主控，画面和操作经自己的 VPS 中转。功能和信息结构参照网易 UU远程，完整方案见 [docs/plan.html](docs/plan.html)。

| 组件 | 位置 | 说明 |
|---|---|---|
| `zhichi-server` | VPS | WSS 信令 + TURN 中转 + 网页版，Go 单文件 |
| `zhichi-host` | Windows | 被控端：FFmpeg（DXGI / GDI 采集 → NVENC / x264）→ WebRTC，键鼠注入，可装成系统服务 |
| `app/` | iPhone | 主控 App（Flutter），GitHub Actions 编译出未签名 IPA |
| `zhichi-probe` | 任意 | 无界面测试主控，验证链路和中转 |
| `web/static` | 由服务端托管 | 网页版主控（测试用，也是 App 过期时的应急入口） |

## 当前进度：M3 日常办公（待真机验收）

**M3 新增**

- 被控端可装成系统服务（`zhichi-host -install`，开机自启）：锁屏、登录界面、UAC 弹窗都能看到并操作；
- 远程解锁（开机密码存在 iPhone 钥匙串，Face ID 验证后经端到端加密通道发给电脑）、Ctrl+Alt+Del；
- 锁屏 / 重启 / 关机 / 定时关机，可以不进桌面直接在设备主页操作；
- 文件传输：浏览电脑文件、下载到手机（「文件」App 里可见）、从手机上传，断点续传；
- 剪贴板文字双向同步、电脑声音（WASAPI 回环 → Opus）、多显示器切换、观看模式、断开后锁屏；
- 外接键盘按键替代（右 Ctrl 当 Win、右 Alt 当 Esc、⌘ 当 Ctrl）、蜂窝网络流量提示；
- 没有显卡的电脑（虚拟机等）自动改用 GDI 采集 + x264 软件编码；采集进程在锁屏切换时意外退出会自动重启。

**已在 Hyper-V 测试虚拟机里验证**（被控端以系统服务运行）：远程锁屏后在锁屏画面上连接、App 里点「解锁」输入密码解锁；Ctrl+Alt+Del 安全选项界面和 UAC 弹窗都能采集，远程按键能操作；锁屏状态下浏览和下载文件；剪贴板双向；远程重启后服务自动上线；App 从设备主页远程关机。文件上传、断点续传、声音采集在本机用测试工具验证过。

**还需要你确认的**：iPhone 真机上的 Face ID、文件 App 里的下载文件、外接键盘；带显卡的真机上以服务模式运行（NVENC + ddagrab 采集锁屏）。

<details><summary>M2 的内容</summary>

App：设备首页 / 设备主页 / 我的、扫码绑定、7 步连接进度和失败原因、触控板与触屏两种操控、双指滚动和捏合放大、悬浮球与控制中心、三页键盘面板（输入法 / 快捷键 / 电脑键盘，修饰键可锁定）、画质与帧率档位、网络状态与详细统计、断线自动重连、签名到期提醒。被控端：会话中切换画质帧率、鼠标位置同步、`-qr` 绑定二维码、被控提示条（不进入采集画面，可一键断开）、同一台手机重连时替换旧会话、playout-delay。

</details>

## 部署

需要：一个指向 VPS 的域名（没有域名可以用 `你的IP用横线连起来.sslip.io`），电脑上装好 FFmpeg（`winget install Gyan.FFmpeg`）。

编译好的程序可以直接从 GitHub Actions 下载（仓库 → Actions → 最新一次「编译」→ Artifacts：`zhichi-bin-*` 是电脑和 VPS 用的程序，`zhichi-ipa-*` 是 iPhone 安装包）。也可以本地编译：

```powershell
powershell -ExecutionPolicy Bypass -File scripts\build.ps1
```

**1. 装到 VPS**（升级时重复执行即可，配置和口令不会被覆盖）

```powershell
scp bin\zhichi-server-linux-amd64 bin\install-server.sh root@你的VPS:/tmp/
ssh root@你的VPS "bash /tmp/install-server.sh 你的域名 你的邮箱"
```

脚本会打印服务器口令。云厂商的安全组要放行：TCP 80、443、3478、5349；UDP 3478、49160–49200。

**2. 电脑上运行被控端**

```powershell
bin\zhichi-host.exe -init            # 生成 config\host.json 和设备 ID
notepad config\host.json             # 填 server（wss://你的域名/ws）和 token
bin\zhichi-host.exe -set-password    # 设备密码，只保存派生密钥
bin\zhichi-host.exe -install         # 装成系统服务（弹一次 UAC），开机自启、能操作锁屏
```

不想装服务也可以直接运行 `bin\zhichi-host.exe`，只是锁屏和 UAC 界面看不到。`-status` 查看服务状态，`-uninstall` 卸载；服务模式的日志在 `config\zhichi-agent.log`。

**3. iPhone 安装 App**（没有开发者账号，用免费 Apple ID 自签，7 天续签一次）

1. 电脑装 [Sideloadly](https://sideloadly.io/)，iPhone 用数据线连电脑并信任。
2. 把 `zhichi.ipa` 拖进 Sideloadly，填自己的 Apple ID，点 Start。
3. iPhone「设置 → 通用 → VPN 与设备管理」里信任自己的 Apple ID；iOS 16 以上还要打开「设置 → 隐私与安全性 → 开发者模式」。
4. 到期前 App 会提醒，用同一个 Apple ID 重新装一次即可，数据不丢。想自动续签可以改用 SideStore。

**4. 绑定**：电脑上运行 `bin\zhichi-host.exe -qr` 显示二维码，App 里「设备 → ＋ → 扫码绑定」，服务器地址、口令和设备密钥一次填好。二维码里有密钥，不要截图外传。也可以在「我的 → 服务器」手动填写，再用「输入设备 ID」加电脑。

**自检**：在任意电脑上测一次强制中转：

```powershell
bin\zhichi-probe.exe -server wss://你的域名/ws -token 服务器口令 -password 设备密码 -mode relay
```

## 本地测试

`config\server.json` 写成 `"domain": "127.0.0.1", "public_ip": "127.0.0.1", "tls": "off", "listen": "127.0.0.1:8080"`，被控端 `server` 填 `ws://127.0.0.1:8080/ws`，浏览器打开 `http://127.0.0.1:8080/`。锁屏时把被控端 `source` 设为 `test` 用测试图案。

App 可以编译成网页版在电脑上调试（需要 Flutter 3.50）：

```powershell
cd app; flutter build web; python -m http.server 8090 --directory build\web
```

## 安全

- 设备密码只在两端派生密钥，服务器拿不到；双方的 DTLS 指纹用这把密钥签名，服务器无法中间人。
- 服务器口令错 10 次锁 IP 10 分钟；设备密码错 5 次被控端锁 5 分钟。
- TURN 凭证每个会话临时签发；中转不允许访问 VPS 本机和内网地址。
- 被控时电脑屏幕顶部一直显示提示条（谁在控制、多久了），点「断开」立刻结束。配置里 `"notice": false` 可关闭。
- **仓库是公开的，VPS 信息只放在 `config/*.json`（已被 .gitignore 忽略）**。启用提交前检查，拦截真实配置、本地配置里的域名/口令/密钥、公网 IP：

```powershell
git config core.hooksPath .githooks
```

## 已知限制

- 以普通程序运行时看不到锁屏、UAC 界面，管理员权限的窗口也收不到键鼠；装成系统服务（`-install`）后都没有这些限制。
- 切换画质、锁屏解锁时要重启编码进程，画面会停顿约半秒；关键帧每 2 秒一个，丢包严重时最多花屏 2 秒（M4 换进程内编码后改善）。
- 断线重连期间画面是黑的，连回后恢复。
- 远程解锁靠模拟键盘输入密码，需要锁屏界面直接显示密码框（多用户需要先选人的电脑请先在画面上点选）。
- 剪贴板只同步文字；iPhone 读剪贴板时系统会弹「允许粘贴」。
- 文件传输要 App 在前台，切到后台后 iOS 会暂停，回来后自动续传。
- iPhone 上用外接鼠标时没有指针锁定（iOS 不支持）。
