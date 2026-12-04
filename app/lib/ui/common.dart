// 各页面共用：发起连接（必要时输入设备密码）、绑定码处理、小组件。
import 'package:material_ui/material_ui.dart';

import '../app_state.dart';
import '../core/auth.dart';
import '../core/unlock.dart';
import 'session/session_page.dart';

String fmtId(String id) => id.replaceAllMapped(RegExp(r'(\d{3})(?=\d)'), (m) => '${m[1]} ');

/// 进入桌面：没有保存过密钥就先问设备密码。
Future<void> openSession(BuildContext context, String id, {String? name}) async {
  final store = app.store;
  if (!app.sig.configured) {
    snack(context, '先在「我的」里设置服务器，或扫码绑定电脑');
    return;
  }
  final dev = store.device(id) ?? await store.upsertDevice(id, name: name);
  var key = store.keyOf(id);
  if (key == null) {
    if (!context.mounted) return;
    final pw = await askPassword(context, dev.name.isNotEmpty ? dev.name : fmtId(id));
    if (pw == null || !context.mounted) return;
    final k = await runBusy(context, '正在验证…', () => deriveKey(id, pw));
    if (k == null) return;
    key = k;
    await store.upsertDevice(id, key: k); // 只保存派生密钥；密码不对时会被删掉
  }
  if (!context.mounted) return;
  await Navigator.of(context).push(MaterialPageRoute(builder: (_) => SessionPage(device: dev, keyBytes: key!)));
}

Future<String?> askPassword(BuildContext context, String title) {
  final ctl = TextEditingController();
  var hide = true;
  return showDialog<String>(
    context: context,
    builder: (ctx) => StatefulBuilder(
      builder: (ctx, set) => AlertDialog(
        title: Text('连接 $title'),
        content: Column(mainAxisSize: MainAxisSize.min, crossAxisAlignment: CrossAxisAlignment.start, children: [
          TextField(
            controller: ctl,
            autofocus: true,
            obscureText: hide,
            decoration: InputDecoration(
              labelText: '设备密码',
              suffixIcon: IconButton(icon: Icon(hide ? Icons.visibility_off : Icons.visibility), onPressed: () => set(() => hide = !hide)),
            ),
            onSubmitted: (v) => Navigator.pop(ctx, v),
          ),
          const SizedBox(height: 8),
          const Text('电脑上用 zhichi-host -set-password 设置的密码。手机只保存由它算出的密钥。', style: TextStyle(fontSize: 12)),
        ]),
        actions: [
          TextButton(onPressed: () => Navigator.pop(ctx), child: const Text('取消')),
          FilledButton(onPressed: () => Navigator.pop(ctx, ctl.text), child: const Text('连接')),
        ],
      ),
    ),
  );
}

/// 显示一个不可取消的进度框执行 f；出错时提示并返回 null。
Future<T?> runBusy<T>(BuildContext context, String label, Future<T> Function() f) async {
  showDialog(
    context: context,
    barrierDismissible: false,
    builder: (_) => PopScope(
      canPop: false,
      child: AlertDialog(content: Row(children: [const CircularProgressIndicator(), const SizedBox(width: 20), Text(label)])),
    ),
  );
  try {
    return await f();
  } catch (e) {
    if (context.mounted) snack(context, '$e');
    return null;
  } finally {
    if (context.mounted) Navigator.of(context, rootNavigator: true).pop();
  }
}

void snack(BuildContext context, String msg) {
  ScaffoldMessenger.of(context)
    ..hideCurrentSnackBar()
    ..showSnackBar(SnackBar(content: Text(msg), behavior: SnackBarBehavior.floating));
}

/// 处理扫码或粘贴的绑定链接。返回提示文字。
Future<String?> applyBind(BuildContext context, String raw) async {
  final BindInfo b;
  try {
    b = BindInfo.parse(raw.trim());
  } on FormatException catch (e) {
    return e.message;
  }
  final store = app.store;
  final cur = store.settings.server;
  if (cur.isNotEmpty && cur != b.server) {
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Text('换成新的服务器？'),
        content: Text('这台电脑用的是另一台服务器：\n${b.server}\n\n当前：$cur'),
        actions: [
          TextButton(onPressed: () => Navigator.pop(ctx, false), child: const Text('取消')),
          FilledButton(onPressed: () => Navigator.pop(ctx, true), child: const Text('替换')),
        ],
      ),
    );
    if (ok != true) return null;
  }
  if (cur != b.server || (b.token.isNotEmpty && b.token != store.token)) {
    await store.setServer(b.server, b.token.isNotEmpty ? b.token : store.token);
    app.sig.restart();
  }
  app.sig.start();
  await store.upsertDevice(b.id, name: b.name, key: b.key);
  return '已添加 ${b.name.isNotEmpty ? b.name : fmtId(b.id)}';
}

class SectionTitle extends StatelessWidget {
  const SectionTitle(this.text, {super.key});
  final String text;
  @override
  Widget build(BuildContext context) => Padding(
        padding: const EdgeInsets.fromLTRB(20, 18, 20, 8),
        child: Text(text, style: Theme.of(context).textTheme.labelLarge?.copyWith(color: Theme.of(context).colorScheme.outline)),
      );
}

class GroupCard extends StatelessWidget {
  const GroupCard({super.key, required this.children});
  final List<Widget> children;
  @override
  Widget build(BuildContext context) => Padding(
        padding: const EdgeInsets.symmetric(horizontal: 16),
        child: Card(
          clipBehavior: Clip.antiAlias,
          shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(14)),
          child: Column(children: [
            for (var i = 0; i < children.length; i++) ...[
              if (i > 0) const Divider(height: 0.5, indent: 16),
              children[i],
            ],
          ]),
        ),
      );
}

/// 选择列表弹窗。
Future<T?> pickOne<T>(BuildContext context, String title, List<(T, String, String?)> options, T current) {
  return showModalBottomSheet<T>(
    context: context,
    showDragHandle: true,
    builder: (ctx) => SafeArea(
      child: Column(mainAxisSize: MainAxisSize.min, crossAxisAlignment: CrossAxisAlignment.start, children: [
        Padding(padding: const EdgeInsets.fromLTRB(24, 0, 24, 8), child: Text(title, style: Theme.of(ctx).textTheme.titleMedium)),
        for (final (v, label, sub) in options)
          ListTile(
            title: Text(label),
            subtitle: sub == null ? null : Text(sub),
            trailing: v == current ? Icon(Icons.check, color: Theme.of(ctx).colorScheme.primary) : null,
            onTap: () => Navigator.pop(ctx, v),
          ),
        const SizedBox(height: 8),
      ]),
    ),
  );
}

// ---------- M3：远程解锁、电源操作 ----------

/// 取出解锁用的开机密码：钥匙串里有就先过 Face ID；没有就让用户输入，可选保存。
Future<String?> getUnlockPassword(BuildContext context, String deviceId) async {
  final saved = await app.store.hasUnlockPassword(deviceId);
  if (saved) {
    final pw = await obtainUnlockPassword(app.store, deviceId);
    if (pw == null && context.mounted) snack(context, '身份验证没有通过');
    return pw;
  }
  if (!context.mounted) return null;
  return askUnlockPassword(context, deviceId);
}

/// 输入（并可保存）电脑的开机密码。
Future<String?> askUnlockPassword(BuildContext context, String deviceId) {
  final ctl = TextEditingController();
  var save = true;
  return showDialog<String>(
    context: context,
    builder: (ctx) => StatefulBuilder(
      builder: (ctx, set) => AlertDialog(
        title: const Text('电脑开机密码'),
        content: Column(mainAxisSize: MainAxisSize.min, crossAxisAlignment: CrossAxisAlignment.start, children: [
          TextField(controller: ctl, autofocus: true, obscureText: true, decoration: const InputDecoration(labelText: 'Windows 登录密码或 PIN')),
          const SizedBox(height: 8),
          CheckboxListTile(
            contentPadding: EdgeInsets.zero,
            value: save,
            onChanged: (v) => set(() => save = v!),
            title: const Text('保存到钥匙串', style: TextStyle(fontSize: 14)),
            subtitle: const Text('下次用 Face ID 验证后自动填写', style: TextStyle(fontSize: 12)),
          ),
          const Text('密码只存在这台 iPhone 上，经端到端加密的连接发给电脑，服务器看不到。', style: TextStyle(fontSize: 12)),
        ]),
        actions: [
          TextButton(onPressed: () => Navigator.pop(ctx), child: const Text('取消')),
          FilledButton(
            onPressed: () async {
              final pw = ctl.text;
              if (pw.isEmpty) return;
              if (save) await app.store.setUnlockPassword(deviceId, pw);
              if (ctx.mounted) Navigator.pop(ctx, pw);
            },
            child: const Text('确定'),
          ),
        ],
      ),
    ),
  );
}

const powerLabels = {'lock': '锁屏', 'restart': '重启', 'shutdown': '关机', 'cancel': '取消定时关机'};

Future<bool> confirmPower(BuildContext context, String op, {int delay = 0}) async {
  if (op == 'lock' || op == 'cancel') return true;
  final what = delay > 0 ? '${delay ~/ 60} 分钟后${powerLabels[op]}' : '立即${powerLabels[op]}';
  final ok = await showDialog<bool>(
    context: context,
    builder: (ctx) => AlertDialog(
      title: Text('$what？'),
      content: Text(delay > 0 ? '到时会强制关闭电脑上的程序，未保存的内容会丢失。可以随时取消。' : '会强制关闭电脑上的程序，未保存的内容会丢失。关机后要等电脑再次开机才能连接。'),
      actions: [
        TextButton(onPressed: () => Navigator.pop(ctx, false), child: const Text('取消')),
        FilledButton(style: FilledButton.styleFrom(backgroundColor: Colors.red), onPressed: () => Navigator.pop(ctx, true), child: Text(powerLabels[op]!)),
      ],
    ),
  );
  return ok == true;
}

/// 选择定时关机的时间（秒）。
Future<int?> pickShutdownDelay(BuildContext context) => pickOne<int>(context, '定时关机', [
      (15 * 60, '15 分钟后', null),
      (30 * 60, '30 分钟后', null),
      (60 * 60, '1 小时后', null),
      (2 * 3600, '2 小时后', null),
    ], -1);

/// 不进桌面，直接对电脑做电源操作（走只传文件的轻量连接）。
Future<void> quickPower(BuildContext context, String deviceId, String op, {int delay = 0}) async {
  if (!await confirmPower(context, op, delay: delay) || !context.mounted) return;
  final c = app.files.conn(deviceId)..acquire();
  try {
    final r = await runBusy(context, '正在连接电脑…', () => c.request({'t': 'power', 'op': op, 'delay': delay}, 'power'));
    if (r != null && context.mounted) snack(context, (r['msg'] ?? '').toString());
  } finally {
    c.release();
  }
}

/// 不进桌面，直接远程解锁。
Future<void> quickUnlock(BuildContext context, String deviceId) async {
  final pw = await getUnlockPassword(context, deviceId);
  if (pw == null || !context.mounted) return;
  final c = app.files.conn(deviceId)..acquire();
  try {
    final r = await runBusy(context, '正在解锁…', () => c.request({'t': 'unlock', 'pw': pw}, 'unlock', timeout: const Duration(seconds: 20)));
    if (r != null && context.mounted) snack(context, (r['msg'] ?? '').toString());
  } finally {
    c.release();
  }
}
