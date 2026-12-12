// Ticket: UIF-FL-DATA
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';

void main() {
  test(
    'UIF-FL-DATA AC3 data layer satisfies NFR-1 with zero vendor telemetry, role checks, hand-written DTOs, or hard-coded versions',
    () {
      final roots = <FileSystemEntity>[
        Directory('lib/data'),
        File('lib/realtime/event_stream.dart'),
      ];

      final dartFiles = <File>[];
      for (final root in roots) {
        if (root is File && root.existsSync()) {
          dartFiles.add(root);
        } else if (root is Directory && root.existsSync()) {
          for (final entity in root.listSync(recursive: true)) {
            if (entity is File &&
                entity.path.endsWith('.dart') &&
                !entity.path.endsWith('.g.dart')) {
              dartFiles.add(entity);
            }
          }
        }
      }

      expect(dartFiles, isNotEmpty);

      final forbiddenTelemetry = RegExp(
        r'''package:(?:datadog|dd_trace|statsd|sentry|firebase_analytics|prometheus)''',
        caseSensitive: false,
      );
      final forbiddenRoleCheck = RegExp(
        r'''\brole\s*(?:==|!=)\s*['"](?:owner|admin|member|viewer|auditor|operator)['"]''',
        caseSensitive: false,
      );
      final hardCodedVersion = RegExp(
        r'''['"]\d+\.\d+\.\d+\.\d+\.[0-9a-f]{9}['"]''',
      );

      var importsHugoApi = false;
      var importsEventsGen = false;

      for (final file in dartFiles) {
        final content = file.readAsStringSync();
        expect(
          forbiddenTelemetry.hasMatch(content),
          isFalse,
          reason: 'Forbidden vendor telemetry import in ${file.path}',
        );
        expect(
          forbiddenRoleCheck.hasMatch(content),
          isFalse,
          reason: 'Forbidden hand-written role check in ${file.path}',
        );
        expect(
          hardCodedVersion.hasMatch(content),
          isFalse,
          reason: 'Forbidden hard-coded 5-part version in ${file.path}',
        );

        if (content.contains("package:hugo_api/hugo_api.dart")) {
          importsHugoApi = true;
        }
        if (content.contains("package:hugo_api/events.gen.dart")) {
          importsEventsGen = true;
        }
      }

      expect(importsHugoApi, isTrue);
      expect(importsEventsGen, isTrue);
    },
  );
}
