import 'dart:async';

import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_chat/hugo_chat.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

void main() {
  group('UIF-FL-CHAT AC3: composer and live screen interactions', () {
    testWidgets(
      'UIF-FL-CHAT AC3: composer handles attachments, slash menu, model/mode chips, send, and cancel',
      (WidgetTester tester) async {
        String? sentText;
        List<HugoAttachment> sentAttachments = const <HugoAttachment>[];
        HugoSlashCommand? chosenSlash;
        HugoModelOption? chosenModel;
        HugoApprovalMode chosenMode = HugoApprovalMode.ask;
        var attachClicks = 0;
        var cancelClicks = 0;
        var newConvClicks = 0;
        var attachments = <HugoAttachment>[
          const HugoAttachment(id: 'f1', name: 'q4.csv', sizeLabel: '24 KB'),
        ];

        await tester.pumpWidget(
          MaterialApp(
            theme: HugoTheme.dark(botAccent: HugoBotAccent.teal),
            home: StatefulBuilder(
              builder: (BuildContext context, StateSetter setState) {
                return Scaffold(
                  body: Padding(
                    padding: const EdgeInsets.all(16),
                    child: HugoComposer(
                      attachments: attachments,
                      slashCommands: const <HugoSlashCommand>[
                        HugoSlashCommand(
                          id: 'teach',
                          trigger: '/teach',
                          title: 'Teach a task',
                          description: 'Record browser steps',
                        ),
                        HugoSlashCommand(
                          id: 'routine',
                          trigger: '/routine',
                          title: 'Create routine',
                          description: 'Schedule recurring run',
                        ),
                      ],
                      modelOptions: const <HugoModelOption>[
                        HugoModelOption(
                          id: 'claude-sonnet',
                          label: 'Claude Sonnet',
                          roleLabel: 'Work',
                        ),
                        HugoModelOption(
                          id: 'gpt-mini',
                          label: 'GPT Mini',
                          roleLabel: 'Upkeep',
                        ),
                      ],
                      selectedModelId: chosenModel?.id ?? 'claude-sonnet',
                      approvalMode: chosenMode,
                      isRunning: true,
                      onAttachFile: () => attachClicks += 1,
                      onRemoveAttachment: (HugoAttachment a) {
                        setState(() {
                          attachments = attachments
                              .where((HugoAttachment x) => x.id != a.id)
                              .toList();
                        });
                      },
                      onSelectSlashCommand: (HugoSlashCommand cmd) =>
                          chosenSlash = cmd,
                      onSelectModel: (HugoModelOption opt) =>
                          setState(() => chosenModel = opt),
                      onSelectMode: (HugoApprovalMode mode) =>
                          setState(() => chosenMode = mode),
                      onCancelRun: () => cancelClicks += 1,
                      onNewConversation: () => newConvClicks += 1,
                      onSend: (String text, List<HugoAttachment> files) {
                        sentText = text;
                        sentAttachments = files;
                      },
                    ),
                  ),
                );
              },
            ),
          ),
        );

        // Attachment chip renders and attach-file triggers callback.
        expect(find.byKey(const Key('composer-attachments')), findsOneWidget);
        expect(find.byKey(const Key('attachment-f1')), findsOneWidget);
        await tester.tap(find.byKey(const Key('attach-file')));
        expect(attachClicks, equals(1));

        // Typing '/tea' opens slash menu filtered to '/teach'; selecting invokes callback.
        await tester.enterText(find.byKey(const Key('composer-input')), '/tea');
        await tester.pump();
        expect(find.byKey(const Key('composer-slash-menu')), findsOneWidget);
        expect(find.byKey(const Key('slash-item-teach')), findsOneWidget);
        expect(find.byKey(const Key('slash-item-routine')), findsNothing);
        await tester.tap(find.byKey(const Key('slash-item-teach')));
        await tester.pump();
        expect(chosenSlash?.id, equals('teach'));
        expect(find.byKey(const Key('composer-slash-menu')), findsNothing);

        // Model picker chip opens menu and selects model.
        await tester.tap(find.byKey(const Key('bot-model-pick')));
        await tester.pump();
        await tester.tap(find.byKey(const Key('model-option-gpt-mini')));
        await tester.pump();
        expect(chosenModel?.id, equals('gpt-mini'));

        // Mode picker chip opens menu and switches approval mode.
        await tester.tap(find.byKey(const Key('bot-mode-pick')));
        await tester.pump();
        await tester.tap(find.byKey(const Key('mode-option-strict')));
        await tester.pump();
        expect(chosenMode, equals(HugoApprovalMode.strict));

        // Cancel run & new conversation controls fire.
        await tester.tap(find.byKey(const Key('run-cancel')));
        expect(cancelClicks, equals(1));
        await tester.tap(find.byKey(const Key('conv-new')));
        expect(newConvClicks, equals(1));

        // Send posts text + staged attachments.
        await tester.enterText(
          find.byKey(const Key('composer-input')),
          'Summarize q4.csv',
        );
        await tester.pump();
        await tester.tap(find.byKey(const Key('composer-send')));
        await tester.pumpAndSettle();
        expect(sentText, equals('Summarize q4.csv'));
        expect(sentAttachments.map((HugoAttachment a) => a.name), equals(<String>['q4.csv']));

        // Removing attachment clears attachment strip.
        await tester.tap(find.byIcon(Icons.close).first);
        await tester.pump();
        expect(find.byKey(const Key('composer-attachments')), findsNothing);
      },
    );

    testWidgets(
      'UIF-FL-CHAT AC3: live screen streams frames, supports pinch zoom, and fences input capture to takeover',
      (WidgetTester tester) async {
        final frames = StreamController<HugoLiveFrame>();
        addTearDown(frames.close);

        final capturedEvents = <HugoScreenInputEvent>[];
        final transformController = TransformationController();
        addTearDown(transformController.dispose);

        var takenOver = false;
        var restartCount = 0;

        await tester.pumpWidget(
          MaterialApp(
            theme: HugoTheme.dark(),
            home: StatefulBuilder(
              builder: (BuildContext context, StateSetter setState) {
                return Scaffold(
                  body: Padding(
                    padding: const EdgeInsets.all(16),
                    child: SizedBox(
                      width: 640,
                      child: HugoLiveScreen(
                        computerName: 'atlas-chrome-01',
                        frameStream: frames.stream,
                        takenOver: takenOver,
                        transformationController: transformController,
                        onTakeOver: () => setState(() => takenOver = true),
                        onHandBack: () => setState(() => takenOver = false),
                        onRestartBrowser: () => restartCount += 1,
                        onInput: capturedEvents.add,
                      ),
                    ),
                  ),
                );
              },
            ),
          ),
        );

        // Placeholder before first frame; emits live frame over Stream.
        expect(find.byKey(const Key('live-screen-placeholder')), findsOneWidget);
        frames.add(
          const HugoLiveFrame(
            sequence: 1,
            width: 1280,
            height: 720,
            caption: 'CRM Dashboard Frame #1',
          ),
        );
        await tester.pump();
        expect(find.byKey(const Key('live-screen-frame-1')), findsOneWidget);
        expect(find.text('Bot driving'), findsOneWidget);

        // Input capture is strictly FENCED while bot is driving (takenOver == false).
        final inputLayer = find.byKey(const Key('live-screen-input-layer'));
        await tester.tap(inputLayer);
        await tester.pump();
        expect(capturedEvents, isEmpty);

        // Pinch zoom via TransformationController updates zoom indicator and resets cleanly.
        transformController.value = Matrix4.diagonal3Values(2.0, 2.0, 1.0);
        await tester.pump();
        expect(find.text('200%'), findsOneWidget);
        await tester.tap(find.byKey(const Key('live-screen-zoom-reset')));
        await tester.pump();
        expect(find.text('100%'), findsOneWidget);

        // Take over enables input capture (pointer + keyboard) with scaled remote coordinates.
        await tester.tap(find.byKey(const Key('screen-takeover')));
        await tester.pump();
        expect(find.text('You are in control'), findsOneWidget);
        expect(find.byKey(const Key('screen-handback')), findsOneWidget);

        await tester.tap(inputLayer);
        await tester.pump();
        expect(
          capturedEvents.whereType<HugoPointerDownEvent>(),
          isNotEmpty,
        );
        final down = capturedEvents.whereType<HugoPointerDownEvent>().first;
        expect(down.x, inInclusiveRange(0.0, 1280.0));
        expect(down.y, inInclusiveRange(0.0, 720.0));

        await tester.sendKeyEvent(LogicalKeyboardKey.keyA);
        await tester.pump();
        expect(capturedEvents.whereType<HugoKeyInputEvent>(), isNotEmpty);

        // Browser restart + hand back.
        await tester.tap(find.byKey(const Key('browser-restart')));
        expect(restartCount, equals(1));

        await tester.tap(find.byKey(const Key('screen-handback')));
        await tester.pump();
        expect(find.text('Bot driving'), findsOneWidget);

        // After handback, pointer taps are fenced again.
        final countBefore = capturedEvents.length;
        await tester.tap(inputLayer);
        await tester.pump();
        expect(capturedEvents.length, equals(countBefore));
      },
    );

    testWidgets(
      'UIF-FL-CHAT AC3: composer and live screen render cleanly across dark, light, and high-contrast themes with reduce-motion',
      (WidgetTester tester) async {
        for (final mode in HugoThemeMode.values) {
          await tester.pumpWidget(
            MediaQuery(
              data: const MediaQueryData(disableAnimations: true),
              child: MaterialApp(
                key: ValueKey<HugoThemeMode>(mode),
                theme: HugoTheme.build(mode: mode, botAccent: HugoBotAccent.sky),
                home: Scaffold(
                  body: SingleChildScrollView(
                    child: Column(
                      children: <Widget>[
                        HugoLiveScreen(
                          computerName: 'companion-$mode',
                          initialFrame: const HugoLiveFrame(
                            sequence: 1,
                            caption: 'Live frame',
                          ),
                          onTakeOver: () {},
                          onRestartBrowser: () {},
                        ),
                        const SizedBox(height: 12),
                        HugoComposer(
                          modelOptions: const <HugoModelOption>[
                            HugoModelOption(id: 'work', label: 'Work Model'),
                          ],
                          onSend: (_, _) {},
                          onAttachFile: () {},
                        ),
                      ],
                    ),
                  ),
                ),
              ),
            ),
          );
          await tester.pump();
          expect(find.byKey(const Key('live-screen')), findsOneWidget);
          expect(find.byKey(const Key('composer')), findsOneWidget);
        }
      },
    );
  });
}
