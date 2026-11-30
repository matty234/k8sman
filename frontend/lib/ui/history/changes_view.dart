import 'dart:async';

import 'package:flutter/material.dart';
import 'package:provider/provider.dart';

import '../../api/client.dart';
import '../../state/app_state.dart';
import '../../state/poller.dart';
import '../widgets/common.dart';
import '../widgets/editorial.dart';
import '../widgets/namespace_picker.dart';
import 'change_list.dart';
import 'history_api.dart';

/// The Changes page: what changed recently across the cluster (or the
/// page's namespace scope), newest first, in the kinds k8sman is watching.
/// An entry opens its object at the inspector's History tab.
class ChangesView extends StatefulWidget {
  final HistoryApi? source;
  final Duration interval;
  const ChangesView({super.key, this.source, this.interval = const Duration(seconds: 10)});

  @override
  State<ChangesView> createState() => _ChangesViewState();
}

class _ChangesViewState extends State<ChangesView> with PollingState {
  late final HistoryApi _api = widget.source ?? HistoryApi(context.read<ApiClient>());
  NamespaceScope _ns = PageScope.of('changes');
  ChangeFeed? _data;
  Object? _error;
  bool _loading = false;
  DateTime? _updatedAt;
  int _seq = 0;

  /// Kinds (group/Kind) shown; empty = all.
  final _kinds = <String>{};

  @override
  void initState() {
    super.initState();
    poll(widget.interval, () async {
      if (!_loading && mounted) await _refresh();
      return _error == null;
    });
    scheduleMicrotask(() => mounted ? _refresh() : null);
  }

  Future<void> _refresh() async {
    final seq = ++_seq;
    setState(() => _loading = true);
    try {
      final d = await _api.feed(scope: _ns, limit: 1000);
      if (!mounted || seq != _seq) return;
      setState(() => (_data = d, _error = null, _loading = false, _updatedAt = DateTime.now()));
    } catch (e) {
      if (!mounted || seq != _seq) return;
      setState(() => (_error = e, _loading = false));
    }
  }

  @override
  Widget build(BuildContext context) {
    final header = PageHeader(
      title: 'Changes',
      subtitle: PageScopePicker(
        value: _ns,
        onChanged: (ns) {
          if (ns == _ns) return;
          PageScope.set('changes', ns);
          setState(() => (_ns = ns, _data = null));
          _refresh();
        },
      ),
      actions: [
        if (_loading) const SizedBox(width: 12, height: 12, child: CircularProgressIndicator(strokeWidth: 1.5)),
        if (_updatedAt != null) AgeText(_updatedAt!.toUtc().toIso8601String(), suffix: ' ago'),
        IconButton(tooltip: 'Refresh', iconSize: 18, visualDensity: VisualDensity.compact, icon: const Icon(Icons.refresh), onPressed: _loading ? null : _refresh),
      ],
    );
    final data = _data;
    return Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
      header,
      const Divider(),
      Expanded(
        child: data == null
            ? (_error == null ? const Center(child: CircularProgressIndicator()) : LoadFailure(_error!, title: "Couldn't load changes", onRetry: _refresh))
            : PageScroll(padding: const EdgeInsets.fromLTRB(24, 16, 24, 28), children: _body(context, data)),
      ),
    ]);
  }

  List<Widget> _body(BuildContext context, ChangeFeed data) {
    final theme = Theme.of(context);
    final app = context.read<AppState>();
    final hint = theme.textTheme.bodySmall?.copyWith(color: theme.hintColor);
    // Kinds being recorded, by name, and since when (the earliest watch).
    final kinds = <String>{};
    DateTime? since;
    for (final r in data.recording) {
      kinds.add(app.typeForResource(r.group, r.resource)?.kind ?? r.resource);
      if (since == null || r.since.isBefore(since)) since = r.since;
    }
    final sorted = kinds.toList()..sort();
    final present = <String, String>{for (final c in data.items) '${c.group}/${c.kind}': c.kind};
    final items = _kinds.isEmpty ? data.items : [for (final c in data.items) if (_kinds.contains('${c.group}/${c.kind}')) c];
    return [
      if (_error != null) ...[ErrorNotice(_error!, title: 'Refresh failed', note: 'Showing the last result.', onRetry: _refresh), const SizedBox(height: 12)],
      Tooltip(
        message: sorted.isEmpty ? '' : 'Recording: ${sorted.join(', ')}',
        child: Text(
          sorted.isEmpty
              ? 'Not recording anything yet: k8sman records changes to the kinds it is already watching (open tables, pages and the inspector).'
              : 'Recording changes to ${sorted.length == 1 ? sorted.single : '${sorted.length} kinds'} since ${clockTime(since!)}. '
                  'Only kinds k8sman is already watching are recorded, from when the watch started; nothing is kept after you switch context or quit.',
          style: hint,
        ),
      ),
      if (present.length > 1)
        Padding(
          padding: const EdgeInsets.only(top: 12),
          child: Wrap(spacing: 6, runSpacing: 6, children: [
            for (final e in (present.entries.toList()..sort((a, b) => a.value.compareTo(b.value))))
              FilterChip(
                key: ValueKey('changes-kind-${e.key}'),
                visualDensity: VisualDensity.compact,
                label: Text(e.value, style: theme.textTheme.labelSmall),
                selected: _kinds.contains(e.key),
                onSelected: (v) => setState(() => v ? _kinds.add(e.key) : _kinds.remove(e.key)),
              ),
          ]),
        ),
      EditorialSection(
        title: 'Recent changes',
        collapsible: false,
        top: 16,
        trailing: Text('${items.length}', style: hint),
        child: ChangeList(changes: items, showObject: true, emptyText: 'No changes recorded yet.'),
      ),
    ];
  }
}
