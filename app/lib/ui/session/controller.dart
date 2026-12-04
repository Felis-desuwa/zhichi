// 会话控制器：管理一次远控从连接、断线重连到结束的全过程，以及键鼠输入、修饰键、画质和线路。
import 'dart:async';

import 'package:connectivity_plus/connectivity_plus.dart';
import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';
import 'package:flutter/widgets.dart';
import 'package:flutter_webrtc/flutter_webrtc.dart';

import '../../core/input.dart';
import '../../core/remote.dart';
import '../../core/signal.dart';
import '../../core/store.dart';

enum Phase { connecting, live, reconnecting, failed, ended }

/// 主控端随时可改的会话选项，发给被控端的 opts 消息。
class SessionOptions {
  final bool viewOnly, clip, audio, lockOnEnd;
  const SessionOptions({this.viewOnly = false, this.clip = true, this.audio = true, this.lockOnEnd = false});
  SessionOptions copyWith({bool? viewOnly, bool? clip, bool? audio, bool? lockOnEnd}) => SessionOptions(
      viewOnly: viewOnly ?? this.viewOnly, clip: clip ?? this.clip, audio: audio ?? this.audio, lockOnEnd: lockOnEnd ?? this.lockOnEnd);
  Map<String, dynamic> toJson() => {'view': viewOnly, 'clip': clip, 'audio': audio, 'lockOnEnd': lockOnEnd};
}

/// 修饰键：点一下锁定一次（下个键用完即松开），再点一下常按，再点一下关闭。
enum ModState { off, once, locked }

class SessionController extends ChangeNotifier with WidgetsBindingObserver {
  SessionController({required this.store, required this.sig, required this.device, required this.key});

  final Store store;
  final SignalClient sig;
  final SavedDevice device;
  final Uint8List key;

  final renderer = RTCVideoRenderer();
  RemoteSession? _rs;

  Phase phase = Phase.connecting;
  final stepMs = <int, int>{}; // 第 i 步开始时的耗时
  int step = -1;
  String message = '';
  bool fatal = false;
  int attempt = 0;
  NetStats? stats;
  Map<String, dynamic> info = const {};
  String? hostError;
  DateTime? liveSince;
  Duration _accum = Duration.zero;

  late String mode = device.mode.isNotEmpty ? device.mode : store.settings.defaultMode;
  late String controlMode = store.settings.controlMode;
  late String quality;
  late int fps = store.settings.fps;
  bool cellular = false;

  /// 触控板模式下手机端维护的指针位置（画面内 0..1）。
  Offset cursor = const Offset(0.5, 0.5);
  int _lastLocalInput = 0;

  final mods = <int, ModState>{Sc.ctrl: ModState.off, Sc.shift: ModState.off, Sc.alt: ModState.off, Sc.win: ModState.off};

  Timer? _retryTimer;
  StreamSubscription? _connSub;
  bool _disposed = false;

  String get title => device.name.isNotEmpty ? device.name : device.id;
  bool get isLive => phase == Phase.live;

  Duration get elapsed => _accum + (liveSince == null ? Duration.zero : DateTime.now().difference(liveSince!));

  Future<void> init() async {
    WidgetsBinding.instance.addObserver(this);
    await renderer.initialize();
    try {
      cellular = (await Connectivity().checkConnectivity()).contains(ConnectivityResult.mobile);
    } catch (_) {}
    quality = device.quality.isNotEmpty ? device.quality : (cellular ? store.settings.cellularQuality : store.settings.quality);
    _connSub = Connectivity().onConnectivityChanged.listen(_onNetChange);
    connect();
  }

  ({int fps, int kbps}) get encParams {
    final p = presetById(quality);
    final kbps = p.id == 'custom' ? store.settings.customKbps : p.kbps;
    final f = p.maxFps == null ? fps : (fps < p.maxFps! ? fps : p.maxFps!);
    return (fps: f, kbps: kbps);
  }

  /// 首次连接或用户点「重试」。
  void connect() {
    _retryTimer?.cancel();
    attempt = 0;
    phase = Phase.connecting;
    step = -1;
    stepMs.clear();
    message = '';
    fatal = false;
    _notify();
    _startAttempt();
  }

  void _startAttempt() {
    _rs?.close();
    final enc = encParams;
    late final RemoteSession rs;
    rs = RemoteSession(
      sig: sig,
      deviceId: device.id,
      key: key,
      mode: mode,
      fps: enc.fps,
      kbps: enc.kbps,
      onStep: (i, ms) {
        if (_rs != rs || phase != Phase.connecting) return;
        step = i;
        stepMs[i] = ms;
        _notify();
      },
      onLive: () {
        if (_rs != rs) return;
        final first = liveSince == null && _accum == Duration.zero;
        phase = Phase.live;
        attempt = 0;
        message = '';
        liveSince = DateTime.now();
        sendOpts();
        if (opts.audio && !kIsWeb) Helper.setSpeakerphoneOn(true).catchError((_) {});
        if (first && cellular) {
          final mb = encParams.kbps * 60 / 8 / 1000;
          toast('正在使用蜂窝网络，当前画质每分钟约 ${mb.toStringAsFixed(0)} MB');
        }
        _notify();
      },
      onFail: (msg, isFatal) {
        if (_rs != rs) return;
        _onAttemptFailed(msg, isFatal);
      },
      onDrop: (msg, byPeer) {
        if (_rs != rs) return;
        _pauseClock();
        if (byPeer) {
          phase = Phase.ended;
          message = msg;
          _notify();
        } else {
          _beginReconnect(msg);
        }
      },
      onStream: (s) {
        if (_rs != rs) return;
        renderer.srcObject = s;
        _notify();
      },
      onCtl: (m) {
        if (_rs != rs) return;
        _onCtl(m);
      },
      onStats: (s) {
        if (_rs != rs) return;
        stats = s;
        _notify();
      },
    );
    _rs = rs;
    rs.start();
  }

  void _onAttemptFailed(String msg, bool isFatal) {
    if (msg.contains('密码错误')) store.forgetKey(device.id);
    final identity = msg.contains('密码') || msg.contains('身份校验') || sig.state == SigState.authFailed;
    if (phase == Phase.reconnecting && !identity && attempt < 15) {
      message = msg;
      _scheduleRetry();
      return;
    }
    phase = Phase.failed;
    message = msg;
    fatal = isFatal || identity;
    _notify();
  }

  void _beginReconnect(String why) {
    phase = Phase.reconnecting;
    message = why;
    attempt = 0;
    _notify();
    _scheduleRetry(immediate: true);
  }

  void _scheduleRetry({bool immediate = false}) {
    _retryTimer?.cancel();
    attempt++;
    final wait = immediate ? 0 : const [1, 2, 3, 5][(attempt - 2).clamp(0, 3)];
    _notify();
    _retryTimer = Timer(Duration(seconds: wait), () {
      if (_disposed || phase != Phase.reconnecting) return;
      _startAttempt();
    });
  }

  void _pauseClock() {
    if (liveSince != null) {
      _accum += DateTime.now().difference(liveSince!);
      liveSince = null;
    }
  }

  void _onCtl(Map<String, dynamic> m) {
    switch (m['t']) {
      case 'info':
        info = m;
        hostError = null;
        desktop = (m['desktop'] ?? desktop).toString();
        _locked = m['locked'] == true;
      case 'cursor':
        // 手机这边刚操作过就不跟随，避免和自己发出的移动打架
        if (m['in'] == true && DateTime.now().millisecondsSinceEpoch - _lastLocalInput > 400) {
          cursor = Offset((m['x'] as num) / 65535, (m['y'] as num) / 65535);
        }
      case 'error':
        hostError = (m['msg'] ?? '').toString();
      case 'desktop':
        desktop = (m['name'] ?? 'Default').toString();
        _locked = m['locked'] == true;
        if (!locked) hostError = null;
      case 'unlock':
      case 'power':
        toast((m['msg'] ?? (m['ok'] == true ? '完成' : '失败')).toString());
      case 'clip':
        final text = (m['text'] ?? '').toString();
        if (opts.clip && text.isNotEmpty && text != _lastClip) {
          _lastClip = text;
          Clipboard.setData(ClipboardData(text: text));
        }
        return;
      default:
        return;
    }
    _notify();
  }

  // ---------- M3：会话选项、锁屏、电源、剪贴板、显示器 ----------

  /// 被控端当前的输入桌面：Default 正常，Winlogon 表示锁屏、登录界面或 UAC 弹窗。
  String desktop = 'Default';
  bool _locked = false;

  /// 电脑在锁屏（Win10/11 的锁屏封面在普通桌面上，要看被控端报的 locked）、登录界面或 UAC 弹窗。
  bool get locked => _locked || desktop != 'Default';
  bool get agent => info['agent'] == true;
  String _lastClip = '';

  late SessionOptions opts = SessionOptions(
    audio: store.settings.audio,
    clip: store.settings.clipSync,
    lockOnEnd: store.settings.lockOnEnd,
  );

  /// 给界面显示的一次性提示。
  final toasts = StreamController<String>.broadcast();
  void toast(String msg) => toasts.add(msg);

  void sendOpts() => _rs?.ctl({'t': 'opts', 'opts': opts.toJson()});

  void setOpts(SessionOptions o) {
    final audioChanged = o.audio != opts.audio;
    opts = o;
    store.settings
      ..audio = o.audio
      ..clipSync = o.clip
      ..lockOnEnd = o.lockOnEnd;
    store.saveSettings();
    sendOpts();
    if (audioChanged && o.audio && !kIsWeb) Helper.setSpeakerphoneOn(true).catchError((_) {});
    final s = renderer.srcObject;
    if (audioChanged && s != null) {
      for (final t in s.getAudioTracks()) {
        t.enabled = o.audio;
      }
    }
    _notify();
  }

  List<Map<String, dynamic>> get displays => [for (final d in (info['displays'] as List? ?? [])) Map<String, dynamic>.from(d)];
  int get display => (info['display'] as num?)?.toInt() ?? 0;
  void setDisplay(int i) => _rs?.ctl({'t': 'display', 'i': i});

  void sendSAS() => _rs?.ctl({'t': 'sas'});
  void unlock(String pw) {
    _rs?.ctl({'t': 'unlock', 'pw': pw});
    toast('正在解锁…');
  }

  void power(String op, {int delay = 0}) => _rs?.ctl({'t': 'power', 'op': op, 'delay': delay});

  /// 把手机剪贴板的文字发到电脑（iOS 会弹「允许粘贴」）。
  Future<bool> pushClipboard() async {
    final d = await Clipboard.getData(Clipboard.kTextPlain);
    final text = d?.text ?? '';
    if (text.isEmpty) return false;
    _lastClip = text;
    _rs?.ctl({'t': 'clip', 'text': text});
    return true;
  }

  void _onNetChange(List<ConnectivityResult> r) {
    cellular = r.contains(ConnectivityResult.mobile);
    sig.poke();
    // 换了网络，旧连接多半已经死了；数据通道 ping 会在 7 秒内发现并重连
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    if (state == AppLifecycleState.resumed) {
      sig.poke();
      if (phase == Phase.reconnecting && _retryTimer?.isActive != true) _startAttempt();
    }
  }

  // ---------- 画质与线路 ----------

  void setQuality(String id, {int? newFps}) {
    quality = id;
    if (newFps != null) fps = newFps;
    device.quality = id;
    store.updateDevice(device);
    if (newFps != null) {
      store.settings.fps = newFps;
      store.saveSettings();
    }
    final e = encParams;
    _rs?.ctl({'t': 'quality', 'fps': e.fps, 'kbps': e.kbps});
    _notify();
  }

  void setMode(String m) {
    if (m == mode) return;
    mode = m;
    device.mode = m;
    store.updateDevice(device);
    _pauseClock();
    phase = Phase.reconnecting;
    message = '切换线路';
    attempt = 0;
    _notify();
    _scheduleRetry(immediate: true);
  }

  void setControlMode(String m) {
    controlMode = m;
    store.settings.controlMode = m;
    store.saveSettings();
    _notify();
  }

  // ---------- 输入 ----------

  void _local() => _lastLocalInput = DateTime.now().millisecondsSinceEpoch;

  bool get _viewOnly => opts.viewOnly;

  void moveTo(Offset n) {
    if (_viewOnly) return;
    cursor = Offset(n.dx.clamp(0.0, 1.0), n.dy.clamp(0.0, 1.0));
    _local();
    _rs?.sendMove(Pkt.absMove(cursor.dx, cursor.dy));
  }

  void button(int btn, bool down) {
    if (_viewOnly) return;
    _local();
    if (down) _applyMods(true);
    _rs?.sendInput(Pkt.button(btn, down));
    if (!down) _applyMods(false);
  }

  void click(int btn) {
    button(btn, true);
    button(btn, false);
  }

  void wheel(int dy, int dx) {
    if (_viewOnly) return;
    _local();
    _rs?.sendInput(Pkt.wheel(dy, dx));
  }

  void rawKey(int sc, bool down) {
    if (_viewOnly) return;
    _local();
    _rs?.sendInput(Pkt.key(sc, down));
  }

  /// 点一个按键：带上锁定的修饰键。
  void tapKey(int sc) {
    if (mods.containsKey(sc)) {
      toggleMod(sc);
      return;
    }
    _applyMods(true);
    rawKey(sc, true);
    rawKey(sc, false);
    _applyMods(false);
  }

  void combo(List<int> scs) {
    for (final s in scs) {
      rawKey(s, true);
    }
    for (final s in scs.reversed) {
      rawKey(s, false);
    }
  }

  /// 输入法打出来的文字。锁定了 Ctrl/Alt/Win 时把字母当快捷键发。
  void text(String s) {
    if (s.isEmpty) return;
    final buf = StringBuffer();
    void flush() {
      if (buf.isEmpty) return;
      _local();
      if (!_viewOnly) _rs?.sendInput(Pkt.text(buf.toString()));
      buf.clear();
    }

    final shortcut = [Sc.ctrl, Sc.alt, Sc.win].any((m) => mods[m] != ModState.off);
    for (final ch in s.characters) {
      if (ch == '\n') {
        flush();
        tapKey(Sc.enter);
      } else if (ch == '\t') {
        flush();
        tapKey(Sc.tab);
      } else if (shortcut) {
        final k = charToScancode(ch);
        if (k == null) {
          buf.write(ch);
          continue;
        }
        flush();
        if (k.shift) rawKey(Sc.shift, true);
        tapKey(k.sc);
        if (k.shift) rawKey(Sc.shift, false);
      } else {
        buf.write(ch);
      }
    }
    flush();
  }

  void backspace(int n) {
    for (var i = 0; i < n; i++) {
      tapKey(Sc.backspace);
    }
  }

  void toggleMod(int sc) {
    mods[sc] = switch (mods[sc]!) { ModState.off => ModState.once, ModState.once => ModState.locked, ModState.locked => ModState.off };
    _notify();
  }

  void _applyMods(bool down) {
    final active = mods.entries.where((e) => e.value != ModState.off).map((e) => e.key).toList();
    if (active.isEmpty) return;
    for (final sc in down ? active : active.reversed) {
      rawKey(sc, down);
    }
    if (!down) {
      var changed = false;
      for (final sc in active) {
        if (mods[sc] == ModState.once) {
          mods[sc] = ModState.off;
          changed = true;
        }
      }
      if (changed) _notify();
    }
  }

  void releaseAll() {
    for (final k in mods.keys) {
      mods[k] = ModState.off;
    }
    _rs?.sendInput(Pkt.releaseAll());
    _notify();
  }

  // ---------- 结束 ----------

  Future<void> disconnect() async {
    _retryTimer?.cancel();
    _rs?.close();
    _rs = null;
    _pauseClock();
    phase = Phase.ended;
    message = '';
    _notify();
  }

  void _notify() {
    if (!_disposed) notifyListeners();
  }

  /// 设置页改了只影响显示的选项时，让界面刷新。
  void refresh() => _notify();

  @override
  void dispose() {
    _disposed = true;
    WidgetsBinding.instance.removeObserver(this);
    toasts.close();
    _retryTimer?.cancel();
    _connSub?.cancel();
    _rs?.close();
    _pauseClock();
    if (_accum.inSeconds > 0) store.addRecent(device.id, title, _accum);
    renderer.srcObject = null;
    renderer.dispose();
    super.dispose();
  }
}
