// 端到端认证，与 Go 端 internal/proto/auth.go 完全一致：
//   key  = PBKDF2-SHA256(设备密码, "zhichi/v1/" + 设备 ID, 100000 次, 32 字节)
//   sign = HMAC-SHA256(key, 各部分用 "|" 连接)，无填充 base64url
// 服务器只转发，拿不到设备密码；双方用这把密钥给 DTLS 指纹签名，服务器无法中间人。
import 'dart:convert';
import 'dart:math';
import 'dart:typed_data';

import 'package:cryptography/cryptography.dart';

const kdfIterations = 100000;

Future<Uint8List> deriveKey(String deviceId, String password) async {
  final pbkdf2 = Pbkdf2(macAlgorithm: Hmac.sha256(), iterations: kdfIterations, bits: 256);
  final k = await pbkdf2.deriveKey(
    secretKey: SecretKey(utf8.encode(password)),
    nonce: utf8.encode('zhichi/v1/$deviceId'),
  );
  return Uint8List.fromList(await k.extractBytes());
}

Future<String> sign(List<int> key, List<String> parts) async {
  final mac = await Hmac.sha256().calculateMac(utf8.encode(parts.join('|')), secretKey: SecretKey(key));
  return b64url(mac.bytes);
}

/// 取 SDP 里第一条 a=fingerprint 的值，空白归一、统一大写。
String fingerprint(String sdp) {
  for (final raw in sdp.split('\n')) {
    final line = raw.trim();
    if (line.startsWith('a=fingerprint:')) {
      return line.substring(14).trim().split(RegExp(r'\s+')).join(' ').toUpperCase();
    }
  }
  return '';
}

String b64url(List<int> bytes) => base64Url.encode(bytes).replaceAll('=', '');

Uint8List unb64url(String s) => base64Url.decode(base64Url.normalize(s));

/// 常数时间比较，避免按字节提前返回泄露信息。
bool safeEquals(String a, String b) {
  if (a.length != b.length) return false;
  var d = 0;
  for (var i = 0; i < a.length; i++) {
    d |= a.codeUnitAt(i) ^ b.codeUnitAt(i);
  }
  return d == 0;
}

String randomHex(int bytes) {
  final r = Random.secure();
  return List.generate(bytes, (_) => r.nextInt(256).toRadixString(16).padLeft(2, '0')).join();
}

/// 扫码绑定链接：zhichi://bind?v=1&s=服务器&t=口令&i=设备ID&n=名字&k=密钥（与 Go 端 proto/bind.go 一致）。
class BindInfo {
  final String server, token, id, name;
  final Uint8List key;
  const BindInfo({required this.server, required this.token, required this.id, required this.name, required this.key});

  static const prefix = 'zhichi://bind?';

  static BindInfo parse(String s) {
    if (!s.startsWith(prefix)) throw const FormatException('不是咫尺远程的绑定码');
    final q = Uri.splitQueryString(s.substring(prefix.length));
    Uint8List key;
    try {
      key = unb64url(q['k'] ?? '');
    } catch (_) {
      throw const FormatException('绑定码里的密钥无效');
    }
    if (key.length != 32) throw const FormatException('绑定码里的密钥无效');
    final server = q['s'] ?? '', id = q['i'] ?? '';
    if (server.isEmpty || id.isEmpty) throw const FormatException('绑定码不完整');
    return BindInfo(server: server, token: q['t'] ?? '', id: id, name: q['n'] ?? '', key: key);
  }
}
