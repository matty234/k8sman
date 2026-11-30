/// Client for the backend's `/api/files/*` (see API.md, "Files").
library;

import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter/foundation.dart';
import 'package:http/http.dart' as http;

import '../../api/client.dart';
import 'tar_writer.dart';

/// Which container's files, on which context; [debugContainer] when the
/// browser goes through an ephemeral debug container.
class FileTarget {
  final String context;
  final String namespace;
  final String pod;
  final String container;
  final String? debugContainer;
  const FileTarget({required this.context, required this.namespace, required this.pod, required this.container, this.debugContainer});

  FileTarget withDebug(String? name) => FileTarget(context: context, namespace: namespace, pod: pod, container: container, debugContainer: name);

  Map<String, String> get query => {
    if (context.isNotEmpty) 'context': context,
    'namespace': namespace,
    'pod': pod,
    'container': container,
    'debug': ?debugContainer,
  };
}

class FileEntry {
  final String name;

  /// file, dir, symlink or other.
  final String type;
  final int size;
  final String mode;
  final int perm;
  final DateTime? modified;
  final String owner;
  final String group;
  final String link;
  final bool linkDir;
  const FileEntry({
    required this.name,
    required this.type,
    this.size = 0,
    this.mode = '',
    this.perm = 0,
    this.modified,
    this.owner = '',
    this.group = '',
    this.link = '',
    this.linkDir = false,
  });

  factory FileEntry.fromJson(Map<String, dynamic> j) {
    final mt = (j['mtime'] as num?)?.toInt() ?? 0;
    return FileEntry(
      name: '${j['name'] ?? ''}',
      type: '${j['type'] ?? 'other'}',
      size: (j['size'] as num?)?.toInt() ?? 0,
      mode: '${j['mode'] ?? ''}',
      perm: (j['perm'] as num?)?.toInt() ?? 0,
      modified: mt > 0 ? DateTime.fromMillisecondsSinceEpoch(mt * 1000) : null,
      owner: '${j['owner'] ?? ''}',
      group: '${j['group'] ?? ''}',
      link: '${j['link'] ?? ''}',
      linkDir: j['linkDir'] == true,
    );
  }

  bool get isDir => type == 'dir';
  bool get isLink => type == 'symlink';

  /// Folders and symlinks to folders: double-click enters them.
  bool get opensAsDir => isDir || (isLink && linkDir);
}

class FileListing {
  final String path;
  final String mode;
  final List<FileEntry> entries;
  final bool truncated;
  final String? warning;
  const FileListing({required this.path, required this.mode, required this.entries, this.truncated = false, this.warning});
}

class FilePreview {
  final int bytes;
  final bool truncated;
  final bool binary;
  final String text;
  const FilePreview({required this.bytes, required this.truncated, required this.binary, this.text = ''});
}

/// An error answer; [debugContainer] names a running debug container the
/// browser could use instead (reason `noShell`).
class FilesError implements Exception {
  final int status;
  final String message;
  final String reason;
  final String? debugContainer;
  const FilesError(this.status, this.message, {this.reason = '', this.debugContainer});

  bool get noShell => reason == 'noShell';

  @override
  String toString() => message;
}

/// An upload or download in progress: bytes so far (of [total], when
/// known), cancellable.
class FileTransfer extends ChangeNotifier {
  final bool upload;
  final String label;
  int bytes = 0;
  int? total;
  bool done = false;
  bool cancelled = false;
  Object? error;

  /// Where a download was saved.
  String? savedTo;
  final Completer<void> _abort = Completer();

  FileTransfer({required this.upload, required this.label, this.total});

  bool get active => !done;

  void cancel() {
    if (done || cancelled) return;
    cancelled = true;
    if (!_abort.isCompleted) _abort.complete();
    notifyListeners();
  }

  void _progress(int n) {
    bytes += n;
    notifyListeners();
  }

  void _finish({Object? error}) {
    done = true;
    this.error = cancelled ? null : error;
    notifyListeners();
  }
}

class FilesApi {
  final ApiClient api;
  final http.Client _http;
  FilesApi(this.api, {http.Client? httpClient}) : _http = httpClient ?? http.Client();

  Uri _uri(String op, FileTarget t, [Map<String, Object> extra = const {}]) =>
      api.base.replace(path: '/api/files/$op', queryParameters: {...t.query, ...extra});

  /// The tab's own context in the context header, so a change is refused if
  /// the app switched cluster since the tab opened.
  Map<String, String> _headers(FileTarget t) => {...api.authHeaders, if (t.context.isNotEmpty) 'X-K8sman-Context': t.context};

  static Never _fail(int status, String body) {
    var msg = body;
    var reason = '';
    String? dbg;
    try {
      final j = jsonDecode(body) as Map;
      msg = '${j['error'] ?? body}';
      reason = '${j['reason'] ?? ''}';
      dbg = j['debugContainer'] as String?;
    } catch (_) {}
    throw FilesError(status, msg.trim().isEmpty ? 'HTTP $status' : msg, reason: reason, debugContainer: dbg);
  }

  Future<Map<String, dynamic>> _json(http.Response res) async {
    if (res.statusCode >= 400) _fail(res.statusCode, res.body);
    return Map<String, dynamic>.from(jsonDecode(res.body) as Map);
  }

  Future<Map<String, dynamic>> _post(String op, FileTarget t, Object body) async =>
      _json(await _http.post(_uri(op, t), headers: {..._headers(t), 'Content-Type': 'application/json'}, body: jsonEncode(body)));

  /// Lists [path] ("" = the container's working directory).
  Future<FileListing> list(FileTarget t, String path) async {
    final j = await _json(await _http.get(_uri('list', t, {if (path.isNotEmpty) 'path': path}), headers: _headers(t)));
    return FileListing(
      path: '${j['path'] ?? path}',
      mode: '${j['mode'] ?? ''}',
      entries: [for (final e in (j['entries'] as List? ?? const [])) FileEntry.fromJson(Map<String, dynamic>.from(e as Map))],
      truncated: j['truncated'] == true,
      warning: j['warning'] as String?,
    );
  }

  Future<FilePreview> preview(FileTarget t, String dir, String name) async {
    final j = await _json(await _http.get(_uri('preview', t, {'dir': dir, 'name': name}), headers: _headers(t)));
    return FilePreview(bytes: (j['bytes'] as num?)?.toInt() ?? 0, truncated: j['truncated'] == true, binary: j['binary'] == true, text: '${j['text'] ?? ''}');
  }

  Future<void> mkdir(FileTarget t, String dir, String name) => _post('mkdir', t, {'dir': dir, 'name': name});

  Future<void> rename(FileTarget t, String dir, String name, String newName) => _post('rename', t, {'dir': dir, 'name': name, 'newName': newName});

  Future<void> delete(FileTarget t, String dir, List<String> names) => _post('delete', t, {'dir': dir, 'names': names});

  /// Finds or adds the debug container to browse through; returns its name.
  Future<({String name, bool reused, String? note})> debugContainer(FileTarget t, String image) async {
    final j = await _post('debug-container', t, {'image': image});
    final note = j['note'];
    return (name: '${j['name']}', reused: j['reused'] == true, note: note is String && note.isNotEmpty ? note : null);
  }

  /// Downloads [names] in [dir] to [savePath]: one file as is ([raw]), else
  /// a tar. Partial files are removed on failure or cancel.
  FileTransfer download(FileTarget t, String dir, List<String> names, {required bool raw, required String savePath, int? total}) {
    final tr = FileTransfer(upload: false, label: names.length == 1 ? names.single : '${names.length} items', total: total);
    () async {
      IOSink? sink;
      final file = File(savePath);
      try {
        final req = http.AbortableRequest('GET', _uri('download', t, {'dir': dir, 'name': names, if (raw) 'format': 'raw'}), abortTrigger: tr._abort.future)
          ..headers.addAll(_headers(t));
        final res = await _http.send(req);
        if (res.statusCode >= 400) _fail(res.statusCode, await res.stream.bytesToString());
        sink = file.openWrite();
        await for (final chunk in res.stream) {
          sink.add(chunk);
          tr._progress(chunk.length);
        }
        await sink.flush();
        await sink.close();
        sink = null;
        tr.savedTo = savePath;
        tr._finish();
      } catch (e) {
        await sink?.close().catchError((Object _) {});
        if (sink != null || tr.cancelled) await file.delete().catchError((Object _) => file);
        tr._finish(error: e is http.RequestAbortedException ? null : e);
      }
    }();
    return tr;
  }

  /// Uploads [sources] into [dir] as one tar stream.
  FileTransfer upload(FileTarget t, String dir, List<TarSource> sources, {required String label}) {
    final total = sources.fold<int>(0, (a, s) => a + s.size);
    final tr = FileTransfer(upload: true, label: label, total: total);
    () async {
      try {
        final req = http.AbortableStreamedRequest('POST', _uri('upload', t, {'path': dir}), abortTrigger: tr._abort.future)
          ..headers.addAll(_headers(t))
          ..headers['Content-Type'] = 'application/x-tar';
        final sending = _http.send(req);
        // Feed the body; stop quietly if the request ends first.
        unawaited(
          req.sink
              .addStream(tarStream(sources, onBytes: tr._progress))
              .then(
                (_) => req.sink.close(),
                onError: (Object e) {
                  // A local read error fails the request (the request may
                  // also have ended already: aborted or answered early).
                  try {
                    req.sink.addError(e);
                    req.sink.close();
                  } catch (_) {}
                },
              ),
        );
        final res = await http.Response.fromStream(await sending);
        await _json(res);
        tr._finish();
      } catch (e) {
        tr._finish(error: e is http.RequestAbortedException ? null : e);
      }
    }();
    return tr;
  }
}
