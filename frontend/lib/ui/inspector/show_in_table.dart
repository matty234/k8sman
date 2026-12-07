import 'package:flutter/material.dart';
import 'package:provider/provider.dart';

import '../../state/app_state.dart';
import '../../util/k8s.dart';
import '../widgets/common.dart' show Hoverable;

/// A quiet "Show in Pods ›" at the end of a section header: takes the
/// section's whole set to the kind's table.
class ShowInLink extends StatelessWidget {
  final String label;
  final VoidCallback onTap;
  const ShowInLink(this.label, {super.key, required this.onTap});

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    return Hoverable(
      key: ValueKey('show-in-$label'),
      onTap: onTap,
      builder: (h) => Text(
        '$label ›',
        maxLines: 1,
        softWrap: false,
        style: theme.textTheme.bodySmall?.copyWith(color: h ? theme.colorScheme.primary : theme.hintColor),
      ),
    );
  }
}

/// A table filter for a workload's selector: its `matchLabels` as
/// `app=web tier=api` terms (expressions can't be written as a filter and
/// are left out). Null when there are no labels to filter by.
String? selectorFilter(dynamic selector) {
  final sel = asMap(selector);
  final labels = sel.containsKey('matchLabels') || sel.containsKey('matchExpressions') ? asMap(sel['matchLabels']) : sel;
  final terms = [for (final e in labels.entries) _term('${e.key}', '${e.value}')];
  return terms.isEmpty ? null : terms.join(' ');
}

String _term(String key, String value) => RegExp(r'\s').hasMatch(value) ? '$key="$value"' : '$key=$value';

/// A filter showing exactly the rows named [names].
String namesFilter(Iterable<String> names) => 'name=/^(${names.map(RegExp.escape).join('|')})\$/';

/// Opens the [kind] table in [namespace] (all, if null) with [filter], the
/// inspector tucked away.
void showInTable(BuildContext context, {String group = '', required String kind, String? namespace, String? filter}) {
  context.read<AppState>().showInTable(group, kind, scope: namespace == null ? null : NamespaceScope.single(namespace), filter: filter);
}
