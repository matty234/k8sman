import 'package:flutter_test/flutter_test.dart';
import 'package:k8sman/ui/compare/compare_screen.dart';

void main() {
  test('compare drops status, bookkeeping metadata and last-applied, keeping the rest', () {
    final a = normalizeForCompare({
      'apiVersion': 'v1',
      'kind': 'ConfigMap',
      'metadata': {
        'name': 'a',
        'uid': 'u',
        'resourceVersion': '5',
        'generation': 2,
        'creationTimestamp': 't',
        'managedFields': [{}],
        'annotations': {'kubectl.kubernetes.io/last-applied-configuration': '{}'},
        'labels': {'app': 'web'},
      },
      'data': {'k': 'v'},
      'status': {'phase': 'x'},
    });
    expect(a, {
      'apiVersion': 'v1',
      'kind': 'ConfigMap',
      'metadata': {'name': 'a', 'labels': {'app': 'web'}},
      'data': {'k': 'v'},
    });
  });
}
