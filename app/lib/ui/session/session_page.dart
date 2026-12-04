// 远控会话页：全屏画面 + 悬浮球。其余操作都收在控制中心和键盘面板里。
import 'dart:async';

import 'package:flutter/foundation.dart';
import 'package:flutter/gestures.dart';
import 'package:material_ui/material_ui.dart';
import 'package:flutter/services.dart';
import 'package:flutter_webrtc/flutter_webrtc.dart';
import 'package:wakelock_plus/wakelock_plus.dart';

import '../../app_state.dart';
import '../../core/input.dart';
import '../../core/remote.dart';
import '../../core/store.dart';
import '../common.dart';
import 'control_center.dart';
import 'controller.dart';
import 'gestures.dart';
import 'keyboard_panel.dart';

class SessionPage extends StatefulWidget {
  const SessionPage({super.key, required this.device, required this.keyBytes});
  final SavedDevice device;
  final Uint8List keyBytes;

  @override
  State<SessionPage> createState() => _SessionPageState();
}

class _SessionPageState extends State<SessionPage> implements GestureSink {
  late final SessionController c;
  late final GestureEngine _g = GestureEngine(this);

  Size _full = Size.zero, _vp = Size.zero, _video = const Size(1920, 1080);
  Rect _content = Rect.zero;
  double _z = 1;
  bool _ccOpen = false, _kbOpen = false, _hud = false, _portrait = false;
  KbPage _kbPage = KbPage.ime;
  Offset? _ball;
  int _mouseButtons = 0;
  double _lastInset = 0;

  static const _sentinel = '​';
  final _text = TextEditingController(text: _sentinel);
  final _textFocus = FocusNode();
  final _rootFocus = FocusNode();
  bool _resetting = false;
  Timer? _tick;
  StreamSubscription<String>? _toastSub;

  @override
  void initState() {
    super.initState();
    c = SessionController(store: app.store, sig: app.sig, device: widget.device, key: widget.keyBytes);
    c.addListener(_onChange);
    c.renderer.onResize = _onVideoResize;
    c.init();
    _toastSub = c.toasts.stream.listen((m) {
      if (!mounted) return;
      ScaffoldMessenger.of(context)
        ..hideCurrentSnackBar()
        ..showSnackBar(SnackBar(content: Text(m), behavior: SnackBarBehavior.floating, width: 420, duration: const Duration(seconds: 3)));
    });
    _hud = false;
    _text.addListener(_onText);
    _setOrientation(false);
    SystemChrome.setEnabledSystemUIMode(SystemUiMode.immersiveSticky);
    WakelockPlus.enable().catchError((_) {});
    if (kIsWeb) BrowserContextMenu.disableContextMenu();
    _tick = Timer.periodic(const Duration(seconds: 1), (_) {
      if (_ccOpen && mounted) setState(() {});
    });
  }

  @override
  void dispose() {
    _tick?.cancel();
    _toastSub?.cancel();
    c.removeListener(_onChange);
    c.dispose();
    _text.dispose();
    _textFocus.dispose();
    _rootFocus.dispose();
    SystemChrome.setPreferredOrientations([DeviceOrientation.portraitUp]);
    SystemChrome.setEnabledSystemUIMode(SystemUiMode.edgeToEdge);
    WakelockPlus.disable().catchError((_) {});
    if (kIsWeb) BrowserContextMenu.enableContextMenu();
    super.dispose();
  }

  void _setOrientation(bool portrait) {
    _portrait = portrait;
    SystemChrome.setPreferredOrientations(
        portrait ? [DeviceOrientation.portraitUp] : [DeviceOrientation.landscapeLeft, DeviceOrientation.landscapeRight]);
  }

  void _onChange() {
    if (mounted) setState(() {});
  }

  void _onVideoResize() {
    final w = c.renderer.videoWidth, h = c.renderer.videoHeight;
    if (w > 0 && h > 0 && (w != _video.width || h != _video.height)) {
      setState(() {
        _video = Size(w.toDouble(), h.toDouble());
        _content = Rect.zero; // 重新居中
      });
    }
  }

  // ---------- 画面几何 ----------

  Rect _baseRect(Size full) {
    final s = (full.width / _video.width) < (full.height / _video.height) ? full.width / _video.width : full.height / _video.height;
    final w = _video.width * s, h = _video.height * s;
    return Rect.fromLTWH((full.width - w) / 2, (full.height - h) / 2, w, h);
  }

  Rect _clamp(Rect r) {
    double l = r.left, t = r.top;
    l = r.width <= _vp.width ? (_vp.width - r.width) / 2 : l.clamp(_vp.width - r.width, 0.0);
    t = r.height <= _vp.height ? (_vp.height - r.height) / 2 : t.clamp(_vp.height - r.height, 0.0);
    return Rect.fromLTWH(l, t, r.width, r.height);
  }

  void _layout(Size full, double inset) {
    final changed = full != _full;
    _full = full;
    _vp = Size(full.width, (full.height - inset).clamp(80.0, full.height));
    if (changed || _content == Rect.zero) {
      _z = 1;
      _content = _baseRect(full);
    }
    _content = _clamp(_content);
    if (inset != _lastInset) {
      _lastInset = inset;
      if (inset > 0) WidgetsBinding.instance.addPostFrameCallback((_) => followCursor(force: true));
    }
  }

  // ---------- GestureSink ----------

  @override
  Rect get content => _content;
  @override
  bool get trackpad => c.controlMode == ControlMode.trackpad;
  @override
  double get sensitivity => app.store.settings.sensitivity;
  @override
  double get scrollSpeed => app.store.settings.scrollSpeed;
  @override
  bool get invertScroll => app.store.settings.invertScroll;
  @override
  Offset get cursor => c.cursor;
  @override
  void moveTo(Offset norm) => c.moveTo(norm);
  @override
  void button(int btn, bool down) => c.button(btn, down);
  @override
  void wheel(int dy, int dx) => c.wheel(dy, dx);

  @override
  void zoom(double factor, Offset focal) {
    final nz = (_z * factor).clamp(1.0, 6.0);
    final k = nz / _z;
    if (k == 1) return;
    _z = nz;
    final r = _content;
    setState(() {
      _content = _clamp(Rect.fromLTWH(focal.dx - (focal.dx - r.left) * k, focal.dy - (focal.dy - r.top) * k, r.width * k, r.height * k));
    });
  }

  @override
  void pan(Offset delta) => setState(() => _content = _clamp(_content.shift(delta)));

  /// 放大或键盘弹出时让指针保持在可见区域内。
  @override
  void followCursor({bool force = false}) {
    if (!mounted || (!force && _z == 1 && _vp == _full)) return;
    final r = _content;
    final p = Offset(r.left + c.cursor.dx * r.width, r.top + c.cursor.dy * r.height);
    const m = 48.0;
    var dx = 0.0, dy = 0.0;
    if (p.dx < m) dx = m - p.dx;
    if (p.dx > _vp.width - m) dx = _vp.width - m - p.dx;
    if (p.dy < m) dy = m - p.dy;
    if (p.dy > _vp.height - m) dy = _vp.height - m - p.dy;
    if (dx != 0 || dy != 0) setState(() => _content = _clamp(r.shift(Offset(dx, dy))));
  }

  @override
  void toggleKeyboard() => _setKb(!_kbOpen);

  // ---------- 键盘 ----------

  void _setKb(bool open, [KbPage? page]) {
    setState(() {
      _kbOpen = open;
      if (page != null) _kbPage = page;
      if (open) _ccOpen = false;
    });
    if (open && _kbPage == KbPage.ime) {
      _textFocus.requestFocus();
    } else {
      _textFocus.unfocus();
      _rootFocus.requestFocus();
    }
  }

  /// 隐藏输入框里常驻一个零宽字符：iOS 在空输入框里按退格不会通知 App。
  void _onText() {
    if (_resetting) return;
    final v = _text.value;
    if (v.composing.isValid && !v.composing.isCollapsed) return; // 拼音还没选字
    final t = v.text;
    if (t == _sentinel) return;
    var p = 0;
    while (p < t.length && p < _sentinel.length && t.codeUnitAt(p) == _sentinel.codeUnitAt(p)) {
      p++;
    }
    final deleted = _sentinel.length - p;
    final inserted = t.substring(p).replaceAll(_sentinel, '');
    if (deleted > 0) c.backspace(deleted);
    if (inserted.isNotEmpty) c.text(inserted);
    _resetting = true;
    _text.value = const TextEditingValue(text: _sentinel, selection: TextSelection.collapsed(offset: _sentinel.length));
    _resetting = false;
  }

  KeyEventResult _onKey(FocusNode node, KeyEvent e) {
    if (!c.isLive) return KeyEventResult.ignored;
    var sc = hidToScancode(e.physicalKey.usbHidUsage);
    if (sc == null) return KeyEventResult.ignored;
    // 按键替代：iOS 会拦截 ⌘（Win）组合，用别的键代替
    final st = app.store.settings;
    if (st.rctrlAsWin && sc == Sc.rctrl) {
      sc = Sc.win;
    } else if (st.raltAsEsc && sc == Sc.ralt) {
      sc = Sc.esc;
    } else if (st.cmdAsCtrl && (sc == Sc.win || sc == Sc.rwin)) {
      sc = Sc.ctrl;
    }
    if (e is KeyDownEvent || e is KeyRepeatEvent) {
      c.rawKey(sc, true);
    } else if (e is KeyUpEvent) {
      c.rawKey(sc, false);
    }
    return KeyEventResult.handled;
  }

  // ---------- 鼠标（网页调试、iPad 外接鼠标） ----------

  static const _btnBits = {kPrimaryButton: Btn.left, kSecondaryButton: Btn.right, kMiddleMouseButton: Btn.middle, kBackMouseButton: Btn.back, kForwardMouseButton: Btn.forward};

  Offset _norm(Offset p) => Offset(((p.dx - _content.left) / _content.width).clamp(0.0, 1.0), ((p.dy - _content.top) / _content.height).clamp(0.0, 1.0));

  void _mouseButtonsChanged(int buttons) {
    _btnBits.forEach((bit, btn) {
      final was = _mouseButtons & bit != 0, now = buttons & bit != 0;
      if (was != now) c.button(btn, now);
    });
    _mouseButtons = buttons;
  }

  void _onDown(PointerDownEvent e) {
    if (!c.isLive) return;
    if (e.kind == PointerDeviceKind.mouse) {
      c.moveTo(_norm(e.localPosition));
      _mouseButtonsChanged(e.buttons);
    } else {
      _g.down(e.pointer, e.localPosition, e.timeStamp);
    }
  }

  void _onMove(PointerMoveEvent e) {
    if (!c.isLive) return;
    if (e.kind == PointerDeviceKind.mouse) {
      c.moveTo(_norm(e.localPosition));
    } else {
      _g.move(e.pointer, e.localPosition, e.timeStamp);
    }
  }

  void _onUp(PointerUpEvent e) {
    if (e.kind == PointerDeviceKind.mouse) {
      _mouseButtonsChanged(e.buttons);
    } else {
      _g.up(e.pointer, e.localPosition, e.timeStamp);
    }
  }

  // ---------- 界面 ----------

  @override
  Widget build(BuildContext context) {
    final mq = MediaQuery.of(context);
    final kbPanelH = _kbOpen ? KeyboardPanel.heightFor(_kbPage) : 0.0;
    final sysKb = mq.viewInsets.bottom;
    return PopScope(
      canPop: false,
      onPopInvokedWithResult: (didPop, _) {
        if (!didPop) _confirmExit();
      },
      child: Focus(
        focusNode: _rootFocus,
        autofocus: true,
        onKeyEvent: _onKey,
        child: Scaffold(
          backgroundColor: Colors.black,
          resizeToAvoidBottomInset: false,
          body: LayoutBuilder(builder: (context, box) {
            _layout(box.biggest, sysKb + kbPanelH);
            return Stack(children: [
              Positioned.fill(
                child: Listener(
                  behavior: HitTestBehavior.opaque,
                  onPointerDown: _onDown,
                  onPointerMove: _onMove,
                  onPointerUp: _onUp,
                  onPointerCancel: (e) => _g.cancel(e.pointer),
                  onPointerHover: (e) {
                    if (c.isLive && e.kind == PointerDeviceKind.mouse) c.moveTo(_norm(e.localPosition));
                  },
                  onPointerSignal: (e) {
                    if (c.isLive && e is PointerScrollEvent) c.wheel((-e.scrollDelta.dy * 1.2).round(), (e.scrollDelta.dx * 1.2).round());
                  },
                  child: ClipRect(
                    child: Stack(children: [
                      Positioned.fromRect(
                        rect: _content,
                        child: RTCVideoView(c.renderer, objectFit: RTCVideoViewObjectFit.RTCVideoViewObjectFitContain),
                      ),
                    ]),
                  ),
                ),
              ),
              // 不可见的输入框，用来接系统输入法
              Positioned(
                left: 0,
                bottom: 0,
                width: 2,
                height: 2,
                child: Opacity(
                  opacity: 0,
                  child: TextField(
                    controller: _text,
                    focusNode: _textFocus,
                    autocorrect: false,
                    enableSuggestions: false,
                    enableInteractiveSelection: false,
                    showCursor: false,
                    smartDashesType: SmartDashesType.disabled,
                    smartQuotesType: SmartQuotesType.disabled,
                    keyboardType: TextInputType.multiline,
                    maxLines: null,
                    keyboardAppearance: Brightness.dark,
                    decoration: const InputDecoration.collapsed(hintText: ''),
                  ),
                ),
              ),
              if (app.store.settings.showNetBadge && c.isLive) _netBadge(mq),
              if (_hud && c.isLive) _hudPanel(mq),
              if (c.phase == Phase.reconnecting) _reconnectBanner(mq),
              if (c.hostError != null && c.isLive && !c.locked) _hostErrorBanner(mq),
              if (c.isLive && c.locked) _lockedBanner(mq),
              if (c.isLive || c.phase == Phase.reconnecting) _floatBall(box.biggest, mq),
              if (_kbOpen)
                Positioned(
                  left: 0,
                  right: 0,
                  bottom: sysKb,
                  child: KeyboardPanel(
                    c: c,
                    page: _kbPage,
                    onPage: (p) => _setKb(true, p),
                    onClose: () => _setKb(false),
                  ),
                ),
              if (_ccOpen) ...[
                Positioned.fill(child: GestureDetector(onTap: () => setState(() => _ccOpen = false), child: Container(color: Colors.black38))),
                ControlCenter(
                  c: c,
                  portrait: box.biggest.height > box.biggest.width,
                  hud: _hud,
                  onClose: () => setState(() => _ccOpen = false),
                  onKeyboard: () {
                    setState(() => _ccOpen = false);
                    _setKb(true, KbPage.ime);
                  },
                  onHud: (v) => setState(() => _hud = v),
                  onRotate: () => setState(() {
                    _setOrientation(!_portrait);
                    _ccOpen = false;
                  }),
                  onDisconnect: _confirmExit,
                  onResetZoom: () => setState(() {
                    _z = 1;
                    _content = _baseRect(_full);
                  }),
                ),
              ],
              if (c.phase == Phase.connecting || c.phase == Phase.failed || c.phase == Phase.ended) _stepsCard(),
            ]);
          }),
        ),
      ),
    );
  }

  Widget _netBadge(MediaQueryData mq) {
    final s = c.stats;
    final kind = s?.kind ?? '';
    final color = kind == 'relay' ? Colors.amber : Colors.greenAccent;
    final label = switch (kind) { 'relay' => '中转', 'lan' => '局域网', 'p2p' => 'P2P', _ => '…' };
    final res = s == null || s.height == 0 ? '' : ' · ${s.height}p${s.fps.round()}';
    return Positioned(
      left: mq.padding.left + 8,
      top: mq.padding.top + 6,
      child: GestureDetector(
        onTap: () => setState(() => _hud = !_hud),
        child: Container(
          padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 3),
          decoration: BoxDecoration(color: Colors.black54, borderRadius: BorderRadius.circular(10)),
          child: Row(mainAxisSize: MainAxisSize.min, children: [
            Icon(Icons.circle, size: 7, color: color),
            const SizedBox(width: 5),
            Text('${c.opts.viewOnly ? '观看 · ' : ''}$label · ${s?.rtt.round() ?? '-'} ms$res · ${(s?.mbps ?? 0).toStringAsFixed(1)} Mbps',
                style: const TextStyle(color: Colors.white, fontSize: 11, fontFeatures: [FontFeature.tabularFigures()])),
          ]),
        ),
      ),
    );
  }

  Widget _hudPanel(MediaQueryData mq) {
    final s = c.stats ?? NetStats();
    final i = c.info;
    final lines = [
      '线路      ${s.line}（本端 ${s.localType} / 对端 ${s.remoteType}）',
      '往返延迟  ${s.rtt.toStringAsFixed(0)} ms（数据通道 ${s.dcRtt.toStringAsFixed(0)} ms）',
      '端到端    约 ${s.e2eMs.toStringAsFixed(0)} ms（估算）',
      '抖动缓冲  ${s.jitterMs.toStringAsFixed(1)} ms   解码 ${s.decodeMs.toStringAsFixed(1)} ms',
      '画面      ${s.width}×${s.height}  ${s.fps.toStringAsFixed(0)} 帧  ${s.decoder}',
      '码率      ${s.mbps.toStringAsFixed(2)} Mbps   丢包 ${s.loss.toStringAsFixed(1)}%',
      '被控端    ${i['enc'] ?? ''} ${i['fps'] ?? ''}fps 目标 ${((i['kbps'] ?? 0) as num) / 1000} Mbps  屏幕 ${i['w'] ?? ''}×${i['h'] ?? ''}@${i['hz'] ?? ''}Hz',
    ];
    return Positioned(
      left: mq.padding.left + 8,
      top: mq.padding.top + 30,
      child: IgnorePointer(
        child: Container(
          padding: const EdgeInsets.all(8),
          decoration: BoxDecoration(color: Colors.black.withValues(alpha: 0.7), borderRadius: BorderRadius.circular(8)),
          child: Text(lines.join('\n'), style: const TextStyle(color: Colors.white, fontSize: 10.5, fontFamily: 'monospace', height: 1.35)),
        ),
      ),
    );
  }

  Widget _reconnectBanner(MediaQueryData mq) => Positioned(
        top: mq.padding.top + 8,
        left: 0,
        right: 0,
        child: Center(
          child: Container(
            padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 8),
            decoration: BoxDecoration(color: Colors.black87, borderRadius: BorderRadius.circular(20)),
            child: Row(mainAxisSize: MainAxisSize.min, children: [
              const SizedBox(width: 14, height: 14, child: CircularProgressIndicator(strokeWidth: 2, color: Colors.white)),
              const SizedBox(width: 10),
              Text('${c.message.isEmpty ? '网络中断' : c.message}，正在重连${c.attempt > 1 ? '（第 ${c.attempt} 次）' : ''}…',
                  style: const TextStyle(color: Colors.white, fontSize: 13)),
            ]),
          ),
        ),
      );

  /// 电脑在锁屏 / UAC 安全桌面：系统服务模式下能直接解锁，普通模式下提示安装服务。
  Widget _lockedBanner(MediaQueryData mq) => Positioned(
        bottom: mq.padding.bottom + 12,
        left: 0,
        right: 0,
        child: Center(
          child: Material(
            color: Colors.black87,
            borderRadius: BorderRadius.circular(22),
            child: Padding(
              padding: const EdgeInsets.fromLTRB(16, 4, 6, 4),
              child: Row(mainAxisSize: MainAxisSize.min, children: [
                const Icon(Icons.lock_outline, color: Colors.white, size: 18),
                const SizedBox(width: 8),
                Text(c.agent ? '电脑在锁屏或安全桌面' : '电脑已锁屏：被控端需以系统服务运行才能操作',
                    style: const TextStyle(color: Colors.white, fontSize: 13)),
                if (c.agent) ...[
                  const SizedBox(width: 8),
                  TextButton(
                    onPressed: () async {
                      final pw = await getUnlockPassword(context, c.device.id);
                      if (pw != null) c.unlock(pw);
                    },
                    child: const Text('解锁'),
                  ),
                  TextButton(onPressed: c.sendSAS, child: const Text('Ctrl+Alt+Del')),
                ],
              ]),
            ),
          ),
        ),
      );

  Widget _hostErrorBanner(MediaQueryData mq) => Positioned(
        bottom: mq.padding.bottom + 12,
        left: 40,
        right: 40,
        child: Material(
          color: Colors.black87,
          borderRadius: BorderRadius.circular(10),
          child: Padding(
            padding: const EdgeInsets.fromLTRB(14, 6, 4, 6),
            child: Row(children: [
              const Icon(Icons.warning_amber_rounded, color: Colors.amber, size: 18),
              const SizedBox(width: 8),
              Expanded(child: Text(c.hostError!, style: const TextStyle(color: Colors.white, fontSize: 12))),
              IconButton(
                icon: const Icon(Icons.close, color: Colors.white70, size: 18),
                onPressed: () => setState(() => c.hostError = null),
              ),
            ]),
          ),
        ),
      );

  Widget _floatBall(Size full, MediaQueryData mq) {
    const d = 46.0;
    final minX = mq.padding.left + 4, maxX = full.width - mq.padding.right - d - 4;
    final minY = mq.padding.top + 4, maxY = full.height - mq.padding.bottom - d - 4;
    var pos = _ball ?? Offset(maxX, full.height * 0.35);
    pos = Offset(pos.dx.clamp(minX, maxX), pos.dy.clamp(minY, maxY));
    return Positioned(
      left: pos.dx,
      top: pos.dy,
      child: GestureDetector(
        onTap: () => setState(() {
          _ccOpen = true;
          if (_kbOpen) _setKb(false);
        }),
        onLongPress: () => _setKb(!_kbOpen, KbPage.ime),
        onPanUpdate: (e) => setState(() => _ball = pos + e.delta),
        onPanEnd: (_) => setState(() {
          // 自动贴到最近的左右边缘
          final mid = (minX + maxX) / 2;
          _ball = Offset(pos.dx < mid ? minX : maxX, pos.dy);
        }),
        child: Container(
          width: d,
          height: d,
          decoration: BoxDecoration(
            shape: BoxShape.circle,
            color: Colors.black.withValues(alpha: 0.45),
            border: Border.all(color: Colors.white54, width: 1.5),
          ),
          child: Icon(c.phase == Phase.reconnecting ? Icons.sync : Icons.blur_on, color: Colors.white, size: 24),
        ),
      ),
    );
  }

  Widget _stepsCard() {
    final failed = c.phase == Phase.failed, ended = c.phase == Phase.ended;
    final theme = ThemeData.dark(useMaterial3: true);
    return Positioned.fill(
      child: Container(
        color: Colors.black,
        alignment: Alignment.center,
        child: Theme(
          data: theme,
          child: SingleChildScrollView(
            child: Container(
              width: 340,
              padding: const EdgeInsets.all(20),
              decoration: BoxDecoration(color: const Color(0xFF1C1F26), borderRadius: BorderRadius.circular(16)),
              child: Column(mainAxisSize: MainAxisSize.min, crossAxisAlignment: CrossAxisAlignment.start, children: [
                Text(ended ? '会话结束' : failed ? '连接失败' : '正在连接 ${c.title}',
                    style: const TextStyle(fontSize: 17, fontWeight: FontWeight.w600, color: Colors.white)),
                const SizedBox(height: 14),
                if (!ended)
                  for (var i = 0; i < connectSteps.length; i++) _stepRow(i, failed),
                if (c.message.isNotEmpty) ...[
                  const SizedBox(height: 10),
                  Text(c.message, style: TextStyle(color: failed ? const Color(0xFFFF8A80) : Colors.white70, fontSize: 13)),
                ],
                if (failed || ended) ...[
                  const SizedBox(height: 16),
                  Row(mainAxisAlignment: MainAxisAlignment.end, children: [
                    TextButton(onPressed: () => Navigator.of(context).pop(), child: const Text('返回')),
                    if (failed && c.mode != 'relay' && !c.fatal)
                      TextButton(
                        onPressed: () {
                          c.mode = 'relay';
                          c.connect();
                        },
                        child: const Text('改用中转'),
                      ),
                    if (!c.fatal) FilledButton(onPressed: c.connect, child: Text(ended ? '重新连接' : '重试')),
                  ]),
                ] else ...[
                  const SizedBox(height: 12),
                  Align(alignment: Alignment.centerRight, child: TextButton(onPressed: () => Navigator.of(context).pop(), child: const Text('取消'))),
                ],
              ]),
            ),
          ),
        ),
      ),
    );
  }

  Widget _stepRow(int i, bool failed) {
    final done = i < c.step, active = i == c.step;
    final bad = failed && active;
    final icon = done
        ? const Icon(Icons.check_circle, size: 18, color: Color(0xFF4CD964))
        : bad
            ? const Icon(Icons.error, size: 18, color: Color(0xFFFF5252))
            : active
                ? const SizedBox(width: 18, height: 18, child: Padding(padding: EdgeInsets.all(2), child: CircularProgressIndicator(strokeWidth: 2)))
                : const Icon(Icons.radio_button_unchecked, size: 18, color: Colors.white24);
    final ms = done ? c.stepMs[i + 1] : null;
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 4),
      child: Row(children: [
        icon,
        const SizedBox(width: 10),
        Expanded(child: Text(connectSteps[i], style: TextStyle(color: done || active ? Colors.white : Colors.white38, fontSize: 14))),
        if (ms != null) Text('$ms ms', style: const TextStyle(color: Colors.white38, fontSize: 12)),
      ]),
    );
  }

  Future<void> _confirmExit() async {
    if (!c.isLive && c.phase != Phase.reconnecting) {
      Navigator.of(context).pop();
      return;
    }
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Text('断开连接？'),
        content: Text('已连接 ${_fmt(c.elapsed)}'),
        actions: [
          TextButton(onPressed: () => Navigator.pop(ctx, false), child: const Text('取消')),
          FilledButton(onPressed: () => Navigator.pop(ctx, true), child: const Text('断开')),
        ],
      ),
    );
    if (ok == true && mounted) {
      await c.disconnect();
      if (mounted) Navigator.of(context).pop();
    }
  }
}

String _fmt(Duration d) {
  String two(int n) => n.toString().padLeft(2, '0');
  return '${two(d.inHours)}:${two(d.inMinutes % 60)}:${two(d.inSeconds % 60)}';
}

String fmtDuration(Duration d) => _fmt(d);
