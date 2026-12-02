// 与 VPS 的信令连接：登录、在线设备列表、到服务器的延迟，会话消息转给 RemoteSession。
// 手机切网络时 WebSocket 常常「假活着」，所以每 8 秒发一次 ping，15 秒没回应就主动重连。
import 'dart:async';
import 'dart:convert';

import 'package:flutter/foundation.dart';
import 'package:web_socket_channel/web_socket_channel.dart';

import 'store.dart';

enum SigState { idle, connecting, online, offline, authFailed }

class OnlineDevice {
  final String id, name;
  const OnlineDevice(this.id, this.name);
}

class SignalClient extends ChangeNotifier {
  SignalClient(this.store);
  final Store store;

  SigState state = SigState.idle;
  String? error;
  int? rttMs;
  List<OnlineDevice> online = const [];

  final _msgs = StreamController<Map<String, dynamic>>.broadcast();

  /// 会话相关的信令消息；连接断开时会收到 {'t': '_sigdown'}。
  Stream<Map<String, dynamic>> get messages => _msgs.stream;

  WebSocketChannel? _ch;
  StreamSubscription? _sub;
  Timer? _retry, _ping;
  int _gen = 0, _backoff = 1, _pingSeq = 0;
  int? _pingSentAt;
  bool _want = false;

  bool get configured => store.settings.server.isNotEmpty && store.token.isNotEmpty;
  bool get isOnline => state == SigState.online;
  bool isDeviceOnline(String id) => isOnline && online.any((d) => d.id == id);

  void start() {
    _want = true;
    if (state != SigState.online && state != SigState.connecting) _connect();
  }

  void stop() {
    _want = false;
    _teardown();
    state = SigState.idle;
    notifyListeners();
  }

  /// 设置变更、网络切换、App 回到前台时调用：立即重连。
  void restart() {
    _teardown();
    _backoff = 1;
    if (_want) _connect();
  }

  /// 网络变化后只在连接已经不健康时重连，避免打断正常连接。
  void poke() {
    if (!_want) return;
    if (state == SigState.online) {
      _sendPing();
    } else if (state != SigState.connecting) {
      restart();
    }
  }

  bool send(Map<String, dynamic> m) {
    final ch = _ch;
    if (ch == null || state != SigState.online) return false;
    ch.sink.add(jsonEncode(m));
    return true;
  }

  Future<bool> waitOnline(Duration timeout) async {
    if (isOnline) return true;
    if (!_want) start();
    final c = Completer<bool>();
    void check() {
      if (c.isCompleted) return;
      if (isOnline) c.complete(true);
      if (state == SigState.authFailed || (state == SigState.idle && !configured)) c.complete(false);
    }

    addListener(check);
    final t = Timer(timeout, () {
      if (!c.isCompleted) c.complete(false);
    });
    check();
    final ok = await c.future;
    t.cancel();
    removeListener(check);
    return ok;
  }

  Future<void> _connect() async {
    _teardown();
    if (!configured) {
      state = SigState.idle;
      error = '还没有设置服务器';
      notifyListeners();
      return;
    }
    final gen = ++_gen;
    state = SigState.connecting;
    notifyListeners();
    final WebSocketChannel ch;
    try {
      ch = WebSocketChannel.connect(Uri.parse(store.settings.server));
      _ch = ch;
      await ch.ready.timeout(const Duration(seconds: 10));
    } catch (e) {
      if (gen == _gen) _down(gen, '连不上服务器，检查地址和网络');
      return;
    }
    if (gen != _gen) {
      ch.sink.close();
      return;
    }
    var welcomed = false;
    _sub = ch.stream.listen((data) {
      if (gen != _gen || data is! String) return;
      final Map<String, dynamic> m;
      try {
        m = jsonDecode(data);
      } catch (_) {
        return;
      }
      final t = m['t'];
      if (!welcomed) {
        if (t == 'welcome') {
          welcomed = true;
          state = SigState.online;
          error = null;
          _backoff = 1;
          _startPing(gen);
          notifyListeners();
        } else if (t == 'error') {
          final err = (m['err'] ?? '服务器拒绝了连接').toString();
          error = err;
          if (err.contains('口令')) state = SigState.authFailed;
          notifyListeners();
        }
        return;
      }
      switch (t) {
        case 'devices':
          online = [for (final d in (m['devices'] as List? ?? [])) OnlineDevice(d['id'], d['name'] ?? '')];
          notifyListeners();
        case 'pong':
          if (m['nonce'] == '$_pingSeq' && _pingSentAt != null) {
            rttMs = DateTime.now().millisecondsSinceEpoch - _pingSentAt!;
            _pingSentAt = null;
            notifyListeners();
          }
        default:
          _msgs.add(m);
      }
    }, onDone: () {
      if (gen == _gen) _down(gen, welcomed ? '与服务器的连接断开了' : (error ?? '服务器断开了连接（口令错误次数过多会被暂时封禁）'));
    }, onError: (_) {
      if (gen == _gen) _down(gen, '与服务器的连接出错');
    });
    ch.sink.add(jsonEncode({
      't': 'hello', 'ver': 1, 'role': 'viewer', 'token': store.token,
      'id': store.settings.installId, 'name': store.settings.deviceName,
    }));
  }

  void _startPing(int gen) {
    _ping?.cancel();
    _pingSentAt = null;
    _ping = Timer.periodic(const Duration(seconds: 8), (_) {
      if (gen != _gen) return;
      final sent = _pingSentAt;
      if (sent != null && DateTime.now().millisecondsSinceEpoch - sent > 15000) {
        _down(gen, '服务器没有响应');
        return;
      }
      _sendPing();
    });
    _sendPing();
  }

  void _sendPing() {
    if (_pingSentAt != null) return; // 上一个还没回
    _pingSeq++;
    if (send({'t': 'ping', 'nonce': '$_pingSeq'})) _pingSentAt = DateTime.now().millisecondsSinceEpoch;
  }

  void _down(int gen, String why) {
    if (gen != _gen) return;
    _teardown();
    if (state != SigState.authFailed) {
      state = SigState.offline;
      error = why;
    }
    rttMs = null;
    notifyListeners();
    _msgs.add({'t': '_sigdown'});
    if (_want && state != SigState.authFailed) {
      _retry = Timer(Duration(seconds: _backoff), _connect);
      _backoff = (_backoff * 2).clamp(1, 15);
    }
  }

  void _teardown() {
    _gen++;
    _retry?.cancel();
    _ping?.cancel();
    _sub?.cancel();
    _sub = null;
    _ch?.sink.close();
    _ch = null;
    _pingSentAt = null;
  }
}
