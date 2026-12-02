// 设备首页：服务器状态条、我的设备、最近连接。右上角「＋」扫码绑定或输入设备 ID。
import 'package:material_ui/material_ui.dart';

import '../app_state.dart';
import '../core/auth.dart';
import '../core/signal.dart';
import '../core/store.dart';
import 'common.dart';
import 'device_page.dart';
import 'me_page.dart';
import 'scan_page.dart';

class DevicesPage extends StatelessWidget {
  const DevicesPage({super.key});

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(
        title: const Text('设备', style: TextStyle(fontWeight: FontWeight.w600)),
        actions: [
          PopupMenuButton<String>(
            icon: const Icon(Icons.add_circle_outline),
            tooltip: '添加设备',
            onSelected: (v) => _onAdd(context, v),
            itemBuilder: (_) => const [
              PopupMenuItem(value: 'scan', child: ListTile(leading: Icon(Icons.qr_code_scanner), title: Text('扫码绑定'))),
              PopupMenuItem(value: 'id', child: ListTile(leading: Icon(Icons.dialpad), title: Text('输入设备 ID'))),
              PopupMenuItem(value: 'paste', child: ListTile(leading: Icon(Icons.link), title: Text('粘贴绑定链接'))),
            ],
          ),
        ],
      ),
      body: ListenableBuilder(
        listenable: Listenable.merge([app.store, app.sig]),
        builder: (context, _) {
          final store = app.store, sig = app.sig;
          final saved = [...store.devices]..sort((a, b) => b.lastUsed.compareTo(a.lastUsed));
          final unbound = sig.online.where((d) => store.device(d.id) == null).toList();
          return RefreshIndicator(
            onRefresh: () async => sig.restart(),
            child: ListView(padding: const EdgeInsets.only(bottom: 24), children: [
              if ((app.signDaysLeft ?? 99) <= 2) _signBanner(context),
              _serverBar(context, sig),
              if (saved.isEmpty && unbound.isEmpty) _empty(context),
              if (saved.isNotEmpty) ...[
                const SectionTitle('我的设备'),
                for (final d in saved) _DeviceCard(dev: d, online: sig.isDeviceOnline(d.id), hasKey: store.keyOf(d.id) != null),
              ],
              if (unbound.isNotEmpty) ...[
                const SectionTitle('服务器上的其他电脑'),
                for (final d in unbound) _DeviceCard(dev: SavedDevice(id: d.id, name: d.name), online: true, hasKey: false, unbound: true),
              ],
              if (store.recents.isNotEmpty) ...[
                const SectionTitle('最近连接'),
                GroupCard(children: [
                  for (final r in store.recents.take(5))
                    ListTile(
                      dense: true,
                      leading: const Icon(Icons.history),
                      title: Text(r.name),
                      subtitle: Text(_ago(r.at)),
                      trailing: Text(_dur(r.seconds), style: Theme.of(context).textTheme.bodySmall),
                      onTap: () => openSession(context, r.id, name: r.name),
                    ),
                ]),
              ],
            ]),
          );
        },
      ),
    );
  }

  Future<void> _onAdd(BuildContext context, String v) async {
    switch (v) {
      case 'scan':
        final msg = await Navigator.of(context).push<String>(MaterialPageRoute(builder: (_) => const ScanPage()));
        if (msg != null && context.mounted) snack(context, msg);
      case 'id':
        await _addById(context);
      case 'paste':
        final ctl = TextEditingController();
        final raw = await showDialog<String>(
          context: context,
          builder: (ctx) => AlertDialog(
            title: const Text('粘贴绑定链接'),
            content: TextField(controller: ctl, autofocus: true, maxLines: 3, decoration: const InputDecoration(hintText: 'zhichi://bind?...')),
            actions: [
              TextButton(onPressed: () => Navigator.pop(ctx), child: const Text('取消')),
              FilledButton(onPressed: () => Navigator.pop(ctx, ctl.text), child: const Text('添加')),
            ],
          ),
        );
        if (raw == null || !context.mounted) return;
        final msg = await applyBind(context, raw);
        if (msg != null && context.mounted) snack(context, msg);
    }
  }

  Future<void> _addById(BuildContext context) async {
    final id = TextEditingController(), name = TextEditingController(), pw = TextEditingController();
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Text('输入设备 ID'),
        content: Column(mainAxisSize: MainAxisSize.min, children: [
          TextField(controller: id, autofocus: true, keyboardType: TextInputType.number, decoration: const InputDecoration(labelText: '设备 ID（9 位数字）')),
          TextField(controller: name, decoration: const InputDecoration(labelText: '备注名（可选）')),
          TextField(controller: pw, obscureText: true, decoration: const InputDecoration(labelText: '设备密码')),
        ]),
        actions: [
          TextButton(onPressed: () => Navigator.pop(ctx, false), child: const Text('取消')),
          FilledButton(onPressed: () => Navigator.pop(ctx, true), child: const Text('添加')),
        ],
      ),
    );
    if (ok != true || !context.mounted) return;
    final did = id.text.replaceAll(RegExp(r'\D'), '');
    if (did.length < 6) {
      snack(context, '设备 ID 不对');
      return;
    }
    final key = pw.text.isEmpty ? null : await runBusy(context, '正在计算密钥…', () => deriveKey(did, pw.text));
    await app.store.upsertDevice(did, name: name.text.trim(), key: key);
    if (context.mounted) snack(context, '已添加');
  }

  Widget _signBanner(BuildContext context) {
    final days = app.signDaysLeft!;
    return Padding(
      padding: const EdgeInsets.fromLTRB(16, 4, 16, 0),
      child: Material(
        color: days < 0 ? Colors.red.shade100 : Colors.orange.shade100,
        borderRadius: BorderRadius.circular(12),
        child: ListTile(
          dense: true,
          leading: const Icon(Icons.schedule, color: Colors.deepOrange),
          title: Text(days < 0 ? 'App 签名已过期' : 'App 签名还剩 $days 天到期', style: const TextStyle(color: Colors.black87)),
          subtitle: const Text('用 Sideloadly 重新安装一次即可续签，数据不会丢', style: TextStyle(color: Colors.black54)),
          onTap: () => showRenewHelp(context),
        ),
      ),
    );
  }

  Widget _serverBar(BuildContext context, SignalClient sig) {
    final cs = Theme.of(context).colorScheme;
    final (Color color, String text) = switch (sig.state) {
      _ when !sig.configured => (cs.outline, '还没有设置服务器'),
      SigState.online => (Colors.green, '服务器已连接${sig.rttMs != null ? ' · ${sig.rttMs} ms' : ''}'),
      SigState.connecting => (Colors.orange, '正在连接服务器…'),
      SigState.authFailed => (cs.error, sig.error ?? '服务器口令错误'),
      SigState.offline => (Colors.orange, '${sig.error ?? '服务器断开'}，重连中…'),
      SigState.idle => (cs.outline, '未连接'),
    };
    return Padding(
      padding: const EdgeInsets.fromLTRB(16, 8, 16, 0),
      child: Material(
        color: cs.surfaceContainerHighest.withValues(alpha: 0.6),
        borderRadius: BorderRadius.circular(12),
        child: InkWell(
          borderRadius: BorderRadius.circular(12),
          onTap: () => Navigator.of(context).push(MaterialPageRoute(builder: (_) => const ServerPage())),
          child: Padding(
            padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 10),
            child: Row(children: [
              Icon(Icons.circle, size: 9, color: color),
              const SizedBox(width: 10),
              Expanded(child: Text(text, style: const TextStyle(fontSize: 13.5))),
              Icon(Icons.chevron_right, size: 18, color: cs.outline),
            ]),
          ),
        ),
      ),
    );
  }

  Widget _empty(BuildContext context) => Padding(
        padding: const EdgeInsets.fromLTRB(32, 48, 32, 0),
        child: Column(children: [
          Icon(Icons.devices_other_outlined, size: 56, color: Theme.of(context).colorScheme.outline),
          const SizedBox(height: 12),
          const Text('还没有设备', style: TextStyle(fontSize: 16, fontWeight: FontWeight.w600)),
          const SizedBox(height: 8),
          const Text('在电脑上运行 zhichi-host -qr 显示二维码，\n然后点右上角「＋ → 扫码绑定」。', textAlign: TextAlign.center),
          const SizedBox(height: 16),
          FilledButton.icon(
            icon: const Icon(Icons.qr_code_scanner),
            label: const Text('扫码绑定'),
            onPressed: () => _onAdd(context, 'scan'),
          ),
        ]),
      );

  static String _ago(int ms) {
    final d = DateTime.now().difference(DateTime.fromMillisecondsSinceEpoch(ms));
    final t = DateTime.fromMillisecondsSinceEpoch(ms);
    final hm = '${t.hour.toString().padLeft(2, '0')}:${t.minute.toString().padLeft(2, '0')}';
    if (d.inDays == 0 && DateTime.now().day == t.day) return '今天 $hm';
    if (d.inDays <= 1) return '昨天 $hm';
    return '${t.month}月${t.day}日 $hm';
  }

  static String _dur(int s) => s < 60 ? '$s 秒' : s < 3600 ? '${s ~/ 60} 分钟' : '${s ~/ 3600} 小时 ${s % 3600 ~/ 60} 分';
}

class _DeviceCard extends StatelessWidget {
  const _DeviceCard({required this.dev, required this.online, required this.hasKey, this.unbound = false});
  final SavedDevice dev;
  final bool online, hasKey, unbound;

  @override
  Widget build(BuildContext context) {
    final cs = Theme.of(context).colorScheme;
    final name = dev.name.isNotEmpty ? dev.name : '未命名电脑';
    final sub = [
      'ID ${fmtId(dev.id)}',
      if (dev.mode.isNotEmpty && dev.mode != LineMode.auto) LineMode.label(dev.mode),
      if (!hasKey) '需要设备密码',
    ].join(' · ');
    return Padding(
      padding: const EdgeInsets.fromLTRB(16, 0, 16, 10),
      child: Card(
        shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(14)),
        clipBehavior: Clip.antiAlias,
        child: InkWell(
          onTap: unbound ? () => openSession(context, dev.id, name: dev.name) : () => Navigator.of(context).push(MaterialPageRoute(builder: (_) => DevicePage(id: dev.id))),
          child: Padding(
            padding: const EdgeInsets.fromLTRB(14, 14, 12, 14),
            child: Row(children: [
              Stack(clipBehavior: Clip.none, children: [
                Container(
                  width: 48,
                  height: 48,
                  decoration: BoxDecoration(color: cs.primaryContainer, borderRadius: BorderRadius.circular(12)),
                  child: Icon(Icons.desktop_windows_outlined, color: cs.onPrimaryContainer),
                ),
                Positioned(
                  right: -2,
                  bottom: -2,
                  child: Container(
                    width: 13,
                    height: 13,
                    decoration: BoxDecoration(
                      color: online ? Colors.green : Colors.grey,
                      shape: BoxShape.circle,
                      border: Border.all(color: Theme.of(context).cardColor, width: 2),
                    ),
                  ),
                ),
              ]),
              const SizedBox(width: 14),
              Expanded(
                child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                  Row(children: [
                    Flexible(child: Text(name, overflow: TextOverflow.ellipsis, style: const TextStyle(fontSize: 16, fontWeight: FontWeight.w600))),
                    const SizedBox(width: 6),
                    Text(online ? '在线' : '离线', style: TextStyle(fontSize: 12, color: online ? Colors.green : cs.outline)),
                  ]),
                  const SizedBox(height: 3),
                  Text(sub, style: TextStyle(fontSize: 12, color: cs.outline)),
                ]),
              ),
              FilledButton(
                onPressed: online ? () => openSession(context, dev.id, name: dev.name) : null,
                child: const Text('进入桌面'),
              ),
            ]),
          ),
        ),
      ),
    );
  }
}
