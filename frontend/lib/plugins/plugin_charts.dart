/// Plugin chart blocks (docs/PLUGINS.md §4): Prometheus history drawn by
/// the app's own history chart ([MetricHistoryChart]). A section with
/// charts gets one range picker (the core charts' ranges and default)
/// shared by its charts; each chart asks the backend for its series
/// (`GET /api/plugins/chart`, which runs the plugin's queries) when it is
/// built, i.e. while its section is open.
library;

import 'package:flutter/material.dart';

import '../api/models.dart';
import '../panels/panel.dart';
import '../prometheus/metric_history_chart.dart';
import '../prometheus/pod_markers.dart';
import '../prometheus/prom_api.dart';
import '../util/k8s.dart';

/// Whether [blocks] has a chart block.
bool hasChartBlocks(List<Json> blocks) => blocks.any((b) => b['type'] == 'chart');

/// The range, window end and event markers the chart blocks of one section
/// share, and the picker for its header ([builder]'s `picker`, null until
/// Prometheus is known to be there).
class PluginChartScope extends StatefulWidget {
  final PanelContext ctx;
  final String plugin;
  final List<Json> blocks;
  final Widget Function(BuildContext context, Widget? picker) builder;
  const PluginChartScope({super.key, required this.ctx, required this.plugin, required this.blocks, required this.builder});

  @override
  State<PluginChartScope> createState() => _PluginChartScopeState();
}

class _PluginChartScopeState extends State<PluginChartScope> {
  late final PromApi _prom = PromApi.of(widget.ctx.api);
  late final Future<bool> _available = _check();
  Duration? _range;
  DateTime _end = DateTime.now();
  List<ChartMarker> _markers = const [];

  Future<bool> _check() async {
    if (!await _prom.hasPrometheus()) return false;
    _range ??= await defaultHistoryRange(_prom);
    _loadMarkers();
    return true;
  }

  /// The object's events in the window, for charts with `events: true`.
  Future<void> _loadMarkers() async {
    final range = _range;
    if (range == null || !widget.blocks.any((b) => b['type'] == 'chart' && b['events'] == true)) return;
    final end = _end;
    try {
      final events = await widget.ctx.api.events(namespace: widget.ctx.namespace, uid: widget.ctx.uid);
      final start = end.subtract(range);
      final m = [for (final e in events) ?eventMarker(e)].where((m) => !m.time.isBefore(start) && !m.time.isAfter(end)).toList()
        ..sort((a, b) => a.time.compareTo(b.time));
      if (mounted && end == _end) setState(() => _markers = m);
    } catch (_) {}
  }

  @override
  Widget build(BuildContext context) => FutureBuilder<bool>(
        future: _available,
        builder: (context, snap) {
          final range = _range;
          final picker = snap.data == true && range != null
              ? RangePicker(
                  value: range,
                  onChanged: (r) {
                    setState(() {
                      _range = r;
                      _end = DateTime.now();
                      _markers = const [];
                    });
                    _loadMarkers();
                  })
              : null;
          return _PluginCharts(
            ctx: widget.ctx,
            plugin: widget.plugin,
            available: snap.data,
            range: range,
            end: _end,
            markers: _markers,
            first: widget.blocks.where((b) => b['type'] == 'chart').firstOrNull,
            child: Builder(builder: (context) => widget.builder(context, picker)),
          );
        },
      );
}

class _PluginCharts extends InheritedWidget {
  final PanelContext ctx;
  final String plugin;

  /// Whether there is a Prometheus (null: still asking).
  final bool? available;
  final Duration? range;
  final DateTime end;
  final List<ChartMarker> markers;

  /// The section's first chart block, which says when there is no
  /// Prometheus (the others stay quiet).
  final Json? first;
  const _PluginCharts({required this.ctx, required this.plugin, required this.available, required this.range, required this.end, required this.markers, required this.first, required super.child});

  @override
  bool updateShouldNotify(_PluginCharts old) =>
      available != old.available || range != old.range || end != old.end || markers != old.markers || first != old.first || ctx != old.ctx;
}

/// The unit a block's `format` names.
MetricUnit chartUnit(Object? format) => switch (format) {
      'percent' => MetricUnit.percent,
      'bytes' => MetricUnit.bytes,
      'bytesPerSecond' => MetricUnit.bytesPerSec,
      'cores' => MetricUnit.cores,
      _ => MetricUnit.plain,
    };

/// A chart block: {label, format, chart (its ref), max?, events?}.
class PluginChartBlock extends StatelessWidget {
  final Json block;
  const PluginChartBlock(this.block, {super.key});

  @override
  Widget build(BuildContext context) {
    final s = context.dependOnInheritedWidgetOfExactType<_PluginCharts>();
    final ref = block['chart'] as String?;
    final range = s?.range;
    if (s == null || ref == null) return const SizedBox.shrink();
    if (s.available == false) {
      if (!identical(s.first, block)) return const SizedBox.shrink();
      final theme = Theme.of(context);
      return Text("Prometheus isn't available: no history.", style: theme.textTheme.bodySmall?.copyWith(color: theme.hintColor));
    }
    if (range == null) return const SizedBox(height: 96);
    final unit = chartUnit(block['format']);
    final max = (block['max'] as num?)?.toDouble();
    final ctx = s.ctx;
    return MetricHistoryChart(
      key: ValueKey('$ref/${range.inSeconds}/${s.end.millisecondsSinceEpoch}/$max'),
      prom: PromApi.of(ctx.api),
      range: range,
      end: s.end,
      markers: block['events'] == true ? s.markers : const [],
      spec: MetricChartSpec(
        title: '${block['label'] ?? ''}',
        unit: unit,
        seriesLabel: 'series',
        load: (start, end) => _load(ctx, s.plugin, ref, start, end, unit, max),
      ),
    );
  }

  /// The chart's series: data series, and reference lines (`line`,
  /// `dashed`, `max`) as guides.
  static Future<(QueryData, List<ChartGuide>)> _load(PanelContext ctx, String plugin, String ref, DateTime start, DateTime end, MetricUnit unit, double? max) async {
    final j = await ctx.api.pluginChart(ctx.type.ref, namespace: ctx.namespace, name: ctx.name, plugin: plugin, chart: ref, range: end.difference(start), end: end);
    final data = <MetricSeries>[];
    final guides = <ChartGuide>[];
    for (final s in asMapList(j['series'])) {
      final pts = <(DateTime, double)>[
        for (final p in s['points'] as List? ?? const [])
          if (p is List && p.length == 2 && p[0] is num && p[1] is num) (DateTime.fromMillisecondsSinceEpoch(((p[0] as num) * 1000).round()), (p[1] as num).toDouble()),
      ];
      final name = '${s['name'] ?? ''}';
      final style = s['style'];
      if (style == 'line' || style == 'dashed') {
        guides.add(ChartGuide(name, pts, faint: true, dashed: style == 'dashed', label: pts.isEmpty ? name : '$name ${formatMetric(pts.last.$2, unit)}'));
      } else {
        data.add(MetricSeries({'series': name}, pts));
      }
    }
    if (max != null) guides.add(ChartGuide('max', [(start, max), (end, max)], faint: true, label: 'max ${formatMetric(max, unit)}'));
    final notes = [for (final n in j['notes'] as List? ?? const []) '$n'];
    if (data.every((d) => d.points.isEmpty) && notes.isNotEmpty) throw notes.join(' ');
    return (QueryData(series: data, warnings: notes), guides);
  }
}
