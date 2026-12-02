// 设备主页：进入桌面、连接线路、默认画质、重命名 / 忘记密码 / 移除。
import 'package:material_ui/material_ui.dart';

import '../app_state.dart';
import '../core/store.dart';
import 'common.dart';

class DevicePage extends StatelessWidget {
  const DevicePage({super.key, required this.id});
  final String id;

  @override
  Widget build(BuildContext context) {
    return ListenableBuilder(
      listenable: Listenable.merge([app.store, app.sig]),
      builder: (context, _) {
        final store = app.store;
        final d = store.device(id);
        if (d == null) return const Scaffold();
        final online = app.sig.isDeviceOnline(id);
        final cs = Theme.of(context).colorScheme;
        final name = d.name.isNotEmpty ? d.name : '未命名电脑';
        return Scaffold(
          appBar: AppBar(
            title: Text(name),
            actions: [
              PopupMenuButton<String>(
                onSelected: (v) => _menu(context, d, v),
                itemBuilder: (_) => [
                  const PopupMenuItem(value: 'rename', child: Text('重命名')),
                  if (store.keyOf(id) != null) const PopupMenuItem(value: 'forget', child: Text('忘记设备密码')),
                  const PopupMenuItem(value: 'remove', child: Text('移除设备', style: TextStyle(color: Colors.red))),
                ],
              ),
            ],
          ),
          body: ListView(padding: const EdgeInsets.only(bottom: 24), children: [
            Padding(
              padding: const EdgeInsets.all(16),
              child: Card(
                shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(16)),
                child: Padding(
                  padding: const EdgeInsets.all(20),
                  child: Column(children: [
                    AspectRatio(
                      aspectRatio: 16 / 9,
                      child: Container(
                        decoration: BoxDecoration(
                          borderRadius: BorderRadius.circular(12),
                          gradient: LinearGradient(colors: [cs.primaryContainer, cs.tertiaryContainer], begin: Alignment.topLeft, end: Alignment.bottomRight),
                        ),
                        child: Icon(Icons.desktop_windows_outlined, size: 56, color: cs.onPrimaryContainer),
                      ),
                    ),
                    const SizedBox(height: 14),
                    Row(children: [
                      Icon(Icons.circle, size: 9, color: online ? Colors.green : Colors.grey),
                      const SizedBox(width: 6),
                      Text(online ? '在线' : '离线'),
                      const Spacer(),
                      Text('ID ${fmtId(id)}', style: TextStyle(color: cs.outline)),
                    ]),
                    const SizedBox(height: 14),
                    SizedBox(
                      width: double.infinity,
                      height: 48,
                      child: FilledButton.icon(
                        icon: const Icon(Icons.open_in_full),
                        label: const Text('进入桌面', style: TextStyle(fontSize: 16)),
                        onPressed: online ? () => openSession(context, id, name: d.name) : null,
                      ),
                    ),
                    if (!online)
                      Padding(
                        padding: const EdgeInsets.only(top: 10),
                        child: Text('电脑不在线：确认被控端在运行、能连上服务器。远程开机在后续版本提供。',
                            style: TextStyle(fontSize: 12, color: cs.outline), textAlign: TextAlign.center),
                      ),
                  ]),
                ),
              ),
            ),
            const SectionTitle('连接'),
            GroupCard(children: [
              ListTile(
                title: const Text('连接线路'),
                subtitle: Text(d.mode.isEmpty ? '跟随默认（${LineMode.label(store.settings.defaultMode)}）' : LineMode.desc(d.mode)),
                trailing: Text(d.mode.isEmpty ? '默认' : LineMode.label(d.mode)),
                onTap: () async {
                  final v = await pickOne<String>(context, '连接线路', [
                    ('', '跟随默认', null),
                    for (final m in LineMode.all) (m, LineMode.label(m), LineMode.desc(m)),
                  ], d.mode);
                  if (v != null) {
                    d.mode = v;
                    store.updateDevice(d);
                  }
                },
              ),
              ListTile(
                title: const Text('默认画质'),
                trailing: Text(d.quality.isEmpty ? '跟随默认' : presetById(d.quality).label),
                onTap: () async {
                  final v = await pickOne<String>(context, '默认画质', [
                    ('', '跟随默认', '在「我的」里设置；蜂窝网络下用单独的画质'),
                    for (final p in qualityPresets.where((p) => p.id != 'custom')) (p.id, p.label, '${p.kbps ~/ 1000} Mbps'),
                  ], d.quality);
                  if (v != null) {
                    d.quality = v;
                    store.updateDevice(d);
                  }
                },
              ),
            ]),
            const SectionTitle('更多'),
            GroupCard(children: [
              ListTile(
                enabled: false,
                leading: const Icon(Icons.folder_outlined),
                title: const Text('文件传输'),
                subtitle: const Text('M3 提供'),
              ),
              ListTile(
                enabled: false,
                leading: const Icon(Icons.power_settings_new),
                title: const Text('锁屏 / 重启 / 关机'),
                subtitle: const Text('M3 提供（需要被控端以系统服务运行）'),
              ),
            ]),
          ]),
        );
      },
    );
  }

  Future<void> _menu(BuildContext context, SavedDevice d, String v) async {
    final store = app.store;
    switch (v) {
      case 'rename':
        final ctl = TextEditingController(text: d.name);
        final name = await showDialog<String>(
          context: context,
          builder: (ctx) => AlertDialog(
            title: const Text('重命名'),
            content: TextField(controller: ctl, autofocus: true),
            actions: [
              TextButton(onPressed: () => Navigator.pop(ctx), child: const Text('取消')),
              FilledButton(onPressed: () => Navigator.pop(ctx, ctl.text.trim()), child: const Text('保存')),
            ],
          ),
        );
        if (name != null && name.isNotEmpty) {
          d.name = name;
          store.updateDevice(d);
        }
      case 'forget':
        await store.forgetKey(d.id);
        if (context.mounted) snack(context, '已忘记，下次连接时重新输入设备密码');
      case 'remove':
        final ok = await showDialog<bool>(
          context: context,
          builder: (ctx) => AlertDialog(
            title: const Text('移除这台电脑？'),
            content: const Text('会删除手机上保存的设备密钥和连接记录，电脑本身不受影响。'),
            actions: [
              TextButton(onPressed: () => Navigator.pop(ctx, false), child: const Text('取消')),
              FilledButton(onPressed: () => Navigator.pop(ctx, true), child: const Text('移除')),
            ],
          ),
        );
        if (ok == true) {
          await store.removeDevice(d.id);
          if (context.mounted) Navigator.of(context).pop();
        }
    }
  }
}
