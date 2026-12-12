import 'dart:io' show zlib;
import 'dart:typed_data';

import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_attention/hugo_attention.dart';
import 'package:hugo_ui/hugo_ui.dart';

void main() {
  group('CAP-ATTENTION-VISUAL Dart reducer & tray icon generator', () {
    test(
      'AC1: Given concurrent active run + pending MFA prompt + failed run, priority resolution picks urgent > attention_needed > working > idle > offline identically',
      () {
        expect(AttentionState.urgent.priority, 1);
        expect(AttentionState.attentionNeeded.priority, 2);
        expect(AttentionState.working.priority, 3);
        expect(AttentionState.idle.priority, 4);
        expect(AttentionState.offline.priority, 5);

        // Concurrent active run + pending MFA prompt + failed run -> urgent wins.
        final urgent = computeAttentionState(
          const AttentionSignals(
            activeRuns: 2,
            pendingMfaPrompts: 1,
            pendingApprovals: 3,
            failedRuns: 1,
            online: true,
          ),
        );
        expect(urgent.state, AttentionState.urgent);
        expect(urgent.priority, 1);
        expect(urgent.badgeCount, 1);
        expect(urgent.badgeText, '1');
        expect(urgent.accessibleLabel, 'Urgent attention required (1)');

        // Clear failed run -> attention_needed wins over working.
        final attentionNeeded = computeAttentionState(
          const AttentionSignals(
            activeRuns: 2,
            pendingMfaPrompts: 1,
            pendingApprovals: 2,
            pendingDiscoveryConsents: 1,
            online: true,
          ),
        );
        expect(attentionNeeded.state, AttentionState.attentionNeeded);
        expect(attentionNeeded.priority, 2);
        expect(attentionNeeded.badgeCount, 4);
        expect(attentionNeeded.badgeText, '4');
        expect(attentionNeeded.accessibleLabel, 'Needs your input (4)');

        // Clear pending inputs -> working wins over idle.
        final working = computeAttentionState(
          const AttentionSignals(activeRuns: 3, online: true),
        );
        expect(working.state, AttentionState.working);
        expect(working.priority, 3);
        expect(working.badgeCount, 3);
        expect(working.accessibleLabel, 'Working (3 active)');

        // Online with no pending/active items -> idle wins over offline.
        final idle = computeAttentionState(const AttentionSignals(online: true));
        expect(idle.state, AttentionState.idle);
        expect(idle.priority, 4);
        expect(idle.badgeCount, 0);
        expect(idle.badgeText, isNull);
        expect(idle.accessibleLabel, 'Ready');

        // Offline with no higher-priority alerts -> offline.
        final offline = computeAttentionState(
          const AttentionSignals(online: false),
        );
        expect(offline.state, AttentionState.offline);
        expect(offline.priority, 5);
        expect(offline.badgeCount, 0);
        expect(offline.accessibleLabel, 'Offline — reconnecting');
        expect(offline.isOffline, isTrue);

        // Offline with a cached failed run still prioritizes urgent over offline.
        final offlineUrgent = computeAttentionState(
          const AttentionSignals(online: false, failedRuns: 2),
        );
        expect(offlineUrgent.state, AttentionState.urgent);
        expect(offlineUrgent.isOffline, isTrue);

        // Tie-breaking & snapshot merging obey identical priority order.
        final sorted = AttentionState.values.reversed.toList()
          ..sort(compareAttentionPriority);
        expect(sorted, <AttentionState>[
          AttentionState.urgent,
          AttentionState.attentionNeeded,
          AttentionState.working,
          AttentionState.idle,
          AttentionState.offline,
        ]);
        expect(
          pickHighestPriorityState(<AttentionState>[
            AttentionState.offline,
            AttentionState.idle,
          ]),
          AttentionState.idle,
        );
        expect(
          mergeAttentionSnapshots(<AttentionSnapshot>[offline, idle]).state,
          AttentionState.idle,
        );
        expect(
          mergeAttentionSnapshots(
            <AttentionSnapshot>[offline, working, attentionNeeded, urgent],
          ).state,
          AttentionState.urgent,
        );

        // Numeric badge caps and negative clamping.
        expect(formatAttentionBadge(-3), isNull);
        expect(formatAttentionBadge(0), isNull);
        expect(formatAttentionBadge(1), '1');
        expect(formatAttentionBadge(99), '99');
        expect(formatAttentionBadge(100), '99+');
        expect(formatAttentionBadge(250, maxBadgeCount: 9), '9+');

        // Event-stream folding mirrors TypeScript AttentionEventTracker.
        var tracker = AttentionEventTracker()
            .applyEvent(
              const AttentionStreamEvent(
                type: 'run.started',
                runId: 'run_1',
                botId: 'atlas',
              ),
            )
            .applyEvent(
              const AttentionStreamEvent(
                type: 'signin.requested',
                botId: 'atlas',
                conversationId: 'conv_1',
                data: <String, Object?>{'request_id': 'mfa_1', 'kind': 'mfa'},
              ),
            )
            .applyEvent(
              const AttentionStreamEvent(
                type: 'run.failed',
                runId: 'run_2',
                botId: 'atlas',
                conversationId: 'conv_1',
              ),
            );

        expect(tracker.toSnapshot().state, AttentionState.urgent);
        expect(
          tracker.toSnapshot().primaryTarget?.kind,
          AttentionTargetKind.failedRun,
        );

        tracker = tracker.acknowledgeFailedRun('run_2');
        expect(tracker.toSnapshot().state, AttentionState.attentionNeeded);
        expect(
          tracker.toSnapshot().primaryTarget?.kind,
          AttentionTargetKind.mfa,
        );

        tracker = tracker.applyEvent(
          const AttentionStreamEvent(
            type: 'signin.finished',
            data: <String, Object?>{'request_id': 'mfa_1'},
          ),
        );
        expect(tracker.toSnapshot().state, AttentionState.working);

        tracker = tracker.applyEvent(
          const AttentionStreamEvent(type: 'run.finished', runId: 'run_1'),
        );
        expect(tracker.toSnapshot().state, AttentionState.idle);

        tracker = tracker.setOnline(false);
        expect(tracker.toSnapshot().state, AttentionState.offline);
      },
    );

    test(
      'AC4: Tray icon SVG and PNG generator produces valid platform assets with exact token colors and reduced-motion static output',
      () {
        final expectedHex = <AttentionState, String>{
          AttentionState.urgent: '#F87171',
          AttentionState.attentionNeeded: '#F5B841',
          AttentionState.working: '#60A5FA',
          AttentionState.idle: '#18D4C2',
          AttentionState.offline: '#949DB2',
        };

        for (final platform in TrayPlatform.values) {
          final assets = generateAllTrayIconAssets(
            mode: HugoThemeMode.dark,
            platform: platform,
            reducedMotion: true,
          );
          expect(assets.length, 5);

          for (final state in AttentionState.values) {
            final asset = assets[state]!;
            expect(asset.size, platform.defaultSize);
            expect(asset.svg, contains(expectedHex[state]!));
            expect(asset.svg, isNot(contains('<animate ')));
            expect(asset.svg, isNot(contains('<animateTransform')));

            // Validate PNG magic signature, IHDR width/height, and zlib IDAT payload.
            final bytes = asset.pngBytes;
            expect(bytes.length, greaterThan(48));
            expect(
              bytes.sublist(0, 8),
              equals(const <int>[137, 80, 78, 71, 13, 10, 26, 10]),
            );
            final ihdrView = ByteData.sublistView(bytes, 16, 24);
            expect(ihdrView.getUint32(0), platform.defaultSize);
            expect(ihdrView.getUint32(4), platform.defaultSize);

            // Extract IDAT chunk and verify zlib decompression matches RGBA scanline size.
            final idatOffset = 8 + (4 + 4 + 13 + 4);
            final idatLen = ByteData.sublistView(bytes, idatOffset, idatOffset + 4)
                .getUint32(0);
            final idatTag = String.fromCharCodes(
              bytes.sublist(idatOffset + 4, idatOffset + 8),
            );
            expect(idatTag, 'IDAT');
            final compressed = bytes.sublist(
              idatOffset + 8,
              idatOffset + 8 + idatLen,
            );
            final raw = zlib.decode(compressed);
            final expectedRawLen =
                platform.defaultSize * (1 + platform.defaultSize * 4);
            expect(raw.length, expectedRawLen);
          }
        }

        // Animated SVG includes animation for urgent when reducedMotion is false.
        final animatedUrgentSvg = generateTrayIconSvg(
          computeAttentionState(const AttentionSignals(failedRuns: 1)),
          reducedMotion: false,
        );
        expect(animatedUrgentSvg, contains('<animate '));
      },
    );
  });
}
