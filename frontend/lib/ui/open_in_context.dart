/// "Open in other context…" for the inspector's ⋯ menu: pick a context,
/// switch to it and open the same kind, namespace and name there.
library;

import 'package:flutter/material.dart';
import 'package:provider/provider.dart';

import '../actions/actions.dart';
import '../api/client.dart';
import '../state/app_state.dart';
import 'context_badge.dart';

/// The menu entry, or none when there is no other context to go to.
List<ResourceAction> openInContextActions(AppState app, DetailTarget t) {
  if (app.contexts.length < 2) return const [];
  return [
    ResourceAction(
      id: 'open-in-context',
      label: 'Open in other context…',
      icon: Icons.swap_horiz,
      tooltip: 'Switch context and open this ${t.type.kind} there',
      run: (context) async {
        final other = await _pickContext(context, app);
        if (other == null || !context.mounted) return;
        await openInContext(context, app, t, other);
      },
    ),
  ];
}

Future<String?> _pickContext(BuildContext context, AppState app) => showDialog<String>(
      context: context,
      builder: (context) => SimpleDialog(
        title: const Text('Open in context'),
        children: [
          SizedBox(
            width: 380,
            height: (app.contexts.length * 40.0).clamp(80, 320),
            child: ListView(children: [
              for (final c in app.contexts)
                if (c.name != app.currentContext)
                  ListTile(
                    key: ValueKey('open-in-${c.name}'),
                    dense: true,
                    leading: NamedContextBadge(c.name, size: 18),
                    title: Text(c.name, maxLines: 1, overflow: TextOverflow.ellipsis),
                    onTap: () => Navigator.pop(context, c.name),
                  ),
            ]),
          ),
        ],
      ),
    );

/// Switches to [other], then opens [t] there. If the cluster doesn't serve
/// the kind or has no such object, it stays on the kind's table (when
/// served) and says so quietly.
Future<void> openInContext(BuildContext context, AppState app, DetailTarget t, String other) async {
  final messenger = ScaffoldMessenger.maybeOf(context);
  final api = context.read<ApiClient>();
  void say(String m) => messenger?.showSnackBar(SnackBar(content: Text(m)));
  await app.switchContext(other);
  if (app.error != null || app.loading) return;
  final type = app.types.where((x) => x.gk == t.type.gk).firstOrNull;
  if (type == null) return say("${t.type.kind} isn't served in $other");
  final namespace = type.namespaced ? t.namespace : null;
  if (type.namespaced && namespace != null && !app.namespaceScope.contains(namespace)) app.setNamespaceScope(NamespaceScope.single(namespace));
  app.selectType(type);
  try {
    final obj = await api.object(type.ref, namespace: namespace, name: t.name);
    app.openDetail(DetailTarget(type: type, name: t.name, namespace: namespace, seed: obj));
  } on ApiException catch (e) {
    say(e.status == 404 ? '${t.type.kind} ${t.name} isn\'t in $other' : e.message);
  } catch (e) {
    say('$e');
  }
}
