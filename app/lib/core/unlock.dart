// 远程解锁：电脑开机密码存在 iPhone 钥匙串里，发送前先过 Face ID。密码经端到端加密的数据通道发给电脑。
import 'package:flutter/foundation.dart';
import 'package:local_auth/local_auth.dart';

import 'store.dart';

/// 取出解锁密码：开了 Face ID 保护时先验证。返回 null 表示没有保存或验证没通过。
Future<String?> obtainUnlockPassword(Store store, String deviceId) async {
  final pw = await store.unlockPassword(deviceId);
  if (pw == null || pw.isEmpty) return null;
  if (kIsWeb || !store.settings.faceIdUnlock) return pw;
  try {
    final auth = LocalAuthentication();
    if (!await auth.isDeviceSupported()) return pw;
    final ok = await auth.authenticate(localizedReason: '验证身份后，把开机密码发给电脑解锁');
    return ok ? pw : null;
  } catch (_) {
    return null;
  }
}
