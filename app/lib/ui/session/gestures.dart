// 触控手势 → 鼠标操作。与界面无关，方便单元测试。
//
//                触控板模式（默认）                 触屏模式
//  单指点按      在指针位置左键单击                在手指位置左键单击
//  单指滑动      移动指针（相对移动，带加速）      按住左键拖动
//  点按后按住拖  按住左键拖动（选文字、拖窗口）    同单指滑动
//  单指长按      —                                  右键
//  双指点按      右键                              右键（在两指中间）
//  双指上下滑    滚轮                              滚轮
//  双指捏合      本地放大画面                      本地放大画面
//  三指点按      弹出 / 收起键盘                   同左
import 'dart:async';
import 'dart:math' as math;
import 'dart:ui';

abstract class GestureSink {
  /// 画面在屏幕上的位置（含缩放平移）。
  Rect get content;
  bool get trackpad;
  double get sensitivity;
  double get scrollSpeed;
  bool get invertScroll;
  Offset get cursor; // 画面内 0..1

  void moveTo(Offset norm);
  void button(int btn, bool down);
  void wheel(int dy, int dx);
  void zoom(double factor, Offset focal);
  void pan(Offset delta);
  void followCursor();
  void toggleKeyboard();
}

class _Ptr {
  Offset start, pos;
  final Duration t0;
  _Ptr(this.start, this.t0) : pos = start;
}

enum _Two { undecided, scroll, zoom }

class GestureEngine {
  GestureEngine(this.sink);
  final GestureSink sink;

  static const slop = 8.0;
  static const tapMs = 250;

  final _ptrs = <int, _Ptr>{};
  int _maxFingers = 0;
  Duration _gestureStart = Duration.zero;

  // 单指
  bool _moved = false, _dragging = false, _dragArmed = false, _longPressed = false;
  Duration _lastMoveT = Duration.zero;
  Duration? _lastTapUp;
  Offset? _lastTapPos;
  Timer? _longPress;

  // 双指
  _Two _two = _Two.undecided;
  double _d0 = 0, _dLast = 0;
  Offset _c0 = Offset.zero, _cLast = Offset.zero;
  double _wheelY = 0, _wheelX = 0;
  bool _twoMoved = false;

  Offset _norm(Offset p) {
    final r = sink.content;
    if (r.width <= 0 || r.height <= 0) return const Offset(0.5, 0.5);
    return Offset(((p.dx - r.left) / r.width).clamp(0.0, 1.0), ((p.dy - r.top) / r.height).clamp(0.0, 1.0));
  }

  Offset get _centroid {
    var s = Offset.zero;
    for (final p in _ptrs.values) {
      s += p.pos;
    }
    return s / _ptrs.length.toDouble();
  }

  double get _spread {
    final v = _ptrs.values.toList();
    return v.length < 2 ? 0 : (v[0].pos - v[1].pos).distance;
  }

  void down(int id, Offset p, Duration t) {
    if (_ptrs.isEmpty) {
      _gestureStart = t;
      _maxFingers = 0;
      _moved = _dragging = _longPressed = false;
      _two = _Two.undecided;
      _twoMoved = false;
      final lt = _lastTapUp, lp = _lastTapPos;
      _dragArmed = sink.trackpad && lt != null && lp != null && (t - lt).inMilliseconds < 300 && (p - lp).distance < 60;
      _lastMoveT = t;
      if (!sink.trackpad) {
        _longPress?.cancel();
        _longPress = Timer(const Duration(milliseconds: 550), () {
          if (_ptrs.length == 1 && !_moved && _maxFingers == 1) {
            _longPressed = true;
            sink.moveTo(_norm(p));
            sink.button(1, true);
            sink.button(1, false);
          }
        });
      }
    }
    _ptrs[id] = _Ptr(p, t);
    _maxFingers = math.max(_maxFingers, _ptrs.length);
    if (_ptrs.length == 2) {
      _longPress?.cancel();
      if (_dragging) {
        sink.button(0, false); // 单指拖动中又放下一指：先结束拖动
        _dragging = false;
      }
      _d0 = _dLast = _spread;
      _c0 = _cLast = _centroid;
      _wheelX = _wheelY = 0;
    }
  }

  void move(int id, Offset p, Duration t) {
    final ptr = _ptrs[id];
    if (ptr == null) return;
    final prev = ptr.pos;
    ptr.pos = p;

    if (_maxFingers == 1 && _ptrs.length == 1) {
      if (!_moved && (p - ptr.start).distance > slop) {
        _moved = true;
        _longPress?.cancel();
        if (sink.trackpad && _dragArmed) {
          sink.button(0, true);
          _dragging = true;
        } else if (!sink.trackpad && !_longPressed) {
          sink.moveTo(_norm(ptr.start));
          sink.button(0, true);
          _dragging = true;
        }
      }
      if (!_moved) return;
      if (sink.trackpad) {
        final dt = math.max((t - _lastMoveT).inMicroseconds / 1000.0, 1.0);
        _lastMoveT = t;
        final d = p - prev;
        final speed = d.distance / dt; // 像素/毫秒
        final gain = sink.sensitivity * (0.55 + speed * 0.9).clamp(0.55, 3.2);
        final r = sink.content;
        final c = sink.cursor;
        sink.moveTo(Offset(c.dx + d.dx * gain / r.width, c.dy + d.dy * gain / r.height));
        sink.followCursor();
      } else if (_dragging) {
        sink.moveTo(_norm(p));
      }
      return;
    }

    if (_ptrs.length == 2 && _maxFingers == 2) {
      final c = _centroid, d = _spread;
      if (_two == _Two.undecided) {
        if ((d - _d0).abs() > 24) {
          _two = _Two.zoom;
        } else if ((c - _c0).distance > 12) {
          _two = _Two.scroll;
        }
      }
      if ((c - _c0).distance > slop || (d - _d0).abs() > slop) _twoMoved = true;
      if (_two == _Two.zoom) {
        if (_dLast > 0) sink.zoom(d / _dLast, c);
        sink.pan(c - _cLast);
      } else if (_two == _Two.scroll) {
        final k = 2.4 * sink.scrollSpeed * (sink.invertScroll ? -1 : 1);
        final delta = c - _cLast;
        _wheelY += delta.dy * k; // 手指往下 = 内容往下 = 滚轮向上
        _wheelX -= delta.dx * k;
        final wy = _wheelY.truncate(), wx = _wheelX.truncate();
        if (wy != 0 || wx != 0) {
          sink.wheel(wy, wx);
          _wheelY -= wy;
          _wheelX -= wx;
        }
      }
      _dLast = d;
      _cLast = c;
    }
    if (_ptrs.length >= 3 && (p - ptr.start).distance > 20) _twoMoved = true;
  }

  void up(int id, Offset p, Duration t) {
    final ptr = _ptrs[id];
    if (ptr == null) return;
    ptr.pos = p;
    final ms = (t - _gestureStart).inMilliseconds;

    if (_maxFingers == 1) {
      _longPress?.cancel();
      _ptrs.remove(id);
      if (_dragging) {
        if (!sink.trackpad) sink.moveTo(_norm(p));
        sink.button(0, false);
      } else if (!_moved && !_longPressed && ms < tapMs) {
        if (!sink.trackpad) sink.moveTo(_norm(p));
        sink.button(0, true);
        sink.button(0, false);
        _lastTapUp = t;
        _lastTapPos = p;
        return;
      }
      _lastTapUp = null;
      _dragging = false;
      return;
    }

    // 多指：第一根手指抬起时判定点按
    if (_ptrs.length == _maxFingers && !_twoMoved && ms < 350) {
      if (_maxFingers == 2 && _two == _Two.undecided) {
        if (!sink.trackpad) sink.moveTo(_norm(_centroid));
        sink.button(1, true);
        sink.button(1, false);
      } else if (_maxFingers == 3) {
        sink.toggleKeyboard();
      }
    }
    _ptrs.remove(id);
    _lastTapUp = null;
    if (_ptrs.isEmpty) _maxFingers = 0;
    // 剩下的手指不再触发单指操作，直到全部抬起
  }

  void cancel(int id) {
    _longPress?.cancel();
    if (_dragging) {
      sink.button(0, false);
      _dragging = false;
    }
    _ptrs.remove(id);
    if (_ptrs.isEmpty) _maxFingers = 0;
  }
}
