import 'package:material_ui/material_ui.dart';

const _rows = [
  ('单指点按', '在指针位置左键单击', '在手指位置左键单击'),
  ('单指滑动', '移动指针（带加速）', '按住左键拖动'),
  ('点按后按住拖', '按住左键拖动（选文字、拖窗口）', '同单指滑动'),
  ('单指长按', '—', '右键'),
  ('双指点按', '右键', '右键'),
  ('双指上下滑', '滚轮', '滚轮'),
  ('双指捏合', '本地放大画面', '本地放大画面'),
  ('三指点按', '弹出 / 收起键盘', '弹出 / 收起键盘'),
  ('长按悬浮球', '弹出键盘', '弹出键盘'),
];

class GestureTable extends StatelessWidget {
  const GestureTable({super.key, this.dense = false});
  final bool dense;

  @override
  Widget build(BuildContext context) {
    final fs = dense ? 11.5 : 13.5;
    final head = TextStyle(fontSize: fs, fontWeight: FontWeight.w600);
    final body = TextStyle(fontSize: fs);
    Widget cell(String t, TextStyle s) => Padding(padding: EdgeInsets.symmetric(vertical: dense ? 4 : 8, horizontal: 4), child: Text(t, style: s));
    return Table(
      columnWidths: const {0: FlexColumnWidth(1.1), 1: FlexColumnWidth(1.5), 2: FlexColumnWidth(1.3)},
      border: TableBorder(horizontalInside: BorderSide(color: Theme.of(context).dividerColor, width: 0.5)),
      children: [
        TableRow(children: [cell('手势', head), cell('触控板模式', head), cell('触屏模式', head)]),
        for (final (g, a, b) in _rows) TableRow(children: [cell(g, body), cell(a, body), cell(b, body)]),
      ],
    );
  }
}

class GestureHelpPage extends StatelessWidget {
  const GestureHelpPage({super.key});
  @override
  Widget build(BuildContext context) => Scaffold(
        appBar: AppBar(title: const Text('手势说明')),
        body: ListView(padding: const EdgeInsets.all(16), children: const [
          GestureTable(),
          SizedBox(height: 16),
          Text('触控板模式像笔记本触控板：手指在哪都行，指针跟着相对移动，适合办公。触屏模式点哪里就点电脑屏幕的哪里。'
              '放大画面后，触控板模式下画面会跟着指针走。'),
        ]),
      );
}
