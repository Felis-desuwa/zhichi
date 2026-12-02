# 咫尺远程（zhichi）

自用的远程控制软件：Windows 被控，iPhone 主控，画面和操作经自己的 VPS 中转。功能和信息结构参照网易 UU远程，完整方案见 [docs/plan.html](docs/plan.html)。

| 组件 | 位置 | 说明 |
|---|---|---|
| `zhichi-server` | VPS | WSS 信令 + TURN 中转 + 网页版，Go 单文件 |
| `zhichi-host` | Windows | 被控端：FFmpeg（DXGI 采集 → NVENC）→ WebRTC，键鼠注入，被控提示条 |
| `app/` | iPhone | 主控 App（Flutter），GitHub Actions 编译出未签名 IPA |
| `zhichi-probe` | 任意 | 无界面测试主控，验证链路和中转 |
| `web/static` | 由服务端托管 | 网页版主控（测试用，也是 App 过期时的应急入口） |

## 当前进度：M2 iOS 能用（待真机验收）

App 功能：设备首页 / 设备主页 / 我的、扫码绑定、7 步连接进度和失败原因、触控板与触屏两种操控、双指滚动和捏合放大、悬浮球与控制中心、三页键盘面板（输入法 / 快捷键 / 电脑键盘，修饰键可锁定）、画质与帧率档位（蜂窝网络单独设）、网络状态与详细统计、断线自动重连、签名到期提醒。

被控端新增：会话中切换画质帧率、电脑鼠标位置同步给手机、`-qr` 显示绑定二维码、被控时屏幕顶部提示条（不进入采集画面，可一键断开）、同一台手机重连时替换旧会话、playout-delay 让接收端收到就显示。

已在本机验证（被控端用测试图案）：

- Dart 端的密钥派生、签名、绑定链接与 Go 端逐字节一致（单元测试）；手势识别有单元测试；
- 用 Flutter 网页版走完绑定 → 连接 → 出画面 → 切画质 → 键盘面板 → 双指放大；杀掉被控端再拉起，App 自动重连并保持画质；
- 中途切画质（30 帧 5 Mbps ↔ 144 帧 20 Mbps）不丢包、不断流；被控提示条的显示和「断开」按钮。

还需要你在 iPhone 和电脑前确认的：真机安装、触控手感、中文输入法、真实桌面采集和键鼠、蜂窝网络下经 VPS 连续操作 30 分钟（M2 验收标准）。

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
bin\zhichi-host.exe
```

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

- 锁屏、UAC 弹窗时采集不到画面，被控端会在 6 秒后提示（M3 改成系统服务后解决）。
- 以管理员身份运行的窗口收不到键鼠（Windows 的权限隔离），临时办法是用管理员身份运行被控端。
- 切换画质要重启编码进程，画面会停顿约半秒；关键帧每 2 秒一个，丢包严重时最多花屏 2 秒（M4 换进程内编码后改善）。
- 断线重连期间画面是黑的，连回后恢复。
- 还没有声音、剪贴板、文件传输、多显示器切换、外接键鼠（M3）。
