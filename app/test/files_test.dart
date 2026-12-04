import 'dart:async';
import 'dart:typed_data';

import 'package:flutter_test/flutter_test.dart';
import 'package:zhichi/core/files.dart';

/// 内存里的假被控端，按 internal/host/files.go 的协议应答。
class FakeHost implements FileTransport {
  FakeHost(this.client, this.files);
  final FileClient client;
  final Map<String, Uint8List> files; // 路径 → 内容
  final uploads = <int, BytesBuilder>{};
  final partial = <String, Uint8List>{}; // 上次没传完的
  int sentChunks = 0;

  @override
  bool get fileReady => true;
  @override
  Future<int> fileBuffered() async => 0;

  void _reply(Map<String, dynamic> m) => scheduleMicrotask(() => client.onText(m));

  @override
  void fileSend(Map<String, dynamic> m) {
    final id = m['id'] as int;
    switch (m['t']) {
      case 'ls':
        if (m['path'] == 'C:\\missing') {
          _reply({'t': 'err', 'id': id, 'msg': '文件或文件夹不存在'});
          return;
        }
        _reply({
          't': 'ls', 'id': id, 'path': m['path'], 'parent': '',
          'items': [
            {'n': 'docs', 'p': 'C:\\docs', 'd': true},
            {'n': 'a.bin', 'p': 'C:\\a.bin', 's': files['C:\\a.bin']!.length, 'm': 1700000000},
          ],
        });
      case 'get':
        final data = files[m['path']]!;
        final off = m['off'] as int;
        _reply({'t': 'get', 'id': id, 'name': 'a.bin', 'size': data.length, 'off': off});
        scheduleMicrotask(() {
          for (var p = off; p < data.length; p += 1000) {
            final end = p + 1000 < data.length ? p + 1000 : data.length;
            final b = BytesBuilder()
              ..add((ByteData(4)..setUint32(0, id, Endian.little)).buffer.asUint8List())
              ..add(data.sublist(p, end));
            client.onBinary(b.takeBytes());
          }
          client.onText({'t': 'get-end', 'id': id});
        });
      case 'put':
        final have = partial['${m['name']}.${m['size']}'] ?? Uint8List(0);
        uploads[id] = BytesBuilder()..add(have);
        _reply({'t': 'put', 'id': id, 'off': have.length});
      case 'put-end':
        files['C:\\up\\${m['id']}'] = uploads.remove(id)!.takeBytes();
        _reply({'t': 'put-done', 'id': id, 'path': 'C:\\up\\$id'});
    }
  }

  @override
  Future<void> fileSendBinary(Uint8List b) async {
    final id = ByteData.sublistView(b, 0, 4).getUint32(0, Endian.little);
    uploads[id]!.add(Uint8List.sublistView(b, 4));
    sentChunks++;
  }
}

class MemSink implements LocalSink {
  final b = BytesBuilder();
  @override
  int get length => b.length;
  @override
  Future<void> write(Uint8List d) async => b.add(d);
  @override
  Future<String> finish() async => 'mem';
  @override
  Future<void> close() async {}
}

class MemSource implements LocalSource {
  MemSource(this.data);
  final Uint8List data;
  @override
  String get name => 'u.bin';
  @override
  int get size => data.length;
  @override
  Future<Uint8List> read(int off, int n) async => Uint8List.sublistView(data, off, off + n);
  @override
  Future<void> close() async {}
}

Uint8List blob(int n) => Uint8List.fromList(List.generate(n, (i) => (i * 31 + 7) & 0xff));

void main() {
  late FileClient c;
  late FakeHost host;
  setUp(() {
    c = FileClient();
    host = FakeHost(c, {'C:\\a.bin': blob(12345)});
    c.rs = host;
  });

  test('列目录', () async {
    final l = await c.ls('C:\\');
    expect(l.items.map((e) => e.name), ['docs', 'a.bin']);
    expect(l.items.first.dir, isTrue);
    expect(l.items.last.size, 12345);
    await expectLater(c.ls('C:\\missing'), throwsA(isA<FileError>()));
  });

  test('下载并从断点续传', () async {
    final sink = MemSink()..b.add(blob(12345).sublist(0, 5000)); // 之前下了一半
    final seen = <int>[];
    await c.download('C:\\a.bin', sink, progress: (got, size) => seen.add(got));
    expect(sink.b.toBytes(), blob(12345));
    expect(seen.first, 5000); // 从断点开始报进度
    expect(seen.last, 12345);
  });

  test('上传并从断点续传', () async {
    final data = blob(100000);
    host.partial['u.bin.100000'] = Uint8List.sublistView(data, 0, 70000); // 电脑上已经有 70000 字节
    final path = await c.upload(MemSource(data));
    expect(host.files[path], data);
    expect(host.sentChunks, 1); // 只补传剩下的 30000 字节（一个 32 KB 块）
  });
}
