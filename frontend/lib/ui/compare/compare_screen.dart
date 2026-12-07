/// Compare two objects: a read-only diff of their YAML with what differs
/// between any two copies left out (status, managedFields, resourceVersion,
/// uid, creationTimestamp, generation, the last-applied annotation).
library;

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:provider/provider.dart';

import '../../actions/bulk.dart';
import '../../api/client.dart';
import '../../api/models.dart';
import '../../app/window_chrome.dart';
import '../../state/app_state.dart';
import '../../state/table_controller.dart';
import '../../util/diff.dart';
import '../../util/k8s.dart';
import '../../util/yaml_emit.dart';
import '../detail/yaml_editor.dart' show DiffView;
import '../palette/palette_items.dart';
import '../theme.dart';
import '../widgets/common.dart';

const _lastApplied = 'kubectl.kubernetes.io/last-applied-configuration';

/// A copy of [object] without what always differs or doesn't describe the
/// object: `status`, and in `metadata` managedFields, resourceVersion, uid,
/// creationTimestamp, generation and the last-applied annotation (an
/// annotations map left empty goes too).
Json normalizeForCompare(Json object) {
  final o = Map<String, dynamic>.from(object)..remove('status');
  final meta = o['metadata'];
  if (meta is Map) {
    final m = Map<String, dynamic>.from(meta);
    for (final k in const ['managedFields', 'resourceVersion', 'uid', 'creationTimestamp', 'generation', 'selfLink']) {
      m.remove(k);
    }
    final a = m['annotations'];
    if (a is Map) {
      final annotations = Map<String, dynamic>.from(a)..remove(_lastApplied);
      if (annotations.isEmpty) {
        m.remove('annotations');
      } else {
        m['annotations'] = annotations;
      }
    }
    o['metadata'] = m;
  }
  return o;
}

String _label(BulkTarget t) => t.namespace == null ? t.name : '${t.namespace}/${t.name}';

Future<String> _yamlOf(ApiClient api, BulkTarget t) async =>
    toYaml(normalizeForCompare(await api.object(t.type.ref, namespace: t.namespace, name: t.name)));

/// Opens the full-window comparison of two objects of one kind.
Future<void> openCompare(BuildContext context, BulkTarget a, BulkTarget b) {
  final api = context.read<ApiClient>();
  return Navigator.of(context).push(PageRouteBuilder<void>(
    // Full-window and instant, like the YAML editor.
    pageBuilder: (_, _, _) => CompareScreen(
      kind: a.type.kind,
      left: _label(a),
      right: _label(b),
      load: () async => [await _yamlOf(api, a), await _yamlOf(api, b)],
    ),
    transitionDuration: Duration.zero,
    reverseTransitionDuration: Duration.zero,
  ));
}

/// The palette's "Compare" for the table's two selected rows; null with any
/// other number of rows selected.
PaletteItem? comparePaletteItem(BuildContext context, TableController tc) {
  final rows = tc.selectedRows;
  if (rows.length != 2) return null;
  final targets = [for (final r in rows) BulkTarget.fromRow(tc.type, r)];
  return PaletteItem(
    group: PaletteGroup.actions,
    title: 'Compare ${targets[0].name} with ${targets[1].name}',
    typeLabel: 'Action',
    icon: (c) => Icon(Icons.compare_arrows, size: 15, color: c),
    aliases: const ['compare', 'diff'],
    run: () => openCompare(context, targets[0], targets[1]),
  );
}

class CompareScreen extends StatefulWidget {
  final String kind;

  /// The two objects' names (the first is what the diff starts from).
  final String left;
  final String right;

  /// Their normalised YAML: [left's, right's].
  final Future<List<String>> Function() load;
  const CompareScreen({super.key, required this.kind, required this.left, required this.right, required this.load});

  @override
  State<CompareScreen> createState() => _CompareScreenState();
}

class _CompareScreenState extends State<CompareScreen> {
  List<DiffLine>? _lines;
  String? _error;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    try {
      final y = await widget.load();
      if (mounted) setState(() => _lines = diffLines(y[0], y[1]));
    } catch (e) {
      if (mounted) setState(() => _error = e is ApiException ? e.message : '$e');
    }
  }

  void _close() => Navigator.of(context).maybePop();

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final app = context.watch<AppState>();
    final lead = nativeMacChrome && !WindowChromeScope.isFullScreen(context) ? 78.0 : 10.0;
    final lines = _lines;
    final changed = lines == null ? 0 : lines.where((l) => l.op != DiffOp.same).length;
    return CallbackShortcuts(
      bindings: {const SingleActivator(LogicalKeyboardKey.escape): _close},
      child: Focus(
        autofocus: true,
        child: Scaffold(
          backgroundColor: theme.colorScheme.surface,
          body: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
            WindowDragArea(
              child: SizedBox(
                height: toolbarRowHeight(context),
                child: Padding(
                  padding: EdgeInsets.fromLTRB(lead, 0, 12, 0),
                  child: Row(children: [
                    IconButton(tooltip: 'Close (Esc)', icon: const Icon(Icons.close, size: 18), onPressed: _close),
                    const SizedBox(width: 4),
                    Flexible(child: Text('Compare ${widget.kind}s', maxLines: 1, overflow: TextOverflow.ellipsis, style: theme.textTheme.titleLarge)),
                    const SizedBox(width: 12),
                    Text(app.currentContext, maxLines: 1, overflow: TextOverflow.ellipsis, style: theme.textTheme.bodySmall?.copyWith(color: theme.hintColor)),
                    const Spacer(),
                    if (lines != null)
                      Text(
                        changed == 0 ? 'No differences' : '$changed ${changed == 1 ? 'line differs' : 'lines differ'}',
                        style: theme.textTheme.bodySmall?.copyWith(color: theme.hintColor),
                      ),
                  ]),
                ),
              ),
            ),
            const Divider(),
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 8, 16, 8),
              child: Row(children: [
                Expanded(child: _Name(widget.left, severityColor(context, Severity.error), '−')),
                const SizedBox(width: 16),
                Expanded(child: _Name(widget.right, severityColor(context, Severity.ok), '+')),
              ]),
            ),
            const Divider(),
            Expanded(
              child: _error != null
                  ? Center(child: Padding(padding: const EdgeInsets.all(24), child: InlineMessage(_error!, isError: true)))
                  : lines == null
                      ? const Center(child: CircularProgressIndicator())
                      : Padding(padding: const EdgeInsets.fromLTRB(8, 0, 10, 8), child: DiffView(lines: lines)),
            ),
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 4, 16, 8),
              child: Text(
                'Read-only. Status, managedFields, resourceVersion, uid, creationTimestamp, generation and the last-applied annotation are left out.',
                style: theme.textTheme.bodySmall?.copyWith(color: theme.hintColor),
              ),
            ),
          ]),
        ),
      ),
    );
  }
}

class _Name extends StatelessWidget {
  final String name;
  final Color color;
  final String sign;
  const _Name(this.name, this.color, this.sign);

  @override
  Widget build(BuildContext context) => Row(children: [
        Container(
          width: 18,
          height: 18,
          alignment: Alignment.center,
          decoration: BoxDecoration(color: color.withValues(alpha: 0.16), borderRadius: BorderRadius.circular(4)),
          child: Text(sign, style: TextStyle(color: color, fontWeight: FontWeight.w700, fontSize: 12, height: 1)),
        ),
        const SizedBox(width: 8),
        Expanded(child: Tooltip(message: name, child: Text(name, maxLines: 1, overflow: TextOverflow.ellipsis, style: monoStyle(context, size: 12.5)))),
      ]);
}
