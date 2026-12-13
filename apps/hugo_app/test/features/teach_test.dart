// Ticket: FL-TEACH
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
  setUpAll(() {
    driftRuntimeOptions.dontWarnAboutMultipleDatabases = true;
  });

  testWidgets(
    'FL-TEACH AC1 activates teach-start and renders recording chrome and timer',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(1280, 960));
      addTearDown(() => tester.binding.setSurfaceSize(null));

      final db = HugoCacheDb.inMemory();
      addTearDown(db.close);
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
        return _jsonResponse(<String, Object?>{});
      });

      await tester.pumpWidget(
        _wrapTeach([
          hugoCacheDbProvider.overrideWithValue(db),
          hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
          allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
          teachTimerEnabledProvider.overrideWithValue(false),
        ]),
      );
      await tester.pumpAndSettle();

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
    },
  );

  testWidgets(
    'FL-TEACH AC2 activates teach-protected-input, clears capture input on toggle/stop, scrubs secrets, and enforces 500-event cap',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(1280, 960));
      addTearDown(() => tester.binding.setSurfaceSize(null));

      final db = HugoCacheDb.inMemory();
      addTearDown(db.close);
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
            'id': 'teach_sec',
            'bot_id': 'bot_atlas',
            'status': 'recording',
            'max_duration_seconds': 600,
          });
        }
        if (options.method == 'POST' &&
            options.path == '/api/v1/teach/sessions/teach_sec/stop') {
          capturedStopPayload =
              jsonDecode(options.data as String) as Map<String, dynamic>;
          return _jsonResponse(<String, Object?>{
            'id': 'teach_sec',
            'bot_id': 'bot_atlas',
            'status': 'drafted',
            'draft': <String, Object?>{
              'name': 'safe-skill',
              'skill_md': '## Steps\n1. Safe click\n',
              'steps_count': 1,
            },
          });
        }
        return _jsonResponse(<String, Object?>{});
      });

      await tester.pumpWidget(
        _wrapTeach([
          hugoCacheDbProvider.overrideWithValue(db),
          hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
          hugoShellLoggerProvider.overrideWithValue(logger),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
          allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
          teachTimerEnabledProvider.overrideWithValue(false),
        ]),
      );
      await tester.pumpAndSettle();

      await tester.tap(find.byKey(const Key('teach-start')));
      await tester.pumpAndSettle();

      // Normal step.
      await tester.enterText(
        find.descendant(
          of: find.byKey(const Key('teach-capture-input')),
          matching: find.byType(EditableText),
        ),
        'Click Export CSV',
      );
      await tester.tap(find.byKey(const Key('teach-capture-send')));
      await tester.pumpAndSettle();

      // Enable protected input -> type secret -> toggle protected OFF ->
      // capture input MUST be cleared on toggle so unsubmitted secret never leaks (#23)!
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

      // Type another secret WITHOUT sending, then toggle Protected Input OFF.
      const unsubmittedSecret = 'UNSUBMITTED_TOKEN_888';
      await tester.enterText(
        find.descendant(
          of: find.byKey(const Key('teach-capture-input')),
          matching: find.byType(EditableText),
        ),
        unsubmittedSecret,
      );
      await tester.tap(find.byKey(const Key('teach-protected-input')));
      await tester.pumpAndSettle();
      final editable = tester.widget<EditableText>(
        find.descendant(
          of: find.byKey(const Key('teach-capture-input')),
          matching: find.byType(EditableText),
        ),
      );
      expect(editable.controller.text, isEmpty);

      // Stop -> payload contains ONLY the 1 non-secret step.
      await tester.tap(find.byKey(const Key('teach-stop')));
      await tester.pumpAndSettle();

      expect(capturedStopPayload, isNotNull);
      final sentEvents = capturedStopPayload!['events'] as List<dynamic>;
      expect(sentEvents.length, 1);
      expect(jsonEncode(sentEvents), isNot(contains(secretPassword)));
      expect(jsonEncode(sentEvents), isNot(contains(unsubmittedSecret)));
      for (final record in logger.records) {
        final s = record.toJson().toString();
        expect(s, isNot(contains(secretPassword)));
        expect(s, isNot(contains(unsubmittedSecret)));
      }
    },
  );

  test(
    'FL-TEACH caps recordedEvents at kMaxTeachRecordedEvents (500) so stopTeachSession never hits 422',
    () async {
      final db = HugoCacheDb.inMemory();
      addTearDown(db.close);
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
            'id': 'teach_cap',
            'bot_id': 'bot_atlas',
            'status': 'recording',
            'max_duration_seconds': 600,
          });
        }
        return _jsonResponse(<String, Object?>{});
      });

      final container = ProviderContainer(
        overrides: [
          hugoCacheDbProvider.overrideWithValue(db),
          hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
          allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
          teachTimerEnabledProvider.overrideWithValue(false),
        ],
      );
      addTearDown(container.dispose);
      final sub = container.listen(teachControllerProvider('bot_atlas'), (_, _) {});
      addTearDown(sub.close);
      final ctrl = container.read(teachControllerProvider('bot_atlas').notifier);
      await Future<void>.delayed(Duration.zero);
      await ctrl.startRecording();
      for (var i = 0; i < kMaxTeachRecordedEvents + 25; i++) {
        ctrl.recordInteraction(kind: 'click', label: 'step $i');
      }
      expect(
        container.read(teachControllerProvider('bot_atlas')).recordedEvents.length,
        kMaxTeachRecordedEvents,
      );
    },
  );

  testWidgets(
    'FL-TEACH AC3 handles 403 error+retry, offline state, and 404 empty state',
    (WidgetTester tester) async {
      final db = HugoCacheDb.inMemory();
      addTearDown(db.close);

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
          hugoCacheDbProvider.overrideWithValue(db),
          hugoApiProvider.overrideWithValue(_buildFakeApi(notFoundAdapter)),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
          allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
        ]),
      );
      expect(find.byKey(const Key('screen-state-loading')), findsOneWidget);
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-empty')), findsOneWidget);

      // 403 Error -> retry -> ready.
      var shouldFail = true;
      final retryAdapter = _FakeHttpAdapter((RequestOptions options) {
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
        return _jsonResponse(<String, Object?>{'id': 'bot_atlas', 'name': 'Atlas'});
      });

      await tester.pumpWidget(
        _wrapTeach([
          hugoCacheDbProvider.overrideWithValue(db),
          hugoApiProvider.overrideWithValue(_buildFakeApi(retryAdapter)),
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
        _wrapTeach([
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
    'FL-TEACH AC4 hides teach-start and shows read-only pill for viewer@acme.test',
    (WidgetTester tester) async {
      final db = HugoCacheDb.inMemory();
      addTearDown(db.close);
      final adapter = _FakeHttpAdapter((RequestOptions options) {
        return _jsonResponse(<String, Object?>{'id': 'bot_atlas', 'name': 'Atlas'});
      });

      await tester.pumpWidget(
        _wrapTeach([
          hugoCacheDbProvider.overrideWithValue(db),
          hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
          shellPermissionsProvider.overrideWith((_) async => _viewerPerms()),
          allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
        ]),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);
      expect(find.byKey(const Key('teach-read-only-pill')), findsOneWidget);
      expect(find.byKey(const Key('teach-start')), findsNothing);
    },
  );

  testWidgets(
    'FL-TEACH AC5 Verify exercises teach-start, teach-protected-input, teach-stop, draft-save (failure + 202 queued + success), and draft-test (mode: validate)',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(1280, 1000));
      addTearDown(() => tester.binding.setSurfaceSize(null));

      final db = HugoCacheDb.inMemory();
      addTearDown(db.close);
      var saveAttempt = 0;
      Map<String, dynamic>? capturedTestPayload;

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
          saveAttempt += 1;
          if (saveAttempt == 1) {
            throw DioException(
              requestOptions: options,
              response: Response<Object?>(
                requestOptions: options,
                statusCode: 500,
                data: <String, Object?>{'title': 'Save failed', 'status': 500},
              ),
              type: DioExceptionType.badResponse,
            );
          }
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
          capturedTestPayload =
              jsonDecode(options.data as String) as Map<String, dynamic>;
          return _jsonResponse(<String, Object?>{
            'id': 'skill_01',
            'bot_id': 'bot_atlas',
            'ok': true,
            'valid': true,
            'mode': 'validate',
            'output': 'Validation passed for 2 steps',
          });
        }
        return _jsonResponse(<String, Object?>{});
      });

      await tester.pumpWidget(
        _wrapTeach([
          hugoCacheDbProvider.overrideWithValue(db),
          hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
          allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
          teachTimerEnabledProvider.overrideWithValue(false),
        ]),
      );
      await tester.pumpAndSettle();

      // 1. teach-start
      await tester.tap(find.byKey(const Key('teach-start')));
      await tester.pumpAndSettle();

      // 2. teach-protected-input
      await tester.tap(find.byKey(const Key('teach-protected-input')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('teach-protected-banner')), findsOneWidget);

      // 3. teach-stop -> draft card appears with draft-test DISABLED until skill_id exists (#5)!
      await tester.tap(find.byKey(const Key('teach-stop')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('draft-skill-card')), findsOneWidget);
      final testBtnBeforeSave = tester.widget<HugoButton>(
        find.byKey(const Key('draft-test')),
      );
      expect(testBtnBeforeSave.onPressed, isNull);

      // 4a. Failed draft-save MUST NOT falsely latch Saved state (#22)!
      await tester.tap(find.byKey(const Key('draft-save')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('teach-action-error')), findsOneWidget);
      expect(find.byKey(const Key('teach-saved-banner')), findsNothing);

      // 4b. Retry draft-save succeeds and returns skill_id -> enables draft-test!
      await tester.tap(find.byKey(const Key('draft-save')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('teach-saved-banner')), findsOneWidget);
      expect(find.textContaining('Skill saved to Atlas'), findsOneWidget);

      // 5. draft-test invokes /api/v1/skills/skill_01/test with mode: 'validate' (#5)!
      await tester.tap(find.byKey(const Key('draft-test')));
      await tester.pumpAndSettle();
      expect(capturedTestPayload?['mode'], 'validate');
      expect(find.byKey(const Key('teach-test-run-banner')), findsOneWidget);
      expect(
        find.textContaining('Validation passed for 2 steps'),
        findsOneWidget,
      );
    },
  );

  testWidgets(
    'FL-TEACH offline-202 shows queued-for-sync banner and keeps draft-test disabled until skill_id arrives',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(1280, 1000));
      addTearDown(() => tester.binding.setSurfaceSize(null));

      final db = HugoCacheDb.inMemory();
      addTearDown(db.close);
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
            'id': 'teach_q',
            'bot_id': 'bot_atlas',
            'status': 'recording',
            'max_duration_seconds': 600,
          });
        }
        if (options.method == 'POST' &&
            options.path == '/api/v1/teach/sessions/teach_q/stop') {
          return _jsonResponse(<String, Object?>{
            'id': 'teach_q',
            'bot_id': 'bot_atlas',
            'status': 'drafted',
            'draft': <String, Object?>{
              'name': 'queued-skill',
              'skill_md': '## Steps\n1. Open page\n',
              'steps_count': 1,
            },
          });
        }
        if (options.method == 'POST' &&
            options.path == '/api/v1/teach/sessions/teach_q/save') {
          return _jsonResponse(
            <String, Object?>{
              'id': 'teach_q',
              'bot_id': 'bot_atlas',
              'status': 'drafted',
              'draft': <String, Object?>{
                'name': 'queued-skill',
                'skill_md': '## Steps\n1. Open page\n',
                'steps_count': 1,
              },
            },
            statusCode: 202,
            extraHeaders: <String, List<String>>{
              'X-Hugo-Command-CSeq': <String>['12'],
            },
          );
        }
        return _jsonResponse(<String, Object?>{});
      });

      await tester.pumpWidget(
        _wrapTeach([
          hugoCacheDbProvider.overrideWithValue(db),
          hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
          allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
          teachTimerEnabledProvider.overrideWithValue(false),
        ]),
      );
      await tester.pumpAndSettle();

      await tester.tap(find.byKey(const Key('teach-start')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('teach-stop')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('draft-save')));
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('teach-saved-banner')), findsOneWidget);
      expect(find.textContaining('queued for sync'), findsOneWidget);
      final testBtn = tester.widget<HugoButton>(
        find.byKey(const Key('draft-test')),
      );
      expect(testBtn.onPressed, isNull);
    },
  );

  test(
    'FL-TEACH reconciles 409 stop via getTeachDraft, ignores foreign session events, and enforces monotonic phases (#7, #14)',
    () async {
      final db = HugoCacheDb.inMemory();
      addTearDown(db.close);
      var stopCalls = 0;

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
            'id': 'teach_rec',
            'bot_id': 'bot_atlas',
            'status': 'recording',
            'max_duration_seconds': 600,
          });
        }
        if (options.method == 'POST' &&
            options.path == '/api/v1/teach/sessions/teach_rec/stop') {
          stopCalls += 1;
          if (stopCalls == 1) {
            throw DioException(
              requestOptions: options,
              response: Response<Object?>(
                requestOptions: options,
                statusCode: 500,
                data: <String, Object?>{'title': 'Temporary error', 'status': 500},
              ),
              type: DioExceptionType.badResponse,
            );
          }
          throw DioException(
            requestOptions: options,
            response: Response<Object?>(
              requestOptions: options,
              statusCode: 409,
              data: <String, Object?>{
                'code': 'teach_session_already_stopped',
                'title': 'Already stopped',
                'status': 409,
              },
            ),
            type: DioExceptionType.badResponse,
          );
        }
        if (options.method == 'GET' &&
            options.path == '/api/v1/teach/sessions/teach_rec/draft') {
          return _jsonResponse(<String, Object?>{
            'id': 'teach_rec',
            'bot_id': 'bot_atlas',
            'status': 'drafted',
            'draft': <String, Object?>{
              'name': 'reconciled-skill',
              'skill_md': '## Steps\n1. Reconciled\n',
              'steps_count': 1,
            },
          });
        }
        return _jsonResponse(<String, Object?>{});
      });

      final container = ProviderContainer(
        overrides: [
          hugoCacheDbProvider.overrideWithValue(db),
          hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
          allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
          teachTimerEnabledProvider.overrideWithValue(false),
        ],
      );
      addTearDown(container.dispose);
      final sub = container.listen(teachControllerProvider('bot_atlas'), (_, _) {});
      addTearDown(sub.close);
      final ctrl = container.read(teachControllerProvider('bot_atlas').notifier);
      await Future<void>.delayed(Duration.zero);

      await ctrl.startRecording(goal: 'Reconcile test');
      expect(container.read(teachControllerProvider('bot_atlas')).phase, TeachPhase.recording);

      // Foreign session stop event is ignored (#14).
      ctrl.applyEvent(
        TeachStoppedEvent(
          accountId: 'acct_acme',
          deviceId: 'dev_host',
          seq: 1,
          fence: 1,
          at: DateTime.utc(2026, 12, 12, 12, 0),
          botId: 'bot_atlas',
          data: const TeachStoppedData(
            sessionId: 'teach_other',
            status: 'expired',
          ),
        ),
      );
      expect(container.read(teachControllerProvider('bot_atlas')).phase, TeachPhase.recording);

      // First stop fails with retryable 500 -> reverts to recording.
      await ctrl.stopRecording();
      expect(container.read(teachControllerProvider('bot_atlas')).phase, TeachPhase.recording);

      // Second stop hits 409 -> reuses identical Idempotency-Key and reconciles via getTeachDraft -> drafted!
      await ctrl.stopRecording();
      final stopReqs = adapter.requests
          .where((r) => r.path == '/api/v1/teach/sessions/teach_rec/stop')
          .toList();
      expect(stopReqs.length, 2);
      expect(
        stopReqs[0].headers['Idempotency-Key'],
        stopReqs[1].headers['Idempotency-Key'],
      );
      expect(container.read(teachControllerProvider('bot_atlas')).phase, TeachPhase.drafted);

      // Late TeachStoppedEvent for the SAME session never regresses drafted -> compiling!
      ctrl.applyEvent(
        TeachStoppedEvent(
          accountId: 'acct_acme',
          deviceId: 'dev_host',
          seq: 2,
          fence: 1,
          at: DateTime.utc(2026, 12, 12, 12, 1),
          botId: 'bot_atlas',
          data: const TeachStoppedData(
            sessionId: 'teach_rec',
            status: 'stopped',
          ),
        ),
      );
      expect(container.read(teachControllerProvider('bot_atlas')).phase, TeachPhase.drafted);
    },
  );

  test(
    'FL-TEACH fetches draft on drafted/null-draft stop, trusts server recording on 409 reconcile, and keys stop Idempotency-Key by reason (R3 #4, #5, #6)',
    () async {
      final db = HugoCacheDb.inMemory();
      addTearDown(db.close);

      var stopCall = 0;
      var draftFetchCalls = 0;
      final adapter = _FakeHttpAdapter((RequestOptions options) {
        if (options.path == '/api/v1/bots/bot_atlas') {
          return _jsonResponse(<String, Object?>{
            'id': 'bot_atlas',
            'name': 'Atlas',
            'online': true,
          });
        }
        if (options.method == 'POST' &&
            options.path == '/api/v1/bots/bot_atlas/teach/sessions') {
          return _jsonResponse(<String, Object?>{
            'id': 'teach_r3',
            'bot_id': 'bot_atlas',
            'status': 'recording',
            'max_duration_seconds': 600,
          });
        }
        if (options.method == 'POST' &&
            options.path == '/api/v1/teach/sessions/teach_r3/stop') {
          stopCall += 1;
          if (stopCall == 1) {
            // 409 while server still reports status: recording (#5).
            throw DioException(
              requestOptions: options,
              response: Response<Object?>(
                requestOptions: options,
                statusCode: 409,
                data: <String, Object?>{
                  'type': 'about:blank',
                  'title': 'Conflict',
                  'status': 409,
                  'code': 'teach_stop_retry',
                  'detail': 'Still recording',
                },
              ),
              type: DioExceptionType.badResponse,
            );
          }
          // Second stop with different reason returns status: drafted with draft: null (#4).
          return _jsonResponse(<String, Object?>{
            'id': 'teach_r3',
            'bot_id': 'bot_atlas',
            'status': 'drafted',
            'draft': null,
          });
        }
        if (options.method == 'GET' &&
            options.path == '/api/v1/teach/sessions/teach_r3/draft') {
          draftFetchCalls += 1;
          if (draftFetchCalls == 1) {
            // First draft reconcile after 409 reports still recording (#5).
            return _jsonResponse(<String, Object?>{
              'id': 'teach_r3',
              'bot_id': 'bot_atlas',
              'status': 'recording',
              'draft': null,
            });
          }
          // Second draft fetch returns the compiled draft (#4).
          return _jsonResponse(<String, Object?>{
            'id': 'teach_r3',
            'bot_id': 'bot_atlas',
            'status': 'drafted',
            'draft': <String, Object?>{
              'name': 'r3-draft-skill',
              'skill_md': '## Steps\n1. Done\n',
              'steps_count': 1,
            },
          });
        }
        return _jsonResponse(<String, Object?>{});
      });

      final container = ProviderContainer(
        overrides: [
          hugoCacheDbProvider.overrideWithValue(db),
          hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
          allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
          teachTimerEnabledProvider.overrideWithValue(false),
        ],
      );
      addTearDown(container.dispose);
      final sub = container.listen(teachControllerProvider('bot_atlas'), (_, _) {});
      addTearDown(sub.close);
      final ctrl = container.read(teachControllerProvider('bot_atlas').notifier);
      await Future<void>.delayed(Duration.zero);

      await ctrl.startRecording(goal: 'R3 stop checks');
      expect(container.read(teachControllerProvider('bot_atlas')).phase, TeachPhase.recording);

      // 1) 409 stop where getTeachDraft returns status: recording steps back down to recording (#5).
      await ctrl.stopRecording(reason: 'completed');
      final after409 = container.read(teachControllerProvider('bot_atlas'));
      expect(after409.phase, TeachPhase.recording);
      expect(after409.busy, isFalse);

      // 2) Retry stop with a DIFFERENT reason uses a distinct Idempotency-Key (#6),
      //    and fetches getTeachDraft when stop returns status: drafted with draft: null (#4).
      await ctrl.stopRecording(reason: 'timeout');
      final afterDrafted = container.read(teachControllerProvider('bot_atlas'));
      expect(afterDrafted.phase, TeachPhase.drafted);
      expect(afterDrafted.draft?.name, 'r3-draft-skill');
      expect(draftFetchCalls, 2);

      final stopReqs = adapter.requests
          .where((r) => r.path == '/api/v1/teach/sessions/teach_r3/stop')
          .toList();
      expect(stopReqs.length, 2);
      expect(
        stopReqs[0].headers['Idempotency-Key'],
        isNot(stopReqs[1].headers['Idempotency-Key']),
      );
    },
  );

  test(
    'FL-TEACH AC6 satisfies NFR-1 with zero vendor telemetry, role checks, hand-written DTOs, or cross-feature imports',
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
