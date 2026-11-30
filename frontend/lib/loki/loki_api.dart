/// Typed access to the backend's `/api/loki` (logs from Grafana Loki in the
/// cluster; see API.md "Loki").
library;

import '../api/backend_http.dart';
import '../api/client.dart';
import '../api/models.dart';
import '../util/k8s.dart';

/// GET /api/loki/status.
class LokiStatus {
  /// A Loki endpoint was found or configured (it may not answer).
  final bool found;

  /// `namespace/service`.
  final String id;
  final bool reachable;
  final String? error;

  /// `gateway`, `query-frontend`, `read` or `single` ('' when configured by hand).
  final String component;

  /// The stream labels the Loki uses for namespace, pod and container.
  final String labelNamespace;
  final String labelPod;
  final String labelContainer;

  /// `settings`, `detected` or `default`.
  final String labelsFrom;

  /// Discovery itself failed (e.g. Services may not be listed).
  final String? discoveryError;
  const LokiStatus({
    this.found = false,
    this.id = '',
    this.reachable = false,
    this.error,
    this.component = '',
    this.labelNamespace = '',
    this.labelPod = '',
    this.labelContainer = '',
    this.labelsFrom = '',
    this.discoveryError,
  });

  factory LokiStatus.fromJson(Json j) {
    final in_ = asMap(j['instance']);
    final labels = asMap(in_['labels']);
    return LokiStatus(
      found: j['found'] == true,
      id: '${in_['id'] ?? ''}',
      reachable: in_['reachable'] == true,
      error: in_['error'] as String?,
      component: '${in_['component'] ?? ''}',
      labelNamespace: '${labels['namespace'] ?? ''}',
      labelPod: '${labels['pod'] ?? ''}',
      labelContainer: '${labels['container'] ?? ''}',
      labelsFrom: '${in_['labelsFrom'] ?? ''}',
      discoveryError: j['error'] as String?,
    );
  }
}

/// A Loki log query's answer: [lines] oldest first.
class LokiLogs {
  final List<AggLine> lines;

  /// The limit was reached, so older lines in the range were left out.
  final bool truncated;
  final int limit;
  const LokiLogs(this.lines, {this.truncated = false, this.limit = 0});

  factory LokiLogs.fromJson(Json j) => LokiLogs(
        [for (final l in asMapList(j['lines'])) AggLine('${l['pod'] ?? ''}', '${l['container'] ?? ''}', '${l['ts'] ?? ''}', '${l['line'] ?? ''}', '${l['namespace'] ?? ''}')],
        truncated: j['truncated'] == true,
        limit: (j['limit'] as num?)?.toInt() ?? 0,
      );
}

/// Talks to `/api/loki/*` behind an [ApiClient].
class LokiApi {
  final ApiClient api;
  final BackendHttp _http;
  LokiApi(this.api) : _http = BackendHttp(api, '/api/loki/');

  static final _of = PerApi(LokiApi.new);
  static set debugOverride(LokiApi Function(ApiClient api)? f) => _of.debugOverride = f;
  static LokiApi of(ApiClient api) => _of(api);

  Future<LokiStatus> status({bool refresh = false}) async =>
      LokiStatus.fromJson(asMap(jsonBody(await _http.get('status', {'refresh': refresh ? 'true' : null}))));

  /// The newest [limit] lines of the last [sinceSeconds] for the pods named
  /// ([pods], exact) or matching [podRegex] (anchored; RE2) in [namespace]
  /// ('' = every namespace), optionally one [container].
  Future<LokiLogs> logs({
    String namespace = '',
    List<String> pods = const [],
    String? podRegex,
    String? container,
    required int sinceSeconds,
    int limit = 10000,
  }) async =>
      LokiLogs.fromJson(asMap(jsonBody(await _http.get('logs', {
        'namespace': namespace,
        'pods': pods.join(','),
        'podRegex': podRegex,
        'container': container,
        'sinceSeconds': '$sinceSeconds',
        'limit': '$limit',
      }))));
}
