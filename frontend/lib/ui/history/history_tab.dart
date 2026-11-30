import 'package:flutter/material.dart';
import 'package:provider/provider.dart';

import '../../api/client.dart';
import '../../state/app_state.dart';
import '../../state/poller.dart';
import '../widgets/common.dart';
import '../widgets/editorial.dart';
import 'change_list.dart';
import 'history_api.dart';

/// The inspector's History tab: what changed in the object (and, for a
/// namespaced object, in what it controls, e.g. a Deployment's ReplicaSets
/// and Pods) while k8sman was watching it.
class HistoryTab extends StatefulWidget {
  final DetailTarget target;
  final HistoryApi? source;
  const HistoryTab({super.key, required this.target, this.source});

  @override
  State<HistoryTab> createState() => _HistoryTabState();
}

class _HistoryTabState extends State<HistoryTab> with PollingState {
  late final HistoryApi _api = widget.source ?? HistoryApi(context.read<ApiClient>());
  ObjectHistory? _data;
  Object? _error;
  bool _loading = false;
  bool _owned = true;

  @override
  void initState() {
    super.initState();
    poll(const Duration(seconds: 10), () async {
      await _refresh();
      return _error == null;
    });
    WidgetsBinding.instance.addPostFrameCallback((_) => _refresh());
  }

  Future<void> _refresh() async {
    if (_loading || !mounted) return;
    final t = widget.target;
    setState(() => _loading = true);
    try {
      final d = await _api.object(t.type.ref, namespace: t.namespace, name: t.name, children: t.namespace != null);
      if (!mounted) return;
      setState(() => (_data = d, _error = null, _loading = false));
    } catch (e) {
      if (!mounted) return;
      setState(() => (_error = e, _loading = false));
    }
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final t = widget.target;
    final data = _data;
    final hint = theme.textTheme.bodySmall?.copyWith(color: theme.hintColor);
    final hasOwned = data != null && data.items.any((c) => !c.isOf(t.type.kind, t.name));
    final items = data == null ? const <ObjectChange>[] : [for (final c in data.items) if (_owned || c.isOf(t.type.kind, t.name)) c];
    return PageScroll(padding: const EdgeInsets.fromLTRB(12, 8, 12, 24), children: [
      Row(children: [
        Expanded(
          child: data == null
              ? const SizedBox.shrink()
              : data.recording
                  ? Tooltip(
                      message: 'k8sman records changes to kinds it is already watching, in memory, for this context only.',
                      child: Text('Recording since ${clockTime(data.since!)}', style: hint),
                    )
                  : const SizedBox.shrink(),
        ),
        if (hasOwned)
          FilterChip(
            key: const ValueKey('history-owned'),
            visualDensity: VisualDensity.compact,
            label: Text('Owned objects', style: theme.textTheme.labelSmall),
            selected: _owned,
            onSelected: (v) => setState(() => _owned = v),
          ),
        if (_loading) const Padding(padding: EdgeInsets.symmetric(horizontal: 8), child: SizedBox(width: 12, height: 12, child: CircularProgressIndicator(strokeWidth: 1.5))),
        IconButton(tooltip: 'Refresh', icon: const Icon(Icons.refresh, size: 18), onPressed: _loading ? null : _refresh),
      ]),
      if (data != null && !data.recording)
        Padding(
          padding: const EdgeInsets.only(bottom: 8),
          child: InlineMessage(
            "Not recording: k8sman isn't watching ${t.type.kind}s here right now. It records changes only for kinds it is already watching "
            '(open tables, pages and the inspector), from when the watch started, so history may have gaps.',
          ),
        ),
      if (_error != null && data == null)
        InlineMessage('$_error', isError: true)
      else if (data == null)
        const SectionSpinner(size: 14, strokeWidth: 1.5)
      else
        ChangeList(
          changes: items,
          subject: (kind: t.type.kind, name: t.name),
          emptyText: data.recording ? 'No changes since ${clockTime(data.since!)}.' : 'No changes recorded.',
        ),
    ]);
  }
}
