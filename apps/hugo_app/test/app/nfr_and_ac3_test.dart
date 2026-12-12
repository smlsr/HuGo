// Ticket: UIF-FL-SHELL
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';

Directory _locateAppDir() {
  final current = Directory.current;
  if (File('${current.path}/pubspec.yaml').existsSync() &&
      Directory('${current.path}/lib/app').existsSync()) {
    return current;
  }
  final nested = Directory('${current.path}/apps/hugo_app');
  if (nested.existsSync()) return nested;
  throw StateError('Could not locate apps/hugo_app from ${current.path}');
}

List<File> _dartFilesIn(Directory dir) {
  if (!dir.existsSync()) return const <File>[];
  return dir
      .listSync(recursive: true)
      .whereType<File>()
      .where((f) => f.path.endsWith('.dart'))
      .toList(growable: false);
}

void main() {
  test(
    'UIF-FL-SHELL AC3 shell satisfies NFR-1 with zero vendor telemetry, role checks, hand-written DTOs, hard-coded versions, or direct HTTP',
    () {
      final appDir = _locateAppDir();
      final shellFiles = _dartFilesIn(Directory('${appDir.path}/lib/app'));
      expect(shellFiles, isNotEmpty);

      final forbiddenTelemetry = RegExp(
        r'\b(datadog|dd_trace|statsd|prometheus|firebase_analytics|sentry_flutter|mixpanel)\b',
        caseSensitive: false,
      );
      final forbiddenRoleCheck = RegExp(
        r'\b(role\s*==|role\s*!=|\.role\b|isAdmin\b|isOwner\b|isOperator\b)',
      );
      final forbiddenHandwrittenDto = RegExp(
        r'factory\s+\w+\.fromJson\s*\(',
      );
      final forbiddenHardcodedVersion = RegExp(
        r'''['"]v?\d+\.\d+\.\d+\.\d+\.[0-9a-f]{7,}['"]''',
      );
      final forbiddenDirectHttp = RegExp(
        r'\b(package:http/|HttpClient\s*\(|Dio\s*\()',
      );

      for (final file in shellFiles) {
        final content = file.readAsStringSync();
        expect(
          forbiddenTelemetry.hasMatch(content),
          isFalse,
          reason: '${file.path} must not import vendor telemetry SDKs',
        );
        expect(
          forbiddenRoleCheck.hasMatch(content),
          isFalse,
          reason: '${file.path} must not perform role checks in UI code',
        );
        expect(
          forbiddenHandwrittenDto.hasMatch(content),
          isFalse,
          reason:
              '${file.path} must use generated hugo_api models, not hand-written DTOs',
        );
        expect(
          forbiddenHardcodedVersion.hasMatch(content),
          isFalse,
          reason: '${file.path} must read version from buildInfoProvider only',
        );
        expect(
          forbiddenDirectHttp.hasMatch(content),
          isFalse,
          reason: '${file.path} must not perform HTTP outside lib/data/',
        );
      }

      // Verify all three UIF-FL-SHELL deliverables exist under lib/app/.
      expect(File('${appDir.path}/lib/app/router.dart').existsSync(), isTrue);
      expect(File('${appDir.path}/lib/app/shell.dart').existsSync(), isTrue);
      expect(
        File('${appDir.path}/lib/app/version_footer.dart').existsSync(),
        isTrue,
      );
    },
  );
}
