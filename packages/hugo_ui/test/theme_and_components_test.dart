import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

void main() {
  group('UIF-FL-UI AC3: themes, per-bot accents, and interactive components', () {
    test('UIF-FL-UI AC3: HugoTheme binds generated tokens and all 8 bot accents in 3 themes', () {
      for (final mode in HugoThemeMode.values) {
        final expectedTokens = HugoTokens.of(mode);
        for (final accent in HugoBotAccent.values) {
          final themeData = HugoTheme.build(mode: mode, botAccent: accent);
          final ext = themeData.extension<HugoThemeExtension>();
          expect(ext, isNotNull);
          expect(ext!.mode, equals(mode));
          expect(ext.tokens, same(expectedTokens));
          expect(ext.accentColor, equals(accent.resolve(expectedTokens)));
          expect(themeData.colorScheme.primary, equals(ext.accentColor));
          expect(
            themeData.scaffoldBackgroundColor,
            equals(expectedTokens.surfaceCanvas),
          );
        }
      }

      final darkExt = HugoThemeExtension.fromMode(
        HugoThemeMode.dark,
        botAccent: HugoBotAccent.teal,
      );
      final lightExt = darkExt.copyWith(
        mode: HugoThemeMode.light,
        botAccent: HugoBotAccent.coral,
      );
      expect(lightExt.isLight, isTrue);
      expect(lightExt.accentColor, equals(HugoTokens.light.identityCoral));
      final mid = darkExt.lerp(lightExt, 0.5);
      expect(mid.mode, equals(HugoThemeMode.light));
    });

    testWidgets(
      'UIF-FL-UI AC3: every core component responds to user interaction and enforces status labels',
      (WidgetTester tester) async {
        var buttonTaps = 0;
        var chipTaps = 0;
        var chipDeletes = 0;
        var rowTaps = 0;
        var selectedTab = 0;
        var toastActions = 0;
        var toastDismisses = 0;
        String? typedText;
        String? selectedCommand;

        await tester.pumpWidget(
          MaterialApp(
            theme: HugoTheme.dark(botAccent: HugoBotAccent.emerald),
            home: StatefulBuilder(
              builder: (BuildContext context, StateSetter setState) {
                return Scaffold(
                  body: SingleChildScrollView(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: <Widget>[
                        HugoButton(
                          key: const Key('test-btn'),
                          label: 'Run now',
                          onPressed: () => buttonTaps += 1,
                        ),
                        HugoTextField(
                          key: const Key('test-field'),
                          label: 'Query',
                          onChanged: (String v) => typedText = v,
                        ),
                        HugoChip(
                          key: const Key('test-chip'),
                          label: 'Active',
                          onTap: () => chipTaps += 1,
                          onDeleted: () => chipDeletes += 1,
                        ),
                        HugoStatusPill(
                          kind: HugoStatusKind.ok,
                          label: 'Healthy',
                        ),
                        HugoListRow(
                          key: const Key('test-row'),
                          title: 'Atlas',
                          subtitle: 'Ready',
                          onTap: () => rowTaps += 1,
                        ),
                        HugoTabs(
                          selectedIndex: selectedTab,
                          onSelected: (int idx) =>
                              setState(() => selectedTab = idx),
                          items: const <HugoTabItem>[
                            HugoTabItem(
                              id: 't0',
                              label: 'Tab A',
                              itemKey: Key('tab-0'),
                            ),
                            HugoTabItem(
                              id: 't1',
                              label: 'Tab B',
                              badgeCount: 2,
                              itemKey: Key('tab-1'),
                            ),
                          ],
                        ),
                        const HugoSkeleton(
                          width: 120,
                          height: 12,
                          animate: false,
                        ),
                        HugoToast(
                          kind: HugoStatusKind.info,
                          statusLabel: 'Synced',
                          message: 'Connected to hugod',
                          actionLabel: 'Inspect',
                          onAction: () => toastActions += 1,
                          onDismiss: () => toastDismisses += 1,
                        ),
                        HugoButton(
                          key: const Key('open-dialog-btn'),
                          label: 'Open Dialog',
                          onPressed: () {
                            showHugoDialog<void>(
                              context: context,
                              builder: (BuildContext ctx) => HugoDialog(
                                title: 'Confirm',
                                actions: <Widget>[
                                  HugoButton(
                                    key: const Key('close-dialog-btn'),
                                    label: 'Done',
                                    onPressed: () => Navigator.of(ctx).pop(),
                                  ),
                                ],
                              ),
                            );
                          },
                        ),
                        HugoButton(
                          key: const Key('open-sheet-btn'),
                          label: 'Open Sheet',
                          onPressed: () {
                            showHugoSheet<void>(
                              context: context,
                              builder: (BuildContext ctx) => HugoSheet(
                                title: 'Sheet Title',
                                onClose: () => Navigator.of(ctx).pop(),
                                child: const Text('Sheet Body'),
                              ),
                            );
                          },
                        ),
                        HugoCommandPalette(
                          items: <HugoCommandItem>[
                            HugoCommandItem(
                              id: 'atlas',
                              title: 'Open Atlas',
                              category: 'Bots',
                              keywords: const <String>['roster'],
                              onSelect: () => selectedCommand = 'atlas',
                            ),
                            HugoCommandItem(
                              id: 'settings',
                              title: 'Account settings',
                              category: 'Portal',
                              onSelect: () => selectedCommand = 'settings',
                            ),
                          ],
                        ),
                      ],
                    ),
                  ),
                );
              },
            ),
          ),
        );

        await tester.tap(find.byKey(const Key('test-btn')));
        expect(buttonTaps, equals(1));

        await tester.enterText(
          find.descendant(
            of: find.byKey(const Key('test-field')),
            matching: find.byType(TextField),
          ),
          'crm leads',
        );
        expect(typedText, equals('crm leads'));

        await tester.tap(find.byKey(const Key('test-chip')));
        expect(chipTaps, equals(1));

        await tester.tap(find.byIcon(Icons.close).first);
        expect(chipDeletes, equals(1));

        expect(find.text('Healthy'), findsOneWidget);
        expect(
          () => HugoStatusPill(kind: HugoStatusKind.ok, label: '   '),
          throwsAssertionError,
        );

        await tester.tap(find.byKey(const Key('test-row')));
        expect(rowTaps, equals(1));

        await tester.tap(find.byKey(const Key('tab-1')));
        await tester.pumpAndSettle();
        expect(selectedTab, equals(1));

        await tester.tap(find.text('Inspect'));
        expect(toastActions, equals(1));
        await tester.tap(find.byTooltip('Dismiss notification'));
        expect(toastDismisses, equals(1));

        // Filter command palette and activate via Enter.
        final cmdInput = find.descendant(
          of: find.byKey(const Key('cmdk-input')),
          matching: find.byType(TextField),
        );
        await tester.enterText(cmdInput, 'settings');
        await tester.pump();
        expect(find.byKey(const Key('cmdk-item-atlas')), findsNothing);
        expect(find.byKey(const Key('cmdk-item-settings')), findsOneWidget);
        await tester.sendKeyEvent(LogicalKeyboardKey.enter);
        await tester.pump();
        expect(selectedCommand, equals('settings'));

        // Dialog open & close.
        await tester.tap(find.byKey(const Key('open-dialog-btn')));
        await tester.pumpAndSettle();
        expect(find.text('Confirm'), findsOneWidget);
        await tester.tap(find.byKey(const Key('close-dialog-btn')));
        await tester.pumpAndSettle();
        expect(find.text('Confirm'), findsNothing);

        // Sheet open & close.
        await tester.tap(find.byKey(const Key('open-sheet-btn')));
        await tester.pumpAndSettle();
        expect(find.text('Sheet Body'), findsOneWidget);
        await tester.tap(find.byTooltip('Close sheet'));
        await tester.pumpAndSettle();
        expect(find.text('Sheet Body'), findsNothing);
      },
    );
  });
}
