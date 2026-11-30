import 'dart:async';
import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:http/http.dart' as http;
import 'package:provider/provider.dart';

import '../../actions/actions.dart';
import '../../api/backend_http.dart' show throwIfFailed;
import '../../api/client.dart';
import '../../api/models.dart';
import '../../state/app_state.dart';
import '../../panels/panel.dart' show PanelContext;
import '../../state/log_dock.dart';
import '../../util/k8s.dart';
import '../terminal/exec_protocol.dart';
import '../terminal/terminal_tab.dart';
import '../theme.dart';

/// Defaults for node shells; the image is remembered for the session.
abstract final class NodeShellSettings {
  static const defaultImage = 'busybox:1.37';
  static const defaultNamespace = 'default';
  static String image = defaultImage;
}

/// Node shells are Linux only.
bool nodeIsWindows(Json node) =>
    dig<String>(node, ['metadata', 'labels', 'kubernetes.io/os']) == 'windows';

/// The exec command for a shell in the node's own root filesystem: `chroot
/// /host` into the host's bash or sh, staying in the container (with the
/// host at /host) when the host has no shell.
const List<String> nodeShellChrootCommand = [
  '/bin/sh',
  '-c',
  r'''case "$TERM" in ""|dumb|xterm) export TERM=xterm-256color;; esac; '''
      r'''if chroot /host /bin/sh -c true 2>/dev/null; then '''
      r'''exec chroot /host /bin/sh -c 'if command -v bash >/dev/null 2>&1; then exec bash; else exec sh; fi'; fi; '''
      r'''echo "k8sman: no shell on the host; staying in the container (host filesystem at /host)"; exec sh''',
];

/// A started node-shell pod.
class NodeShellPod {
  final String name, namespace, container;
  final int cleaned;
  const NodeShellPod(this.name, this.namespace, this.container, this.cleaned);
}

/// `POST/DELETE /api/node-shell` (see API.md).
class NodeShellApi {
  final ApiClient api;
  NodeShellApi(this.api);

  Uri _uri([Map<String, String>? query]) =>
      api.base.replace(path: '/api/node-shell', queryParameters: query);

  /// Creates the pod and waits for it to run. Completing [abort] cancels the
  /// request; the backend then deletes the pod.
  Future<NodeShellPod> create({
    required String node,
    required String namespace,
    required String image,
    required List<String> keep,
    Future<void>? abort,
  }) async {
    final client = http.Client();
    try {
      final req = http.AbortableRequest('POST', _uri(), abortTrigger: abort)
        ..headers.addAll({
          ...api.authHeaders,
          'Content-Type': 'application/json',
        })
        ..body = jsonEncode({
          'node': node,
          'namespace': namespace,
          'image': image,
          'keep': keep,
        });
      final res = await http.Response.fromStream(await client.send(req));
      throwIfFailed(res);
      final j = jsonDecode(res.body) as Map;
      return NodeShellPod(
        '${j['name']}',
        '${j['namespace']}',
        '${j['container']}',
        (j['cleaned'] as num?)?.toInt() ?? 0,
      );
    } finally {
      client.close();
    }
  }

  Future<void> delete(String namespace, String name) async {
    final client = http.Client();
    try {
      final res = await client.delete(
        _uri({'namespace': namespace, 'name': name}),
        headers: {...api.authHeaders, 'Content-Type': 'application/json'},
      );
      throwIfFailed(res);
    } finally {
      client.close();
    }
  }
}

class _NodeShellChoice {
  String namespace = NodeShellSettings.defaultNamespace;
  String image = NodeShellSettings.image;
  bool chroot = true;
}

/// "Node shell…": confirms, creates a privileged pod on [node] (like
/// `kubectl debug node/<n> -it --profile=sysadmin`) and opens a terminal tab
/// in it. The pod is deleted when the shell exits or the tab closes; pods
/// left behind by earlier sessions are deleted first.
Future<void> openNodeShell(
  BuildContext context,
  String node, {
  Json? nodeObject,
}) async {
  final app = context.read<AppState>();
  final api = context.read<ApiClient>();
  final dock = context.read<LogDock>();
  final messenger = ScaffoldMessenger.maybeOf(context);
  if (app.readOnly) {
    messenger?.showSnackBar(
      const SnackBar(
        content: Text('Node shells are disabled in read-only mode'),
      ),
    );
    return;
  }
  var obj = nodeObject;
  if (obj == null) {
    try {
      obj = await api.object(const ResourceRef(resource: 'nodes'), name: node);
    } catch (_) {}
    if (!context.mounted) return;
  }
  if (obj != null && nodeIsWindows(obj)) {
    messenger?.showSnackBar(
      const SnackBar(
        content: Text('Node shells are Linux only; this node runs Windows'),
      ),
    );
    return;
  }

  final choice = _NodeShellChoice();
  final ok = await confirmAction(
    context,
    title: 'Open a shell on node $node?',
    message:
        'Creates a privileged pod on $node with host PID, network and IPC and the node\'s root filesystem at /host '
        '(like kubectl debug node/$node -it --profile=sysadmin). The pod is deleted when the tab closes.\n\n'
        'Any other k8sman node-shell pods that no open tab owns are deleted too.',
    kubeContext: app.currentContext,
    objectName: node,
    destructive: true,
    confirmLabel: 'Open shell',
    extra: _NodeShellOptions(choice: choice),
  );
  if (ok != true || !context.mounted) return;
  final namespace = choice.namespace.trim().isEmpty
      ? NodeShellSettings.defaultNamespace
      : choice.namespace.trim();
  final image = choice.image.trim().isEmpty
      ? NodeShellSettings.defaultImage
      : choice.image.trim();
  NodeShellSettings.image = image;

  final keep = [
    for (final t in dock.tabs.whereType<TerminalTab>())
      if (t.nodeShellNode != null) '${t.namespace}/${t.pod}',
  ];
  final nodeApi = NodeShellApi(api);
  final abort = Completer<void>();
  unawaited(
    showDialog<void>(
      context: context,
      barrierDismissible: false,
      builder: (_) => AlertDialog(
        title: Text('Starting shell on $node'),
        content: Row(
          children: [
            const SizedBox(
              width: 20,
              height: 20,
              child: CircularProgressIndicator(strokeWidth: 2),
            ),
            const SizedBox(width: 14),
            Expanded(
              child: Text('Creating pod in $namespace and pulling $image…'),
            ),
          ],
        ),
        actions: [
          TextButton(
            onPressed: () {
              if (!abort.isCompleted) abort.complete();
              Navigator.of(context, rootNavigator: true).pop();
            },
            child: const Text('Cancel'),
          ),
        ],
      ),
    ),
  );
  NodeShellPod? pod;
  String? error;
  try {
    pod = await nodeApi.create(
      node: node,
      namespace: namespace,
      image: image,
      keep: keep,
      abort: abort.future,
    );
  } on http.RequestAbortedException {
    return; // cancelled: the dialog is already closed
  } on ApiException catch (e) {
    error = e.message;
  } catch (e) {
    error = '$e';
  }
  if (abort.isCompleted) return;
  abort.complete();
  if (context.mounted) Navigator.of(context, rootNavigator: true).pop();
  if (!context.mounted) {
    if (pod != null) {
      unawaited(nodeApi.delete(pod.namespace, pod.name).catchError((_) {}));
    }
    return;
  }
  if (pod == null) {
    showActionError(context, 'Could not start a shell on $node: $error');
    return;
  }
  final started = pod;
  final tab =
      TerminalTab(
          transport: execTransportFor(api),
          request: ExecRequest(
            namespace: started.namespace,
            pod: started.name,
            container: started.container,
            command: choice.chroot ? nodeShellChrootCommand : null,
          ),
        )
        ..nodeShellNode = node
        ..onClosed = () =>
            nodeApi.delete(started.namespace, started.name).catchError((_) {});
  dock.add(tab);
  if (started.cleaned > 0) {
    messenger?.showSnackBar(
      SnackBar(
        content: Text(
          'Deleted ${started.cleaned} leftover node-shell pod${started.cleaned == 1 ? '' : 's'}',
        ),
      ),
    );
  }
}

/// "Node shell…" header / row action for a Node.
ResourceAction nodeShellAction(PanelContext ctx) => ResourceAction(
  id: 'node-shell',
  label: 'Node shell…',
  icon: Icons.terminal,
  tooltip: 'Open a root shell on the node (privileged pod, bottom panel)',
  run: (context) => openNodeShell(context, ctx.name, nodeObject: ctx.object),
);

class _NodeShellOptions extends StatefulWidget {
  final _NodeShellChoice choice;
  const _NodeShellOptions({required this.choice});

  @override
  State<_NodeShellOptions> createState() => _NodeShellOptionsState();
}

class _NodeShellOptionsState extends State<_NodeShellOptions> {
  late final _ns = TextEditingController(text: widget.choice.namespace);
  late final _image = TextEditingController(text: widget.choice.image);

  @override
  void dispose() {
    _ns.dispose();
    _image.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    return Padding(
      padding: const EdgeInsets.only(bottom: 12),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text('Namespace of the pod', style: theme.textTheme.labelMedium),
          const SizedBox(height: 4),
          TextField(
            key: const ValueKey('node-shell-namespace'),
            controller: _ns,
            style: monoStyle(context),
            decoration: const InputDecoration(isDense: true),
            onChanged: (v) => widget.choice.namespace = v,
          ),
          const SizedBox(height: 10),
          Text('Image', style: theme.textTheme.labelMedium),
          const SizedBox(height: 4),
          TextField(
            key: const ValueKey('node-shell-image'),
            controller: _image,
            style: monoStyle(context),
            decoration: const InputDecoration(
              isDense: true,
              hintText: 'any image with a shell',
            ),
            onChanged: (v) => widget.choice.image = v,
          ),
          CheckboxListTile(
            key: const ValueKey('node-shell-chroot'),
            dense: true,
            contentPadding: EdgeInsets.zero,
            controlAffinity: ListTileControlAffinity.leading,
            value: widget.choice.chroot,
            onChanged: (v) => setState(() => widget.choice.chroot = v ?? true),
            title: const Text('chroot into /host'),
            subtitle: const Text(
              'Run the node\'s own shell; falls back to the image\'s sh. Untick for images without chroot.',
            ),
          ),
        ],
      ),
    );
  }
}
