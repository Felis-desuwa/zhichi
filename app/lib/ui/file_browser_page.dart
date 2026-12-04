// 浏览电脑上的文件：点文件夹进入，点文件下载到手机；右上角上传手机里的文件。
import 'package:file_picker/file_picker.dart';
import 'package:material_ui/material_ui.dart';

import '../app_state.dart';
import '../core/file_hub.dart';
import '../core/files.dart';
import 'common.dart';
import 'files_page.dart';

class FileBrowserPage extends StatefulWidget {
  const FileBrowserPage({super.key, required this.deviceId});
  final String deviceId;
  @override
  State<FileBrowserPage> createState() => _FileBrowserPageState();
}

class _FileBrowserPageState extends State<FileBrowserPage> {
  late final FileConn conn = app.files.conn(widget.deviceId);
  Listing? _list;
  String _path = '';
  String? _err;
  bool _loading = false;

  @override
  void initState() {
    super.initState();
    conn.acquire();
    _open('');
  }

  @override
  void dispose() {
    conn.release();
    super.dispose();
  }

  Future<void> _open(String path) async {
    setState(() {
      _loading = true;
      _err = null;
    });
    try {
      await conn.ensure();
      final l = await conn.client.ls(path);
      if (!mounted) return;
      setState(() {
        _list = l;
        _path = l.path;
      });
    } catch (e) {
      if (mounted) setState(() => _err = '$e');
    } finally {
      if (mounted) setState(() => _loading = false);
    }
  }

  Future<void> _upload() async {
    final files = await FilePicker.pickFiles(type: FileType.any);
    if (files.isEmpty || !mounted) return;
    final here = _list != null && !_list!.isRoot;
    for (final f in files) {
      await app.files.upload(widget.deviceId, f, dir: here ? _path : '');
    }
    if (mounted) snack(context, '已加入传输列表：${files.length} 个文件传到${here ? '当前文件夹' : '电脑的「下载/咫尺远程」'}');
  }

  void _download(FileEntry e) {
    app.files.download(widget.deviceId, e);
    snack(context, '开始下载 ${e.name}');
  }

  @override
  Widget build(BuildContext context) {
    final name = app.store.device(widget.deviceId)?.name ?? widget.deviceId;
    final l = _list;
    return Scaffold(
      appBar: AppBar(
        title: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Text(name.isEmpty ? '电脑文件' : name),
          Text(_path.isEmpty ? '常用位置' : _path, style: Theme.of(context).textTheme.bodySmall, overflow: TextOverflow.ellipsis),
        ]),
        actions: [
          IconButton(tooltip: '传输列表', icon: const Icon(Icons.swap_vert), onPressed: () => Navigator.of(context).push(MaterialPageRoute(builder: (_) => const TransfersPage()))),
          IconButton(tooltip: '刷新', icon: const Icon(Icons.refresh), onPressed: () => _open(_path)),
        ],
      ),
      floatingActionButton: FloatingActionButton.extended(onPressed: _upload, icon: const Icon(Icons.upload), label: const Text('上传')),
      body: PopScope(
        canPop: l == null || l.isRoot,
        onPopInvokedWithResult: (didPop, _) {
          if (!didPop && l != null) _open(l.parent);
        },
        child: Column(children: [
          if (_loading) const LinearProgressIndicator(minHeight: 2),
          Expanded(child: _body(l)),
        ]),
      ),
    );
  }

  Widget _body(Listing? l) {
    if (_err != null) {
      return Center(
        child: Padding(
          padding: const EdgeInsets.all(32),
          child: Column(mainAxisSize: MainAxisSize.min, children: [
            Text(_err!, textAlign: TextAlign.center),
            const SizedBox(height: 12),
            FilledButton(onPressed: () => _open(_path), child: const Text('重试')),
          ]),
        ),
      );
    }
    if (l == null) {
      return Center(child: Text(conn.state == ConnState.connecting ? '正在连接电脑…' : ''));
    }
    return RefreshIndicator(
      onRefresh: () => _open(_path),
      child: ListView(key: ValueKey(l.path), padding: const EdgeInsets.only(bottom: 88), children: [ // 换目录时回到顶部
        if (!l.isRoot)
          ListTile(leading: const Icon(Icons.arrow_upward), title: const Text('上一级'), onTap: () => _open(l.parent)),
        if (l.items.isEmpty) const Padding(padding: EdgeInsets.all(32), child: Center(child: Text('空文件夹'))),
        for (final e in l.items)
          ListTile(
            leading: Icon(e.dir ? (l.isRoot && e.name.endsWith(':\\') ? Icons.storage : Icons.folder) : _icon(e.name),
                color: e.dir ? Colors.amber.shade700 : null),
            title: Text(e.name, overflow: TextOverflow.ellipsis),
            subtitle: e.dir ? null : Text('${fmtSize(e.size)}${e.mtime != null ? ' · ${_date(e.mtime!)}' : ''}'),
            trailing: e.dir ? const Icon(Icons.chevron_right) : const Icon(Icons.download_outlined),
            onTap: () => e.dir ? _open(e.path) : _download(e),
          ),
      ]),
    );
  }

  static IconData _icon(String n) {
    final ext = n.contains('.') ? n.split('.').last.toLowerCase() : '';
    if (const {'jpg', 'jpeg', 'png', 'gif', 'heic', 'webp', 'bmp'}.contains(ext)) return Icons.image_outlined;
    if (const {'mp4', 'mov', 'mkv', 'avi'}.contains(ext)) return Icons.movie_outlined;
    if (const {'zip', 'rar', '7z'}.contains(ext)) return Icons.folder_zip_outlined;
    if (const {'pdf', 'doc', 'docx', 'xls', 'xlsx', 'ppt', 'pptx', 'txt', 'md'}.contains(ext)) return Icons.description_outlined;
    return Icons.insert_drive_file_outlined;
  }

  static String _date(DateTime d) =>
      '${d.year}-${d.month.toString().padLeft(2, '0')}-${d.day.toString().padLeft(2, '0')} ${d.hour.toString().padLeft(2, '0')}:${d.minute.toString().padLeft(2, '0')}';
}
