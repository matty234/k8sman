import 'dart:io' show Platform;

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:provider/provider.dart';

import '../../actions/actions.dart';
import '../../app/kubeconfig_picker.dart' show NativeFiles, revealLabel;
import '../../state/app_state.dart';
import '../../util/k8s.dart';
import '../keys.dart';
import '../terminal/terminal_session.dart' show DebugImagePicker;
import '../terminal/terminal_tab.dart' show TerminalSettings;
import '../theme.dart';
import '../widgets/common.dart';
import '../widgets/context_menu.dart';
import '../widgets/dialogs.dart';
import 'files_api.dart';
import 'files_tab.dart';
import 'tar_writer.dart';

const double _rowHeight = 22;

/// The file browser dock tab: path bar, sortable listing, preview pane and
/// transfers. Everything runs through exec, so on a read-only context it
/// only says why it is unavailable.
class FilesView extends StatefulWidget {
  final FilesTab tab;
  const FilesView({super.key, required this.tab});

  @override
  State<FilesView> createState() => _FilesViewState();
}

class _FilesViewState extends State<FilesView> {
  FilesTab get t => widget.tab;
  final _focus = FocusNode(debugLabel: 'files');
  final _filter = TextEditingController();
  final _scroll = ScrollController();
  bool _editingPath = false;
  String? _anchor;
  DateTime _lastTap = DateTime(0);
  String? _lastTapName;

  @override
  void initState() {
    super.initState();
    _filter.text = t.filter;
  }

  @override
  void dispose() {
    _focus.dispose();
    _filter.dispose();
    _scroll.dispose();
    super.dispose();
  }

  void _snack(String msg, {SnackBarAction? action}) => ScaffoldMessenger.maybeOf(context)?.showSnackBar(SnackBar(content: Text(msg), action: action));

  List<FileEntry> get _selectedEntries => [
    for (final e in t.entries)
      if (t.selected.contains(e.name)) e,
  ];

  // ---- actions --------------------------------------------------------------------

  Future<void> _download([List<FileEntry>? items]) async {
    items ??= _selectedEntries;
    if (items.isEmpty) return;
    final raw = items.length == 1 && !items.single.isDir;
    final name = items.length == 1 ? (raw ? items.single.name : '${items.single.name}.tar') : '${t.path == '/' ? t.pod : t.path.split('/').last}.tar';
    final ext = name.contains('.') ? name.split('.').last : '';
    String? dest;
    try {
      dest = await NativeFiles.chooseSavePath(
        name,
        extensions: [if (ext.isNotEmpty && ext.length <= 8) ext],
        label: raw ? 'File' : 'Tar archive',
        confirm: 'Download',
      );
    } on UnsupportedError {
      _snack('This platform has no save panel');
      return;
    }
    if (dest == null) return;
    final tr = t.download(items, dest);
    void done() {
      if (!tr.done) return;
      tr.removeListener(done);
      if (!mounted) return;
      if (tr.error != null) {
        _snack('Download failed: ${tr.error}');
      } else if (tr.savedTo != null) {
        final path = tr.savedTo!;
        _snack(
          'Saved ${formatBytes(tr.bytes)} to $path',
          action: SnackBarAction(label: revealLabel, onPressed: () => NativeFiles.reveal(path)),
        );
      }
    }

    tr.addListener(done);
  }

  Future<void> _upload({required bool folder}) async {
    final paths = folder ? [?await NativeFiles.chooseDirectory(confirm: 'Upload')] : await NativeFiles.chooseFiles();
    if (paths.isEmpty || !mounted) return;
    final collected = await collectTarSources(paths);
    if (!mounted) return;
    final sources = collected.sources;
    if (sources.isEmpty) {
      _snack('Nothing to upload${collected.skipped > 0 ? ' (symlinks and special files are skipped)' : ''}');
      return;
    }
    final files = sources.where((s) => !s.dir).length;
    final bytes = sources.fold<int>(0, (a, s) => a + s.size);
    final existing = {for (final e in t.entries) e.name};
    final clobber = [for (final p in paths) p.split(RegExp(r'[/\\]')).where((s) => s.isNotEmpty).last].where(existing.contains).toList();
    final what = paths.length == 1 ? '“${sources.first.name}”' : '${paths.length} items';
    final ok = await confirmAction(
      context,
      title: 'Upload $what to ${t.pod}?',
      message:
          'Copies $files file${files == 1 ? '' : 's'} (${formatBytes(bytes)}) into ${t.path} in container ${t.container}'
          '${t.debugContainer != null ? ' (through debug container ${t.debugContainer})' : ''}.'
          '${clobber.isNotEmpty ? '\n\nThis replaces existing ${clobber.length == 1 ? '“${clobber.single}”' : '${clobber.length} items'} of the same name.' : ''}'
          '${collected.skipped > 0 ? '\n\n${collected.skipped} symlink${collected.skipped == 1 ? '' : 's'} or special file${collected.skipped == 1 ? '' : 's'} will be skipped.' : ''}',
      kubeContext: t.kubeContext,
      objectName: t.pod,
      destructive: clobber.isNotEmpty,
      confirmLabel: 'Upload',
    );
    if (ok != true || !mounted) return;
    final tr = t.upload(sources, paths.length == 1 ? sources.first.name : '${paths.length} items');
    void done() {
      if (!tr.done) return;
      tr.removeListener(done);
      if (mounted && tr.error != null) _snack('Upload failed: ${tr.error}');
    }

    tr.addListener(done);
  }

  Future<void> _mkdir() async {
    final name = await showTextPrompt(
      context,
      title: 'New folder in ${t.path}',
      description: 'In container ${t.container} of ${t.pod} (${t.kubeContext}).',
      hint: 'name',
      confirmLabel: 'Create',
      validator: _nameError,
      mono: true,
    );
    if (name == null || name.isEmpty) return;
    await _guard(() => t.mkdir(name));
  }

  Future<void> _rename(FileEntry e) async {
    final name = await showTextPrompt(
      context,
      title: 'Rename ${e.name}',
      description: 'In ${t.path}, container ${t.container} of ${t.pod} (${t.kubeContext}).',
      initial: e.name,
      confirmLabel: 'Rename',
      validator: (v) => v == e.name ? 'Same name' : _nameError(v),
      mono: true,
    );
    if (name == null || name.isEmpty || name == e.name) return;
    await _guard(() => t.rename(e.name, name));
  }

  Future<void> _delete([List<FileEntry>? items]) async {
    items ??= _selectedEntries;
    if (items.isEmpty) return;
    final dirs = items.where((e) => e.isDir).length;
    final what = items.length == 1 ? '“${items.single.name}”' : '${items.length} items';
    final ok = await confirmAction(
      context,
      title: 'Delete $what?',
      message:
          'Removes ${items.length == 1 ? joinPath(t.path, items.single.name) : '${items.length} items in ${t.path}'} from container ${t.container} '
          'of ${t.pod}${dirs > 0 ? ', including everything inside ${dirs == 1 && items.length == 1 ? 'the folder' : 'the folders'} (rm -r)' : ''}. '
          'This can’t be undone.',
      kubeContext: t.kubeContext,
      objectName: t.pod,
      destructive: true,
      confirmLabel: 'Delete',
    );
    if (ok != true) return;
    await _guard(() => t.delete([for (final e in items!) e.name]));
  }

  String? _nameError(String v) {
    if (v.isEmpty) return null;
    if (v == '.' || v == '..' || v.contains('/')) return 'A name can’t be . or .. or contain /';
    return null;
  }

  Future<void> _guard(Future<void> Function() f) async {
    try {
      await f();
    } catch (e) {
      if (mounted) showActionError(context, '$e');
    }
  }

  Future<void> _startDebug(String? existing) async {
    if (existing != null) {
      t.useDebugContainer(existing);
      return;
    }
    var image = TerminalSettings.debugImages.first;
    final ok = await confirmAction(
      context,
      title: 'Browse ${t.container} through a debug container?',
      message:
          'Adds an ephemeral container to ${t.pod} that shares the process namespace of “${t.container}” '
          '(like kubectl debug --target), and browses its filesystem at /proc/<pid>/root. '
          'k8sman asks for CAP_SYS_PTRACE so it can read a target running as another user (dropped if Pod Security refuses it).\n\n'
          'This changes the pod spec and can’t be undone: ephemeral containers stay in the pod until it is deleted. '
          'Later, the same debug container is reused.',
      kubeContext: t.kubeContext,
      objectName: t.pod,
      destructive: true,
      confirmLabel: 'Start debug container',
      extra: DebugImagePicker(initial: image, onChanged: (v) => image = v),
    );
    if (ok != true || !mounted) return;
    setState(() => _startingDebug = true);
    try {
      final r = await t.api.debugContainer(t.target, image.trim().isEmpty ? TerminalSettings.debugImages.first : image.trim());
      if (!mounted) return;
      t.useDebugContainer(r.name);
      final note = r.note;
      if (note != null) {
        ScaffoldMessenger.maybeOf(context)?.showSnackBar(SnackBar(content: Text('Note: ${note[0].toUpperCase()}${note.substring(1)}.'), duration: const Duration(seconds: 8)));
      }
    } catch (e) {
      if (mounted) showActionError(context, 'Could not start a debug container: $e');
    } finally {
      if (mounted) setState(() => _startingDebug = false);
    }
  }

  bool _startingDebug = false;

  Future<void> _menu(FileEntry e, Offset pos, bool canChange) async {
    if (!t.selected.contains(e.name)) t.select(e);
    final items = _selectedEntries;
    final many = items.length > 1;
    PopupMenuItem<String> item(String v, String label, {bool enabled = true}) => PopupMenuItem(value: v, height: 28, enabled: enabled, child: Text(label));
    final v = await showContextMenuAt<String>(context, pos, [
      if (!many) item('open', e.opensAsDir ? 'Open' : 'Preview'),
      item('download', many ? 'Download ${items.length} items as tar…' : (e.isDir ? 'Download as tar…' : 'Download…')),
      if (canChange) ...[
        const PopupMenuDivider(height: 9),
        if (!many) item('rename', 'Rename…'),
        item('delete', many ? 'Delete ${items.length} items…' : 'Delete…'),
      ],
      const PopupMenuDivider(height: 9),
      item('copy', many ? 'Copy paths' : 'Copy path'),
    ]);
    if (!mounted) return;
    switch (v) {
      case 'open':
        t.open(e);
      case 'download':
        await _download(items);
      case 'rename':
        await _rename(e);
      case 'delete':
        await _delete(items);
      case 'copy':
        copyToClipboard(context, items.map((x) => joinPath(t.path, x.name)).join('\n'));
    }
  }

  KeyEventResult _onKey(FocusNode node, KeyEvent e) {
    if (e is! KeyDownEvent && e is! KeyRepeatEvent) return KeyEventResult.ignored;
    final k = e.logicalKey;
    if (primaryModifierPressed) {
      if (k == LogicalKeyboardKey.keyL) {
        setState(() => _editingPath = true);
        return KeyEventResult.handled;
      }
      if (k == LogicalKeyboardKey.arrowUp) {
        t.up();
        return KeyEventResult.handled;
      }
      if (k == LogicalKeyboardKey.bracketLeft) {
        t.back();
        return KeyEventResult.handled;
      }
      if (k == LogicalKeyboardKey.bracketRight) {
        t.forward();
        return KeyEventResult.handled;
      }
      if (k == LogicalKeyboardKey.keyA && !textEntryFocused) {
        t.selectAll();
        return KeyEventResult.handled;
      }
      return KeyEventResult.ignored;
    }
    if (textEntryFocused) return KeyEventResult.ignored;
    if (k == LogicalKeyboardKey.backspace) {
      t.up();
      return KeyEventResult.handled;
    }
    if (k == LogicalKeyboardKey.enter && t.selected.length == 1) {
      final e = t.entries.where((x) => x.name == t.selected.single).firstOrNull;
      if (e != null) t.open(e);
      return KeyEventResult.handled;
    }
    if (k == LogicalKeyboardKey.arrowDown || k == LogicalKeyboardKey.arrowUp) {
      final list = t.visible;
      if (list.isEmpty) return KeyEventResult.handled;
      final cur = t.selected.length == 1 ? list.indexWhere((x) => x.name == t.selected.single) : -1;
      final next = (cur < 0 ? 0 : cur + (k == LogicalKeyboardKey.arrowDown ? 1 : -1)).clamp(0, list.length - 1);
      t.select(list[next]);
      _anchor = list[next].name;
      final top = next * _rowHeight;
      if (_scroll.hasClients) {
        final view = _scroll.position.viewportDimension;
        if (top < _scroll.offset) _scroll.jumpTo(top);
        if (top + _rowHeight > _scroll.offset + view) _scroll.jumpTo(top + _rowHeight - view);
      }
      return KeyEventResult.handled;
    }
    return KeyEventResult.ignored;
  }

  // ---- build ------------------------------------------------------------------------

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final app = context.watch<AppState>();
    final sameContext = app.currentContext == t.kubeContext;
    if (sameContext && app.readOnly) {
      return _Notice(
        icon: Icons.lock_outline,
        title: 'File browser unavailable on a read-only context',
        message:
            'Browsing files runs commands in the container (exec), which read-only mode blocks on ${t.kubeContext}. '
            'Unlock the context to browse ${t.pod}/${t.container}.',
      );
    }
    return ListenableBuilder(
      listenable: t,
      builder: (context, _) {
        final canChange = sameContext && !app.readOnly;
        return Focus(
          focusNode: _focus,
          onKeyEvent: _onKey,
          child: GestureDetector(
            behavior: HitTestBehavior.translucent,
            onTap: () => _focus.requestFocus(),
            child: ColoredBox(
              color: theme.colorScheme.surface,
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  _toolbar(context, canChange),
                  Expanded(child: _body(context, canChange)),
                  if (t.transfers.isNotEmpty) _Transfers(tab: t),
                  _statusBar(context),
                ],
              ),
            ),
          ),
        );
      },
    );
  }

  Widget _iconButton(String key, String tip, IconData i, VoidCallback? onPressed) => SizedBox(
    width: 26,
    height: 26,
    child: IconButton(key: ValueKey(key), tooltip: tip, padding: EdgeInsets.zero, iconSize: 16, onPressed: onPressed, icon: Icon(i)),
  );

  Widget _toolbar(BuildContext context, bool canChange) {
    final colors = AppColors.of(context);
    final theme = Theme.of(context);
    final mod = shortcutLabel('');
    return LayoutBuilder(
      builder: (context, box) {
        final narrow = box.maxWidth < 640;
        return Container(
          height: 32,
          padding: const EdgeInsets.symmetric(horizontal: 6),
          decoration: BoxDecoration(
            color: colors.inspector,
            border: Border(bottom: BorderSide(color: colors.separator)),
          ),
          child: Row(
            children: [
              _iconButton('files-back', 'Back ($mod[)', Icons.arrow_back, t.canBack ? t.back : null),
              _iconButton('files-forward', 'Forward ($mod])', Icons.arrow_forward, t.canForward ? t.forward : null),
              _iconButton('files-up', 'Enclosing folder ($mod↑)', Icons.arrow_upward, t.canUp ? t.up : null),
              _iconButton('files-refresh', 'Refresh', Icons.refresh, t.loading ? null : t.refresh),
              const SizedBox(width: 4),
              Expanded(
                child: _editingPath
                    ? _PathField(
                        initial: t.path,
                        onSubmit: (p) {
                          setState(() => _editingPath = false);
                          if (p.trim().isNotEmpty) t.navigate(p.trim().startsWith('/') ? p.trim() : joinPath(t.path, p.trim()));
                          _focus.requestFocus();
                        },
                        onCancel: () {
                          setState(() => _editingPath = false);
                          _focus.requestFocus();
                        },
                      )
                    : _Breadcrumbs(path: t.path, onTap: t.navigate, onEdit: () => setState(() => _editingPath = true)),
              ),
              if (t.debugContainer != null) ...[
                const SizedBox(width: 6),
                Tooltip(
                  message: 'Browsing through ephemeral container ${t.debugContainer}, at /proc/<pid>/root of ${t.container}',
                  child: Container(
                    key: const ValueKey('files-debug-badge'),
                    padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 2),
                    decoration: BoxDecoration(color: severityColor(context, Severity.warn).withValues(alpha: 0.15), borderRadius: BorderRadius.circular(4)),
                    child: narrow
                        ? Icon(Icons.bug_report_outlined, size: 13, color: severityColor(context, Severity.warn))
                        : Text('via debug container', style: theme.textTheme.labelSmall?.copyWith(color: severityColor(context, Severity.warn))),
                  ),
                ),
              ],
              const SizedBox(width: 6),
              SizedBox(
                width: narrow ? 90 : 160,
                height: 24,
                child: TextField(
                  key: const ValueKey('files-filter'),
                  controller: _filter,
                  style: theme.textTheme.bodySmall,
                  onChanged: t.setFilter,
                  decoration: InputDecoration(
                    isDense: true,
                    hintText: 'Filter',
                    prefixIcon: const Icon(Icons.search, size: 14),
                    prefixIconConstraints: const BoxConstraints(minWidth: 24),
                    contentPadding: const EdgeInsets.symmetric(vertical: 6, horizontal: 6),
                    border: OutlineInputBorder(borderRadius: BorderRadius.circular(5)),
                  ),
                ),
              ),
              const SizedBox(width: 4),
              _iconButton('files-download', 'Download selected', Icons.download_outlined, t.selected.isEmpty || t.error != null ? null : _download),
              if (canChange) ...[
                SizedBox(
                  width: 30,
                  height: 26,
                  child: PopupMenuButton<bool>(
                    key: const ValueKey('files-upload'),
                    popUpAnimationStyle: AnimationStyle.noAnimation,
                    tooltip: 'Upload into ${t.path.isEmpty ? 'this folder' : t.path}',
                    enabled: t.error == null && t.path.isNotEmpty,
                    icon: const Icon(Icons.upload_outlined, size: 16),
                    padding: EdgeInsets.zero,
                    onSelected: (folder) => _upload(folder: folder),
                    itemBuilder: (_) => const [
                      PopupMenuItem(value: false, height: 28, child: Text('Upload files…')),
                      PopupMenuItem(value: true, height: 28, child: Text('Upload folder…')),
                    ],
                  ),
                ),
                _iconButton('files-mkdir', 'New folder…', Icons.create_new_folder_outlined, t.error == null && t.path.isNotEmpty ? _mkdir : null),
                _iconButton('files-delete', 'Delete selected…', Icons.delete_outline, t.selected.isEmpty || t.error != null ? null : _delete),
              ],
            ],
          ),
        );
      },
    );
  }

  Widget _body(BuildContext context, bool canChange) {
    final err = t.error;
    if (err != null) {
      if (err.noShell && canChange) {
        return _Notice(
          icon: Icons.folder_off_outlined,
          title: 'No shell in container ${t.container}',
          message:
              '${err.message}\n\nk8sman can browse it through an ephemeral debug container that shares its process namespace'
              '${err.debugContainer != null ? ' (${err.debugContainer} is already running and will be reused)' : ''}.',
          action: _startingDebug
              ? const SizedBox(width: 18, height: 18, child: CircularProgressIndicator(strokeWidth: 2))
              : FilledButton.tonalIcon(
                  key: const ValueKey('files-debug'),
                  onPressed: () => _startDebug(err.debugContainer),
                  icon: const Icon(Icons.bug_report_outlined, size: 16),
                  label: Text(err.debugContainer != null ? 'Browse via ${err.debugContainer}' : 'Browse via debug container…'),
                ),
        );
      }
      return _Notice(
        icon: Icons.error_outline,
        severity: Severity.error,
        title: t.path.isEmpty ? 'Could not open ${t.pod}/${t.container}' : 'Could not open ${t.path}',
        message: err.message,
        action: Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            if (t.canBack) TextButton(onPressed: t.back, child: const Text('Back')),
            TextButton(onPressed: t.refresh, child: const Text('Retry')),
          ],
        ),
      );
    }
    if (t.path.isEmpty) return const Center(child: SizedBox(width: 18, height: 18, child: CircularProgressIndicator(strokeWidth: 2)));
    final list = _list(context, canChange);
    if (t.previewEntry == null) return list;
    return LayoutBuilder(
      builder: (context, box) {
        final w = (box.maxWidth * 0.45).clamp(220.0, 640.0);
        return Row(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Expanded(child: list),
            Container(width: 1, color: AppColors.of(context).separator),
            SizedBox(
              width: w,
              child: _PreviewPane(tab: t, onDownload: () => _download([t.previewEntry!])),
            ),
          ],
        );
      },
    );
  }

  Widget _list(BuildContext context, bool canChange) {
    final theme = Theme.of(context);
    final colors = AppColors.of(context);
    final rows = t.visible;
    final small = theme.textTheme.bodySmall;
    Widget header(String label, FileSort s, {double? width, TextAlign align = TextAlign.left}) {
      final active = t.sort == s;
      final text = Row(
        mainAxisAlignment: align == TextAlign.right ? MainAxisAlignment.end : MainAxisAlignment.start,
        children: [
          Flexible(
            child: Text(
              label,
              overflow: TextOverflow.ellipsis,
              style: small?.copyWith(color: theme.hintColor, fontWeight: active ? FontWeight.w600 : null),
            ),
          ),
          if (active) Icon(t.ascending ? Icons.arrow_drop_up : Icons.arrow_drop_down, size: 14, color: theme.hintColor),
        ],
      );
      final cell = InkWell(
        key: ValueKey('files-sort-${s.name}'),
        onTap: () => t.setSort(s),
        child: Padding(padding: const EdgeInsets.symmetric(horizontal: 6), child: text),
      );
      return width == null ? Expanded(child: cell) : SizedBox(width: width, child: cell);
    }

    return LayoutBuilder(
      builder: (context, box) {
        final cols = _Cols.forWidth(box.maxWidth);
        return Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Container(
              height: 22,
              decoration: BoxDecoration(
                border: Border(bottom: BorderSide(color: colors.separator)),
              ),
              child: Row(
                children: [
                  const SizedBox(width: 22),
                  header('Name', FileSort.name),
                  if (cols.size) header('Size', FileSort.size, width: 80, align: TextAlign.right),
                  if (cols.modified) header('Modified', FileSort.modified, width: 140),
                  if (cols.mode) header('Mode', FileSort.mode, width: 96),
                  if (cols.owner)
                    SizedBox(
                      width: 110,
                      child: Padding(
                        padding: const EdgeInsets.symmetric(horizontal: 6),
                        child: Text('Owner', style: small?.copyWith(color: theme.hintColor)),
                      ),
                    ),
                ],
              ),
            ),
            if (t.loading) const LinearProgressIndicator(minHeight: 1.5),
            Expanded(
              child: rows.isEmpty
                  ? Center(
                      child: Text(t.filter.isNotEmpty ? 'No matches' : (t.loading ? '' : 'Empty folder'), style: small?.copyWith(color: theme.hintColor)),
                    )
                  : GestureDetector(
                      // Clicking empty space below the rows clears the selection.
                      behavior: HitTestBehavior.translucent,
                      onTap: () {
                        _focus.requestFocus();
                        if (t.selected.isNotEmpty) t.clearSelection();
                      },
                      child: ListView.builder(
                        key: const ValueKey('files-list'),
                        controller: _scroll,
                        itemExtent: _rowHeight,
                        itemCount: rows.length,
                        itemBuilder: (context, i) => _row(context, rows[i], rows, canChange, cols),
                      ),
                    ),
            ),
          ],
        );
      },
    );
  }

  Widget _row(BuildContext context, FileEntry e, List<FileEntry> order, bool canChange, _Cols cols) {
    final theme = Theme.of(context);
    final colors = AppColors.of(context);
    final sel = t.selected.contains(e.name);
    final mono = monoStyle(context, size: 11.5);
    final hint = monoStyle(context, size: 11.5, color: theme.hintColor);
    final icon = e.opensAsDir
        ? (e.isLink ? Icons.folder_special_outlined : Icons.folder)
        : e.isLink
        ? Icons.link
        : e.type == 'other'
        ? Icons.memory
        : Icons.insert_drive_file_outlined;
    return GestureDetector(
      key: ValueKey('files-row-${e.name}'),
      behavior: HitTestBehavior.opaque,
      // Double-click by hand: onDoubleTap would delay every single click.
      onTap: () {
        _focus.requestFocus();
        final now = DateTime.now();
        if (_lastTapName == e.name && now.difference(_lastTap) < const Duration(milliseconds: 400)) {
          _lastTapName = null;
          t.open(e);
          return;
        }
        _lastTap = now;
        _lastTapName = e.name;
        final shift = HardwareKeyboard.instance.isShiftPressed;
        t.select(e, toggle: primaryModifierPressed, range: shift, anchor: _anchor, order: order);
        if (!shift) _anchor = e.name;
      },
      onSecondaryTapUp: (d) => _menu(e, d.globalPosition, canChange),
      child: Container(
        color: sel ? colors.selection : null,
        child: Row(
          children: [
            SizedBox(width: 22, child: Icon(icon, size: 14, color: e.opensAsDir ? theme.colorScheme.primary : theme.hintColor)),
            Expanded(
              child: Padding(
                padding: const EdgeInsets.symmetric(horizontal: 6),
                child: Text.rich(
                  TextSpan(
                    children: [
                      TextSpan(text: e.name, style: mono),
                      if (e.isLink) TextSpan(text: ' → ${e.link}', style: hint),
                    ],
                  ),
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                ),
              ),
            ),
            if (cols.size)
              SizedBox(
                width: 80,
                child: Padding(
                  padding: const EdgeInsets.symmetric(horizontal: 6),
                  child: Text(e.isDir || e.isLink ? '' : formatBytes(e.size), textAlign: TextAlign.right, style: hint, maxLines: 1),
                ),
              ),
            if (cols.modified)
              SizedBox(
                width: 140,
                child: Padding(
                  padding: const EdgeInsets.symmetric(horizontal: 6),
                  child: Text(e.modified == null ? '' : formatLocal(e.modified!).substring(0, 16), style: hint, maxLines: 1),
                ),
              ),
            if (cols.mode)
              SizedBox(
                width: 96,
                child: Padding(
                  padding: const EdgeInsets.symmetric(horizontal: 6),
                  child: Text(e.mode, style: hint, maxLines: 1),
                ),
              ),
            if (cols.owner)
              SizedBox(
                width: 110,
                child: Padding(
                  padding: const EdgeInsets.symmetric(horizontal: 6),
                  child: Text(e.owner.isEmpty ? '' : '${e.owner}:${e.group}', style: hint, maxLines: 1, overflow: TextOverflow.ellipsis),
                ),
              ),
          ],
        ),
      ),
    );
  }

  Widget _statusBar(BuildContext context) {
    final theme = Theme.of(context);
    final colors = AppColors.of(context);
    final small = theme.textTheme.bodySmall?.copyWith(fontSize: 11, color: theme.hintColor);
    final shown = t.visible.length;
    final parts = [
      if (t.error == null && t.path.isNotEmpty) '$shown${shown != t.entries.length ? ' of ${t.entries.length}' : ''} item${t.entries.length == 1 ? '' : 's'}',
      if (t.selected.isNotEmpty) '${t.selected.length} selected',
      if (t.truncated) 'only the first ${t.entries.length} entries are listed',
      if (t.warning != null) t.warning!,
    ];
    return Container(
      height: 20,
      padding: const EdgeInsets.symmetric(horizontal: 8),
      decoration: BoxDecoration(
        color: colors.inspector,
        border: Border(top: BorderSide(color: colors.separator)),
      ),
      child: Row(
        children: [
          Expanded(
            child: Text(parts.join('  ·  '), key: const ValueKey('files-status'), maxLines: 1, overflow: TextOverflow.ellipsis, style: small),
          ),
          Text('${t.pod}/${t.container}${t.mode.isEmpty ? '' : ' · ${t.mode}'}', style: small),
        ],
      ),
    );
  }
}

/// Which optional columns fit the list's width.
class _Cols {
  final bool size, modified, mode, owner;
  const _Cols(this.size, this.modified, this.mode, this.owner);
  factory _Cols.forWidth(double w) => _Cols(w >= 260, w >= 440, w >= 560, w >= 700);
}

// ---- pieces ------------------------------------------------------------------------------

class _Notice extends StatelessWidget {
  final IconData icon;
  final String title;
  final String message;
  final Widget? action;
  final Severity severity;
  const _Notice({required this.icon, required this.title, required this.message, this.action, this.severity = Severity.warn});

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    return ColoredBox(
      color: theme.colorScheme.surface,
      child: Center(
        child: SingleChildScrollView(
          padding: const EdgeInsets.all(16),
          child: ConstrainedBox(
            constraints: const BoxConstraints(maxWidth: 560),
            child: Column(
              mainAxisSize: MainAxisSize.min,
              children: [
                Icon(icon, size: 22, color: severityColor(context, severity)),
                const SizedBox(height: 8),
                Text(title, key: const ValueKey('files-notice'), style: theme.textTheme.titleSmall, textAlign: TextAlign.center),
                const SizedBox(height: 6),
                SelectableText(
                  message,
                  style: theme.textTheme.bodySmall?.copyWith(color: theme.hintColor),
                  textAlign: TextAlign.center,
                ),
                if (action != null) ...[const SizedBox(height: 12), action!],
              ],
            ),
          ),
        ),
      ),
    );
  }
}

/// The path as clickable segments; a click on the empty part (or ⌘L)
/// edits it as text.
class _Breadcrumbs extends StatelessWidget {
  final String path;
  final ValueChanged<String> onTap;
  final VoidCallback onEdit;
  const _Breadcrumbs({required this.path, required this.onTap, required this.onEdit});

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final parts = path.split('/').where((s) => s.isNotEmpty).toList();
    final mono = monoStyle(context, size: 12);
    Widget seg(String label, String target, {bool last = false}) => Hoverable(
      onTap: () => onTap(target),
      builder: (h) => Container(
        padding: const EdgeInsets.symmetric(horizontal: 3, vertical: 2),
        decoration: BoxDecoration(color: h ? AppColors.of(context).hover : null, borderRadius: BorderRadius.circular(3)),
        child: Text(label, style: last ? mono.copyWith(fontWeight: FontWeight.w600) : mono),
      ),
    );
    return Tooltip(
      message: 'Click empty space or press ${shortcutLabel('L')} to type a path',
      waitDuration: const Duration(milliseconds: 900),
      child: GestureDetector(
        key: const ValueKey('files-path'),
        behavior: HitTestBehavior.opaque,
        onTap: onEdit,
        child: Container(
          height: 24,
          padding: const EdgeInsets.symmetric(horizontal: 4),
          decoration: BoxDecoration(
            border: Border.all(color: AppColors.of(context).separator),
            borderRadius: BorderRadius.circular(5),
          ),
          // Reversed so a long path keeps its deepest part in view; the
          // min width + left alignment keeps a short path at the start.
          child: LayoutBuilder(
            builder: (context, constraints) => SingleChildScrollView(
              scrollDirection: Axis.horizontal,
              reverse: true,
              child: ConstrainedBox(
                constraints: BoxConstraints(minWidth: constraints.maxWidth),
                child: Align(
                  alignment: Alignment.centerLeft,
                  child: Row(
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      seg('/', '/', last: parts.isEmpty),
                      for (var i = 0; i < parts.length; i++) ...[
                        if (i > 0) Text('/', style: mono.copyWith(color: theme.hintColor)),
                        seg(parts[i], '/${parts.sublist(0, i + 1).join('/')}', last: i == parts.length - 1),
                      ],
                    ],
                  ),
                ),
              ),
            ),
          ),
        ),
      ),
    );
  }
}

class _PathField extends StatefulWidget {
  final String initial;
  final ValueChanged<String> onSubmit;
  final VoidCallback onCancel;
  const _PathField({required this.initial, required this.onSubmit, required this.onCancel});

  @override
  State<_PathField> createState() => _PathFieldState();
}

class _PathFieldState extends State<_PathField> {
  late final _ctl = TextEditingController(text: widget.initial)..selection = TextSelection(baseOffset: 0, extentOffset: widget.initial.length);
  final _node = FocusNode();

  @override
  void initState() {
    super.initState();
    _node.addListener(() {
      if (!_node.hasFocus && mounted) widget.onCancel();
    });
    WidgetsBinding.instance.addPostFrameCallback((_) => _node.requestFocus());
  }

  @override
  void dispose() {
    _ctl.dispose();
    _node.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => SizedBox(
    height: 24,
    child: CallbackShortcuts(
      bindings: {const SingleActivator(LogicalKeyboardKey.escape): widget.onCancel},
      child: TextField(
        key: const ValueKey('files-path-field'),
        controller: _ctl,
        focusNode: _node,
        style: monoStyle(context, size: 12),
        onSubmitted: widget.onSubmit,
        decoration: InputDecoration(
          isDense: true,
          contentPadding: const EdgeInsets.symmetric(vertical: 6, horizontal: 6),
          border: OutlineInputBorder(borderRadius: BorderRadius.circular(5)),
        ),
      ),
    ),
  );
}

class _PreviewPane extends StatelessWidget {
  final FilesTab tab;
  final VoidCallback onDownload;
  const _PreviewPane({required this.tab, required this.onDownload});

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final colors = AppColors.of(context);
    final e = tab.previewEntry!;
    final p = tab.preview;
    final small = theme.textTheme.bodySmall?.copyWith(color: theme.hintColor);
    Widget body;
    if (tab.previewLoading) {
      body = const Center(child: SizedBox(width: 18, height: 18, child: CircularProgressIndicator(strokeWidth: 2)));
    } else if (tab.previewError != null) {
      body = Center(
        child: Padding(
          padding: const EdgeInsets.all(12),
          child: SelectableText('${tab.previewError}', style: small, textAlign: TextAlign.center),
        ),
      );
    } else if (p == null) {
      body = const SizedBox.shrink();
    } else if (p.binary) {
      body = Center(
        child: Text('Binary file, ${formatBytes(e.size)} (${e.size} bytes)', key: const ValueKey('files-preview-binary'), style: small),
      );
    } else {
      final lines = p.text.split('\n');
      body = SelectionArea(
        child: ListView.builder(
          key: const ValueKey('files-preview-text'),
          padding: const EdgeInsets.all(8),
          itemCount: lines.length + (p.truncated ? 1 : 0),
          itemBuilder: (context, i) => i == lines.length
              ? Padding(
                  padding: const EdgeInsets.only(top: 6),
                  child: Text('… preview shows the first ${formatBytes(p.bytes)} of ${formatBytes(e.size)}; download for the rest', style: small),
                )
              : Text(lines[i], style: monoStyle(context, size: 11.5), softWrap: false, overflow: TextOverflow.clip),
        ),
      );
    }
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Container(
          height: 26,
          padding: const EdgeInsets.only(left: 8),
          decoration: BoxDecoration(
            color: colors.inspector,
            border: Border(bottom: BorderSide(color: colors.separator)),
          ),
          child: Row(
            children: [
              Expanded(
                child: Text(
                  e.name,
                  style: monoStyle(context, size: 11.5).copyWith(fontWeight: FontWeight.w600),
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                ),
              ),
              Text(formatBytes(e.size), style: small),
              IconButton(
                key: const ValueKey('files-preview-download'),
                tooltip: 'Download…',
                iconSize: 15,
                padding: EdgeInsets.zero,
                constraints: const BoxConstraints(minWidth: 26, minHeight: 26),
                onPressed: onDownload,
                icon: const Icon(Icons.download_outlined),
              ),
              IconButton(
                tooltip: 'Close preview',
                iconSize: 14,
                padding: EdgeInsets.zero,
                constraints: const BoxConstraints(minWidth: 26, minHeight: 26),
                onPressed: tab.closePreview,
                icon: const Icon(Icons.close),
              ),
            ],
          ),
        ),
        Expanded(child: body),
      ],
    );
  }
}

/// Uploads and downloads with bytes so far, cancel, and dismiss when done.
class _Transfers extends StatelessWidget {
  final FilesTab tab;
  const _Transfers({required this.tab});

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final colors = AppColors.of(context);
    final small = theme.textTheme.bodySmall?.copyWith(fontSize: 11);
    return Container(
      constraints: const BoxConstraints(maxHeight: 90),
      decoration: BoxDecoration(
        border: Border(top: BorderSide(color: colors.separator)),
      ),
      child: ListView(
        shrinkWrap: true,
        padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 2),
        children: [
          for (final tr in tab.transfers)
            SizedBox(
              height: 22,
              child: Row(
                children: [
                  Icon(tr.upload ? Icons.upload : Icons.download, size: 13, color: theme.hintColor),
                  const SizedBox(width: 6),
                  Expanded(
                    child: Text(
                      '${tr.label}  ·  ${formatBytes(tr.bytes)}${tr.total != null ? ' of ${formatBytes(tr.total)}' : ''}'
                      '${tr.cancelled
                          ? '  ·  cancelled'
                          : tr.error != null
                          ? '  ·  failed: ${tr.error}'
                          : tr.done
                          ? '  ·  done'
                          : ''}',
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: small?.copyWith(color: tr.error != null ? severityColor(context, Severity.error) : null),
                    ),
                  ),
                  if (tr.active && (tr.total ?? 0) > 0)
                    SizedBox(width: 80, child: LinearProgressIndicator(value: (tr.bytes / tr.total!).clamp(0, 1), minHeight: 3))
                  else if (tr.active)
                    const SizedBox(width: 80, child: LinearProgressIndicator(minHeight: 3)),
                  if (tr.savedTo != null && Platform.isMacOS)
                    TextButton(
                      onPressed: () => NativeFiles.reveal(tr.savedTo!),
                      child: Text(revealLabel, style: small),
                    ),
                  SizedBox(
                    width: 24,
                    child: IconButton(
                      tooltip: tr.active ? 'Cancel' : 'Dismiss',
                      iconSize: 13,
                      padding: EdgeInsets.zero,
                      onPressed: tr.active ? tr.cancel : () => tab.dismissTransfer(tr),
                      icon: Icon(tr.active ? Icons.stop_circle_outlined : Icons.close),
                    ),
                  ),
                ],
              ),
            ),
        ],
      ),
    );
  }
}
