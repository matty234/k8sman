import 'package:flutter_test/flutter_test.dart';
import 'package:k8sman/panels/gateway/gw_model.dart';
import 'package:k8sman/panels/gateway/inference_model.dart';

Map<String, dynamic> pod(String name, {required bool ready}) => {
      'metadata': {'name': name, 'namespace': 'llm'},
      'status': {
        'phase': 'Running',
        'conditions': [
          {'type': 'Ready', 'status': ready ? 'True' : 'False'},
        ],
      },
    };

void main() {
  test('pool health: ready/selected counts, the missing picker and v1alpha2 field fallbacks', () {
    final v1 = {
      'apiVersion': '$infGroup/v1',
      'kind': 'InferencePool',
      'metadata': {'name': 'llama', 'namespace': 'llm'},
      'spec': {
        'selector': {
          'matchLabels': {'app': 'vllm-llama'},
        },
        'targetPorts': [
          {'number': 8000},
        ],
        'endpointPickerRef': {
          'name': 'llama-epp',
          'port': {'number': 9002},
        },
      },
      'status': {
        'parents': [
          {
            'parentRef': {'name': 'inference-gw', 'kind': 'Gateway'},
            'conditions': [
              {'type': 'Accepted', 'status': 'True', 'reason': 'Accepted'},
              {'type': 'ResolvedRefs', 'status': 'True', 'reason': 'ResolvedRefs'},
            ],
          },
        ],
      },
    };

    final ok = derivePoolHealth(v1,
        pods: [pod('a', ready: true), pod('b', ready: true), pod('c', ready: true), pod('d', ready: false)],
        epp: EppLookup(service: {'metadata': {'name': 'llama-epp'}}, pods: [pod('epp', ready: true)]),
        routes: 1);
    expect((ok.ready, ok.selected), (3, 4));
    expect(ok.headline, 'Serving · 3/4 endpoints ready');
    expect(ok.diags.map((d) => (d.level, d.title)), [(DiagLevel.warn, '1 of 4 endpoints not ready')]);

    final broken = derivePoolHealth(v1, pods: [pod('a', ready: false)], epp: const EppLookup(serviceMissing: true), routes: 1);
    expect(broken.headline, 'No ready endpoints');
    expect(broken.eppUnavailable, isTrue);
    expect([for (final d in broken.diags) if (d.level == DiagLevel.error) d.title],
        ['None of the 1 selected Pods is ready', 'Endpoint picker Service llm/llama-epp not found']);

    // v1alpha2: flat selector, targetPortNumber, extensionRef, status.parent.
    final alpha = PoolSpec.of({
      'apiVersion': '$infAlphaGroup/v1alpha2',
      'metadata': {'name': 'old', 'namespace': 'llm'},
      'spec': {
        'selector': {'app': 'vllm'},
        'targetPortNumber': 8000,
        'extensionRef': {'name': 'old-epp', 'portNumber': 9002, 'failureMode': 'FailOpen'},
      },
    });
    expect((alpha.group, alpha.selectorString, alpha.targetPorts.join(), alpha.epp?.name, alpha.epp?.port, alpha.epp?.failOpen), (infAlphaGroup, 'app=vllm', '8000', 'old-epp', 9002, true));
  });
}
