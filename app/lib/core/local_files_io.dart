import 'dart:io';
import 'dart:typed_data';

import 'package:file_picker/file_picker.dart';
import 'package:path_provider/path_provider.dart';

import 'files.dart';

class LocalFile {
  final String name, path;
  final int size;
  final DateTime modified;
  const LocalFile(this.name, this.path, this.size, this.modified);
}

Future<Directory> _downloadDir() async {
  final d = Directory('${(await getApplicationDocumentsDirectory()).path}/下载');
  if (!await d.exists()) await d.create(recursive: true);
  return d;
}

class _FileSink implements LocalSink {
  _FileSink(this.raf, this.part, this.dir, this.name, this.length);
  final RandomAccessFile raf;
  final String part, dir, name;
  @override
  int length;

  @override
  Future<void> write(Uint8List b) async {
    await raf.writeFrom(b);
    length += b.length;
  }

  @override
  Future<String> finish() async {
    await raf.close();
    var target = '$dir/$name';
    if (await File(target).exists()) {
      final dot = name.lastIndexOf('.');
      final base = dot > 0 ? name.substring(0, dot) : name, ext = dot > 0 ? name.substring(dot) : '';
      for (var i = 1;; i++) {
        target = '$dir/$base ($i)$ext';
        if (!await File(target).exists()) break;
      }
    }
    await File(part).rename(target);
    return target;
  }

  @override
  Future<void> close() async {
    try {
      await raf.close();
    } catch (_) {}
  }
}

/// 打开下载目标。同名同大小的半截文件会续传。
Future<LocalSink> openDownload(String name, int size) async {
  final dir = await _downloadDir();
  final part = '${dir.path}/.$name.$size.zhichi-part';
  final raf = await File(part).open(mode: FileMode.append);
  return _FileSink(raf, part, dir.path, name, await raf.length());
}

class _FileSource implements LocalSource {
  _FileSource(this.name, this.size, this.raf);
  @override
  final String name;
  @override
  final int size;
  final RandomAccessFile raf;

  @override
  Future<Uint8List> read(int off, int n) async {
    await raf.setPosition(off);
    return raf.read(n);
  }

  @override
  Future<void> close() => raf.close();
}

Future<LocalSource> openUpload(PlatformFile f) async {
  final size = await f.length() ?? 0;
  if (f.path != null) return _FileSource(f.name, size, await File(f.path!).open());
  return XFileSource(f.name, size, f.xFile);
}

Future<List<LocalFile>> listDownloads() async {
  final dir = await _downloadDir();
  final out = <LocalFile>[];
  await for (final e in dir.list()) {
    if (e is! File) continue;
    final name = e.uri.pathSegments.last;
    if (name.endsWith('.zhichi-part')) continue; // 没下完的半截文件
    final st = await e.stat();
    out.add(LocalFile(name, e.path, st.size, st.modified));
  }
  out.sort((a, b) => b.modified.compareTo(a.modified));
  return out;
}

Future<void> deleteLocal(LocalFile f) => File(f.path).delete();

