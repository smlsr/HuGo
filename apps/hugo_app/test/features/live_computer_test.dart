// Ticket: FL-LIVE-COMPUTER
import 'dart:async';
import 'dart:convert';
import 'dart:typed_data';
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
  _FakeLiveScreenSession({this.onHandBack});

  final Future<void> Function(int callNumber)? onHandBack;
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
    final hook = onHandBack;
    if (hook != null) {
      await hook(handBackCalls);
    }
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

class _FakeSocketChannel implements EventSocketChannel {
  final StreamController<dynamic> incoming = StreamController<dynamic>.broadcast();
  final List<String> sent = <String>[];
  bool closed = false;

  @override
  Stream<dynamic> get stream => incoming.stream;

  @override
  void send(String data) {
    sent.add(data);
  }

  @override
  Future<void> close([int? code, String? reason]) async {
    closed = true;
    await incoming.close();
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

ShellPermissions _approverOnlySignInPerms() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <Map<String, String>>[
          <String, String>{'obj': 'computer', 'act': 'read'},
          <String, String>{'obj': 'sign_in', 'act': 'read'},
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
    'FL-LIVE-COMPUTER AC1 activates screen-takeover and forwards pointer input to computer',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(1280, 960));
      addTearDown(() => tester.binding.setSurfaceSize(null));

      final fakeSession = _FakeLiveScreenSession();
      final adapter = _FakeHttpAdapter((RequestOptions options) {
        if (options.path == '/api/v1/computers/comp_1') {
          return _jsonResponse(<String, Object?>{
            'id': 'comp_1',
            'name': 'Atlas Companion',
            'provider': 'docker',
            'state': 'running',
          });
        }
        return _jsonResponse(<String, Object?>{'items': <Object>[]});
      });

      await tester.pumpWidget(
        _wrapLive([
          hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
          allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
          liveScreenSessionFactoryProvider
              .overrideWithValue((_, _) => fakeSession),
        ]),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('screen-live-computer')), findsOneWidget);
      expect(find.text('Bot driving'), findsOneWidget);

      await tester.tap(find.byKey(const Key('screen-takeover')));
      await tester.pumpAndSettle();
      expect(fakeSession.takeOverCalls, 1);
      expect(find.text('You are in control'), findsOneWidget);

      await tester.tap(find.byKey(const Key('live-screen-input-layer')));
      await tester.pumpAndSettle();
      expect(fakeSession.inputs, isNotEmpty);
    },
  );

  testWidgets(
    'FL-LIVE-COMPUTER AC2 activates screen-handback to resume bot and supports provider_live_view + 409 takeover notice',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(1280, 960));
      addTearDown(() => tester.binding.setSurfaceSize(null));

      const secretLiveUrl =
          'https://live.browserbase.test/session/sess_1?token=SUPER_SECRET_TOKEN_XYZ';
      final logger = MemoryHugoShellLogger();
      final fakeSession = _FakeLiveScreenSession();
      var takeOverCount = 0;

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
                'status': 'pending',
                'handoff_mode': 'provider_live_view',
                'backend_kind': 'browserbase-mcp',
                'live_view_expires_at': '2026-12-12T12:30:00Z',
              },
            ],
          });
        }
        if (options.path == '/api/v1/sign-in-requests/signin_bb/take-over') {
          takeOverCount += 1;
          if (takeOverCount == 2) {
            throw DioException(
              requestOptions: options,
              response: Response<Object?>(
                requestOptions: options,
                statusCode: 409,
                data: <String, Object?>{
                  'code': 'takeover_held_by_another',
                  'title': 'Takeover conflict',
                  'status': 409,
                },
              ),
              type: DioExceptionType.badResponse,
            );
          }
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

      // Hand back -> bot resumes.
      await tester.tap(find.byKey(const Key('screen-handback')));
      await tester.pumpAndSettle();
      expect(fakeSession.handBackCalls, 1);
      expect(find.text('Bot driving'), findsOneWidget);

      // Re-taking over an already taken_over request sends refresh_live_view: true
      // and surfaces clear recovery guidance if server replies HTTP 409 (G-058),
      // while releasing the acquired WebSocket control lease (#6)!
      await tester.tap(find.byKey(const Key('screen-takeover')));
      await tester.pumpAndSettle();
      final secondTakeOver = adapter.requests
          .where((r) => r.path == '/api/v1/sign-in-requests/signin_bb/take-over')
          .last;
      final secondBody =
          jsonDecode(secondTakeOver.data as String) as Map<String, dynamic>;
      expect(secondBody['refresh_live_view'], isTrue);
      expect(find.byKey(const Key('live-computer-action-error')), findsOneWidget);
      expect(fakeSession.handBackCalls, 2);
      expect(find.text('Bot driving'), findsOneWidget);
    },
  );

  testWidgets(
    'FL-LIVE-COMPUTER AC3 handles 403 error+retry, offline (503), and stopped empty state',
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
        if (options.path == '/api/v1/computers/comp_1') {
          return _jsonResponse(<String, Object?>{
            'id': 'comp_1',
            'state': 'running',
          });
        }
        return _jsonResponse(<String, Object?>{'items': <Object>[]});
      });
      final retrySession = _FakeLiveScreenSession();
      await tester.pumpWidget(
        _wrapLive([
          hugoApiProvider.overrideWithValue(_buildFakeApi(retryAdapter)),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
          allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
          liveScreenSessionFactoryProvider
              .overrideWithValue((_, _) => retrySession),
        ]),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-error')), findsOneWidget);

      await tester.tap(find.byKey(const Key('screen-error-retry')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);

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

  testWidgets(
    'FL-LIVE-COMPUTER AC4 hides control and sign_in:write actions for viewer and signin:write-only approver',
    (WidgetTester tester) async {
      final adapter = _FakeHttpAdapter((RequestOptions options) {
        if (options.path == '/api/v1/computers/comp_1') {
          return _jsonResponse(<String, Object?>{
            'id': 'comp_1',
            'state': 'running',
          });
        }
        return _jsonResponse(<String, Object?>{
          'items': <Map<String, Object?>>[
            <String, Object?>{
              'id': 'signin_v1',
              'computer_id': 'comp_1',
              'site': 'portal.acme.test',
              'status': 'pending',
            },
          ],
        });
      });

      final viewerSession = _FakeLiveScreenSession();
      await tester.pumpWidget(
        _wrapLive([
          hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
          shellPermissionsProvider.overrideWith((_) async => _viewerPerms()),
          allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
          liveScreenSessionFactoryProvider
              .overrideWithValue((_, _) => viewerSession),
        ]),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('live-computer-read-only-pill')), findsOneWidget);
      expect(find.byKey(const Key('screen-takeover')), findsNothing);
      expect(find.byKey(const Key('browser-restart')), findsNothing);
      expect(find.byKey(const Key('signin-finish')), findsNothing);
      expect(find.byKey(const Key('signin-cancel')), findsNothing);

      // Approver with signin:write (NOT sign_in:write) must NOT see signin-finish / signin-cancel (#14).
      final approverSession = _FakeLiveScreenSession();
      await tester.pumpWidget(
        _wrapLive([
          hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
          shellPermissionsProvider
              .overrideWith((_) async => _approverOnlySignInPerms()),
          allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
          liveScreenSessionFactoryProvider
              .overrideWithValue((_, _) => approverSession),
        ]),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('signin-finish')), findsNothing);
      expect(find.byKey(const Key('signin-cancel')), findsNothing);
    },
  );

  testWidgets(
    'FL-LIVE-COMPUTER AC5 Verify exercises screen-takeover, screen-handback, signin-finish, browser-restart (throttled & unthrottled), and SigninFinishedEvent mapping',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(1280, 960));
      addTearDown(() => tester.binding.setSurfaceSize(null));

      final logger = MemoryHugoShellLogger();
      final fakeSession = _FakeLiveScreenSession();
      final eventController = StreamController<HugoEvent>.broadcast();
      addTearDown(eventController.close);
      var restartCalls = 0;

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
                'status': 'pending',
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
          restartCalls += 1;
          return _jsonResponse(<String, Object?>{
            'computer_id': 'comp_1',
            'restarted': restartCalls == 1,
            'throttled': restartCalls > 1,
            'reason': restartCalls == 1 ? 'restarted' : 'cooldown',
          });
        }
        return _jsonResponse(<String, Object?>{});
      });

      await tester.pumpWidget(
        _wrapLive([
          hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
          hugoShellLoggerProvider.overrideWithValue(logger),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
          allEventsProvider.overrideWith((_) => eventController.stream),
          liveScreenSessionFactoryProvider
              .overrideWithValue((_, _) => fakeSession),
        ]),
      );
      await tester.pumpAndSettle();

      // Stream frame update.
      fakeSession.controller.add(
        const HugoLiveFrame(sequence: 2, caption: 'Dashboard loaded'),
      );
      await tester.pumpAndSettle();
      expect(find.text('Dashboard loaded'), findsOneWidget);

      // 1. screen-takeover
      await tester.tap(find.byKey(const Key('screen-takeover')));
      await tester.pumpAndSettle();
      expect(fakeSession.takeOverCalls, 1);
      expect(find.text('You are in control'), findsOneWidget);

      // Unrelated SigninFinishedEvent for another request_id MUST NOT drop takeover!
      eventController.add(
        SigninFinishedEvent(
          accountId: 'acct_acme',
          deviceId: 'dev_host',
          seq: 10,
          fence: 1,
          at: DateTime.utc(2026, 12, 12, 12, 0),
          data: const SigninFinishedData(
            requestId: 'signin_other_computer',
            site: 'other.acme.test',
            status: 'completed',
          ),
        ),
      );
      await tester.pumpAndSettle();
      expect(find.text('You are in control'), findsOneWidget);

      // 2. screen-handback
      await tester.tap(find.byKey(const Key('screen-handback')));
      await tester.pumpAndSettle();
      expect(fakeSession.handBackCalls, 1);
      expect(find.text('Bot driving'), findsOneWidget);

      // 3. browser-restart (unthrottled then throttled)
      await tester.tap(find.byKey(const Key('browser-restart')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('browser-restart-banner')), findsOneWidget);
      await tester.tap(find.byKey(const Key('browser-restart')));
      await tester.pumpAndSettle();
      expect(find.textContaining('throttled'), findsOneWidget);

      // 4. signin-finish -> active sign-in clears once terminal (no fallback to finished item)
      await tester.tap(find.byKey(const Key('signin-finish')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('sign-in-panel')), findsNothing);
      expect(mapSignInEventStatusToRest('completed'), 'finished');
      expect(mapSignInEventStatusToRest('timed_out'), 'expired');
    },
  );

  test(
    'FL-LIVE-COMPUTER websocket-protocol connects in capability=view, awaits takeover_ack, and encodes exact snake_case input frames',
    () async {
      final channel = _FakeSocketChannel();
      Uri? dialedUri;
      Map<String, String>? dialedHeaders;

      final tokenStore = InMemoryAuthTokenStore();
      addTearDown(tokenStore.dispose);
      await tokenStore.write(
        const AuthSessionTokens(
          accessToken: 'tok_ws_live',
          refreshToken: 'ref_ws_live',
          accountId: 'acct_acme',
        ),
      );

      final session = ApiLiveScreenSession(
        computerId: 'comp_ws_1',
        endpoint: HugoEndpoint.cloud(Uri.parse('https://hugo.localtest.me')),
        connector: (Uri uri, Map<String, String> headers) async {
          dialedUri = uri;
          dialedHeaders = headers;
          return channel;
        },
        tokenStore: tokenStore,
      );
      addTearDown(session.dispose);

      final receivedFrames = <HugoLiveFrame>[];
      final frameSub = session.frames.listen(receivedFrames.add);
      addTearDown(frameSub.cancel);

      await session.open();
      expect(dialedUri?.scheme, 'wss');
      expect(dialedUri?.path, '/api/v1/computers/comp_ws_1/screen');
      expect(dialedUri?.queryParameters['capability'], 'view');
      expect(dialedUri?.queryParameters['mode'], 'browser');
      expect(dialedHeaders?['Authorization'], 'Bearer tok_ws_live');
      expect(dialedHeaders?.containsKey('Origin'), isFalse);

      // Incoming ready + base64 frame.
      channel.incoming.add(
        jsonEncode(<String, Object?>{
          'type': 'ready',
          'width': 1280,
          'height': 800,
          'capability': 'view',
        }),
      );
      final pngSample = Uint8List.fromList(<int>[137, 80, 78, 71]);
      channel.incoming.add(
        jsonEncode(<String, Object?>{
          'type': 'frame',
          'frame': <String, Object?>{
            'seq': 7,
            'mime': 'image/jpeg',
            'width': 1280,
            'height': 800,
            'data': base64Encode(pngSample),
          },
        }),
      );
      await Future<void>.delayed(Duration.zero);
      expect(receivedFrames.any((f) => f.imageBytes != null), isTrue);

      // Takeover waits for takeover_ack.
      final takeOverFuture = session.takeOver();
      await Future<void>.delayed(Duration.zero);
      expect(jsonDecode(channel.sent.last), <String, Object?>{'type': 'takeover'});
      channel.incoming.add(
        jsonEncode(<String, Object?>{'type': 'takeover_ack', 'fence': 3}),
      );
      await takeOverFuture;

      // Input frames use snake_case kinds, integer coords, and string mouse buttons.
      await session.sendInput(
        const HugoPointerDownEvent(x: 100.6, y: 200.4, buttons: 2),
      );
      final downFrame = jsonDecode(channel.sent.last) as Map<String, dynamic>;
      expect(downFrame['type'], 'input');
      final downInput = downFrame['input'] as Map<String, dynamic>;
      expect(downInput['kind'], 'mouse_down');
      expect(downInput['x'], 101);
      expect(downInput['y'], 200);
      expect(downInput['button'], 'right');

      await session.sendInput(
        const HugoKeyInputEvent(keyLabel: 'Enter', isDown: true, ctrl: true),
      );
      final keyFrame = jsonDecode(channel.sent.last) as Map<String, dynamic>;
      expect((keyFrame['input'] as Map)['kind'], 'key_down');
      expect((keyFrame['input'] as Map)['key'], 'Enter');
      expect((keyFrame['input'] as Map)['modifiers'], <String>['ctrl']);

      // Handback sends handback frame and awaits handback_ack.
      final handBackFuture = session.handBack();
      await Future<void>.delayed(Duration.zero);
      expect(jsonDecode(channel.sent.last), <String, Object?>{'type': 'handback'});
      channel.incoming.add(
        jsonEncode(<String, Object?>{'type': 'handback_ack'}),
      );
      await handBackFuture;
    },
  );

  test(
    'FL-LIVE-COMPUTER websocket deduplicates open(), clears channel on error, and releases lease on timeout/dispose (#5, #12, #13)',
    () async {
      final tokenStore = InMemoryAuthTokenStore();
      addTearDown(tokenStore.dispose);
      var connectCalls = 0;
      final channels = <_FakeSocketChannel>[];
      final connectGate = Completer<void>();

      final session = ApiLiveScreenSession(
        computerId: 'comp_dedup',
        endpoint: HugoEndpoint.cloud(Uri.parse('https://hugo.localtest.me')),
        connector: (Uri uri, Map<String, String> headers) async {
          connectCalls += 1;
          if (connectCalls == 1) {
            await connectGate.future;
          }
          final ch = _FakeSocketChannel();
          channels.add(ch);
          return ch;
        },
        tokenStore: tokenStore,
        ackTimeout: const Duration(milliseconds: 25),
      );

      // Concurrent open() calls dial only once.
      final f1 = session.open();
      final f2 = session.open();
      connectGate.complete();
      await Future.wait(<Future<void>>[f1, f2]);
      expect(connectCalls, 1);

      // Timeout on takeOver() sends best-effort handback.
      await expectLater(session.takeOver(), throwsA(isA<TimeoutException>()));
      expect(
        channels.first.sent.map(jsonDecode).toList(),
        containsAllInOrder(<Object>[
          <String, Object?>{'type': 'takeover'},
          <String, Object?>{'type': 'handback'},
        ]),
      );

      // Socket error closes and clears channel so subsequent open() reconnects (#8).
      channels.first.incoming.addError(StateError('socket broken'));
      await Future<void>.delayed(Duration.zero);
      expect(channels.first.closed, isTrue);
      await session.open();
      expect(connectCalls, 2);

      // Socket done also closes channel cleanly before reconnect (#8).
      await channels[1].incoming.close();
      await Future<void>.delayed(Duration.zero);
      expect(channels[1].closed, isTrue);
      await session.open();
      expect(connectCalls, 3);

      // Successful takeover followed by dispose() sends best-effort handback.
      final takeFuture = session.takeOver();
      await Future<void>.delayed(Duration.zero);
      channels.last.incoming.add(
        jsonEncode(<String, Object?>{'type': 'takeover_ack', 'fence': 9}),
      );
      await takeFuture;
      await session.dispose();
      expect(
        channels.last.sent.map(jsonDecode).toList(),
        contains(equals(<String, dynamic>{'type': 'handback'})),
      );
    },
  );

  testWidgets(
    'FL-LIVE-COMPUTER does not auto-set takenOver on load and releases lease on SigninFinishedEvent (#6)',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(1280, 960));
      addTearDown(() => tester.binding.setSurfaceSize(null));

      final fakeSession = _FakeLiveScreenSession();
      final eventController = StreamController<HugoEvent>.broadcast();
      addTearDown(eventController.close);

      final adapter = _FakeHttpAdapter((RequestOptions options) {
        if (options.path == '/api/v1/computers/comp_1') {
          return _jsonResponse(<String, Object?>{
            'id': 'comp_1',
            'state': 'running',
          });
        }
        if (options.path == '/api/v1/sign-in-requests') {
          return _jsonResponse(<String, Object?>{
            'items': <Map<String, Object?>>[
              <String, Object?>{
                'id': 'signin_taken',
                'computer_id': 'comp_1',
                'site': 'portal.acme.test',
                'status': 'taken_over',
              },
            ],
          });
        }
        if (options.path == '/api/v1/sign-in-requests/signin_taken/take-over') {
          return _jsonResponse(<String, Object?>{
            'id': 'signin_taken',
            'computer_id': 'comp_1',
            'site': 'portal.acme.test',
            'status': 'taken_over',
          });
        }
        return _jsonResponse(<String, Object?>{});
      });

      await tester.pumpWidget(
        _wrapLive([
          hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
          allEventsProvider.overrideWith((_) => eventController.stream),
          liveScreenSessionFactoryProvider
              .overrideWithValue((_, _) => fakeSession),
        ]),
      );
      await tester.pumpAndSettle();

      // Even though sign-in is already taken_over on server, screen starts in view mode.
      expect(find.text('Bot driving'), findsOneWidget);

      await tester.tap(find.byKey(const Key('screen-takeover')));
      await tester.pumpAndSettle();
      expect(find.text('You are in control'), findsOneWidget);

      // SigninFinishedEvent releases the WS control lease.
      eventController.add(
        SigninFinishedEvent(
          accountId: 'acct_acme',
          deviceId: 'dev_host',
          seq: 11,
          fence: 1,
          at: DateTime.utc(2026, 12, 12, 12, 1),
          data: const SigninFinishedData(
            requestId: 'signin_taken',
            site: 'portal.acme.test',
            status: 'completed',
          ),
        ),
      );
      await tester.pumpAndSettle();
      expect(fakeSession.handBackCalls, 1);
      expect(find.text('Bot driving'), findsOneWidget);
    },
  );

  test(
    'FL-LIVE-COMPUTER releases control lease and ignores stale takeover when refresh() runs mid-takeover (R3 #7)',
    () async {
      final fakeSession = _FakeLiveScreenSession();
      final restGate = Completer<void>();
      final restStarted = Completer<void>();

      final adapter = _FakeHttpAdapter((RequestOptions options) async {
        if (options.path == '/api/v1/computers/comp_1') {
          return _jsonResponse(<String, Object?>{
            'id': 'comp_1',
            'state': 'running',
          });
        }
        if (options.path == '/api/v1/sign-in-requests') {
          return _jsonResponse(<String, Object?>{
            'items': <Map<String, Object?>>[
              <String, Object?>{
                'id': 'signin_mid',
                'computer_id': 'comp_1',
                'site': 'portal.acme.test',
                'status': 'pending',
              },
            ],
          });
        }
        if (options.path == '/api/v1/sign-in-requests/signin_mid/take-over') {
          if (!restStarted.isCompleted) restStarted.complete();
          await restGate.future;
          return _jsonResponse(<String, Object?>{
            'id': 'signin_mid',
            'computer_id': 'comp_1',
            'site': 'portal.acme.test',
            'status': 'taken_over',
          });
        }
        return _jsonResponse(<String, Object?>{});
      });

      final container = ProviderContainer(
        overrides: [
          hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
          allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
          liveScreenSessionFactoryProvider
              .overrideWithValue((_, _) => fakeSession),
        ],
      );
      addTearDown(container.dispose);
      final sub = container.listen(liveComputerControllerProvider('comp_1'), (_, _) {});
      addTearDown(sub.close);

      await _waitUntil(
        () =>
            container
                .read(liveComputerControllerProvider('comp_1'))
                .activeSignInRequest
                ?.id ==
            'signin_mid',
      );
      final ctrl = container.read(liveComputerControllerProvider('comp_1').notifier);

      // Acquire WS lease in takeOver() while takeOverSignIn REST call stays in flight.
      final takeOverFuture = ctrl.takeOver();
      await restStarted.future.timeout(const Duration(seconds: 5));
      expect(restStarted.isCompleted, isTrue);
      expect(fakeSession.takeOverCalls, 1);
      expect(container.read(liveComputerControllerProvider('comp_1')).takenOver, isFalse);

      // Calling refresh() mid-takeover must release the acquired WS lease immediately.
      ctrl.refresh();
      await _waitUntil(() => fakeSession.handBackCalls >= 1);
      expect(fakeSession.handBackCalls, greaterThanOrEqualTo(1));

      // Completing the superseded REST call must NOT flip takenOver back to true.
      restGate.complete();
      await takeOverFuture;
      await Future<void>.delayed(const Duration(milliseconds: 10));
      expect(container.read(liveComputerControllerProvider('comp_1')).takenOver, isFalse);
    },
  );

  test(
    'FL-LIVE-COMPUTER handBack and SigninFinishedEvent clear busySignIn/_takeOverFuture and stale takeover never revokes a newer takeover lease (R4 #1, #2, #3)',
    () async {
      final fakeSession = _FakeLiveScreenSession();
      final eventController = StreamController<HugoEvent>.broadcast();
      addTearDown(eventController.close);

      final firstRestGate = Completer<void>();
      final thirdRestGate = Completer<void>();
      final firstRestStarted = Completer<void>();
      final thirdRestStarted = Completer<void>();
      var takeOverRestCount = 0;

      final adapter = _FakeHttpAdapter((RequestOptions options) async {
        if (options.path == '/api/v1/computers/comp_1') {
          return _jsonResponse(<String, Object?>{
            'id': 'comp_1',
            'state': 'running',
          });
        }
        if (options.path == '/api/v1/sign-in-requests') {
          return _jsonResponse(<String, Object?>{
            'items': <Map<String, Object?>>[
              <String, Object?>{
                'id': 'signin_r4',
                'computer_id': 'comp_1',
                'site': 'portal.acme.test',
                'status': 'pending',
              },
            ],
          });
        }
        if (options.path == '/api/v1/sign-in-requests/signin_r4/take-over') {
          takeOverRestCount += 1;
          if (takeOverRestCount == 1) {
            if (!firstRestStarted.isCompleted) firstRestStarted.complete();
            await firstRestGate.future;
          } else if (takeOverRestCount == 3) {
            if (!thirdRestStarted.isCompleted) thirdRestStarted.complete();
            await thirdRestGate.future;
            throw DioException(
              requestOptions: options,
              type: DioExceptionType.connectionTimeout,
            );
          }
          return _jsonResponse(<String, Object?>{
            'id': 'signin_r4',
            'computer_id': 'comp_1',
            'site': 'portal.acme.test',
            'status': 'taken_over',
          });
        }
        return _jsonResponse(<String, Object?>{});
      });

      final container = ProviderContainer(
        overrides: [
          hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
          allEventsProvider.overrideWith((_) => eventController.stream),
          liveScreenSessionFactoryProvider
              .overrideWithValue((_, _) => fakeSession),
        ],
      );
      addTearDown(container.dispose);
      final sub = container.listen(liveComputerControllerProvider('comp_1'), (_, _) {});
      addTearDown(sub.close);

      await _waitUntil(
        () =>
            container
                .read(liveComputerControllerProvider('comp_1'))
                .activeSignInRequest
                ?.id ==
            'signin_r4',
      );
      final ctrl = container.read(liveComputerControllerProvider('comp_1').notifier);

      // 1) Start attempt #1 -> blocks in REST while busySignIn == true.
      final firstTakeOver = ctrl.takeOver();
      await firstRestStarted.future.timeout(const Duration(seconds: 5));
      expect(container.read(liveComputerControllerProvider('comp_1')).busySignIn, isTrue);

      // 2) handBack() cancels attempt #1, clears busySignIn AND _takeOverFuture (#1, #3).
      await ctrl.handBack();
      final afterHandBack = container.read(liveComputerControllerProvider('comp_1'));
      expect(afterHandBack.busySignIn, isFalse);
      expect(afterHandBack.takenOver, isFalse);
      final handBacksAfterCancel = fakeSession.handBackCalls;
      expect(handBacksAfterCancel, 1);

      // 3) Immediately start attempt #2 while attempt #1 is STILL blocked in REST!
      //    _takeOverFuture must NOT block attempt #2 (#3), and attempt #2 succeeds.
      await ctrl.takeOver();
      expect(container.read(liveComputerControllerProvider('comp_1')).takenOver, isTrue);
      expect(fakeSession.takeOverCalls, 2);

      // 4) Unblock stale attempt #1 -> it must NOT revoke attempt #2's lease (#2)!
      firstRestGate.complete();
      await firstTakeOver;
      await Future<void>.delayed(const Duration(milliseconds: 10));
      expect(fakeSession.handBackCalls, handBacksAfterCancel);
      expect(container.read(liveComputerControllerProvider('comp_1')).takenOver, isTrue);

      // 5) Hand back, start attempt #3 (blocks in REST, then throws), and cancel it via
      //    SigninFinishedEvent -> busySignIn clears to false, _takeOverFuture clears so
      //    attempt #4 succeeds immediately, and stale attempt #3 throwing in catch does
      //    NOT revoke attempt #4's control lease (#1, #2, #3)!
      await ctrl.handBack();
      final thirdTakeOver = ctrl.takeOver();
      await thirdRestStarted.future.timeout(const Duration(seconds: 5));
      expect(container.read(liveComputerControllerProvider('comp_1')).busySignIn, isTrue);

      eventController.add(
        SigninFinishedEvent(
          accountId: 'acct_acme',
          deviceId: 'dev_host',
          seq: 12,
          fence: 1,
          at: DateTime.utc(2026, 12, 12, 12, 2),
          data: const SigninFinishedData(
            requestId: 'signin_r4',
            site: 'portal.acme.test',
            status: 'completed',
          ),
        ),
      );
      await _waitUntil(
        () =>
            container
                .read(liveComputerControllerProvider('comp_1'))
                .activeSignInRequest ==
            null,
      );
      final afterEvent = container.read(liveComputerControllerProvider('comp_1'));
      expect(afterEvent.busySignIn, isFalse);
      expect(afterEvent.takenOver, isFalse);
      final handBacksAfterEvent = fakeSession.handBackCalls;

      // Attempt #4 runs right away (non-sign-in WS takeover since signin_r4 finished).
      await ctrl.takeOver();
      expect(container.read(liveComputerControllerProvider('comp_1')).takenOver, isTrue);

      // Stale attempt #3 now throws in catch: must NOT hand back attempt #4's lease!
      thirdRestGate.complete();
      await thirdTakeOver;
      await Future<void>.delayed(const Duration(milliseconds: 10));
      expect(fakeSession.handBackCalls, handBacksAfterEvent);
      expect(container.read(liveComputerControllerProvider('comp_1')).takenOver, isTrue);
    },
  );

  test(
    'FL-LIVE-COMPUTER handBack clears busySignIn synchronously before await so concurrent second handBack or SigninFinishedEvent never leaves busySignIn stuck true (R5 #1)',
    () async {
      // Case A: concurrent second handBack() arrives while first handBack()'s
      // session.handBack() is pending after cancelling an in-flight takeOver().
      {
        final restGate = Completer<void>();
        final restStarted = Completer<void>();
        final firstHandBackGate = Completer<void>();
        final fakeSession = _FakeLiveScreenSession(
          onHandBack: (int call) async {
            if (call == 1) {
              await firstHandBackGate.future;
            }
          },
        );

        final adapter = _FakeHttpAdapter((RequestOptions options) async {
          if (options.path == '/api/v1/computers/comp_1') {
            return _jsonResponse(<String, Object?>{'id': 'comp_1', 'state': 'running'});
          }
          if (options.path == '/api/v1/sign-in-requests') {
            return _jsonResponse(<String, Object?>{
              'items': <Map<String, Object?>>[
                <String, Object?>{
                  'id': 'signin_r5a',
                  'computer_id': 'comp_1',
                  'site': 'portal.acme.test',
                  'status': 'pending',
                },
              ],
            });
          }
          if (options.path == '/api/v1/sign-in-requests/signin_r5a/take-over') {
            if (!restStarted.isCompleted) restStarted.complete();
            await restGate.future;
            return _jsonResponse(<String, Object?>{
              'id': 'signin_r5a',
              'computer_id': 'comp_1',
              'site': 'portal.acme.test',
              'status': 'taken_over',
            });
          }
          return _jsonResponse(<String, Object?>{});
        });

        final container = ProviderContainer(
          overrides: [
            hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
            shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
            allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
            liveScreenSessionFactoryProvider.overrideWithValue((_, _) => fakeSession),
          ],
        );
        final sub = container.listen(liveComputerControllerProvider('comp_1'), (_, _) {});
        try {
          await _waitUntil(
            () =>
                container
                    .read(liveComputerControllerProvider('comp_1'))
                    .activeSignInRequest
                    ?.id ==
                'signin_r5a',
          );
          final ctrl = container.read(liveComputerControllerProvider('comp_1').notifier);

          final takeOverFuture = ctrl.takeOver();
          await restStarted.future.timeout(const Duration(seconds: 5));
          expect(container.read(liveComputerControllerProvider('comp_1')).busySignIn, isTrue);

          // First handBack cancels in-flight takeover and blocks on session.handBack().
          final firstHandBack = ctrl.handBack();
          expect(container.read(liveComputerControllerProvider('comp_1')).busySignIn, isFalse);

          // Concurrent second handBack invalidates firstHandBack's generation while still pending.
          await ctrl.handBack();
          expect(container.read(liveComputerControllerProvider('comp_1')).busySignIn, isFalse);

          firstHandBackGate.complete();
          await firstHandBack;
          restGate.complete();
          await takeOverFuture;
          await Future<void>.delayed(const Duration(milliseconds: 10));

          final finalState = container.read(liveComputerControllerProvider('comp_1'));
          expect(finalState.busySignIn, isFalse);
          expect(finalState.takenOver, isFalse);
        } finally {
          sub.close();
          container.dispose();
        }
      }

      // Case B: SigninFinishedEvent arrives while handBack()'s session.handBack()
      // is pending after cancelling an in-flight takeOver().
      {
        final eventController = StreamController<HugoEvent>.broadcast();
        addTearDown(eventController.close);
        final restGate = Completer<void>();
        final restStarted = Completer<void>();
        final firstHandBackGate = Completer<void>();
        final fakeSession = _FakeLiveScreenSession(
          onHandBack: (int call) async {
            if (call == 1) {
              await firstHandBackGate.future;
            }
          },
        );

        final adapter = _FakeHttpAdapter((RequestOptions options) async {
          if (options.path == '/api/v1/computers/comp_1') {
            return _jsonResponse(<String, Object?>{'id': 'comp_1', 'state': 'running'});
          }
          if (options.path == '/api/v1/sign-in-requests') {
            return _jsonResponse(<String, Object?>{
              'items': <Map<String, Object?>>[
                <String, Object?>{
                  'id': 'signin_r5b',
                  'computer_id': 'comp_1',
                  'site': 'portal.acme.test',
                  'status': 'pending',
                },
              ],
            });
          }
          if (options.path == '/api/v1/sign-in-requests/signin_r5b/take-over') {
            if (!restStarted.isCompleted) restStarted.complete();
            await restGate.future;
            return _jsonResponse(<String, Object?>{
              'id': 'signin_r5b',
              'computer_id': 'comp_1',
              'site': 'portal.acme.test',
              'status': 'taken_over',
            });
          }
          return _jsonResponse(<String, Object?>{});
        });

        final container = ProviderContainer(
          overrides: [
            hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
            shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
            allEventsProvider.overrideWith((_) => eventController.stream),
            liveScreenSessionFactoryProvider.overrideWithValue((_, _) => fakeSession),
          ],
        );
        final sub = container.listen(liveComputerControllerProvider('comp_1'), (_, _) {});
        try {
          await _waitUntil(
            () =>
                container
                    .read(liveComputerControllerProvider('comp_1'))
                    .activeSignInRequest
                    ?.id ==
                'signin_r5b',
          );
          final ctrl = container.read(liveComputerControllerProvider('comp_1').notifier);

          final takeOverFuture = ctrl.takeOver();
          await restStarted.future.timeout(const Duration(seconds: 5));
          expect(container.read(liveComputerControllerProvider('comp_1')).busySignIn, isTrue);

          // First handBack cancels in-flight takeover and blocks on session.handBack().
          final firstHandBack = ctrl.handBack();
          expect(container.read(liveComputerControllerProvider('comp_1')).busySignIn, isFalse);

          // SigninFinishedEvent arrives while session.handBack() is still pending.
          eventController.add(
            SigninFinishedEvent(
              accountId: 'acct_acme',
              deviceId: 'dev_host',
              seq: 20,
              fence: 1,
              at: DateTime.utc(2026, 12, 12, 12, 5),
              data: const SigninFinishedData(
                requestId: 'signin_r5b',
                site: 'portal.acme.test',
                status: 'completed',
              ),
            ),
          );
          await _waitUntil(
            () =>
                container
                    .read(liveComputerControllerProvider('comp_1'))
                    .activeSignInRequest ==
                null,
          );
          expect(container.read(liveComputerControllerProvider('comp_1')).busySignIn, isFalse);

          firstHandBackGate.complete();
          await firstHandBack;
          restGate.complete();
          await takeOverFuture;
          await Future<void>.delayed(const Duration(milliseconds: 10));

          final finalState = container.read(liveComputerControllerProvider('comp_1'));
          expect(finalState.busySignIn, isFalse);
          expect(finalState.takenOver, isFalse);

          // Subsequent takeover must not be blocked by stale busySignIn.
          await ctrl.takeOver();
          expect(container.read(liveComputerControllerProvider('comp_1')).takenOver, isTrue);
        } finally {
          sub.close();
          container.dispose();
        }
      }
    },
  );

  test(
    'FL-LIVE-COMPUTER AC6 satisfies NFR-1 with zero vendor telemetry, role checks, hand-written DTOs, or cross-feature imports',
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
