/// A small block-style YAML emitter for JSON-like maps and lists: previews,
/// and manifests handed to the editor.
library;

final _plain = RegExp(r'^[A-Za-z0-9_][A-Za-z0-9_./@-]*$');
const _reserved = {'true', 'false', 'yes', 'no', 'on', 'off', 'null', 'y', 'n', '~'};

String _scalar(Object? v) {
  if (v == null) return 'null';
  if (v is bool || v is num) return '$v';
  final s = '$v';
  if (_plain.hasMatch(s) && !_reserved.contains(s.toLowerCase()) && num.tryParse(s) == null) return s;
  final escaped = s.replaceAll(r'\', r'\\').replaceAll('"', r'\"').replaceAll('\n', r'\n').replaceAll('\r', r'\r').replaceAll('\t', r'\t');
  return '"$escaped"';
}

/// A multi-line string as a literal block (`|` or `|-`) whose lines sit at
/// [indent], or null when a literal block can't hold it exactly.
String? _literal(Object? v, int indent) {
  if (v is! String || !v.contains('\n') || v.contains('\r') || v.startsWith(' ') || v.startsWith('\n') || v.endsWith('\n\n')) return null;
  final keep = v.endsWith('\n');
  final body = keep ? v.substring(0, v.length - 1) : v;
  final pad = ' ' * indent;
  return '${keep ? '|' : '|-'}\n${[for (final l in body.split('\n')) l.isEmpty ? '' : '$pad$l'].join('\n')}\n';
}

/// Block-style YAML for JSON-like maps/lists.
String toYaml(Object? v, [int indent = 0]) {
  final b = StringBuffer();
  _emit(b, v, indent);
  return b.toString();
}

void _emit(StringBuffer b, Object? v, int indent) {
  final pad = ' ' * indent;
  if (v is Map) {
    if (v.isEmpty) {
      b.write('$pad{}\n');
      return;
    }
    for (final e in v.entries) {
      final val = e.value;
      final key = _scalar(e.key);
      if (val is Map && val.isNotEmpty) {
        b.write('$pad$key:\n');
        _emit(b, val, indent + 2);
      } else if (val is List && val.isNotEmpty) {
        b.write('$pad$key:\n');
        _emit(b, val, indent);
      } else if (_literal(val, indent + 2) case final lit?) {
        b.write('$pad$key: $lit');
      } else {
        b.write('$pad$key: ${val is Map ? '{}' : val is List ? '[]' : _scalar(val)}\n');
      }
    }
  } else if (v is List) {
    for (final item in v) {
      if (item is Map && item.isNotEmpty) {
        final inner = StringBuffer();
        _emit(inner, item, indent + 2);
        final text = inner.toString();
        b.write('$pad- ${text.substring(indent + 2)}');
      } else if (item is List && item.isNotEmpty) {
        b.write('$pad-\n');
        _emit(b, item, indent + 2);
      } else if (_literal(item, indent + 2) case final lit?) {
        b.write('$pad- $lit');
      } else {
        b.write('$pad- ${_scalar(item)}\n');
      }
    }
  } else {
    b.write('$pad${_literal(v, indent + 2) ?? '${_scalar(v)}\n'}');
  }
}
