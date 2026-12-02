import 'dart:convert';
import 'dart:io';

/// 描述文件是 CMS 签名包着的 XML plist，直接在字节里找 ExpirationDate 即可，不用解析签名。
Future<DateTime?> readProvisionExpiry() async {
  if (!Platform.isIOS) return null;
  try {
    final dir = File(Platform.resolvedExecutable).parent;
    final f = File('${dir.path}/embedded.mobileprovision');
    if (!await f.exists()) return null;
    final text = latin1.decode(await f.readAsBytes(), allowInvalid: true);
    final m = RegExp(r'<key>ExpirationDate</key>\s*<date>([^<]+)</date>').firstMatch(text);
    return m == null ? null : DateTime.tryParse(m.group(1)!);
  } catch (_) {
    return null;
  }
}
