// 键盘面板：系统输入法（打中文）、快捷键、完整电脑键盘三页；修饰键常驻，点一下锁一次，再点常按。
import 'package:material_ui/material_ui.dart';

import '../../core/input.dart';
import 'controller.dart';

enum KbPage { ime, shortcuts, pc }

class KeyboardPanel extends StatelessWidget {
  const KeyboardPanel({super.key, required this.c, required this.page, required this.onPage, required this.onClose});
  final SessionController c;
  final KbPage page;
  final ValueChanged<KbPage> onPage;
  final VoidCallback onClose;

  static const _barH = 38.0, _modH = 40.0, _shortcutsH = 168.0, _pcRowH = 33.0;

  static double heightFor(KbPage p) => switch (p) {
        KbPage.ime => _barH + _modH,
        KbPage.shortcuts => _barH + _modH + _shortcutsH,
        KbPage.pc => _barH + pcKeyboardRows.length * _pcRowH + 6,
      };

  @override
  Widget build(BuildContext context) {
    final pad = MediaQuery.of(context).padding;
    return Theme(
      data: ThemeData.dark(useMaterial3: true),
      child: Material(
        color: const Color(0xF2202329),
        child: Padding(
          padding: EdgeInsets.only(left: pad.left, right: pad.right),
          child: SizedBox(
            height: heightFor(page),
            child: Column(children: [
              _bar(),
              if (page != KbPage.pc) _modRow(),
              if (page == KbPage.shortcuts) _shortcuts(),
              if (page == KbPage.pc) _pcKeyboard(),
            ]),
          ),
        ),
      ),
    );
  }

  Widget _bar() {
    Widget tab(KbPage p, String label) => Expanded(
          child: InkWell(
            onTap: () => onPage(p),
            child: Center(
              child: Text(label,
                  style: TextStyle(
                      fontSize: 13,
                      color: page == p ? Colors.white : Colors.white54,
                      fontWeight: page == p ? FontWeight.w600 : FontWeight.normal)),
            ),
          ),
        );
    return SizedBox(
      height: _barH,
      child: Row(children: [
        tab(KbPage.ime, '输入法'),
        tab(KbPage.shortcuts, '快捷键'),
        tab(KbPage.pc, '电脑键盘'),
        const SizedBox(width: 24),
        IconButton(
          tooltip: '收起键盘',
          icon: const Icon(Icons.keyboard_hide_outlined, size: 20),
          onPressed: onClose,
        ),
      ]),
    );
  }

  Widget _modRow() {
    const keys = [
      KeyDef('Esc', Sc.esc), KeyDef('Tab', Sc.tab), KeyDef('Ctrl', Sc.ctrl), KeyDef('Shift', Sc.shift), //
      KeyDef('Alt', Sc.alt), KeyDef('Win', Sc.win), KeyDef('←', Sc.left), KeyDef('↑', Sc.up),
      KeyDef('↓', Sc.down), KeyDef('→', Sc.right), KeyDef('Del', Sc.del), KeyDef('⌫', Sc.backspace),
    ];
    return SizedBox(
      height: _modH,
      child: Row(children: [for (final k in keys) Expanded(child: _Key(c: c, k: k, h: _modH - 6))]),
    );
  }

  Widget _shortcuts() => SizedBox(
        height: _shortcutsH,
        child: LayoutBuilder(
          builder: (context, box) => GridView(
          gridDelegate: SliverGridDelegateWithFixedCrossAxisCount(crossAxisCount: box.maxWidth > 600 ? 8 : 4, mainAxisExtent: 40),
          padding: const EdgeInsets.fromLTRB(4, 4, 4, 0),
          children: [
            for (final s in shortcuts)
              Padding(
                padding: const EdgeInsets.all(2),
                child: Material(
                  color: const Color(0xFF353943),
                  borderRadius: BorderRadius.circular(6),
                  child: InkWell(
                    borderRadius: BorderRadius.circular(6),
                    onTap: () => c.combo(s.sc),
                    child: Column(mainAxisAlignment: MainAxisAlignment.center, children: [
                      Text(s.title, style: const TextStyle(fontSize: 12.5, color: Colors.white)),
                      Text(s.keys, style: const TextStyle(fontSize: 9.5, color: Colors.white54)),
                    ]),
                  ),
                ),
              ),
          ],
        ),
        ),
      );

  Widget _pcKeyboard() => Padding(
        padding: const EdgeInsets.symmetric(horizontal: 3),
        child: Column(children: [
          for (final row in pcKeyboardRows)
            SizedBox(
              height: _pcRowH,
              child: Row(children: [
                for (final k in row) Expanded(flex: (k.flex * 10).round(), child: _Key(c: c, k: k, h: _pcRowH - 4)),
              ]),
            ),
        ]),
      );
}

class _Key extends StatelessWidget {
  const _Key({required this.c, required this.k, required this.h});
  final SessionController c;
  final KeyDef k;
  final double h;

  @override
  Widget build(BuildContext context) {
    final modSc = switch (k.sc) { Sc.rctrl => Sc.ctrl, Sc.rshift => Sc.shift, Sc.ralt => Sc.alt, Sc.rwin => Sc.win, _ => k.sc };
    final st = c.mods[modSc];
    final color = switch (st) {
      ModState.once => const Color(0xFF2F6BFF),
      ModState.locked => const Color(0xFFFF9F0A),
      _ => const Color(0xFF353943),
    };
    return Padding(
      padding: const EdgeInsets.all(2),
      child: Material(
        color: color,
        borderRadius: BorderRadius.circular(5),
        child: InkWell(
          borderRadius: BorderRadius.circular(5),
          onTap: () => st != null ? c.toggleMod(modSc) : c.tapKey(k.sc),
          child: SizedBox(
            height: h,
            child: Center(
              child: Text(k.label, maxLines: 1, style: TextStyle(fontSize: k.label.length > 3 ? 11 : 13, color: Colors.white)),
            ),
          ),
        ),
      ),
    );
  }
}
