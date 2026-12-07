import 'package:flutter/material.dart';
import 'package:provider/provider.dart';

import '../modules/modules.dart' show pageFor;
import '../state/app_state.dart';
import '../state/nav_history.dart';
import 'keys.dart';
import 'resource_nav.dart' show kindIconWidget;
import 'widgets/context_menu.dart';

/// Finder-style ‹ › at the left of the page / table toolbar: back and
/// forward through [AppState.history] (pages, tables and the objects opened
/// in the inspector). Right-click either for the places it would walk
/// through, then recently inspected objects.
class NavButtons extends StatelessWidget {
  const NavButtons({super.key});

  @override
  Widget build(BuildContext context) {
    // Pages are sometimes built on their own (tests, previews): no app, no buttons.
    final app = Provider.of<AppState?>(context);
    if (app == null) return const SizedBox.shrink();
    final hint = Theme.of(context).hintColor;
    Widget button({required bool back}) {
      final enabled = back ? app.canNavBack : app.canNavForward;
      return GestureDetector(
        onSecondaryTapUp: (d) => showNavMenu(context, app, d.globalPosition, back: back),
        child: IconButton(
          key: ValueKey(back ? 'nav-back' : 'nav-forward'),
          tooltip: back ? 'Back (${shortcutLabel('[')})' : 'Forward (${shortcutLabel(']')})',
          color: hint,
          icon: Icon(back ? Icons.chevron_left_rounded : Icons.chevron_right_rounded, size: 20),
          onPressed: enabled ? (back ? app.navBack : app.navForward) : null,
        ),
      );
    }

    return Row(mainAxisSize: MainAxisSize.min, children: [button(back: true), button(back: false)]);
  }
}

/// The right-click menu of a ‹ or › button: the history entries that way
/// (nearest first), then recently inspected objects not among them.
Future<void> showNavMenu(BuildContext context, AppState app, Offset at, {required bool back}) async {
  final h = app.history;
  final entries = h.entries;
  final steps = <(int, NavLocation)>[
    if (back)
      for (var i = h.index - 1; i >= 0 && h.index - i <= 12; i--) (i, entries[i])
    else
      for (var i = h.index + 1; i < entries.length && i - h.index <= 12; i++) (i, entries[i]),
  ];
  final shown = {for (final s in steps) s.$2.detail, app.detail};
  final recent = [for (final t in app.recentDetails) if (!shown.contains(t)) t].take(8).toList();
  if (steps.isEmpty && recent.isEmpty) return;
  final items = <PopupMenuEntry<VoidCallback>>[
    for (final (i, l) in steps) _placeItem(() => app.navTo(i), l, app),
    if (recent.isNotEmpty) ...[
      if (steps.isNotEmpty) const PopupMenuDivider(height: 9),
      const PopupMenuItem<VoidCallback>(enabled: false, height: 24, child: _MenuHeader('Recently Inspected')),
      for (final t in recent) _objectItem(() => app.openDetail(t), t),
    ],
  ];
  final chosen = await showContextMenuAt<VoidCallback>(context, at, items, constraints: const BoxConstraints(minWidth: 220, maxWidth: 360));
  chosen?.call();
}

/// A short name for a history entry: the object, else the table or page.
String navLocationLabel(NavLocation l, AppState app) {
  if (l.detail case final d?) return '${d.type.kind} ${d.name}';
  if (l.view == MainView.resources) {
    final view = l.viewId == null ? null : app.savedViews.where((v) => v.id == l.viewId).firstOrNull;
    return view?.name ?? l.type?.kind ?? 'Resources';
  }
  return pageFor(l.view)?.label ?? l.view.name;
}

PopupMenuItem<VoidCallback> _placeItem(VoidCallback run, NavLocation l, AppState app) => PopupMenuItem(
      value: run,
      height: 30,
      child: Builder(builder: (context) {
        final theme = Theme.of(context);
        final hint = theme.hintColor;
        final d = l.detail;
        final icon = d != null
            ? kindIconWidget(d.type, size: 14, color: hint)
            : l.view == MainView.resources && l.type != null
                ? kindIconWidget(l.type!, size: 14, color: hint)
                : Icon(pageFor(l.view)?.icon ?? Icons.circle_outlined, size: 14, color: hint);
        return _row(theme, icon, d?.name ?? navLocationLabel(l, app), d?.type.kind);
      }),
    );

PopupMenuItem<VoidCallback> _objectItem(VoidCallback run, DetailTarget t) => PopupMenuItem(
      value: run,
      height: 30,
      child: Builder(builder: (context) {
        final theme = Theme.of(context);
        return _row(theme, kindIconWidget(t.type, size: 14, color: theme.hintColor), t.name, t.type.kind);
      }),
    );

Widget _row(ThemeData theme, Widget icon, String title, String? detail) => Row(children: [
      SizedBox(width: 16, child: Center(child: icon)),
      const SizedBox(width: 10),
      Flexible(child: Text(title, maxLines: 1, overflow: TextOverflow.ellipsis, style: theme.textTheme.bodyMedium)),
      if (detail != null) ...[
        const SizedBox(width: 8),
        Text(detail, maxLines: 1, style: theme.textTheme.bodySmall?.copyWith(color: theme.hintColor)),
      ],
    ]);

class _MenuHeader extends StatelessWidget {
  final String text;
  const _MenuHeader(this.text);

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    return Text(text, style: theme.textTheme.labelSmall?.copyWith(color: theme.hintColor));
  }
}
