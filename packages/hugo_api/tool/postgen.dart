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
  _patchDeserialize(File('lib/src/deserialize.dart'), Directory('lib/src/model'));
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

void _patchDeserialize(File file, Directory modelDir) {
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

  updated = _patchStandaloneEnums(updated, modelDir);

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

String _patchStandaloneEnums(String source, Directory modelDir) {
  if (!modelDir.existsSync()) {
    return source;
  }

  final enumDeclRe = RegExp(r'^enum\s+([A-Za-z_][A-Za-z0-9_]*)\s*\{', multiLine: true);
  final modelFiles = modelDir
      .listSync()
      .whereType<File>()
      .where((f) => f.path.endsWith('.dart') && !f.path.endsWith('.g.dart'))
      .toList()
    ..sort((a, b) => a.path.compareTo(b.path));

  var updated = source;
  final addedImports = <String>[];

  for (final modelFile in modelFiles) {
    final content = modelFile.readAsStringSync();
    final fileName = modelFile.uri.pathSegments.last;
    for (final match in enumDeclRe.allMatches(content)) {
      final enumName = match.group(1)!;
      final emptyCaseRe = RegExp(
        "        case '${RegExp.escape(enumName)}':\\n(?:[ \\t]*\\n)+(?=        case '|        default:|      \\})",
      );
      if (!emptyCaseRe.hasMatch(updated)) {
        continue;
      }

      final hasValueField = content.contains('final String value;');
      final lookupExpr = hasValueField
          ? '(e) => e.value == raw || e.name == raw'
          : '(e) => e.name == raw';
      final replacement = '''        case '$enumName':
          if (value is $enumName) {
            return value as ReturnType;
          }
          final raw = '\$value';
          return $enumName.values.firstWhere(
            $lookupExpr,
            orElse: () => throw FormatException('Unknown $enumName value: \$value'),
          ) as ReturnType;
''';
      updated = updated.replaceFirst(emptyCaseRe, replacement);

      final importLine = "import 'package:hugo_api/src/model/$fileName';";
      if (!updated.contains(importLine)) {
        addedImports.add(importLine);
      }
    }
  }

  if (addedImports.isNotEmpty) {
    final lines = updated.split('\n');
    var firstImport = -1;
    var lastImport = -1;
    for (var i = 0; i < lines.length; i++) {
      if (lines[i].startsWith("import 'package:hugo_api/src/model/")) {
        if (firstImport < 0) {
          firstImport = i;
        }
        lastImport = i;
      }
    }
    if (firstImport >= 0) {
      final merged = <String>{
        ...lines.sublist(firstImport, lastImport + 1),
        ...addedImports,
      }.toList()
        ..sort();
      lines.replaceRange(firstImport, lastImport + 1, merged);
      updated = lines.join('\n');
    } else {
      addedImports.sort();
      updated = '${addedImports.join('\n')}\n$updated';
    }
  }

  return updated;
}
