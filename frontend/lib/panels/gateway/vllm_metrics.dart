/// vLLM serving metrics for an InferencePool's endpoints, from Prometheus
/// when it scrapes them: queue depth, running requests, KV-cache use and
/// time to first token. Null when there is no Prometheus or no vLLM series,
/// so the panel shows nothing.
library;

import '../../api/client.dart';
import '../../prometheus/metric_history_chart.dart' show promQuote;
import '../../prometheus/prom_api.dart';

class VllmMetrics {
  /// Pod name → requests waiting in its queue.
  final Map<String, double> waiting;

  /// Pod name → requests being served.
  final Map<String, double> running;

  /// Pod name → KV-cache use, 0..1.
  final Map<String, double> kvCache;

  /// p90 time to first token over the pool, in seconds (last 5m).
  final double? ttftP90;
  const VllmMetrics({this.waiting = const {}, this.running = const {}, this.kvCache = const {}, this.ttftP90});

  double? get totalWaiting => waiting.isEmpty ? null : waiting.values.fold<double>(0, (a, b) => a + b);
  double? get avgKvCache => kvCache.isEmpty ? null : kvCache.values.fold<double>(0, (a, b) => a + b) / kvCache.length;
  bool get isEmpty => waiting.isEmpty && running.isEmpty && kvCache.isEmpty && ttftP90 == null;
}

String _re(String s) => s.replaceAllMapped(RegExp(r'[.*+?^${}()|\[\]\\]'), (m) => '\\${m[0]}');

/// The vLLM metrics of [pods] in [namespace]. Older vLLM names the KV-cache
/// gauge `vllm:gpu_cache_usage_perc`; newer `vllm:kv_cache_usage_perc`.
Future<VllmMetrics?> fetchVllmMetrics(ApiClient api, String namespace, List<String> pods) async {
  if (pods.isEmpty) return null;
  final prom = PromApi.of(api);
  if (!await prom.hasPrometheus()) return null;
  final sel = 'namespace="${promQuote(namespace)}",pod=~"${promQuote(pods.take(60).map(_re).join('|'))}"';
  try {
    final r = await Future.wait([
      prom.query('max by (pod) (vllm:num_requests_waiting{$sel})'),
      prom.query('max by (pod) (vllm:num_requests_running{$sel})'),
      prom.query('max by (pod) (vllm:kv_cache_usage_perc{$sel} or vllm:gpu_cache_usage_perc{$sel})'),
      prom.query('histogram_quantile(0.9, sum by (le) (rate(vllm:time_to_first_token_seconds_bucket{$sel}[5m])))'),
    ]);
    Map<String, double> byPod(QueryData d) => {
          for (final s in d.series)
            if (s.points.isNotEmpty && s.metric['pod'] != null) s.metric['pod']!: s.points.last.$2,
        };
    final ttft = r[3].series.where((s) => s.points.isNotEmpty).firstOrNull?.points.last.$2;
    final m = VllmMetrics(waiting: byPod(r[0]), running: byPod(r[1]), kvCache: byPod(r[2]), ttftP90: ttft);
    return m.isEmpty ? null : m;
  } catch (_) {
    return null;
  }
}
