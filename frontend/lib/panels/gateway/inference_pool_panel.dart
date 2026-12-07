import 'package:flutter/material.dart';
import 'package:provider/provider.dart';

import '../../actions/actions.dart';
import '../../api/client.dart';
import '../../api/models.dart';
import '../../panels/cluster/logic.dart' show podKubectlStatus;
import '../../state/log_dock.dart';
import '../../ui/inspector/inspector.dart';
import '../../ui/logs/open_logs.dart';
import '../../ui/theme.dart';
import '../../ui/widgets/atoms.dart';
import '../../ui/widgets/common.dart';
import '../../util/k8s.dart';
import '../../util/pod.dart' show podRestarts;
import '../../util/text.dart';
import '../panel.dart';
import 'gw_model.dart';
import 'gw_widgets.dart';
import 'inference_model.dart';
import 'routed_by.dart';
import 'vllm_metrics.dart';

/// Everything the pool view looks up besides the pool.
class PoolLookups {
  final List<Json> pods;
  final EppLookup? epp;

  /// Null when the cluster serves no route kinds.
  final List<ServiceRouteUse>? routes;
  const PoolLookups({this.pods = const [], this.epp, this.routes});
}

const _podsRef = ResourceRef(resource: 'pods');

bool _labelsMatch(Map<String, dynamic> sel, Json labels) => sel.isNotEmpty && sel.entries.every((e) => '${labels[e.key]}' == '${e.value}');

Future<PoolLookups> loadPoolLookups(PanelContext ctx) async {
  final api = ctx.api;
  final s = PoolSpec.of(ctx.object);
  final ns = s.namespace;
  final podsF = s.selector.isEmpty ? Future.value(<Json>[]) : api.items(_podsRef, namespace: ns, labelSelector: s.selectorString);
  final routesF = servedRouteKinds(ctx.app).isEmpty
      ? Future<List<ServiceRouteUse>?>.value(null)
      : fetchRoutes(api, ctx.app).then<List<ServiceRouteUse>?>(
          (rs) => routesTargetingRef(rs, (b) => b.kind == 'InferencePool' && b.group == s.group && b.namespace == ns && b.name == s.name));
  final eppF = _loadEpp(api, s);
  return PoolLookups(pods: await podsF, epp: await eppF, routes: await routesF);
}

Future<EppLookup?> _loadEpp(ApiClient api, PoolSpec s) async {
  final e = s.epp;
  if (e == null || !e.isService) return null;
  final svc = await fetchOrNull(api, const ResourceRef(resource: 'services'), namespace: s.namespace, name: e.name);
  if (svc == null) return const EppLookup(serviceMissing: true);
  final sel = asMap(dig(svc, ['spec', 'selector']));
  if (sel.isEmpty) return EppLookup(service: svc);
  final results = await Future.wait([
    api.items(_podsRef, namespace: s.namespace, labelSelector: selectorToString(sel)),
    api.items(const ResourceRef(group: 'apps', resource: 'deployments'), namespace: s.namespace).then((v) => v, onError: (_) => <Json>[]),
  ]);
  return EppLookup(
    service: svc,
    pods: results[0],
    deployments: [for (final d in results[1]) if (_labelsMatch(sel, asMap(dig(d, ['spec', 'template', 'metadata', 'labels'])))) d],
  );
}

/// The pool a backendRef or poolRef names, and its ready endpoints. When
/// it doesn't exist, [PoolBackend.elsewhere] lists namespaces that have a
/// pool of that name (the "wrong namespace" mistake).
Future<PoolBackend> loadPoolBackend(PanelContext ctx, BackendRef b) async {
  if (ctx.app.typeForResource(b.group, 'inferencepools') == null) return const PoolBackend(groupNotServed: true);
  final pool = await fetchOrNull(ctx.api, poolResource(b.group), namespace: b.namespace, name: b.name);
  if (pool == null) {
    final all = await ctx.api.items(poolResource(b.group)).then((v) => v, onError: (_) => <Json>[]);
    return PoolBackend(elsewhere: [
      for (final p in all)
        if (dig(p, ['metadata', 'name']) == b.name && dig(p, ['metadata', 'namespace']) != b.namespace) '${dig(p, ['metadata', 'namespace'])}',
    ]);
  }
  final sel = PoolSpec.of(pool).selectorString;
  final pods = sel.isEmpty ? const <Json>[] : await ctx.api.items(_podsRef, namespace: b.namespace, labelSelector: sel);
  return PoolBackend(pool: pool, selected: pods.length, ready: pods.where(endpointReady).length);
}

/// InferencePool (Gateway API Inference Extension), v1 and the older
/// v1alpha2: is it serving, and if not, why (no ready model servers, the
/// endpoint picker down, not accepted by the Gateway)?
class InferencePoolPanel extends ResourcePanel {
  const InferencePoolPanel();

  @override
  Set<String> get kinds => {'$infGroup/InferencePool', '$infAlphaGroup/InferencePool'};

  @override
  bool get ownerInHeader => true;

  /// The merged logs of the model-server Pods.
  @override
  List<ResourceAction> actions(PanelContext ctx) {
    final s = PoolSpec.of(ctx.object);
    if (s.selector.isEmpty) return const [];
    return [
      ResourceAction(
        id: kLogsActionId,
        label: 'Logs',
        icon: Icons.layers_outlined,
        tooltip: 'Open the merged logs of the pool\'s model-server Pods in the bottom panel',
        run: (context) async => context.read<LogDock>().openAggregate(s.namespace, selector: s.selectorString, title: 'pool/${s.name}'),
      ),
    ];
  }

  @override
  List<Widget> buildSections(BuildContext context, PanelContext ctx) => [CoreSection('overview', _PoolView(key: ValueKey('${ctx.uid}/pool'), ctx: ctx))];
}

class _PoolView extends StatelessWidget {
  final PanelContext ctx;
  const _PoolView({super.key, required this.ctx});

  @override
  Widget build(BuildContext context) {
    final s = PoolSpec.of(ctx.object);
    return NetFetch<PoolLookups>(
      fetchKey: fingerprint([ctx.spec, ctx.metadata['resourceVersion']]),
      load: () => loadPoolLookups(ctx),
      builder: (context, snap, reload) {
        final data = snap.data;
        final podNames = [for (final p in data?.pods ?? const <Json>[]) '${dig(p, ['metadata', 'name'])}']..sort();
        return NetFetch<VllmMetrics?>(
          fetchKey: podNames.join(','),
          load: () => fetchVllmMetrics(ctx.api, s.namespace, podNames),
          builder: (context, msnap, _) {
            final metrics = msnap.data;
            final health = data == null ? null : derivePoolHealth(ctx.object, pods: data.pods, epp: data.epp, routes: data.routes?.length);
            final parents = poolParents(ctx.object);
            final accepted = parents.where((p) => condTrue(condOf(p['conditions'], 'Accepted'))).length;
            return Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
              _header(context, s, data, health, metrics, snap.error),
              InspectorSection(
                id: 'pool-endpoints',
                title: 'Endpoints',
                trailing: Row(mainAxisSize: MainAxisSize.min, children: [
                  if (health != null)
                    Flexible(
                      child: SectionSummary(
                        health.selected == 0 ? 'none selected' : '${health.ready}/${health.selected} ready',
                        color: health.ready < health.selected || health.selected == 0 ? severityColor(context, health.ready == 0 ? Severity.error : Severity.warn) : null,
                      ),
                    ),
                  const SizedBox(width: 4),
                  SizedBox(height: 20, child: RefreshButton(reload)),
                ]),
                child: snap.hasError
                    ? InlineMessage('${snap.error}', isError: true)
                    : data == null
                        ? SectionSpinner()
                        : _endpoints(context, s, data.pods, metrics),
              ),
              InspectorSection(
                id: 'pool-epp',
                title: 'Endpoint picker',
                trailing: SectionSummary(
                  switch (health?.epp) {
                    EppState.none => 'not configured',
                    EppState.missing => 'not found',
                    EppState.down => 'not ready',
                    EppState.ok => '${data!.epp!.readyPods}/${data.epp!.pods?.length ?? 0} ready',
                    _ => s.epp == null ? '' : '${s.epp!.kind} ${s.epp!.name}',
                  },
                  color: health?.eppUnavailable == true ? severityColor(context, Severity.error) : null,
                ),
                child: _epp(context, s, data),
              ),
              InspectorSection(
                id: 'pool-routed-by',
                title: 'Routed by',
                trailing: SectionSummary(data?.routes == null ? '' : plural(data!.routes!.length, 'route')),
                child: data == null
                    ? SectionSpinner()
                    : data.routes == null
                        ? const InlineMessage('This cluster serves no Gateway API route kinds.')
                        : data.routes!.isEmpty
                            ? const InlineMessage('No HTTPRoute has a backendRef to this pool, so it gets no traffic.')
                            : RouteUseRows(data.routes!),
              ),
              InspectorSection(
                key: const ValueKey('conditions'),
                id: 'pool-conditions',
                title: 'Conditions',
                initiallyExpanded: parents.isEmpty || accepted < parents.length,
                trailing: SectionSummary(
                  parents.isEmpty ? 'no parents' : '$accepted of ${parents.length} accepted',
                  color: parents.isNotEmpty && accepted < parents.length ? severityColor(context, Severity.error) : null,
                ),
                child: _parents(context, parents),
              ),
            ]);
          },
        );
      },
    );
  }

  Widget _header(BuildContext context, PoolSpec s, PoolLookups? data, PoolHealth? health, VllmMetrics? metrics, Object? error) {
    final insights = <Insight>[
      for (final d in health?.diags ?? const <Diag>[]) Insight(diagSeverity(d.level), d.title, d.detail),
      if (error != null) Insight(Severity.warn, 'Lookup failed', '$error'),
    ];
    final e = s.epp;
    final ports = s.targetPorts;
    final waiting = metrics?.totalWaiting;
    final kv = metrics?.avgKvCache;
    final ttft = metrics?.ttftP90;
    final Severity mark;
    if (health == null) {
      mark = Severity.neutral;
    } else {
      final worst = worstOf(insights);
      mark = worst == Severity.error ? Severity.error : (worst == Severity.warn || health.ready < health.selected ? Severity.warn : Severity.ok);
    }
    final headline = health?.headline ?? 'Checking endpoints';
    final serving = health != null && headline.startsWith('Serving');
    return InspectorHeader(
      mark: mark,
      headline: headline,
      headlineTone: health != null && !serving ? Severity.error : null,
      detail: dotLine([
        if (s.selector.isNotEmpty) s.selectorString,
        if (s.group == infAlphaGroup) 'v1alpha2',
      ]),
      figures: [
        InspectorFigure(
          health == null ? null : '${health.ready}',
          'endpoints ready',
          of: health == null ? null : '/${health.selected}',
          severity: health == null ? Severity.neutral : (health.ready == 0 ? Severity.error : (health.ready < health.selected ? Severity.warn : Severity.neutral)),
          tooltip: health == null ? null : '${health.ready} of ${health.selected} selected Pods ready',
        ),
        InspectorFigure(ports.isEmpty ? '–' : '${ports.first}', ports.length > 1 ? 'target ports' : 'target port',
            of: ports.length > 1 ? ' +${ports.length - 1}' : null, severity: ports.isEmpty ? Severity.error : Severity.neutral, tooltip: ports.isEmpty ? null : ports.join(', ')),
        if (waiting != null)
          InspectorFigure(_num(waiting), 'queued', severity: waiting > 0 && (health?.ready ?? 0) > 0 && waiting / health!.ready > 10 ? Severity.warn : Severity.neutral, tooltip: 'vllm:num_requests_waiting, summed over the endpoints'),
        if (kv != null) InspectorFigure('${(kv * 100).round()}', 'KV cache', of: '%', severity: kv >= 0.9 ? Severity.warn : Severity.neutral, tooltip: 'Average KV-cache use over the endpoints'),
        if (ttft != null) InspectorFigure(_secs(ttft), 'TTFT p90', tooltip: 'Time to first token, 90th percentile over the last 5 minutes'),
      ],
      insights: insights,
      factsKeyWidth: 92,
      facts: [
        ?ownerFact(ctx.object),
        ('Selector', s.selector.isEmpty ? Text('none', style: TextStyle(color: severityColor(context, Severity.error))) : LabelChips(s.selector)),
        (
          'Picker',
          e == null
              ? const HintText('none (spec.endpointPickerRef unset)')
              : Wrap(spacing: 8, runSpacing: 2, crossAxisAlignment: WrapCrossAlignment.center, children: [
                  _eppLink(context, s),
                  HintText(e.failureMode),
                ]),
        ),
        ('Protocol', s.appProtocol),
      ],
    );
  }

  static String _num(double v) => v == v.roundToDouble() ? '${v.round()}' : v.toStringAsFixed(1);
  static String _secs(double s) => s < 1 ? '${(s * 1000).round()} ms' : '${s.toStringAsFixed(1)} s';

  Widget _eppLink(BuildContext context, PoolSpec s) {
    final e = s.epp!;
    return Row(mainAxisSize: MainAxisSize.min, children: [
      Flexible(
        child: ResourceLink(ObjectRef(group: e.group, kind: e.kind, name: e.name, namespace: s.namespace), label: '${e.isService ? '' : '${e.kind} '}${e.name}', singleLine: true),
      ),
      if (e.port != null) Text(':${e.port}', style: monoStyle(context, size: 11.5, color: Theme.of(context).hintColor)),
    ]);
  }

  Widget _endpoints(BuildContext context, PoolSpec s, List<Json> pods, VllmMetrics? metrics) {
    if (s.selector.isEmpty) return const InlineMessage('No selector: the pool selects no Pods.', isError: true);
    if (pods.isEmpty) return InlineMessage('No Pods in ${s.namespace} match ${s.selectorString}.', isError: true);
    final ordered = [...pods.where((p) => !endpointReady(p)), ...pods.where(endpointReady)];
    return TrimmedList([for (final p in ordered) EndpointPodRow(p, ports: s.targetPorts, metrics: metrics)], keep: 8, trimAbove: 12);
  }

  Widget _epp(BuildContext context, PoolSpec s, PoolLookups? data) {
    final e = s.epp;
    if (e == null) {
      return const InlineMessage('spec.endpointPickerRef is unset. Most gateways need an endpoint picker (EPP) to route to the pool.');
    }
    if (!e.isService) {
      return Wrap(spacing: 8, children: [_eppLink(context, s), HintText('${e.kind} in ${e.group}: not checked')]);
    }
    if (data == null) return SectionSpinner();
    final epp = data.epp!;
    final theme = Theme.of(context);
    final svcSev = epp.serviceMissing ? Severity.error : (epp.pods != null && epp.readyPods == 0 ? Severity.error : Severity.ok);
    return Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
      InspectorRow(
        key: const ValueKey('epp-service'),
        dot: svcSev,
        dotTooltip: epp.serviceMissing ? 'Service not found' : null,
        title: _eppLink(context, s),
        subtitle: epp.serviceMissing
            ? Text('Service not found', style: TextStyle(color: severityColor(context, Severity.error), fontWeight: FontWeight.w600))
            : dotLine([
                'Service',
                if (epp.servicePorts.isNotEmpty) 'ports ${epp.servicePorts.join(', ')}',
                'failure mode ${e.failureMode}',
              ]),
        trailing: [
          if (epp.pods != null)
            Text('${epp.readyPods}/${epp.pods!.length} ready',
                style: theme.textTheme.bodySmall?.copyWith(color: svcSev == Severity.error ? severityColor(context, Severity.error) : theme.hintColor)),
        ],
      ),
      for (final d in epp.deployments) _DeploymentRow(d),
      // No Deployment behind it (a StatefulSet, bare Pods): list the Pods.
      if (epp.deployments.isEmpty)
        for (final p in epp.pods ?? const <Json>[]) EndpointPodRow(p),
    ]);
  }

  Widget _parents(BuildContext context, List<Json> parents) {
    if (parents.isEmpty) {
      return const InlineMessage('No Gateway has reported status for this pool yet. A Gateway reports once an attached HTTPRoute references the pool.');
    }
    final theme = Theme.of(context);
    return Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
      for (final p in parents)
        () {
          final ref = asMap(p['parentRef']);
          final conds = p['conditions'];
          final accepted = condOf(conds, 'Accepted');
          final resolved = condOf(conds, 'ResolvedRefs');
          final sev = !condTrue(accepted) ? (accepted == null || accepted['status'] == 'Unknown' ? Severity.warn : Severity.error) : (condFalse(resolved) ? Severity.error : Severity.ok);
          final kind = '${ref['kind'] ?? 'Gateway'}';
          final group = '${ref['group'] ?? gwGroup}';
          final ns = '${ref['namespace'] ?? ctx.namespace ?? ''}';
          final name = '${ref['name'] ?? ''}';
          final bad = sev != Severity.ok;
          return InspectorRow(
            key: ValueKey('pool-parent-$kind/$ns/$name'),
            memoryId: 'pool-parent:${ctx.uid}/$kind/$ns/$name',
            dot: sev,
            title: ResourceLink(ObjectRef(group: group, kind: kind, name: name, namespace: ns), label: '$kind $ns/$name', singleLine: true),
            subtitle: p['controllerName'] == null ? null : dotLine(['controller ${p['controllerName']}']),
            trailing: [
              if (bad)
                Text(!condTrue(accepted) ? 'Not accepted' : 'Unresolved refs',
                    style: theme.textTheme.bodySmall?.copyWith(color: severityColor(context, sev), fontWeight: FontWeight.w600)),
            ],
            details: (_) => ConditionsTable(conds as List?),
          );
        }(),
    ]);
  }
}

/// A model-server (or picker) Pod: readiness, IP:port, node and, when
/// Prometheus has them, its vLLM queue and KV-cache use; a logs action.
class EndpointPodRow extends StatelessWidget {
  final Json pod;
  final List<int> ports;
  final VllmMetrics? metrics;
  const EndpointPodRow(this.pod, {super.key, this.ports = const [], this.metrics});

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final name = '${dig(pod, ['metadata', 'name'])}';
    final ns = dig<String>(pod, ['metadata', 'namespace']);
    final ready = endpointReady(pod);
    final status = podKubectlStatus(pod);
    final sevRow = podRowSeverity(pod);
    final sev = ready ? Severity.ok : (sevRow == Severity.error ? Severity.error : Severity.warn);
    final label = ready ? status : (status == 'Running' ? 'Running, not ready' : status);
    final ip = dig<String>(pod, ['status', 'podIP']);
    final node = dig<String>(pod, ['spec', 'nodeName']);
    final restarts = podRestarts(pod);
    final q = metrics?.waiting[name];
    final kv = metrics?.kvCache[name];
    final hint = theme.textTheme.bodySmall?.copyWith(color: theme.hintColor);
    return InspectorRow(
      key: ValueKey('endpoint-$ns/$name'),
      dot: sev,
      dotTooltip: label,
      problem: false,
      title: ResourceLink(ObjectRef(kind: 'Pod', name: name, namespace: ns), label: name, singleLine: true),
      subtitle: Text.rich(
        TextSpan(style: hint, children: [
          TextSpan(text: label, style: ready ? null : TextStyle(color: severityColor(context, sev), fontWeight: FontWeight.w600)),
          if (ip != null) TextSpan(text: ' · $ip${ports.isEmpty ? '' : ':${ports.first}'}'),
          if (node != null) TextSpan(text: ' · $node'),
          if (restarts > 0) TextSpan(text: ' · ${plural(restarts, 'restart')}', style: TextStyle(color: severityColor(context, Severity.warn))),
        ]),
        maxLines: 1,
        overflow: TextOverflow.ellipsis,
      ),
      trailing: [
        if (q != null || kv != null)
          Tooltip(
            message: 'vLLM: requests waiting · KV-cache use',
            child: Text([if (q != null) 'q ${q.round()}', if (kv != null) 'KV ${(kv * 100).round()}%'].join(' · '),
                style: hint?.copyWith(color: kv != null && kv >= 0.9 ? severityColor(context, Severity.warn) : null)),
          )
        else
          AgeText(dig(pod, ['metadata', 'creationTimestamp']), style: hint),
      ],
      actions: [RowAction(key: ValueKey('endpoint-logs-$name'), icon: Icons.notes, tooltip: 'View logs', onTap: () => openPodLogs(context, pod))],
    );
  }
}

/// The Deployment behind the endpoint picker Service: ready replicas, a
/// link and its merged logs.
class _DeploymentRow extends StatelessWidget {
  final Json dep;
  const _DeploymentRow(this.dep);

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final name = '${dig(dep, ['metadata', 'name'])}';
    final ns = dig<String>(dep, ['metadata', 'namespace']) ?? '';
    final want = (dig<num>(dep, ['spec', 'replicas']) ?? 1).toInt();
    final ready = (dig<num>(dep, ['status', 'readyReplicas']) ?? 0).toInt();
    final sev = want == 0 || ready == 0 ? Severity.error : (ready < want ? Severity.warn : Severity.ok);
    final image = asMapList(dig(dep, ['spec', 'template', 'spec', 'containers'])).map((c) => '${c['image'] ?? ''}').firstOrNull;
    return InspectorRow(
      key: ValueKey('epp-deploy-$name'),
      dot: sev,
      dotTooltip: '$ready of $want replicas ready',
      problem: false,
      title: ResourceLink(ObjectRef(group: 'apps', kind: 'Deployment', name: name, namespace: ns), label: 'Deployment $name', singleLine: true),
      subtitle: Text(want == 0 ? 'scaled to zero' : (image ?? ''),
          maxLines: 1,
          overflow: TextOverflow.ellipsis,
          style: want == 0 ? TextStyle(color: severityColor(context, Severity.error), fontWeight: FontWeight.w600) : monoStyle(context, size: 11, color: theme.hintColor)),
      trailing: [
        Text('$ready/$want ready', style: theme.textTheme.bodySmall?.copyWith(color: sev == Severity.ok ? theme.hintColor : severityColor(context, sev))),
      ],
      actions: [
        RowAction(
          key: ValueKey('epp-logs-$name'),
          icon: Icons.notes,
          tooltip: 'View logs',
          onTap: () => context.read<LogDock>().openAggregate(ns,
              selector: selectorToString(dig(dep, ['spec', 'selector'])), lokiPodRegex: lokiPodRegex('Deployment', name), title: 'deploy/$name'),
        ),
      ],
    );
  }
}
