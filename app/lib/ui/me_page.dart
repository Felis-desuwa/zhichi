// 我的 / 设置：签名状态、服务器、本机名称、远控默认项、手势说明。
import 'package:material_ui/material_ui.dart';

import '../app_state.dart';
import '../core/signal.dart';
import '../core/store.dart';
import 'common.dart';
import 'gesture_help.dart';

class MePage extends StatelessWidget {
  const MePage({super.key});

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(title: const Text('我的', style: TextStyle(fontWeight: FontWeight.w600))),
      body: ListenableBuilder(
        listenable: Listenable.merge([app.store, app.sig]),
        builder: (context, _) {
          final s = app.store.settings;
          final days = app.signDaysLeft;
          return ListView(padding: const EdgeInsets.only(bottom: 32), children: [
            if (days != null)
              Padding(
                padding: const EdgeInsets.fromLTRB(16, 4, 16, 0),
                child: Card(
                  color: days <= 2 ? Colors.orange.shade100 : null,
                  shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(14)),
                  child: ListTile(
                    leading: Icon(Icons.verified_outlined, color: days <= 2 ? Colors.deepOrange : Colors.green),
                    title: Text(days < 0 ? 'App 签名已过期' : 'App 签名还剩 $days 天到期',
                        style: TextStyle(color: days <= 2 ? Colors.black87 : null)),
                    subtitle: Text('到期日 ${_date(app.signExpiry!)} · 查看续签方法', style: TextStyle(color: days <= 2 ? Colors.black54 : null)),
                    onTap: () => showRenewHelp(context),
                  ),
                ),
              ),
            const SectionTitle('服务器'),
            GroupCard(children: [
              ListTile(
                title: const Text('地址与口令'),
                subtitle: Text(s.server.isEmpty ? '未设置' : s.server),
                trailing: const Icon(Icons.chevron_right),
                onTap: () => Navigator.of(context).push(MaterialPageRoute(builder: (_) => const ServerPage())),
              ),
              ListTile(
                title: const Text('状态'),
                trailing: Text(_sigText(app.sig)),
              ),
            ]),
            const SectionTitle('本机'),
            GroupCard(children: [
              ListTile(
                title: const Text('本机名称'),
                subtitle: const Text('显示在电脑屏幕顶部的被控提示条里'),
                trailing: Text(s.deviceName),
                onTap: () async {
                  final ctl = TextEditingController(text: s.deviceName);
                  final v = await showDialog<String>(
                    context: context,
                    builder: (ctx) => AlertDialog(
                      title: const Text('本机名称'),
                      content: TextField(controller: ctl, autofocus: true, maxLength: 20),
                      actions: [
                        TextButton(onPressed: () => Navigator.pop(ctx), child: const Text('取消')),
                        FilledButton(onPressed: () => Navigator.pop(ctx, ctl.text.trim()), child: const Text('保存')),
                      ],
                    ),
                  );
                  if (v != null && v.isNotEmpty) {
                    s.deviceName = v;
                    await app.store.saveSettings();
                    app.sig.restart();
                  }
                },
              ),
            ]),
            const SectionTitle('远控'),
            GroupCard(children: [
              _pick(context, '默认线路', LineMode.label(s.defaultMode), () async {
                final v = await pickOne<String>(context, '默认线路', [for (final m in LineMode.all) (m, LineMode.label(m), LineMode.desc(m))], s.defaultMode);
                if (v != null) {
                  s.defaultMode = v;
                  app.store.saveSettings();
                }
              }),
              _pick(context, '默认操控方式', ControlMode.label(s.controlMode), () async {
                final v = await pickOne<String>(context, '默认操控方式', [
                  (ControlMode.trackpad, '触控板模式', '手指移动指针，适合办公，精度高'),
                  (ControlMode.touch, '触屏模式', '点哪里就点哪里，适合简单操作'),
                ], s.controlMode);
                if (v != null) {
                  s.controlMode = v;
                  app.store.saveSettings();
                }
              }),
              _pick(context, '默认画质', presetById(s.quality).label, () async {
                final v = await _pickQuality(context, '默认画质', s.quality);
                if (v != null) {
                  s.quality = v;
                  app.store.saveSettings();
                }
              }),
              _pick(context, '蜂窝网络下画质', presetById(s.cellularQuality).label, () async {
                final v = await _pickQuality(context, '蜂窝网络下画质', s.cellularQuality);
                if (v != null) {
                  s.cellularQuality = v;
                  app.store.saveSettings();
                }
              }),
              _pick(context, '帧率上限', '${s.fps} 帧', () async {
                final v = await pickOne<int>(context, '帧率上限', [for (final f in fpsChoices) (f, '$f 帧', f > 60 ? '电脑显示器刷新率要够，游戏用' : null)], s.fps);
                if (v != null) {
                  s.fps = v;
                  app.store.saveSettings();
                }
              }),
              ListTile(
                title: const Text('手势说明'),
                trailing: const Icon(Icons.chevron_right),
                onTap: () => Navigator.of(context).push(MaterialPageRoute(builder: (_) => const GestureHelpPage())),
              ),
            ]),
            const SectionTitle('关于'),
            GroupCard(children: [
              const ListTile(title: Text('咫尺远程'), trailing: Text('M2 预览版')),
              const ListTile(title: Text('源代码'), subtitle: Text('github.com/Felis-desuwa/zhichi')),
              ListTile(title: const Text('续签方法'), trailing: const Icon(Icons.chevron_right), onTap: () => showRenewHelp(context)),
            ]),
          ]);
        },
      ),
    );
  }

  Widget _pick(BuildContext context, String title, String value, VoidCallback onTap) =>
      ListTile(title: Text(title), trailing: Text(value), onTap: onTap);

  Future<String?> _pickQuality(BuildContext context, String title, String cur) => pickOne<String>(
      context, title, [for (final p in qualityPresets.where((p) => p.id != 'custom')) (p.id, p.label, '${p.kbps ~/ 1000} Mbps${p.maxFps != null ? '，最高 ${p.maxFps} 帧' : ''}，每小时约 ${(p.kbps * 3600 / 8 / 1000 / 1000).toStringAsFixed(1)} GB')], cur);

  static String _sigText(SignalClient s) => switch (s.state) {
        SigState.online => '已连接${s.rttMs != null ? ' · ${s.rttMs} ms' : ''}',
        SigState.connecting => '连接中…',
        SigState.authFailed => '口令错误',
        SigState.offline => '断开，重连中',
        SigState.idle => '未连接',
      };

  static String _date(DateTime d) => '${d.year}-${d.month.toString().padLeft(2, '0')}-${d.day.toString().padLeft(2, '0')}';
}

/// 服务器地址与口令。地址可以只填域名，会自动补成 wss://域名/ws。
class ServerPage extends StatefulWidget {
  const ServerPage({super.key});
  @override
  State<ServerPage> createState() => _ServerPageState();
}

class _ServerPageState extends State<ServerPage> {
  final _addr = TextEditingController(text: app.store.settings.server);
  final _tok = TextEditingController(text: app.store.token);
  bool _hide = true;

  static String normalize(String s) {
    s = s.trim();
    if (s.isEmpty) return s;
    if (s.startsWith('https://')) s = 'wss://${s.substring(8)}';
    if (s.startsWith('http://')) s = 'ws://${s.substring(7)}';
    if (!s.startsWith('ws://') && !s.startsWith('wss://')) s = 'wss://$s';
    final u = Uri.parse(s);
    if (u.path.isEmpty || u.path == '/') s = '${s.replaceAll(RegExp(r'/+$'), '')}/ws';
    return s;
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(title: const Text('服务器')),
      body: ListenableBuilder(
        listenable: app.sig,
        builder: (context, _) => ListView(padding: const EdgeInsets.all(20), children: [
          TextField(
            controller: _addr,
            keyboardType: TextInputType.url,
            autocorrect: false,
            decoration: const InputDecoration(labelText: '服务器地址', hintText: 'relay.example.com', helperText: '只填域名即可，自动补成 wss://域名/ws'),
          ),
          const SizedBox(height: 12),
          TextField(
            controller: _tok,
            obscureText: _hide,
            autocorrect: false,
            decoration: InputDecoration(
              labelText: '服务器口令',
              helperText: 'VPS 上 /etc/zhichi/server.json 里的 token',
              suffixIcon: IconButton(icon: Icon(_hide ? Icons.visibility_off : Icons.visibility), onPressed: () => setState(() => _hide = !_hide)),
            ),
          ),
          const SizedBox(height: 20),
          FilledButton(
            onPressed: () async {
              await app.store.setServer(normalize(_addr.text), _tok.text);
              _addr.text = app.store.settings.server;
              app.sig.restart();
              app.sig.start();
            },
            child: const Text('保存并连接'),
          ),
          const SizedBox(height: 16),
          Row(children: [
            Icon(Icons.circle, size: 9, color: app.sig.isOnline ? Colors.green : Colors.orange),
            const SizedBox(width: 8),
            Expanded(child: Text(app.sig.isOnline ? '已连接${app.sig.rttMs != null ? ' · ${app.sig.rttMs} ms' : ''}' : (app.sig.error ?? '未连接'))),
          ]),
          const SizedBox(height: 24),
          const Text('也可以在电脑上运行 zhichi-host -qr，用「设备 → ＋ → 扫码绑定」一次填好服务器和设备。', style: TextStyle(fontSize: 13)),
        ]),
      ),
    );
  }
}

void showRenewHelp(BuildContext context) {
  showModalBottomSheet(
    context: context,
    showDragHandle: true,
    isScrollControlled: true,
    builder: (ctx) => const SafeArea(
      child: Padding(
        padding: EdgeInsets.fromLTRB(24, 0, 24, 24),
        child: Column(mainAxisSize: MainAxisSize.min, crossAxisAlignment: CrossAxisAlignment.start, children: [
          Text('续签方法', style: TextStyle(fontSize: 18, fontWeight: FontWeight.w600)),
          SizedBox(height: 12),
          Text('免费 Apple ID 签的 App 每 7 天过期一次，过期后打不开，但数据都在。\n\n'
              '1. iPhone 用数据线连上电脑，打开 Sideloadly。\n'
              '2. 把同一个 zhichi.ipa 拖进去，用同一个 Apple ID 点 Start。\n'
              '3. 装完即续满 7 天，设备列表和密钥都保留。\n\n'
              '想省事可以装 SideStore，在手机上就能自动续签。'),
        ]),
      ),
    ),
  );
}
