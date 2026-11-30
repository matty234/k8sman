import 'package:flutter/material.dart';
import 'package:provider/provider.dart';

import '../../state/app_state.dart';
import '../../util/diff.dart';
import '../../util/k8s.dart' show Severity;
import '../detail/yaml_editor.dart' show DiffView;
import '../resource_nav.dart' show kindIconWidget;
import '../theme.dart';
import '../widgets/common.dart';
import 'history_api.dart';

/// Opens [c]'s object in the inspector at its History tab.
void openChange(BuildContext context, ObjectChange c) {
  final app = context.read<AppState>();
  final t = app.typeFor(c.group, c.kind);
  if (t == null) return;
  app.openDetail(DetailTarget(type: t, name: c.name, namespace: t.namespaced ? c.namespace : null), tab: DetailTab.history);
}

/// "14:02" today, else "3 Mar 14:02".
String clockTime(DateTime t) {
  final now = DateTime.now();
  String two(int n) => n.toString().padLeft(2, '0');
  final hm = '${two(t.hour)}:${two(t.minute)}';
  if (t.year == now.year && t.month == now.month && t.day == now.day) return hm;
  const months = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
  return '${t.day} ${months[t.month - 1]} $hm';
}

/// Changes, newest first: time, summary lines, who made it, and the changed
/// fields as a YAML diff on expanding.
class ChangeList extends StatefulWidget {
  final List<ObjectChange> changes;

  /// The inspected object: changes of anything else (what it owns) name
  /// their object.
  final ({String kind, String name})? subject;

  /// Every row names its object, which opens at its History tab (the
  /// Changes page).
  final bool showObject;
  final String emptyText;
  const ChangeList({super.key, required this.changes, this.subject, this.showObject = false, this.emptyText = 'No changes recorded.'});

  @override
  State<ChangeList> createState() => _ChangeListState();
}

class _ChangeListState extends State<ChangeList> {
  final _open = <int>{};
  static const _page = 100;
  int _limit = _page;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final changes = widget.changes;
    if (changes.isEmpty) return Padding(padding: const EdgeInsets.symmetric(vertical: 8), child: InlineMessage(widget.emptyText));
    final shown = changes.take(_limit).toList();
    return Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
      for (final c in shown) _row(context, c),
      if (shown.length < changes.length)
        Align(
          alignment: Alignment.centerLeft,
          child: TextButton(
            onPressed: () => setState(() => _limit += _page),
            child: Text('Show ${changes.length - shown.length} more', style: theme.textTheme.bodySmall?.copyWith(color: theme.colorScheme.primary)),
          ),
        ),
    ]);
  }

  Widget _row(BuildContext context, ObjectChange c) {
    final theme = Theme.of(context);
    final hint = theme.textTheme.labelSmall?.copyWith(color: theme.hintColor);
    final subject = widget.subject;
    final other = widget.showObject || (subject != null && !c.isOf(subject.kind, subject.name));
    final open = _open.contains(c.id);
    final who = c.manager.isEmpty ? null : (c.operation.isEmpty || c.operation == 'Update' ? c.manager : '${c.manager} (${c.operation})');
    final body = Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
      if (other) _ObjectLink(change: c),
      for (final s in c.summary)
        Text(s, style: theme.textTheme.bodySmall?.copyWith(fontWeight: c.type == 'Modified' ? null : FontWeight.w600)),
      Text(who == null ? clockTime(c.time) : '${clockTime(c.time)} · by $who', style: hint),
    ]);
    return Column(key: ValueKey('change-${c.id}'), crossAxisAlignment: CrossAxisAlignment.stretch, children: [
      Hoverable(
        onTap: c.hasDiff ? () => setState(() => open ? _open.remove(c.id) : _open.add(c.id)) : null,
        builder: (h) => Container(
          color: h ? AppColors.of(context).hover : null,
          padding: const EdgeInsets.symmetric(vertical: 6, horizontal: 4),
          child: Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
            SizedBox(
              width: 70,
              child: Tooltip(
                message: c.time.toString(),
                child: c.type == 'Modified'
                    ? AgeText(c.time.toUtc().toIso8601String(), suffix: ' ago', style: hint)
                    : StatusBadge(c.type == 'Added' ? 'Created' : 'Deleted', severity: c.type == 'Added' ? Severity.ok : Severity.error, dense: true),
              ),
            ),
            const SizedBox(width: 8),
            Expanded(child: body),
            if (c.hasDiff) Icon(open ? Icons.expand_less : Icons.expand_more, size: 16, color: theme.hintColor),
          ]),
        ),
      ),
      if (open)
        Padding(
          padding: const EdgeInsets.fromLTRB(78, 2, 0, 8),
          child: DiffView(lines: diffLines(c.before, c.after), shrinkWrap: true, maxRows: 80),
        ),
    ]);
  }
}

/// The object a change is of, as a link to its History tab.
class _ObjectLink extends StatelessWidget {
  final ObjectChange change;
  const _ObjectLink({required this.change});

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final c = change;
    final type = context.read<AppState>().typeFor(c.group, c.kind);
    final style = theme.textTheme.bodySmall?.copyWith(color: theme.colorScheme.primary, fontWeight: FontWeight.w600);
    final label = '${c.kind} ${c.namespace != null && c.namespace!.isNotEmpty ? '${c.namespace}/' : ''}${c.name}';
    return Tooltip(
      message: 'Open ${c.kind} ${c.name} at its history',
      waitDuration: const Duration(milliseconds: 500),
      child: Hoverable(
        onTap: type == null ? null : () => openChange(context, c),
        builder: (h) => Row(mainAxisSize: MainAxisSize.min, children: [
          if (type != null) ...[kindIconWidget(type, size: 12, color: theme.hintColor), const SizedBox(width: 4)],
          Flexible(
            child: Text(label,
                maxLines: 1, overflow: TextOverflow.ellipsis, style: style?.copyWith(decoration: h ? TextDecoration.underline : null, decorationColor: style.color)),
          ),
        ]),
      ),
    );
  }
}
