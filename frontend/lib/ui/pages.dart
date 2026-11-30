import 'package:flutter/material.dart';

import '../state/app_state.dart';
import 'access/access_view.dart';
import 'alerts/alerts_view.dart';
import 'history/changes_view.dart';
import 'nodes/nodes_view.dart';
import 'overview/overview_view.dart';
import 'portforward/portforward_view.dart';
import 'security/security_view.dart';
import 'settings/settings_page.dart';

/// A page of the main area: its sidebar entry, palette entry and content.
/// Core pages are [corePages]; integration modules add their own (see
/// lib/modules/module.dart).
@immutable
class AppPage {
  final MainView view;
  final IconData icon;
  final String label;
  final WidgetBuilder builder;

  /// Names `:name` goes to the page by (command mode in the palette).
  final List<String> commands;

  /// False for pages that live in the bottom dock (Alerts, Port Forwards):
  /// they are in the palette but not in the sidebar.
  final bool inSidebar;

  /// The page this one follows in the default order (null = at the end).
  final MainView? after;

  /// Starts folded under "More" in the default sidebar layout.
  final bool underMore;

  /// Wraps the page's sidebar row, e.g. to show it only on clusters that
  /// have GPUs. [navNote] explains it in Customise Sidebar.
  final Widget Function(Widget navItem)? navGate;
  final String? navNote;

  /// Kinds (`group/Kind`) this page is the home of: the sidebar lists the
  /// page instead of the kind, and choosing the kind anywhere (the palette,
  /// `:` commands, links) opens the page. The page shows the kind's table
  /// as its Table mode (see [AppState.setPageMode] and [PageModeSwitch]).
  final List<String> homeFor;

  const AppPage({
    required this.view,
    required this.icon,
    required this.label,
    required this.builder,
    this.commands = const [],
    this.inSidebar = true,
    this.after,
    this.underMore = false,
    this.navGate,
    this.navNote,
    this.homeFor = const [],
  });
}

/// The core pages, in order. (The resource tables, [MainView.resources],
/// are the shell's own.)
final corePages = <AppPage>[
  AppPage(view: MainView.overview, icon: Icons.space_dashboard_outlined, label: 'Overview', commands: const ['overview'], builder: (_) => const OverviewView()),
  AppPage(
      view: MainView.alerts, icon: Icons.notifications_none, label: 'Alerts', commands: const ['alerts'], inSidebar: false, builder: (_) => const AlertsView()),
  AppPage(view: MainView.nodes, icon: Icons.dns_outlined, label: 'Nodes', commands: const ['nodes'], homeFor: const ['/Node'], builder: (_) => const NodesView()),
  AppPage(view: MainView.security, icon: Icons.shield_outlined, label: 'Security', commands: const ['security'], builder: (_) => const SecurityView()),
  AppPage(view: MainView.access, icon: Icons.manage_accounts_outlined, label: 'Access', commands: const ['access', 'rbac'], builder: (_) => const AccessView()),
  // What changed recently, from the watches k8sman runs (see history/).
  AppPage(
      view: MainView.changes, icon: Icons.history, label: 'Changes', commands: const ['changes', 'history'], underMore: true, builder: (_) => const ChangesView()),
  AppPage(
    view: MainView.portForwards,
    icon: Icons.swap_horiz,
    label: 'Port Forwards',
    commands: const ['pf', 'forwards', 'portforwards', 'port-forwards'],
    inSidebar: false,
    builder: (_) => const PortForwardView(),
  ),
  // The gear at the bottom of the sidebar, ⌘, and "Settings…" open it; the
  // palette lists it as an action (see palette_sources.dart).
  AppPage(view: MainView.settings, icon: Icons.settings_outlined, label: 'Settings', inSidebar: false, builder: (_) => const SettingsPage()),
];
