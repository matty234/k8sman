/// Gateway API Inference Extension helpers: reading an InferencePool (GA
/// `inference.networking.k8s.io/v1`, with fallbacks for the older
/// `inference.networking.x-k8s.io/v1alpha2` field names) and deriving its
/// health from the selected Pods, the endpoint picker and the parents'
/// conditions. Pure (no Flutter).
library;

import '../../api/models.dart';
import '../../util/k8s.dart';
import '../../util/pod.dart' show podReady;
import 'gw_model.dart';

/// The GA group (InferencePool v1).
const infGroup = 'inference.networking.k8s.io';

/// The alpha group: InferencePool and InferenceModel v1alpha2 on older
/// clusters, InferenceObjective until it moved out of the project (v1.6).
const infAlphaGroup = 'inference.networking.x-k8s.io';

ResourceRef poolResource(String group) => ResourceRef(group: group, resource: 'inferencepools');

/// Whether a backendRef points at an InferencePool (either group).
bool isPoolRef(BackendRef b) => b.kind == 'InferencePool' && (b.group == infGroup || b.group == infAlphaGroup);

/// The endpoint picker reference (`spec.endpointPickerRef`; alpha:
/// `spec.extensionRef`).
class EppRef {
  final String group;
  final String kind;
  final String name;
  final int? port;

  /// FailClose (default): requests fail when the picker doesn't answer;
  /// FailOpen: the gateway picks an endpoint itself.
  final String failureMode;
  const EppRef({this.group = '', this.kind = 'Service', required this.name, this.port, this.failureMode = 'FailClose'});

  bool get isService => group.isEmpty && kind == 'Service';
  bool get failOpen => failureMode == 'FailOpen';
}

/// An InferencePool's spec, normalised over v1 and v1alpha2.
class PoolSpec {
  final String namespace;
  final String name;
  final String group;

  /// Label selector as `matchLabels` (v1) or a plain map (v1alpha2).
  final Map<String, String> selector;
  final List<int> targetPorts;
  final String? appProtocol;
  final EppRef? epp;
  const PoolSpec({required this.namespace, required this.name, required this.group, this.selector = const {}, this.targetPorts = const [], this.appProtocol, this.epp});

  factory PoolSpec.of(Json pool) {
    final spec = asMap(pool['spec']);
    final sel = asMap(spec['selector']);
    final labels = sel.containsKey('matchLabels') ? asMap(sel['matchLabels']) : sel;
    final ports = [
      for (final p in asMapList(spec['targetPorts'])) ?(p['number'] as num?)?.toInt(),
      if (spec['targetPortNumber'] is num) (spec['targetPortNumber'] as num).toInt(),
    ];
    final r = asMap(spec['endpointPickerRef'] ?? spec['extensionRef']);
    final apiVersion = '${pool['apiVersion'] ?? ''}';
    return PoolSpec(
      namespace: dig<String>(pool, ['metadata', 'namespace']) ?? '',
      name: dig<String>(pool, ['metadata', 'name']) ?? '',
      group: apiVersion.contains('/') ? apiVersion.split('/').first : infGroup,
      selector: {for (final e in labels.entries) if (e.value is! Map && e.value is! List) e.key: '${e.value}'},
      targetPorts: ports,
      appProtocol: spec['appProtocol'] as String?,
      epp: r['name'] == null
          ? null
          : EppRef(
              group: '${r['group'] ?? ''}',
              kind: '${r['kind'] ?? 'Service'}',
              name: '${r['name']}',
              port: (dig<num>(r, ['port', 'number']) ?? r['portNumber'] as num?)?.toInt(),
              failureMode: '${r['failureMode'] ?? 'FailClose'}',
            ),
    );
  }

  String get selectorString => selectorToString(selector);
}

/// `status.parents` (v1) or `status.parent` (v1alpha2).
List<Json> poolParents(Json pool) => asMapList(dig(pool, ['status', 'parents']) ?? dig(pool, ['status', 'parent']));

/// What was found behind the endpoint picker reference.
class EppLookup {
  /// The Service (null: not found, or the ref isn't a Service).
  final Json? service;
  final bool serviceMissing;

  /// Pods the Service selects (null: unknown).
  final List<Json>? pods;

  /// Deployments whose Pods the Service selects.
  final List<Json> deployments;
  const EppLookup({this.service, this.serviceMissing = false, this.pods, this.deployments = const []});

  int get readyPods => pods == null ? 0 : pods!.where(endpointReady).length;
  List<int> get servicePorts => [for (final p in asMapList(dig(service, ['spec', 'ports']))) ?(p['port'] as num?)?.toInt()];
}

/// A Pod counts as a ready endpoint when its Ready condition is True and
/// it isn't terminating.
bool endpointReady(Json pod) => dig(pod, ['metadata', 'deletionTimestamp']) == null && podReady(pod);

enum EppState {
  /// No endpointPickerRef.
  none,

  /// Not looked up yet, or not a Service (can't check).
  unknown,
  missing,
  down,
  ok,
}

/// The pool's health at a glance, and the reasons when it isn't serving.
class PoolHealth {
  final int selected;
  final int ready;
  final EppState epp;

  /// Parents (Gateways) that report the pool Accepted, out of [parents].
  final int accepted;
  final int parents;
  final List<Diag> diags;
  const PoolHealth({required this.selected, required this.ready, required this.epp, required this.accepted, required this.parents, required this.diags});

  bool get noEndpoints => ready == 0;
  bool get eppUnavailable => epp == EppState.missing || epp == EppState.down;

  /// "Serving · 3/4 endpoints ready", "No ready endpoints", …
  String get headline {
    if (noEndpoints) return 'No ready endpoints';
    if (eppUnavailable) return 'Endpoint picker unavailable';
    if (parents > 0 && accepted == 0) return 'Not accepted';
    return 'Serving · $ready/$selected endpoint${selected == 1 ? '' : 's'} ready';
  }

  DiagLevel get level => diags.any((d) => d.level == DiagLevel.error)
      ? DiagLevel.error
      : diags.any((d) => d.level == DiagLevel.warn)
          ? DiagLevel.warn
          : DiagLevel.info;
}

String _msg(Json? c) => '${c?['message'] ?? ''}'.trim();

/// Derives [PoolHealth] from the pool, its selected [pods] (null while
/// loading), the [epp] lookup (null while loading) and, when known, the
/// number of [routes] that send traffic to it.
PoolHealth derivePoolHealth(Json pool, {List<Json>? pods, EppLookup? epp, int? routes}) {
  final s = PoolSpec.of(pool);
  final out = <Diag>[];
  final selected = pods?.length ?? 0;
  final ready = pods?.where(endpointReady).length ?? 0;
  final sel = s.selectorString;

  // Endpoints.
  if (s.selector.isEmpty) {
    out.add(const Diag(DiagLevel.error, 'The pool has no selector', 'spec.selector.matchLabels is empty, so the pool selects no model-server Pods.'));
  } else if (pods != null && selected == 0) {
    out.add(Diag(DiagLevel.error, 'No Pods match the selector',
        'Nothing in ${s.namespace} has the labels $sel. Requests routed to this pool fail with 503. Check the labels on the model-server Pods (the selector only matches Pods in the pool\'s own namespace).'));
  } else if (pods != null && ready == 0) {
    out.add(Diag(DiagLevel.error, 'None of the $selected selected Pods is ready',
        'Model servers often take minutes to load weights before they pass their readiness probe. Until one is ready, requests fail with 503. See Endpoints below.'));
  } else if (pods != null && ready < selected) {
    out.add(Diag(DiagLevel.warn, '${selected - ready} of $selected endpoints not ready', 'Only ready Pods receive traffic; the rest are starting or failing their readiness probe.'));
  }
  if (s.targetPorts.isEmpty) out.add(const Diag(DiagLevel.error, 'No target port', 'spec.targetPorts is empty, so the gateway does not know which port the model servers listen on.'));

  // Endpoint picker.
  var eppState = EppState.unknown;
  final e = s.epp;
  if (e == null) {
    eppState = EppState.none;
    out.add(const Diag(DiagLevel.warn, 'No endpoint picker configured',
        'spec.endpointPickerRef is unset. It is optional in the API since v1.6, but most gateway implementations still need it and reject the pool (EndpointPickerRefMissing).'));
  } else if (e.isService && epp != null) {
    final what = 'Endpoint picker Service ${s.namespace}/${e.name}';
    final consequence = e.failOpen
        ? 'failureMode is FailOpen, so the gateway picks endpoints itself, without load- or cache-aware routing.'
        : 'failureMode is FailClose, so requests to this pool fail (usually 503) until it is back.';
    if (epp.serviceMissing) {
      eppState = EppState.missing;
      out.add(Diag(DiagLevel.error, '$what not found', 'Deploy the endpoint picker (EPP) or fix spec.endpointPickerRef. $consequence'));
    } else if (epp.pods != null && epp.readyPods == 0) {
      eppState = EppState.down;
      out.add(Diag(DiagLevel.error, epp.pods!.isEmpty ? '$what selects no Pods' : 'Endpoint picker has no ready Pods',
          '${epp.pods!.isEmpty ? 'Its Deployment may be scaled to zero or its selector may not match.' : 'See Endpoint picker below for its Pods and logs.'} $consequence'));
    } else {
      eppState = EppState.ok;
      if (e.port != null && epp.servicePorts.isNotEmpty && !epp.servicePorts.contains(e.port)) {
        out.add(Diag(DiagLevel.error, 'Endpoint picker port ${e.port} is not a port of the Service',
            'Service ${e.name} exposes ${epp.servicePorts.join(', ')}. The ref names the Service port, not the container port.'));
      }
    }
  }

  // Parents' conditions.
  final parents = poolParents(pool);
  var accepted = 0;
  for (final p in parents) {
    final ref = asMap(p['parentRef']);
    final where = '${ref['kind'] ?? 'Gateway'} ${ref['namespace'] != null ? '${ref['namespace']}/' : ''}${ref['name'] ?? '?'}';
    final conds = p['conditions'];
    final acc = condOf(conds, 'Accepted');
    if (condTrue(acc)) {
      accepted++;
    } else if (acc == null || acc['status'] == 'Unknown') {
      out.add(Diag(DiagLevel.warn, 'Waiting for $where', _msg(acc).isEmpty ? 'Its controller has not accepted the pool yet.' : _msg(acc)));
    } else {
      out.add(Diag(DiagLevel.error, switch (acc['reason']) {
        'NotSupportedByParent' => '$where does not support InferencePool backends',
        'HTTPRouteNotAccepted' => 'The HTTPRoute to this pool is not accepted by $where',
        'EndpointPickerRefMissing' => '$where requires an endpoint picker',
        final r => 'Not accepted by $where${r != null ? ': $r' : ''}',
      }, switch (acc['reason']) {
        'NotSupportedByParent' => 'Its GatewayClass controller has no Inference Extension support. ${_msg(acc)}'.trim(),
        'HTTPRouteNotAccepted' => 'See the route under Routed by for why. ${_msg(acc)}'.trim(),
        'EndpointPickerRefMissing' => 'Set spec.endpointPickerRef. ${_msg(acc)}'.trim(),
        _ => _msg(acc).isEmpty ? null : _msg(acc),
      }));
    }
    final resolved = condOf(conds, 'ResolvedRefs');
    if (condFalse(resolved)) {
      out.add(Diag(DiagLevel.error, resolved!['reason'] == 'InvalidExtensionRef' ? '$where cannot resolve the endpoint picker reference' : 'Unresolved references on $where: ${resolved['reason']}',
          _msg(resolved).isEmpty ? 'The referenced extension has an unsupported kind or group, or does not exist.' : _msg(resolved)));
    }
  }
  if (parents.isEmpty) {
    out.add(Diag(DiagLevel.warn, 'No Gateway reports on this pool',
        routes == 0
            ? 'No HTTPRoute sends traffic to it, so no Gateway uses it.'
            : 'Status appears once an HTTPRoute that references the pool is attached to a Gateway whose controller supports InferencePools.'));
  } else if (routes == 0) {
    out.add(const Diag(DiagLevel.info, 'No HTTPRoute sends traffic to this pool', 'Add an HTTPRoute backendRef with kind InferencePool to use it.'));
  }
  return PoolHealth(selected: selected, ready: ready, epp: eppState, accepted: accepted, parents: parents.length, diags: out);
}

/// One HTTPRoute backendRef's view of a pool, for the Route panel.
class PoolBackend {
  /// Null: no such pool.
  final Json? pool;

  /// Pools of the same name in other namespaces (for "wrong namespace").
  final List<String> elsewhere;

  /// The group isn't served by this cluster.
  final bool groupNotServed;
  final int selected;
  final int ready;
  const PoolBackend({this.pool, this.elsewhere = const [], this.groupNotServed = false, this.selected = 0, this.ready = 0});

  bool get missing => pool == null;
}

/// Why a route's pool backend is broken, or null when it serves.
Diag? explainPoolBackend(BackendRef b, PoolBackend? p) {
  if (p == null) return null;
  final where = 'InferencePool ${b.namespace}/${b.name}';
  if (p.groupNotServed) {
    return Diag(DiagLevel.error, '$where: ${b.group} is not served',
        'This cluster has no InferencePool CRD in ${b.group}.${b.group == infAlphaGroup ? ' Use group $infGroup (v1).' : ''}');
  }
  if (p.missing) {
    return Diag(
      DiagLevel.error,
      '$where does not exist',
      p.elsewhere.isNotEmpty
          ? 'A pool named ${b.name} exists in ${p.elsewhere.join(', ')}. backendRefs default to the route\'s namespace: set namespace (and add a ReferenceGrant) or move the route.'
          : 'Requests matched by this rule fail. Create the pool or fix the backendRef.',
    );
  }
  if (p.ready == 0) {
    return Diag(DiagLevel.error, '$where has no ready endpoints',
        p.selected == 0 ? 'Its selector matches no Pods, so requests get 503.' : 'None of its ${p.selected} Pods is ready, so requests get 503.');
  }
  return null;
}
