// 扫码绑定：扫电脑上 zhichi-host -qr 显示的二维码。
import 'package:material_ui/material_ui.dart';
import 'package:mobile_scanner/mobile_scanner.dart';

import 'common.dart';

class ScanPage extends StatefulWidget {
  const ScanPage({super.key});
  @override
  State<ScanPage> createState() => _ScanPageState();
}

class _ScanPageState extends State<ScanPage> {
  final _ctl = MobileScannerController(formats: const [BarcodeFormat.qrCode]);
  bool _busy = false;
  String? _err;

  @override
  void dispose() {
    _ctl.dispose();
    super.dispose();
  }

  Future<void> _onDetect(BarcodeCapture cap) async {
    if (_busy) return;
    for (final b in cap.barcodes) {
      final raw = b.rawValue;
      if (raw == null) continue;
      _busy = true;
      if (!mounted) return;
      final msg = await applyBind(context, raw);
      if (!mounted) return;
      if (msg != null && msg.startsWith('已添加')) {
        Navigator.of(context).pop(msg);
        return;
      }
      setState(() => _err = msg ?? '已取消');
      await Future.delayed(const Duration(seconds: 2));
      _busy = false;
      return;
    }
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      backgroundColor: Colors.black,
      appBar: AppBar(backgroundColor: Colors.black, foregroundColor: Colors.white, title: const Text('扫码绑定')),
      body: Stack(children: [
        MobileScanner(
          controller: _ctl,
          onDetect: _onDetect,
          errorBuilder: (context, error) => Center(
            child: Padding(
              padding: const EdgeInsets.all(24),
              child: Text('打不开相机：${error.errorDetails?.message ?? error.errorCode.name}\n可以改用「粘贴绑定链接」。',
                  style: const TextStyle(color: Colors.white), textAlign: TextAlign.center),
            ),
          ),
        ),
        Center(
          child: Container(
            width: 240,
            height: 240,
            decoration: BoxDecoration(border: Border.all(color: Colors.white70, width: 2), borderRadius: BorderRadius.circular(16)),
          ),
        ),
        Positioned(
          left: 24,
          right: 24,
          bottom: 48,
          child: Column(children: [
            const Text('在电脑上运行 zhichi-host -qr，对准弹出的二维码', style: TextStyle(color: Colors.white), textAlign: TextAlign.center),
            if (_err != null) Padding(padding: const EdgeInsets.only(top: 8), child: Text(_err!, style: const TextStyle(color: Colors.orangeAccent))),
          ]),
        ),
      ]),
    );
  }
}
