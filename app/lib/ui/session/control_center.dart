// 控制中心：点悬浮球打开。横屏时从右侧滑出，竖屏时是底部抽屉。
import 'package:material_ui/material_ui.dart';

import '../../app_state.dart';
import '../../core/input.dart';
import '../../core/remote.dart';
import '../../core/store.dart';
import '../gesture_help.dart';
import 'controller.dart';
import 'session_page.dart' show fmtDuration;

class ControlCenter extends StatelessWidget {
  const ControlCenter({
    super.key,
    required this.c,
    required this.portrait,
    required this.hud,
    required this.onClose,
    required this.onKeyboard,
    required this.onHud,
    required this.onRotate,
    required this.onDisconnect,
    required this.onResetZoom,
  });

  final SessionController c;
  final bool portrait, hud;
  final VoidCallback onClose, onKeyboard, onRotate, onDisconnect, onResetZoom;
  final ValueChanged<bool> onHud;

  @override
  Widget build(BuildContext context) {
    final mq = MediaQuery.of(context);
    final panel = Theme(
      data: ThemeData(useMaterial3: true, brightness: Brightness.dark, colorSchemeSeed: const Color(0xFF2F6BFF)),
      child: Material(
        color: const Color(0xFF1C1F26),
        borderRadius: portrait ? const BorderRadius.vertical(top: Radius.circular(18)) : const BorderRadius.horizontal(left: Radius.circular(18)),
        clipBehavior: Clip.antiAlias,
        child: DefaultTabController(
          length: 4,
          child: Column(children: [
            _header(context),
            _quickRow(),
            const TabBar(tabs: [Tab(text: '操作'), Tab(text: '画面'), Tab(text: '键鼠'), Tab(text: '网络')], dividerHeight: 0.5),
            Expanded(
              child: TabBarView(children: [
                _OpsTab(c: c, onResetZoom: onResetZoom),
                _VideoTab(c: c),
                _InputTab(c: c),
                _NetTab(c: c),
              ]),
            ),
          ]),
        ),
      ),
    );
    if (portrait) {
      return Positioned(left: 0, right: 0, bottom: 0, height: mq.size.height * 0.62, child: SafeArea(top: false, child: panel));
    }
    final w = (mq.size.width * 0.46).clamp(320.0, 420.0);
    return Positioned(
      top: 0,
      bottom: 0,
      right: 0,
      width: w + mq.padding.right,
      child: Padding(padding: EdgeInsets.only(right: mq.padding.right > 0 ? 0 : 0), child: panel),
    );
  }

  Widget _header(BuildContext context) => Padding(
        padding: const EdgeInsets.fromLTRB(16, 10, 4, 0),
        child: Row(children: [
          Expanded(
            child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
              const Text('控制中心', style: TextStyle(fontSize: 16, fontWeight: FontWeight.w600)),
              Text('${c.title} · ${fmtDuration(c.elapsed)}', style: const TextStyle(fontSize: 12, color: Colors.white60)),
            ]),
          ),
          IconButton(icon: const Icon(Icons.close), onPressed: onClose),
        ]),
      );

  Widget _quickRow() {
    Widget q(IconData icon, String label, VoidCallback onTap, {Color? color, bool active = false}) => Expanded(
          child: InkWell(
            borderRadius: BorderRadius.circular(12),
            onTap: onTap,
            child: Padding(
              padding: const EdgeInsets.symmetric(vertical: 8),
              child: Column(children: [
                Container(
                  width: 42,
                  height: 42,
                  decoration: BoxDecoration(
                      color: active ? const Color(0xFF2F6BFF) : (color ?? const Color(0xFF2C3039)), borderRadius: BorderRadius.circular(12)),
                  child: Icon(icon, size: 21, color: Colors.white),
                ),
                const SizedBox(height: 4),
                Text(label, style: const TextStyle(fontSize: 11.5)),
              ]),
            ),
          ),
        );
    return Padding(
      padding: const EdgeInsets.symmetric(horizontal: 8),
      child: Row(children: [
        q(Icons.keyboard_alt_outlined, '键盘', onKeyboard),
        q(Icons.query_stats, '统计', () => onHud(!hud), active: hud),
        q(Icons.screen_rotation_alt, portrait ? '横屏' : '竖屏', onRotate),
        q(Icons.power_settings_new, '断开', onDisconnect, color: const Color(0xFFB3261E)),
      ]),
    );
  }
}

class _Section extends StatelessWidget {
  const _Section(this.title, this.children);
  final String title;
  final List<Widget> children;
  @override
  Widget build(BuildContext context) => Padding(
        padding: const EdgeInsets.fromLTRB(16, 12, 16, 0),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Text(title, style: const TextStyle(fontSize: 12.5, color: Colors.white60)),
          const SizedBox(height: 6),
          ...children,
        ]),
      );
}

class _OpsTab extends StatelessWidget {
  const _OpsTab({required this.c, required this.onResetZoom});
  final SessionController c;
  final VoidCallback onResetZoom;

  @override
  Widget build(BuildContext context) {
    Widget act(String label, String sub, VoidCallback f) => SizedBox(
          width: 104,
          child: OutlinedButton(
            style: OutlinedButton.styleFrom(padding: const EdgeInsets.symmetric(vertical: 8), shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(10))),
            onPressed: f,
            child: Column(children: [
              Text(label, style: const TextStyle(fontSize: 13)),
              Text(sub, style: const TextStyle(fontSize: 10, color: Colors.white54)),
            ]),
          ),
        );
    return ListenableBuilder(
      listenable: c,
      builder: (context, _) => ListView(children: [
        _Section('操控方式', [
          SegmentedButton<String>(
            segments: const [
              ButtonSegment(value: ControlMode.trackpad, label: Text('触控板模式'), icon: Icon(Icons.mouse_outlined)),
              ButtonSegment(value: ControlMode.touch, label: Text('触屏模式'), icon: Icon(Icons.touch_app_outlined)),
            ],
            selected: {c.controlMode},
            onSelectionChanged: (s) => c.setControlMode(s.first),
          ),
          const SizedBox(height: 4),
          Text(c.controlMode == ControlMode.trackpad ? '手指像笔记本触控板一样移动指针，点按 = 单击' : '点哪里就点电脑屏幕的哪里，滑动 = 拖动',
              style: const TextStyle(fontSize: 11.5, color: Colors.white54)),
        ]),
        _Section('常用操作', [
          Wrap(spacing: 8, runSpacing: 8, children: [
            act('任务管理器', 'Ctrl+Shift+Esc', () => c.combo([Sc.ctrl, Sc.shift, Sc.esc])),
            act('显示桌面', 'Win+D', () => c.combo([Sc.win, 0x20])),
            act('切换窗口', 'Alt+Tab', () => c.combo([Sc.alt, Sc.tab])),
            act('开始菜单', 'Win', () => c.combo([Sc.win])),
            act('截图', 'Win+Shift+S', () => c.combo([Sc.win, Sc.shift, 0x1f])),
            act('关闭窗口', 'Alt+F4', () => c.combo([Sc.alt, 0x3e])),
            act('松开所有键', '按键卡住时用', c.releaseAll),
            act('复位缩放', '画面恢复原大小', onResetZoom),
          ]),
          const SizedBox(height: 8),
          const Text('Ctrl+Alt+Del、锁屏界面操作需要被控端以系统服务运行（M3）。', style: TextStyle(fontSize: 11.5, color: Colors.white54)),
        ]),
        const SizedBox(height: 16),
      ]),
    );
  }
}

class _VideoTab extends StatelessWidget {
  const _VideoTab({required this.c});
  final SessionController c;

  @override
  Widget build(BuildContext context) {
    return ListenableBuilder(
      listenable: c,
      builder: (context, _) {
        final hz = (c.info['hz'] as num?)?.toInt() ?? 0;
        final isTest = c.info['source'] == 'test';
        final e = c.encParams;
        return ListView(children: [
          _Section('画质', [
            Wrap(spacing: 6, runSpacing: 6, children: [
              for (final p in qualityPresets)
                ChoiceChip(
                  label: Text(p.id == 'custom' ? p.label : '${p.label} ${p.kbps ~/ 1000}M'),
                  selected: c.quality == p.id,
                  onSelected: (_) => c.setQuality(p.id),
                ),
            ]),
            if (c.quality == 'custom')
              Row(children: [
                Expanded(
                  child: Slider(
                    min: 2,
                    max: 50,
                    divisions: 48,
                    value: (app.store.settings.customKbps / 1000).clamp(2, 50).toDouble(),
                    label: '${app.store.settings.customKbps ~/ 1000} Mbps',
                    onChanged: (v) {
                      app.store.settings.customKbps = v.round() * 1000;
                      c.refresh();
                    },
                    onChangeEnd: (_) {
                      app.store.saveSettings();
                      c.setQuality('custom');
                    },
                  ),
                ),
                Text('${app.store.settings.customKbps ~/ 1000} Mbps'),
              ]),
            Text(c.cellular ? '当前是蜂窝网络：每分钟约 ${(e.kbps * 60 / 8 / 1000).toStringAsFixed(0)} MB' : '当前码率 ${e.kbps / 1000} Mbps',
                style: const TextStyle(fontSize: 11.5, color: Colors.white54)),
          ]),
          _Section('帧率上限', [
            Wrap(spacing: 6, children: [
              for (final f in fpsChoices)
                ChoiceChip(
                  label: Text('$f'),
                  selected: c.fps == f,
                  onSelected: (!isTest && hz > 0 && f > hz) ? null : (_) => c.setQuality(c.quality, newFps: f),
                ),
            ]),
            if (presetById(c.quality).maxFps != null)
              Text('省流档最高 ${presetById(c.quality).maxFps} 帧', style: const TextStyle(fontSize: 11.5, color: Colors.white54)),
          ]),
          _Section('电脑屏幕', [
            Text(
              c.info.isEmpty
                  ? '等待被控端信息…'
                  : '${c.info['w']}×${c.info['h']} @ ${hz}Hz · ${c.info['enc']}${isTest ? ' · 测试图案' : ''}${c.info['inject'] == false ? ' · 未开启键鼠' : ''}',
              style: const TextStyle(fontSize: 13),
            ),
            const SizedBox(height: 4),
            const Text('多显示器切换、跟随手机分辨率（超级屏）在后续版本提供。', style: TextStyle(fontSize: 11.5, color: Colors.white54)),
          ]),
          const SizedBox(height: 16),
        ]);
      },
    );
  }
}

class _InputTab extends StatefulWidget {
  const _InputTab({required this.c});
  final SessionController c;
  @override
  State<_InputTab> createState() => _InputTabState();
}

class _InputTabState extends State<_InputTab> {
  @override
  Widget build(BuildContext context) {
    final s = app.store.settings;
    return ListView(children: [
      _Section('指针灵敏度（触控板模式）', [
        Slider(
          min: 0.4,
          max: 2.5,
          value: s.sensitivity,
          label: s.sensitivity.toStringAsFixed(1),
          divisions: 21,
          onChanged: (v) => setState(() => s.sensitivity = v),
          onChangeEnd: (_) => app.store.saveSettings(),
        ),
      ]),
      _Section('双指滚动速度', [
        Slider(
          min: 0.3,
          max: 3,
          value: s.scrollSpeed,
          label: s.scrollSpeed.toStringAsFixed(1),
          divisions: 27,
          onChanged: (v) => setState(() => s.scrollSpeed = v),
          onChangeEnd: (_) => app.store.saveSettings(),
        ),
        SwitchListTile(
          contentPadding: EdgeInsets.zero,
          title: const Text('反转滚动方向', style: TextStyle(fontSize: 14)),
          value: s.invertScroll,
          onChanged: (v) {
            setState(() => s.invertScroll = v);
            app.store.saveSettings();
          },
        ),
      ]),
      _Section('手势', [const GestureTable(dense: true)]),
      const SizedBox(height: 16),
    ]);
  }
}

class _NetTab extends StatelessWidget {
  const _NetTab({required this.c});
  final SessionController c;

  @override
  Widget build(BuildContext context) {
    return ListenableBuilder(
      listenable: c,
      builder: (context, _) {
        final s = c.stats ?? NetStats();
        String row(String k, String v) => '$k  $v';
        return ListView(children: [
          _Section('线路', [
            RadioGroup<String>(
              groupValue: c.mode,
              onChanged: (v) => c.setMode(v!),
              child: Column(children: [
                for (final m in LineMode.all)
                  RadioListTile<String>(
                    contentPadding: EdgeInsets.zero,
                    dense: true,
                    value: m,
                    title: Text(LineMode.label(m)),
                    subtitle: Text(LineMode.desc(m), style: const TextStyle(fontSize: 11.5)),
                  ),
              ]),
            ),
          ]),
          _Section('实时状态', [
            Text(
              [
                row('当前线路', s.line.isEmpty ? '-' : s.line),
                row('往返延迟', '${s.rtt.toStringAsFixed(0)} ms'),
                row('端到端　', '约 ${s.e2eMs.toStringAsFixed(0)} ms（估算）'),
                row('帧率　　', '${s.fps.toStringAsFixed(0)} 帧'),
                row('码率　　', '${s.mbps.toStringAsFixed(1)} Mbps'),
                row('丢包　　', '${s.loss.toStringAsFixed(1)}%'),
                row('抖动缓冲', '${s.jitterMs.toStringAsFixed(1)} ms'),
                row('解码　　', '${s.decodeMs.toStringAsFixed(1)} ms ${s.decoder}'),
              ].join('\n'),
              style: const TextStyle(fontSize: 13, height: 1.5),
            ),
            SwitchListTile(
              contentPadding: EdgeInsets.zero,
              title: const Text('左上角常驻显示网络状态', style: TextStyle(fontSize: 14)),
              value: app.store.settings.showNetBadge,
              onChanged: (v) {
                app.store.settings.showNetBadge = v;
                app.store.saveSettings();
                c.refresh();
              },
            ),
          ]),
          const SizedBox(height: 16),
        ]);
      },
    );
  }
}
