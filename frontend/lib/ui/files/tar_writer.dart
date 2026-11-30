/// A small streaming tar writer (ustar, with PAX records for long names
/// and big files) for uploads: the backend re-checks and re-writes every
/// entry, so this only needs to be well-formed.
library;

import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

/// One local file or folder to upload, with its name in the archive.
class TarSource {
  final String path;
  final String name;
  final bool dir;
  final int size;
  final int mode;
  final DateTime modified;
  const TarSource({required this.path, required this.name, required this.dir, required this.size, required this.mode, required this.modified});
}

/// The files and folders under [paths] (folders recursively), named relative
/// to each path's parent. Symlinks are skipped (counted in `skipped`).
Future<({List<TarSource> sources, int skipped})> collectTarSources(List<String> paths) async {
  final out = <TarSource>[];
  var skipped = 0;
  Future<void> add(String path, String name) async {
    final type = await FileSystemEntity.type(path, followLinks: false);
    if (type == FileSystemEntityType.link || type == FileSystemEntityType.notFound) {
      skipped++;
      return;
    }
    final st = await FileStat.stat(path);
    if (type == FileSystemEntityType.directory) {
      out.add(TarSource(path: path, name: name, dir: true, size: 0, mode: st.mode & 0x1ff, modified: st.modified));
      final children = await Directory(path).list(followLinks: false).toList();
      children.sort((a, b) => a.path.compareTo(b.path));
      for (final c in children) {
        await add(c.path, '$name/${_base(c.path)}');
      }
    } else if (type == FileSystemEntityType.file) {
      out.add(TarSource(path: path, name: name, dir: false, size: st.size, mode: st.mode & 0x1ff, modified: st.modified));
    } else {
      skipped++; // sockets, pipes
    }
  }

  for (final p in paths) {
    await add(p, _base(p));
  }
  return (sources: out, skipped: skipped);
}

String _base(String p) {
  final parts = p.split(RegExp(r'[/\\]')).where((s) => s.isNotEmpty);
  return parts.isEmpty ? p : parts.last;
}

/// The archive for [sources]; [onBytes] is called with each chunk of file
/// content sent (for progress).
Stream<List<int>> tarStream(List<TarSource> sources, {void Function(int n)? onBytes}) async* {
  for (final s in sources) {
    final name = s.dir ? '${s.name}/' : s.name;
    final pax = <String, String>{
      if (utf8.encode(name).length > 100 || name.codeUnits.any((c) => c > 127)) 'path': name,
      if (s.size >= 0x1FFFFFFFF) 'size': '${s.size}',
    };
    if (pax.isNotEmpty) {
      final body = utf8.encode(pax.entries.map((e) => _paxRecord(e.key, e.value)).join());
      yield _header('PaxHeaders/entry', size: body.length, mode: 0x1a4, mtime: s.modified, type: 'x');
      yield body;
      yield _pad(body.length);
    }
    yield _header(name, size: s.dir ? 0 : s.size, mode: s.mode, mtime: s.modified, type: s.dir ? '5' : '0');
    if (s.dir) continue;
    var sent = 0;
    await for (final chunk in File(s.path).openRead()) {
      // A file that grew since it was measured is cut to its header size.
      final take = chunk.length > s.size - sent ? s.size - sent : chunk.length;
      if (take <= 0) break;
      final part = take == chunk.length ? chunk : chunk.sublist(0, take);
      sent += take;
      onBytes?.call(take);
      yield part;
    }
    if (sent < s.size) {
      throw FileSystemException('file shrank while uploading', s.path);
    }
    yield _pad(s.size);
  }
  yield Uint8List(1024); // two zero blocks end the archive
}

String _paxRecord(String k, String v) {
  // "<len> key=value\n", where len counts itself.
  final rest = ' $k=$v\n';
  final restLen = utf8.encode(rest).length;
  var len = restLen + 1;
  while ('$len'.length + restLen != len) {
    len = '$len'.length + restLen;
  }
  return '$len$rest';
}

Uint8List _pad(int size) => Uint8List((512 - size % 512) % 512);

Uint8List _header(String name, {required int size, required int mode, required DateTime mtime, required String type}) {
  final h = Uint8List(512);
  void put(int off, int len, List<int> bytes) {
    for (var i = 0; i < len && i < bytes.length; i++) {
      h[off + i] = bytes[i];
    }
  }

  List<int> octal(int v, int len) => ascii.encode('${v.toRadixString(8).padLeft(len - 1, '0')}\x00');
  // Names that need PAX get an ASCII stand-in here.
  final n = utf8.encode(name);
  put(0, 100, n.length <= 100 && !n.any((b) => b > 127) ? n : ascii.encode(name.replaceAll(RegExp(r'[^\x20-\x7e]'), '_')).take(100).toList());
  put(100, 8, octal(mode & 0x1ff, 8));
  put(108, 8, octal(0, 8));
  put(116, 8, octal(0, 8));
  put(124, 12, octal(size >= 0x1FFFFFFFF ? 0 : size, 12));
  put(136, 12, octal(mtime.millisecondsSinceEpoch ~/ 1000, 12));
  put(148, 8, List.filled(8, 0x20));
  h[156] = type.codeUnitAt(0);
  put(257, 6, ascii.encode('ustar\x00'));
  put(263, 2, ascii.encode('00'));
  var sum = 0;
  for (final b in h) {
    sum += b;
  }
  put(148, 8, ascii.encode('${sum.toRadixString(8).padLeft(6, '0')}\x00 '));
  return h;
}
