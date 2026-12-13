// Ticket: FL-TEACH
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
import 'package:hugo_app/features/teach/controller.dart';
import 'package:hugo_app/features/teach/screen.dart';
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
          <String, String>{'obj': 'bot', 'act': 'read'},
          <String, String>{'obj': 'teach', 'act': 'read'},
          <String, String>{'obj': 'teach', 'act': 'write'},
          <String, String>{'obj': 'skill', 'act': 'read'},
          <String, String>{'obj': 'skill', 'act': 'write'},
        ],
      },
    );

ShellPermissions _viewerPerms() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <Map<String, String>>[
          <String, String>{'obj': 'bot', 'act': 'read'},
          <String, String>{'obj': 'teach', 'act': 'read'},
          <String, String>{'obj': 'skill', 'act': 'read'},
        ],
      },
    );

Widget _wrapTeach(List<dynamic> overrides, {String botId = 'bot_atlas'}) {
  return ProviderScope(
    key: UniqueKey(),
    overrides: overrides.cast(),
    child: MaterialApp(
      theme: HugoTheme.build(mode: HugoThemeMode.dark),
      home: Scaffold(
        body: TeachScreen(
          botId: botId,
          animateSkeleton: false,
        ),
      ),
    ),
  );
}

void main() {
  testWidgets(
    'FL-TEACH AC1 starts recording with timer, scrubs protected input, stops into draft card, saves skill, and starts test run',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(1280, 960));
      addTearDown(() => tester.binding.setSurfaceSize(null));

      final logger = MemoryHugoShellLogger();
      Map<String, dynamic>? capturedStopPayload;

      final adapter = _FakeHttpAdapter((RequestOptions options) {
        if (options.method == 'GET' && options.path == '/api/v1/bots/bot_atlas') {
          return _jsonResponse(<String, Object?>{
            'id': 'bot_atlas',
            'name': 'Atlas',
          });
        }
        if (options.method == 'POST' &&
            options.path == '/api/v1/bots/bot_atlas/teach/sessions') {
          return _jsonResponse(<String, Object?>{
            'id': 'teach_01',
            'bot_id': 'bot_atlas',
            'goal': 'Export monthly invoices',
            'status': 'recording',
            'max_duration_seconds': 600,
          });
        }
        if (options.method == 'POST' &&
            options.path == '/api/v1/teach/sessions/teach_01/stop') {
          capturedStopPayload =
              jsonDecode(options.data as String) as Map<String, dynamic>;
          return _jsonResponse(<String, Object?>{
            'id': 'teach_01',
            'bot_id': 'bot_atlas',
            'goal': 'Export monthly invoices',
            'status': 'drafted',
            'draft': <String, Object?>{
              'name': 'export-monthly-invoices',
              'description': 'Export invoices CSV from Acme billing portal',
              'skill_md':
                  '## Steps\n1. Open billing portal\n2. Click Export CSV\n',
              'replay_yaml': 'version: 1\nsteps: []\n',
              'steps_count': 2,
            },
          });
        }
        if (options.method == 'POST' &&
            options.path == '/api/v1/teach/sessions/teach_01/save') {
          return _jsonResponse(<String, Object?>{
            'id': 'teach_01',
            'bot_id': 'bot_atlas',
            'skill_id': 'skill_01',
            'status': 'saved',
            'draft': <String, Object?>{
              'name': 'export-monthly-invoices',
              'description': 'Export invoices CSV from Acme billing portal',
              'skill_md':
                  '## Steps\n1. Open billing portal\n2. Click Export CSV\n',
              'steps_count': 2,
            },
          });
        }
        if (options.method == 'POST' &&
            options.path == '/api/v1/skills/skill_01/test') {
          return _jsonResponse(<String, Object?>{
            'id': 'skill_01',
            'bot_id': 'bot_atlas',
            'ok': true,
            'valid': true,
            'mode': 'fast',
            'output': 'Dry-run verified 2 steps under force-ask policy',
          });
        }
        return _jsonResponse(<String, Object?>{});
      });

      await tester.pumpWidget(
        _wrapTeach([
          hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
          hugoShellLoggerProvider.overrideWithValue(logger),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
          allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
          teachTimerEnabledProvider.overrideWithValue(false),
        ]),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('screen-teach')), findsOneWidget);

      // Start recording.
      await tester.enterText(
        find.descendant(
          of: find.byKey(const Key('teach-goal-input')),
          matching: find.byType(EditableText),
        ),
        'Export monthly invoices',
      );
      await tester.tap(find.byKey(const Key('teach-start')));
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('teach-recording-chrome')), findsOneWidget);
      expect(find.byKey(const Key('teach-timer')), findsOneWidget);
      expect(find.text('00:00 / 10:00'), findsOneWidget);

      // Record one normal non-secret step.
      await tester.enterText(
        find.descendant(
          of: find.byKey(const Key('teach-capture-input')),
          matching: find.byType(EditableText),
        ),
        'Click Export CSV',
      );
      await tester.tap(find.byKey(const Key('teach-capture-send')));
      await tester.pumpAndSettle();

      // Enable protected input -> secret password must NOT be recorded!
      await tester.tap(find.byKey(const Key('teach-protected-input')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('teach-protected-banner')), findsOneWidget);

      const secretPassword = 'MY_SUPER_SECRET_PASSWORD_999';
      await tester.enterText(
        find.descendant(
          of: find.byKey(const Key('teach-capture-input')),
          matching: find.byType(EditableText),
        ),
        secretPassword,
      );
      await tester.tap(find.byKey(const Key('teach-capture-send')));
      await tester.pumpAndSettle();

      // Stop recording -> compiles draft skill card without protected keystrokes.
      await tester.tap(find.byKey(const Key('teach-stop')));
      await tester.pumpAndSettle();

      expect(capturedStopPayload, isNotNull);
      final sentEvents = capturedStopPayload!['events'] as List<dynamic>;
      expect(sentEvents.length, 1);
      expect(jsonEncode(sentEvents), isNot(contains(secretPassword)));
      expect(find.byKey(const Key('draft-skill-card')), findsOneWidget);

      // Save draft skill.
      await tester.tap(find.byKey(const Key('draft-save')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('teach-saved-banner')), findsOneWidget);

      // Test saved skill -> starts force-ask test run.
      await tester.tap(find.byKey(const Key('draft-test')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('teach-test-run-banner')), findsOneWidget);
      expect(
        find.textContaining('Dry-run verified 2 steps under force-ask policy'),
        findsOneWidget,
      );

      // Confirm secret never appeared in logs.
      for (final record in logger.records) {
        expect(record.toJson().toString(), isNot(contains(secretPassword)));
      }
    },
  );

  testWidgets(
    'FL-TEACH AC2 handles empty (404), error+retry, offline, and viewer permission gating',
    (WidgetTester tester) async {
      // 404 bot -> empty state.
      final notFoundAdapter = _FakeHttpAdapter((RequestOptions options) {
        throw DioException(
          requestOptions: options,
          response: Response<Object?>(
            requestOptions: options,
            statusCode: 404,
            data: <String, Object?>{'title': 'Not found', 'status': 404},
          ),
          type: DioExceptionType.badResponse,
        );
      });
      await tester.pumpWidget(
        _wrapTeach([
          hugoApiProvider.overrideWithValue(_buildFakeApi(notFoundAdapter)),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
          allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
        ]),
      );
      expect(find.byKey(const Key('screen-state-loading')), findsOneWidget);
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-empty')), findsOneWidget);

      // Error -> retry -> ready with viewer permissions (teach-start hidden).
      var shouldFail = true;
      final retryAdapter = _FakeHttpAdapter((RequestOptions options) {
        if (shouldFail) {
          shouldFail = false;
          throw DioException(
            requestOptions: options,
            response: Response<Object?>(
              requestOptions: options,
              statusCode: 500,
              data: <String, Object?>{'title': 'Server error', 'status': 500},
            ),
            type: DioExceptionType.badResponse,
          );
        }
        return _jsonResponse(<String, Object?>{'id': 'bot_atlas', 'name': 'Atlas'});
      });

      await tester.pumpWidget(
        _wrapTeach([
          hugoApiProvider.overrideWithValue(_buildFakeApi(retryAdapter)),
          shellPermissionsProvider.overrideWith((_) async => _viewerPerms()),
          allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
        ]),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-error')), findsOneWidget);

      await tester.tap(find.byKey(const Key('screen-error-retry')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);
      expect(find.byKey(const Key('teach-read-only-pill')), findsOneWidget);
      expect(find.byKey(const Key('teach-start')), findsNothing);

      // Offline state.
      final offlineAdapter = _FakeHttpAdapter((RequestOptions options) {
        throw DioException(
          requestOptions: options,
          type: DioExceptionType.connectionError,
          error: const SocketException('offline'),
        );
      });
      await tester.pumpWidget(
        _wrapTeach([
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
    'FL-TEACH AC3 satisfies NFR-1 with zero vendor telemetry, role checks, hand-written DTOs, or cross-feature imports',
    () {
      final dir = Directory('lib/features/teach');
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
        r'''import\s+['"](?:package:hugo_app/features/(?!teach/)|\.\./(?!\.\./|teach/))''',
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
