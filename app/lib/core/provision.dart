// 免费 Apple ID 签名 7 天过期。App 包里的 embedded.mobileprovision 是签名时写进去的，读它的 ExpirationDate 提前提醒续签。
export 'provision_stub.dart' if (dart.library.io) 'provision_io.dart';
