import 'dart:io';

void main() {
  final libDir = Directory('lib/src');
  if (!libDir.existsSync()) {
    stderr.writeln('postgen: expected lib/src directory in ${Directory.current.path}');
    exitCode = 1;
    return;
  }

  _patchUntypedObjectTypes(Directory('lib/src/api'));
  _patchUntypedObjectTypes(Directory('lib/src/model'));
  _patchDeserialize(File('lib/src/deserialize.dart'));
}

void _patchUntypedObjectTypes(Directory dir) {
  if (!dir.existsSync()) {
    return;
  }

  final files = dir
      .listSync(recursive: true)
      .whereType<File>()
      .where((f) => f.path.endsWith('.dart') && !f.path.endsWith('.g.dart'))
      .toList()
    ..sort((a, b) => a.path.compareTo(b.path));

  for (final file in files) {
    final original = file.readAsStringSync();
    var updated = original
        .replaceAll(
          "deserialize<Map<String, Object>, Object>(rawData, 'Map<String, Object>'",
          "deserialize<Map<String, Object?>, Object?>(rawData, 'Map<String, Object?>'",
        )
        .replaceAll(
          "deserialize<List<Object>, Object>(rawData, 'List<Object>'",
          "deserialize<List<Object?>, Object?>(rawData, 'List<Object?>'",
        )
        .replaceAll(
          "deserialize<Set<Object>, Object>(rawData, 'Set<Object>'",
          "deserialize<Set<Object?>, Object?>(rawData, 'Set<Object?>'",
        )
        .replaceAll(
          "deserialize<Object, Object>(rawData, 'Object'",
          "deserialize<Object?, Object?>(rawData, 'Object?'",
        )
        .replaceAll('Map<String, Object>', 'Map<String, Object?>')
        .replaceAll('List<Object>', 'List<Object?>')
        .replaceAll('Set<Object>', 'Set<Object?>');

    if (updated != original) {
      file.writeAsStringSync(updated);
    }
  }
}

void _patchDeserialize(File file) {
  if (!file.existsSync()) {
    stderr.writeln('postgen: missing ${file.path}');
    exitCode = 1;
    return;
  }

  final original = file.readAsStringSync();
  var updated = original;

  const doubleAnchor =
      "        case 'double':\n          return (value is double ? value : double.parse('\$value')) as ReturnType;\n";
  const objectCases = '''        case 'Object':
        case 'Object?':
        case 'dynamic':
          return value as ReturnType;
        case 'Map<String, Object?>':
        case 'Map<String, dynamic>':
          if (value is Map) {
            return Map<String, Object?>.fromEntries(
              value.entries.map((entry) => MapEntry('\${entry.key}', entry.value)),
            ) as ReturnType;
          }
          break;
''';

  if (!updated.contains("case 'Object':")) {
    if (!updated.contains(doubleAnchor)) {
      stderr.writeln('postgen: could not locate double case anchor in ${file.path}');
      exitCode = 1;
      return;
    }
    updated = updated.replaceFirst(doubleAnchor, '$doubleAnchor$objectCases');
  }

  const setAnchor =
      'if (value is Set && (match = _regSet.firstMatch(targetType)) != null)';
  const iterableSet =
      'if (value is Iterable && (match = _regSet.firstMatch(targetType)) != null)';
  if (!updated.contains(iterableSet)) {
    if (!updated.contains(setAnchor)) {
      stderr.writeln('postgen: could not locate Set branch anchor in ${file.path}');
      exitCode = 1;
      return;
    }
    updated = updated.replaceFirst(setAnchor, iterableSet);
  }

  updated = updated.replaceAll(
    'value.keys as Iterable<String>,',
    "value.keys.map((dynamic k) => '\$k'),",
  );

  if (updated != original) {
    file.writeAsStringSync(updated);
  }
}
