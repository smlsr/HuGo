// Ticket: FL-APPROVAL-CARDS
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
import 'package:hugo_app/features/approval_cards/controller.dart';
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
          'sign_in:read',
          'sign_in:write',
          'mcp_server:read',
          'mcp_server:write',
          'computer:read',
        ],
      },
    );

void main() {
  testWidgets(
    'FL-APPROVAL-CARDS integration: full HugoApp routes to S04 #card and answers approval with Idempotency-Key',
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
        if (options.method == 'GET' && options.path == '/api/v1/approvals') {
          return _json(<String, Object?>{
            'items': <Map<String, Object?>>[
              <String, Object?>{
                'id': 'appr_int_1',
                'kind': 'send',
                'summary': 'Send customer follow-up email',
                'detail': <String, Object?>{
                  'bot_id': 'bot_atlas',
                  'conversation_id': 'conv_1',
                  'recipient': 'partner@acme.test',
                },
                'status': 'pending',
              },
            ],
          });
        }
        if (options.method == 'POST' &&
            options.path == '/api/v1/approvals/appr_int_1/answer') {
          return _json(<String, Object?>{
            'id': 'appr_int_1',
            'kind': 'send',
            'summary': 'Send customer follow-up email',
            'status': 'answered',
            'answer': 'allow_always',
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
            initialRouteLocationProvider.overrideWithValue(
              '/bots/bot_atlas/c/conv_1#card',
            ),
            fleetVersionFetcherProvider.overrideWithValue(() async => _fleetOk()),
            hugoApiProvider.overrideWithValue(_fakeApi(adapter)),
            shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
            allEventsProvider.overrideWith((_) => const Stream<HugoEvent>.empty()),
            approvalCardsLoadSignInsProvider.overrideWithValue(false),
          ],
          child: const HugoApp(),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('chat-page')), findsOneWidget);
      expect(find.byKey(const Key('screen-approval-cards')), findsOneWidget);
      expect(find.byKey(const Key('approval-allow-always')), findsOneWidget);

      await tester.tap(find.byKey(const Key('approval-allow-always')));
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('approval-rule-added-banner')), findsOneWidget);
      expect(find.byKey(const Key('approval-recorded-answer')), findsOneWidget);

      final req = adapter.requests.firstWhere(
        (r) => r.path == '/api/v1/approvals/appr_int_1/answer',
      );
      expect(req.headers['Idempotency-Key'], isNotEmpty);
    },
  );
}
