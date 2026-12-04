// 文件传输与快捷操作的连接管理：每台电脑一条「只传文件」的连接（不采集画面），
// 传输排队执行，断线自动重连并从断点续传。锁屏、关机、远程解锁也走这条连接。
import 'dart:async';

import 'package:file_picker/file_picker.dart';
import 'package:flutter/foundation.dart';

import 'files.dart';
import 'local_files.dart';
import 'remote.dart';
import 'signal.dart';
import 'store.dart';

enum ConnState { idle, connecting, ready, failed }

class FileConn extends ChangeNotifier {
  FileConn(this.hub, this.deviceId);
  final FileHub hub;
  final String deviceId;

  ConnState state = ConnState.idle;
  String error = '';
  RemoteSession? _rs;
  FileClient client = FileClient();
  Completer<void>? _ready;
  final _ctlWaiters = <String, Completer<Map<String, dynamic>>>{};
  Map<String, dynamic> info = const {};
  int users = 0;
  Timer? _idle;

  Future<void> ensure() {
    if (state == ConnState.ready && _rs?.done == false) return Future.value();
    if (_ready != null) return _ready!.future;
    final c = _ready = Completer<void>();
    c.future.catchError((_) {}); // 没人等时别报未处理异常
    final store = hub.store;
    final key = store.keyOf(deviceId);
    if (key == null) {
      _fail(c, '需要先输入设备密码（进入一次桌面即可保存）');
      return c.future;
    }
    final dev = store.device(deviceId);
    state = ConnState.connecting;
    notifyListeners();
    final client = this.client = FileClient();
    late final RemoteSession rs;
    rs = RemoteSession(
      sig: hub.sig,
      deviceId: deviceId,
      key: key,
      mode: (dev?.mode.isNotEmpty ?? false) ? dev!.mode : store.settings.defaultMode,
      fps: 0,
      kbps: 0,
      purpose: 'file',
      onStep: (_, _) {},
      onLive: () {
        if (_rs != rs) return;
        state = ConnState.ready;
        error = '';
        if (!c.isCompleted) c.complete();
        notifyListeners();
      },
      onFail: (msg, fatal) {
        if (_rs != rs) return;
        if (msg.contains('密码错误')) store.forgetKey(deviceId);
        _fail(c, msg);
      },
      onDrop: (msg, _) {
        if (_rs != rs) return;
        client.failAll(msg);
        _fail(c, msg);
      },
      onStream: (_) {},
      onCtl: (m) {
        if (m['t'] == 'info') {
          info = m;
          notifyListeners();
        }
        _ctlWaiters.remove(m['t'])?.complete(m);
      },
      onStats: (_) {},
      onFileText: client.onText,
      onFileBinary: client.onBinary,
    );
    client.rs = rs;
    _rs = rs;
    rs.start();
    return c.future;
  }

  void _fail(Completer<void> c, String msg) {
    state = ConnState.failed;
    error = msg;
    _ready = null;
    _rs = null;
    for (final w in _ctlWaiters.values) {
      if (!w.isCompleted) w.completeError(FileError(msg));
    }
    _ctlWaiters.clear();
    if (!c.isCompleted) c.completeError(FileError(msg));
    notifyListeners();
  }

  /// 在控制通道发一条消息，等对应类型的回复（电源、解锁）。
  Future<Map<String, dynamic>> request(Map<String, dynamic> msg, String reply, {Duration timeout = const Duration(seconds: 15)}) async {
    await ensure();
    final c = Completer<Map<String, dynamic>>();
    _ctlWaiters[reply] = c;
    _rs!.ctl(msg);
    return c.future.timeout(timeout, onTimeout: () {
      _ctlWaiters.remove(reply);
      throw const FileError('电脑没有响应');
    });
  }

  void acquire() {
    users++;
    _idle?.cancel();
  }

  void release() {
    users--;
    _scheduleIdle();
  }

  void _scheduleIdle() {
    _idle?.cancel();
    if (users > 0 || hub._busy.contains(deviceId)) return;
    _idle = Timer(const Duration(seconds: 30), close); // 没人用了就断开，省得电脑一直显示被控提示条
  }

  void close() {
    _rs?.close();
    _rs = null;
    _ready = null;
    client.failAll('连接已关闭');
    state = ConnState.idle;
    notifyListeners();
  }
}

enum TState { queued, running, done, failed, canceled }

class Transfer {
  Transfer({required this.id, required this.deviceId, required this.deviceName, required this.name, required this.upload, this.remote = '', this.file, this.dir = '', this.size = 0});
  final int id;
  final String deviceId, deviceName, name, remote, dir;
  final bool upload;
  final PlatformFile? file;
  int size, done = 0;
  TState state = TState.queued;
  String error = '', result = '';
  double speed = 0; // 字节/秒
  CancelToken cancel = CancelToken();
  int _lastBytes = 0;
  DateTime _lastAt = DateTime.now();

  double get progress => size <= 0 ? 0 : done / size;
}

class FileHub extends ChangeNotifier {
  FileHub(this.store, this.sig);
  final Store store;
  final SignalClient sig;

  final _conns = <String, FileConn>{};
  final transfers = <Transfer>[];
  final _busy = <String>{};
  int _nextId = 1;

  /// 下载完成的次数，「文件」页据此刷新本地列表。
  int downloadsVersion = 0;

  FileConn conn(String deviceId) => _conns.putIfAbsent(deviceId, () => FileConn(this, deviceId));

  String _name(String id) {
    final d = store.device(id);
    return d != null && d.name.isNotEmpty ? d.name : id;
  }

  void download(String deviceId, FileEntry e) {
    transfers.insert(0, Transfer(id: _nextId++, deviceId: deviceId, deviceName: _name(deviceId), name: e.name, upload: false, remote: e.path, size: e.size));
    notifyListeners();
    _pump(deviceId);
  }

  Future<void> upload(String deviceId, PlatformFile f, {String dir = ''}) async {
    final size = await f.length() ?? 0;
    transfers.insert(0, Transfer(id: _nextId++, deviceId: deviceId, deviceName: _name(deviceId), name: f.name, upload: true, file: f, dir: dir, size: size));
    notifyListeners();
    _pump(deviceId);
  }

  void cancel(Transfer t) {
    t.cancel.cancel();
    if (t.state == TState.queued) t.state = TState.canceled;
    notifyListeners();
  }

  void retry(Transfer t) {
    if (t.state != TState.failed && t.state != TState.canceled) return;
    t
      ..state = TState.queued
      ..error = ''
      ..cancel = CancelToken();
    notifyListeners();
    _pump(t.deviceId);
  }

  void clearFinished() {
    transfers.removeWhere((t) => t.state == TState.done || t.state == TState.canceled);
    notifyListeners();
  }

  bool get hasActive => transfers.any((t) => t.state == TState.queued || t.state == TState.running);

  /// 同一台电脑的传输一个接一个执行。
  Future<void> _pump(String deviceId) async {
    if (!_busy.add(deviceId)) return;
    final c = conn(deviceId);
    c.acquire();
    try {
      while (true) {
        final t = transfers.reversed.where((t) => t.deviceId == deviceId && t.state == TState.queued).firstOrNull;
        if (t == null) break;
        await _run(c, t);
      }
    } finally {
      _busy.remove(deviceId);
      c.release();
    }
  }

  Future<void> _run(FileConn c, Transfer t) async {
    t.state = TState.running;
    notifyListeners();
    void progress(int got, int size) {
      t.done = got;
      if (size > 0) t.size = size;
      final now = DateTime.now(), dt = now.difference(t._lastAt).inMilliseconds;
      if (dt >= 500) {
        t.speed = (got - t._lastBytes) * 1000 / dt;
        t._lastBytes = got;
        t._lastAt = now;
        notifyListeners();
      }
    }

    // 断线最多自动重试 5 次，每次从断点续传
    for (var attempt = 0;; attempt++) {
      try {
        await c.ensure();
        if (t.upload) {
          final src = await openUpload(t.file!);
          try {
            t.result = await c.client.upload(src, dir: t.dir, progress: progress, cancel: t.cancel);
          } finally {
            await src.close();
          }
        } else {
          final sink = await openDownload(t.name, t.size);
          try {
            await c.client.download(t.remote, sink, progress: progress, cancel: t.cancel);
            t.result = await sink.finish();
            downloadsVersion++;
          } catch (_) {
            await sink.close();
            rethrow;
          }
        }
        t.state = TState.done;
        t.done = t.size;
        break;
      } catch (e) {
        if (t.cancel.canceled) {
          t.state = TState.canceled;
          break;
        }
        final retryable = c.state != ConnState.ready && attempt < 5 && !e.toString().contains('密码');
        if (!retryable) {
          t.state = TState.failed;
          t.error = '$e';
          break;
        }
        t.error = '连接中断，正在重连…';
        notifyListeners();
        await Future.delayed(Duration(seconds: 1 + attempt * 2));
      }
    }
    notifyListeners();
  }
}
