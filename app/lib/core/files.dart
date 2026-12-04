// 文件通道客户端，协议见 internal/host/files.go：文字消息是 JSON，二进制消息前 4 字节是小端 id。
import 'dart:async';
import 'dart:typed_data';

import 'package:cross_file/cross_file.dart';

/// 文件通道的发送端（RemoteSession 实现它；测试里换成假的被控端）。
abstract class FileTransport {
  bool get fileReady;
  Future<int> fileBuffered();
  void fileSend(Map<String, dynamic> m);
  Future<void> fileSendBinary(Uint8List b);
}

class FileEntry {
  final String name, path;
  final bool dir;
  final int size;
  final DateTime? mtime;
  const FileEntry(this.name, this.path, this.dir, this.size, this.mtime);
}

class Listing {
  final String path, parent;
  final List<FileEntry> items;
  const Listing(this.path, this.parent, this.items);
  bool get isRoot => path.isEmpty;
}

/// 本地写入端（下载用）。length 是已经写下的字节数，用来续传。
abstract class LocalSink {
  int get length;
  Future<void> write(Uint8List b);

  /// 写完后改成正式文件名，返回保存位置。
  Future<String> finish();
  Future<void> close();
}

/// 本地读取端（上传用）。
abstract class LocalSource {
  String get name;
  int get size;
  Future<Uint8List> read(int off, int n);
  Future<void> close();
}

class FileError implements Exception {
  final String message;
  const FileError(this.message);
  @override
  String toString() => message;
}

class CancelToken {
  bool canceled = false;
  void cancel() => canceled = true;
}

class _Down {
  final LocalSink sink;
  final Completer<void> done = Completer();
  final void Function(int got, int size)? progress;
  int size = -1, got = 0;
  Future<void> writing = Future.value();
  _Down(this.sink, this.progress);
}

class FileClient {
  FileClient();
  late FileTransport rs;

  int _next = 1;
  final _waiters = <int, ({Set<String> types, Completer<Map<String, dynamic>> c})>{};
  final _downs = <int, _Down>{};

  static const chunk = 32 << 10;

  void onText(Map<String, dynamic> m) {
    final id = (m['id'] as num?)?.toInt() ?? 0;
    final t = m['t'];
    final d = _downs[id];
    if (d != null) {
      if (t == 'get') {
        d.size = (m['size'] as num).toInt();
        d.progress?.call(d.got, d.size);
      } else if (t == 'get-end') {
        d.writing.then((_) {
          if (!d.done.isCompleted) d.done.complete();
        });
      } else if (t == 'err') {
        if (!d.done.isCompleted) d.done.completeError(FileError((m['msg'] ?? '下载失败').toString()));
      }
      return;
    }
    final w = _waiters[id];
    if (w == null) return;
    if (t == 'err') {
      _waiters.remove(id);
      w.c.completeError(FileError((m['msg'] ?? '出错了').toString()));
    } else if (w.types.contains(t)) {
      _waiters.remove(id);
      w.c.complete(m);
    }
  }

  void onBinary(Uint8List b) {
    if (b.length < 4) return;
    final id = ByteData.sublistView(b, 0, 4).getUint32(0, Endian.little);
    final d = _downs[id];
    if (d == null) return;
    final data = Uint8List.sublistView(b, 4);
    d.got += data.length;
    d.writing = d.writing.then((_) => d.sink.write(data));
    d.progress?.call(d.got, d.size);
  }

  /// 连接断了：所有等待中的请求都失败，上层负责重连后续传。
  void failAll(String why) {
    for (final w in _waiters.values) {
      if (!w.c.isCompleted) w.c.completeError(FileError(why));
    }
    _waiters.clear();
    for (final d in _downs.values) {
      if (!d.done.isCompleted) d.done.completeError(FileError(why));
    }
    _downs.clear();
  }

  Future<Map<String, dynamic>> _request(Map<String, dynamic> m, Set<String> reply, {Duration timeout = const Duration(seconds: 20)}) {
    final id = _next++;
    final c = Completer<Map<String, dynamic>>();
    _waiters[id] = (types: reply, c: c);
    rs.fileSend({...m, 'id': id});
    return c.future.timeout(timeout, onTimeout: () {
      _waiters.remove(id);
      throw const FileError('电脑没有响应');
    });
  }

  Future<Listing> ls(String path) async {
    final m = await _request({'t': 'ls', 'path': path}, {'ls'});
    final items = <FileEntry>[
      for (final it in (m['items'] as List? ?? []))
        FileEntry(
          it['n'] ?? '',
          it['p'] ?? '',
          it['d'] == true,
          (it['s'] as num?)?.toInt() ?? 0,
          it['m'] == null ? null : DateTime.fromMillisecondsSinceEpoch((it['m'] as num).toInt() * 1000),
        ),
    ];
    return Listing(m['path'] ?? '', m['parent'] ?? '', items);
  }

  /// 下载到 sink，从 sink 已有的长度处续传。
  Future<void> download(String path, LocalSink sink, {void Function(int got, int size)? progress, CancelToken? cancel}) async {
    final id = _next++;
    final d = _Down(sink, progress)..got = sink.length;
    _downs[id] = d;
    rs.fileSend({'t': 'get', 'id': id, 'path': path, 'off': sink.length});
    Timer? poll;
    if (cancel != null) {
      poll = Timer.periodic(const Duration(milliseconds: 300), (_) {
        if (cancel.canceled && !d.done.isCompleted) {
          rs.fileSend({'t': 'cancel', 'id': id});
          d.done.completeError(const FileError('已取消'));
        }
      });
    }
    try {
      await d.done.future;
      await d.writing;
    } finally {
      poll?.cancel();
      _downs.remove(id);
    }
  }

  /// 上传，返回电脑上的保存路径。被控端发现同名同大小的半截文件会从断点继续。
  Future<String> upload(LocalSource src, {String dir = '', void Function(int sent, int size)? progress, CancelToken? cancel}) async {
    final id = _next++;
    final c = Completer<Map<String, dynamic>>();
    _waiters[id] = (types: {'put'}, c: c);
    rs.fileSend({'t': 'put', 'id': id, 'name': src.name, 'size': src.size, 'dir': dir});
    final begin = await c.future.timeout(const Duration(seconds: 20));
    var off = (begin['off'] as num).toInt();
    progress?.call(off, src.size);
    final header = ByteData(4)..setUint32(0, id, Endian.little);
    while (off < src.size) {
      if (cancel?.canceled == true) {
        rs.fileSend({'t': 'cancel', 'id': id});
        throw const FileError('已取消');
      }
      if (!rs.fileReady) throw const FileError('连接断开');
      // 发送缓冲超过 4 MB 就等一等，不然手机内存会被撑爆，也会拖慢同一连接上的操作
      while (await rs.fileBuffered() > 4 << 20) {
        await Future.delayed(const Duration(milliseconds: 20));
        if (!rs.fileReady) throw const FileError('连接断开');
      }
      final n = (src.size - off) < chunk ? src.size - off : chunk;
      final data = await src.read(off, n);
      final pkt = Uint8List(4 + data.length)
        ..setRange(0, 4, header.buffer.asUint8List())
        ..setRange(4, 4 + data.length, data);
      await rs.fileSendBinary(pkt);
      off += data.length;
      progress?.call(off, src.size);
    }
    final done = Completer<Map<String, dynamic>>();
    _waiters[id] = (types: {'put-done'}, c: done);
    rs.fileSend({'t': 'put-end', 'id': id});
    final m = await done.future.timeout(const Duration(seconds: 60));
    return (m['path'] ?? '').toString();
  }
}

String fmtSize(int b) {
  if (b < 1024) return '$b B';
  if (b < 1024 * 1024) return '${(b / 1024).toStringAsFixed(1)} KB';
  if (b < 1024 * 1024 * 1024) return '${(b / 1024 / 1024).toStringAsFixed(1)} MB';
  return '${(b / 1024 / 1024 / 1024).toStringAsFixed(2)} GB';
}

/// 通用的读取端：按需从 XFile 读一段，不把整个文件读进内存。
class XFileSource implements LocalSource {
  XFileSource(this.name, this.size, this.file);
  @override
  final String name;
  @override
  final int size;
  final XFile file;

  @override
  Future<Uint8List> read(int off, int n) async {
    final b = BytesBuilder(copy: false);
    await for (final c in file.openRead(off, off + n)) {
      b.add(c);
    }
    return b.takeBytes();
  }

  @override
  Future<void> close() async {}
}
