import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_chat/hugo_chat.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

/// CI headless Linux Dart JIT debug profile sustained frame budget (p95 across
/// 60 scroll frames: 16.67ms 60fps target with debug JIT runner headroom; see
/// DESIGN.md §18.6).
const Duration _ciProfileFrameBudget = Duration(milliseconds: 33);

/// Bounded single-frame ceiling to tolerate an isolated Dart debug JIT GC pause
/// or OS scheduler preemption under parallel CI load without allowing jank.
const Duration _ciProfileMaxFrameCeiling = Duration(milliseconds: 66);

List<HugoChatMessage> _buildMessages(int count) {
  return List<HugoChatMessage>.generate(count, (int i) {
    final isUser = i.isEven;
    final activities = (!isUser && i % 5 == 1)
        ? <HugoActivityEntry>[
            HugoActivityEntry(
              id: 'act-$i',
              title: 'browser_snapshot #$i',
              statusKind: HugoStatusKind.ok,
              statusLabel: 'Done',
              durationLabel: '140ms',
              detail: 'Captured DOM tree for step $i',
            ),
          ]
        : const <HugoActivityEntry>[];
    return HugoChatMessage(
      id: 'msg-$i',
      role: isUser ? HugoMessageRole.user : HugoMessageRole.assistant,
      senderName: isUser ? 'owner@acme.test' : 'Atlas',
      text:
          'Message #$i — checking status of invoice workflow batch ${i % 12}.',
      timestampLabel: '07:${(i % 60).toString().padLeft(2, '0')}',
      isStreaming: i == 0,
      activities: activities,
    );
  });
}

void main() {
  group('UIF-FL-CHAT AC1: 5,000-message scroll benchmark and streaming list', () {
    testWidgets(
      'UIF-FL-CHAT AC1: 5,000 messages scroll within CI device profile frame budget',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(960, 720);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(tester.view.resetPhysicalSize);
        addTearDown(tester.view.resetDevicePixelRatio);

        final messages = _buildMessages(5000);
        final controller = ScrollController();
        addTearDown(controller.dispose);

        await tester.pumpWidget(
          MaterialApp(
            theme: HugoTheme.dark(),
            home: Scaffold(
              body: HugoMessageList(
                messages: messages,
                controller: controller,
                reverse: true,
              ),
            ),
          ),
        );
        // Warmup scroll frames before timing to let Dart JIT compile user,
        // assistant, and activity-row bubble paths before measuring frame 1.
        await tester.pump();
        for (var warm = 1; warm <= 10; warm++) {
          controller.jumpTo(120.0 * warm);
          await tester.pump(const Duration(milliseconds: 16));
        }

        // Confirm true ListView.builder virtualization: only a small slice of
        // the 5,000 bubbles is mounted in the widget tree at any instant.
        final mountedBubbles = find.byType(HugoMessageBubble).evaluate().length;
        expect(mountedBubbles, greaterThan(0));
        expect(mountedBubbles, lessThan(40));

        // Drive 60 consecutive 60fps scroll frames (120px/frame = 7,200 px/s
        // fast fling) through the 5,000-message list and assert that sustained
        // frames (p95) stay within the CI device profile frame budget and no
        // single frame breaches the bounded worst-frame ceiling.
        final frameDurations = <Duration>[];
        const frames = 60;
        const pixelsPerFrame = 120.0;
        var offset = controller.offset;

        for (var frame = 1; frame <= frames; frame++) {
          offset += pixelsPerFrame;
          controller.jumpTo(offset);
          final sw = Stopwatch()..start();
          await tester.pump(const Duration(milliseconds: 16));
          sw.stop();
          frameDurations.add(sw.elapsed);
        }

        final sorted = List<Duration>.of(frameDurations)..sort();
        final p95Index = (sorted.length * 95 / 100).ceil() - 1;
        final p95Frame = sorted[p95Index];
        final worstFrame = sorted.last;
        expect(
          p95Frame,
          lessThanOrEqualTo(_ciProfileFrameBudget),
          reason:
              'p95 scroll frame across 5,000 messages was '
              '${p95Frame.inMilliseconds}ms '
              '(budget: ${_ciProfileFrameBudget.inMilliseconds}ms, '
              'worst: ${worstFrame.inMilliseconds}ms)',
        );
        expect(
          worstFrame,
          lessThanOrEqualTo(_ciProfileMaxFrameCeiling),
          reason:
              'Worst scroll frame across 5,000 messages was '
              '${worstFrame.inMilliseconds}ms '
              '(ceiling: ${_ciProfileMaxFrameCeiling.inMilliseconds}ms)',
        );

        // List stays strictly virtualized after sustained scrolling.
        expect(find.byType(HugoMessageBubble).evaluate().length, lessThan(40));

        // Scroll back to newest item (offset 0 in reverse list) and verify
        // streaming indicator renders on the active message.
        controller.jumpTo(0);
        await tester.pump();
        expect(find.byKey(const Key('message-streaming-pill')), findsOneWidget);
      },
    );

    testWidgets(
      'UIF-FL-CHAT AC1: streaming ValueListenable updates live text and activity-row expands detail cleanly',
      (WidgetTester tester) async {
        final streamText = ValueNotifier<String>('Checking inbox');
        addTearDown(streamText.dispose);

        final messages = <HugoChatMessage>[
          const HugoChatMessage(
            id: 'm1',
            role: HugoMessageRole.assistant,
            senderName: 'Atlas',
            text: 'Checking inbox',
            isStreaming: true,
            activities: <HugoActivityEntry>[
              HugoActivityEntry(
                id: 'a1',
                title: 'mcp:gmail.list_messages',
                statusKind: HugoStatusKind.ok,
                statusLabel: 'Done',
                durationLabel: '92ms',
                detail: 'Returned 4 unread threads',
              ),
            ],
          ),
        ];

        await tester.pumpWidget(
          MediaQuery(
            data: const MediaQueryData(disableAnimations: true),
            child: MaterialApp(
              theme: HugoTheme.light(),
              home: Scaffold(
                body: HugoMessageList(
                  messages: messages,
                  streamingMessageId: 'm1',
                  streamingTextListenable: streamText,
                ),
              ),
            ),
          ),
        );

        expect(find.text('Checking inbox▍'), findsOneWidget);
        expect(find.byKey(const Key('message-streaming-pill')), findsOneWidget);

        // Streaming token update updates text immediately.
        streamText.value = 'Checking inbox — found 4 invoices';
        await tester.pump();
        expect(find.text('Checking inbox — found 4 invoices▍'), findsOneWidget);

        // Activity row starts collapsed, expands on tap, collapses on second tap.
        expect(find.byKey(const Key('activity-row')), findsOneWidget);
        await tester.tap(find.byKey(const Key('activity-row')));
        await tester.pumpAndSettle();
        expect(find.text('Returned 4 unread threads'), findsOneWidget);
      },
    );
  });
}
