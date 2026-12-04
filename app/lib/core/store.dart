// 本地存储：普通设置放 SharedPreferences，服务器口令和设备密钥放钥匙串（flutter_secure_storage）。
import 'dart:convert';

import 'package:flutter/foundation.dart';
import 'package:flutter_secure_storage/flutter_secure_storage.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'auth.dart';

class LineMode {
  static const auto = 'auto', relay = 'relay', lan = 'lan';
  static const all = [auto, relay, lan];
  static String label(String m) => switch (m) { relay => '始终中转', lan => '仅局域网', _ => '自动' };
  static String desc(String m) => switch (m) {
        relay => '所有流量经你的 VPS，最稳，多一跳延迟',
        lan => '只在同一局域网内直连，不经过服务器中转',
        _ => '能直连就直连，打不通自动走 VPS 中转',
      };
}

class ControlMode {
  static const trackpad = 'trackpad', touch = 'touch';
  static String label(String m) => m == touch ? '触屏模式' : '触控板模式';
}

class QualityPreset {
  final String id, label;
  final int kbps;
  final int? maxFps;
  const QualityPreset(this.id, this.label, this.kbps, [this.maxFps]);
}

const qualityPresets = <QualityPreset>[
  QualityPreset('saver', '省流', 3000, 30),
  QualityPreset('standard', '标准', 8000),
  QualityPreset('hd', '高清', 15000),
  QualityPreset('ultra', '超清', 30000),
  QualityPreset('custom', '自定义', 0),
];

QualityPreset presetById(String id) => qualityPresets.firstWhere((p) => p.id == id, orElse: () => qualityPresets[2]);

const fpsChoices = [30, 60, 90, 120, 144];

class Settings {
  String server = ''; // wss://域名/ws
  String deviceName = kIsWeb ? '网页调试' : '我的 iPhone';
  String installId = '';
  String defaultMode = LineMode.auto;
  String controlMode = ControlMode.trackpad;
  String quality = 'hd';
  String cellularQuality = 'saver';
  int customKbps = 20000;
  int fps = 60;
  double sensitivity = 1.0;
  double scrollSpeed = 1.0;
  bool invertScroll = false;
  bool showNetBadge = true;
  bool audio = true; // 电脑声音
  bool clipSync = true; // 剪贴板同步
  bool lockOnEnd = false; // 断开后锁定电脑
  bool faceIdUnlock = true; // 远程解锁前先验证 Face ID
  bool rctrlAsWin = false, raltAsEsc = false, cmdAsCtrl = false; // 外接键盘按键替代

  Map<String, dynamic> toJson() => {
        'server': server, 'deviceName': deviceName, 'installId': installId, 'defaultMode': defaultMode,
        'controlMode': controlMode, 'quality': quality, 'cellularQuality': cellularQuality,
        'customKbps': customKbps, 'fps': fps, 'sensitivity': sensitivity, 'scrollSpeed': scrollSpeed,
        'invertScroll': invertScroll, 'showNetBadge': showNetBadge, 'audio': audio, 'clipSync': clipSync,
        'lockOnEnd': lockOnEnd, 'faceIdUnlock': faceIdUnlock, 'rctrlAsWin': rctrlAsWin, 'raltAsEsc': raltAsEsc,
        'cmdAsCtrl': cmdAsCtrl,
      };

  void fromJson(Map<String, dynamic> j) {
    server = j['server'] ?? server;
    deviceName = j['deviceName'] ?? deviceName;
    installId = j['installId'] ?? installId;
    defaultMode = j['defaultMode'] ?? defaultMode;
    controlMode = j['controlMode'] ?? controlMode;
    quality = j['quality'] ?? quality;
    cellularQuality = j['cellularQuality'] ?? cellularQuality;
    customKbps = j['customKbps'] ?? customKbps;
    fps = j['fps'] ?? fps;
    sensitivity = (j['sensitivity'] ?? sensitivity).toDouble();
    scrollSpeed = (j['scrollSpeed'] ?? scrollSpeed).toDouble();
    invertScroll = j['invertScroll'] ?? invertScroll;
    showNetBadge = j['showNetBadge'] ?? showNetBadge;
    audio = j['audio'] ?? audio;
    clipSync = j['clipSync'] ?? clipSync;
    lockOnEnd = j['lockOnEnd'] ?? lockOnEnd;
    faceIdUnlock = j['faceIdUnlock'] ?? faceIdUnlock;
    rctrlAsWin = j['rctrlAsWin'] ?? rctrlAsWin;
    raltAsEsc = j['raltAsEsc'] ?? raltAsEsc;
    cmdAsCtrl = j['cmdAsCtrl'] ?? cmdAsCtrl;
  }
}

class SavedDevice {
  String id, name;
  String mode; // 空 = 跟随默认
  String quality; // 空 = 跟随默认
  int lastUsed;
  SavedDevice({required this.id, required this.name, this.mode = '', this.quality = '', this.lastUsed = 0});

  Map<String, dynamic> toJson() => {'id': id, 'name': name, 'mode': mode, 'quality': quality, 'lastUsed': lastUsed};
  factory SavedDevice.fromJson(Map<String, dynamic> j) => SavedDevice(
      id: j['id'], name: j['name'] ?? '', mode: j['mode'] ?? '', quality: j['quality'] ?? '', lastUsed: j['lastUsed'] ?? 0);
}

class RecentEntry {
  final String id, name;
  final int at, seconds;
  const RecentEntry(this.id, this.name, this.at, this.seconds);
  Map<String, dynamic> toJson() => {'id': id, 'name': name, 'at': at, 'seconds': seconds};
  factory RecentEntry.fromJson(Map<String, dynamic> j) => RecentEntry(j['id'], j['name'] ?? '', j['at'] ?? 0, j['seconds'] ?? 0);
}

class Store extends ChangeNotifier {
  final settings = Settings();
  final devices = <SavedDevice>[];
  final recents = <RecentEntry>[];
  String token = '';
  final _keys = <String, Uint8List>{};

  late SharedPreferences _prefs;
  static const _secure = FlutterSecureStorage(
    iOptions: IOSOptions(accessibility: KeychainAccessibility.first_unlock),
  );

  Future<void> load() async {
    _prefs = await SharedPreferences.getInstance();
    try {
      settings.fromJson(jsonDecode(_prefs.getString('settings') ?? '{}'));
      for (final d in jsonDecode(_prefs.getString('devices') ?? '[]')) {
        devices.add(SavedDevice.fromJson(d));
      }
      for (final r in jsonDecode(_prefs.getString('recents') ?? '[]')) {
        recents.add(RecentEntry.fromJson(r));
      }
    } catch (_) {}
    if (settings.installId.isEmpty) {
      settings.installId = randomHex(12);
      await _saveSettings();
    }
    try {
      token = await _secure.read(key: 'token') ?? '';
      for (final d in devices) {
        final k = await _secure.read(key: 'key.${d.id}');
        if (k != null) _keys[d.id] = base64.decode(k);
      }
    } catch (_) {
      // 钥匙串读不出来（比如重签名换了 Team ID）就当没存过，重新输入即可
    }
  }

  Future<void> _saveSettings() => _prefs.setString('settings', jsonEncode(settings.toJson()));
  Future<void> _saveDevices() => _prefs.setString('devices', jsonEncode(devices.map((d) => d.toJson()).toList()));

  Future<void> saveSettings() async {
    await _saveSettings();
    notifyListeners();
  }

  Future<void> setServer(String server, String tok) async {
    settings.server = server.trim();
    token = tok.trim();
    await _saveSettings();
    await _secure.write(key: 'token', value: token);
    notifyListeners();
  }

  SavedDevice? device(String id) {
    for (final d in devices) {
      if (d.id == id) return d;
    }
    return null;
  }

  Uint8List? keyOf(String id) => _keys[id];

  Future<SavedDevice> upsertDevice(String id, {String? name, Uint8List? key}) async {
    var d = device(id);
    if (d == null) {
      d = SavedDevice(id: id, name: name ?? '');
      devices.add(d);
    } else if (name != null && name.isNotEmpty) {
      d.name = name;
    }
    if (key != null) {
      _keys[id] = key;
      await _secure.write(key: 'key.$id', value: base64.encode(key));
    }
    await _saveDevices();
    notifyListeners();
    return d;
  }

  Future<void> updateDevice(SavedDevice d) async {
    await _saveDevices();
    notifyListeners();
  }

  Future<void> forgetKey(String id) async {
    _keys.remove(id);
    await _secure.delete(key: 'key.$id');
    notifyListeners();
  }

  /// 电脑的开机密码（远程解锁用），只存在钥匙串里，用到时才读。
  Future<String?> unlockPassword(String id) => _secure.read(key: 'unlockpw.$id');

  Future<void> setUnlockPassword(String id, String? pw) async {
    if (pw == null || pw.isEmpty) {
      await _secure.delete(key: 'unlockpw.$id');
    } else {
      await _secure.write(key: 'unlockpw.$id', value: pw);
    }
    notifyListeners();
  }

  Future<bool> hasUnlockPassword(String id) async => (await unlockPassword(id))?.isNotEmpty ?? false;

  Future<void> removeDevice(String id) async {
    await _secure.delete(key: 'unlockpw.$id');
    devices.removeWhere((d) => d.id == id);
    recents.removeWhere((r) => r.id == id);
    await forgetKey(id);
    await _saveDevices();
    await _prefs.setString('recents', jsonEncode(recents.map((r) => r.toJson()).toList()));
    notifyListeners();
  }

  Future<void> addRecent(String id, String name, Duration d) async {
    final now = DateTime.now().millisecondsSinceEpoch;
    recents.insert(0, RecentEntry(id, name, now, d.inSeconds));
    if (recents.length > 8) recents.removeRange(8, recents.length);
    final dev = device(id);
    if (dev != null) dev.lastUsed = now;
    await _prefs.setString('recents', jsonEncode(recents.map((r) => r.toJson()).toList()));
    await _saveDevices();
    notifyListeners();
  }
}
