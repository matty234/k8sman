import 'package:flutter_test/flutter_test.dart';
import 'package:k8sman/panels/batch/job_panel.dart';
import 'package:k8sman/util/yaml_emit.dart';

void main() {
  test('recreatedJob: new name, no server state or controller labels, scripts as literal blocks', () {
    final job = {
      'apiVersion': 'batch/v1',
      'kind': 'Job',
      'metadata': {
        'name': 'backup-rerun-abcde',
        'namespace': 'ops',
        'uid': 'u1',
        'resourceVersion': '9',
        'creationTimestamp': '2026-01-01T00:00:00Z',
        'ownerReferences': [{'kind': 'CronJob', 'name': 'backup'}],
        'labels': {'app': 'backup', 'controller-uid': 'u1', 'batch.kubernetes.io/job-name': 'backup-rerun-abcde'},
        'annotations': {'batch.kubernetes.io/job-tracking': ''},
      },
      'spec': {
        'backoffLimit': 2,
        'selector': {'matchLabels': {'batch.kubernetes.io/controller-uid': 'u1'}},
        'template': {
          'metadata': {'labels': {'batch.kubernetes.io/controller-uid': 'u1', 'job-name': 'backup-rerun-abcde'}},
          'spec': {
            'restartPolicy': 'Never',
            'containers': [
              {'name': 'run', 'image': 'busybox', 'command': ['sh', '-c', 'echo "start"\nsleep 1\n']},
            ],
          },
        },
      },
      'status': {'succeeded': 1},
    };
    expect(toYaml(recreatedJob(job, suffix: 'xyz12')), '''apiVersion: batch/v1
kind: Job
metadata:
  name: backup-rerun-xyz12
  namespace: ops
  labels:
    app: backup
spec:
  backoffLimit: 2
  template:
    spec:
      restartPolicy: Never
      containers:
      - name: run
        image: busybox
        command:
        - sh
        - "-c"
        - |
          echo "start"
          sleep 1
''');
  });
}
