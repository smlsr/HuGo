// Ticket: FL-CHAT
import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/events.gen.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/screen_state.dart';
import 'package:hugo_app/data/data.dart';
import 'package:hugo_app/features/chat/controller.dart';
import 'package:hugo_app/features/chat/screen.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

class _RecordedRequest {
  _RecordedRequest(this.method, this.path, this.data, this.headers);

  final String method;
  final String path;
  final Object? data;
  final Map<String, dynamic> headers;
}

class _FakeHttpAdapter implements HttpClientAdapter {
  _FakeHttpAdapter(this._handler);

  final ResponseBody Function(RequestOptions options) _handler;
  final List<_RecordedRequest> requests = <_RecordedRequest>[];

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    requests.add(
      _RecordedRequest(options.method, options.path, options.data, options.headers),
    );
    return _handler(options);
  }

  @override
  void close({bool force = false}) {}
}

ResponseBody _jsonResponse(Object payload, {int status = 200}) {
  return ResponseBody.fromString(
    jsonEncode(payload),
    status,
    headers: <String, List<String>>{
      Headers.contentTypeHeader: <String>[Headers.jsonContentType],
    },
  );
}

HugoApi _fakeHugoApi(_FakeHttpAdapter adapter) {
  final dio = Dio(BaseOptions(baseUrl: 'https://hugo.localtest.me'))
    ..httpClientAdapter = adapter;
  return createHugoApiClient(dio);
}

ShellPermissions _permissions(List<String> grants) =>
    ShellPermissions.fromPayload(<String, Object?>{'permissions': grants});

const List<String> _ownerGrants = <String>[
  'bot:read',
  'bot:write',
  'conversation:read',
  'conversation:write',
  'run:write',
  'approval:read',
  'approval:answer',
];

void main() {
  group('FL-CHAT (S03 Chat)', () {
    testWidgets(
      'FL-CHAT AC1 sends message via composer-send, streams deltas, expands activity-row and run-usage-receipt',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final adapter = _FakeHttpAdapter((RequestOptions req) {
          if (req.method == 'POST' && req.path.endsWith('/messages')) {
            return _jsonResponse(<String, Object?>{
              'id': 'msg_user_1',
              'bot_id': 'bot_atlas',
              'title': 'Check deployment health',
            });
          }
          return _jsonResponse(<String, Object?>{'items': const <Object>[]});
        });
        final cacheDb = HugoCacheDb.inMemory();
        addTearDown(cacheDb.close);

        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              hugoApiProvider.overrideWithValue(_fakeHugoApi(adapter)),
              hugoCacheDbProvider.overrideWithValue(cacheDb),
              chatAutoLoadProvider.overrideWithValue(false),
              shellPermissionsProvider.overrideWith(
                (ref) async => _permissions(_ownerGrants),
              ),
            ],
            child: MaterialApp(
              theme: HugoTheme.dark(),
              home: const Scaffold(
                body: ChatScreen(botId: 'bot_atlas', conversationId: 'conv_1'),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();

        final container =
            ProviderScope.containerOf(tester.element(find.byType(ChatScreen)));
        const routeKey = ChatRouteKey(
          botId: 'bot_atlas',
          conversationId: 'conv_1',
        );
        final ctrl = container.read(chatControllerProvider(routeKey).notifier);

        var stream = RunStreamState.initial('conv_1').mergeMessages(
          <ChatMessageItem>[
            ChatMessageItem(
              id: 'm_1',
              conversationId: 'conv_1',
              role: 'assistant',
              blocks: const <EventMessageBlock>[
                EventMessageBlock(kind: 'text', text: 'Ready to help.'),
              ],
              createdAt: DateTime.utc(2026, 12, 12, 12, 0),
            ),
          ],
        );
        stream = stream.reduce(
          RunStartedEvent(
            accountId: 'acct_acme',
            deviceId: 'dev_1',
            seq: 1,
            fence: 1,
            at: DateTime.utc(2026, 12, 12, 12, 1),
            botId: 'bot_atlas',
            runId: 'run_1',
            conversationId: 'conv_1',
            data: const RunStartedData(
              runId: 'run_1',
              status: 'running',
              model: 'cloud:xai/grok-4',
            ),
          ),
        );
        stream = stream.reduce(
          ToolStartedEvent(
            accountId: 'acct_acme',
            deviceId: 'dev_1',
            seq: 2,
            fence: 1,
            at: DateTime.utc(2026, 12, 12, 12, 1, 1),
            botId: 'bot_atlas',
            runId: 'run_1',
            conversationId: 'conv_1',
            data: const ToolStartedData(
              callId: 'tc_1',
              tool: 'kubectl.get_pods',
              kind: 'shell',
              summary: 'List staging pods',
              decision: 'allow',
            ),
          ),
        );
        stream = stream.reduce(
          ToolFinishedEvent(
            accountId: 'acct_acme',
            deviceId: 'dev_1',
            seq: 3,
            fence: 1,
            at: DateTime.utc(2026, 12, 12, 12, 1, 2),
            botId: 'bot_atlas',
            runId: 'run_1',
            conversationId: 'conv_1',
            data: const ToolFinishedData(
              callId: 'tc_1',
              tool: 'kubectl.get_pods',
              kind: 'shell',
              summary: 'Listed 4 healthy pods',
              decision: 'allow',
              outcome: 'ok',
              durationMs: 240,
            ),
          ),
        );
        stream = stream.reduce(
          RunFinishedEvent(
            accountId: 'acct_acme',
            deviceId: 'dev_1',
            seq: 4,
            fence: 1,
            at: DateTime.utc(2026, 12, 12, 12, 1, 3),
            botId: 'bot_atlas',
            runId: 'run_1',
            conversationId: 'conv_1',
            data: const RunFinishedData(
              runId: 'run_1',
              status: 'finished',
              usage: EventRunUsage(
                inputTokens: 420,
                outputTokens: 185,
                model: 'cloud:xai/grok-4',
              ),
            ),
          ),
        );

        ctrl.setStateForTesting(
          ChatScreenState(
            botId: 'bot_atlas',
            conversationId: 'conv_1',
            status: HugoScreenStatus.ready,
            stream: stream,
            modelOptions: defaultChatModelOptions(),
            selectedModelId: 'cloud:xai/grok-4',
          ),
        );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('chat-page')), findsOneWidget);
        expect(find.byKey(const Key('activity-row')), findsOneWidget);
        expect(find.byKey(const Key('run-usage-receipt')), findsOneWidget);

        await tester.tap(find.byKey(const Key('activity-row')));
        await tester.pumpAndSettle();
        expect(find.textContaining('240'), findsWidgets);

        await tester.tap(find.byKey(const Key('run-usage-receipt')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('run-usage-receipt-detail')), findsOneWidget);
        expect(find.textContaining('Input: 420'), findsOneWidget);
        expect(find.textContaining('Output: 185'), findsOneWidget);

        await tester.enterText(
          find.byKey(const Key('composer-input')),
          'Check deployment health',
        );
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const Key('composer-send')));
        await tester.pumpAndSettle();

        final postReq = adapter.requests.firstWhere(
          (_RecordedRequest r) => r.method == 'POST' && r.path.endsWith('/messages'),
        );
        expect(postReq.headers['Idempotency-Key'], isNotEmpty);
      },
    );

    testWidgets(
      'FL-CHAT AC2 answers inline approval card via answerApproval and renders inline question card',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final adapter = _FakeHttpAdapter((RequestOptions req) {
          if (req.method == 'POST' && req.path.contains('/approvals/appr_1/answer')) {
            return _jsonResponse(<String, Object?>{
              'id': 'appr_1',
              'status': 'approved',
              'answer': 'approve',
            });
          }
          return _jsonResponse(<String, Object?>{'id': 'ok'});
        });
        final cacheDb = HugoCacheDb.inMemory();
        addTearDown(cacheDb.close);

        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              hugoApiProvider.overrideWithValue(_fakeHugoApi(adapter)),
              hugoCacheDbProvider.overrideWithValue(cacheDb),
              chatAutoLoadProvider.overrideWithValue(false),
              shellPermissionsProvider.overrideWith(
                (ref) async => _permissions(_ownerGrants),
              ),
            ],
            child: MaterialApp(
              theme: HugoTheme.dark(),
              home: const Scaffold(
                body: ChatScreen(botId: 'bot_atlas', conversationId: 'conv_1'),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();

        final container =
            ProviderScope.containerOf(tester.element(find.byType(ChatScreen)));
        const routeKey = ChatRouteKey(
          botId: 'bot_atlas',
          conversationId: 'conv_1',
        );
        final ctrl = container.read(chatControllerProvider(routeKey).notifier);

        var stream = RunStreamState.initial('conv_1');
        stream = stream.reduce(
          ApprovalRequestedEvent(
            accountId: 'acct_acme',
            deviceId: 'dev_1',
            seq: 1,
            fence: 1,
            at: DateTime.utc(2026, 12, 12, 12, 5),
            botId: 'bot_atlas',
            runId: 'run_1',
            conversationId: 'conv_1',
            data: const ApprovalRequestedData(
              id: 'appr_1',
              kind: 'shell',
              summary: 'Restart staging worker',
            ),
          ),
        );
        stream = stream.reduce(
          QuestionAskedEvent(
            accountId: 'acct_acme',
            deviceId: 'dev_1',
            seq: 2,
            fence: 1,
            at: DateTime.utc(2026, 12, 12, 12, 6),
            botId: 'bot_atlas',
            runId: 'run_1',
            conversationId: 'conv_1',
            data: const QuestionAskedData(
              id: 'q_1',
              kind: 'choice',
              prompt: 'Target region?',
              choices: <String>['us-east', 'eu-west'],
            ),
          ),
        );

        ctrl.setStateForTesting(
          ChatScreenState(
            botId: 'bot_atlas',
            conversationId: 'conv_1',
            status: HugoScreenStatus.ready,
            stream: stream,
            modelOptions: defaultChatModelOptions(),
            selectedModelId: 'hugo/smart',
          ),
        );
        await tester.pumpAndSettle();

        expect(find.text('Restart staging worker'), findsOneWidget);
        expect(find.text('Target region?'), findsOneWidget);

        await tester.tap(find.byKey(const Key('approval-allow-once')));
        await tester.pumpAndSettle();

        expect(
          adapter.requests.any(
            (_RecordedRequest r) =>
                r.method == 'POST' && r.path.contains('/approvals/appr_1/answer'),
          ),
          isTrue,
        );
      },
    );

    testWidgets(
      'FL-CHAT AC3 handles attach-file, run-cancel, and conv-new actions',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        String? navigatedConvId;
        final adapter = _FakeHttpAdapter((RequestOptions req) {
          if (req.method == 'POST' && req.path == '/api/v1/blobs/uploads') {
            return _jsonResponse(<String, Object?>{
              'sha256': 'a' * 64,
              'size': 12,
              'content_type': 'text/plain',
              'created_at': '2026-12-12T12:00:00Z',
              'exists': true,
            });
          }
          if (req.method == 'POST' && req.path == '/api/v1/runs/run_active/cancel') {
            return _jsonResponse(<String, Object?>{
              'id': 'run_active',
              'status': 'cancelled',
            });
          }
          if (req.method == 'POST' &&
              req.path == '/api/v1/bots/bot_atlas/conversations') {
            return _jsonResponse(<String, Object?>{
              'id': 'conv_new_99',
              'bot_id': 'bot_atlas',
              'title': 'New conversation',
            });
          }
          return _jsonResponse(<String, Object?>{});
        });
        final cacheDb = HugoCacheDb.inMemory();
        addTearDown(cacheDb.close);

        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              hugoApiProvider.overrideWithValue(_fakeHugoApi(adapter)),
              hugoCacheDbProvider.overrideWithValue(cacheDb),
              chatAutoLoadProvider.overrideWithValue(false),
              chatFilePickerProvider.overrideWithValue(
                () async => ChatPickedFile(
                  name: 'report.txt',
                  bytes: Uint8List.fromList(utf8.encode('hello report')),
                  contentType: 'text/plain',
                ),
              ),
              shellPermissionsProvider.overrideWith(
                (ref) async => _permissions(_ownerGrants),
              ),
            ],
            child: MaterialApp(
              theme: HugoTheme.dark(),
              home: Scaffold(
                body: ChatScreen(
                  botId: 'bot_atlas',
                  conversationId: 'conv_1',
                  onNavigateConversation: (String id) => navigatedConvId = id,
                ),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();

        final container =
            ProviderScope.containerOf(tester.element(find.byType(ChatScreen)));
        const routeKey = ChatRouteKey(
          botId: 'bot_atlas',
          conversationId: 'conv_1',
        );
        final ctrl = container.read(chatControllerProvider(routeKey).notifier);

        final activeStream = RunStreamState.initial('conv_1').reduce(
          RunStartedEvent(
            accountId: 'acct_acme',
            deviceId: 'dev_1',
            seq: 1,
            fence: 1,
            at: DateTime.utc(2026, 12, 12, 12, 0),
            botId: 'bot_atlas',
            runId: 'run_active',
            conversationId: 'conv_1',
            data: const RunStartedData(
              runId: 'run_active',
              status: 'running',
            ),
          ),
        );
        ctrl.setStateForTesting(
          ChatScreenState(
            botId: 'bot_atlas',
            conversationId: 'conv_1',
            status: HugoScreenStatus.ready,
            stream: activeStream,
            modelOptions: defaultChatModelOptions(),
            selectedModelId: 'hugo/smart',
          ),
        );
        await tester.pumpAndSettle();

        await tester.tap(find.byKey(const Key('attach-file')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('composer-attachments')), findsOneWidget);
        expect(find.textContaining('report.txt'), findsWidgets);

        expect(find.byKey(const Key('run-cancel')), findsOneWidget);
        await tester.tap(find.byKey(const Key('run-cancel')));
        await tester.pumpAndSettle();
        expect(
          adapter.requests.any(
            (_RecordedRequest r) => r.path == '/api/v1/runs/run_active/cancel',
          ),
          isTrue,
        );

        await tester.tap(find.byKey(const Key('conv-new')));
        await tester.pumpAndSettle();
        expect(navigatedConvId, equals('conv_new_99'));
      },
    );

    testWidgets(
      'FL-CHAT AC4 model-selector-pill switches model and locks to CLOUD (Managed) under cloud_auto_only',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final adapter = _FakeHttpAdapter((RequestOptions req) {
          if (req.method == 'PATCH' && req.path == '/api/v1/bots/bot_atlas') {
            return _jsonResponse(<String, Object?>{
              'id': 'bot_atlas',
              'name': 'Atlas',
              'approval_mode': 'auto',
            });
          }
          return _jsonResponse(<String, Object?>{});
        });
        final cacheDb = HugoCacheDb.inMemory();
        addTearDown(cacheDb.close);

        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              hugoApiProvider.overrideWithValue(_fakeHugoApi(adapter)),
              hugoCacheDbProvider.overrideWithValue(cacheDb),
              chatAutoLoadProvider.overrideWithValue(false),
              shellPermissionsProvider.overrideWith(
                (ref) async => _permissions(_ownerGrants),
              ),
            ],
            child: MaterialApp(
              theme: HugoTheme.dark(),
              home: const Scaffold(
                body: ChatScreen(botId: 'bot_atlas', conversationId: 'conv_1'),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('model-selector-pill')), findsOneWidget);
        await tester.tap(find.byKey(const Key('model-selector-pill')));
        await tester.pumpAndSettle();
        expect(find.textContaining('Model set to'), findsOneWidget);

        await tester.pumpWidget(const SizedBox.shrink());
        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              hugoApiProvider.overrideWithValue(_fakeHugoApi(adapter)),
              hugoCacheDbProvider.overrideWithValue(cacheDb),
              chatAutoLoadProvider.overrideWithValue(false),
              chatModelLockModeProvider.overrideWithValue('cloud_auto_only'),
              shellPermissionsProvider.overrideWith(
                (ref) async => _permissions(_ownerGrants),
              ),
            ],
            child: MaterialApp(
              theme: HugoTheme.dark(),
              home: const Scaffold(
                body: ChatScreen(botId: 'bot_atlas', conversationId: 'conv_1'),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.text('CLOUD (Managed)'), findsOneWidget);
        final lockedPill = tester.widget<HugoChip>(
          find.byKey(const Key('model-selector-pill')),
        );
        expect(lockedPill.enabled, isFalse);
      },
    );

    testWidgets(
      'FL-CHAT AC5 gates mutations with getMyPermissions for viewer@acme.test',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              chatAutoLoadProvider.overrideWithValue(false),
              shellPermissionsProvider.overrideWith(
                (ref) async => _permissions(
                  const <String>['bot:read', 'conversation:read'],
                ),
              ),
            ],
            child: MaterialApp(
              theme: HugoTheme.dark(),
              home: const Scaffold(
                body: ChatScreen(botId: 'bot_atlas', conversationId: 'conv_1'),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('conv-new')), findsNothing);
        final modelChip = tester.widget<HugoChip>(
          find.byKey(const Key('bot-model-pick')),
        );
        expect(modelChip.enabled, isFalse);
        final modeChip = tester.widget<HugoChip>(
          find.byKey(const Key('bot-mode-pick')),
        );
        expect(modeChip.enabled, isFalse);
        final pillChip = tester.widget<HugoChip>(
          find.byKey(const Key('model-selector-pill')),
        );
        expect(pillChip.enabled, isFalse);
        expect(find.byKey(const Key('chat-readonly-pill')), findsOneWidget);
        expect(find.text('Read only'), findsOneWidget);
      },
    );

    testWidgets(
      'FL-CHAT AC6 renders all five states (loading, empty, error, ready, offline) and satisfies NFR checks',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              chatAutoLoadProvider.overrideWithValue(false),
              shellPermissionsProvider.overrideWith(
                (ref) async => _permissions(_ownerGrants),
              ),
            ],
            child: MaterialApp(
              theme: HugoTheme.dark(),
              home: const Scaffold(
                body: ChatScreen(botId: 'bot_atlas', conversationId: 'conv_1'),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();

        final container =
            ProviderScope.containerOf(tester.element(find.byType(ChatScreen)));
        const routeKey = ChatRouteKey(
          botId: 'bot_atlas',
          conversationId: 'conv_1',
        );
        final ctrl = container.read(chatControllerProvider(routeKey).notifier);

        for (final status in HugoScreenStatus.values) {
          ctrl.setStateForTesting(
            ChatScreenState(
              botId: 'bot_atlas',
              conversationId: 'conv_1',
              status: status,
              stream: RunStreamState.initial('conv_1'),
              modelOptions: defaultChatModelOptions(),
              selectedModelId: 'hugo/smart',
              errorMessage:
                  status == HugoScreenStatus.error ? 'Load failed.' : null,
            ),
          );
          await tester.pumpAndSettle();

          expect(find.byKey(const Key('chat-page')), findsOneWidget);
          switch (status) {
            case HugoScreenStatus.loading:
              expect(
                find.byKey(const Key('screen-state-loading')),
                findsOneWidget,
              );
            case HugoScreenStatus.empty:
              expect(
                find.byKey(const Key('screen-state-empty')),
                findsOneWidget,
              );
            case HugoScreenStatus.error:
              expect(
                find.byKey(const Key('screen-state-error')),
                findsOneWidget,
              );
            case HugoScreenStatus.offline:
              expect(find.byKey(const Key('offline-banner')), findsOneWidget);
            case HugoScreenStatus.ready:
              expect(
                find.byKey(const Key('screen-state-ready')),
                findsOneWidget,
              );
          }
        }

        final dir = Directory('lib/features/chat');
        final files = dir
            .listSync(recursive: true)
            .whereType<File>()
            .where((File f) => f.path.endsWith('.dart'))
            .toList();
        expect(files, isNotEmpty);
        final forbiddenDto = RegExp(r'factory\s+\w+\.fromJson\s*\(');
        final crossFeature = RegExp(r'\.\./(login|roster|bot_panel|create_bot)/');
        for (final file in files) {
          final src = file.readAsStringSync();
          expect(forbiddenDto.hasMatch(src), isFalse, reason: file.path);
          expect(crossFeature.hasMatch(src), isFalse, reason: file.path);
        }
      },
    );
  });
}
