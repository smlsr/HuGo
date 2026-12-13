// Ticket: FL-LIVE-COMPUTER
import 'dart:async';
import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/widgets.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/events.gen.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/app.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/router.dart';
import 'package:hugo_app/app/version_footer.dart';
import 'package:hugo_app/data/data.dart';
import 'package:hugo_app/features/live_computer/controller.dart';
import 'package:hugo_app/platform/build_info.dart';
import 'package:hugo_chat/hugo_chat.dart';

const UiBuildInfo _buildInfo = UiBuildInfo(
  version: '0.1.0.80.123456789',
  baseVersion: '0.1.0',
  build: '80',
  commit: '1234567890abcdef1234567890abcdef12345678',
  shortHash: '123456789',
  buildDate: '2026-12-12T12:00:00Z',
);

FleetReport _fleetOk() => FleetReport(
      status: 'ok',
      service: 'hugo-cloud-api',
      mode: 'live',
      checkedAt: '2026-12-12T12:00:00Z',
      version: _buildInfo.version,
      allUp: true,
      allVersionMatch: true,
      totalServices: 1,
      upServices: 1,
      matchedServices: 1,
      services: const <FleetServiceRow>[],
      runnerd: const <FleetServiceRow>[],
    );

class _FakeHttpAdapter implements HttpClientAdapter {
  _FakeHttpAdapter(this._handler);

  final ResponseBody Function(RequestOptions options) _handler;
  final List<RequestOptions> requests = <RequestOptions>[];

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    requests.add(options);
    return _handler(options);
  }

  @override
  void close({bool force = false}) {}
}

ResponseBody _json(Object body, {int statusCode = 200}) {
  return ResponseBody.fromString(
    jsonEncode(body),
    statusCode,
    headers: <String, List<String>>{
      Headers.contentTypeHeader: <String>[Headers.jsonContentType],
    },
  );
}

HugoApi _fakeApi(_FakeHttpAdapter adapter) {
  final dio = Dio(BaseOptions(baseUrl: 'https://hugo.localtest.me'))
    ..httpClientAdapter = adapter;
  return HugoApi(dio: dio);
}

class _FakeLiveScreenSession implements LiveScreenSession {
  final StreamController<HugoLiveFrame> controller =
      StreamController<HugoLiveFrame>.broadcast();

  @override
  Stream<HugoLiveFrame> get frames => controller.stream;

  @override
  HugoLiveFrame? get initialFrame => const HugoLiveFrame(
        sequence: 1,
        caption: 'Companion browser ready',
      );

  @override
  Future<void> takeOver() async {}

  @override
  Future<void> handBack() async {}

  @override
  Future<void> sendInput(HugoScreenInputEvent event) async {}

  @override
  Future<void> dispose() async {
    await controller.close();
  }
}

ShellPermissions _ownerPerms() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <String>[
          'computer:read',
          'computer:control',
          'computer:write',
          'sign_in:read',
          'sign_in:write',
        ],
      },
    );

void main() {
  testWidgets(
    'FL-LIVE-COMPUTER integration: full HugoApp routes to /computers/:id/live and executes takeover/handback/restart',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(1280, 900));
      addTearDown(() => tester.binding.setSurfaceSize(null));

      final tokenStore = InMemoryAuthTokenStore();
      addTearDown(tokenStore.dispose);
      await tokenStore.write(
        const AuthSessionTokens(
          accessToken: 'tok_owner_acme',
          refreshToken: 'ref_owner_acme',
          accountId: 'acct_acme',
        ),
      );

      final session = _FakeLiveScreenSession();
      final adapter = _FakeHttpAdapter((RequestOptions options) {
        if (options.method == 'GET' &&
            options.path == '/api/v1/computers/comp_1') {
          return _json(<String, Object?>{
            'id': 'comp_1',
            'bot_id': 'bot_atlas',
            'state': 'running',
            'provider': 'docker',
          });
        }
        if (options.method == 'GET' &&
            options.path == '/api/v1/sign-in-requests') {
          return _json(<String, Object?>{'items': <Object>[]});
        }
        if (options.method == 'POST' &&
            options.path == '/api/v1/computers/comp_1/restart-browser') {
          return _json(<String, Object?>{
            'computer_id': 'comp_1',
            'restarted': true,
            'throttled': false,
            'profile_dir': '/home/hugo/profile',
            'reason': 'restarted',
          });
        }
        return _json(<String, Object?>{'items': <Object>[]});
      });

      await tester.pumpWidget(
        ProviderScope(
          key: UniqueKey(),
          overrides: [
            buildInfoProvider.overrideWithValue(_buildInfo),
            authTokenStoreProvider.overrideWithValue(tokenStore),
            initialRouteLocationProvider.overrideWithValue(
              '/computers/comp_1/live',
            ),
            fleetVersionFetcherProvider.overrideWithValue(() async => _fleetOk()),
            hugoApiProvider.overrideWithValue(_fakeApi(adapter)),
            shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
            allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
            liveScreenSessionFactoryProvider.overrideWithValue((_, _) => session),
          ],
          child: const HugoApp(),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('live-computer-page')), findsOneWidget);
      expect(find.byKey(const Key('screen-live-computer')), findsOneWidget);

      await tester.tap(find.byKey(const Key('screen-takeover')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-handback')), findsOneWidget);

      await tester.tap(find.byKey(const Key('screen-handback')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-takeover')), findsOneWidget);

      await tester.tap(find.byKey(const Key('browser-restart')));
      await tester.pumpAndSettle();
      expect(
        adapter.requests.any(
          (r) => r.path == '/api/v1/computers/comp_1/restart-browser',
        ),
        isTrue,
      );
    },
  );
}
