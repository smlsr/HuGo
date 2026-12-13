// Ticket: FL-APPROVAL-CARDS
import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:dio/dio.dart';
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
    required this.headers,
    required this.body,
  });

  final String method;
  final String path;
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
        headers: Map<String, dynamic>.from(options.headers),
        body: decoded,
      ),
    );
    return await handler(options);
  }

  @override
  void close({bool force = false}) {}
}

ResponseBody _jsonResponse(Object payload, {int statusCode = 200}) {
  return ResponseBody.fromString(
    jsonEncode(payload),
    statusCode,
    headers: <String, List<String>>{
      Headers.contentTypeHeader: <String>[Headers.jsonContentType],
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
          <String, String>{'obj': 'sign_in', 'act': 'write'},
          <String, String>{'obj': 'integration_policy', 'act': 'write'},
          <String, String>{'obj': 'integration_policy', 'act': 'admin'},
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
  testWidgets(
    'FL-APPROVAL-CARDS AC1 answers approval cards (once, conversation, always, deny) and questions with idempotency keys and live sync',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(1100, 900));
      addTearDown(() => tester.binding.setSurfaceSize(null));

      final logger = MemoryHugoShellLogger();
      final eventController = StreamController<HugoEvent>.broadcast();
      addTearDown(eventController.close);

      final items = <Map<String, Object?>>[
        <String, Object?>{
          'id': 'appr_1',
          'run_id': 'run_1',
          'kind': 'send',
          'summary': 'Send invoice email to finance@acme.test',
          'detail': <String, Object?>{
            'bot_id': 'bot_atlas',
            'conversation_id': 'conv_1',
            'site': 'mail.acme.test',
          },
          'status': 'pending',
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
          'status': 'pending',
        },
        <String, Object?>{
          'id': 'appr_3',
          'run_id': 'run_1',
          'kind': 'delete',
          'summary': 'Delete stale draft',
          'detail': <String, Object?>{
            'bot_id': 'bot_atlas',
            'conversation_id': 'conv_1',
          },
          'status': 'pending',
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
          final answer = body['answer'] as String;
          final base = items.firstWhere((e) => e['id'] == id);
          return _jsonResponse(<String, Object?>{
            ...base,
            'status': 'answered',
            'answer': answer,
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
            hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
            hugoShellLoggerProvider.overrideWithValue(logger),
            shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
            allEventsProvider.overrideWith((_) => eventController.stream),
            approvalCardsLoadSignInsProvider.overrideWithValue(false),
            approvalCardsSupplementProvider(args).overrideWithValue(
              const ApprovalCardsSupplement(
                questions: <ApprovalQuestionItem>[
                  ApprovalQuestionItem(
                    id: 'q_1',
                    question: 'Which quarterly sheet should Atlas update?',
                    options: <HugoQuestionOption>[
                      HugoQuestionOption(id: 'q1', label: 'Q4 Forecast'),
                      HugoQuestionOption(id: 'q2', label: 'Q1 Budget'),
                    ],
                  ),
                ],
              ),
            ),
          ],
        ),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('screen-approval-cards')), findsOneWidget);
      expect(find.byKey(const Key('approval-card')), findsOneWidget);

      // Tap allow-always on appr_1 -> Rule added banner + recorded answer.
      await tester.tap(find.byKey(const Key('approval-allow-always')));
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('approval-recorded-answer')), findsOneWidget);
      expect(find.byKey(const Key('approval-rule-added-banner')), findsOneWidget);
      final answerReq = adapter.requests.firstWhere(
        (r) => r.path == '/api/v1/approvals/appr_1/answer',
      );
      expect((answerReq.body as Map)['answer'], 'allow_always');
      expect(answerReq.headers['Idempotency-Key'], isNotEmpty);

      // Switch to appr_2 and tap allow-conversation.
      await tester.tap(find.byKey(const ValueKey<String>('approval-queue-appr_2')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('approval-allow-conversation')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('approval-recorded-answer')), findsOneWidget);
      expect(find.byKey(const Key('approval-grant-banner')), findsOneWidget);
      final convReq = adapter.requests.firstWhere(
        (r) => r.path == '/api/v1/approvals/appr_2/answer',
      );
      expect((convReq.body as Map)['answer'], 'allow_conversation');
      expect(convReq.headers['Idempotency-Key'], isNotEmpty);

      // Switch to appr_3 and simulate live ApprovalAnsweredEvent from another device.
      await tester.tap(find.byKey(const ValueKey<String>('approval-queue-appr_3')));
      await tester.pumpAndSettle();
      eventController.add(
        ApprovalAnsweredEvent(
          accountId: 'acct_acme',
          deviceId: 'dev_mobile',
          seq: 12,
          fence: 1,
          at: DateTime.utc(2026, 12, 12, 12, 0),
          botId: 'bot_atlas',
          conversationId: 'conv_1',
          data: const ApprovalAnsweredData(
            id: 'appr_3',
            kind: 'delete',
            summary: 'Delete stale draft',
            answer: 'deny',
            answeredBy: 'owner@acme.test',
          ),
        ),
      );
      await tester.pumpAndSettle();
      expect(find.textContaining('Denied by owner@acme.test'), findsOneWidget);

      // Answer the Question card.
      await tester.tap(find.byKey(const Key('question-option-q1')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('question-submit')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('question-recorded-answer')), findsOneWidget);
      expect(find.textContaining('Q4 Forecast'), findsWidgets);
    },
  );

  testWidgets(
    'FL-APPROVAL-CARDS AC-CR009-1 submits masked MFA code without logging, approves routine batch, and writes force_browser on discovery deny',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(1280, 1000));
      addTearDown(() => tester.binding.setSurfaceSize(null));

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
                'status': 'pending',
              },
              <String, Object?>{
                'id': 'appr_b2',
                'kind': 'publish',
                'summary': 'Post standup digest to Slack',
                'detail': <String, Object?>{
                  'bot_id': 'bot_atlas',
                  'conversation_id': 'conv_1',
                },
                'status': 'pending',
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
            options.path.startsWith('/api/v1/approvals/') &&
            options.path.endsWith('/answer')) {
          final id = options.path.split('/')[4];
          return _jsonResponse(<String, Object?>{
            'id': id,
            'kind': 'send',
            'summary': 'Approved step',
            'status': 'answered',
            'answer': 'allow_once',
          });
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
          });
        }
        if (options.method == 'PUT' &&
            options.path == '/api/v1/integrations/domain-policies') {
          return _jsonResponse(<String, Object?>{
            'id': 'pol_1',
            'domain': 'billing.example.com',
            'routing_mode': 'force_browser',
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
            hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
            hugoShellLoggerProvider.overrideWithValue(logger),
            shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
            allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
            approvalCardsLoadSignInsProvider.overrideWithValue(false),
            approvalCardsSupplementProvider(args).overrideWithValue(
              const ApprovalCardsSupplement(
                mfaChallenges: <MfaQuickEntryItem>[
                  MfaQuickEntryItem(
                    requestId: 'signin_1',
                    site: 'apple.com',
                    computerId: 'comp_1',
                  ),
                ],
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

      // 1. Masked 6-digit MFA Quick-Entry submission.
      const secretCode = '482913';
      await tester.enterText(
        find.descendant(
          of: find.byKey(const Key('mfa-code-input')),
          matching: find.byType(EditableText),
        ),
        secretCode,
      );
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('mfa-code-submit')));
      await tester.pumpAndSettle();

      final mfaReq = adapter.requests.firstWhere(
        (r) => r.path == '/api/v1/sign-in-requests/signin_1/mfa-code',
      );
      expect((mfaReq.body as Map)['code'], secretCode);
      expect(find.text('Verified'), findsOneWidget);
      // Verify code is NEVER echoed or logged.
      expect(find.textContaining(secretCode), findsNothing);
      for (final record in logger.records) {
        expect(record.toJson().toString(), isNot(contains(secretCode)));
      }

      // 2. Batched Routine Approval Bundle.
      await tester.tap(find.byKey(const Key('routine-batch-approve')));
      await tester.pumpAndSettle();

      final batchAnswerPaths = adapter.requests
          .where((r) => r.path.endsWith('/answer'))
          .map((r) => r.path)
          .toList();
      expect(
        batchAnswerPaths,
        containsAll(<String>[
          '/api/v1/approvals/appr_b1/answer',
          '/api/v1/approvals/appr_b2/answer',
        ]),
      );
      expect(find.text('Batch approved'), findsOneWidget);

      // 3. Discovered Digital MCP Consent -> Deny & Always Use Browser writes force_browser policy.
      await tester.ensureVisible(find.byKey(const Key('discovery-deny-browser')));
      await tester.tap(find.byKey(const Key('discovery-deny-browser')));
      await tester.pumpAndSettle();

      final decideReq = adapter.requests.firstWhere(
        (r) => r.path == '/api/v1/integrations/discover/disc_1:decide',
      );
      expect((decideReq.body as Map)['decision'], 'deny_and_force_browser');

      final policyReq = adapter.requests.firstWhere(
        (r) => r.path == '/api/v1/integrations/domain-policies',
      );
      expect((policyReq.body as Map)['domain'], 'billing.example.com');
      expect((policyReq.body as Map)['routing_mode'], 'force_browser');
      expect(find.text('Force browser policy saved'), findsOneWidget);
    },
  );

  testWidgets(
    'FL-APPROVAL-CARDS AC2 handles all 5 states (loading, empty, error+retry, ready, offline) and viewer permission gating',
    (WidgetTester tester) async {
      // Loading -> Empty state.
      final emptyAdapter = _FakeHttpAdapter((_) => _jsonResponse({'items': []}));
      await tester.pumpWidget(
        _wrapScreen(
          overrides: [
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

      // Error + retry transition to ready.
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
              'id': 'appr_v1',
              'kind': 'send',
              'summary': 'Send digest',
              'status': 'pending',
            },
          ],
        });
      });

      await tester.pumpWidget(
        _wrapScreen(
          overrides: [
            hugoApiProvider.overrideWithValue(_buildFakeApi(retryAdapter)),
            shellPermissionsProvider.overrideWith((_) async => _viewerPerms()),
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
      // Viewer cannot answer: read-only pill visible and allow-once disabled.
      expect(find.byKey(const Key('approval-read-only-pill')), findsOneWidget);
      await tester.tap(find.byKey(const Key('approval-allow-once')));
      await tester.pumpAndSettle();
      expect(
        retryAdapter.requests.where((r) => r.path.endsWith('/answer')),
        isEmpty,
      );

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

  test(
    'FL-APPROVAL-CARDS AC3 satisfies NFR-1 with zero vendor telemetry, role checks, hand-written DTOs, or cross-feature imports',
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
