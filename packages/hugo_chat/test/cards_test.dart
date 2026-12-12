import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_chat/hugo_chat.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

void main() {
  group('UIF-FL-CHAT AC2: approval card answered elsewhere and all 6 card actions', () {
    testWidgets(
      'UIF-FL-CHAT AC2: approval card answered elsewhere disables all buttons and displays recorded answer on re-render',
      (WidgetTester tester) async {
        var answerCalls = 0;
        HugoApprovalAnswer? externalAnswer;
        String? externalBy;
        late StateSetter triggerRerender;

        await tester.pumpWidget(
          MaterialApp(
            theme: HugoTheme.dark(),
            home: StatefulBuilder(
              builder: (BuildContext context, StateSetter setState) {
                triggerRerender = setState;
                return Scaffold(
                  body: HugoApprovalCard(
                    id: 'apr-101',
                    actionKind: 'send',
                    summary: 'Send quarterly summary email to finance@acme.test',
                    details: const <String, String>{
                      'To': 'finance@acme.test',
                      'Subject': 'Q4 Summary',
                    },
                    recordedAnswer: externalAnswer,
                    recordedBy: externalBy,
                    onAnswer: (HugoApprovalAnswer answer) {
                      answerCalls += 1;
                    },
                  ),
                );
              },
            ),
          ),
        );

        // Initially unanswered: all 4 SCREENS.md S04 buttons are enabled.
        for (final id in const <String>[
          'approval-allow-once',
          'approval-allow-conversation',
          'approval-allow-always',
          'approval-deny',
        ]) {
          final btn = tester.widget<HugoButton>(find.byKey(Key(id)));
          expect(btn.onPressed, isNotNull, reason: '$id should start enabled');
        }

        // Simulate the card being answered elsewhere and re-rendering.
        triggerRerender(() {
          externalAnswer = HugoApprovalAnswer.allowAlways;
          externalBy = 'alice@acme.test';
        });
        await tester.pump();

        // Every button must now be disabled and ignore taps.
        for (final id in const <String>[
          'approval-allow-once',
          'approval-allow-conversation',
          'approval-allow-always',
          'approval-deny',
        ]) {
          final finder = find.byKey(Key(id));
          final btn = tester.widget<HugoButton>(finder);
          expect(btn.onPressed, isNull, reason: '$id must be disabled');
          await tester.tap(finder);
        }
        await tester.pump();
        expect(answerCalls, equals(0));

        // Recorded answer banner and status pill show the recorded answer.
        expect(find.byKey(const Key('approval-recorded-answer')), findsOneWidget);
        expect(
          find.text('Always allowed (rule saved) by alice@acme.test'),
          findsOneWidget,
        );
        expect(find.text('Always allowed (rule saved)'), findsOneWidget);
      },
    );

    testWidgets(
      'UIF-FL-CHAT AC2: approval card local conversation grant shows banner and failed action surfaces error + re-enables buttons',
      (WidgetTester tester) async {
        var shouldFail = true;
        final recorded = <HugoApprovalAnswer>[];

        await tester.pumpWidget(
          MaterialApp(
            theme: HugoTheme.highContrast(),
            home: Scaffold(
              body: HugoApprovalCard(
                id: 'apr-102',
                actionKind: 'send',
                summary: 'Post update to #sales',
                onAnswer: (HugoApprovalAnswer answer) async {
                  if (shouldFail) {
                    throw StateError('403 Forbidden: missing approvals.answer');
                  }
                  recorded.add(answer);
                },
              ),
            ),
          ),
        );

        // First attempt fails: shows card-error and re-enables buttons.
        await tester.tap(find.byKey(const Key('approval-allow-conversation')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('card-error')), findsOneWidget);
        expect(
          tester
              .widget<HugoButton>(
                find.byKey(const Key('approval-allow-conversation')),
              )
              .onPressed,
          isNotNull,
        );

        // Second attempt succeeds: disables buttons and shows conversation grant banner.
        shouldFail = false;
        await tester.tap(find.byKey(const Key('approval-allow-conversation')));
        await tester.pumpAndSettle();
        expect(recorded, equals(<HugoApprovalAnswer>[HugoApprovalAnswer.allowConversation]));
        expect(find.byKey(const Key('approval-grant-banner')), findsOneWidget);
        expect(
          tester.widget<HugoButton>(find.byKey(const Key('approval-deny'))).onPressed,
          isNull,
        );
      },
    );

    testWidgets(
      'UIF-FL-CHAT AC2: question, draft-skill, install, conflict, and sign-in cards execute every action across themes',
      (WidgetTester tester) async {
        String? questionAnswer;
        String? savedSkillName;
        var skillTested = false;
        var addedToRoutine = false;
        var pluginInstalled = false;
        HugoConflictResolution? conflictChoice;
        var signInTakenOver = false;
        var signInFinished = false;

        for (final mode in HugoThemeMode.values) {
          questionAnswer = null;
          savedSkillName = null;
          skillTested = false;
          addedToRoutine = false;
          pluginInstalled = false;
          conflictChoice = null;
          signInTakenOver = false;
          signInFinished = false;

          await tester.pumpWidget(
            MaterialApp(
              key: ValueKey<HugoThemeMode>(mode),
              theme: HugoTheme.build(mode: mode, botAccent: HugoBotAccent.indigo),
              home: Scaffold(
                body: SingleChildScrollView(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.stretch,
                    children: <Widget>[
                      HugoQuestionCard(
                        id: 'q-1',
                        question: 'Which inbox folder should Atlas triage?',
                        options: const <HugoQuestionOption>[
                          HugoQuestionOption(id: 'primary', label: 'Primary'),
                          HugoQuestionOption(id: 'billing', label: 'Billing'),
                        ],
                        onAnswer: (String a) => questionAnswer = a,
                      ),
                      const SizedBox(height: 10),
                      HugoDraftSkillCard(
                        draft: const HugoDraftSkillData(
                          id: 'sk-1',
                          name: 'Export CRM CSV',
                          whenToUse: 'Run every Monday morning',
                          inputs: <String>['date_range'],
                          steps: <String>['Open CRM', 'Download report'],
                        ),
                        onSave: (String name) => savedSkillName = name,
                        onTest: () => skillTested = true,
                        onAddToRoutine: () => addedToRoutine = true,
                      ),
                      const SizedBox(height: 10),
                      HugoInstallCard(
                        pluginName: 'Slack Connector',
                        version: '1.2.0',
                        publisher: 'hugo-official',
                        isUpdate: true,
                        permissions: const <HugoPluginPermission>[
                          HugoPluginPermission(
                            name: 'channels:read',
                            description: 'List public channels',
                          ),
                          HugoPluginPermission(
                            name: 'chat:write',
                            description: 'Post messages',
                            isNew: true,
                          ),
                        ],
                        onConsent: () => pluginInstalled = true,
                        onCancel: () {},
                      ),
                      const SizedBox(height: 10),
                      HugoConflictCard(
                        objectName: 'Atlas instructions',
                        localVersion: 4,
                        cloudVersion: 5,
                        localSummary: 'Added weekly billing step',
                        cloudSummary: 'Updated escalation contact',
                        onResolve: (HugoConflictResolution r) =>
                            conflictChoice = r,
                      ),
                      const SizedBox(height: 10),
                      HugoSignInCard(
                        site: 'crm.acme.test',
                        reason: 'Session expired during export',
                        onTakeOver: () => signInTakenOver = true,
                        onFinish: () => signInFinished = true,
                        onCancel: () {},
                      ),
                    ],
                  ),
                ),
              ),
            ),
          );

          // Question card
          await tester.ensureVisible(find.byKey(const Key('question-option-billing')));
          await tester.tap(find.byKey(const Key('question-option-billing')));
          await tester.pump();
          await tester.ensureVisible(find.byKey(const Key('question-submit')));
          await tester.tap(find.byKey(const Key('question-submit')));
          await tester.pumpAndSettle();
          expect(questionAnswer, equals('Billing'));
          expect(find.byKey(const Key('question-recorded-answer')), findsOneWidget);

          // Draft skill card
          await tester.ensureVisible(find.byKey(const Key('draft-test')));
          await tester.tap(find.byKey(const Key('draft-test')));
          await tester.pumpAndSettle();
          expect(skillTested, isTrue);

          await tester.ensureVisible(find.byKey(const Key('draft-add-routine')));
          await tester.tap(find.byKey(const Key('draft-add-routine')));
          await tester.pumpAndSettle();
          expect(addedToRoutine, isTrue);

          await tester.ensureVisible(find.byKey(const Key('draft-save')));
          await tester.tap(find.byKey(const Key('draft-save')));
          await tester.pumpAndSettle();
          expect(savedSkillName, equals('Export CRM CSV'));

          // Install card
          await tester.ensureVisible(find.byKey(const Key('install-consent')));
          await tester.tap(find.byKey(const Key('install-consent')));
          await tester.pumpAndSettle();
          expect(pluginInstalled, isTrue);
          expect(
            tester.widget<HugoButton>(find.byKey(const Key('install-consent'))).onPressed,
            isNull,
          );

          // Conflict card
          await tester.ensureVisible(find.byKey(const Key('conflict-keep-local')));
          await tester.tap(find.byKey(const Key('conflict-keep-local')));
          await tester.pumpAndSettle();
          expect(conflictChoice, equals(HugoConflictResolution.keepLocal));
          expect(
            find.byKey(const Key('conflict-recorded-resolution')),
            findsOneWidget,
          );

          // Sign-in card
          await tester.ensureVisible(find.byKey(const Key('screen-takeover')));
          await tester.tap(find.byKey(const Key('screen-takeover')));
          await tester.pumpAndSettle();
          expect(signInTakenOver, isTrue);

          await tester.ensureVisible(find.byKey(const Key('signin-finish')));
          await tester.tap(find.byKey(const Key('signin-finish')));
          await tester.pumpAndSettle();
          expect(signInFinished, isTrue);
        }
      },
    );
  });
}
