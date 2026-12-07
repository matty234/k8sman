import 'package:flutter/material.dart';

import '../../ui/inspector/inspector.dart';
import '../../ui/theme.dart';
import '../../ui/widgets/atoms.dart';
import '../../ui/widgets/common.dart';
import '../../util/k8s.dart';
import '../panel.dart';
import 'gw_model.dart';
import 'gw_widgets.dart';
import 'inference_model.dart';
import 'inference_pool_panel.dart' show loadPoolBackend;

/// InferenceObjective (alpha; priority within a pool) and the older
/// InferenceModel (v1alpha2; model name and criticality): which pool it
/// belongs to, and whether that pool exists and is serving.
class InferenceObjectivePanel extends ResourcePanel {
  const InferenceObjectivePanel();

  @override
  Set<String> get kinds => {'$infAlphaGroup/InferenceObjective', '$infAlphaGroup/InferenceModel'};

  @override
  bool get ownerInHeader => true;

  @override
  List<Widget> buildSections(BuildContext context, PanelContext ctx) => [CoreSection('overview', _ObjectiveView(key: ValueKey('${ctx.uid}/objective'), ctx: ctx))];
}

class _ObjectiveView extends StatelessWidget {
  final PanelContext ctx;
  const _ObjectiveView({super.key, required this.ctx});

  @override
  Widget build(BuildContext context) {
    final isModel = ctx.object['kind'] == 'InferenceModel';
    final r = asMap(ctx.spec['poolRef']);
    final ref = BackendRef(
      group: '${r['group'] ?? (isModel ? infAlphaGroup : infGroup)}',
      kind: '${r['kind'] ?? 'InferencePool'}',
      namespace: ctx.namespace ?? '',
      name: '${r['name'] ?? ''}',
    );
    final priority = ctx.spec['priority'];
    final criticality = ctx.spec['criticality'];
    final conds = asMapList(ctx.status['conditions']);
    final bad = [for (final c in conds) if (c['status'] == 'False') '${c['type']}'];
    return NetFetch<PoolBackend>(
      fetchKey: fingerprint(r),
      load: () => loadPoolBackend(ctx, ref),
      builder: (context, snap, reload) {
        final p = snap.data;
        final diag = explainPoolBackend(ref, p);
        final insights = <Insight>[
          if (ref.name.isEmpty) const Insight(Severity.error, 'No poolRef', 'spec.poolRef.name is required.'),
          if (diag != null) Insight(diagSeverity(diag.level), diag.title, diag.detail),
          for (final c in conds)
            if (c['status'] == 'False') Insight(Severity.warn, '${c['type']}: ${c['reason'] ?? 'False'}', c['message'] as String?),
          if (snap.hasError) Insight(Severity.warn, 'Lookup failed', '${snap.error}'),
        ];
        final targets = asMapList(ctx.spec['targetModels']);
        return Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
          InspectorHeader(
            mark: p == null ? Severity.neutral : (worstOf(insights) ?? Severity.ok),
            headline: isModel ? '${ctx.spec['modelName'] ?? ctx.name}' : (priority == null ? 'Priority 0 (default)' : 'Priority $priority'),
            detail: isModel ? (criticality == null ? null : 'criticality $criticality') : 'Requests are queued by priority within the pool; higher is served first',
            figures: [
              InspectorFigure(p == null || p.missing ? (p == null ? null : '–') : '${p.ready}', 'pool endpoints ready',
                  of: p == null || p.missing ? null : '/${p.selected}', severity: p != null && (p.missing || p.ready == 0) ? Severity.error : Severity.neutral),
            ],
            insights: insights,
            factsKeyWidth: 80,
            facts: [
              ?ownerFact(ctx.object),
              (
                'Pool',
                Wrap(spacing: 8, crossAxisAlignment: WrapCrossAlignment.center, children: [
                  ResourceLink(ref.objectRef, label: ref.name),
                  if (p != null && p.missing) StatusBadge('not found', dense: true, severity: Severity.error),
                ]),
              ),
              if (isModel && targets.isNotEmpty)
                ('Targets', Text(targets.map((t) => '${t['name']}${t['weight'] != null ? ' (${t['weight']})' : ''}').join(', '))),
            ],
          ),
          if (conds.isNotEmpty)
            InspectorSection(
              id: 'objective-conditions',
              title: 'Conditions',
              initiallyExpanded: bad.isNotEmpty,
              trailing: SectionSummary(bad.isEmpty ? 'all ${conds.length} ok' : '${bad.join(', ')} false',
                  color: bad.isEmpty ? null : severityColor(context, Severity.warn)),
              child: ConditionsTable(conds),
            ),
        ]);
      },
    );
  }
}
