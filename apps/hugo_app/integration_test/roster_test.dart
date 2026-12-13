// Ticket: FL-ROSTER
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

class _RosterAdapter implements HttpClientAdapter {
  final List<String> requestedPaths = <String>[];

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    requestedPaths.add('${options.method} ${options.path}');
    final Object payload;
    if (options.path == '/api/v1/bots') {
      payload = <String, Object?>{
        'items': <Map<String, Object?>>[
          <String, Object?>{
            'id': seedBotId,
            'name': 'atlas',
            'placement': 'local',
            'approval_mode': 'ask',
          },
        ],
      };
    } else if (options.path == '/api/v1/bots/$seedBotId') {
      payload = <String, Object?>{
        'id': seedBotId,
        'name': 'atlas',
        'placement': 'local',
        'approval_mode': 'ask',
      };
    } else if (options.path == '/api/v1/channels') {
      payload = <String, Object?>{'items': <Object?>[]};
    } else if (options.path == '/api/v1/bots/$seedBotId/conversations') {
      payload = <String, Object?>{
        'items': <Map<String, Object?>>[
          <String, Object?>{
            'id': seedConversationId,
            'bot_id': seedBotId,
            'title': 'Weekly CRM lead export',
          },
        ],
      };
    } else if (options.path ==
        '/api/v1/conversations/$seedConversationId/messages') {
      payload = <String, Object?>{'items': <Object?>[]};
    } else if (options.path == '/api/v1/models') {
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
    'FL-ROSTER integration: owner@acme.test loads real bots, resolves ULID conversation, and opens S03 chat',
    (WidgetTester tester) async {
      configureIntegrationViewport(tester);

      final tokenStore = createIntegrationTokenStore();
      addTearDown(tokenStore.dispose);
      final cacheDb = HugoCacheDb.inMemory();
      addTearDown(cacheDb.close);

      if (isLiveStackIntegration) {
        await tester.pumpWidget(
          ProviderScope(
            overrides: buildLiveStackOverrides(
              initialLocation: HugoRoutes.roster,
              tokenStore: tokenStore,
              cacheDb: cacheDb,
            ).cast(),
            child: const HugoApp(),
          ),
        );
        await pumpUntilFound(
          tester,
          find.byKey(const Key('roster-row-$seedBotId')),
        );
        expect(find.byKey(const Key('roster-page')), findsOneWidget);
        expectScreenReady(tester);
        expect(find.byKey(const Key('roster-row-$seedBotId')), findsOneWidget);
        return;
      }

      final adapter = _RosterAdapter();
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
                    'channel:read',
                    'conversation:read',
                    'conversation:write',
                    'event:read',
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

      expectScreenReady(tester);
      expect(find.byKey(const Key('roster-row-$seedBotId')), findsOneWidget);
      expect(find.byKey(const Key('roster-row')), findsOneWidget);
      expect(adapter.requestedPaths, contains('GET /api/v1/bots'));

      await tester.tap(find.byKey(const Key('roster-row')));
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('chat-page')), findsOneWidget);
      expect(
        adapter.requestedPaths,
        contains(
          'GET /api/v1/conversations/$seedConversationId/messages',
        ),
      );
      expect(
        adapter.requestedPaths
            .any((String p) => p.contains('/conversations/default/')),
        isFalse,
      );
    },
  );
}
