// 「文件」标签页：选电脑浏览文件、传输列表、已经下载到手机的文件。
import 'package:material_ui/material_ui.dart';
import 'package:share_plus/share_plus.dart';

import '../app_state.dart';
import '../core/file_hub.dart';
import '../core/files.dart';
import '../core/local_files.dart';
import 'common.dart';
import 'file_browser_page.dart';

class FilesPage extends StatefulWidget {
  const FilesPage({super.key});
  @override
  State<FilesPage> createState() => _FilesPageState();
}

class _FilesPageState extends State<FilesPage> {
  List<LocalFile> _local = const [];
  int _ver = -1;

  Future<void> _reload() async {
    final l = await listDownloads();
    if (mounted) setState(() => _local = l);
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(title: const Text('文件', style: TextStyle(fontWeight: FontWeight.w600))),
      body: ListenableBuilder(
        listenable: Listenable.merge([app.files, app.store, app.sig]),
        builder: (context, _) {
          if (_ver != app.files.downloadsVersion) {
            _ver = app.files.downloadsVersion;
            _reload();
          }
          final devices = [...app.store.devices]..sort((a, b) => b.lastUsed.compareTo(a.lastUsed));
          final ts = app.files.transfers;
          return RefreshIndicator(
            onRefresh: _reload,
            child: ListView(padding: const EdgeInsets.only(bottom: 24), children: [
              const SectionTitle('浏览电脑上的文件'),
              if (devices.isEmpty) const Padding(padding: EdgeInsets.symmetric(horizontal: 20), child: Text('还没有绑定电脑')),
              if (devices.isNotEmpty)
                GroupCard(children: [
                  for (final d in devices)
                    ListTile(
                      leading: Icon(Icons.desktop_windows_outlined, color: app.sig.isDeviceOnline(d.id) ? Colors.green : null),
                      title: Text(d.name.isNotEmpty ? d.name : fmtId(d.id)),
                      subtitle: Text(app.sig.isDeviceOnline(d.id) ? '在线' : '离线'),
                      trailing: const Icon(Icons.chevron_right),
                      enabled: app.sig.isDeviceOnline(d.id),
                      onTap: () => Navigator.of(context).push(MaterialPageRoute(builder: (_) => FileBrowserPage(deviceId: d.id))),
                    ),
                ]),
              if (ts.isNotEmpty) ...[
                Row(children: [
                  const Expanded(child: SectionTitle('传输列表')),
                  TextButton(onPressed: app.files.clearFinished, child: const Text('清除已完成')),
                  const SizedBox(width: 8),
                ]),
                GroupCard(children: [for (final t in ts.take(30)) TransferTile(t: t)]),
              ],
              const SectionTitle('手机上的文件'),
              if (_local.isEmpty)
                const Padding(
                  padding: EdgeInsets.symmetric(horizontal: 20),
                  child: Text('从电脑下载的文件会出现在这里，也能在「文件」App 的「我的 iPhone › 咫尺远程 › 下载」里找到。'),
                ),
              if (_local.isNotEmpty)
                GroupCard(children: [
                  for (final f in _local)
                    ListTile(
                      leading: const Icon(Icons.insert_drive_file_outlined),
                      title: Text(f.name, overflow: TextOverflow.ellipsis),
                      subtitle: Text(fmtSize(f.size)),
                      onTap: () => _share(f),
                      trailing: IconButton(
                        icon: const Icon(Icons.delete_outline),
                        onPressed: () async {
                          await deleteLocal(f);
                          _reload();
                        },
                      ),
                    ),
                ]),
            ]),
          );
        },
      ),
    );
  }

  Future<void> _share(LocalFile f) async {
    if (f.path.startsWith('内存/')) {
      snack(context, '网页调试版不能打开文件');
      return;
    }
    await SharePlus.instance.share(ShareParams(files: [XFile(f.path)]));
  }
}

class TransferTile extends StatelessWidget {
  const TransferTile({super.key, required this.t});
  final Transfer t;

  @override
  Widget build(BuildContext context) {
    final cs = Theme.of(context).colorScheme;
    final status = switch (t.state) {
      TState.queued => '等待中',
      TState.running => t.error.isNotEmpty ? t.error : '${fmtSize(t.done)} / ${fmtSize(t.size)} · ${fmtSize(t.speed.round())}/s',
      TState.done => t.upload ? '已传到电脑：${t.result}' : '已下载',
      TState.failed => '失败：${t.error}',
      TState.canceled => '已取消',
    };
    return ListTile(
      leading: Icon(t.upload ? Icons.upload : Icons.download, color: t.state == TState.failed ? cs.error : null),
      title: Text(t.name, overflow: TextOverflow.ellipsis),
      subtitle: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Text('${t.deviceName} · $status', maxLines: 2, overflow: TextOverflow.ellipsis, style: const TextStyle(fontSize: 12)),
        if (t.state == TState.running) Padding(padding: const EdgeInsets.only(top: 4), child: LinearProgressIndicator(value: t.progress)),
      ]),
      trailing: switch (t.state) {
        TState.queued || TState.running => IconButton(icon: const Icon(Icons.close), onPressed: () => app.files.cancel(t)),
        TState.failed || TState.canceled => IconButton(icon: const Icon(Icons.refresh), onPressed: () => app.files.retry(t)),
        TState.done => null,
      },
    );
  }
}

class TransfersPage extends StatelessWidget {
  const TransfersPage({super.key});
  @override
  Widget build(BuildContext context) => Scaffold(
        appBar: AppBar(title: const Text('传输列表'), actions: [TextButton(onPressed: app.files.clearFinished, child: const Text('清除已完成'))]),
        body: ListenableBuilder(
          listenable: app.files,
          builder: (context, _) => app.files.transfers.isEmpty
              ? const Center(child: Text('没有传输任务'))
              : ListView(children: [for (final t in app.files.transfers) TransferTile(t: t)]),
        ),
      );
}
