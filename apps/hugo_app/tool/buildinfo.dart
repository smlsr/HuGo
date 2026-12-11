import 'dart:convert';
import 'dart:io';

const List<String> _gitEnvVars = <String>[
  'GIT_DIR',
  'GIT_WORK_TREE',
  'GIT_INDEX_FILE',
  'GIT_OBJECT_DIRECTORY',
  'GIT_ALTERNATE_OBJECT_DIRECTORIES',
  'GIT_COMMON_DIR',
];

const List<String> _requiredKeys = <String>[
  'version',
  'baseVersion',
  'build',
  'commit',
  'shortHash',
  'buildDate',
];

void main(List<String> args) {
  final mode = args.isEmpty ? '--dart-defines' : args.first;
  if (mode == '--help' || mode == '-h') {
    stdout.writeln(
      'Usage: dart run tool/buildinfo.dart '
      '[--dart-defines|--build-args|--json|--version]',
    );
    return;
  }

  if (args.length > 1 ||
      (mode != '--dart-defines' &&
          mode != '--build-args' &&
          mode != '--json' &&
          mode != '--version')) {
    stderr.writeln(
      'usage: buildinfo.dart [--dart-defines|--build-args|--json|--version]',
    );
    exitCode = 2;
    return;
  }

  try {
    final repoRoot = findRepoRoot();
    final rawJson = runBuildInfoScript(repoRoot);
    final info = parseBuildInfoJson(rawJson);

    switch (mode) {
      case '--dart-defines':
        for (final flag in toDartDefineFlags(info)) {
          stdout.writeln(flag);
        }
      case '--build-args':
        for (final flag in toBuildArgs(info)) {
          stdout.writeln(flag);
        }
      case '--json':
        stdout.writeln(rawJson);
      case '--version':
        stdout.writeln(info['version']);
    }
  } on Object catch (error) {
    stderr.writeln('buildinfo.dart error: $error');
    exitCode = 1;
  }
}

/// Resolves the repository root containing `scripts/buildinfo.sh`.
///
/// `BUILDINFO_ROOT` specifies the target directory containing `VERSION` and
/// optional `.git` metadata consumed by `scripts/buildinfo.sh`, not where
/// `scripts/buildinfo.sh` itself lives, so repo root discovery always walks
/// from `Platform.script` (falling back to `Directory.current`).
String findRepoRoot() {
  final scriptUri = Platform.script;
  if (scriptUri.scheme == 'file') {
    var current = File.fromUri(scriptUri).parent.absolute;
    while (true) {
      if (File('${current.path}/scripts/buildinfo.sh').existsSync()) {
        return current.path;
      }
      final parent = current.parent;
      if (parent.path == current.path) {
        break;
      }
      current = parent;
    }
  }

  var current = Directory.current.absolute;
  while (true) {
    if (File('${current.path}/scripts/buildinfo.sh').existsSync()) {
      return current.path;
    }
    final parent = current.parent;
    if (parent.path == current.path) {
      break;
    }
    current = parent;
  }

  throw StateError(
    'Could not locate repository root containing scripts/buildinfo.sh',
  );
}

/// Normalizes a `BUILDINFO_ROOT` value against [callerDirectory] so relative
/// paths remain valid when `scripts/buildinfo.sh` runs with `repoRoot` as its
/// working directory.
String normalizeBuildInfoRoot(String rawPath, Directory callerDirectory) {
  final trimmed = rawPath.trim();
  final isAbsolute = trimmed.startsWith('/') ||
      trimmed.startsWith(r'\') ||
      RegExp(r'^[a-zA-Z]:[/\\]').hasMatch(trimmed);
  final uri = isAbsolute
      ? Uri.file(trimmed)
      : callerDirectory.absolute.uri.resolveUri(Uri.file(trimmed));
  var resolved = uri.normalizePath().toFilePath();
  if (resolved.length > 1 &&
      (resolved.endsWith('/') || resolved.endsWith(r'\'))) {
    resolved = resolved.substring(0, resolved.length - 1);
  }
  return resolved;
}

/// Executes `scripts/buildinfo.sh --json` with sanitized Git environment vars
/// and an absolute `BUILDINFO_ROOT` when configured.
String runBuildInfoScript(
  String repoRoot, {
  Map<String, String>? environment,
  Directory? callerDirectory,
}) {
  final scriptPath = '$repoRoot/scripts/buildinfo.sh';
  final sanitizedEnv = Map<String, String>.from(
    environment ?? Platform.environment,
  );
  for (final key in _gitEnvVars) {
    sanitizedEnv.remove(key);
  }

  final rawBuildInfoRoot = sanitizedEnv['BUILDINFO_ROOT']?.trim();
  if (rawBuildInfoRoot != null && rawBuildInfoRoot.isNotEmpty) {
    sanitizedEnv['BUILDINFO_ROOT'] = normalizeBuildInfoRoot(
      rawBuildInfoRoot,
      callerDirectory ?? Directory.current,
    );
  } else {
    sanitizedEnv.remove('BUILDINFO_ROOT');
  }

  final result = Process.runSync(
    'bash',
    <String>[scriptPath, '--json'],
    workingDirectory: repoRoot,
    environment: sanitizedEnv,
  );

  if (result.exitCode != 0) {
    final err = (result.stderr as String).trim();
    throw ProcessException(
      'bash',
      <String>[scriptPath, '--json'],
      err.isEmpty ? 'scripts/buildinfo.sh failed' : err,
      result.exitCode,
    );
  }

  final output = (result.stdout as String).trim();
  if (output.isEmpty) {
    throw const FormatException(
      'scripts/buildinfo.sh --json returned empty output',
    );
  }
  return output;
}

/// Decodes and validates the JSON payload produced by `scripts/buildinfo.sh --json`.
Map<String, String> parseBuildInfoJson(String rawJson) {
  final decoded = jsonDecode(rawJson);
  if (decoded is! Map<String, dynamic>) {
    throw const FormatException(
      'Expected a JSON object from scripts/buildinfo.sh',
    );
  }

  final result = <String, String>{};
  for (final key in _requiredKeys) {
    final value = decoded[key];
    if (value is! String || value.trim().isEmpty) {
      throw FormatException('Missing or empty "$key" in buildinfo JSON');
    }
    result[key] = value.trim();
  }
  return result;
}

/// Converts buildinfo JSON fields into `--dart-define` flags consumed by
/// `UiBuildInfo.fromEnvironment()`.
List<String> toDartDefineFlags(Map<String, String> info) {
  return <String>[
    '--dart-define=HUGO_VERSION=${info['version']}',
    '--dart-define=HUGO_BASE_VERSION=${info['baseVersion']}',
    '--dart-define=HUGO_BUILD=${info['build']}',
    '--dart-define=HUGO_COMMIT=${info['commit']}',
    '--dart-define=HUGO_SHORT_HASH=${info['shortHash']}',
    '--dart-define=HUGO_BUILD_DATE=${info['buildDate']}',
  ];
}

/// Converts buildinfo JSON fields into Flutter build version flags.
List<String> toBuildArgs(Map<String, String> info) {
  return <String>[
    '--build-name=${info['baseVersion']}',
    '--build-number=${info['build']}',
  ];
}
