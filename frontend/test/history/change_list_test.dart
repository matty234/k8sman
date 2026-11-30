import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:k8sman/api/client.dart';
import 'package:k8sman/state/app_state.dart';
import 'package:k8sman/ui/history/change_list.dart';
import 'package:k8sman/ui/history/history_api.dart';
import 'package:k8sman/ui/theme.dart';
import 'package:provider/provider.dart';

import '../support/harness.dart';

void main() {
  testWidgets('change list: summary, who, owned objects named, the YAML diff on expanding', (tester) async {
    final api = FakeApiClient();
    final app = AppState(api)..types = testTypes;
    final now = DateTime.now();
    final changes = [
      ObjectChange(
        id: 2, time: now, type: 'Modified', group: '', kind: 'Pod', resource: 'pods', namespace: 'shop', name: 'web-1-abc',
        manager: 'kubelet', summary: const ['Ready True → False (CrashLoopBackOff)'],
      ),
      ObjectChange(
        id: 1, time: now, type: 'Modified', group: 'apps', kind: 'Deployment', resource: 'deployments', namespace: 'shop', name: 'web',
        manager: 'kubectl-client-side-apply', summary: const ['image web:1.4 → web:1.5'],
        before: 'spec:\n  template:\n    spec:\n      containers:\n      - image: web:1.4\n        name: web\n',
        after: 'spec:\n  template:\n    spec:\n      containers:\n      - image: web:1.5\n        name: web\n',
      ),
    ];
    await tester.pumpWidget(MultiProvider(
      providers: [Provider<ApiClient>.value(value: api), ChangeNotifierProvider<AppState>.value(value: app)],
      child: MaterialApp(
        theme: buildTheme(Brightness.dark),
        home: Scaffold(body: SingleChildScrollView(child: ChangeList(changes: changes, subject: (kind: 'Deployment', name: 'web')))),
      ),
    ));

    expect(find.text('image web:1.4 → web:1.5'), findsOneWidget);
    expect(find.textContaining('by kubectl-client-side-apply'), findsOneWidget);
    // The Pod's change is marked with its object; the Deployment's isn't.
    expect(find.text('Pod shop/web-1-abc'), findsOneWidget);
    expect(find.textContaining('Deployment shop/web'), findsNothing);

    expect(find.text('        name: web'), findsNothing);
    await tester.tap(find.text('image web:1.4 → web:1.5'));
    await tester.pump();
    expect(find.text('      - image: web:1.4'), findsOneWidget);
    expect(find.text('      - image: web:1.5'), findsOneWidget);
  });
}
