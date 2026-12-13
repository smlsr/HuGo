// Ticket: FL-APPROVALS-INBOX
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
import 'package:hugo_app/features/approvals_inbox/controller.dart';
import 'package:hugo_app/features/approvals_inbox/screen.dart';
import 'package:hugo_chat/hugo_chat.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

class _FakeHttpAdapter implements HttpClientAdapter {
  _FakeHttpAdapter(this.handler);

  final FutureOr<ResponseBody> Function(RequestOptions options) handler;
  final List<RequestOptions> requests = <RequestOptions>[];

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<List<int>>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    requests.add(options);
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
          <String, String>{'obj': 'bot', 'act': 'read'},
        ],
      },
    );

ShellPermissions _viewerPerms() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <Map<String, String>>[
          <String, String>{'obj': 'approval', 'act': 'read'},
          <String, String>{'obj': 'bot', 'act': 'read'},
        ],
      },
    );

Widget _wrapInbox(List<dynamic> overrides) {
  return ProviderScope(
    key: UniqueKey(),
    overrides: overrides.cast(),
    child: MaterialApp(
      theme: HugoTheme.build(mode: HugoThemeMode.dark),
      home: const Scaffold(
        body: ApprovalsInboxScreen(animateSkeleton: false),
      ),
    ),
  );
}

void main() {
  setUpAll(() {
    driftRuntimeOptions.dontWarnAboutMultipleDatabases = true;
  });

  testWidgets(
    'FL-APPROVALS-INBOX AC1 tapping inbox-row opens the inline approval card',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(1200, 900));
      addTearDown(() => tester.binding.setSurfaceSize(null));

      final db = HugoCacheDb.inMemory();
      addTearDown(db.close);
      final adapter = _FakeHttpAdapter((RequestOptions options) {
        if (options.method == 'GET' && options.path == '/api/v1/bots') {
          return _jsonResponse(<String, Object?>{
            'items': <Map<String, Object?>>[
              <String, Object?>{'id': 'bot_atlas', 'name': 'Atlas'},
            ],
          });
        }
        if (options.method == 'GET' && options.path == '/api/v1/approvals') {
          return _jsonResponse(<String, Object?>{
            'items': <Map<String, Object?>>[
              <String, Object?>{
                'id': 'appr_a1',
                'kind': 'send',
                'summary': 'Send customer recap #1',
                'detail': <String, Object?>{'bot_id': 'bot_atlas'},
                'status': 'open',
              },
            ],
          });
        }
        return _jsonResponse(<String, Object?>{'items': <Object>[]});
      });

      await tester.pumpWidget(
        _wrapInbox([
          hugoCacheDbProvider.overrideWithValue(db),
          hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
          allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
        ]),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('screen-approvals-inbox')), findsOneWidget);
      await tester.tap(find.byKey(const Key('inbox-row')).first);
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('inbox-detail-card')), findsOneWidget);
      expect(find.byKey(const Key('approval-card')), findsOneWidget);
    },
  );

  testWidgets(
    'FL-APPROVALS-INBOX AC2 activates inbox-bulk-allow, persists per item, and handles 409 approval_already_answered',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(1200, 900));
      addTearDown(() => tester.binding.setSurfaceSize(null));

      final db = HugoCacheDb.inMemory();
      addTearDown(db.close);
      final approvals = <Map<String, Object?>>[
        <String, Object?>{
          'id': 'appr_a1',
          'kind': 'send',
          'summary': 'Send customer recap #1',
          'detail': <String, Object?>{'bot_id': 'bot_atlas'},
          'status': 'open',
        },
        <String, Object?>{
          'id': 'appr_a2',
          'kind': 'send',
          'summary': 'Send customer recap #2',
          'detail': <String, Object?>{'bot_id': 'bot_atlas'},
          'status': 'open',
        },
        <String, Object?>{
          'id': 'appr_a3',
          'kind': 'send',
          'summary': 'Send customer recap #3',
          'detail': <String, Object?>{'bot_id': 'bot_atlas'},
          'status': 'open',
        },
      ];

      final adapter = _FakeHttpAdapter((RequestOptions options) {
        if (options.method == 'GET' && options.path == '/api/v1/bots') {
          return _jsonResponse(<String, Object?>{
            'items': <Map<String, Object?>>[
              <String, Object?>{'id': 'bot_atlas', 'name': 'Atlas'},
            ],
          });
        }
        if (options.method == 'GET' && options.path == '/api/v1/approvals') {
          return _jsonResponse(<String, Object?>{'items': approvals});
        }
        if (options.method == 'POST' &&
            options.path == '/api/v1/approvals/appr_a2/answer') {
          throw DioException(
            requestOptions: options,
            response: Response<Object?>(
              requestOptions: options,
              statusCode: 409,
              data: <String, Object?>{
                'code': 'approval_already_answered',
                'status': 409,
              },
            ),
            type: DioExceptionType.badResponse,
          );
        }
        if (options.method == 'POST' && options.path.endsWith('/answer')) {
          final id = options.path.split('/')[4];
          final body = jsonDecode(options.data as String) as Map<String, dynamic>;
          final base = approvals.firstWhere((e) => e['id'] == id);
          return _jsonResponse(<String, Object?>{
            ...base,
            'status': 'answered',
            'answer': body['answer'],
            'answered_by': 'owner@acme.test',
          });
        }
        return _jsonResponse(<String, Object?>{'items': <Object>[]});
      });

      await tester.pumpWidget(
        _wrapInbox([
          hugoCacheDbProvider.overrideWithValue(db),
          hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
          allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
        ]),
      );
      await tester.pumpAndSettle();

      await tester.tap(find.byKey(const Key('inbox-bulk-allow')));
      await tester.pumpAndSettle();

      final answeredPaths = adapter.requests
          .where((r) => r.path.endsWith('/answer'))
          .map((r) => r.path)
          .toList();
      expect(
        answeredPaths,
        containsAll(<String>[
          '/api/v1/approvals/appr_a1/answer',
          '/api/v1/approvals/appr_a2/answer',
          '/api/v1/approvals/appr_a3/answer',
        ]),
      );
      expect(find.byKey(const Key('inbox-bulk-result')), findsOneWidget);
    },
  );

  testWidgets(
    'FL-APPROVALS-INBOX AC3 handles 403 error+retry, offline banner, loading, and empty state',
    (WidgetTester tester) async {
      final db = HugoCacheDb.inMemory();
      addTearDown(db.close);

      // Loading -> Empty state.
      final emptyAdapter = _FakeHttpAdapter((_) => _jsonResponse({'items': []}));
      await tester.pumpWidget(
        _wrapInbox([
          hugoCacheDbProvider.overrideWithValue(db),
          hugoApiProvider.overrideWithValue(_buildFakeApi(emptyAdapter)),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
          allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
        ]),
      );
      expect(find.byKey(const Key('screen-state-loading')), findsOneWidget);
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-empty')), findsOneWidget);

      // 403 Error -> retry -> ready.
      var shouldFail = true;
      final adapter = _FakeHttpAdapter((RequestOptions options) {
        if (options.path == '/api/v1/bots') {
          return _jsonResponse(<String, Object?>{'items': <Object>[]});
        }
        if (shouldFail) {
          shouldFail = false;
          throw DioException(
            requestOptions: options,
            response: Response<Object?>(
              requestOptions: options,
              statusCode: 403,
              data: <String, Object?>{'title': 'Forbidden', 'status': 403},
            ),
            type: DioExceptionType.badResponse,
          );
        }
        return _jsonResponse(<String, Object?>{
          'items': <Map<String, Object?>>[
            <String, Object?>{
              'id': 'appr_v1',
              'kind': 'send',
              'summary': 'Send summary',
              'status': 'open',
            },
          ],
        });
      });

      await tester.pumpWidget(
        _wrapInbox([
          hugoCacheDbProvider.overrideWithValue(db),
          hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
          allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
        ]),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-error')), findsOneWidget);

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
        _wrapInbox([
          hugoCacheDbProvider.overrideWithValue(db),
          hugoApiProvider.overrideWithValue(_buildFakeApi(offlineAdapter)),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
          allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
        ]),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);
      expect(find.byKey(const Key('offline-banner')), findsOneWidget);
    },
  );

  testWidgets(
    'FL-APPROVALS-INBOX AC4 hides bulk-allow and renders read-only pill for viewer@acme.test',
    (WidgetTester tester) async {
      final db = HugoCacheDb.inMemory();
      addTearDown(db.close);
      final adapter = _FakeHttpAdapter((RequestOptions options) {
        if (options.path == '/api/v1/bots') {
          return _jsonResponse(<String, Object?>{'items': <Object>[]});
        }
        return _jsonResponse(<String, Object?>{
          'items': <Map<String, Object?>>[
            <String, Object?>{
              'id': 'appr_v1',
              'kind': 'send',
              'summary': 'Send summary',
              'status': 'open',
            },
          ],
        });
      });

      await tester.pumpWidget(
        _wrapInbox([
          hugoCacheDbProvider.overrideWithValue(db),
          hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
          shellPermissionsProvider.overrideWith((_) async => _viewerPerms()),
          allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
        ]),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);
      expect(find.byKey(const Key('inbox-read-only-pill')), findsOneWidget);
      expect(find.byKey(const Key('inbox-bulk-allow')), findsNothing);
    },
  );

  testWidgets(
    'FL-APPROVALS-INBOX AC5 Verify exercises inbox-filter-bot, inbox-row, inbox-bulk-allow, live events, and offline 202 persistence',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(1200, 900));
      addTearDown(() => tester.binding.setSurfaceSize(null));

      final db = HugoCacheDb.inMemory();
      addTearDown(db.close);
      final logger = MemoryHugoShellLogger();
      final eventController = StreamController<HugoEvent>.broadcast();
      addTearDown(eventController.close);

      final approvals = <Map<String, Object?>>[
        <String, Object?>{
          'id': 'appr_a1',
          'kind': 'send',
          'summary': 'Send customer recap #1',
          'detail': <String, Object?>{'bot_id': 'bot_atlas'},
          'status': 'open',
        },
        <String, Object?>{
          'id': 'appr_a2',
          'kind': 'send',
          'summary': 'Send customer recap #2',
          'detail': <String, Object?>{'bot_id': 'bot_atlas'},
          'status': 'open',
        },
        <String, Object?>{
          'id': 'appr_b1',
          'kind': 'pay',
          'summary': 'Pay vendor invoice',
          'detail': <String, Object?>{'bot_id': 'bot_nova'},
          'status': 'open',
        },
      ];

      final adapter = _FakeHttpAdapter((RequestOptions options) {
        if (options.method == 'GET' && options.path == '/api/v1/bots') {
          return _jsonResponse(<String, Object?>{
            'items': <Map<String, Object?>>[
              <String, Object?>{'id': 'bot_atlas', 'name': 'Atlas'},
              <String, Object?>{'id': 'bot_nova', 'name': 'Nova'},
            ],
          });
        }
        if (options.method == 'GET' && options.path == '/api/v1/approvals') {
          return _jsonResponse(<String, Object?>{'items': approvals});
        }
        if (options.method == 'POST' &&
            options.path == '/api/v1/approvals/appr_b1/answer') {
          return _jsonResponse(
            <String, Object?>{
              'id': 'appr_b1',
              'kind': 'pay',
              'summary': 'Pay vendor invoice',
              'status': 'open',
              'detail': <String, Object?>{
                'bot_id': 'bot_nova',
                'queued_command_cseq': 99,
              },
            },
            statusCode: 202,
            extraHeaders: <String, List<String>>{
              'X-Hugo-Command-CSeq': <String>['99'],
            },
          );
        }
        if (options.method == 'POST' && options.path.endsWith('/answer')) {
          final id = options.path.split('/')[4];
          final body = jsonDecode(options.data as String) as Map<String, dynamic>;
          final base = approvals.firstWhere((e) => e['id'] == id);
          return _jsonResponse(<String, Object?>{
            ...base,
            'status': 'answered',
            'answer': body['answer'],
            'answered_by': 'owner@acme.test',
          });
        }
        return _jsonResponse(<String, Object?>{'items': <Object>[]});
      });

      final overrides = [
        hugoCacheDbProvider.overrideWithValue(db),
        hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
        hugoShellLoggerProvider.overrideWithValue(logger),
        shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
        allEventsProvider.overrideWith((_) => eventController.stream),
      ];

      await tester.pumpWidget(_wrapInbox(overrides));
      await tester.pumpAndSettle();

      // 1. Filter by bot Nova using inbox-filter-bot.
      await tester.tap(find.byKey(const Key('inbox-filter-bot')));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Nova').last);
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('inbox-row')), findsOneWidget);

      // 2. Tap inbox-row -> open inline card & answer with 202 queued response.
      await tester.tap(find.byKey(const Key('inbox-row')).first);
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('inbox-detail-card')), findsOneWidget);
      await tester.tap(find.byKey(const Key('approval-allow-once')));
      await tester.pumpAndSettle();

      // Verify POST /api/v1/approvals/appr_b1/answer, Idempotency-Key, UI notice,
      // Drift persistence, survival across fresh ProviderScope, and eviction (#17).
      final queuedReq = adapter.requests.firstWhere(
        (r) =>
            r.method == 'POST' && r.path == '/api/v1/approvals/appr_b1/answer',
      );
      expect((jsonDecode(queuedReq.data as String) as Map)['answer'], 'allow_once');
      final queuedIdemKey = queuedReq.headers['Idempotency-Key']?.toString() ?? '';
      expect(queuedIdemKey, isNotEmpty);
      expect(
        find.descendant(
          of: find.byKey(const Key('inbox-bulk-result')),
          matching: find.textContaining('Answer queued'),
        ),
        findsOneWidget,
      );
      expect(find.textContaining('Queued'), findsWidgets);

      final persistedMeta = await tester.runAsync(
        () => db.getSyncMeta(
          accountId: '',
          scopeKey: 'approvals:queued_answers',
        ),
      );
      expect(persistedMeta?.nextCursor, isNotNull);
      final persistedMap =
          jsonDecode(persistedMeta!.nextCursor!) as Map<String, dynamic>;
      expect(persistedMap.containsKey('appr_b1'), isTrue);
      final persistedEntry = persistedMap['appr_b1'] as Map<String, dynamic>;
      expect(persistedEntry['answer'], 'allow_once');
      expect(persistedEntry['idempotency_key'], queuedIdemKey);

      // Fresh ProviderScope sharing the same Drift cache DB retains queued state.
      await tester.pumpWidget(_wrapInbox(overrides));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('inbox-filter-bot')));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Nova').last);
      await tester.pumpAndSettle();
      expect(find.textContaining('Queued'), findsWidgets);

      // ApprovalAnsweredEvent for appr_b1 evicts the queued entry from Drift.
      eventController.add(
        ApprovalAnsweredEvent(
          accountId: 'acct_acme',
          deviceId: 'dev_host',
          seq: 1,
          fence: 1,
          at: DateTime.utc(2026, 12, 12, 11, 59),
          botId: 'bot_nova',
          data: const ApprovalAnsweredData(
            id: 'appr_b1',
            kind: 'pay',
            summary: 'Pay vendor invoice',
            answer: 'allow_once',
            answeredBy: 'owner@acme.test',
          ),
        ),
      );
      await tester.pumpAndSettle();
      final evictedMeta = await tester.runAsync(
        () => db.getSyncMeta(
          accountId: '',
          scopeKey: 'approvals:queued_answers',
        ),
      );
      final evictedMap = evictedMeta?.nextCursor != null
          ? jsonDecode(evictedMeta!.nextCursor!) as Map<String, dynamic>
          : <String, dynamic>{};
      expect(evictedMap.containsKey('appr_b1'), isFalse);

      // 3. Switch filter to Atlas and tap inbox-bulk-allow.
      await tester.tap(find.byKey(const Key('inbox-filter-bot')));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Atlas').last);
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('inbox-row')), findsNWidgets(2));

      await tester.tap(find.byKey(const Key('inbox-bulk-allow')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('inbox-bulk-result')), findsOneWidget);

      // 4. Live ApprovalRequestedEvent & ApprovalAnsweredEvent sync (scoped #18).
      eventController.add(
        ApprovalRequestedEvent(
          accountId: 'acct_acme',
          deviceId: 'dev_host',
          seq: 2,
          fence: 1,
          at: DateTime.utc(2026, 12, 12, 12, 0),
          botId: 'bot_atlas',
          data: const ApprovalRequestedData(
            id: 'appr_live_1',
            kind: 'share',
            summary: 'Share quarterly report',
          ),
        ),
      );
      await tester.pumpAndSettle();
      final liveRow = find.ancestor(
        of: find.text('Share quarterly report'),
        matching: find.byKey(const Key('inbox-row')),
      );
      expect(liveRow, findsOneWidget);
      expect(
        find.descendant(of: liveRow, matching: find.text('Pending · share')),
        findsOneWidget,
      );

      eventController.add(
        ApprovalAnsweredEvent(
          accountId: 'acct_acme',
          deviceId: 'dev_host',
          seq: 3,
          fence: 1,
          at: DateTime.utc(2026, 12, 12, 12, 1),
          botId: 'bot_atlas',
          data: const ApprovalAnsweredData(
            id: 'appr_live_1',
            kind: 'share',
            summary: 'Share quarterly report',
            answer: 'allow_once',
            answeredBy: 'owner@acme.test',
          ),
        ),
      );
      await tester.pumpAndSettle();
      expect(
        find.descendant(of: liveRow, matching: find.text('Allowed once')),
        findsOneWidget,
      );
      expect(
        find.descendant(of: liveRow, matching: find.text('Pending · share')),
        findsNothing,
      );
    },
  );

  testWidgets(
    'FL-APPROVALS-INBOX renders Expired/Cancelled labels, disables terminal actions, and classifies 409 codes strictly',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(1200, 900));
      addTearDown(() => tester.binding.setSurfaceSize(null));

      final db = HugoCacheDb.inMemory();
      addTearDown(db.close);
      final approvals = <Map<String, Object?>>[
        <String, Object?>{
          'id': 'appr_exp',
          'kind': 'send',
          'summary': 'Expired report',
          'detail': <String, Object?>{'bot_id': 'bot_atlas'},
          'status': 'expired',
        },
        <String, Object?>{
          'id': 'appr_can',
          'kind': 'send',
          'summary': 'Cancelled report',
          'detail': <String, Object?>{'bot_id': 'bot_atlas'},
          'status': 'cancelled',
        },
        <String, Object?>{
          'id': 'appr_reuse',
          'kind': 'send',
          'summary': 'Open report reuse',
          'detail': <String, Object?>{'bot_id': 'bot_atlas'},
          'status': 'open',
        },
        <String, Object?>{
          'id': 'appr_unk',
          'kind': 'send',
          'summary': 'Open report unknown 409',
          'detail': <String, Object?>{'bot_id': 'bot_atlas'},
          'status': 'open',
        },
      ];

      final adapter = _FakeHttpAdapter((RequestOptions options) {
        if (options.path == '/api/v1/bots') {
          return _jsonResponse(<String, Object?>{
            'items': <Map<String, Object?>>[
              <String, Object?>{'id': 'bot_atlas', 'name': 'Atlas'},
            ],
          });
        }
        if (options.path == '/api/v1/approvals') {
          return _jsonResponse(<String, Object?>{'items': approvals});
        }
        if (options.path == '/api/v1/approvals/appr_reuse/answer') {
          throw DioException(
            requestOptions: options,
            response: Response<Object?>(
              requestOptions: options,
              statusCode: 409,
              data: <String, Object?>{
                'code': 'idempotency_key_reuse',
                'detail': 'Request with same key is in flight',
                'status': 409,
              },
            ),
            type: DioExceptionType.badResponse,
          );
        }
        if (options.path == '/api/v1/approvals/appr_unk/answer') {
          throw DioException(
            requestOptions: options,
            response: Response<Object?>(
              requestOptions: options,
              statusCode: 409,
              data: <String, Object?>{
                'code': 'policy_revision_mismatch',
                'detail': 'Policy changed concurrently',
                'status': 409,
              },
            ),
            type: DioExceptionType.badResponse,
          );
        }
        return _jsonResponse(<String, Object?>{'items': <Object>[]});
      });

      await tester.pumpWidget(
        _wrapInbox([
          hugoCacheDbProvider.overrideWithValue(db),
          hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
          allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
        ]),
      );
      await tester.pumpAndSettle();

      final expRow = find.ancestor(
        of: find.text('Expired report'),
        matching: find.byKey(const Key('inbox-row')),
      );
      final canRow = find.ancestor(
        of: find.text('Cancelled report'),
        matching: find.byKey(const Key('inbox-row')),
      );
      expect(find.descendant(of: expRow, matching: find.text('Expired')), findsOneWidget);
      expect(find.descendant(of: canRow, matching: find.text('Cancelled')), findsOneWidget);

      // Opening expired row shows terminal banner and disables answer buttons.
      await tester.tap(expRow);
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('inbox-terminal-banner')), findsOneWidget);
      final allowOnceBtn = tester.widget<HugoButton>(
        find.byKey(const Key('approval-allow-once')),
      );
      expect(allowOnceBtn.onPressed, isNull);

      // Bulk allow: idempotency_key_reuse does not mutate status; unknown 409
      // surfaces actionError and does NOT silently mark item expired (#11).
      await tester.tap(find.byKey(const Key('inbox-bulk-allow')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('inbox-action-error')), findsOneWidget);
      expect(find.textContaining('Policy changed concurrently'), findsOneWidget);
      final reuseRow = find.ancestor(
        of: find.text('Open report reuse'),
        matching: find.byKey(const Key('inbox-row')),
      );
      final unkRow = find.ancestor(
        of: find.text('Open report unknown 409'),
        matching: find.byKey(const Key('inbox-row')),
      );
      expect(find.descendant(of: reuseRow, matching: find.text('Expired')), findsNothing);
      expect(find.descendant(of: unkRow, matching: find.text('Expired')), findsNothing);
    },
  );

  test(
    'FL-APPROVALS-INBOX preserves queued state across 202 CSeq cache-first reload, still-open refresh, and mid-flight refresh (R3 #1, #3; R4 #7)',
    () async {
      final db = HugoCacheDb.inMemory();
      addTearDown(db.close);

      final postGate = Completer<void>();
      final refreshGetGate = Completer<void>();
      final postStarted = Completer<void>();
      final midFlightGetBlocked = Completer<void>();
      var getCount = 0;
      var botsGetCount = 0;
      final adapter = _FakeHttpAdapter((RequestOptions options) async {
        if (options.path == '/api/v1/bots') {
          botsGetCount += 1;
          return _jsonResponse(<String, Object?>{
            'items': <Map<String, Object?>>[
              <String, Object?>{'id': 'bot_atlas', 'name': 'Atlas r$botsGetCount'},
            ],
          });
        }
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
                'id': 'appr_inbox_r3',
                'kind': 'send',
                'summary': 'Queued inbox action',
                'detail': <String, Object?>{'bot_id': 'bot_atlas'},
                'status': 'open',
              },
            ],
          });
        }
        if (options.method == 'POST' &&
            options.path == '/api/v1/approvals/appr_inbox_r3/answer') {
          if (!postStarted.isCompleted) {
            postStarted.complete();
          }
          await postGate.future;
          return _jsonResponse(
            <String, Object?>{
              'id': 'appr_inbox_r3',
              'kind': 'send',
              'summary': 'Queued inbox action',
              'detail': <String, Object?>{'bot_id': 'bot_atlas'},
              'status': 'open',
              'answer': null,
            },
            statusCode: 202,
            extraHeaders: <String, List<String>>{
              'x-hugo-command-cseq': <String>['99'],
            },
          );
        }
        return _jsonResponse(<String, Object?>{'items': <Object>[]});
      });

      final container = ProviderContainer(
        overrides: [
          hugoCacheDbProvider.overrideWithValue(db),
          hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
          allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
        ],
      );
      addTearDown(container.dispose);
      final sub = container.listen(approvalsInboxControllerProvider, (_, _) {});
      addTearDown(sub.close);

      final ctrl = container.read(approvalsInboxControllerProvider.notifier);
      await _waitUntil(() {
        final st = container.read(approvalsInboxControllerProvider);
        return st.lastSyncedAt != null &&
            st.approvals.any((a) => a.id == 'appr_inbox_r3') &&
            st.botNames['bot_atlas'] == 'Atlas r1';
      });

      // Start 202 submission, then refresh on same account while GET stays in flight (#3, R4 #7).
      final submitFuture = ctrl.answerApproval('appr_inbox_r3', HugoApprovalAnswer.allowOnce);
      await postStarted.future.timeout(const Duration(seconds: 5));
      expect(postStarted.isCompleted, isTrue);

      ctrl.refresh();
      await midFlightGetBlocked.future.timeout(const Duration(seconds: 5));
      expect(midFlightGetBlocked.isCompleted, isTrue);

      postGate.complete();
      await submitFuture;
      await _waitUntil(
        () => container
            .read(approvalsInboxControllerProvider)
            .queuedIds
            .contains('appr_inbox_r3'),
      );

      // Release the mid-flight GET returning still-open status BEFORE any follow-up refresh().
      final beforeMidFlightRelease = DateTime.now().toUtc();
      await Future<void>.delayed(const Duration(milliseconds: 2));
      refreshGetGate.complete();
      await _waitUntil(() {
        final st = container.read(approvalsInboxControllerProvider);
        final syncedAt = st.lastSyncedAt;
        return syncedAt != null &&
            syncedAt.isAfter(beforeMidFlightRelease) &&
            st.botNames['bot_atlas'] == 'Atlas r2';
      });
      final afterMidFlightGet = container.read(approvalsInboxControllerProvider);
      expect(afterMidFlightGet.queuedIds, contains('appr_inbox_r3'));
      expect(
        afterMidFlightGet.approvals.firstWhere((a) => a.id == 'appr_inbox_r3').answer,
        'allow_once',
      );

      // Subsequent cache-first + still-open network refresh preserves queued state (#1).
      final beforeFollowUpRefresh = DateTime.now().toUtc();
      await Future<void>.delayed(const Duration(milliseconds: 2));
      ctrl.refresh();
      await _waitUntil(() {
        final st = container.read(approvalsInboxControllerProvider);
        final syncedAt = st.lastSyncedAt;
        return getCount >= 3 &&
            botsGetCount >= 3 &&
            syncedAt != null &&
            syncedAt.isAfter(beforeFollowUpRefresh) &&
            st.botNames['bot_atlas'] == 'Atlas r3';
      });
      final afterRefresh = container.read(approvalsInboxControllerProvider);
      expect(afterRefresh.queuedIds, contains('appr_inbox_r3'));
      expect(
        afterRefresh.approvals.firstWhere((a) => a.id == 'appr_inbox_r3').answer,
        'allow_once',
      );
    },
  );

  test(
    'FL-APPROVALS-INBOX AC6 satisfies NFR-1 with zero vendor telemetry, role checks, hand-written DTOs, or cross-feature imports',
    () {
      final dir = Directory('lib/features/approvals_inbox');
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
        r'''import\s+['"](?:package:hugo_app/features/(?!approvals_inbox/)|\.\./(?!\.\./|approvals_inbox/))''',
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
