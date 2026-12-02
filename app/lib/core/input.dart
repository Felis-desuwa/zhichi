// 键鼠事件编码，格式见 internal/host/sys_windows.go（小端）：
//   0x01 绝对移动 u16 x, u16 y（画面内 0..65535）  0x02 相对移动 i16 dx, i16 dy
//   0x03 鼠标键 u8 键(0左 1右 2中 3后退 4前进), u8 按下
//   0x04 滚轮 i16 dy(正数向上), i16 dx，120 为一格   0x05 键盘 u16 扫描码(0xE0xx 扩展键), u8 按下
//   0x06 文字 UTF-8   0x07 全部松开
import 'dart:convert';
import 'dart:typed_data';

class Pkt {
  static Uint8List absMove(double nx, double ny) {
    final b = ByteData(5)
      ..setUint8(0, 1)
      ..setUint16(1, (nx.clamp(0.0, 1.0) * 65535).round(), Endian.little)
      ..setUint16(3, (ny.clamp(0.0, 1.0) * 65535).round(), Endian.little);
    return b.buffer.asUint8List();
  }

  static Uint8List relMove(int dx, int dy) {
    final b = ByteData(5)
      ..setUint8(0, 2)
      ..setInt16(1, dx.clamp(-32768, 32767), Endian.little)
      ..setInt16(3, dy.clamp(-32768, 32767), Endian.little);
    return b.buffer.asUint8List();
  }

  static Uint8List button(int btn, bool down) => Uint8List.fromList([3, btn, down ? 1 : 0]);

  static Uint8List wheel(int dy, int dx) {
    final b = ByteData(5)
      ..setUint8(0, 4)
      ..setInt16(1, dy.clamp(-32768, 32767), Endian.little)
      ..setInt16(3, dx.clamp(-32768, 32767), Endian.little);
    return b.buffer.asUint8List();
  }

  static Uint8List key(int sc, bool down) {
    final b = ByteData(4)
      ..setUint8(0, 5)
      ..setUint16(1, sc, Endian.little)
      ..setUint8(3, down ? 1 : 0);
    return b.buffer.asUint8List();
  }

  static Uint8List text(String s) => Uint8List.fromList([6, ...utf8.encode(s)]);

  static Uint8List releaseAll() => Uint8List.fromList([7]);
}

class Btn {
  static const left = 0, right = 1, middle = 2, back = 3, forward = 4;
}

/// PC/AT 第 1 套扫描码。
class Sc {
  static const esc = 0x01, backspace = 0x0e, tab = 0x0f, enter = 0x1c, space = 0x39, caps = 0x3a;
  static const ctrl = 0x1d, shift = 0x2a, alt = 0x38, win = 0xe05b;
  static const rctrl = 0xe01d, rshift = 0x36, ralt = 0xe038, rwin = 0xe05c, menu = 0xe05d;
  static const up = 0xe048, down = 0xe050, left = 0xe04b, right = 0xe04d;
  static const home = 0xe047, end = 0xe04f, pgUp = 0xe049, pgDn = 0xe051, ins = 0xe052, del = 0xe053;
  static const prtSc = 0xe037;
  static const f = [0x3b, 0x3c, 0x3d, 0x3e, 0x3f, 0x40, 0x41, 0x42, 0x43, 0x44, 0x57, 0x58]; // F1..F12

  static bool isModifier(int sc) => const {ctrl, shift, alt, win, rctrl, rshift, ralt, rwin}.contains(sc);
}

/// 美式键盘上字符对应的扫描码和是否要按 Shift，用于「修饰键 + 软键盘字母」组成快捷键。
({int sc, bool shift})? charToScancode(String ch) {
  if (ch.length != 1) return null;
  final c = ch.codeUnitAt(0);
  const letters = [
    0x1e, 0x30, 0x2e, 0x20, 0x12, 0x21, 0x22, 0x23, 0x17, 0x24, 0x25, 0x26, 0x32, //
    0x31, 0x18, 0x19, 0x10, 0x13, 0x1f, 0x14, 0x16, 0x2f, 0x11, 0x2d, 0x15, 0x2c,
  ];
  if (c >= 0x61 && c <= 0x7a) return (sc: letters[c - 0x61], shift: false);
  if (c >= 0x41 && c <= 0x5a) return (sc: letters[c - 0x41], shift: true);
  if (c >= 0x31 && c <= 0x39) return (sc: 0x02 + c - 0x31, shift: false);
  const plain = {
    '0': 0x0b, '-': 0x0c, '=': 0x0d, '[': 0x1a, ']': 0x1b, '\\': 0x2b, ';': 0x27, "'": 0x28, //
    '`': 0x29, ',': 0x33, '.': 0x34, '/': 0x35, ' ': 0x39,
  };
  const shifted = {
    '!': 0x02, '@': 0x03, '#': 0x04, r'$': 0x05, '%': 0x06, '^': 0x07, '&': 0x08, '*': 0x09, '(': 0x0a, //
    ')': 0x0b, '_': 0x0c, '+': 0x0d, '{': 0x1a, '}': 0x1b, '|': 0x2b, ':': 0x27, '"': 0x28, '~': 0x29,
    '<': 0x33, '>': 0x34, '?': 0x35,
  };
  if (plain.containsKey(ch)) return (sc: plain[ch]!, shift: false);
  if (shifted.containsKey(ch)) return (sc: shifted[ch]!, shift: true);
  return null;
}

/// USB HID 键盘用法码（Flutter PhysicalKeyboardKey.usbHidUsage 低 16 位）→ 扫描码，用于外接键盘和网页调试。
int? hidToScancode(int usage) {
  if ((usage >> 16) != 0x07) return null;
  final u = usage & 0xffff;
  if (u >= 0x04 && u <= 0x1d) {
    const letters = [
      0x1e, 0x30, 0x2e, 0x20, 0x12, 0x21, 0x22, 0x23, 0x17, 0x24, 0x25, 0x26, 0x32, //
      0x31, 0x18, 0x19, 0x10, 0x13, 0x1f, 0x14, 0x16, 0x2f, 0x11, 0x2d, 0x15, 0x2c,
    ];
    return letters[u - 0x04];
  }
  if (u >= 0x1e && u <= 0x27) return 0x02 + (u - 0x1e); // 1..9, 0
  if (u >= 0x3a && u <= 0x43) return 0x3b + (u - 0x3a); // F1..F10
  return _hidMisc[u];
}

const _hidMisc = <int, int>{
  0x28: 0x1c, 0x29: 0x01, 0x2a: 0x0e, 0x2b: 0x0f, 0x2c: 0x39, 0x2d: 0x0c, 0x2e: 0x0d, 0x2f: 0x1a, //
  0x30: 0x1b, 0x31: 0x2b, 0x32: 0x2b, 0x33: 0x27, 0x34: 0x28, 0x35: 0x29, 0x36: 0x33, 0x37: 0x34,
  0x38: 0x35, 0x39: 0x3a, 0x44: 0x57, 0x45: 0x58, 0x46: 0xe037, 0x47: 0x46, 0x48: 0x45,
  0x49: 0xe052, 0x4a: 0xe047, 0x4b: 0xe049, 0x4c: 0xe053, 0x4d: 0xe04f, 0x4e: 0xe051,
  0x4f: 0xe04d, 0x50: 0xe04b, 0x51: 0xe050, 0x52: 0xe048,
  0x53: 0xe045, 0x54: 0xe035, 0x55: 0x37, 0x56: 0x4a, 0x57: 0x4e, 0x58: 0xe01c,
  0x59: 0x4f, 0x5a: 0x50, 0x5b: 0x51, 0x5c: 0x4b, 0x5d: 0x4c, 0x5e: 0x4d, 0x5f: 0x47, 0x60: 0x48,
  0x61: 0x49, 0x62: 0x52, 0x63: 0x53, 0x64: 0x56, 0x65: 0xe05d, 0x87: 0x73, 0x89: 0x7d,
  0xe0: 0x1d, 0xe1: 0x2a, 0xe2: 0x38, 0xe3: 0xe05b, 0xe4: 0xe01d, 0xe5: 0x36, 0xe6: 0xe038, 0xe7: 0xe05c,
};

/// 屏幕上的一个按键。
class KeyDef {
  final String label;
  final int sc;
  final double flex;
  const KeyDef(this.label, this.sc, [this.flex = 1]);
}

/// 键盘面板「电脑键盘」页的布局。
const pcKeyboardRows = <List<KeyDef>>[
  [
    KeyDef('Esc', Sc.esc), KeyDef('F1', 0x3b), KeyDef('F2', 0x3c), KeyDef('F3', 0x3d), KeyDef('F4', 0x3e), //
    KeyDef('F5', 0x3f), KeyDef('F6', 0x40), KeyDef('F7', 0x41), KeyDef('F8', 0x42), KeyDef('F9', 0x43),
    KeyDef('F10', 0x44), KeyDef('F11', 0x57), KeyDef('F12', 0x58), KeyDef('PrtSc', Sc.prtSc), KeyDef('Del', Sc.del),
  ],
  [
    KeyDef('`', 0x29), KeyDef('1', 0x02), KeyDef('2', 0x03), KeyDef('3', 0x04), KeyDef('4', 0x05), //
    KeyDef('5', 0x06), KeyDef('6', 0x07), KeyDef('7', 0x08), KeyDef('8', 0x09), KeyDef('9', 0x0a),
    KeyDef('0', 0x0b), KeyDef('-', 0x0c), KeyDef('=', 0x0d), KeyDef('⌫', Sc.backspace, 1.6),
  ],
  [
    KeyDef('Tab', Sc.tab, 1.4), KeyDef('Q', 0x10), KeyDef('W', 0x11), KeyDef('E', 0x12), KeyDef('R', 0x13), //
    KeyDef('T', 0x14), KeyDef('Y', 0x15), KeyDef('U', 0x16), KeyDef('I', 0x17), KeyDef('O', 0x18),
    KeyDef('P', 0x19), KeyDef('[', 0x1a), KeyDef(']', 0x1b), KeyDef('\\', 0x2b, 1.2),
  ],
  [
    KeyDef('Caps', Sc.caps, 1.7), KeyDef('A', 0x1e), KeyDef('S', 0x1f), KeyDef('D', 0x20), KeyDef('F', 0x21), //
    KeyDef('G', 0x22), KeyDef('H', 0x23), KeyDef('J', 0x24), KeyDef('K', 0x25), KeyDef('L', 0x26),
    KeyDef(';', 0x27), KeyDef("'", 0x28), KeyDef('Enter', Sc.enter, 1.9),
  ],
  [
    KeyDef('Shift', Sc.shift, 2.2), KeyDef('Z', 0x2c), KeyDef('X', 0x2d), KeyDef('C', 0x2e), KeyDef('V', 0x2f), //
    KeyDef('B', 0x30), KeyDef('N', 0x31), KeyDef('M', 0x32), KeyDef(',', 0x33), KeyDef('.', 0x34),
    KeyDef('/', 0x35), KeyDef('↑', Sc.up), KeyDef('Shift', Sc.rshift, 1.4),
  ],
  [
    KeyDef('Ctrl', Sc.ctrl, 1.4), KeyDef('Win', Sc.win, 1.2), KeyDef('Alt', Sc.alt, 1.2), KeyDef('Space', Sc.space, 5.6), //
    KeyDef('Alt', Sc.ralt, 1.2), KeyDef('Ctrl', Sc.rctrl, 1.2), KeyDef('←', Sc.left), KeyDef('↓', Sc.down),
    KeyDef('→', Sc.right),
  ],
];

/// 快捷键页：标题、说明、按键序列（前面的是修饰键）。
class Shortcut {
  final String title, keys;
  final List<int> sc;
  const Shortcut(this.title, this.keys, this.sc);
}

const shortcuts = <Shortcut>[
  Shortcut('复制', 'Ctrl+C', [Sc.ctrl, 0x2e]),
  Shortcut('粘贴', 'Ctrl+V', [Sc.ctrl, 0x2f]),
  Shortcut('剪切', 'Ctrl+X', [Sc.ctrl, 0x2d]),
  Shortcut('撤销', 'Ctrl+Z', [Sc.ctrl, 0x2c]),
  Shortcut('全选', 'Ctrl+A', [Sc.ctrl, 0x1e]),
  Shortcut('保存', 'Ctrl+S', [Sc.ctrl, 0x1f]),
  Shortcut('查找', 'Ctrl+F', [Sc.ctrl, 0x21]),
  Shortcut('切换窗口', 'Alt+Tab', [Sc.alt, Sc.tab]),
  Shortcut('显示桌面', 'Win+D', [Sc.win, 0x20]),
  Shortcut('资源管理器', 'Win+E', [Sc.win, 0x12]),
  Shortcut('截图', 'Win+Shift+S', [Sc.win, Sc.shift, 0x1f]),
  Shortcut('任务管理器', 'Ctrl+Shift+Esc', [Sc.ctrl, Sc.shift, Sc.esc]),
  Shortcut('关闭窗口', 'Alt+F4', [Sc.alt, 0x3e]),
  Shortcut('关闭标签', 'Ctrl+W', [Sc.ctrl, 0x11]),
  Shortcut('刷新', 'F5', [0x3f]),
  Shortcut('切换输入法', 'Win+Space', [Sc.win, Sc.space]),
];
