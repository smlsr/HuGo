// Ticket: FL-LIVE-COMPUTER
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
import 'package:hugo_app/features/live_computer/controller.dart';
import 'package:hugo_app/features/live_computer/screen.dart';
import 'package:hugo_chat/hugo_chat.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

class _FakeLiveScreenSession implements LiveScreenSession {
  final StreamController<HugoLiveFrame> controller =
      StreamController<HugoLiveFrame>.broadcast();
  int takeOverCalls = 0;
  int handBackCalls = 0;
  final List<HugoScreenInputEvent> inputs = <HugoScreenInputEvent>[];

  @override
  Stream<HugoLiveFrame> get frames => controller.stream;

  @override
  HugoLiveFrame? get initialFrame => const HugoLiveFrame(
        sequence: 1,
        caption: 'Companion browser ready',
      );

  @override
  Future<void> takeOver() async {
    takeOverCalls += 1;
  }

  @override
  Future<void> handBack() async {
    handBackCalls += 1;
  }

  @override
  Future<void> sendInput(HugoScreenInputEvent event) async {
    inputs.add(event);
  }

  @override
  Future<void> dispose() async {
    await controller.close();
  }
}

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
          <String, String>{'obj': 'computer', 'act': 'read'},
          <String, String>{'obj': 'computer', 'act': 'control'},
          <String, String>{'obj': 'sign_in', 'act': 'read'},
          <String, String>{'obj': 'sign_in', 'act': 'write'},
          <String, String>{'obj': 'signin', 'act': 'write'},
        ],
      },
    );

ShellPermissions _viewerPerms() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <Map<String, String>>[
          <String, String>{'obj': 'computer', 'act': 'read'},
          <String, String>{'obj': 'sign_in', 'act': 'read'},
        ],
      },
    );

Widget _wrapLive(List<dynamic> overrides, {String computerId = 'comp_1'}) {
  return ProviderScope(
    key: UniqueKey(),
    overrides: overrides.cast(),
    child: MaterialApp(
      theme: HugoTheme.build(mode: HugoThemeMode.dark),
      home: Scaffold(
        body: LiveComputerScreen(
          computerId: computerId,
          animateSkeleton: false,
        ),
      ),
    ),
  );
}

void main() {
  testWidgets(
    'FL-LIVE-COMPUTER AC1 streams frames, takes over & forwards input, hands back, restarts browser, and finishes sign-in',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(1280, 960));
      addTearDown(() => tester.binding.setSurfaceSize(null));

      final logger = MemoryHugoShellLogger();
      final fakeSession = _FakeLiveScreenSession();
      final adapter = _FakeHttpAdapter((RequestOptions options) {
        if (options.method == 'GET' && options.path == '/api/v1/computers/comp_1') {
          return _jsonResponse(<String, Object?>{
            'id': 'comp_1',
            'name': 'Atlas Companion',
            'provider': 'docker',
            'state': 'running',
          });
        }
        if (options.method == 'GET' && options.path == '/api/v1/sign-in-requests') {
          return _jsonResponse(<String, Object?>{
            'items': <Map<String, Object?>>[
              <String, Object?>{
                'id': 'signin_1',
                'bot_id': 'bot_atlas',
                'computer_id': 'comp_1',
                'site': 'portal.acme.test',
                'reason': 'Session expired — sign in required',
                'status': 'open',
                'handoff_mode': 'box_screencast',
              },
            ],
          });
        }
        if (options.method == 'POST' &&
            options.path == '/api/v1/sign-in-requests/signin_1/take-over') {
          return _jsonResponse(<String, Object?>{
            'id': 'signin_1',
            'bot_id': 'bot_atlas',
            'computer_id': 'comp_1',
            'site': 'portal.acme.test',
            'status': 'taken_over',
            'handoff_mode': 'box_screencast',
          });
        }
        if (options.method == 'POST' &&
            options.path == '/api/v1/sign-in-requests/signin_1/finish') {
          return _jsonResponse(<String, Object?>{
            'id': 'signin_1',
            'bot_id': 'bot_atlas',
            'computer_id': 'comp_1',
            'site': 'portal.acme.test',
            'status': 'finished',
            'handoff_mode': 'box_screencast',
          });
        }
        if (options.method == 'POST' &&
            options.path == '/api/v1/computers/comp_1/restart-browser') {
          return _jsonResponse(<String, Object?>{
            'computer_id': 'comp_1',
            'restarted': true,
            'throttled': false,
            'reason': 'restarted',
          });
        }
        return _jsonResponse(<String, Object?>{});
      });

      await tester.pumpWidget(
        _wrapLive([
          hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
          hugoShellLoggerProvider.overrideWithValue(logger),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
          allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
          liveScreenSessionFactoryProvider
              .overrideWithValue((_, _) => fakeSession),
        ]),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('screen-live-computer')), findsOneWidget);
      expect(find.byKey(const Key('live-screen')), findsOneWidget);
      expect(find.text('Bot driving'), findsOneWidget);

      // Push live frame update.
      fakeSession.controller.add(
        const HugoLiveFrame(sequence: 2, caption: 'Dashboard loaded'),
      );
      await tester.pumpAndSettle();
      expect(find.text('Dashboard loaded'), findsOneWidget);

      // Take over -> calls session.takeOver + takeOverSignIn.
      await tester.tap(find.byKey(const Key('screen-takeover')));
      await tester.pumpAndSettle();
      expect(fakeSession.takeOverCalls, 1);
      expect(find.text('You are in control'), findsOneWidget);
      expect(find.byKey(const Key('screen-handback')), findsOneWidget);

      // Forward pointer tap into live screen viewport while taken over.
      await tester.tap(find.byKey(const Key('live-screen-input-layer')));
      await tester.pumpAndSettle();
      expect(fakeSession.inputs, isNotEmpty);

      // Hand back -> returns to bot driving.
      await tester.tap(find.byKey(const Key('screen-handback')));
      await tester.pumpAndSettle();
      expect(fakeSession.handBackCalls, 1);
      expect(find.text('Bot driving'), findsOneWidget);

      // Restart browser -> calls restartComputerBrowser & shows banner.
      await tester.tap(find.byKey(const Key('browser-restart')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('browser-restart-banner')), findsOneWidget);

      // Finish sign-in -> calls finishSignIn & updates status pill.
      await tester.tap(find.byKey(const Key('signin-finish')));
      await tester.pumpAndSettle();
      expect(find.text('Signed in'), findsWidgets);
    },
  );

  testWidgets(
    'FL-LIVE-COMPUTER AC2 supports provider_live_view takeover without logging signed live_view_url',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(1280, 960));
      addTearDown(() => tester.binding.setSurfaceSize(null));

      const secretLiveUrl =
          'https://live.browserbase.test/session/sess_1?token=SUPER_SECRET_TOKEN_XYZ';
      final logger = MemoryHugoShellLogger();
      final fakeSession = _FakeLiveScreenSession();
      final adapter = _FakeHttpAdapter((RequestOptions options) {
        if (options.path == '/api/v1/computers/comp_bb') {
          return _jsonResponse(<String, Object?>{
            'id': 'comp_bb',
            'provider': 'browserbase',
            'state': 'running',
          });
        }
        if (options.path == '/api/v1/sign-in-requests') {
          return _jsonResponse(<String, Object?>{
            'items': <Map<String, Object?>>[
              <String, Object?>{
                'id': 'signin_bb',
                'computer_id': 'comp_bb',
                'site': 'bank.example.com',
                'reason': 'Passkey prompt',
                'status': 'open',
                'handoff_mode': 'provider_live_view',
                'backend_kind': 'browserbase-mcp',
                'live_view_expires_at': '2026-12-12T12:30:00Z',
              },
            ],
          });
        }
        if (options.path == '/api/v1/sign-in-requests/signin_bb/take-over') {
          return _jsonResponse(<String, Object?>{
            'id': 'signin_bb',
            'computer_id': 'comp_bb',
            'site': 'bank.example.com',
            'status': 'taken_over',
            'handoff_mode': 'provider_live_view',
            'backend_kind': 'browserbase-mcp',
            'live_view_url': secretLiveUrl,
            'live_view_expires_at': '2026-12-12T12:30:00Z',
          });
        }
        return _jsonResponse(<String, Object?>{});
      });

      await tester.pumpWidget(
        _wrapLive(
          [
            hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
            hugoShellLoggerProvider.overrideWithValue(logger),
            shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
            allEventsProvider
                .overrideWith((_) => const Stream<HugoEvent>.empty()),
            liveScreenSessionFactoryProvider
                .overrideWithValue((_, _) => fakeSession),
          ],
          computerId: 'comp_bb',
        ),
      );
      await tester.pumpAndSettle();

      // Live view banner is NOT shown before takeover.
      expect(find.byKey(const Key('live-view-handoff-banner')), findsNothing);

      await tester.tap(find.byKey(const Key('screen-takeover')));
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('live-view-handoff-banner')), findsOneWidget);
      // Signed live_view_url secret must NEVER appear in UI text or logs.
      expect(find.textContaining('SUPER_SECRET_TOKEN_XYZ'), findsNothing);
      for (final record in logger.records) {
        expect(
          record.toJson().toString(),
          isNot(contains('SUPER_SECRET_TOKEN_XYZ')),
        );
      }
    },
  );

  testWidgets(
    'FL-LIVE-COMPUTER AC3 handles empty, error+retry, offline (503), and viewer view-only gating',
    (WidgetTester tester) async {
      // Stopped computer -> empty state.
      final stoppedAdapter = _FakeHttpAdapter((RequestOptions options) {
        if (options.path == '/api/v1/computers/comp_1') {
          return _jsonResponse(<String, Object?>{
            'id': 'comp_1',
            'state': 'stopped',
          });
        }
        return _jsonResponse(<String, Object?>{'items': <Object>[]});
      });
      await tester.pumpWidget(
        _wrapLive([
          hugoApiProvider.overrideWithValue(_buildFakeApi(stoppedAdapter)),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
          allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
        ]),
      );
      expect(find.byKey(const Key('screen-state-loading')), findsOneWidget);
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-empty')), findsOneWidget);

      // Error -> retry -> ready with viewer permissions (controls disabled).
      var shouldFail = true;
      final retryAdapter = _FakeHttpAdapter((RequestOptions options) {
        if (shouldFail) {
          shouldFail = false;
          throw DioException(
            requestOptions: options,
            response: Response<Object?>(
              requestOptions: options,
              statusCode: 500,
              data: <String, Object?>{'title': 'Upstream error', 'status': 500},
            ),
            type: DioExceptionType.badResponse,
          );
        }
        if (options.path == '/api/v1/computers/comp_1') {
          return _jsonResponse(<String, Object?>{
            'id': 'comp_1',
            'state': 'running',
          });
        }
        return _jsonResponse(<String, Object?>{'items': <Object>[]});
      });
      final viewerSession = _FakeLiveScreenSession();
      await tester.pumpWidget(
        _wrapLive([
          hugoApiProvider.overrideWithValue(_buildFakeApi(retryAdapter)),
          shellPermissionsProvider.overrideWith((_) async => _viewerPerms()),
          allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
          liveScreenSessionFactoryProvider
              .overrideWithValue((_, _) => viewerSession),
        ]),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-error')), findsOneWidget);

      await tester.tap(find.byKey(const Key('screen-error-retry')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);
      expect(
        find.byKey(const Key('live-computer-read-only-pill')),
        findsOneWidget,
      );
      expect(find.byKey(const Key('screen-takeover')), findsNothing);
      expect(find.byKey(const Key('browser-restart')), findsNothing);

      // Offline (503 bot_offline).
      final offlineAdapter = _FakeHttpAdapter((RequestOptions options) {
        throw DioException(
          requestOptions: options,
          response: Response<Object?>(
            requestOptions: options,
            statusCode: 503,
            data: <String, Object?>{
              'code': 'bot_offline',
              'title': 'Bot offline',
              'status': 503,
            },
          ),
          type: DioExceptionType.badResponse,
        );
      });
      await tester.pumpWidget(
        _wrapLive([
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
    'FL-LIVE-COMPUTER AC4 satisfies NFR-1 with zero vendor telemetry, role checks, hand-written DTOs, or cross-feature imports',
    () {
      final dir = Directory('lib/features/live_computer');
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
        r'''import\s+['"](?:package:hugo_app/features/(?!live_computer/)|\.\./(?!\.\./|live_computer/))''',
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
