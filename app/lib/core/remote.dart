// 一次远控连接尝试：信令握手 → 端到端认证 → WebRTC → 首帧。断线重连由上层每次新建一个 RemoteSession。
// 流程与网页版 web/static/app.js 一致，协议见 internal/proto/proto.go。
import 'dart:async';
import 'dart:convert';
import 'dart:typed_data';

import 'package:flutter_webrtc/flutter_webrtc.dart';

import 'auth.dart';
import 'files.dart';
import 'input.dart';
import 'signal.dart';

const connectSteps = ['初始化连接', '建立服务器连接', '同步连接信息', '优化连接路径', '设置远程会话', '正在传输数据', '正在传输画面'];

class NetStats {
  String line = '';
  String kind = ''; // lan / p2p / relay
  String localType = '', remoteType = '';
  double rtt = 0, dcRtt = 0, fps = 0, mbps = 0, loss = 0, jitterMs = 0, decodeMs = 0, hostMbps = 0;
  int width = 0, height = 0;
  String decoder = '';
  double get e2eMs => rtt / 2 + jitterMs + decodeMs + 5; // 单程网络 + 抖动缓冲 + 解码 + 编码约 5 ms
}

class RemoteSession implements FileTransport {
  RemoteSession({
    required this.sig,
    required this.deviceId,
    required this.key,
    required this.mode,
    required this.fps,
    required this.kbps,
    required this.onStep,
    required this.onLive,
    required this.onFail,
    required this.onDrop,
    required this.onStream,
    required this.onCtl,
    required this.onStats,
    this.purpose = '',
    this.onFileText,
    this.onFileBinary,
  });

  final SignalClient sig;
  final String deviceId;
  final Uint8List key;
  String mode;
  final int fps, kbps;

  /// 进度：第 i 步开始（之前的都完成），附已用毫秒。
  final void Function(int step, int ms) onStep;
  final void Function() onLive;

  /// 建立过程中失败；fatal 表示重试也没用（比如密码错误）。
  final void Function(String msg, bool fatal) onFail;

  /// 已经连上之后断了（网络中断、对方结束等）；byPeer 表示是对方主动结束，不必重连。
  final void Function(String msg, bool byPeer) onDrop;
  final void Function(MediaStream stream) onStream;
  final void Function(Map<String, dynamic> m) onCtl;
  final void Function(NetStats s) onStats;

  /// '' = 远程桌面；'file' = 只传文件 / 电源操作，被控端不采集画面。
  final String purpose;
  final void Function(Map<String, dynamic> m)? onFileText;
  final void Function(Uint8List b)? onFileBinary;
  bool get isFile => purpose == 'file';

  int step = -1;
  bool live = false, done = false;
  String sid = '', nonce = '';
  List ice = const [];
  RTCPeerConnection? pc;
  RTCDataChannel? _input, _move, _file;
  final _pending = <RTCIceCandidate>[];
  bool _remoteSet = false;
  StreamSubscription? _sub;
  final _sw = Stopwatch();
  Timer? _timeout, _statsTimer, _pingTimer, _frameProbe, _discTimer;
  int _lastPong = 0;
  Map<String, num>? _prev;
  final stats = NetStats();

  Future<void> start() async {
    _sw.start();
    _advance(0);
    _sub = sig.messages.listen((m) => _onSig(m).catchError((e) => _fail('$e')));
    _timeout = Timer(const Duration(seconds: 25), () {
      if (!live) _fail(step >= 3 ? '连接超时：网络可能打不通，试试「始终中转」' : '连接超时');
    });
    _advance(1);
    if (!await sig.waitOnline(const Duration(seconds: 12))) {
      _fail(sig.error ?? '连不上服务器', fatal: sig.state == SigState.authFailed);
      return;
    }
    if (done) return;
    _advance(2);
    sig.send({'t': 'connect', 'id': deviceId, 'mode': mode});
  }

  void _advance(int i) {
    if (i <= step) return;
    step = i;
    onStep(i, _sw.elapsedMilliseconds);
  }

  Future<void> _onSig(Map<String, dynamic> m) async {
    if (done) return;
    final t = m['t'];
    if (t == '_sigdown') {
      if (!live) _fail('与服务器的连接断开了');
      return;
    }
    if (sid.isEmpty) {
      if (t == 'error') {
        _fail((m['err'] ?? '服务器错误').toString(), fatal: m['err'] == '设备不在线');
      } else if (t == 'session' && m['id'] == deviceId) {
        sid = m['sid'];
        ice = (m['ice'] as List?) ?? const [];
        mode = m['mode'] ?? mode;
      }
      return;
    }
    if (m['sid'] != sid) return;
    switch (t) {
      case 'challenge':
        nonce = m['nonce'] ?? '';
        sig.send({
          't': 'auth', 'sid': sid, 'proof': await sign(key, ['auth', sid, nonce]), 'fps': fps, 'kbps': kbps,
          if (isFile) 'purpose': 'file',
        });
      case 'offer':
        final sdp = (m['sdp'] ?? '') as String;
        final fp = fingerprint(sdp);
        final want = await sign(key, ['offer', sid, nonce, fp]);
        if (fp.isEmpty || !safeEquals(want, (m['mac'] ?? '') as String)) {
          _fail('被控端身份校验失败：设备密码不一致，或服务器被篡改', fatal: true);
          return;
        }
        _advance(3);
        await _setupPc(sdp);
      case 'cand':
        final c = m['cand'];
        if (c is! Map) return;
        final cand = RTCIceCandidate(c['candidate'], c['sdpMid'], c['sdpMLineIndex']);
        if (_remoteSet) {
          await pc?.addCandidate(cand).catchError((_) {});
        } else {
          _pending.add(cand);
        }
      case 'deny':
        final err = (m['err'] ?? '被控端拒绝了连接').toString();
        _fail(err, fatal: err.contains('密码'));
      case 'bye':
        final err = (m['err'] ?? '').toString();
        if (live) {
          if (err == '对端信令断开') return; // 只是对方和服务器断了，媒体通道还在
          _dropOnce(err.isEmpty ? '对方结束了会话' : '对方结束了会话：$err', byPeer: err != '超时');
        } else {
          _fail(err.isEmpty ? '会话已结束' : err);
        }
      case 'error':
        _fail((m['err'] ?? '服务器错误').toString());
    }
  }

  Future<void> _setupPc(String offerSdp) async {
    final servers = mode == 'lan'
        ? <Map<String, dynamic>>[]
        : [
            for (final s in ice)
              {
                'urls': s['urls'],
                if (s['username'] != null) 'username': s['username'],
                if (s['credential'] != null) 'credential': s['credential'],
              }
          ];
    final p = await createPeerConnection({
      'iceServers': servers,
      'iceTransportPolicy': mode == 'relay' ? 'relay' : 'all',
      'bundlePolicy': 'max-bundle',
      'sdpSemantics': 'unified-plan',
    });
    if (done) {
      await p.close();
      return;
    }
    pc = p;
    p.onTrack = (e) {
      if (e.track.kind != 'video') return;
      if (e.streams.isNotEmpty) onStream(e.streams.first);
    };
    p.onDataChannel = (ch) {
      if (ch.label == 'input') {
        _input = ch;
        ch.onDataChannelState = (s) {
          if (s == RTCDataChannelState.RTCDataChannelOpen) {
            _onInputOpen();
            if (isFile) _goLive();
          }
          if (s == RTCDataChannelState.RTCDataChannelClosed && live) _dropOnce('数据通道断开');
        };
        ch.onMessage = (msg) {
          if (msg.isBinary) return;
          try {
            final m = jsonDecode(msg.text) as Map<String, dynamic>;
            if (m['t'] == 'bye') {
              final why = (m['msg'] ?? '').toString();
              _dropOnce(why.isEmpty ? '对方结束了会话' : why, byPeer: true);
              return;
            }
            if (m['t'] == 'pong') {
              _lastPong = _sw.elapsedMilliseconds;
              final ts = m['ts'];
              if (ts is num) stats.dcRtt = _sw.elapsedMilliseconds - ts.toDouble();
            }
            onCtl(m);
          } catch (_) {}
        };
        if (ch.state == RTCDataChannelState.RTCDataChannelOpen) {
          _onInputOpen();
          if (isFile) _goLive();
        }
      } else if (ch.label == 'move') {
        _move = ch;
      } else if (ch.label == 'file') {
        _file = ch;
        ch.onMessage = (msg) {
          if (msg.isBinary) {
            onFileBinary?.call(msg.binary);
            return;
          }
          try {
            onFileText?.call(jsonDecode(msg.text) as Map<String, dynamic>);
          } catch (_) {}
        };
        ch.onDataChannelState = (s) {
          if (s == RTCDataChannelState.RTCDataChannelOpen && isFile) _goLive();
        };
        if (ch.state == RTCDataChannelState.RTCDataChannelOpen && isFile) _goLive();
      }
    };
    p.onIceCandidate = (c) {
      final s = c.candidate;
      if (s == null || s.isEmpty) return;
      sig.send({'t': 'cand', 'sid': sid, 'cand': {'candidate': s, 'sdpMid': c.sdpMid, 'sdpMLineIndex': c.sdpMLineIndex}});
    };
    p.onConnectionState = (st) {
      switch (st) {
        case RTCPeerConnectionState.RTCPeerConnectionStateConnecting:
          _advance(4);
        case RTCPeerConnectionState.RTCPeerConnectionStateConnected:
          _advance(5);
          _discTimer?.cancel();
          if (!isFile) _probeFirstFrame();
        case RTCPeerConnectionState.RTCPeerConnectionStateDisconnected:
          // ICE 断了可能几秒内自己恢复；4 秒还没回来就重连
          _discTimer?.cancel();
          if (live) _discTimer = Timer(const Duration(seconds: 4), () => _dropOnce('网络中断'));
        case RTCPeerConnectionState.RTCPeerConnectionStateFailed:
          if (live) {
            _dropOnce('连接中断');
          } else {
            _fail(mode == 'lan' ? '局域网内找不到这台电脑' : '网络打不通：检查 VPS 的 3478 和中转端口是否放行，或换「始终中转」');
          }
        case RTCPeerConnectionState.RTCPeerConnectionStateClosed:
          if (live) _dropOnce('连接已关闭');
        default:
      }
    };
    await p.setRemoteDescription(RTCSessionDescription(offerSdp, 'offer'));
    _remoteSet = true;
    for (final c in _pending) {
      await p.addCandidate(c).catchError((_) {});
    }
    _pending.clear();
    final answer = await p.createAnswer({});
    await p.setLocalDescription(answer);
    final sdp = (await p.getLocalDescription())?.sdp ?? answer.sdp ?? '';
    sig.send({'t': 'answer', 'sid': sid, 'sdp': sdp, 'mac': await sign(key, ['answer', sid, nonce, fingerprint(sdp)])});
  }

  void _onInputOpen() {
    _advance(6);
    if (!isFile) _probeFirstFrame();
  }

  /// 轮询解码帧数判断首帧（各平台 renderer 的首帧回调不一致，统计最可靠）。
  void _probeFirstFrame() {
    if (_frameProbe != null || live || done) return;
    _frameProbe = Timer.periodic(const Duration(milliseconds: 200), (_) async {
      final p = pc;
      if (p == null || live || done) return;
      try {
        for (final r in await p.getStats()) {
          if (r.type == 'inbound-rtp' && r.values['kind'] == 'video' && ((r.values['framesDecoded'] ?? 0) as num) > 0) {
            _goLive();
            return;
          }
        }
      } catch (_) {}
    });
  }

  void _goLive() {
    if (live || done) return;
    if (isFile && (_input?.state != RTCDataChannelState.RTCDataChannelOpen || _file?.state != RTCDataChannelState.RTCDataChannelOpen)) return;
    _advance(6);
    _advance(7);
    live = true;
    _frameProbe?.cancel();
    _timeout?.cancel();
    _lastPong = _sw.elapsedMilliseconds;
    onLive();
    _statsTimer = Timer.periodic(const Duration(seconds: 1), (_) => _pollStats());
    _pingTimer = Timer.periodic(const Duration(seconds: 2), (_) {
      ctl({'t': 'ping', 'ts': _sw.elapsedMilliseconds});
      // 数据通道 7 秒没回应：比等 ICE 判定失败（约 30 秒）快得多，切网络时靠它及时重连
      if (_sw.elapsedMilliseconds - _lastPong > 7000) _dropOnce('网络中断');
    });
  }

  void ctl(Map<String, dynamic> m) {
    final ch = _input;
    if (ch != null && ch.state == RTCDataChannelState.RTCDataChannelOpen) ch.send(RTCDataChannelMessage(jsonEncode(m)));
  }

  void sendInput(Uint8List b) {
    final ch = _input;
    if (ch != null && ch.state == RTCDataChannelState.RTCDataChannelOpen) ch.send(RTCDataChannelMessage.fromBinary(b));
  }

  @override
  bool get fileReady => _file?.state == RTCDataChannelState.RTCDataChannelOpen;

  /// 文件通道当前积压的字节数，上传时据此限速。
  @override
  Future<int> fileBuffered() async {
    final ch = _file;
    if (ch == null) return 0;
    try {
      return await ch.getBufferedAmount();
    } catch (_) {
      return ch.bufferedAmount ?? 0;
    }
  }

  @override
  void fileSend(Map<String, dynamic> m) {
    final ch = _file;
    if (ch != null && ch.state == RTCDataChannelState.RTCDataChannelOpen) ch.send(RTCDataChannelMessage(jsonEncode(m)));
  }

  @override
  Future<void> fileSendBinary(Uint8List b) async {
    final ch = _file;
    if (ch != null && ch.state == RTCDataChannelState.RTCDataChannelOpen) await ch.send(RTCDataChannelMessage.fromBinary(b));
  }

  /// 鼠标移动走不重传的通道，丢一个无所谓，不会堵住后面的点击。
  void sendMove(Uint8List b) {
    final ch = _move ?? _input;
    if (ch != null && ch.state == RTCDataChannelState.RTCDataChannelOpen) ch.send(RTCDataChannelMessage.fromBinary(b));
  }

  Future<void> _pollStats() async {
    final p = pc;
    if (p == null || done) return;
    final List<StatsReport> reps;
    try {
      reps = await p.getStats();
    } catch (_) {
      return;
    }
    final byId = {for (final r in reps) r.id: r};
    StatsReport? inb, pair;
    for (final r in reps) {
      if (r.type == 'inbound-rtp' && r.values['kind'] == 'video') inb = r;
      if (r.type == 'transport' && r.values['selectedCandidatePairId'] != null) pair = byId[r.values['selectedCandidatePairId']];
    }
    pair ??= reps.where((r) => r.type == 'candidate-pair' && r.values['nominated'] == true && r.values['state'] == 'succeeded').firstOrNull;
    final local = pair == null ? null : byId[pair.values['localCandidateId']];
    final remote = pair == null ? null : byId[pair.values['remoteCandidateId']];

    num v(StatsReport? r, String k) => (r?.values[k] as num?) ?? 0;
    final now = _sw.elapsedMilliseconds;
    final cur = <String, num>{
      't': now, 'bytes': v(inb, 'bytesReceived'), 'frames': v(inb, 'framesDecoded'),
      'jbd': v(inb, 'jitterBufferDelay'), 'jbn': v(inb, 'jitterBufferEmittedCount'),
      'dec': v(inb, 'totalDecodeTime'), 'lost': v(inb, 'packetsLost'), 'recv': v(inb, 'packetsReceived'),
    };
    final prev = _prev;
    _prev = cur;
    if (prev == null) return;
    final dt = (now - prev['t']!) / 1000;
    if (dt <= 0) return;
    final s = stats;
    s.mbps = (cur['bytes']! - prev['bytes']!) * 8 / dt / 1e6;
    s.fps = (cur['frames']! - prev['frames']!) / dt;
    final dn = cur['jbn']! - prev['jbn']!;
    s.jitterMs = dn > 0 ? (cur['jbd']! - prev['jbd']!) / dn * 1000 : 0;
    final df = cur['frames']! - prev['frames']!;
    s.decodeMs = df > 0 ? (cur['dec']! - prev['dec']!) / df * 1000 : 0;
    final rtt = pair?.values['currentRoundTripTime'];
    s.rtt = rtt is num ? rtt * 1000 : s.dcRtt;
    final lost = cur['lost']! - prev['lost']!, got = cur['recv']! - prev['recv']!;
    s.loss = lost + got > 0 ? lost / (lost + got) * 100 : 0;
    s.width = v(inb, 'frameWidth').toInt();
    s.height = v(inb, 'frameHeight').toInt();
    s.decoder = (inb?.values['decoderImplementation'] ?? '').toString();
    s.localType = (local?.values['candidateType'] ?? '').toString();
    s.remoteType = (remote?.values['candidateType'] ?? '').toString();
    final relayProto = local?.values['relayProtocol'];
    // 经 TURN 的本端候选有时被标成 prflx，但会带 relayProtocol
    if (s.localType == 'relay' || s.remoteType == 'relay' || relayProto != null) {
      s.kind = 'relay';
      s.line = relayProto != null ? 'VPS 中转·${relayProto.toString().toUpperCase()}' : 'VPS 中转';
    } else if (s.localType == 'host' && s.remoteType == 'host') {
      s.kind = 'lan';
      s.line = '局域网直连';
    } else {
      s.kind = 'p2p';
      s.line = 'P2P 直连';
    }
    onStats(s);
  }

  void _fail(String msg, {bool fatal = false}) {
    if (done) return;
    if (live) {
      _dropOnce(msg);
      return;
    }
    _close(bye: false);
    onFail(msg, fatal);
  }

  void _dropOnce(String msg, {bool byPeer = false}) {
    if (done) return;
    _close(bye: false);
    onDrop(msg, byPeer);
  }

  /// 主动结束：通知被控端松开所有按键、关会话。
  void close() => _close(bye: true);

  void _close({required bool bye}) {
    if (done) return;
    done = true;
    for (final t in [_timeout, _statsTimer, _pingTimer, _frameProbe, _discTimer]) {
      t?.cancel();
    }
    _sub?.cancel();
    if (bye) {
      sendInput(Pkt.releaseAll());
      ctl({'t': 'bye'});
    }
    if (sid.isNotEmpty) sig.send({'t': 'bye', 'sid': sid});
    final p = pc;
    pc = null;
    if (p != null) {
      Future.delayed(const Duration(milliseconds: 150), () async {
        try {
          await p.close();
          await p.dispose();
        } catch (_) {}
      });
    }
  }
}
