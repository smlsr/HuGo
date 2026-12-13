// Ticket: FL-APPROVALS-INBOX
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
import 'package:hugo_app/platform/build_info.dart';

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
          'approval:read',
          'approval:answer',
        ],
      },
    );

void main() {
  testWidgets(
    'FL-APPROVALS-INBOX integration: full HugoApp routes to /approvals, opens card, and bulk-allows identical approvals',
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

      final adapter = _FakeHttpAdapter((RequestOptions options) {
        if (options.method == 'GET' && options.path == '/api/v1/bots') {
          return _json(<String, Object?>{
            'items': <Map<String, Object?>>[
              <String, Object?>{'id': 'bot_atlas', 'name': 'Atlas'},
            ],
          });
        }
        if (options.method == 'GET' && options.path == '/api/v1/approvals') {
          return _json(<String, Object?>{
            'items': <Map<String, Object?>>[
              <String, Object?>{
                'id': 'appr_1',
                'kind': 'send',
                'summary': 'Send morning briefing #1',
                'detail': <String, Object?>{'bot_id': 'bot_atlas'},
                'status': 'pending',
              },
              <String, Object?>{
                'id': 'appr_2',
                'kind': 'send',
                'summary': 'Send morning briefing #2',
                'detail': <String, Object?>{'bot_id': 'bot_atlas'},
                'status': 'pending',
              },
            ],
          });
        }
        if (options.method == 'POST' &&
            options.path.startsWith('/api/v1/approvals/') &&
            options.path.endsWith('/answer')) {
          final id = options.path.split('/')[4];
          return _json(<String, Object?>{
            'id': id,
            'kind': 'send',
            'summary': 'Answered briefing',
            'status': 'answered',
            'answer': 'allow_once',
            'answered_by': 'owner@acme.test',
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
            initialRouteLocationProvider.overrideWithValue(HugoRoutes.approvals),
            fleetVersionFetcherProvider.overrideWithValue(() async => _fleetOk()),
            hugoApiProvider.overrideWithValue(_fakeApi(adapter)),
            shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
            allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
          ],
          child: const HugoApp(),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('approvals-page')), findsOneWidget);
      expect(find.byKey(const Key('screen-approvals-inbox')), findsOneWidget);
      expect(find.byKey(const Key('inbox-row')), findsNWidgets(2));

      await tester.tap(find.byKey(const Key('inbox-row')).first);
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('approval-card')), findsOneWidget);

      await tester.tap(find.byKey(const Key('inbox-bulk-allow')));
      await tester.pumpAndSettle();

      final answeredPaths = adapter.requests
          .where((r) => r.path.endsWith('/answer'))
          .map((r) => r.path)
          .toList();
      expect(
        answeredPaths,
        containsAll(<String>[
          '/api/v1/approvals/appr_1/answer',
          '/api/v1/approvals/appr_2/answer',
        ]),
      );
    },
  );
}
