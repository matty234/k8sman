import 'package:flutter/material.dart';
import 'package:provider/provider.dart';

import '../api/client.dart';
import '../api/error_info.dart' show errorText;
import '../modules/modules.dart';
import '../state/app_state.dart';
import '../ui/widgets/common.dart';
import '../util/k8s.dart';

const _id = 'loki';

/// Overrides for clusters where discovery guesses wrong: the query Service,
/// path prefix, tenant (X-Scope-OrgID) and the stream label names. Saved per
/// kube context (settings.json moduleSettings.loki); shown in Settings ▸
/// Integrations under Loki, whose status line says what was found.
class LokiSettingsForm extends StatefulWidget {
  const LokiSettingsForm({super.key});

  @override
  State<LokiSettingsForm> createState() => _LokiSettingsFormState();
}

class _LokiSettingsFormState extends State<LokiSettingsForm> {
  static const _fields = ['namespace', 'service', 'port', 'pathPrefix', 'tenant'];
  static const _labels = ['namespace', 'pod', 'container'];
  final _c = {
    for (final f in _fields) f: TextEditingController(),
    for (final l in _labels) 'label.$l': TextEditingController(),
  };
  bool _loading = true;
  String? _error;
  bool _saved = false;

  @override
  void initState() {
    super.initState();
    _load();
  }

  @override
  void dispose() {
    for (final c in _c.values) {
      c.dispose();
    }
    super.dispose();
  }

  Future<void> _load() async {
    try {
      final j = await context.read<ApiClient>().getModuleSettings(_id);
      if (!mounted) return;
      final labels = asMap(j['labels']);
      setState(() {
        for (final f in _fields) {
          _c[f]!.text = '${j[f] ?? ''}';
        }
        for (final l in _labels) {
          _c['label.$l']!.text = '${labels[l] ?? ''}';
        }
        _loading = false;
      });
    } catch (e) {
      if (mounted) {
        setState(() {
          _error = '$e';
          _loading = false;
        });
      }
    }
  }

  Future<void> _save() async {
    final api = context.read<ApiClient>();
    final app = context.read<AppState>();
    String t(String k) => _c[k]!.text.trim();
    final labels = {for (final l in _labels) if (t('label.$l').isNotEmpty) l: t('label.$l')};
    final body = <String, dynamic>{
      for (final f in _fields) if (t(f).isNotEmpty) f: t(f),
      if (labels.isNotEmpty) 'labels': labels,
    };
    try {
      await api.putModuleSettings(_id, body);
      final m = builtInModules.firstWhere((m) => m.id == _id);
      moduleStatuses.refresh(m, api, app.currentContext);
      if (mounted) {
        setState(() {
          _error = null;
          _saved = true;
        });
      }
    } catch (e) {
      if (mounted) setState(() => _error = errorText(e));
    }
  }

  Widget _field(String key, String label, String hint) => Padding(
        padding: const EdgeInsets.only(bottom: 10),
        child: TextField(
          key: ValueKey('loki-$key'),
          controller: _c[key],
          style: Theme.of(context).textTheme.bodySmall,
          onChanged: (_) {
            if (_saved) setState(() => _saved = false);
          },
          decoration: InputDecoration(isDense: true, labelText: label, hintText: hint),
        ),
      );

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final app = context.read<AppState>();
    final small = theme.textTheme.bodySmall;
    final hint = small?.copyWith(color: theme.hintColor);
    return Column(
      mainAxisSize: MainAxisSize.min,
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Text('For ${app.currentContext}. Leave empty to find Loki automatically (gateway, query-frontend, read path, then a single binary).', style: hint),
        const SizedBox(height: 14),
        if (_loading)
          const Center(child: Padding(padding: EdgeInsets.all(12), child: CircularProgressIndicator()))
        else ...[
          Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
            Expanded(child: _field('namespace', 'Namespace', 'monitoring')),
            const SizedBox(width: 10),
            Expanded(child: _field('service', 'Service', 'loki-gateway')),
            const SizedBox(width: 10),
            SizedBox(width: 90, child: _field('port', 'Port', '3100')),
          ]),
          _field('pathPrefix', 'Path prefix', 'optional, e.g. /loki-prefix'),
          _field('tenant', 'Tenant (X-Scope-OrgID)', 'optional, for multi-tenant Loki'),
          const SizedBox(height: 4),
          Text('Stream labels. Detected from Loki\'s label names (namespace/pod/container, or k8s_namespace_name/k8s_pod_name/k8s_container_name); fill in to override.', style: hint),
          const SizedBox(height: 10),
          Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
            Expanded(child: _field('label.namespace', 'Namespace label', 'namespace')),
            const SizedBox(width: 10),
            Expanded(child: _field('label.pod', 'Pod label', 'pod')),
            const SizedBox(width: 10),
            Expanded(child: _field('label.container', 'Container label', 'container')),
          ]),
        ],
        if (_error != null) Padding(padding: const EdgeInsets.only(top: 6), child: InlineMessage(_error!, isError: true)),
        const SizedBox(height: 6),
        Row(
          children: [
            const Spacer(),
            if (_saved) Text('Saved', style: hint),
            const SizedBox(width: 10),
            FilledButton(key: const ValueKey('loki-save'), onPressed: _loading ? null : _save, child: const Text('Save')),
          ],
        ),
      ],
    );
  }
}
