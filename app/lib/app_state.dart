// 全局状态：本地存储、信令连接、签名到期时间。
import 'package:connectivity_plus/connectivity_plus.dart';
import 'package:flutter/widgets.dart';

import 'core/file_hub.dart';
import 'core/provision.dart';
import 'core/signal.dart';
import 'core/store.dart';

class AppState with WidgetsBindingObserver {
  final store = Store();
  late final sig = SignalClient(store);
  late final files = FileHub(store, sig);
  DateTime? signExpiry;

  Future<void> init() async {
    await store.load();
    signExpiry = await readProvisionExpiry();
    WidgetsBinding.instance.addObserver(this);
    Connectivity().onConnectivityChanged.listen((_) => sig.poke());
    if (sig.configured) sig.start();
  }

  /// 签名剩余天数；拿不到（网页版、未签名）时为 null。
  int? get signDaysLeft {
    final e = signExpiry;
    if (e == null) return null;
    return e.difference(DateTime.now()).inHours ~/ 24;
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    if (state == AppLifecycleState.resumed) sig.poke();
  }
}

final app = AppState();
