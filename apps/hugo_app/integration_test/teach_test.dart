// Ticket: FL-TEACH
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
import 'package:hugo_app/features/teach/controller.dart';
import 'package:hugo_app/platform/build_info.dart';

import 'live_harness.dart';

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

ShellPermissions _ownerPerms() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <String>[
          'bot:read',
          'teach:read',
          'teach:write',
          'skill:read',
          'skill:write',
        ],
      },
    );

void main() {
  ensureIntegrationBinding();

  testWidgets(
    'FL-TEACH integration: full HugoApp routes to /bots/:botId/teach, records, stops into draft card, and saves',
    (WidgetTester tester) async {
      configureIntegrationViewport(tester);

      final tokenStore = InMemoryAuthTokenStore();
      addTearDown(tokenStore.dispose);
      await tokenStore.write(
        const AuthSessionTokens(
          accessToken: 'tok_owner_acme',
          refreshToken: 'ref_owner_acme',
          accountId: 'acct_acme',
        ),
      );

      Map<String, dynamic>? capturedTestPayload;
      final adapter = _FakeHttpAdapter((RequestOptions options) {
        if (options.method == 'GET' && options.path == '/api/v1/bots/bot_atlas') {
          return _json(<String, Object?>{
            'id': 'bot_atlas',
            'name': 'Atlas',
            'status': 'ready',
          });
        }
        if (options.method == 'POST' &&
            options.path == '/api/v1/bots/bot_atlas/teach/sessions') {
          return _json(<String, Object?>{
            'id': 'teach_int_1',
            'bot_id': 'bot_atlas',
            'status': 'recording',
            'started_at': '2026-12-12T12:00:00Z',
          });
        }
        if (options.method == 'POST' &&
            options.path == '/api/v1/teach/sessions/teach_int_1/stop') {
          return _json(<String, Object?>{
            'id': 'teach_int_1',
            'bot_id': 'bot_atlas',
            'status': 'drafted',
            'draft': <String, Object?>{
              'name': 'Invoice Triage',
              'skill_md': '## Steps\n1. Open inbox\n2. Categorize invoice',
              'steps_count': 2,
            },
          });
        }
        if (options.method == 'POST' &&
            options.path == '/api/v1/teach/sessions/teach_int_1/save') {
          return _json(<String, Object?>{
            'id': 'teach_int_1',
            'bot_id': 'bot_atlas',
            'status': 'saved',
            'skill_id': 'skill_int_1',
            'draft': <String, Object?>{
              'name': 'Invoice Triage',
              'skill_md': '## Steps\n1. Open inbox\n2. Categorize invoice',
              'steps_count': 2,
            },
          });
        }
        if (options.method == 'POST' &&
            options.path == '/api/v1/skills/skill_int_1/test') {
          final rawData = options.data;
          capturedTestPayload = rawData is String
              ? jsonDecode(rawData) as Map<String, dynamic>
              : rawData is Map
                  ? Map<String, dynamic>.from(rawData)
                  : <String, dynamic>{};
          return _json(<String, Object?>{
            'id': 'skill_int_1',
            'bot_id': 'bot_atlas',
            'ok': true,
            'valid': true,
            'mode': 'validate',
            'output': 'Validated 2 steps',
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
              '/bots/bot_atlas/teach',
            ),
            fleetVersionFetcherProvider.overrideWithValue(() async => _fleetOk()),
            hugoApiProvider.overrideWithValue(_fakeApi(adapter)),
            shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
            allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
            teachTimerEnabledProvider.overrideWithValue(false),
          ],
          child: const HugoApp(),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('teach-page')), findsOneWidget);
      expect(find.byKey(const Key('screen-teach')), findsOneWidget);

      await tester.tap(find.byKey(const Key('teach-start')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('teach-recording-chrome')), findsOneWidget);
      expect(find.byKey(const Key('teach-timer')), findsOneWidget);

      await tester.tap(find.byKey(const Key('teach-stop')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('draft-save')), findsOneWidget);

      await tester.ensureVisible(find.byKey(const Key('draft-save')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('draft-save')));
      await pumpUntilFound(tester, find.byKey(const Key('teach-saved-banner')));
      expect(find.textContaining('Saved'), findsWidgets);

      await tester.ensureVisible(find.byKey(const Key('draft-test')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('draft-test')));
      await tester.pumpAndSettle();
      expect(
        adapter.requests.map((r) => '${r.method} ${r.path}').toList(),
        contains('POST /api/v1/skills/skill_int_1/test'),
      );
      expect(capturedTestPayload?['mode'], 'validate');
      await pumpUntilFound(
        tester,
        find.byKey(const Key('teach-test-run-banner')),
      );
      expect(find.textContaining('Validated 2 steps'), findsOneWidget);
    },
  );
}
