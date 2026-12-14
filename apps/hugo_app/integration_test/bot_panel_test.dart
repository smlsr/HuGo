// Ticket: FL-BOT-PANEL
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

class _BotPanelAdapter implements HttpClientAdapter {
  final List<Map<String, Object?>> patchBodies = <Map<String, Object?>>[];

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    if (options.method == 'PATCH' && options.path == '/api/v1/bots/$seedBotId') {
      final raw = options.data is Map
          ? Map<String, Object?>.from(options.data as Map)
          : (options.data is String
              ? Map<String, Object?>.from(
                  jsonDecode(options.data as String) as Map,
                )
              : <String, Object?>{});
      patchBodies.add(raw);
      return ResponseBody.fromString(
        jsonEncode(<String, Object?>{
          'id': seedBotId,
          'name': 'atlas',
          'version': 4,
          'approval_mode': raw['approval_mode'] ?? 'ask',
          'placement': 'local',
          'models': raw['models'] ??
              <String, Object?>{
                'main': 'cloud:xai/grok-4',
                'upkeep': <String, Object?>{
                  'engine': 'cloud',
                  'model': 'grok-4-fast-non-reasoning',
                },
              },
        }),
        200,
        headers: <String, List<String>>{
          Headers.contentTypeHeader: <String>[Headers.jsonContentType],
        },
      );
    }

    final Object payload;
    if (options.path == '/api/v1/bots/$seedBotId') {
      payload = <String, Object?>{
        'id': seedBotId,
        'name': 'atlas',
        'version': 3,
        'approval_mode': 'ask',
        'placement': 'local',
        'models': <String, Object?>{
          'main': 'cloud:xai/grok-4',
          'upkeep': <String, Object?>{
            'engine': 'cloud',
            'model': 'grok-4-fast-non-reasoning',
          },
        },
      };
    } else if (options.path == '/api/v1/bots/$seedBotId/grants') {
      payload = <String, Object?>{'grants': <Object?>[]};
    } else if (options.path == '/api/v1/models') {
      payload = <String, Object?>{'items': <Object?>[]};
    } else if (options.path == '/api/v1/browser/backends') {
      final now = DateTime.utc(2026, 12, 12, 12, 0);
      payload = ListBrowserBackends200Response(
        items: <BrowserBackend>[
          BrowserBackend(
            id: 'brw_playwright_local',
            name: 'Playwright Local',
            kind: BrowserBackendKind.playwrightMcp,
            tier: BrowserTier.tier1Stateless,
            runsOn: BrowserRunsOn.host,
            enabled: true,
            credentialSource: BrowserCredentialSource.none,
            hasSecret: false,
            health: BrowserBackendHealthState.healthy,
            version: 1,
            createdAt: now,
            updatedAt: now,
          ),
        ],
      ).toJson();
    } else if (options.path == '/api/v1/browser/routing' ||
        options.path == '/api/v1/bots/$seedBotId/browser-routing') {
      final now = DateTime.utc(2026, 12, 12, 12, 0);
      final isBotScope = options.path.contains('/bots/');
      payload = BrowserRoutingPolicy(
        id: isBotScope ? 'pol_$seedBotId' : 'pol_org',
        scope: isBotScope
            ? BrowserRoutingPolicyScopeEnum.bot
            : BrowserRoutingPolicyScopeEnum.org,
        botId: isBotScope ? seedBotId : null,
        mode: BrowserRoutingMode.auto,
        offlineFallback: BrowserOfflineFallback.queueAndNotify,
        snapshotFirst: true,
        screenshotMode: BrowserScreenshotMode.onDemand,
        rules: const <BrowserRoutingRule>[],
        version: 1,
        updatedAt: now,
      ).toJson();
    } else if (options.path == '/api/v1/bots') {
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
    'FL-BOT-PANEL integration: owner@acme.test loads real bot panel, updates approval mode with base_version, and opens /browser-backends?bot=$seedBotId',
    (WidgetTester tester) async {
      configureIntegrationViewport(tester);

      final tokenStore = createIntegrationTokenStore();
      addTearDown(tokenStore.dispose);
      final cacheDb = HugoCacheDb.inMemory();
      addTearDown(cacheDb.close);

      final panelLocation = HugoRoutes.botPanelPath(seedBotId);

      if (isLiveStackIntegration) {
        await tester.pumpWidget(
          ProviderScope(
            overrides: buildLiveStackOverrides(
              initialLocation: panelLocation,
              tokenStore: tokenStore,
              cacheDb: cacheDb,
            ).cast(),
            child: const HugoApp(),
          ),
        );
        await pumpUntilFound(
          tester,
          find.byKey(const Key('bot-panel-page')),
        );
        await pumpUntilFound(
          tester,
          find.byKey(const Key('screen-state-ready')),
        );
        expect(find.byKey(const Key('bot-panel-page')), findsOneWidget);
        expectScreenReady(tester);
        expect(find.textContaining('atlas'), findsWidgets);
        return;
      }

      final adapter = _BotPanelAdapter();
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
            initialRouteLocationProvider.overrideWithValue(panelLocation),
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
                  'permissions': <String>['bot:read', 'bot:write', 'self:read'],
                },
              ),
            ),
          ],
          child: const HugoApp(),
        ),
      );
      await tester.pumpAndSettle();

      expectScreenReady(tester);
      expect(find.textContaining('atlas'), findsWidgets);

      await tester.tap(find.byKey(const Key('bot-mode-pick')));
      await tester.pumpAndSettle();
      expect(adapter.patchBodies, hasLength(1));
      expect(adapter.patchBodies.single['base_version'], 3);

      await tester.tap(find.byKey(const Key('panel-tab-placement')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('bot-browser-routing')));
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('browser-backends-page')), findsOneWidget);
    },
  );
}
