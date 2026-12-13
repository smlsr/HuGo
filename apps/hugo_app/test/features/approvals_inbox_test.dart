// Ticket: FL-APPROVALS-INBOX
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
import 'package:hugo_app/features/approvals_inbox/screen.dart';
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
  testWidgets(
    'FL-APPROVALS-INBOX AC1 filters by bot, opens approval card on row tap, and bulk-allows identical approvals',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(1200, 900));
      addTearDown(() => tester.binding.setSurfaceSize(null));

      final logger = MemoryHugoShellLogger();
      final approvals = <Map<String, Object?>>[
        <String, Object?>{
          'id': 'appr_a1',
          'kind': 'send',
          'summary': 'Send customer recap #1',
          'detail': <String, Object?>{'bot_id': 'bot_atlas'},
          'status': 'pending',
        },
        <String, Object?>{
          'id': 'appr_a2',
          'kind': 'send',
          'summary': 'Send customer recap #2',
          'detail': <String, Object?>{'bot_id': 'bot_atlas'},
          'status': 'pending',
        },
        <String, Object?>{
          'id': 'appr_b1',
          'kind': 'pay',
          'summary': 'Pay vendor invoice',
          'detail': <String, Object?>{'bot_id': 'bot_nova'},
          'status': 'pending',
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
          hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
          hugoShellLoggerProvider.overrideWithValue(logger),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
          allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
        ]),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('screen-approvals-inbox')), findsOneWidget);
      expect(find.byKey(const Key('inbox-row')), findsNWidgets(3));

      // Filter by bot Nova using inbox-filter-bot.
      await tester.tap(find.byKey(const Key('inbox-filter-bot')));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Nova').last);
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('inbox-row')), findsOneWidget);
      expect(find.text('Pay vendor invoice'), findsOneWidget);

      // Tap inbox-row -> opens inline approval card.
      await tester.tap(find.byKey(const Key('inbox-row')).first);
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('inbox-detail-card')), findsOneWidget);
      expect(find.byKey(const Key('approval-card')), findsOneWidget);

      // Switch filter back to Atlas and tap inbox-bulk-allow.
      await tester.tap(find.byKey(const Key('inbox-filter-bot')));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Atlas').last);
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('inbox-row')), findsNWidgets(2));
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
        ]),
      );
      expect(find.byKey(const Key('inbox-bulk-result')), findsOneWidget);
    },
  );

  testWidgets(
    'FL-APPROVALS-INBOX AC2 updates live on ApprovalRequestedEvent and ApprovalAnsweredEvent',
    (WidgetTester tester) async {
      final eventController = StreamController<HugoEvent>.broadcast();
      addTearDown(eventController.close);

      final adapter = _FakeHttpAdapter((RequestOptions options) {
        return _jsonResponse(<String, Object?>{'items': <Object>[]});
      });

      await tester.pumpWidget(
        _wrapInbox([
          hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
          allEventsProvider.overrideWith((_) => eventController.stream),
        ]),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-empty')), findsOneWidget);

      eventController.add(
        ApprovalRequestedEvent(
          accountId: 'acct_acme',
          deviceId: 'dev_host',
          seq: 1,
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
      expect(find.byKey(const Key('inbox-row')), findsOneWidget);
      expect(find.text('Share quarterly report'), findsOneWidget);

      eventController.add(
        ApprovalAnsweredEvent(
          accountId: 'acct_acme',
          deviceId: 'dev_host',
          seq: 2,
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
      expect(find.text('Allowed once'), findsOneWidget);
    },
  );

  testWidgets(
    'FL-APPROVALS-INBOX AC3 handles 5 states, error retry, offline banner, and viewer permission hiding',
    (WidgetTester tester) async {
      // Loading -> Empty state.
      final emptyAdapter = _FakeHttpAdapter((_) => _jsonResponse({'items': []}));
      await tester.pumpWidget(
        _wrapInbox([
          hugoApiProvider.overrideWithValue(_buildFakeApi(emptyAdapter)),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
          allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
        ]),
      );
      expect(find.byKey(const Key('screen-state-loading')), findsOneWidget);
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-empty')), findsOneWidget);

      // Error -> retry -> ready with viewer perms.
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
              statusCode: 500,
              data: <String, Object?>{'title': 'Internal error', 'status': 500},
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
              'status': 'pending',
            },
          ],
        });
      });

      await tester.pumpWidget(
        _wrapInbox([
          hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
          shellPermissionsProvider.overrideWith((_) async => _viewerPerms()),
          allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
        ]),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-error')), findsOneWidget);

      await tester.tap(find.byKey(const Key('screen-error-retry')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);
      expect(find.byKey(const Key('inbox-read-only-pill')), findsOneWidget);
      expect(find.byKey(const Key('inbox-bulk-allow')), findsNothing);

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

  test(
    'FL-APPROVALS-INBOX AC4 satisfies NFR-1 with zero vendor telemetry, role checks, hand-written DTOs, or cross-feature imports',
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
