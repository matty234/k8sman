/// Client and models for the change history (`GET /api/history` and
/// `GET /api/history/object`): what changed in the objects k8sman watches.
library;

import 'package:http/http.dart' as http;

import '../../api/backend_http.dart';
import '../../api/client.dart';
import '../../api/models.dart';
import '../../state/namespace_scope.dart';

/// One recorded change of one object.
class ObjectChange {
  final int id;
  final DateTime time;

  /// Added, Modified or Deleted.
  final String type;
  final String group;
  final String kind;
  final String resource;
  final String? namespace;
  final String name;

  /// Who made it, from managedFields ('' when they don't tell).
  final String manager;
  final String operation;
  final List<String> summary;
  final List<String> paths;

  /// The changed fields only, as YAML: old values and new values.
  final String before;
  final String after;

  const ObjectChange({
    required this.id,
    required this.time,
    required this.type,
    required this.group,
    required this.kind,
    required this.resource,
    required this.namespace,
    required this.name,
    this.manager = '',
    this.operation = '',
    this.summary = const [],
    this.paths = const [],
    this.before = '',
    this.after = '',
  });

  factory ObjectChange.fromJson(Json j) => ObjectChange(
        id: (j['id'] as num?)?.toInt() ?? 0,
        time: DateTime.tryParse('${j['time']}')?.toLocal() ?? DateTime.now(),
        type: '${j['type'] ?? ''}',
        group: '${j['group'] ?? ''}',
        kind: '${j['kind'] ?? ''}',
        resource: '${j['resource'] ?? ''}',
        namespace: j['namespace'] as String?,
        name: '${j['name'] ?? ''}',
        manager: '${j['manager'] ?? ''}',
        operation: '${j['operation'] ?? ''}',
        summary: [for (final s in (j['summary'] as List? ?? const [])) '$s'],
        paths: [for (final s in (j['paths'] as List? ?? const [])) '$s'],
        before: '${j['before'] ?? ''}',
        after: '${j['after'] ?? ''}',
      );

  bool get hasDiff => before.isNotEmpty || after.isNotEmpty;

  ObjectRef get ref => ObjectRef(group: group, kind: kind, name: name, namespace: namespace);

  /// Whether this change is of [kind]/[name] (not of something it owns).
  bool isOf(String kind, String name) => this.kind == kind && this.name == name;
}

/// One object's history.
class ObjectHistory {
  final List<ObjectChange> items;

  /// Whether k8sman is watching (so recording) the object now, and since when.
  final bool recording;
  final DateTime? since;
  const ObjectHistory({required this.items, required this.recording, this.since});

  factory ObjectHistory.fromJson(Json j) => ObjectHistory(
        items: [for (final i in (j['items'] as List? ?? const [])) ObjectChange.fromJson(Map<String, dynamic>.from(i))],
        recording: j['recording'] == true,
        since: DateTime.tryParse('${j['since']}')?.toLocal(),
      );
}

/// A kind (in a namespace scope) whose changes are being recorded.
class Recording {
  final String group;
  final String resource;
  final String namespace;
  final DateTime since;
  const Recording({required this.group, required this.resource, required this.namespace, required this.since});

  factory Recording.fromJson(Json j) => Recording(
        group: '${j['group'] ?? ''}',
        resource: '${j['resource'] ?? ''}',
        namespace: '${j['namespace'] ?? ''}',
        since: DateTime.tryParse('${j['since']}')?.toLocal() ?? DateTime.now(),
      );
}

/// The cluster-wide feed.
class ChangeFeed {
  final List<ObjectChange> items;
  final List<Recording> recording;
  const ChangeFeed({required this.items, required this.recording});

  factory ChangeFeed.fromJson(Json j) => ChangeFeed(
        items: [for (final i in (j['items'] as List? ?? const [])) ObjectChange.fromJson(Map<String, dynamic>.from(i))],
        recording: [for (final r in (j['recording'] as List? ?? const [])) Recording.fromJson(Map<String, dynamic>.from(r))],
      );
}

/// Fetches change history from the backend behind an [ApiClient].
class HistoryApi {
  final ApiClient api;
  final BackendHttp _http;
  HistoryApi(this.api, {http.Client? httpClient}) : _http = BackendHttp(api, '/api/', httpClient: httpClient);

  /// The changes of one object, newest first. [children]: with those of the
  /// objects it controls (a Deployment's ReplicaSets and Pods).
  Future<ObjectHistory> object(ResourceRef r, {String? namespace, required String name, bool children = false}) async =>
      ObjectHistory.fromJson(jsonObjectBody(await _http.get('history/object', {
        ...r.toQuery(),
        'namespace': namespace,
        'name': name,
        if (children) 'children': 'true',
      })));

  /// Recent changes in [scope], newest first.
  Future<ChangeFeed> feed({NamespaceScope scope = NamespaceScope.all, List<String> kinds = const [], int? limit}) async =>
      ChangeFeed.fromJson(jsonObjectBody(await _http.get('history', {
        ...scope.query,
        if (kinds.isNotEmpty) 'kinds': kinds.join(','),
        if (limit != null) 'limit': '$limit',
      })));
}
