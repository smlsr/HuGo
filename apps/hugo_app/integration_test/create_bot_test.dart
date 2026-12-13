// Ticket: FL-CREATE-BOT
import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/widgets.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/app.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/router.dart';
import 'package:hugo_app/app/version_footer.dart';
import 'package:hugo_app/data/data.dart';
import 'package:hugo_app/platform/build_info.dart';

import 'live_harness.dart';

const String _createdBotId = '01J0NEW00000000000000B0T99';
const String _createdConvId = '01J0NEW0000000000000C0NV99';

class _CreateBotAdapter implements HttpClientAdapter {
  final List<Map<String, Object?>> createdBots = <Map<String, Object?>>[];

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    if (options.method == 'POST' && options.path == '/api/v1/bots') {
      final raw = options.data is Map
          ? Map<String, Object?>.from(options.data as Map)
          : (options.data is String
              ? Map<String, Object?>.from(
                  jsonDecode(options.data as String) as Map,
                )
              : <String, Object?>{});
      createdBots.add(raw);
      return ResponseBody.fromString(
        jsonEncode(<String, Object?>{
          'id': _createdBotId,
          'name': raw['name'] ?? 'Daily Triage',
          'approval_mode': raw['approval_mode'] ?? 'ask',
          'placement': raw['placement'] ?? 'host',
        }),
        200,
        headers: <String, List<String>>{
          Headers.contentTypeHeader: <String>[Headers.jsonContentType],
        },
      );
    }
    if (options.method == 'POST' &&
        options.path == '/api/v1/bots/$_createdBotId/conversations') {
      return ResponseBody.fromString(
        jsonEncode(<String, Object?>{
          'id': _createdConvId,
          'bot_id': _createdBotId,
          'title': 'Welcome',
        }),
        200,
        headers: <String, List<String>>{
          Headers.contentTypeHeader: <String>[Headers.jsonContentType],
        },
      );
    }

    final Object payload;
    if (options.path == '/api/v1/registry/plugins') {
      payload = <String, Object?>{
        'items': <Map<String, Object?>>[
          <String, Object?>{
            'name': 'triage-starter',
            'description': 'Morning triage bot',
            'verified': true,
          },
        ],
      };
    } else if (options.path == '/api/v1/bots/$_createdBotId') {
      payload = <String, Object?>{
        'id': _createdBotId,
        'name': 'Daily Triage',
        'approval_mode': 'ask',
        'placement': 'host',
      };
    } else if (options.path == '/api/v1/bots/$_createdBotId/conversations' ||
        options.path == '/api/v1/conversations/$_createdConvId/messages' ||
        options.path == '/api/v1/models') {
      payload = <String, Object?>{'items': <Object?>[]};
    } else {
      payload = <String, Object?>{};
    }

    return ResponseBody.fromString(
      jsonEncode(payload),
      200,
      headers: <String, List<String>>{
        Headers.contentTypeHeader: <String>[Headers.jsonContentType],
      },
    );
  }

  @override
  void close({bool force = false}) {}
}

void main() {
  ensureIntegrationBinding();

  testWidgets(
    'FL-CREATE-BOT integration: owner@acme.test loads templates, creates a bot on /bots/new, and opens S03 chat',
    (WidgetTester tester) async {
      configureIntegrationViewport(tester, size: const Size(1280, 1000));

      final tokenStore = createIntegrationTokenStore();
      addTearDown(tokenStore.dispose);
      final cacheDb = HugoCacheDb.inMemory();
      addTearDown(cacheDb.close);

      if (isLiveStackIntegration) {
        await tester.pumpWidget(
          ProviderScope(
            overrides: buildLiveStackOverrides(
              initialLocation: HugoRoutes.newBot,
              tokenStore: tokenStore,
              cacheDb: cacheDb,
            ).cast(),
            child: const HugoApp(),
          ),
        );
        await pumpUntilFound(
          tester,
          find.byKey(const Key('newbot-describe-input')),
        );
        expect(find.byKey(const Key('new-bot-page')), findsOneWidget);
        expectScreenReady(tester);
        expect(find.byKey(const Key('newbot-describe-input')), findsOneWidget);
        return;
      }

      final adapter = _CreateBotAdapter();
      final dio = Dio(BaseOptions(baseUrl: 'https://hugo.localtest.me'))
        ..httpClientAdapter = adapter;

      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            buildInfoProvider.overrideWithValue(
              const UiBuildInfo(
                version: '0.1.0.80.123456789',
                baseVersion: '0.1.0',
                build: '80',
                commit: '1234567890abcdef1234567890abcdef12345678',
                shortHash: '123456789',
                buildDate: '2026-12-12T12:00:00Z',
              ),
            ),
            initialRouteLocationProvider.overrideWithValue(HugoRoutes.newBot),
            authTokenStoreProvider.overrideWithValue(tokenStore),
            hugoCacheDbProvider.overrideWithValue(cacheDb),
            hugoApiProvider.overrideWithValue(createHugoApiClient(dio)),
            fleetVersionFetcherProvider.overrideWithValue(
              () async => FleetReport(
                status: 'ok',
                service: 'hugo-cloud-api',
                mode: 'live',
                checkedAt: '2026-12-12T12:00:00Z',
                version: '0.1.0.80.123456789',
                allUp: true,
                allVersionMatch: true,
                totalServices: 1,
                upServices: 1,
                matchedServices: 1,
                services: const <FleetServiceRow>[],
                runnerd: const <FleetServiceRow>[],
              ),
            ),
            shellPermissionsProvider.overrideWith(
              (ref) async => ShellPermissions.fromPayload(
                const <String, Object?>{
                  'permissions': <String>[
                    'bot:read',
                    'bot:write',
                    'conversation:read',
                    'conversation:write',
                    'self:read',
                  ],
                },
              ),
            ),
          ],
          child: const HugoApp(),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('new-bot-page')), findsOneWidget);
      expectScreenReady(tester);
      expect(find.byKey(const Key('newbot-template')), findsOneWidget);

      await tester.enterText(
        find.byKey(const Key('newbot-describe-input')),
        'Daily triage assistant for support alerts',
      );
      await tester.tap(find.byKey(const Key('newbot-describe-send')));
      await tester.pumpAndSettle();

      await tester.ensureVisible(find.byKey(const Key('newbot-accept')));
      await tester.tap(find.byKey(const Key('newbot-accept')));
      await tester.pumpAndSettle();

      expect(adapter.createdBots, hasLength(1));
      expect(find.byKey(const Key('chat-page')), findsOneWidget);
    },
  );
}
