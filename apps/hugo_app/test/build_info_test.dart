import 'dart:convert';
import 'dart:io';

import 'package:flutter/widgets.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_app/app/app.dart';
import 'package:hugo_app/platform/build_info.dart';

const List<String> _gitEnvVars = <String>[
  'GIT_DIR',
  'GIT_WORK_TREE',
  'GIT_INDEX_FILE',
  'GIT_OBJECT_DIRECTORY',
  'GIT_ALTERNATE_OBJECT_DIRECTORIES',
  'GIT_COMMON_DIR',
];

Map<String, String> _sanitizedEnv([Map<String, String>? extra]) {
  final env = Map<String, String>.from(Platform.environment);
  for (final key in _gitEnvVars) {
    env.remove(key);
  }
  if (extra != null) {
    env.addAll(extra);
  }
  return env;
}

String _findRepoRoot() {
  var current = Directory.current.absolute;
  while (true) {
    if (File('${current.path}/scripts/buildinfo.sh').existsSync()) {
      return current.path;
    }
    final parent = current.parent;
    if (parent.path == current.path) {
      throw StateError('Could not locate repo root from ${Directory.current}');
    }
    current = parent;
  }
}

String _runCommand(
  String executable,
  List<String> args, {
  required String workingDirectory,
  Map<String, String>? extraEnv,
}) {
  final result = Process.runSync(
    executable,
    args,
    workingDirectory: workingDirectory,
    environment: _sanitizedEnv(extraEnv),
  );
  if (result.exitCode != 0) {
    fail(
      '$executable ${args.join(' ')} failed (${result.exitCode}): '
      '${result.stderr}',
    );
  }
  return (result.stdout as String).trim();
}

Map<String, String> _parseDartDefines(String rawOutput) {
  final defines = <String, String>{};
  for (final line in LineSplitter.split(rawOutput)) {
    final trimmed = line.trim();
    if (trimmed.isEmpty) continue;
    expect(trimmed, startsWith('--dart-define='));
    final pair = trimmed.substring('--dart-define='.length);
    final eq = pair.indexOf('=');
    expect(eq, greaterThan(0));
    defines[pair.substring(0, eq)] = pair.substring(eq + 1);
  }
  return defines;
}

void main() {
  group('UiBuildInfo and stamped Flutter app shell', () {
    testWidgets(
      'AC1: stamped build renders footer key ui-version with v plus make version',
      (WidgetTester tester) async {
        final repoRoot = _findRepoRoot();
        final makeVersion = _runCommand(
          'make',
          const <String>['--no-print-directory', 'version'],
          workingDirectory: repoRoot,
        );

        const fixedBuildDate = '2026-12-10T12:00:00Z';
        final scriptJson = jsonDecode(
          _runCommand(
            'bash',
            <String>['$repoRoot/scripts/buildinfo.sh', '--json'],
            workingDirectory: repoRoot,
            extraEnv: const <String, String>{'BUILD_DATE': fixedBuildDate},
          ),
        ) as Map<String, dynamic>;

        final toolOutput = _runCommand(
          'dart',
          const <String>['run', 'tool/buildinfo.dart', '--dart-defines'],
          workingDirectory: '$repoRoot/apps/hugo_app',
          extraEnv: const <String, String>{'BUILD_DATE': fixedBuildDate},
        );
        final defines = _parseDartDefines(toolOutput);

        expect(defines['HUGO_VERSION'], equals(makeVersion));
        expect(defines['HUGO_VERSION'], equals(scriptJson['version']));
        expect(defines['HUGO_BASE_VERSION'], equals(scriptJson['baseVersion']));
        expect(defines['HUGO_BUILD'], equals(scriptJson['build']));
        expect(defines['HUGO_COMMIT'], equals(scriptJson['commit']));
        expect(defines['HUGO_SHORT_HASH'], equals(scriptJson['shortHash']));
        expect(defines['HUGO_BUILD_DATE'], equals(fixedBuildDate));

        final stampedInfo = UiBuildInfo.resolve(
          version: defines['HUGO_VERSION'],
          baseVersion: defines['HUGO_BASE_VERSION'],
          build: defines['HUGO_BUILD'],
          commit: defines['HUGO_COMMIT'],
          shortHash: defines['HUGO_SHORT_HASH'],
          buildDate: defines['HUGO_BUILD_DATE'],
        );

        expect(stampedInfo.version, equals(makeVersion));

        await tester.pumpWidget(HugoApp(buildInfo: stampedInfo));
        await tester.pumpAndSettle();

        final versionFinder = find.byKey(const Key('ui-version'));
        expect(versionFinder, findsOneWidget);
        expect(
          tester.widget<Text>(versionFinder).data,
          equals('v$makeVersion'),
        );

        // When executed via `make app-test` with compile-time --dart-define
        // flags, verify UiBuildInfo.fromEnvironment() and the default app shell
        // directly pick up the stamped version.
        if (const bool.hasEnvironment('HUGO_VERSION')) {
          final envInfo = UiBuildInfo.fromEnvironment();
          expect(envInfo.version, equals(makeVersion));

          await tester.pumpWidget(const ProviderScope(child: HugoApp()));
          await tester.pumpAndSettle();

          final envVersionFinder = find.byKey(const Key('ui-version'));
          expect(envVersionFinder, findsOneWidget);
          expect(
            tester.widget<Text>(envVersionFinder).data,
            equals('v$makeVersion'),
          );
        }
      },
    );

    testWidgets(
      'AC2: no dart-defines resolves UiBuildInfo to 0.0.0.0.dev',
      (WidgetTester tester) async {
        final unstamped = UiBuildInfo.resolve();
        expect(unstamped.version, equals('0.0.0.0.dev'));
        expect(unstamped.baseVersion, equals('0.0.0'));
        expect(unstamped.build, equals('0'));
        expect(unstamped.commit, equals('unknown'));
        expect(unstamped.shortHash, equals('dev'));
        expect(unstamped.buildDate, equals('unknown'));

        final whitespaceAndUnknown = UiBuildInfo.resolve(
          version: '   ',
          baseVersion: 'unknown',
          build: '',
          commit: 'unknown',
          shortHash: ' ',
          buildDate: 'unknown',
        );
        expect(whitespaceAndUnknown, equals(unstamped));

        if (!const bool.hasEnvironment('HUGO_VERSION')) {
          final fromEnv = UiBuildInfo.fromEnvironment();
          expect(fromEnv.version, equals('0.0.0.0.dev'));
          expect(fromEnv, equals(unstamped));

          await tester.pumpWidget(const ProviderScope(child: HugoApp()));
          await tester.pumpAndSettle();

          final versionFinder = find.byKey(const Key('ui-version'));
          expect(versionFinder, findsOneWidget);
          expect(
            tester.widget<Text>(versionFinder).data,
            equals('v0.0.0.0.dev'),
          );
        }
      },
    );

    testWidgets(
      'AC3: composes 3-part and dev stamps, preserves 5-part stamps, and navigates footer to /health',
      (WidgetTester tester) async {
        final fromThreePart = UiBuildInfo.resolve(
          version: '0.1.0',
          baseVersion: '0.1.0',
          build: '184',
          commit: '9d6463c87ba2689428e5228e939e458c44136826',
          buildDate: '2026-12-10T14:00:00Z',
        );
        expect(fromThreePart.version, equals('0.1.0.184.9d6463c87'));
        expect(fromThreePart.shortHash, equals('9d6463c87'));

        final fromDev = UiBuildInfo.resolve(
          version: 'dev',
          baseVersion: '0.1.0',
          build: '12',
          shortHash: 'abcdef123',
        );
        expect(fromDev.version, equals('0.1.0.12.abcdef123'));

        final fivePart = UiBuildInfo.resolve(
          version: '1.1.0.184.9d6463c87',
          baseVersion: '0.0.0',
          build: '0',
          shortHash: 'dev',
        );
        expect(fivePart.version, equals('1.1.0.184.9d6463c87'));

        final malformedFivePart = UiBuildInfo.resolve(
          version: '1.1.0..9d6463c87',
          baseVersion: '1.1.0',
          build: '99',
          shortHash: '9d6463c87',
        );
        expect(malformedFivePart.version, equals('1.1.0.99.9d6463c87'));

        await tester.pumpWidget(HugoApp(buildInfo: fromThreePart));
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('ui-version')), findsOneWidget);
        await tester.tap(find.byKey(const Key('ui-version')));
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('system-health-page')), findsOneWidget);
        expect(
          tester.widget<Text>(find.byKey(const Key('ui-version'))).data,
          equals('v0.1.0.184.9d6463c87'),
        );
      },
    );

    test(
      'AC1: tool/buildinfo.dart honors absolute and relative external BUILDINFO_ROOT without scripts/buildinfo.sh copy',
      () {
        final repoRoot = _findRepoRoot();
        final sandbox = Directory.systemTemp.createTempSync('hugo_buildinfo_');
        addTearDown(() {
          if (sandbox.existsSync()) {
            sandbox.deleteSync(recursive: true);
          }
        });

        final externalRoot = Directory('${sandbox.path}/external_root')
          ..createSync();
        File('${externalRoot.path}/VERSION').writeAsStringSync('9.8.7\n');
        final callerDir = Directory('${sandbox.path}/caller')..createSync();

        const fixedBuildDate = '2026-12-10T15:30:00Z';
        final toolPath = '$repoRoot/apps/hugo_app/tool/buildinfo.dart';

        // Absolute BUILDINFO_ROOT containing only VERSION (no scripts/buildinfo.sh).
        final absOutput = _runCommand(
          'dart',
          <String>[toolPath, '--dart-defines'],
          workingDirectory: callerDir.path,
          extraEnv: <String, String>{
            'BUILDINFO_ROOT': externalRoot.path,
            'BUILD_NUMBER': '42',
            'COMMIT_HASH': 'ABCDEF1234567890ABCDEF1234567890ABCDEF12',
            'BUILD_DATE': fixedBuildDate,
          },
        );
        final absDefines = _parseDartDefines(absOutput);
        expect(absDefines['HUGO_VERSION'], equals('9.8.7.42.abcdef123'));
        expect(absDefines['HUGO_BASE_VERSION'], equals('9.8.7'));
        expect(absDefines['HUGO_BUILD'], equals('42'));
        expect(absDefines['HUGO_SHORT_HASH'], equals('abcdef123'));
        expect(absDefines['HUGO_BUILD_DATE'], equals(fixedBuildDate));

        // Relative BUILDINFO_ROOT resolved against the caller's cwd before
        // scripts/buildinfo.sh runs from repoRoot.
        final relOutput = _runCommand(
          'dart',
          <String>[toolPath, '--dart-defines'],
          workingDirectory: callerDir.path,
          extraEnv: <String, String>{
            'BUILDINFO_ROOT': '../external_root',
            'BUILD_NUMBER': '',
            'GITHUB_RUN_NUMBER': '',
            'RELEASE_SHA': '',
            'COMMIT_HASH': '',
            'GITHUB_SHA': '',
            'BUILD_DATE': fixedBuildDate,
          },
        );
        final relDefines = _parseDartDefines(relOutput);
        expect(relDefines['HUGO_VERSION'], equals('9.8.7.0.dev'));
        expect(relDefines['HUGO_BASE_VERSION'], equals('9.8.7'));
        expect(relDefines['HUGO_BUILD'], equals('0'));
        expect(relDefines['HUGO_COMMIT'], equals('unknown'));
        expect(relDefines['HUGO_SHORT_HASH'], equals('dev'));
        expect(relDefines['HUGO_BUILD_DATE'], equals(fixedBuildDate));
      },
    );
  });
}
