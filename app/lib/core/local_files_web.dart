import 'dart:typed_data';

import 'package:file_picker/file_picker.dart';

import 'files.dart';

// 网页调试版：下载的文件只放在内存里。

class LocalFile {
  final String name, path;
  final int size;
  final DateTime modified;
  const LocalFile(this.name, this.path, this.size, this.modified);
}

final _store = <String, (Uint8List, DateTime)>{};
final _parts = <String, BytesBuilder>{};

class _MemSink implements LocalSink {
  _MemSink(this.key, this.name);
  final String key, name;
  @override
  int get length => _parts[key]!.length;
  @override
  Future<void> write(Uint8List b) async => _parts[key]!.add(b);
  @override
  Future<String> finish() async {
    var n = name;
    for (var i = 1; _store.containsKey(n); i++) {
      n = '$i-$name';
    }
    _store[n] = (_parts.remove(key)!.takeBytes(), DateTime.now());
    return '内存/$n';
  }

  @override
  Future<void> close() async {}
}

Future<LocalSink> openDownload(String name, int size) async {
  final key = '$name.$size';
  _parts.putIfAbsent(key, BytesBuilder.new);
  return _MemSink(key, name);
}

Future<LocalSource> openUpload(PlatformFile f) async => XFileSource(f.name, await f.length() ?? 0, f.xFile);

Future<List<LocalFile>> listDownloads() async => [
      for (final e in _store.entries) LocalFile(e.key, '内存/${e.key}', e.value.$1.length, e.value.$2),
    ]..sort((a, b) => b.modified.compareTo(a.modified));

Future<void> deleteLocal(LocalFile f) async => _store.remove(f.name);

