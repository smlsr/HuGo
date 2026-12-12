import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

void main() {
  group('UIF-FL-UI AC2: OS reduce-motion disables spring route animations', () {
    testWidgets(
      'UIF-FL-UI AC2: when OS reduce-motion is enabled, route change runs no spring animation',
      (WidgetTester tester) async {
        tester.platformDispatcher.accessibilityFeaturesTestValue =
            const FakeAccessibilityFeatures(disableAnimations: true);
        addTearDown(
          tester.platformDispatcher.clearAccessibilityFeaturesTestValue,
        );

        late HugoSharedElementPageRoute<void> pushedRoute;

        await tester.pumpWidget(
          MaterialApp(
            theme: HugoTheme.dark(),
            home: Builder(
              builder: (BuildContext context) {
                return Scaffold(
                  body: Column(
                    children: <Widget>[
                      const HugoSharedElement(
                        tag: 'bot-avatar-atlas',
                        child: Text('Atlas Roster Avatar'),
                      ),
                      HugoButton(
                        key: const Key('open-chat'),
                        label: 'Open chat',
                        onPressed: () {
                          pushedRoute = HugoMotion.sharedElementRoute<void>(
                            builder: (_) => const Scaffold(
                              body: HugoSharedElement(
                                tag: 'bot-avatar-atlas',
                                child: Text('Atlas Chat Screen'),
                              ),
                            ),
                          );
                          Navigator.of(context).push(pushedRoute);
                        },
                      ),
                    ],
                  ),
                );
              },
            ),
          ),
        );

        // Under reduce-motion, HugoSharedElement must not mount a Hero widget.
        expect(find.byType(Hero), findsNothing);

        await tester.tap(find.byKey(const Key('open-chat')));
        // Single pump settles immediately when transitionDuration == Duration.zero.
        await tester.pump();

        expect(pushedRoute.transitionDuration, equals(Duration.zero));
        expect(pushedRoute.reverseTransitionDuration, equals(Duration.zero));
        expect(pushedRoute.lastTransitionUsedSpring, isFalse);
        expect(pushedRoute.springRunCount, equals(0));
        expect(find.text('Atlas Chat Screen'), findsOneWidget);
        expect(find.byType(Hero), findsNothing);

        // HugoMotion helpers also collapse durations and spring simulations.
        final ctx = tester.element(find.text('Atlas Chat Screen'));
        expect(HugoMotion.prefersReducedMotion(ctx), isTrue);
        expect(
          HugoMotion.resolveDuration(ctx, HugoTokens.dark.motionSlow),
          equals(Duration.zero),
        );
        expect(
          HugoMotion.createSpringSimulation(ctx, HugoMotion.gentle),
          isNull,
        );
      },
    );

    testWidgets(
      'UIF-FL-UI AC2: MediaQuery disableAnimations also suppresses spring route and skeleton animations',
      (WidgetTester tester) async {
        late HugoSharedElementPageRoute<void> pushedRoute;

        await tester.pumpWidget(
          MediaQuery(
            data: const MediaQueryData(disableAnimations: true),
            child: MaterialApp(
              theme: HugoTheme.dark(),
              builder: (BuildContext context, Widget? child) => MediaQuery(
                data: MediaQuery.of(context).copyWith(disableAnimations: true),
                child: child!,
              ),
              home: Builder(
                builder: (BuildContext context) => Scaffold(
                  body: Column(
                    children: <Widget>[
                      const HugoSkeleton(width: 120, height: 16),
                      HugoButton(
                        key: const Key('push-btn'),
                        label: 'Push',
                        onPressed: () {
                          pushedRoute = HugoMotion.sharedElementRoute<void>(
                            builder: (_) => const Scaffold(
                              body: Text('Destination'),
                            ),
                          );
                          Navigator.of(context).push(pushedRoute);
                        },
                      ),
                    ],
                  ),
                ),
              ),
            ),
          ),
        );

        // Skeleton must stay static with zero running ticker under reduce-motion
        // (an infinite shimmer would cause pumpAndSettle to time out).
        await tester.pumpAndSettle();
        expect(tester.binding.hasScheduledFrame, isFalse);
        expect(
          find.descendant(
            of: find.byType(HugoSkeleton),
            matching: find.byType(AnimatedBuilder),
          ),
          findsNothing,
        );

        await tester.tap(find.byKey(const Key('push-btn')));
        await tester.pump();

        expect(pushedRoute.transitionDuration, equals(Duration.zero));
        expect(pushedRoute.springRunCount, equals(0));
        expect(pushedRoute.lastTransitionUsedSpring, isFalse);
        expect(find.text('Destination'), findsOneWidget);
      },
    );

    testWidgets(
      'UIF-FL-UI AC2: when reduce-motion is off, route transition executes a spring simulation',
      (WidgetTester tester) async {
        late HugoSharedElementPageRoute<void> pushedRoute;

        await tester.pumpWidget(
          MaterialApp(
            theme: HugoTheme.dark(),
            home: Builder(
              builder: (BuildContext context) => Scaffold(
                body: Column(
                  children: <Widget>[
                    const HugoSharedElement(
                      tag: 'bot-avatar-atlas',
                      child: Text('Atlas Roster Avatar'),
                    ),
                    HugoButton(
                      key: const Key('open-spring-chat'),
                      label: 'Open chat',
                      onPressed: () {
                        pushedRoute = HugoMotion.sharedElementRoute<void>(
                          builder: (_) => const Scaffold(
                            body: HugoSharedElement(
                              tag: 'bot-avatar-atlas',
                              child: Text('Atlas Spring Screen'),
                            ),
                          ),
                        );
                        Navigator.of(context).push(pushedRoute);
                      },
                    ),
                  ],
                ),
              ),
            ),
          ),
        );

        expect(find.byType(Hero), findsOneWidget);

        await tester.tap(find.byKey(const Key('open-spring-chat')));
        await tester.pump();

        expect(pushedRoute.transitionDuration, greaterThan(Duration.zero));
        expect(pushedRoute.lastTransitionUsedSpring, isTrue);
        expect(pushedRoute.springRunCount, equals(1));

        await tester.pumpAndSettle();
        expect(find.text('Atlas Spring Screen'), findsOneWidget);
      },
    );
  });
}
