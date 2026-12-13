// Ticket: FL-APPROVAL-CARDS
import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:dio/dio.dart';
import 'package:drift/drift.dart' show driftRuntimeOptions;
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/events.gen.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/logging.dart';
import 'package:hugo_app/data/data.dart';
import 'package:hugo_app/features/approval_cards/controller.dart';
import 'package:hugo_app/features/approval_cards/screen.dart';
import 'package:hugo_chat/hugo_chat.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

class _RecordedRequest {
  _RecordedRequest({
    required this.method,
    required this.path,
    required this.queryParameters,
    required this.headers,
    required this.body,
  });

  final String method;
  final String path;
  final Map<String, dynamic> queryParameters;
  final Map<String, dynamic> headers;
  final Object? body;
}

class _FakeHttpAdapter implements HttpClientAdapter {
  _FakeHttpAdapter(this.handler);

  final FutureOr<ResponseBody> Function(RequestOptions options) handler;
  final List<_RecordedRequest> requests = <_RecordedRequest>[];

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<List<int>>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    Object? decoded;
    if (options.data is String && (options.data as String).isNotEmpty) {
      decoded = jsonDecode(options.data as String);
    } else {
      decoded = options.data;
    }
    requests.add(
      _RecordedRequest(
        method: options.method,
        path: options.path,
        queryParameters: Map<String, dynamic>.from(options.queryParameters),
        headers: Map<String, dynamic>.from(options.headers),
        body: decoded,
      ),
    );
    return await handler(options);
  }

  @override
  void close({bool force = false}) {}
}

ResponseBody _jsonResponse(
  Object payload, {
  int statusCode = 200,
  Map<String, List<String>>? extraHeaders,
}) {
  return ResponseBody.fromString(
    jsonEncode(payload),
    statusCode,
    headers: <String, List<String>>{
      Headers.contentTypeHeader: <String>[Headers.jsonContentType],
      ...?extraHeaders,
    },
  );
}

HugoApi _buildFakeApi(_FakeHttpAdapter adapter) {
  final dio = Dio(BaseOptions(baseUrl: 'https://hugo.localtest.me'));
  dio.httpClientAdapter = adapter;
  return HugoApi(dio: dio);
}

ShellPermissions _ownerPerms() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <Map<String, String>>[
          <String, String>{'obj': 'approval', 'act': 'read'},
          <String, String>{'obj': 'approval', 'act': 'answer'},
          <String, String>{'obj': 'policy', 'act': 'admin'},
          <String, String>{'obj': 'conversation', 'act': 'write'},
          <String, String>{'obj': 'signin', 'act': 'write'},
          <String, String>{'obj': 'sign_in', 'act': 'read'},
          <String, String>{'obj': 'sign_in', 'act': 'write'},
          <String, String>{'obj': 'integration_policy', 'act': 'write'},
          <String, String>{'obj': 'integration_policy', 'act': 'admin'},
        ],
      },
    );

ShellPermissions _approverPerms() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <Map<String, String>>[
          <String, String>{'obj': 'approval', 'act': 'read'},
          <String, String>{'obj': 'approval', 'act': 'answer'},
          <String, String>{'obj': 'signin', 'act': 'write'},
        ],
      },
    );

ShellPermissions _viewerPerms() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <Map<String, String>>[
          <String, String>{'obj': 'approval', 'act': 'read'},
          <String, String>{'obj': 'integration_policy', 'act': 'read'},
        ],
      },
    );

Widget _wrapScreen({
  required List<dynamic> overrides,
  String botId = 'bot_atlas',
  String conversationId = 'conv_1',
  String? focusApprovalId,
}) {
  return ProviderScope(
    key: UniqueKey(),
    overrides: overrides.cast(),
    child: MaterialApp(
      theme: HugoTheme.build(mode: HugoThemeMode.dark),
      home: Scaffold(
        body: ApprovalCardsScreen(
          botId: botId,
          conversationId: conversationId,
          focusApprovalId: focusApprovalId,
          animateSkeleton: false,
        ),
      ),
    ),
  );
}

void main() {
  setUpAll(() {
    driftRuntimeOptions.dontWarnAboutMultipleDatabases = true;
  });

  testWidgets(
    'FL-APPROVAL-CARDS AC1 activates approval-allow-once and continues run with Idempotency-Key',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(1100, 900));
      addTearDown(() => tester.binding.setSurfaceSize(null));

      final db = HugoCacheDb.inMemory();
      addTearDown(db.close);
      final adapter = _FakeHttpAdapter((RequestOptions options) {
        if (options.method == 'GET' && options.path == '/api/v1/approvals') {
          return _jsonResponse(<String, Object?>{
            'items': <Map<String, Object?>>[
              <String, Object?>{
                'id': 'appr_once_1',
                'run_id': 'run_1',
                'kind': 'send',
                'summary': 'Send invoice email to finance@acme.test',
                'detail': <String, Object?>{
                  'bot_id': 'bot_atlas',
                  'conversation_id': 'conv_1',
                },
                'status': 'open',
              },
            ],
          });
        }
        if (options.method == 'POST' &&
            options.path == '/api/v1/approvals/appr_once_1/answer') {
          final body = jsonDecode(options.data as String) as Map<String, dynamic>;
          return _jsonResponse(<String, Object?>{
            'id': 'appr_once_1',
            'run_id': 'run_1',
            'kind': 'send',
            'summary': 'Send invoice email to finance@acme.test',
            'status': 'answered',
            'answer': body['answer'],
            'answered_by': 'owner@acme.test',
          });
        }
        return _jsonResponse(<String, Object?>{'items': <Object>[]});
      });

      await tester.pumpWidget(
        _wrapScreen(
          focusApprovalId: 'appr_once_1',
          overrides: [
            hugoCacheDbProvider.overrideWithValue(db),
            hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
            shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
            allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
            approvalCardsLoadSignInsProvider.overrideWithValue(false),
          ],
        ),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('screen-approval-cards')), findsOneWidget);
      await tester.tap(find.byKey(const Key('approval-allow-once')));
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('approval-recorded-answer')), findsOneWidget);
      final req = adapter.requests.firstWhere(
        (r) => r.path == '/api/v1/approvals/appr_once_1/answer',
      );
      expect((req.body as Map)['answer'], 'allow_once');
      expect(req.headers['Idempotency-Key'], isNotEmpty);
    },
  );

  testWidgets(
    'FL-APPROVAL-CARDS AC2 activates approval-allow-conversation and shows grant banner',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(1100, 900));
      addTearDown(() => tester.binding.setSurfaceSize(null));

      final db = HugoCacheDb.inMemory();
      addTearDown(db.close);
      final adapter = _FakeHttpAdapter((RequestOptions options) {
        if (options.method == 'GET' && options.path == '/api/v1/approvals') {
          return _jsonResponse(<String, Object?>{
            'items': <Map<String, Object?>>[
              <String, Object?>{
                'id': 'appr_conv_1',
                'run_id': 'run_1',
                'kind': 'publish',
                'summary': 'Publish release notes',
                'detail': <String, Object?>{
                  'bot_id': 'bot_atlas',
                  'conversation_id': 'conv_1',
                },
                'status': 'open',
              },
            ],
          });
        }
        if (options.method == 'POST' &&
            options.path == '/api/v1/approvals/appr_conv_1/answer') {
          final body = jsonDecode(options.data as String) as Map<String, dynamic>;
          return _jsonResponse(<String, Object?>{
            'id': 'appr_conv_1',
            'kind': 'publish',
            'summary': 'Publish release notes',
            'status': 'answered',
            'answer': body['answer'],
            'answered_by': 'owner@acme.test',
          });
        }
        return _jsonResponse(<String, Object?>{'items': <Object>[]});
      });

      await tester.pumpWidget(
        _wrapScreen(
          focusApprovalId: 'appr_conv_1',
          overrides: [
            hugoCacheDbProvider.overrideWithValue(db),
            hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
            shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
            allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
            approvalCardsLoadSignInsProvider.overrideWithValue(false),
          ],
        ),
      );
      await tester.pumpAndSettle();

      await tester.tap(find.byKey(const Key('approval-allow-conversation')));
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('approval-recorded-answer')), findsOneWidget);
      expect(find.byKey(const Key('approval-grant-banner')), findsOneWidget);
      final req = adapter.requests.firstWhere(
        (r) => r.path == '/api/v1/approvals/appr_conv_1/answer',
      );
      expect((req.body as Map)['answer'], 'allow_conversation');
      expect(req.headers['Idempotency-Key'], isNotEmpty);
    },
  );

  testWidgets(
    'FL-APPROVAL-CARDS AC3 handles 403 error+retry, offline state, loading, and empty state',
    (WidgetTester tester) async {
      final db = HugoCacheDb.inMemory();
      addTearDown(db.close);

      // Loading -> Empty state.
      final emptyAdapter = _FakeHttpAdapter((_) => _jsonResponse({'items': []}));
      await tester.pumpWidget(
        _wrapScreen(
          overrides: [
            hugoCacheDbProvider.overrideWithValue(db),
            hugoApiProvider.overrideWithValue(_buildFakeApi(emptyAdapter)),
            shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
            allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
            approvalCardsLoadSignInsProvider.overrideWithValue(false),
          ],
        ),
      );
      expect(find.byKey(const Key('screen-state-loading')), findsOneWidget);
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-empty')), findsOneWidget);

      // 403 Error -> retry -> ready.
      var failFirst = true;
      final retryAdapter = _FakeHttpAdapter((RequestOptions options) {
        if (failFirst) {
          failFirst = false;
          throw DioException(
            requestOptions: options,
            response: Response<Object?>(
              requestOptions: options,
              statusCode: 403,
              data: <String, Object?>{
                'type': 'https://hugo.localtest.me/problems/forbidden',
                'title': 'Forbidden',
                'status': 403,
                'detail': 'Permission denied',
              },
            ),
            type: DioExceptionType.badResponse,
          );
        }
        return _jsonResponse(<String, Object?>{
          'items': <Map<String, Object?>>[
            <String, Object?>{
              'id': 'appr_retry_1',
              'kind': 'send',
              'summary': 'Send digest',
              'status': 'open',
            },
          ],
        });
      });

      await tester.pumpWidget(
        _wrapScreen(
          overrides: [
            hugoCacheDbProvider.overrideWithValue(db),
            hugoApiProvider.overrideWithValue(_buildFakeApi(retryAdapter)),
            shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
            allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
            approvalCardsLoadSignInsProvider.overrideWithValue(false),
          ],
        ),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-error')), findsOneWidget);
      expect(find.byKey(const Key('screen-error-retry')), findsOneWidget);

      await tester.tap(find.byKey(const Key('screen-error-retry')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);

      // Offline state.
      final offlineAdapter = _FakeHttpAdapter((RequestOptions options) {
        throw DioException(
          requestOptions: options,
          type: DioExceptionType.connectionError,
          error: const SocketException('offline'),
        );
      });
      await tester.pumpWidget(
        _wrapScreen(
          overrides: [
            hugoCacheDbProvider.overrideWithValue(db),
            hugoApiProvider.overrideWithValue(_buildFakeApi(offlineAdapter)),
            shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
            allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
            approvalCardsLoadSignInsProvider.overrideWithValue(false),
          ],
        ),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);
      expect(find.byKey(const Key('offline-banner')), findsOneWidget);
    },
  );

  testWidgets(
    'FL-APPROVAL-CARDS AC4 gates viewer actions and respects approver signin:write without sign_in:read 403',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(1280, 1000));
      addTearDown(() => tester.binding.setSurfaceSize(null));

      final db = HugoCacheDb.inMemory();
      addTearDown(db.close);
      final viewerAdapter = _FakeHttpAdapter((RequestOptions options) {
        if (options.path == '/api/v1/approvals') {
          return _jsonResponse(<String, Object?>{
            'items': <Map<String, Object?>>[
              <String, Object?>{
                'id': 'appr_v1',
                'kind': 'send',
                'summary': 'Send digest',
                'status': 'open',
              },
            ],
          });
        }
        return _jsonResponse(<String, Object?>{'items': <Object>[]});
      });

      await tester.pumpWidget(
        _wrapScreen(
          overrides: [
            hugoCacheDbProvider.overrideWithValue(db),
            hugoApiProvider.overrideWithValue(_buildFakeApi(viewerAdapter)),
            shellPermissionsProvider.overrideWith((_) async => _viewerPerms()),
            allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
          ],
        ),
      );
      await tester.pumpAndSettle();

      // Viewer lacks sign_in:read so listSignInRequests is skipped (no 403).
      expect(
        viewerAdapter.requests.where((r) => r.path == '/api/v1/sign-in-requests'),
        isEmpty,
      );
      expect(find.byKey(const Key('approval-read-only-pill')), findsOneWidget);
      await tester.tap(find.byKey(const Key('approval-allow-once')));
      await tester.pumpAndSettle();
      expect(
        viewerAdapter.requests.where((r) => r.path.endsWith('/answer')),
        isEmpty,
      );

      // Approver holds signin:write + approval:answer, lacks sign_in:read & sign_in:write.
      const args = ApprovalCardsArgs(
        botId: 'bot_atlas',
        conversationId: 'conv_1',
      );
      final approverAdapter = _FakeHttpAdapter((RequestOptions options) {
        if (options.path == '/api/v1/approvals') {
          return _jsonResponse(<String, Object?>{'items': <Object>[]});
        }
        if (options.path == '/api/v1/sign-in-requests/signin_app/mfa-code') {
          return _jsonResponse(<String, Object?>{
            'request_id': 'signin_app',
            'strategy': 'hitl_quick_entry',
            'accepted': true,
            'attempt': 1,
            'attempts_remaining': 2,
            'expires_at': '2026-12-12T12:05:00Z',
          });
        }
        return _jsonResponse(<String, Object?>{'items': <Object>[]});
      });

      await tester.pumpWidget(
        _wrapScreen(
          overrides: [
            hugoCacheDbProvider.overrideWithValue(db),
            hugoApiProvider.overrideWithValue(_buildFakeApi(approverAdapter)),
            shellPermissionsProvider.overrideWith((_) async => _approverPerms()),
            allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
            approvalCardsSupplementProvider(args).overrideWithValue(
              const ApprovalCardsSupplement(
                mfaChallenges: <MfaQuickEntryItem>[
                  MfaQuickEntryItem(
                    requestId: 'signin_app',
                    site: 'okta.acme.test',
                    computerId: 'comp_1',
                  ),
                ],
              ),
            ),
          ],
        ),
      );
      await tester.pumpAndSettle();

      // Approver did NOT trigger 403 by polling listSignInRequests.
      expect(
        approverAdapter.requests
            .where((r) => r.path == '/api/v1/sign-in-requests'),
        isEmpty,
      );
      // Approver CAN submit MFA code, and takeover fallback button is disabled.
      final takeoverBtn = tester.widget<HugoButton>(
        find.byKey(const Key('mfa-takeover-fallback')),
      );
      expect(takeoverBtn.onPressed, isNull);

      await tester.enterText(
        find.descendant(
          of: find.byKey(const Key('mfa-code-input')),
          matching: find.byType(EditableText),
        ),
        '123456',
      );
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('mfa-code-submit')));
      await tester.pumpAndSettle();
      expect(find.text('Verified'), findsOneWidget);
    },
  );

  testWidgets(
    'FL-APPROVAL-CARDS AC5 Verify exercises all 4 approval buttons, event scoping, and read-only question cards',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(1280, 1100));
      addTearDown(() => tester.binding.setSurfaceSize(null));

      final db = HugoCacheDb.inMemory();
      addTearDown(db.close);
      final eventController = StreamController<HugoEvent>.broadcast();
      addTearDown(eventController.close);

      final items = <Map<String, Object?>>[
        <String, Object?>{
          'id': 'appr_1',
          'run_id': 'run_1',
          'kind': 'send',
          'summary': 'Send invoice #1',
          'detail': <String, Object?>{
            'bot_id': 'bot_atlas',
            'conversation_id': 'conv_1',
          },
          'status': 'open',
        },
        <String, Object?>{
          'id': 'appr_2',
          'run_id': 'run_1',
          'kind': 'publish',
          'summary': 'Publish release notes',
          'detail': <String, Object?>{
            'bot_id': 'bot_atlas',
            'conversation_id': 'conv_1',
          },
          'status': 'open',
        },
        <String, Object?>{
          'id': 'appr_3',
          'run_id': 'run_1',
          'kind': 'write',
          'summary': 'Update weekly dashboard',
          'detail': <String, Object?>{
            'bot_id': 'bot_atlas',
            'conversation_id': 'conv_1',
          },
          'status': 'open',
        },
        <String, Object?>{
          'id': 'appr_4',
          'run_id': 'run_1',
          'kind': 'delete',
          'summary': 'Delete stale draft',
          'detail': <String, Object?>{
            'bot_id': 'bot_atlas',
            'conversation_id': 'conv_1',
          },
          'status': 'open',
        },
      ];

      final adapter = _FakeHttpAdapter((RequestOptions options) {
        if (options.method == 'GET' && options.path == '/api/v1/approvals') {
          return _jsonResponse(<String, Object?>{'items': items});
        }
        if (options.method == 'POST' &&
            options.path.startsWith('/api/v1/approvals/') &&
            options.path.endsWith('/answer')) {
          final id = options.path.split('/')[4];
          final body = jsonDecode(options.data as String) as Map<String, dynamic>;
          final base = items.firstWhere((e) => e['id'] == id);
          return _jsonResponse(<String, Object?>{
            ...base,
            'status': 'answered',
            'answer': body['answer'],
            'answered_by': 'owner@acme.test',
          });
        }
        return _jsonResponse(<String, Object?>{'items': <Object>[]});
      });

      const args = ApprovalCardsArgs(
        botId: 'bot_atlas',
        conversationId: 'conv_1',
        focusApprovalId: 'appr_1',
      );

      await tester.pumpWidget(
        _wrapScreen(
          focusApprovalId: 'appr_1',
          overrides: [
            hugoCacheDbProvider.overrideWithValue(db),
            hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
            shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
            allEventsProvider.overrideWith((_) => eventController.stream),
            approvalCardsLoadSignInsProvider.overrideWithValue(false),
            approvalCardsSupplementProvider(args).overrideWithValue(
              const ApprovalCardsSupplement(
                questions: <ApprovalQuestionItem>[
                  ApprovalQuestionItem(
                    id: 'q_readonly',
                    question: 'Which quarterly sheet should Atlas update?',
                    options: <HugoQuestionOption>[
                      HugoQuestionOption(id: 'q1', label: 'Q4 Forecast'),
                      HugoQuestionOption(id: 'q2', label: 'Q1 Budget'),
                    ],
                  ),
                  ApprovalQuestionItem(
                    id: 'q_secret',
                    question: 'Provide Acme API key',
                    kind: 'request_secret',
                    secretName: 'acme_api_key',
                  ),
                ],
              ),
            ),
          ],
        ),
      );
      await tester.pumpAndSettle();

      // 1. approval-allow-once
      await tester.tap(find.byKey(const Key('approval-allow-once')));
      await tester.pumpAndSettle();
      expect(
        (adapter.requests
                .firstWhere((r) => r.path == '/api/v1/approvals/appr_1/answer')
                .body as Map)['answer'],
        'allow_once',
      );

      // 2. approval-allow-conversation
      await tester.tap(find.byKey(const ValueKey<String>('approval-queue-appr_2')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('approval-allow-conversation')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('approval-grant-banner')), findsOneWidget);
      expect(
        (adapter.requests
                .firstWhere((r) => r.path == '/api/v1/approvals/appr_2/answer')
                .body as Map)['answer'],
        'allow_conversation',
      );

      // 3. approval-allow-always
      await tester.tap(find.byKey(const ValueKey<String>('approval-queue-appr_3')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('approval-allow-always')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('approval-rule-added-banner')), findsOneWidget);
      expect(
        (adapter.requests
                .firstWhere((r) => r.path == '/api/v1/approvals/appr_3/answer')
                .body as Map)['answer'],
        'allow_always',
      );

      // 4. approval-deny
      await tester.tap(find.byKey(const ValueKey<String>('approval-queue-appr_4')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('approval-deny')));
      await tester.pumpAndSettle();
      expect(
        (adapter.requests
                .firstWhere((r) => r.path == '/api/v1/approvals/appr_4/answer')
                .body as Map)['answer'],
        'deny',
      );
      expect(find.textContaining('Denied by owner@acme.test'), findsOneWidget);

      // Non-approval ask_user & request_secret cards MUST render read-only (G-056)
      // with zero submit/input widgets and NEVER call answerApproval with free text.
      expect(find.byKey(const Key('question-readonly-notice')), findsNWidgets(2));
      expect(find.byKey(const Key('question-submit')), findsNothing);
      expect(find.byKey(const Key('question-input')), findsNothing);

      // Event scoping: foreign bot/conversation approval is ignored.
      eventController.add(
        ApprovalRequestedEvent(
          accountId: 'acct_acme',
          deviceId: 'dev_other',
          seq: 20,
          fence: 1,
          at: DateTime.utc(2026, 12, 12, 12, 0),
          botId: 'bot_other',
          conversationId: 'conv_other',
          data: const ApprovalRequestedData(
            id: 'appr_foreign',
            kind: 'send',
            summary: 'Foreign bot action',
          ),
        ),
      );
      // Null-envelope SigninRequestedEvent is accepted (never dropped).
      eventController.add(
        SigninRequestedEvent(
          accountId: 'acct_acme',
          deviceId: 'dev_host',
          seq: 21,
          fence: 1,
          at: DateTime.utc(2026, 12, 12, 12, 1),
          data: const SigninRequestedData(
            requestId: 'signin_null_env',
            site: 'sso.acme.test',
            computerId: 'comp_1',
          ),
        ),
      );
      await tester.pumpAndSettle();

      expect(
        find.byKey(const ValueKey<String>('approval-queue-appr_foreign')),
        findsNothing,
      );
      expect(
        find.byKey(const ValueKey<String>('mfa-card-signin_null_env')),
        findsOneWidget,
      );
    },
  );

  testWidgets(
    'FL-APPROVAL-CARDS CR-009 MFA (omits challenge_id/domain, 409 escalation), routine batch (409 idempotency), and discovery (server-atomic policy)',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(1280, 1100));
      addTearDown(() => tester.binding.setSurfaceSize(null));

      final db = HugoCacheDb.inMemory();
      addTearDown(db.close);
      final logger = MemoryHugoShellLogger();

      final adapter = _FakeHttpAdapter((RequestOptions options) {
        if (options.method == 'GET' && options.path == '/api/v1/approvals') {
          return _jsonResponse(<String, Object?>{
            'items': <Map<String, Object?>>[
              <String, Object?>{
                'id': 'appr_b1',
                'kind': 'send',
                'summary': 'Send morning briefing email',
                'detail': <String, Object?>{
                  'bot_id': 'bot_atlas',
                  'conversation_id': 'conv_1',
                },
                'status': 'open',
              },
              <String, Object?>{
                'id': 'appr_b2',
                'kind': 'publish',
                'summary': 'Post standup digest to Slack',
                'detail': <String, Object?>{
                  'bot_id': 'bot_atlas',
                  'conversation_id': 'conv_1',
                },
                'status': 'open',
              },
            ],
          });
        }
        if (options.method == 'GET' &&
            options.path == '/api/v1/sign-in-requests') {
          return _jsonResponse(<String, Object?>{
            'items': <Map<String, Object?>>[
              <String, Object?>{
                'id': 'signin_1',
                'bot_id': 'bot_atlas',
                'computer_id': 'comp_1',
                'site': 'apple.com',
                'reason': 'Enter 6-digit MFA code',
                'status': 'pending',
              },
              <String, Object?>{
                'id': 'signin_2',
                'bot_id': 'bot_atlas',
                'computer_id': 'comp_1',
                'site': 'bank.example.com',
                'reason': '2FA verification code required',
                'status': 'taken_over',
              },
              <String, Object?>{
                'id': 'signin_done',
                'bot_id': 'bot_atlas',
                'computer_id': 'comp_1',
                'site': 'old.example.com',
                'status': 'finished',
              },
            ],
          });
        }
        if (options.method == 'POST' &&
            options.path == '/api/v1/sign-in-requests/signin_1/mfa-code') {
          return _jsonResponse(<String, Object?>{
            'request_id': 'signin_1',
            'strategy': 'hitl_quick_entry',
            'accepted': true,
            'attempt': 1,
            'attempts_remaining': 2,
            'expires_at': '2026-12-12T12:05:00Z',
          });
        }
        if (options.method == 'POST' &&
            options.path == '/api/v1/sign-in-requests/signin_2/mfa-code') {
          throw DioException(
            requestOptions: options,
            response: Response<Object?>(
              requestOptions: options,
              statusCode: 409,
              data: <String, Object?>{
                'code': 'mfa_attempts_exhausted',
                'title': 'Too many attempts',
                'status': 409,
              },
            ),
            type: DioExceptionType.badResponse,
          );
        }
        if (options.method == 'POST' &&
            options.path == '/api/v1/approvals/appr_b1/answer') {
          return _jsonResponse(<String, Object?>{
            'id': 'appr_b1',
            'kind': 'send',
            'summary': 'Send morning briefing email',
            'status': 'answered',
            'answer': 'allow_once',
          });
        }
        if (options.method == 'POST' &&
            options.path == '/api/v1/approvals/appr_b2/answer') {
          throw DioException(
            requestOptions: options,
            response: Response<Object?>(
              requestOptions: options,
              statusCode: 409,
              data: <String, Object?>{
                'code': 'approval_already_answered',
                'title': 'Already answered',
                'status': 409,
              },
            ),
            type: DioExceptionType.badResponse,
          );
        }
        if (options.method == 'POST' &&
            options.path == '/api/v1/integrations/discover/disc_1:decide') {
          return _jsonResponse(<String, Object?>{
            'integration': <String, Object?>{
              'id': 'disc_1',
              'bot_id': 'bot_atlas',
              'domain': 'billing.example.com',
              'connector_kind': 'mcp',
              'trust_tier': 'community',
              'status': 'denied',
            },
            'policy': <String, Object?>{
              'id': 'pol_1',
              'domain': 'billing.example.com',
              'routing_mode': 'force_browser',
              'denied_connectors': <String>['billing-mcp'],
            },
          });
        }
        return _jsonResponse(<String, Object?>{'items': <Object>[]});
      });

      const args = ApprovalCardsArgs(
        botId: 'bot_atlas',
        conversationId: 'conv_1',
      );

      await tester.pumpWidget(
        _wrapScreen(
          overrides: [
            hugoCacheDbProvider.overrideWithValue(db),
            hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
            hugoShellLoggerProvider.overrideWithValue(logger),
            shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
            allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
            approvalCardsSupplementProvider(args).overrideWithValue(
              const ApprovalCardsSupplement(
                routineBatches: <RoutineBatchItem>[
                  RoutineBatchItem(
                    batchId: 'fire_morning_1',
                    routineName: 'My Morning Routine',
                    approvalIds: <String>['appr_b1', 'appr_b2'],
                    stepSummaries: <String>[
                      'Send morning briefing email',
                      'Post standup digest to Slack',
                    ],
                  ),
                ],
                discoveryCards: <DiscoveryConsentItem>[
                  DiscoveryConsentItem(
                    integrationId: 'disc_1',
                    domain: 'billing.example.com',
                    connectorName: 'billing-mcp',
                    botId: 'bot_atlas',
                  ),
                ],
              ),
            ),
          ],
        ),
      );
      await tester.pumpAndSettle();

      // listSignInRequests omits `status` query param and filters pending/taken_over client-side.
      final signInListReq = adapter.requests.firstWhere(
        (r) => r.method == 'GET' && r.path == '/api/v1/sign-in-requests',
      );
      expect(signInListReq.queryParameters.containsKey('status'), isFalse);
      expect(find.byKey(const ValueKey<String>('mfa-card-signin_1')), findsOneWidget);
      expect(find.byKey(const ValueKey<String>('mfa-card-signin_2')), findsOneWidget);
      expect(find.byKey(const ValueKey<String>('mfa-card-signin_done')), findsNothing);

      // 1. Masked 6-digit MFA Quick-Entry submission omits challenge_id & domain.
      const secretCode = '482913';
      final card1 = find.byKey(const ValueKey<String>('mfa-card-signin_1'));
      await tester.enterText(
        find.descendant(
          of: find.descendant(of: card1, matching: find.byKey(const Key('mfa-code-input'))),
          matching: find.byType(EditableText),
        ),
        secretCode,
      );
      await tester.pumpAndSettle();
      await tester.tap(
        find.descendant(of: card1, matching: find.byKey(const Key('mfa-code-submit'))),
      );
      await tester.pumpAndSettle();

      final mfaReq = adapter.requests.firstWhere(
        (r) => r.path == '/api/v1/sign-in-requests/signin_1/mfa-code',
      );
      final mfaBody = mfaReq.body as Map;
      expect(mfaBody['code'], secretCode);
      expect(mfaBody.containsKey('challenge_id'), isFalse);
      expect(mfaBody.containsKey('domain'), isFalse);
      expect(find.text('Verified'), findsOneWidget);
      // Code is NEVER echoed or logged.
      expect(find.textContaining(secretCode), findsNothing);
      for (final record in logger.records) {
        expect(record.toJson().toString(), isNot(contains(secretCode)));
      }

      // 1b. HTTP 409 on MFA submit escalates card 2 to takeover.
      final card2 = find.byKey(const ValueKey<String>('mfa-card-signin_2'));
      await tester.enterText(
        find.descendant(
          of: find.descendant(of: card2, matching: find.byKey(const Key('mfa-code-input'))),
          matching: find.byType(EditableText),
        ),
        '999999',
      );
      await tester.pumpAndSettle();
      await tester.tap(
        find.descendant(of: card2, matching: find.byKey(const Key('mfa-code-submit'))),
      );
      await tester.pumpAndSettle();
      expect(find.text('Takeover required'), findsOneWidget);

      // 2. Batched Routine Approval treats 409 approval_already_answered as done.
      await tester.ensureVisible(find.byKey(const Key('routine-batch-approve')));
      await tester.tap(find.byKey(const Key('routine-batch-approve')));
      await tester.pumpAndSettle();
      expect(find.text('Batch approved'), findsOneWidget);

      // 3. Discovered Digital MCP Consent -> server-atomic policy upsert (NO extra PUT!).
      await tester.ensureVisible(find.byKey(const Key('discovery-deny-browser')));
      await tester.tap(find.byKey(const Key('discovery-deny-browser')));
      await tester.pumpAndSettle();

      final decideReq = adapter.requests.firstWhere(
        (r) => r.path == '/api/v1/integrations/discover/disc_1:decide',
      );
      expect((decideReq.body as Map)['decision'], 'deny_and_force_browser');
      // MUST NOT call PUT /api/v1/integrations/domain-policies from the client!
      expect(
        adapter.requests.where(
          (r) => r.path == '/api/v1/integrations/domain-policies',
        ),
        isEmpty,
      );
      expect(find.text('Force browser policy saved'), findsOneWidget);
    },
  );

  testWidgets(
    'FL-APPROVAL-CARDS offline-202 retries 503 with identical Idempotency-Key, persists queued answer in Drift across refresh, and evicts on ApprovalAnsweredEvent',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(1100, 900));
      addTearDown(() => tester.binding.setSurfaceSize(null));

      final db = HugoCacheDb.inMemory();
      addTearDown(db.close);
      final eventController = StreamController<HugoEvent>.broadcast();
      addTearDown(eventController.close);
      var answerAttempts = 0;

      final adapter = _FakeHttpAdapter((RequestOptions options) {
        if (options.method == 'GET' && options.path == '/api/v1/approvals') {
          return _jsonResponse(<String, Object?>{
            'items': <Map<String, Object?>>[
              <String, Object?>{
                'id': 'appr_q1',
                'kind': 'send',
                'summary': 'Send offline queued email',
                'detail': <String, Object?>{
                  'bot_id': 'bot_atlas',
                  'conversation_id': 'conv_1',
                },
                'status': 'open',
              },
            ],
          });
        }
        if (options.method == 'POST' &&
            options.path == '/api/v1/approvals/appr_q1/answer') {
          answerAttempts += 1;
          if (answerAttempts == 1) {
            throw DioException(
              requestOptions: options,
              response: Response<Object?>(
                requestOptions: options,
                statusCode: 503,
                data: <String, Object?>{
                  'code': 'bot_offline',
                  'title': 'Bot temporarily unreachable',
                  'status': 503,
                },
              ),
              type: DioExceptionType.badResponse,
            );
          }
          return _jsonResponse(
            <String, Object?>{
              'id': 'appr_q1',
              'kind': 'send',
              'summary': 'Send offline queued email',
              'status': 'open',
              'detail': <String, Object?>{
                'bot_id': 'bot_atlas',
                'conversation_id': 'conv_1',
                'queued_command_cseq': 42,
              },
            },
            statusCode: 202,
            extraHeaders: <String, List<String>>{
              'X-Hugo-Command-CSeq': <String>['42'],
            },
          );
        }
        return _jsonResponse(<String, Object?>{'items': <Object>[]});
      });

      final overrides = [
        hugoCacheDbProvider.overrideWithValue(db),
        hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
        shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
        allEventsProvider.overrideWith((_) => eventController.stream),
        approvalCardsLoadSignInsProvider.overrideWithValue(false),
      ];

      await tester.pumpWidget(
        _wrapScreen(focusApprovalId: 'appr_q1', overrides: overrides),
      );
      await tester.pumpAndSettle();

      // First attempt hits 503; retry with same answer returns 202 queued (#19).
      await tester.tap(find.byKey(const Key('approval-allow-once')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('approval-queued-banner')), findsNothing);

      await tester.tap(find.byKey(const Key('approval-allow-once')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('approval-queued-banner')), findsOneWidget);

      final answerPosts = adapter.requests
          .where(
            (r) =>
                r.method == 'POST' &&
                r.path == '/api/v1/approvals/appr_q1/answer',
          )
          .toList();
      expect(answerPosts.length, 2);
      final key1 = answerPosts[0].headers['Idempotency-Key']?.toString() ?? '';
      final key2 = answerPosts[1].headers['Idempotency-Key']?.toString() ?? '';
      expect(key1, isNotEmpty);
      expect(key2, key1);

      final persistedMeta = await tester.runAsync(
        () => db.getSyncMeta(
          accountId: '',
          scopeKey: 'approvals:queued_answers',
        ),
      );
      expect(persistedMeta?.nextCursor, isNotNull);
      final persistedMap =
          jsonDecode(persistedMeta!.nextCursor!) as Map<String, dynamic>;
      expect(persistedMap['appr_q1'], <String, dynamic>{
        'answer': 'allow_once',
        'idempotency_key': key1,
      });

      // Re-mount a fresh ProviderScope sharing the same Drift cache DB ->
      // queued answer survives listApprovals refresh!
      await tester.pumpWidget(
        _wrapScreen(focusApprovalId: 'appr_q1', overrides: overrides),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('approval-queued-banner')), findsOneWidget);

      // Once ApprovalAnsweredEvent arrives, queued entry is evicted from Drift.
      eventController.add(
        ApprovalAnsweredEvent(
          accountId: 'acct_acme',
          deviceId: 'dev_host',
          seq: 50,
          fence: 1,
          at: DateTime.utc(2026, 12, 12, 12, 5),
          botId: 'bot_atlas',
          conversationId: 'conv_1',
          data: const ApprovalAnsweredData(
            id: 'appr_q1',
            kind: 'send',
            summary: 'Send offline queued email',
            answer: 'allow_once',
            answeredBy: 'owner@acme.test',
          ),
        ),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('approval-queued-banner')), findsNothing);
      expect(find.byKey(const Key('approval-recorded-answer')), findsOneWidget);
      final evictedMeta = await tester.runAsync(
        () => db.getSyncMeta(
          accountId: '',
          scopeKey: 'approvals:queued_answers',
        ),
      );
      final evictedMap = evictedMeta?.nextCursor != null
          ? jsonDecode(evictedMeta!.nextCursor!) as Map<String, dynamic>
          : <String, dynamic>{};
      expect(evictedMap.containsKey('appr_q1'), isFalse);
    },
  );

  testWidgets(
    'FL-APPROVAL-CARDS gates expired approvals, prunes stale routine batches on refresh, and surfaces unknown 409 errors',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(1280, 960));
      addTearDown(() => tester.binding.setSurfaceSize(null));

      final db = HugoCacheDb.inMemory();
      addTearDown(db.close);
      var fetchCount = 0;

      final adapter = _FakeHttpAdapter((RequestOptions options) {
        if (options.method == 'GET' && options.path == '/api/v1/approvals') {
          fetchCount += 1;
          if (fetchCount == 1) {
            return _jsonResponse(<String, Object?>{
              'items': <Map<String, Object?>>[
                <String, Object?>{
                  'id': 'appr_expired_card',
                  'kind': 'send',
                  'summary': 'Expired card',
                  'detail': <String, Object?>{
                    'bot_id': 'bot_atlas',
                    'conversation_id': 'conv_1',
                  },
                  'status': 'expired',
                },
                <String, Object?>{
                  'id': 'appr_r1',
                  'kind': 'send',
                  'summary': 'Routine step 1',
                  'detail': <String, Object?>{
                    'bot_id': 'bot_atlas',
                    'conversation_id': 'conv_1',
                    'routine_fire_id': 'fire_stale',
                    'routine_name': 'Stale Wave',
                  },
                  'status': 'open',
                },
                <String, Object?>{
                  'id': 'appr_r2',
                  'kind': 'send',
                  'summary': 'Routine step 2',
                  'detail': <String, Object?>{
                    'bot_id': 'bot_atlas',
                    'conversation_id': 'conv_1',
                    'routine_fire_id': 'fire_stale',
                    'routine_name': 'Stale Wave',
                  },
                  'status': 'open',
                },
              ],
            });
          }
          // Second snapshot: appr_r1 & appr_r2 already answered elsewhere -> batch pruned!
          return _jsonResponse(<String, Object?>{
            'items': <Map<String, Object?>>[
              <String, Object?>{
                'id': 'appr_expired_card',
                'kind': 'send',
                'summary': 'Expired card',
                'detail': <String, Object?>{
                  'bot_id': 'bot_atlas',
                  'conversation_id': 'conv_1',
                },
                'status': 'expired',
              },
            ],
          });
        }
        return _jsonResponse(<String, Object?>{'items': <Object>[]});
      });

      const args = ApprovalCardsArgs(
        botId: 'bot_atlas',
        conversationId: 'conv_1',
        focusApprovalId: 'appr_expired_card',
      );
      final container = ProviderContainer(
        overrides: [
          hugoCacheDbProvider.overrideWithValue(db),
          hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
          allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
          approvalCardsLoadSignInsProvider.overrideWithValue(false),
        ],
      );
      addTearDown(container.dispose);

      await tester.pumpWidget(
        UncontrolledProviderScope(
          container: container,
          child: MaterialApp(
            theme: HugoTheme.build(mode: HugoThemeMode.dark),
            home: const Scaffold(
              body: ApprovalCardsScreen(
                botId: 'bot_atlas',
                conversationId: 'conv_1',
                focusApprovalId: 'appr_expired_card',
                animateSkeleton: false,
              ),
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();

      // Expired card renders terminal banner and disables answer buttons (#10).
      expect(find.byKey(const Key('approval-terminal-banner')), findsOneWidget);
      final allowBtn = tester.widget<HugoButton>(
        find.byKey(const Key('approval-allow-once')),
      );
      expect(allowBtn.onPressed, isNull);
      expect(find.byKey(const Key('routine-batch-card')), findsOneWidget);

      // Refresh removes unapproved stale routine batch when approvals disappear (#9).
      container.read(approvalCardsControllerProvider(args).notifier).refresh();
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('routine-batch-card')), findsNothing);
    },
  );

  test(
    'FL-APPROVAL-CARDS preserves queued state across 202 CSeq cache-first reload, still-open refresh, and mid-flight refresh (R3 #1, #3; R4 #5)',
    () async {
      final db = HugoCacheDb.inMemory();
      addTearDown(db.close);

      final postGate = Completer<void>();
      final refreshGetGate = Completer<void>();
      final postStarted = Completer<void>();
      final midFlightGetBlocked = Completer<void>();
      var getCount = 0;
      final adapter = _FakeHttpAdapter((RequestOptions options) async {
        if (options.method == 'GET' && options.path == '/api/v1/approvals') {
          getCount += 1;
          if (getCount == 2) {
            if (!midFlightGetBlocked.isCompleted) {
              midFlightGetBlocked.complete();
            }
            await refreshGetGate.future;
          }
          return _jsonResponse(<String, Object?>{
            'items': <Map<String, Object?>>[
              <String, Object?>{
                'id': 'appr_r3_q1',
                'kind': 'send',
                'summary': 'Send queued invoice',
                'detail': <String, Object?>{
                  'bot_id': 'bot_atlas',
                  'conversation_id': 'conv_1',
                },
                'status': 'open',
              },
            ],
          });
        }
        if (options.method == 'POST' &&
            options.path == '/api/v1/approvals/appr_r3_q1/answer') {
          if (!postStarted.isCompleted) {
            postStarted.complete();
          }
          await postGate.future;
          // 202 + X-Hugo-Command-CSeq with status: open, answer: null, no detail marker.
          return _jsonResponse(
            <String, Object?>{
              'id': 'appr_r3_q1',
              'kind': 'send',
              'summary': 'Send queued invoice',
              'detail': <String, Object?>{
                'bot_id': 'bot_atlas',
                'conversation_id': 'conv_1',
              },
              'status': 'open',
              'answer': null,
            },
            statusCode: 202,
            extraHeaders: <String, List<String>>{
              'x-hugo-command-cseq': <String>['42'],
            },
          );
        }
        return _jsonResponse(<String, Object?>{'items': <Object>[]});
      });

      const args = ApprovalCardsArgs(
        botId: 'bot_atlas',
        conversationId: 'conv_1',
        focusApprovalId: 'appr_r3_q1',
      );
      final container = ProviderContainer(
        overrides: [
          hugoCacheDbProvider.overrideWithValue(db),
          hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
          allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
          approvalCardsLoadSignInsProvider.overrideWithValue(false),
        ],
      );
      addTearDown(container.dispose);
      final sub = container.listen(approvalCardsControllerProvider(args), (_, _) {});
      addTearDown(sub.close);

      final ctrl = container.read(approvalCardsControllerProvider(args).notifier);
      await _waitUntil(
        () =>
            container.read(approvalCardsControllerProvider(args)).lastSyncedAt != null &&
            container
                .read(approvalCardsControllerProvider(args))
                .approvals
                .any((a) => a.id == 'appr_r3_q1'),
      );

      // Start 202 answer submission, then trigger a same-account refresh whose
      // GET /api/v1/approvals stays in flight until after postGate completes (#3, R4 #5).
      final submitFuture = ctrl.answerApproval('appr_r3_q1', HugoApprovalAnswer.allowOnce);
      await postStarted.future.timeout(const Duration(seconds: 5));
      expect(postStarted.isCompleted, isTrue);

      ctrl.refresh();
      await midFlightGetBlocked.future.timeout(const Duration(seconds: 5));
      expect(midFlightGetBlocked.isCompleted, isTrue);

      // Complete 202 response while mid-flight refresh GET is still pending.
      postGate.complete();
      await submitFuture;
      await _waitUntil(
        () => container
            .read(approvalCardsControllerProvider(args))
            .queuedApprovalIds
            .contains('appr_r3_q1'),
      );

      // Release the mid-flight GET returning still-open status BEFORE any second
      // refresh(): stale-gen _queuedCache must NOT have been dropped!
      final syncBeforeMidFlightRelease =
          container.read(approvalCardsControllerProvider(args)).lastSyncedAt;
      await Future<void>.delayed(const Duration(milliseconds: 2));
      refreshGetGate.complete();
      await _waitUntil(
        () =>
            container.read(approvalCardsControllerProvider(args)).lastSyncedAt !=
            syncBeforeMidFlightRelease,
      );
      final afterMidFlightGet = container.read(approvalCardsControllerProvider(args));
      expect(afterMidFlightGet.queuedApprovalIds, contains('appr_r3_q1'));
      expect(
        afterMidFlightGet.approvals.firstWhere((a) => a.id == 'appr_r3_q1').answer,
        'allow_once',
      );

      // Follow-up cache-first + still-open network refresh must NOT evict queued state (#1).
      final syncBeforeFollowUpRefresh =
          container.read(approvalCardsControllerProvider(args)).lastSyncedAt;
      await Future<void>.delayed(const Duration(milliseconds: 2));
      ctrl.refresh();
      await _waitUntil(
        () =>
            getCount >= 3 &&
            container.read(approvalCardsControllerProvider(args)).lastSyncedAt !=
                syncBeforeFollowUpRefresh,
      );
      final afterRefresh = container.read(approvalCardsControllerProvider(args));
      expect(afterRefresh.queuedApprovalIds, contains('appr_r3_q1'));
      expect(
        afterRefresh.approvals.firstWhere((a) => a.id == 'appr_r3_q1').answer,
        'allow_once',
      );
    },
  );

  test(
    'FL-APPROVAL-CARDS routine batch handles all-in-flight pendingIds.isEmpty, settled in-flight siblings, and isolated 409 idempotency_key_reuse (R3 #2; R4 #4, #6)',
    () async {
      final db = HugoCacheDb.inMemory();
      addTearDown(db.close);

      // (a) All pending steps in-flight (pendingIds.isEmpty) keeps approved == false.
      {
        final gate1 = Completer<void>();
        final gate2 = Completer<void>();
        final step1Started = Completer<void>();
        final step2Started = Completer<void>();
        final adapter = _FakeHttpAdapter((RequestOptions options) async {
          if (options.method == 'GET' && options.path == '/api/v1/approvals') {
            return _jsonResponse(<String, Object?>{
              'items': <Map<String, Object?>>[
                <String, Object?>{
                  'id': 'appr_a1',
                  'kind': 'send',
                  'summary': 'Batch A1',
                  'detail': <String, Object?>{
                    'bot_id': 'bot_atlas',
                    'conversation_id': 'conv_a',
                    'routine_fire_id': 'fire_a',
                    'routine_name': 'All In Flight',
                  },
                  'status': 'open',
                },
                <String, Object?>{
                  'id': 'appr_a2',
                  'kind': 'send',
                  'summary': 'Batch A2',
                  'detail': <String, Object?>{
                    'bot_id': 'bot_atlas',
                    'conversation_id': 'conv_a',
                    'routine_fire_id': 'fire_a',
                    'routine_name': 'All In Flight',
                  },
                  'status': 'open',
                },
              ],
            });
          }
          if (options.path == '/api/v1/approvals/appr_a1/answer') {
            if (!step1Started.isCompleted) step1Started.complete();
            await gate1.future;
            return _jsonResponse(<String, Object?>{
              'id': 'appr_a1',
              'kind': 'send',
              'summary': 'Batch A1',
              'status': 'answered',
              'answer': 'allow_once',
            });
          }
          if (options.path == '/api/v1/approvals/appr_a2/answer') {
            if (!step2Started.isCompleted) step2Started.complete();
            await gate2.future;
            return _jsonResponse(<String, Object?>{
              'id': 'appr_a2',
              'kind': 'send',
              'summary': 'Batch A2',
              'status': 'answered',
              'answer': 'allow_once',
            });
          }
          return _jsonResponse(<String, Object?>{'items': <Object>[]});
        });

        const args = ApprovalCardsArgs(botId: 'bot_atlas', conversationId: 'conv_a');
        final container = ProviderContainer(
          overrides: [
            hugoCacheDbProvider.overrideWithValue(db),
            hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
            shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
            allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
            approvalCardsLoadSignInsProvider.overrideWithValue(false),
          ],
        );
        final sub = container.listen(approvalCardsControllerProvider(args), (_, _) {});
        try {
          final ctrl = container.read(approvalCardsControllerProvider(args).notifier);
          await _waitUntil(
            () =>
                container.read(approvalCardsControllerProvider(args)).lastSyncedAt !=
                    null &&
                container
                    .read(approvalCardsControllerProvider(args))
                    .routineBatches
                    .any((b) => b.batchId == 'fire_a'),
          );

          final f1 = ctrl.answerApproval('appr_a1', HugoApprovalAnswer.allowOnce);
          final f2 = ctrl.answerApproval('appr_a2', HugoApprovalAnswer.allowOnce);
          await Future.wait(<Future<void>>[
            step1Started.future.timeout(const Duration(seconds: 5)),
            step2Started.future.timeout(const Duration(seconds: 5)),
          ]);

          // pendingIds is empty because every step is currently submitting -> approved stays false.
          await ctrl.approveRoutineBatch('fire_a');
          expect(
            container
                .read(approvalCardsControllerProvider(args))
                .routineBatches
                .firstWhere((b) => b.batchId == 'fire_a')
                .approved,
            isFalse,
          );

          gate1.complete();
          gate2.complete();
          await Future.wait(<Future<void>>[f1, f2]);
        } finally {
          sub.close();
          container.dispose();
        }
      }

      // (b) In-flight sibling finishes while batch runs -> batch marks approved == true (R4 #4).
      {
        final step1Gate = Completer<void>();
        final step2Gate = Completer<void>();
        final step1Started = Completer<void>();
        final step2Started = Completer<void>();
        final adapter = _FakeHttpAdapter((RequestOptions options) async {
          if (options.method == 'GET' && options.path == '/api/v1/approvals') {
            return _jsonResponse(<String, Object?>{
              'items': <Map<String, Object?>>[
                <String, Object?>{
                  'id': 'appr_b1',
                  'kind': 'send',
                  'summary': 'Batch B1',
                  'detail': <String, Object?>{
                    'bot_id': 'bot_atlas',
                    'conversation_id': 'conv_b',
                    'routine_fire_id': 'fire_b',
                    'routine_name': 'Settling Sibling',
                  },
                  'status': 'open',
                },
                <String, Object?>{
                  'id': 'appr_b2',
                  'kind': 'send',
                  'summary': 'Batch B2',
                  'detail': <String, Object?>{
                    'bot_id': 'bot_atlas',
                    'conversation_id': 'conv_b',
                    'routine_fire_id': 'fire_b',
                    'routine_name': 'Settling Sibling',
                  },
                  'status': 'open',
                },
              ],
            });
          }
          if (options.path == '/api/v1/approvals/appr_b1/answer') {
            if (!step1Started.isCompleted) step1Started.complete();
            await step1Gate.future;
            return _jsonResponse(<String, Object?>{
              'id': 'appr_b1',
              'kind': 'send',
              'summary': 'Batch B1',
              'status': 'answered',
              'answer': 'allow_once',
            });
          }
          if (options.path == '/api/v1/approvals/appr_b2/answer') {
            if (!step2Started.isCompleted) step2Started.complete();
            await step2Gate.future;
            return _jsonResponse(<String, Object?>{
              'id': 'appr_b2',
              'kind': 'send',
              'summary': 'Batch B2',
              'status': 'answered',
              'answer': 'allow_once',
            });
          }
          return _jsonResponse(<String, Object?>{'items': <Object>[]});
        });

        const args = ApprovalCardsArgs(botId: 'bot_atlas', conversationId: 'conv_b');
        final container = ProviderContainer(
          overrides: [
            hugoCacheDbProvider.overrideWithValue(db),
            hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
            shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
            allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
            approvalCardsLoadSignInsProvider.overrideWithValue(false),
          ],
        );
        final sub = container.listen(approvalCardsControllerProvider(args), (_, _) {});
        try {
          final ctrl = container.read(approvalCardsControllerProvider(args).notifier);
          await _waitUntil(
            () =>
                container.read(approvalCardsControllerProvider(args)).lastSyncedAt !=
                    null &&
                container
                    .read(approvalCardsControllerProvider(args))
                    .routineBatches
                    .any((b) => b.batchId == 'fire_b'),
          );

          // Start step 1 individually, then start batch (skips step 1, submits step 2).
          final step1Future = ctrl.answerApproval('appr_b1', HugoApprovalAnswer.allowOnce);
          await step1Started.future.timeout(const Duration(seconds: 5));
          final batchFuture = ctrl.approveRoutineBatch('fire_b');
          await step2Started.future.timeout(const Duration(seconds: 5));

          // Step 1 settles to answered BEFORE step 2 completes.
          step1Gate.complete();
          await step1Future;
          step2Gate.complete();
          await batchFuture;

          final batch = container
              .read(approvalCardsControllerProvider(args))
              .routineBatches
              .firstWhere((b) => b.batchId == 'fire_b');
          expect(batch.approved, isTrue);
          expect(batch.errorMessage, isNull);
        } finally {
          sub.close();
          container.dispose();
        }
      }

      // (c) Isolated 409 idempotency_key_reuse (no in-flight sibling) keeps approved == false
      //     with errorMessage until retry succeeds.
      {
        var step2Hits = 0;
        final adapter = _FakeHttpAdapter((RequestOptions options) async {
          if (options.method == 'GET' && options.path == '/api/v1/approvals') {
            return _jsonResponse(<String, Object?>{
              'items': <Map<String, Object?>>[
                <String, Object?>{
                  'id': 'appr_c1',
                  'kind': 'send',
                  'summary': 'Batch C1',
                  'detail': <String, Object?>{
                    'bot_id': 'bot_atlas',
                    'conversation_id': 'conv_c',
                    'routine_fire_id': 'fire_c',
                    'routine_name': 'Idem Reuse',
                  },
                  'status': 'open',
                },
                <String, Object?>{
                  'id': 'appr_c2',
                  'kind': 'send',
                  'summary': 'Batch C2',
                  'detail': <String, Object?>{
                    'bot_id': 'bot_atlas',
                    'conversation_id': 'conv_c',
                    'routine_fire_id': 'fire_c',
                    'routine_name': 'Idem Reuse',
                  },
                  'status': 'open',
                },
              ],
            });
          }
          if (options.path == '/api/v1/approvals/appr_c1/answer') {
            return _jsonResponse(<String, Object?>{
              'id': 'appr_c1',
              'kind': 'send',
              'summary': 'Batch C1',
              'status': 'answered',
              'answer': 'allow_once',
            });
          }
          if (options.path == '/api/v1/approvals/appr_c2/answer') {
            step2Hits += 1;
            if (step2Hits == 1) {
              throw DioException(
                requestOptions: options,
                response: Response<Object?>(
                  requestOptions: options,
                  statusCode: 409,
                  data: <String, Object?>{
                    'type': 'about:blank',
                    'title': 'Conflict',
                    'status': 409,
                    'code': 'idempotency_key_reuse',
                    'detail': 'Same key already in flight',
                  },
                ),
                type: DioExceptionType.badResponse,
              );
            }
            return _jsonResponse(<String, Object?>{
              'id': 'appr_c2',
              'kind': 'send',
              'summary': 'Batch C2',
              'status': 'answered',
              'answer': 'allow_once',
            });
          }
          return _jsonResponse(<String, Object?>{'items': <Object>[]});
        });

        const args = ApprovalCardsArgs(botId: 'bot_atlas', conversationId: 'conv_c');
        final container = ProviderContainer(
          overrides: [
            hugoCacheDbProvider.overrideWithValue(db),
            hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
            shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
            allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
            approvalCardsLoadSignInsProvider.overrideWithValue(false),
          ],
        );
        final sub = container.listen(approvalCardsControllerProvider(args), (_, _) {});
        try {
          final ctrl = container.read(approvalCardsControllerProvider(args).notifier);
          await _waitUntil(
            () =>
                container.read(approvalCardsControllerProvider(args)).lastSyncedAt !=
                    null &&
                container
                    .read(approvalCardsControllerProvider(args))
                    .routineBatches
                    .any((b) => b.batchId == 'fire_c'),
          );

          await ctrl.approveRoutineBatch('fire_c');
          final midBatch = container
              .read(approvalCardsControllerProvider(args))
              .routineBatches
              .firstWhere((b) => b.batchId == 'fire_c');
          expect(midBatch.approved, isFalse);
          expect(midBatch.errorMessage, isNotNull);

          await ctrl.approveRoutineBatch('fire_c');
          final finalBatch = container
              .read(approvalCardsControllerProvider(args))
              .routineBatches
              .firstWhere((b) => b.batchId == 'fire_c');
          expect(finalBatch.approved, isTrue);
        } finally {
          sub.close();
          container.dispose();
        }
      }
    },
  );

  test(
    'FL-APPROVAL-CARDS AC6 satisfies NFR-1 with zero vendor telemetry, role checks, hand-written DTOs, or cross-feature imports',
    () {
      final dir = Directory('lib/features/approval_cards');
      final files = dir
          .listSync(recursive: true)
          .whereType<File>()
          .where((f) => f.path.endsWith('.dart'))
          .toList();
      expect(files.length, greaterThanOrEqualTo(2));

      final forbiddenRole = RegExp(
        r'\b(role\s*==|role\s*!=|\.role\b|isAdmin\b|isOwner\b|isOperator\b)',
      );
      final forbiddenTelemetry = RegExp(
        r'\b(datadog|dd_trace|statsd|prometheus|firebase_analytics|sentry_flutter)\b',
        caseSensitive: false,
      );
      final forbiddenDto = RegExp(r'factory\s+\w+\.fromJson\s*\(');
      final forbiddenHttp = RegExp(r'\b(package:http/|HttpClient\s*\(|Dio\s*\()');
      final forbiddenCrossFeature = RegExp(
        r'''import\s+['"](?:package:hugo_app/features/(?!approval_cards/)|\.\./(?!\.\./|approval_cards/))''',
      );

      for (final file in files) {
        final content = file.readAsStringSync();
        expect(forbiddenRole.hasMatch(content), isFalse, reason: file.path);
        expect(forbiddenTelemetry.hasMatch(content), isFalse, reason: file.path);
        expect(forbiddenDto.hasMatch(content), isFalse, reason: file.path);
        expect(forbiddenHttp.hasMatch(content), isFalse, reason: file.path);
        expect(forbiddenCrossFeature.hasMatch(content), isFalse, reason: file.path);
      }
    },
  );
}

Future<void> _waitUntil(
  bool Function() predicate, {
  Duration timeout = const Duration(seconds: 5),
}) async {
  final deadline = DateTime.now().add(timeout);
  while (!predicate()) {
    if (DateTime.now().isAfter(deadline)) {
      fail('Timed out after $timeout waiting for condition');
    }
    await Future<void>.delayed(const Duration(milliseconds: 5));
  }
}
