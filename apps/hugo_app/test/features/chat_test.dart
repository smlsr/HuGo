// Ticket: FL-CHAT
import 'dart:async';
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
import 'package:hugo_chat/hugo_chat.dart';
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
      Headers.contentTypeHeader: <String>[
        status >= 400 ? 'application/problem+json' : Headers.jsonContentType,
      ],
    },
  );
}

HugoApi _fakeHugoApi(HttpClientAdapter adapter) {
  final dio = Dio(BaseOptions(baseUrl: 'https://hugo.localtest.me'))
    ..httpClientAdapter = adapter;
  return createHugoApiClient(dio);
}

ShellPermissions _permissions(List<String> grants) =>
    ShellPermissions.fromPayload(<String, Object?>{'permissions': grants});

const List<String> _ownerGrants = <String>[
  'bot:read',
  'bot:write',
  'blob:write',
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
        final blobRequests = <_RecordedRequest>[];
        final uploadedCalls = <({Uri url, String method, Map<String, String> headers, List<int> bytes})>[];
        var blobCallIdx = 0;

        final adapter = _FakeHttpAdapter((RequestOptions req) {
          if (req.method == 'POST' && req.path == '/api/v1/blobs/uploads') {
            final body = req.data is Map
                ? Map<String, Object?>.from(req.data as Map)
                : (req.data is String
                    ? Map<String, Object?>.from(
                        jsonDecode(req.data as String) as Map,
                      )
                    : <String, Object?>{});
            blobRequests.add(
              _RecordedRequest(req.method, req.path, body, req.headers),
            );
            blobCallIdx++;
            if (blobCallIdx == 1) {
              // Step 1: non-existent blob -> returns presigned upload URL.
              return _jsonResponse(<String, Object?>{
                'sha256': 'a' * 64,
                'size': 12,
                'content_type': 'text/plain',
                'created_at': '2026-12-12T12:00:00Z',
                'exists': false,
                'upload_url': 'https://storage.googleapis.com/hugo-bucket/blob-1?sig=abc',
                'upload_method': 'PUT',
                'upload_headers': <String, String>{
                  'Content-Type': 'text/plain',
                  'X-Goog-Meta-Digest': 'sha256',
                },
              });
            }
            // Step 3: finalize returns exists: true.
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
              chatBlobByteUploaderProvider.overrideWithValue(
                ({
                  required Uri uploadUrl,
                  required String method,
                  required Map<String, String> headers,
                  required List<int> bytes,
                  required String contentType,
                }) async {
                  uploadedCalls.add((
                    url: uploadUrl,
                    method: method,
                    headers: headers,
                    bytes: bytes,
                  ));
                },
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
            selectedModelId: kCloudAutoOptionId,
          ),
        );
        await tester.pumpAndSettle();

        await tester.tap(find.byKey(const Key('attach-file')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('composer-attachments')), findsOneWidget);
        expect(find.textContaining('report.txt'), findsWidgets);

        // Finding #4: 3-step upload (init -> unsigned PUT -> finalize with distinct Idempotency-Key).
        expect(blobRequests, hasLength(2));
        expect((blobRequests[0].data as Map)['finalize'], isNull);
        expect((blobRequests[1].data as Map)['finalize'], isTrue);
        expect(
          blobRequests[0].headers['Idempotency-Key'],
          isNot(equals(blobRequests[1].headers['Idempotency-Key'])),
        );
        expect(uploadedCalls, hasLength(1));
        expect(uploadedCalls.single.method, equals('PUT'));
        expect(
          uploadedCalls.single.headers['X-Goog-Meta-Digest'],
          equals('sha256'),
        );
        expect(
          uploadedCalls.single.headers.keys.any(
            (String k) => k.toLowerCase() == 'authorization',
          ),
          isFalse,
        );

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
        expect(find.byKey(const Key('model-selector-popover')), findsOneWidget);
        await tester.tap(
          find.byKey(const Key('model-popover-option-cloud:xai/grok-4')),
        );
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
        expect(
          find.byKey(const Key('model-selector-managed-tooltip')),
          findsOneWidget,
        );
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
        final forbiddenSdks = RegExp(
          r'\b(auth0|okta_sdk|msal|firebase_auth|keycloak|clerk|supabase|datadog|dd_trace|statsd|prometheus|cognito)\b',
          caseSensitive: false,
        );
        final forbiddenRole = RegExp(
          r'''\b(user\.role|member\.role|account\.role|me\.role|role\s*[!=]=\s*['"](owner|admin|operator|member|viewer)['"]|isAdmin\b|isOwner\b|isOperator\b)''',
        );
        final forbiddenVersion = RegExp(r'''['"]0\.1\.0(\.\d+)?['"]''');
        final forbiddenRawHttp = RegExp(
          r'''package:http/|\bHttpClient\s*\(''',
        );
        final forbiddenApiDio = RegExp(
          r'''\bdio\.\w+\([^)]*/api/v1/''',
        );
        final forbiddenDto = RegExp(r'factory\s+\w+\.fromJson\s*\(');
        final crossFeature = RegExp(
          r'(\.\./|package:hugo_app/features/)(login|roster|bot_panel|create_bot)/',
        );
        for (final file in files) {
          final src = file.readAsStringSync();
          expect(forbiddenSdks.hasMatch(src), isFalse, reason: file.path);
          expect(forbiddenRole.hasMatch(src), isFalse, reason: file.path);
          expect(forbiddenVersion.hasMatch(src), isFalse, reason: file.path);
          expect(forbiddenRawHttp.hasMatch(src), isFalse, reason: file.path);
          expect(forbiddenApiDio.hasMatch(src), isFalse, reason: file.path);
          expect(forbiddenDto.hasMatch(src), isFalse, reason: file.path);
          expect(crossFeature.hasMatch(src), isFalse, reason: file.path);
        }
      },
    );

    testWidgets(
      'FL-CHAT AC1/AC5/AC6 reconciles optimistic local_ user echo, enforces strict run:write & blob:write RBAC, and recovers from HTTP 403 autoLoad via screen-error-retry',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        var failMessages403 = true;
        final sentPayloads = <Map<String, Object?>>[];
        final adapter = _FakeHttpAdapter((RequestOptions req) {
          if (req.method == 'GET' && req.path == '/api/v1/conversations/conv_1/messages') {
            if (failMessages403) {
              return _jsonResponse(
                const <String, Object?>{
                  'type': 'https://hugo.dev/problems/forbidden',
                  'title': 'Forbidden',
                  'status': 403,
                  'detail': 'No permission to read messages.',
                },
                status: 403,
              );
            }
            return _jsonResponse(const <String, Object?>{'items': <Object?>[]});
          }
          if (req.method == 'POST' && req.path == '/api/v1/conversations/conv_1/messages') {
            final map = req.data is Map
                ? Map<String, Object?>.from(req.data as Map)
                : Map<String, Object?>.from(
                    jsonDecode(req.data as String) as Map,
                  );
            sentPayloads.add(map);
            return _jsonResponse(<String, Object?>{'id': 'conv_1'});
          }
          if (req.path == '/api/v1/bots/bot_atlas') {
            return _jsonResponse(<String, Object?>{
              'id': 'bot_atlas',
              'name': 'Atlas',
              'approval_mode': 'ask',
            });
          }
          return _jsonResponse(const <String, Object?>{'items': <Object?>[]});
        });

        final cacheDb = HugoCacheDb.inMemory();
        addTearDown(cacheDb.close);

        // Conversation writer WITHOUT run:write or blob:write (#7).
        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              hugoApiProvider.overrideWithValue(_fakeHugoApi(adapter)),
              hugoCacheDbProvider.overrideWithValue(cacheDb),
              shellPermissionsProvider.overrideWith(
                (ref) async => _permissions(const <String>[
                  'bot:read',
                  'conversation:read',
                  'conversation:write',
                ]),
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

        // Finding #14: real autoLoad 403 renders error + screen-error-retry.
        expect(find.byKey(const Key('screen-state-error')), findsOneWidget);
        expect(find.byKey(const Key('screen-error-retry')), findsOneWidget);

        failMessages403 = false;
        await tester.tap(find.byKey(const Key('screen-error-retry')));
        await tester.runAsync(
          () => Future<void>.delayed(const Duration(milliseconds: 50)),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-empty')), findsOneWidget);

        // Finding #7: without blob:write, attach-file is hidden even with conversation:write.
        expect(find.byKey(const Key('attach-file')), findsNothing);

        // Send a message -> assert CR-010 `selection` key (NOT `model_selection`),
        // then inject persisted server echo -> optimistic `local_` bubble is evicted (#6).
        final container =
            ProviderScope.containerOf(tester.element(find.byType(ChatScreen)));
        const routeKey = ChatRouteKey(
          botId: 'bot_atlas',
          conversationId: 'conv_1',
        );
        final ctrl = container.read(chatControllerProvider(routeKey).notifier);

        await tester.runAsync(
          () => ctrl.sendMessage('Deploy status?', const <HugoAttachment>[]),
        );
        await tester.pump(const Duration(milliseconds: 50));
        expect(sentPayloads, hasLength(1));
        expect(sentPayloads.single.containsKey('model_selection'), isFalse);
        expect(
          sentPayloads.single['selection'],
          equals(const <String, Object?>{'mode': 'cloud'}),
        );
        expect(
          container.read(chatControllerProvider(routeKey)).stream.messages,
          hasLength(1),
        );

        ctrl.applyEvent(
          MessageCreatedEvent(
            accountId: 'acct_acme',
            deviceId: 'dev_1',
            seq: 1,
            fence: 1,
            at: DateTime.utc(2026, 12, 12, 12, 5),
            botId: 'bot_atlas',
            conversationId: 'conv_1',
            data: const MessageCreatedData(
              id: 'msg_srv_1',
              conversationId: 'conv_1',
              role: 'user',
              blocks: <EventMessageBlock>[
                EventMessageBlock(kind: 'text', text: 'Deploy status?'),
              ],
            ),
          ),
        );
        await tester.pump(const Duration(milliseconds: 50));

        final deduped =
            container.read(chatControllerProvider(routeKey)).stream.messages;
        expect(deduped, hasLength(1));
        expect(deduped.single.id, equals('msg_srv_1'));

        // Finding #7: even while a run is active, lacking run:write disables run-cancel.
        ctrl.applyEvent(
          RunStartedEvent(
            accountId: 'acct_acme',
            deviceId: 'dev_1',
            seq: 2,
            fence: 1,
            at: DateTime.utc(2026, 12, 12, 12, 6),
            botId: 'bot_atlas',
            runId: 'run_lock',
            conversationId: 'conv_1',
            data: const RunStartedData(runId: 'run_lock', status: 'running'),
          ),
        );
        await tester.pump(const Duration(milliseconds: 50));
        expect(find.byKey(const Key('run-cancel')), findsNothing);
      },
    );

    test(
      'FL-CHAT AC2 chatBlobByteUploaderProvider uploads exact binary Uint8List bytes via unauthenticated Dio without Authorization, preserves signed Content-Type, handles 401 once, and rejects relative upload URLs',
      () => HttpOverrides.runWithHttpOverrides(() async {
        final server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
        addTearDown(() => server.close(force: true));

        final received =
            <({String path, Map<String, String> headers, List<int> bytes})>[];
        server.listen((HttpRequest req) async {
          final body = await req.fold<List<int>>(
            <int>[],
            (List<int> acc, List<int> chunk) => acc..addAll(chunk),
          );
          final hdrs = <String, String>{};
          req.headers.forEach((String name, List<String> values) {
            hdrs[name.toLowerCase()] = values.join(', ');
          });
          received.add((path: req.uri.path, headers: hdrs, bytes: body));
          req.response.statusCode =
              req.uri.path == '/blob/denied' ? HttpStatus.unauthorized : HttpStatus.ok;
          await req.response.close();
        });

        final tokenStore = InMemoryAuthTokenStore(
          const AuthSessionTokens(
            accessToken: 'secret-hugo-jwt',
            refreshToken: 'secret-hugo-refresh',
            accountId: '01J0000000000000000000ACME',
          ),
        );
        addTearDown(tokenStore.dispose);

        final container = ProviderContainer(
          overrides: [
            authTokenStoreProvider.overrideWithValue(tokenStore),
          ],
        );
        addTearDown(container.dispose);

        final uploader = container.read(chatBlobByteUploaderProvider);
        final binaryPayload = <int>[0, 255, 10, 13];

        // 1. Exact binary bytes, stripped Authorization, preserved signed Content-Type.
        await uploader(
          uploadUrl: Uri.parse('http://127.0.0.1:${server.port}/blob/ok'),
          method: 'PUT',
          bytes: binaryPayload,
          contentType: 'application/octet-stream',
          headers: const <String, String>{
            'Authorization': 'Bearer should-be-stripped',
            'Content-Type': 'application/octet-stream; charset=binary',
            'X-Goog-Meta-Test': 'ok',
          },
        );
        expect(received, hasLength(1));
        expect(received.single.path, equals('/blob/ok'));
        expect(received.single.bytes, equals(binaryPayload));
        expect(received.single.headers['authorization'], isNull);
        expect(
          received.single.headers['content-type'],
          equals('application/octet-stream; charset=binary'),
        );
        expect(received.single.headers['x-goog-meta-test'], equals('ok'));
        expect(received.single.headers['content-length'], equals('4'));

        // 2. 401 from presigned blob host fails immediately with zero auth retry.
        await expectLater(
          uploader(
            uploadUrl: Uri.parse('http://127.0.0.1:${server.port}/blob/denied'),
            method: 'PUT',
            bytes: binaryPayload,
            contentType: 'application/octet-stream',
            headers: const <String, String>{},
          ),
          throwsA(
            isA<HugoApiException>().having(
              (HugoApiException e) => e.statusCode,
              'statusCode',
              401,
            ),
          ),
        );
        expect(received, hasLength(2));
        expect(received.last.path, equals('/blob/denied'));
        expect(received.last.bytes, equals(binaryPayload));
        expect(received.last.headers['authorization'], isNull);

        // 3. Relative uploadUrl is rejected outright (never resolved against cloud API).
        await expectLater(
          uploader(
            uploadUrl: Uri.parse('/api/v1/blobs/relative-upload'),
            method: 'PUT',
            bytes: binaryPayload,
            contentType: 'application/octet-stream',
            headers: const <String, String>{},
          ),
          throwsA(isA<HugoApiException>()),
        );

        // 4. attachFile rejects relative upload_url without calling uploader.
        var uploaderCalled = false;
        final cacheDb = HugoCacheDb.inMemory();
        addTearDown(cacheDb.close);
        final relAdapter = _FakeHttpAdapter((RequestOptions req) {
          if (req.method == 'POST' && req.path == '/api/v1/blobs/uploads') {
            return _jsonResponse(<String, Object?>{
              'sha256': 'a' * 64,
              'size': 4,
              'content_type': 'application/octet-stream',
              'created_at': '2026-12-12T12:00:00Z',
              'exists': false,
              'upload_url': '/relative/evil-path',
              'upload_method': 'PUT',
              'upload_headers': <String, String>{},
            });
          }
          return _jsonResponse(const <String, Object?>{'items': <Object?>[]});
        });
        final relContainer = ProviderContainer(
          overrides: [
            hugoApiProvider.overrideWithValue(_fakeHugoApi(relAdapter)),
            hugoCacheDbProvider.overrideWithValue(cacheDb),
            chatAutoLoadProvider.overrideWithValue(false),
            chatFilePickerProvider.overrideWithValue(
              () async => ChatPickedFile(
                name: 'secret.bin',
                contentType: 'application/octet-stream',
                bytes: binaryPayload,
              ),
            ),
            chatBlobByteUploaderProvider.overrideWithValue(
              ({
                required Uri uploadUrl,
                required String method,
                required Map<String, String> headers,
                required List<int> bytes,
                required String contentType,
              }) async {
                uploaderCalled = true;
              },
            ),
          ],
        );
        addTearDown(relContainer.dispose);
        const routeKey = ChatRouteKey(
          botId: 'bot_atlas',
          conversationId: 'conv_1',
        );
        final ctrl = relContainer.read(chatControllerProvider(routeKey).notifier);
        final ok = await ctrl.attachFile();
        expect(ok, isFalse);
        expect(uploaderCalled, isFalse);
        expect(
          relContainer.read(chatControllerProvider(routeKey)).actionError,
          contains('absolute presigned URL'),
        );
      }, _RealHttpOverrides()),
    );

    test(
      'FL-CHAT AC1 optimistic message reconciliation preserves duplicate text sends against pre-existing history and handles echo-during-await race',
      () async {
        final cacheDb = HugoCacheDb.inMemory();
        addTearDown(cacheDb.close);

        Completer<void>? racePostGate;
        var postCount = 0;

        final adapter = _AsyncHttpAdapter((RequestOptions req) async {
          if (req.method == 'GET' &&
              req.path == '/api/v1/conversations/conv_1/messages') {
            return _jsonResponse(<String, Object?>{
              'items': <Map<String, Object?>>[
                <String, Object?>{
                  'id': 'm1',
                  'conversation_id': 'conv_1',
                  'role': 'user',
                  'blocks': <Map<String, Object?>>[
                    <String, Object?>{'kind': 'text', 'text': 'ok'},
                  ],
                  'created_at': '2026-12-12T12:00:00Z',
                },
              ],
            });
          }
          if (req.method == 'POST' &&
              req.path == '/api/v1/conversations/conv_1/messages') {
            postCount++;
            if (postCount == 2 && racePostGate != null) {
              await racePostGate.future;
            }
            return _jsonResponse(<String, Object?>{'id': 'conv_1'});
          }
          if (req.path == '/api/v1/bots/bot_atlas') {
            return _jsonResponse(<String, Object?>{
              'id': 'bot_atlas',
              'name': 'Atlas',
              'approval_mode': 'ask',
            });
          }
          return _jsonResponse(const <String, Object?>{'items': <Object?>[]});
        });

        final container = ProviderContainer(
          overrides: [
            hugoApiProvider.overrideWithValue(_fakeHugoApi(adapter)),
            hugoCacheDbProvider.overrideWithValue(cacheDb),
            chatAutoLoadProvider.overrideWithValue(true),
          ],
        );
        addTearDown(container.dispose);

        const routeKey = ChatRouteKey(
          botId: 'bot_atlas',
          conversationId: 'conv_1',
        );
        final ctrl = container.read(chatControllerProvider(routeKey).notifier);
        for (var i = 0;
            i < 40 &&
                container
                    .read(chatControllerProvider(routeKey))
                    .stream
                    .messages
                    .isEmpty;
            i++) {
          await Future<void>.delayed(const Duration(milliseconds: 10));
        }
        expect(
          container.read(chatControllerProvider(routeKey)).stream.messages.map(
                (ChatMessageItem m) => m.id,
              ),
          equals(<String>['m1']),
        );

        // 1. Send duplicate "ok" after existing persisted "ok" (m1).
        final ok1 = await ctrl.sendMessage('ok', const <HugoAttachment>[]);
        expect(ok1, isTrue);

        // Stream event that does NOT include a new persisted "ok" must keep
        // the optimistic bubble (never falsely evicted by pre-existing m1).
        ctrl.applyEvent(
          RunStartedEvent(
            accountId: 'acct_acme',
            deviceId: 'dev_1',
            seq: 1,
            fence: 1,
            at: DateTime.utc(2026, 12, 12, 12, 1),
            botId: 'bot_atlas',
            runId: 'run_dup_1',
            conversationId: 'conv_1',
            data: const RunStartedData(runId: 'run_dup_1', status: 'running'),
          ),
        );
        final afterRunStart =
            container.read(chatControllerProvider(routeKey)).stream.messages;
        expect(afterRunStart, hasLength(2));
        expect(afterRunStart.first.id, equals('m1'));
        expect(afterRunStart.last.id, startsWith('local_'));

        // Once the server echoes m2 ("ok"), the optimistic bubble drops leaving
        // both persisted m1 and m2.
        ctrl.applyEvent(
          MessageCreatedEvent(
            accountId: 'acct_acme',
            deviceId: 'dev_1',
            seq: 2,
            fence: 1,
            at: DateTime.utc(2026, 12, 12, 12, 1, 1),
            botId: 'bot_atlas',
            conversationId: 'conv_1',
            data: const MessageCreatedData(
              id: 'm2',
              conversationId: 'conv_1',
              role: 'user',
              blocks: <EventMessageBlock>[
                EventMessageBlock(kind: 'text', text: 'ok'),
              ],
            ),
          ),
        );
        final afterEcho =
            container.read(chatControllerProvider(routeKey)).stream.messages;
        expect(
          afterEcho.map((ChatMessageItem m) => m.id),
          equals(<String>['m1', 'm2']),
        );

        // 2. Echo-during-await race: m3 arrives BEFORE POST resolves.
        racePostGate = Completer<void>();
        final raceSend = ctrl.sendMessage('race-msg', const <HugoAttachment>[]);
        await Future<void>.delayed(const Duration(milliseconds: 10));

        ctrl.applyEvent(
          MessageCreatedEvent(
            accountId: 'acct_acme',
            deviceId: 'dev_1',
            seq: 3,
            fence: 1,
            at: DateTime.utc(2026, 12, 12, 12, 2),
            botId: 'bot_atlas',
            conversationId: 'conv_1',
            data: const MessageCreatedData(
              id: 'm3',
              conversationId: 'conv_1',
              role: 'user',
              blocks: <EventMessageBlock>[
                EventMessageBlock(kind: 'text', text: 'race-msg'),
              ],
            ),
          ),
        );
        racePostGate.complete();
        expect(await raceSend, isTrue);

        final afterRace =
            container.read(chatControllerProvider(routeKey)).stream.messages;
        expect(
          afterRace.map((ChatMessageItem m) => m.id),
          equals(<String>['m1', 'm2', 'm3']),
        );
      },
    );

    test(
      'FL-CHAT AC1 overlapping duplicate sends retain second optimistic bubble after first echo across subsequent stream updates until second echo arrives',
      () async {
        final cacheDb = HugoCacheDb.inMemory();
        addTearDown(cacheDb.close);

        final adapter = _FakeHttpAdapter((RequestOptions req) {
          if (req.method == 'GET' &&
              req.path == '/api/v1/conversations/conv_1/messages') {
            return _jsonResponse(<String, Object?>{
              'items': <Map<String, Object?>>[
                <String, Object?>{
                  'id': 'm1',
                  'conversation_id': 'conv_1',
                  'role': 'user',
                  'blocks': <Map<String, Object?>>[
                    <String, Object?>{'kind': 'text', 'text': 'ok'},
                  ],
                  'created_at': '2026-12-12T12:00:00Z',
                },
              ],
            });
          }
          if (req.method == 'POST' &&
              req.path == '/api/v1/conversations/conv_1/messages') {
            return _jsonResponse(<String, Object?>{'id': 'conv_1'});
          }
          if (req.path == '/api/v1/bots/bot_atlas') {
            return _jsonResponse(<String, Object?>{
              'id': 'bot_atlas',
              'name': 'Atlas',
              'approval_mode': 'ask',
            });
          }
          return _jsonResponse(const <String, Object?>{'items': <Object?>[]});
        });

        final container = ProviderContainer(
          overrides: [
            hugoApiProvider.overrideWithValue(_fakeHugoApi(adapter)),
            hugoCacheDbProvider.overrideWithValue(cacheDb),
            chatAutoLoadProvider.overrideWithValue(true),
          ],
        );
        addTearDown(container.dispose);

        const routeKey = ChatRouteKey(
          botId: 'bot_atlas',
          conversationId: 'conv_1',
        );
        final ctrl = container.read(chatControllerProvider(routeKey).notifier);
        for (var i = 0;
            i < 40 &&
                container
                    .read(chatControllerProvider(routeKey))
                    .stream
                    .messages
                    .isEmpty;
            i++) {
          await Future<void>.delayed(const Duration(milliseconds: 10));
        }
        expect(
          container
              .read(chatControllerProvider(routeKey))
              .stream
              .messages
              .map((ChatMessageItem m) => m.id),
          equals(<String>['m1']),
        );

        // Two identical "ok" sends overlap before any server echo arrives
        // (both capture the exact same baselineIds = {'m1'}).
        expect(await ctrl.sendMessage('ok', const <HugoAttachment>[]), isTrue);
        expect(await ctrl.sendMessage('ok', const <HugoAttachment>[]), isTrue);

        final afterTwoSends =
            container.read(chatControllerProvider(routeKey)).stream.messages;
        expect(afterTwoSends, hasLength(3));
        expect(afterTwoSends[0].id, equals('m1'));
        expect(afterTwoSends[1].id, startsWith('local_'));
        expect(afterTwoSends[2].id, startsWith('local_'));
        final secondLocalId = afterTwoSends[2].id;

        // First server echo m2 ("ok") evicts ONLY the first optimistic bubble.
        ctrl.applyEvent(
          MessageCreatedEvent(
            accountId: 'acct_acme',
            deviceId: 'dev_1',
            seq: 1,
            fence: 1,
            at: DateTime.utc(2026, 12, 12, 12, 1),
            botId: 'bot_atlas',
            conversationId: 'conv_1',
            data: const MessageCreatedData(
              id: 'm2',
              conversationId: 'conv_1',
              role: 'user',
              blocks: <EventMessageBlock>[
                EventMessageBlock(kind: 'text', text: 'ok'),
              ],
            ),
          ),
        );
        final afterFirstEcho =
            container.read(chatControllerProvider(routeKey)).stream.messages;
        expect(
          afterFirstEcho.map((ChatMessageItem m) => m.id),
          equals(<String>['m1', 'm2', secondLocalId]),
        );

        // Subsequent stream update MUST NOT reuse m2 to evict secondLocalId.
        ctrl.applyEvent(
          RunStartedEvent(
            accountId: 'acct_acme',
            deviceId: 'dev_1',
            seq: 2,
            fence: 1,
            at: DateTime.utc(2026, 12, 12, 12, 1, 1),
            botId: 'bot_atlas',
            runId: 'run_overlap_1',
            conversationId: 'conv_1',
            data: const RunStartedData(runId: 'run_overlap_1', status: 'running'),
          ),
        );
        final afterIntermediateEvent =
            container.read(chatControllerProvider(routeKey)).stream.messages;
        expect(
          afterIntermediateEvent.map((ChatMessageItem m) => m.id),
          equals(<String>['m1', 'm2', secondLocalId]),
        );

        // Second server echo m3 ("ok") finally evicts secondLocalId.
        ctrl.applyEvent(
          MessageCreatedEvent(
            accountId: 'acct_acme',
            deviceId: 'dev_1',
            seq: 3,
            fence: 1,
            at: DateTime.utc(2026, 12, 12, 12, 1, 2),
            botId: 'bot_atlas',
            conversationId: 'conv_1',
            data: const MessageCreatedData(
              id: 'm3',
              conversationId: 'conv_1',
              role: 'user',
              blocks: <EventMessageBlock>[
                EventMessageBlock(kind: 'text', text: 'ok'),
              ],
            ),
          ),
        );
        final afterSecondEcho =
            container.read(chatControllerProvider(routeKey)).stream.messages;
        expect(
          afterSecondEcho.map((ChatMessageItem m) => m.id),
          equals(<String>['m1', 'm2', 'm3']),
        );
      },
    );
  });
}

class _RealHttpOverrides extends HttpOverrides {}

class _AsyncHttpAdapter implements HttpClientAdapter {
  _AsyncHttpAdapter(this._handler);

  final Future<ResponseBody> Function(RequestOptions options) _handler;

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) =>
      _handler(options);

  @override
  void close({bool force = false}) {}
}
