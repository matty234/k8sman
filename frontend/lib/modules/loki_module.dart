import 'package:flutter/widgets.dart';
import 'package:provider/provider.dart';

import '../api/client.dart';
import '../loki/loki_api.dart';
import '../loki/loki_settings.dart';
import '../state/app_state.dart';
import 'module.dart';
import 'modules.dart' show builtInModules, moduleActive, moduleStatuses;

/// Grafana Loki: a "Loki" source in log tabs (a static time range, up to 7
/// days, also for pods that no longer exist). The backend's `/api/loki/*`
/// belongs to the same module. Loki is found through its Services, or by
/// the per-cluster override in Settings ▸ Integrations.
class LokiModule extends AppModule {
  const LokiModule();

  static const moduleId = 'loki';

  @override
  String get id => moduleId;

  @override
  String get name => 'Loki';

  @override
  String get description => 'Read logs from Loki in the cluster, also for pods that are gone.';

  @override
  WidgetBuilder get settingsBuilder => (_) => const LokiSettingsForm();

  @override
  Future<ModuleStatus> Function(ApiClient api) get detect => (api) async {
        final s = await LokiApi.of(api).status(refresh: true);
        if (s.discoveryError != null) return ModuleStatus(ModuleState.error, 'could not look for Loki: ${s.discoveryError}');
        if (!s.found) return const ModuleStatus(ModuleState.notInstalled, 'Loki not found');
        if (!s.reachable) return ModuleStatus(ModuleState.error, '${s.id} · ${s.error ?? 'not reachable'}');
        return ModuleStatus(ModuleState.connected, 'Loki found: ${s.id}');
      };
}

/// Whether log tabs offer the Loki source now: the module is on and Loki
/// was found and answers on the current cluster.
bool lokiAvailable(AppState app) {
  final m = builtInModules.where((m) => m.id == LokiModule.moduleId).firstOrNull;
  if (m == null || !moduleActive(m, app)) return false;
  return moduleStatuses.of(m, app.api, app.currentContext)?.state == ModuleState.connected;
}

/// [lokiAvailable] for the app above [context]; false where there is none
/// (a log view shown on its own).
bool lokiAvailableIn(BuildContext context) {
  try {
    return lokiAvailable(context.read<AppState>());
  } on ProviderNotFoundException {
    return false;
  }
}
