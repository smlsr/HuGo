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
import 'package:hugo_app/features/chat/controller.dart';
import 'package:hugo_app/features/create_bot/controller.dart';
import 'package:hugo_app/platform/build_info.dart';

class _CreateBotAdapter implements HttpClientAdapter {
  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    if (options.path == '/api/v1/bots') {
      return ResponseBody.fromString(
        jsonEncode(<String, Object?>{
          'id': 'bot_created_it',
          'name': 'Daily Triage',
        }),
        200,
        headers: <String, List<String>>{
          Headers.contentTypeHeader: <String>[Headers.jsonContentType],
        },
      );
    }
    return ResponseBody.fromString(
      jsonEncode(<String, Object?>{
        'id': 'conv_welcome_it',
        'bot_id': 'bot_created_it',
      }),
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
  testWidgets(
    'FL-CREATE-BOT integration: owner@acme.test creates a bot on /bots/new and opens S03 chat',
    (WidgetTester tester) async {
      tester.view.physicalSize = const Size(1280, 1000);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(() {
        tester.view.resetPhysicalSize();
        tester.view.resetDevicePixelRatio();
      });

      final tokenStore = InMemoryAuthTokenStore(
        const AuthSessionTokens(
          accessToken: 'tok_owner_acme',
          refreshToken: 'ref_owner_acme',
          accountId: 'acct_acme',
        ),
      );
      addTearDown(tokenStore.dispose);
      final cacheDb = HugoCacheDb.inMemory();
      addTearDown(cacheDb.close);
      final dio = Dio(BaseOptions(baseUrl: 'https://hugo.localtest.me'))
        ..httpClientAdapter = _CreateBotAdapter();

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
            createBotAutoLoadProvider.overrideWithValue(false),
            chatAutoLoadProvider.overrideWithValue(false),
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
      await tester.enterText(
        find.byKey(const Key('newbot-describe-input')),
        'Daily triage assistant for support alerts',
      );
      await tester.tap(find.byKey(const Key('newbot-describe-send')));
      await tester.pumpAndSettle();

      await tester.ensureVisible(find.byKey(const Key('newbot-accept')));
      await tester.tap(find.byKey(const Key('newbot-accept')));
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('chat-page')), findsOneWidget);
    },
  );
}
