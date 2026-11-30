import 'package:flutter/foundation.dart';

import '../../state/dock_tab.dart';
import 'files_api.dart';
import 'tar_writer.dart';

enum FileSort { name, size, modified, mode }

/// Joins a directory and a name.
String joinPath(String dir, String name) => dir == '/' ? '/$name' : '$dir/$name';

/// The parent of an absolute path ("/" for "/").
String parentPath(String p) {
  final i = p.lastIndexOf('/');
  return i <= 0 ? '/' : p.substring(0, i);
}

/// Cleans a typed path: absolute, no empty or "." parts, ".." applied.
String normalizePath(String p) {
  final out = <String>[];
  for (final c in p.split('/')) {
    if (c.isEmpty || c == '.') continue;
    if (c == '..') {
      if (out.isNotEmpty) out.removeLast();
    } else {
      out.add(c);
    }
  }
  return '/${out.join('/')}';
}

/// A file browser for one container, in a dock tab. Owns the listing,
/// navigation history, selection, preview and transfers, so it keeps its
/// place while hidden.
class FilesTab extends DockTab {
  final FilesApi api;
  FileTarget target;

  FilesTab({required this.api, required this.target}) {
    load('');
  }

  @override
  String get id => filesTabId(target.context, target.namespace, target.pod, target.container);
  @override
  String get label => '${target.pod}/${target.container}';
  @override
  String get namespace => target.namespace;
  @override
  String get pod => target.pod;
  String get container => target.container;
  String get kubeContext => target.context;
  String? get debugContainer => target.debugContainer;

  @override
  bool get confirmClose => transfers.any((t) => t.active);

  /// The directory shown ("" before the first listing lands).
  String path = '';
  final List<String> _back = [];
  final List<String> _forward = [];
  bool get canBack => _back.isNotEmpty;
  bool get canForward => _forward.isNotEmpty;
  bool get canUp => path.isNotEmpty && path != '/';

  List<FileEntry> entries = const [];
  bool loading = false;
  bool truncated = false;
  String? warning;
  FilesError? error;

  /// Listing mode the backend used (find, stat, ls).
  String mode = '';

  String filter = '';
  FileSort sort = FileSort.name;
  bool ascending = true;
  final Set<String> selected = {};

  /// The file whose preview shows, and its preview.
  FileEntry? previewEntry;
  FilePreview? preview;
  Object? previewError;
  bool previewLoading = false;

  final List<FileTransfer> transfers = [];

  bool _disposed = false;
  int _seq = 0;

  /// Entries after the filter, folders first, in the chosen order.
  List<FileEntry> get visible {
    final f = filter.toLowerCase();
    final list = [
      for (final e in entries)
        if (f.isEmpty || e.name.toLowerCase().contains(f)) e,
    ];
    int by(FileEntry a, FileEntry b) => switch (sort) {
      FileSort.name => a.name.toLowerCase().compareTo(b.name.toLowerCase()),
      FileSort.size => a.size.compareTo(b.size),
      FileSort.modified => (a.modified?.millisecondsSinceEpoch ?? 0).compareTo(b.modified?.millisecondsSinceEpoch ?? 0),
      FileSort.mode => a.mode.compareTo(b.mode),
    };
    list.sort((a, b) {
      if (a.opensAsDir != b.opensAsDir) return a.opensAsDir ? -1 : 1;
      final c = by(a, b);
      return ascending ? c : -c;
    });
    return list;
  }

  void setSort(FileSort s) {
    if (sort == s) {
      ascending = !ascending;
    } else {
      sort = s;
      ascending = true;
    }
    notifyListeners();
  }

  void setFilter(String v) {
    filter = v;
    notifyListeners();
  }

  /// Lists [p] ("" = working directory). Keeps the old listing on screen
  /// until the new one lands.
  Future<void> load(String p, {bool keepSelection = false}) async {
    final seq = ++_seq;
    loading = true;
    notifyListeners();
    try {
      final l = await api.list(target, p);
      if (_disposed || seq != _seq) return;
      final changedDir = l.path != path;
      path = l.path;
      entries = l.entries;
      truncated = l.truncated;
      warning = l.warning;
      mode = l.mode;
      error = null;
      if (changedDir || !keepSelection) {
        selected.clear();
        _clearPreview();
      } else {
        selected.retainWhere((n) => entries.any((e) => e.name == n));
      }
    } on FilesError catch (e) {
      if (_disposed || seq != _seq) return;
      error = e;
    } catch (e) {
      if (_disposed || seq != _seq) return;
      error = FilesError(0, '$e');
    }
    loading = false;
    notifyListeners();
  }

  /// Opens [p], remembering where we were.
  void navigate(String p) {
    p = normalizePath(p);
    if (p == path && error == null) return;
    if (path.isNotEmpty) _back.add(path);
    _forward.clear();
    load(p);
  }

  void back() {
    if (!canBack) return;
    _forward.add(path);
    load(_back.removeLast());
  }

  void forward() {
    if (!canForward) return;
    _back.add(path);
    load(_forward.removeLast());
  }

  void up() {
    if (canUp) navigate(parentPath(path));
  }

  void refresh() => load(path, keepSelection: true);

  // ---- selection and preview -------------------------------------------------

  /// Click: select one (or toggle with [toggle], or extend with [range]
  /// from [anchor] over [order]).
  void select(FileEntry e, {bool toggle = false, bool range = false, String? anchor, List<FileEntry> order = const []}) {
    if (range && anchor != null) {
      final a = order.indexWhere((x) => x.name == anchor);
      final b = order.indexWhere((x) => x.name == e.name);
      if (a >= 0 && b >= 0) {
        selected
          ..clear()
          ..addAll([for (var i = a < b ? a : b; i <= (a < b ? b : a); i++) order[i].name]);
        notifyListeners();
        return;
      }
    }
    if (toggle) {
      if (!selected.remove(e.name)) selected.add(e.name);
    } else {
      selected
        ..clear()
        ..add(e.name);
    }
    if (selected.length == 1 && !e.opensAsDir && selected.contains(e.name)) {
      showPreview(e);
    } else if (selected.length != 1) {
      _clearPreview();
    }
    notifyListeners();
  }

  void selectAll() {
    selected
      ..clear()
      ..addAll(visible.map((e) => e.name));
    _clearPreview();
    notifyListeners();
  }

  void clearSelection() {
    selected.clear();
    _clearPreview();
    notifyListeners();
  }

  /// Double-click / Enter: enter a folder, or preview a file.
  void open(FileEntry e) {
    if (e.opensAsDir) {
      navigate(joinPath(path, e.name));
    } else {
      selected
        ..clear()
        ..add(e.name);
      showPreview(e);
    }
  }

  void _clearPreview() {
    previewEntry = null;
    preview = null;
    previewError = null;
    previewLoading = false;
  }

  Future<void> showPreview(FileEntry e) async {
    if (previewEntry?.name == e.name && (preview != null || previewLoading)) return;
    previewEntry = e;
    preview = null;
    previewError = null;
    previewLoading = true;
    notifyListeners();
    final dir = path;
    try {
      final p = await api.preview(target, dir, e.name);
      if (_disposed || previewEntry?.name != e.name || dir != path) return;
      preview = p;
    } catch (err) {
      if (_disposed || previewEntry?.name != e.name) return;
      previewError = err;
    }
    previewLoading = false;
    notifyListeners();
  }

  void closePreview() {
    _clearPreview();
    notifyListeners();
  }

  // ---- debug container ---------------------------------------------------------

  /// Switches to browsing through the debug container [name].
  void useDebugContainer(String name) {
    target = target.withDebug(name);
    _back.clear();
    _forward.clear();
    path = '';
    entries = const [];
    error = null;
    load('');
  }

  // ---- mutations and transfers -----------------------------------------------

  Future<void> mkdir(String name) async {
    await api.mkdir(target, path, name);
    await load(path, keepSelection: true);
  }

  Future<void> rename(String name, String newName) async {
    await api.rename(target, path, name, newName);
    selected
      ..clear()
      ..add(newName);
    await load(path, keepSelection: true);
  }

  Future<void> delete(List<String> names) async {
    await api.delete(target, path, names);
    await load(path);
  }

  FileTransfer download(List<FileEntry> items, String savePath) {
    final raw = items.length == 1 && !items.single.isDir;
    final tr = api.download(target, path, [for (final e in items) e.name], raw: raw, savePath: savePath, total: raw ? items.single.size : null);
    _track(tr);
    return tr;
  }

  FileTransfer upload(List<TarSource> sources, String label) {
    final dir = path;
    final tr = api.upload(target, dir, sources, label: label);
    _track(
      tr,
      onDone: () {
        if (!_disposed && path == dir && tr.error == null) refresh();
      },
    );
    return tr;
  }

  void _track(FileTransfer tr, {VoidCallback? onDone}) {
    transfers.add(tr);
    void listener() {
      if (_disposed) return;
      if (tr.done) {
        tr.removeListener(listener);
        onDone?.call();
      }
      notifyListeners();
    }

    tr.addListener(listener);
    notifyListeners();
  }

  void dismissTransfer(FileTransfer tr) {
    if (tr.active) return;
    transfers.remove(tr);
    notifyListeners();
  }

  @override
  void dispose() {
    _disposed = true;
    for (final t in transfers) {
      t.cancel();
    }
    super.dispose();
  }
}

String filesTabId(String context, String namespace, String pod, String container) => 'files-$context/$namespace/$pod/$container';
