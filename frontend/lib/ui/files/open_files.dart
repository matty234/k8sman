import 'package:flutter/material.dart';
import 'package:provider/provider.dart';

import '../../actions/actions.dart';
import '../../api/client.dart';
import '../../api/models.dart';
import '../../panels/panel.dart';
import '../../state/app_state.dart';
import '../../state/log_dock.dart';
import '../../util/k8s.dart';
import '../terminal/open_terminal.dart';
import 'files_api.dart';
import 'files_tab.dart';

/// Action id for "Browse files" (pods; hidden on read-only contexts, where
/// exec is refused).
const String kBrowseFilesActionId = 'browse-files';

final Expando<FilesApi> _apis = Expando();
FilesApi filesApiFor(ApiClient api) => _apis[api] ??= FilesApi(api);

/// Opens (or focuses) the file browser for [container] of [pod] in the dock.
/// The browser runs commands in the container, so it is unavailable where
/// exec is: on read-only contexts.
FilesTab? openFiles(BuildContext context, {required String namespace, required String pod, required String container}) {
  final app = context.read<AppState>();
  if (app.readOnly) {
    ScaffoldMessenger.maybeOf(context)
        ?.showSnackBar(const SnackBar(content: Text('Browsing files runs commands in the container (exec), which is disabled on read-only contexts')));
    return null;
  }
  final dock = context.read<LogDock>();
  final id = filesTabId(app.currentContext, namespace, pod, container);
  for (final t in dock.tabs) {
    if (t is FilesTab && t.id == id) {
      dock.activate(t);
      return t;
    }
  }
  final tab = FilesTab(
    api: filesApiFor(context.read<ApiClient>()),
    target: FileTarget(context: app.currentContext, namespace: namespace, pod: pod, container: container),
  );
  dock.add(tab);
  return tab;
}

/// Opens the file browser in [pod], asking which container when several run.
Future<void> openPodFiles(BuildContext context, Json pod, {String? container}) async {
  final ns = dig<String>(pod, ['metadata', 'namespace']) ?? '';
  final name = dig<String>(pod, ['metadata', 'name']) ?? '';
  if (container == null) {
    final cs = terminalContainers(pod);
    if (cs.isEmpty) {
      ScaffoldMessenger.maybeOf(context)?.showSnackBar(SnackBar(content: Text('Pod $name has no running containers')));
      return;
    }
    container = cs.length == 1 ? cs.single.name : await pickContainer(context, pod, cs, verb: 'Browse files in', icon: Icons.folder_outlined);
    if (container == null || !context.mounted) return;
  }
  openFiles(context, namespace: ns, pod: name, container: container);
}

/// [openPodFiles] for a pod known by name (the palette).
Future<void> openPodFilesByName(BuildContext context, String namespace, String name) async {
  final messenger = ScaffoldMessenger.maybeOf(context);
  try {
    final pod = await context.read<ApiClient>().object(
      const ResourceRef(resource: 'pods'),
      namespace: namespace,
      name: name,
    );
    if (context.mounted) await openPodFiles(context, pod);
  } catch (e) {
    messenger?.showSnackBar(SnackBar(content: Text('Could not read pod $name: $e')));
  }
}

/// "Browse files" header and row-menu action for a Pod.
ResourceAction podFilesAction(PanelContext ctx) => ResourceAction(
  id: kBrowseFilesActionId,
  label: 'Browse files',
  icon: Icons.folder_outlined,
  tooltip: 'Browse, download and upload files in a container (bottom panel)',
  run: (context) => openPodFiles(context, ctx.object),
);
