import 'dart:convert';
import 'dart:typed_data';
import 'dart:ui';

import 'package:flutter_test/flutter_test.dart';
import 'package:zhichi/core/auth.dart';
import 'package:zhichi/core/input.dart';
import 'package:zhichi/ui/session/gestures.dart';

void main() {
  // 向量由 Go 端 internal/proto 生成，两边必须逐字节一致
  test('密钥派生与签名和 Go 端一致', () async {
    final k = await deriveKey('123456789', 'password123');
    expect(base64.encode(k), 'NhZS6X0sUcu0NGS6ZsetuBH30rLdzh19QAfN/hxwGxE=');
    expect(await sign(k, ['auth', 'abc', 'n0nce']), 'EAnCL2lcZ-IgUm-mF1WiejuBLhWaqs_zpTfoBxmAOTo');
    expect(fingerprint('v=0\r\na=fingerprint:sha-256  ab:cd:EF\r\n'), 'SHA-256 AB:CD:EF');
  });

  test('解析 Go 端生成的绑定链接', () {
    const link = 'zhichi://bind?i=123456789&k=NhZS6X0sUcu0NGS6ZsetuBH30rLdzh19QAfN_hxwGxE'
        '&n=%E5%AE%B6%E9%87%8C%E7%94%B5%E8%84%91&s=wss%3A%2F%2Frelay.example.com%2Fws&t=tok&v=1';
    final b = BindInfo.parse(link);
    expect(b.server, 'wss://relay.example.com/ws');
    expect(b.token, 'tok');
    expect(b.id, '123456789');
    expect(b.name, '家里电脑');
    expect(base64.encode(b.key), 'NhZS6X0sUcu0NGS6ZsetuBH30rLdzh19QAfN/hxwGxE=');
    expect(() => BindInfo.parse('https://example.com'), throwsFormatException);
  });

  test('输入事件编码', () {
    expect(Pkt.absMove(1, 0), Uint8List.fromList([1, 0xff, 0xff, 0, 0]));
    expect(Pkt.wheel(-120, 0), Uint8List.fromList([4, 0x88, 0xff, 0, 0]));
    expect(Pkt.key(Sc.win, true), Uint8List.fromList([5, 0x5b, 0xe0, 1]));
    expect(Pkt.text('中'), Uint8List.fromList([6, 0xe4, 0xb8, 0xad]));
    expect(charToScancode('C'), (sc: 0x2e, shift: true));
    expect(hidToScancode(0x00070004), 0x1e); // A
    expect(hidToScancode(0x000700e3), Sc.win);
  });

  group('手势', () {
    late _Sink s;
    late GestureEngine g;
    setUp(() {
      s = _Sink();
      g = GestureEngine(s);
    });
    Duration ms(int n) => Duration(milliseconds: n);

    test('触控板：单指点按 = 左键单击，不移动指针', () {
      g.down(1, const Offset(100, 100), ms(0));
      g.up(1, const Offset(101, 100), ms(80));
      expect(s.log, ['b0+', 'b0-']);
    });

    test('触控板：滑动相对移动指针', () {
      g.down(1, const Offset(100, 100), ms(0));
      for (var i = 1; i <= 10; i++) {
        g.move(1, Offset(100.0 + i * 10, 100), ms(i * 8));
      }
      g.up(1, const Offset(200, 100), ms(90));
      expect(s.log.where((e) => e.startsWith('b')), isEmpty);
      expect(s.cursor.dx, greaterThan(0.5));
      expect(s.cursor.dy, closeTo(0.5, 1e-9));
    });

    test('触控板：点按后按住拖动 = 左键拖动', () {
      g.down(1, const Offset(100, 100), ms(0));
      g.up(1, const Offset(100, 100), ms(60));
      g.down(1, const Offset(102, 100), ms(200));
      g.move(1, const Offset(150, 100), ms(230));
      g.up(1, const Offset(150, 100), ms(300));
      expect(s.log, ['b0+', 'b0-', 'b0+', 'b0-']);
      expect(s.cursor.dx, greaterThan(0.5));
    });

    test('双指点按 = 右键；双指滑动 = 滚轮；三指点按 = 键盘', () {
      g.down(1, const Offset(100, 100), ms(0));
      g.down(2, const Offset(200, 100), ms(10));
      g.up(1, const Offset(100, 100), ms(90));
      g.up(2, const Offset(200, 100), ms(95));
      expect(s.log, ['b1+', 'b1-']);

      s.log.clear();
      g.down(1, const Offset(100, 100), ms(1000));
      g.down(2, const Offset(200, 100), ms(1005));
      for (var i = 1; i <= 5; i++) {
        g.move(1, Offset(100, 100.0 + i * 10), ms(1005 + i * 10));
        g.move(2, Offset(200, 100.0 + i * 10), ms(1006 + i * 10));
      }
      g.up(1, const Offset(100, 150), ms(1100));
      g.up(2, const Offset(200, 150), ms(1100));
      final wheel = s.log.where((e) => e.startsWith('w')).map((e) => int.parse(e.substring(1))).fold(0, (a, b) => a + b);
      expect(wheel, greaterThan(0)); // 手指往下 = 滚轮向上
      expect(s.log.where((e) => e.startsWith('b')), isEmpty);

      s.log.clear();
      g.down(1, const Offset(100, 100), ms(2000));
      g.down(2, const Offset(150, 100), ms(2005));
      g.down(3, const Offset(200, 100), ms(2010));
      g.up(1, const Offset(100, 100), ms(2100));
      g.up(2, const Offset(150, 100), ms(2100));
      g.up(3, const Offset(200, 100), ms(2100));
      expect(s.log, ['kb']);
    });

    test('触屏：点按在手指位置单击，滑动 = 拖动', () {
      s.trackpad = false;
      g.down(1, const Offset(250, 150), ms(0));
      g.up(1, const Offset(250, 150), ms(50));
      expect(s.log, ['m0.50,0.50', 'b0+', 'b0-']);
      s.log.clear();
      g.down(1, const Offset(0, 0), ms(500));
      g.move(1, const Offset(50, 0), ms(520));
      g.up(1, const Offset(100, 0), ms(560));
      expect(s.log.first, 'm0.00,0.00');
      expect(s.log[1], 'b0+');
      expect(s.log.last, 'b0-');
    });

    test('双指捏合缩放画面，不发鼠标事件', () {
      g.down(1, const Offset(200, 150), ms(0));
      g.down(2, const Offset(300, 150), ms(5));
      g.move(2, const Offset(360, 150), ms(30));
      g.up(1, const Offset(200, 150), ms(60));
      g.up(2, const Offset(360, 150), ms(60));
      expect(s.zoomed, greaterThan(1.3));
      expect(s.log.where((e) => e.startsWith('b') || e.startsWith('w')), isEmpty);
    });
  });
}

class _Sink implements GestureSink {
  final log = <String>[];
  @override
  Rect content = const Rect.fromLTWH(0, 0, 500, 300);
  @override
  bool trackpad = true;
  @override
  double get sensitivity => 1;
  @override
  double get scrollSpeed => 1;
  @override
  bool get invertScroll => false;
  @override
  Offset cursor = const Offset(0.5, 0.5);
  double zoomed = 1;

  @override
  void moveTo(Offset n) {
    cursor = n;
    if (!trackpad) log.add('m${n.dx.toStringAsFixed(2)},${n.dy.toStringAsFixed(2)}');
  }

  @override
  void button(int btn, bool down) => log.add('b$btn${down ? '+' : '-'}');
  @override
  void wheel(int dy, int dx) => log.add('w$dy');
  @override
  void zoom(double f, Offset focal) => zoomed *= f;
  @override
  void pan(Offset d) {}
  @override
  void followCursor() {}
  @override
  void toggleKeyboard() => log.add('kb');
}
