import 'package:material_ui/material_ui.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_attention/hugo_attention.dart';
import 'package:hugo_app/platform/build_info.dart';
import 'package:hugo_app/platform/mobile/mobile.dart';

void main() {
  group('MOB-NATIVE Share Sheet, Live Activities, and Force Update', () {
    // AC1: Given a URL shared from the OS share sheet, when the user picks
    // bot `atlas`, then a message is sent to `atlas`.
    testWidgets('AC1: shared URL sent to bot atlas creates message with Idempotency-Key', (tester) async {
      final sent = <(String, String, List<HugoSharedAttachment>, String)>[];
      final controller = HugoShareSheetController(
        isSignedIn: () => true,
        sendSharedMessage: ({
          required botId,
          required text,
          required attachments,
          required idempotencyKey,
        }) async {
          sent.add((botId, text, attachments, idempotencyKey));
          return '01JCONV_ATLAS_1';
        },
      );

      HugoShareOutcome? completedOutcome;
      await tester.pumpWidget(
        MaterialApp(
          home: HugoShareSheetView(
            controller: controller,
            isSignedIn: true,
            payload: const HugoSharedPayload(
              text: 'Please summarize this release',
              url: 'https://hugo.ai/releases/v0.1.0',
              sourceApp: 'Safari',
            ),
            bots: <Bot>[
              Bot(id: '01JBOT_ATLAS', name: 'Atlas'),
              Bot(id: '01JBOT_HERA', name: 'Hera'),
            ],
            onSent: (outcome) => completedOutcome = outcome,
          ),
        ),
      );

      expect(find.byKey(const Key('share-sheet-view')), findsOneWidget);
      expect(find.textContaining('https://hugo.ai/releases/v0.1.0'), findsOneWidget);

      await tester.tap(find.byKey(const Key('share-sheet-send-btn')));
      await tester.pumpAndSettle();

      expect(sent, hasLength(1));
      expect(sent.single.$1, '01JBOT_ATLAS');
      expect(sent.single.$2, contains('https://hugo.ai/releases/v0.1.0'));
      expect(sent.single.$4, isNotEmpty);
      expect(completedOutcome?.status, HugoShareOutcomeStatus.sent);
      expect(completedOutcome?.conversationId, '01JCONV_ATLAS_1');
    });

    // AC2: Given the app is signed out, when the share sheet opens,
    // then it prompts to sign in and sends no message.
    testWidgets('AC2: signed-out share sheet prompts sign-in and blocks submission', (tester) async {
      var sendCalls = 0;
      var signInRequested = false;

      final controller = HugoShareSheetController(
        isSignedIn: () => false,
        sendSharedMessage: ({
          required botId,
          required text,
          required attachments,
          required idempotencyKey,
        }) async {
          sendCalls += 1;
          return 'should-never-happen';
        },
      );

      final directOutcome = await controller.submitShare(
        payload: const HugoSharedPayload(url: 'https://example.com'),
        botId: '01JBOT_ATLAS',
      );
      expect(directOutcome.status, HugoShareOutcomeStatus.signInRequired);
      expect(sendCalls, 0);

      await tester.pumpWidget(
        MaterialApp(
          home: HugoShareSheetView(
            controller: controller,
            isSignedIn: false,
            payload: const HugoSharedPayload(url: 'https://example.com'),
            bots: <Bot>[Bot(id: '01JBOT_ATLAS', name: 'Atlas')],
            onRequestSignIn: () => signInRequested = true,
          ),
        ),
      );

      expect(find.byKey(const Key('share-sheet-signin-prompt')), findsOneWidget);
      expect(find.byKey(const Key('share-sheet-send-btn')), findsNothing);

      await tester.tap(find.byKey(const Key('share-sheet-signin-btn')));
      await tester.pump();
      expect(signInRequested, isTrue);
      expect(sendCalls, 0);
    });

    // AC3: Given a photo shared into the mobile app, it is delivered to the chosen bot.
    test('AC3: photo attachment share forwards attachment metadata to atlas', () async {
      final sent = <(String, String, List<HugoSharedAttachment>)>[];
      final controller = HugoShareSheetController(
        isSignedIn: () => true,
        sendSharedMessage: ({
          required botId,
          required text,
          required attachments,
          required idempotencyKey,
        }) async {
          sent.add((botId, text, attachments));
          return '01JCONV_PHOTO';
        },
      );

      final outcome = await controller.submitShare(
        botId: '01JBOT_ATLAS',
        payload: const HugoSharedPayload(
          attachments: <HugoSharedAttachment>[
            HugoSharedAttachment(
              name: 'whiteboard.jpg',
              uri: 'file:///tmp/whiteboard.jpg',
              mimeType: 'image/jpeg',
              sizeBytes: 245760,
            ),
          ],
        ),
      );
      expect(outcome.status, HugoShareOutcomeStatus.sent);
      expect(sent.single.$3.single.isImage, isTrue);
      expect(sent.single.$3.single.name, 'whiteboard.jpg');
    });

    // AC_CR009_1: ForceUpdateScreen invokes Android Play IMMEDIATE / iOS App Store
    // update intent and ActivityKit Live Activity carries explicit text status label.
    testWidgets('AC_CR009_1: ForceUpdateScreen launches store update intent and Live Activity carries attention text label', (tester) async {
      final updateAdapter = FakeHugoMobileUpdateAdapter();
      final updateCtrl = HugoMobileUpdateController(
        adapter: updateAdapter,
        platform: HugoMobileStorePlatform.android,
        buildInfo: UiBuildInfo.resolve(
          version: '0.1.0.10.123456789',
          baseVersion: '0.1.0',
          build: '10',
          commit: '123456789abcdef',
          shortHash: '123456789',
          buildDate: '2026-12-12T00:00:00Z',
        ),
      );

      // HTTP 426 Upgrade Required forces update requirement.
      final enforced = updateCtrl.inspectServerResponse(
        statusCode: 426,
        headers: const <String, String>{
          'X-Hugo-Client-Update': 'required',
          'X-Hugo-Min-Version': '0.2.0',
          'X-Hugo-Update-Url': 'https://play.google.com/store/apps/details?id=ai.hugo.app',
          'X-Hugo-Release-Notes-Url': 'https://hugo.ai/releases/0.2.0',
        },
      );
      expect(enforced, isTrue);
      expect(updateCtrl.requiresImmediateUpdate, isTrue);

      await tester.pumpWidget(
        MaterialApp(
          home: ForceUpdateScreen(
            controller: updateCtrl,
            requirement: updateCtrl.activeRequirement!,
          ),
        ),
      );

      expect(find.byKey(const Key('force-update-screen')), findsOneWidget);
      expect(find.textContaining('0.1.0.10.123456789'), findsOneWidget);
      expect(find.text('Update on Google Play'), findsOneWidget);

      await tester.tap(find.byKey(const Key('force-update-action-btn')));
      await tester.pumpAndSettle();
      expect(updateAdapter.launchedUpdates, hasLength(1));
      expect(updateAdapter.launchedUpdates.single.$1, HugoMobileStorePlatform.android);
      expect(find.text('Store update launched'), findsOneWidget);

      await tester.tap(find.byKey(const Key('force-update-release-notes-link')));
      await tester.pumpAndSettle();
      expect(updateAdapter.openedReleaseNotes, <String>['https://hugo.ai/releases/0.2.0']);

      // Live Activity carries visible attention text label alongside AttentionState.
      final widgetAdapter = FakeHugoMobileWidgetsAdapter();
      final widgetCtrl = HugoMobileWidgetsController(adapter: widgetAdapter);
      final snap = computeAttentionState(
        const AttentionSignals(pendingApprovals: 2, activeRuns: 1),
      );
      final la = await widgetCtrl.updateRunLiveActivity(
        runId: '01JRUN_9',
        botId: '01JBOT_ATLAS',
        botName: 'Atlas',
        conversationId: '01JCONV_1',
        stepTitle: 'Waiting for approval',
        snapshot: snap,
        progress: 0.65,
      );
      expect(la.attentionState, AttentionState.attentionNeeded);
      expect(la.statusLabel, 'Needs input (2)');
      expect(widgetAdapter.activeLiveActivities['01JRUN_9']?.statusLabel, 'Needs input (2)');
    });
  });
}
