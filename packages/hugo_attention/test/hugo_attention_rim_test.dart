import 'package:flutter/widgets.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_attention/hugo_attention.dart';
import 'package:hugo_ui/hugo_ui.dart';

Widget _wrapWithTheme({
  required Widget child,
  HugoThemeMode mode = HugoThemeMode.dark,
  bool disableAnimations = false,
}) {
  return Directionality(
    textDirection: TextDirection.ltr,
    child: MediaQuery(
      data: MediaQueryData(disableAnimations: disableAnimations),
      child: DefaultTextStyle(
        style: TextStyle(color: HugoTokens.of(mode).inkPrimary),
        child: Center(child: child),
      ),
    ),
  );
}

void main() {
  group('CAP-ATTENTION-VISUAL Flutter HugoAttentionRim widget', () {
    testWidgets(
      'AC2: Given each of the 5 states, HugoAttentionRim renders token-mapped rim colour, badge count (when > 0), explicit accessible text label, and tap activation',
      (WidgetTester tester) async {
        final cases = <(AttentionState, AttentionSnapshot, Color, Color, String?, String)>[
          (
            AttentionState.urgent,
            computeAttentionState(
              const AttentionSignals(
                failedRuns: 2,
                targets: <AttentionTarget>[
                  AttentionTarget(
                    kind: AttentionTargetKind.failedRun,
                    id: 'run_9',
                    route: '/bots/atlas/c/conv_1',
                  ),
                ],
              ),
            ),
            HugoTokens.dark.statusError, // #F87171
            HugoTokens.dark.statusError,
            '2',
            'Urgent attention required (2)',
          ),
          (
            AttentionState.attentionNeeded,
            computeAttentionState(
              const AttentionSignals(
                pendingApprovals: 125,
                targets: <AttentionTarget>[
                  AttentionTarget(
                    kind: AttentionTargetKind.approval,
                    id: 'apr_1',
                    route: '/approvals',
                  ),
                ],
              ),
            ),
            HugoTokens.dark.statusWarn, // #F5B841
            HugoTokens.dark.statusWarn,
            '99+',
            'Needs your input (99+)',
          ),
          (
            AttentionState.working,
            computeAttentionState(const AttentionSignals(activeRuns: 3)),
            HugoTokens.dark.statusInfo, // #60A5FA
            HugoTokens.dark.identitySky, // #38BDF8
            '3',
            'Working (3 active)',
          ),
          (
            AttentionState.idle,
            computeAttentionState(const AttentionSignals(online: true)),
            HugoTokens.dark.identityTeal, // #18D4C2
            HugoTokens.dark.identityEmerald, // #1AD674
            null,
            'Ready',
          ),
          (
            AttentionState.offline,
            computeAttentionState(const AttentionSignals(online: false)),
            HugoTokens.dark.statusIdle, // #949DB2
            HugoTokens.dark.statusIdle,
            null,
            'Offline — reconnecting',
          ),
        ];

        for (final entry in cases) {
          final (state, snapshot, expectedRim, expectedSecondary, expectedBadge, expectedLabel) =
              entry;

          final visuals = AttentionVisualSpec.resolve(
            state,
            mode: HugoThemeMode.dark,
          );
          expect(visuals.rimColor, expectedRim);
          expect(visuals.secondaryRimColor, expectedSecondary);

          AttentionSnapshot? tappedSnapshot;
          AttentionTarget? tappedTarget;

          await tester.pumpWidget(
            _wrapWithTheme(
              mode: HugoThemeMode.dark,
              disableAnimations: true,
              child: HugoAttentionRim(
                snapshot: snapshot,
                themeMode: HugoThemeMode.dark,
                onActivate: (AttentionSnapshot s, AttentionTarget? t) {
                  tappedSnapshot = s;
                  tappedTarget = t;
                },
              ),
            ),
          );

          final paintWidget = tester.widget<CustomPaint>(
            find.byKey(const Key('attention-rim-painter')),
          );
          final painter = paintWidget.painter! as HugoAttentionRimPainter;
          expect(painter.visuals.rimColor, expectedRim);
          expect(painter.visuals.secondaryRimColor, expectedSecondary);

          // Accessible text label is always rendered.
          expect(find.byKey(const Key('attention-label')), findsOneWidget);
          expect(find.text(expectedLabel), findsOneWidget);

          final semantics = tester.getSemantics(find.byType(HugoAttentionRim));
          expect(semantics.label, contains(expectedLabel));

          // Badge count rendered when > 0 and omitted when 0.
          if (expectedBadge != null) {
            expect(find.byKey(const Key('attention-badge')), findsOneWidget);
            expect(find.text(expectedBadge), findsOneWidget);
          } else {
            expect(find.byKey(const Key('attention-badge')), findsNothing);
          }

          await tester.tap(find.byKey(const Key('attention-rim')));
          await tester.pump();
          expect(tappedSnapshot, snapshot);
          expect(tappedTarget, snapshot.primaryTarget);
        }

        // Verify light & high-contrast themes pull directly from generated HugoTokens.
        expect(
          AttentionVisualSpec.resolve(
            AttentionState.urgent,
            mode: HugoThemeMode.light,
          ).rimColor,
          HugoTokens.light.statusError,
        );
        expect(
          AttentionVisualSpec.resolve(
            AttentionState.attentionNeeded,
            mode: HugoThemeMode.highContrast,
          ).rimColor,
          HugoTokens.highContrast.statusWarn,
        );
      },
    );

    testWidgets(
      'AC3: When MediaQuery.disableAnimations is active, animations stop cleanly and render a high-contrast static rim',
      (WidgetTester tester) async {
        final urgentSnap = computeAttentionState(
          const AttentionSignals(failedRuns: 1),
        );

        // 1. With animations enabled, urgent pulse animates.
        await tester.pumpWidget(
          _wrapWithTheme(
            disableAnimations: false,
            child: HugoAttentionRim(
              snapshot: urgentSnap,
              themeMode: HugoThemeMode.dark,
            ),
          ),
        );
        final state = tester.state<HugoAttentionRimState>(
          find.byType(HugoAttentionRim),
        );
        expect(state.isAnimating, isTrue);

        var painter = tester
            .widget<CustomPaint>(find.byKey(const Key('attention-rim-painter')))
            .painter! as HugoAttentionRimPainter;
        expect(painter.reducedMotion, isFalse);

        // 2. Toggle MediaQuery.disableAnimations -> true: animation stops immediately & static double ring paints.
        await tester.pumpWidget(
          _wrapWithTheme(
            disableAnimations: true,
            child: HugoAttentionRim(
              snapshot: urgentSnap,
              themeMode: HugoThemeMode.dark,
            ),
          ),
        );
        await tester.pump();

        expect(state.isAnimating, isFalse);
        painter = tester
            .widget<CustomPaint>(find.byKey(const Key('attention-rim-painter')))
            .painter! as HugoAttentionRimPainter;
        expect(painter.reducedMotion, isTrue);
        expect(painter.progress, 0.0);
        expect(painter.visuals.doubleStaticRing, isTrue);

        // 3. Working state also stays completely static under disableAnimations.
        await tester.pumpWidget(
          _wrapWithTheme(
            disableAnimations: true,
            child: HugoAttentionRim(
              snapshot: computeAttentionState(
                const AttentionSignals(activeRuns: 2),
              ),
              themeMode: HugoThemeMode.highContrast,
            ),
          ),
        );
        await tester.pump();

        expect(state.isAnimating, isFalse);
        painter = tester
            .widget<CustomPaint>(find.byKey(const Key('attention-rim-painter')))
            .painter! as HugoAttentionRimPainter;
        expect(painter.reducedMotion, isTrue);
        expect(painter.visuals.rimColor, HugoTokens.highContrast.statusInfo);
      },
    );
  });
}
