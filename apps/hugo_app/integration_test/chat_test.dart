// Ticket: FL-CHAT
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
import 'package:hugo_chat/hugo_chat.dart';

import 'live_harness.dart';

class _ChatIntegrationAdapter implements HttpClientAdapter {
  final List<Map<String, Object?>> sentMessageBodies = <Map<String, Object?>>[];
  final List<String?> sentIdempotencyKeys = <String?>[];
  final List<Map<String, Object?>> messages = <Map<String, Object?>>[
    <String, Object?>{
      'id': '01J0SEED0000000000000MSG01',
      'conversation_id': seedConversationId,
      'role': 'assistant',
      'blocks': <Map<String, Object?>>[
        <String, Object?>{'kind': 'text', 'text': 'Atlas ready for instructions.'},
      ],
      'created_at': '2026-12-12T11:59:00Z',
    },
  ];

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    if (options.method == 'POST' &&
        options.path == '/api/v1/conversations/$seedConversationId/messages') {
      final raw = options.data is Map
          ? Map<String, Object?>.from(options.data as Map)
          : (options.data is String
              ? Map<String, Object?>.from(
                  jsonDecode(options.data as String) as Map,
                )
              : <String, Object?>{});
      sentMessageBodies.add(raw);
      sentIdempotencyKeys.add(options.headers['Idempotency-Key']?.toString());
      messages.add(<String, Object?>{
        'id': '01J0SEED0000000000000MSG02',
        'conversation_id': seedConversationId,
        'role': 'user',
        'blocks': raw['blocks'] ?? const <Object?>[],
        'created_at': '2026-12-12T12:00:01Z',
      });
      messages.add(<String, Object?>{
        'id': '01J0SEED0000000000000MSG03',
        'conversation_id': seedConversationId,
        'role': 'assistant',
        'blocks': <Map<String, Object?>>[
          <String, Object?>{'kind': 'text', 'text': 'Atlas received: Hello atlas'},
        ],
        'created_at': '2026-12-12T12:00:02Z',
      });
      return ResponseBody.fromString(
        jsonEncode(<String, Object?>{
          'id': seedConversationId,
          'bot_id': seedBotId,
          'title': 'Weekly CRM lead export',
        }),
        200,
        headers: <String, List<String>>{
          Headers.contentTypeHeader: <String>[Headers.jsonContentType],
          'X-Hugo-Message-Id': <String>['01J0SEED0000000000000MSG02'],
        },
      );
    }

    final Object payload;
    if (options.path == '/api/v1/conversations/$seedConversationId/messages') {
      payload = <String, Object?>{'items': messages};
    } else if (options.path == '/api/v1/bots/$seedBotId') {
      payload = <String, Object?>{
        'id': seedBotId,
        'name': 'atlas',
        'approval_mode': 'ask',
        'placement': 'local',
      };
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
    'FL-CHAT integration: owner@acme.test opens /bots/$seedBotId/c/$seedConversationId, sends message with CR-010 selection, and sees transcript update',
    (WidgetTester tester) async {
      configureIntegrationViewport(tester);

      final tokenStore = createIntegrationTokenStore();
      addTearDown(tokenStore.dispose);
      final cacheDb = HugoCacheDb.inMemory();
      addTearDown(cacheDb.close);

      final chatLocation = HugoRoutes.chatPath(seedBotId, seedConversationId);

      if (isLiveStackIntegration) {
        await tester.pumpWidget(
          ProviderScope(
            overrides: buildLiveStackOverrides(
              initialLocation: chatLocation,
              tokenStore: tokenStore,
              cacheDb: cacheDb,
            ).cast(),
            child: const HugoApp(),
          ),
        );
        await pumpUntilFound(
          tester,
          find.byType(HugoMessageBubble),
        );
        expect(find.byKey(const Key('chat-page')), findsOneWidget);
        expectScreenReady(tester);
        expect(find.byType(HugoMessageBubble), findsAtLeastNWidgets(1));
        return;
      }

      final adapter = _ChatIntegrationAdapter();
      final dio = createHugoDio(
        endpoint: HugoEndpoint.cloud(Uri.parse('https://hugo.localtest.me')),
        tokenStore: tokenStore,
      )..httpClientAdapter = adapter;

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
            initialRouteLocationProvider.overrideWithValue(chatLocation),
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
                    'blob:write',
                    'conversation:read',
                    'conversation:write',
                    'run:write',
                    'approval:answer',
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

      expect(find.byKey(const Key('chat-page')), findsOneWidget);
      expectScreenReady(tester);
      expect(find.text('Atlas ready for instructions.'), findsOneWidget);

      await tester.enterText(
        find.byKey(const Key('composer-input')),
        'Hello atlas',
      );
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('composer-send')));
      await tester.pumpAndSettle();

      expect(adapter.sentMessageBodies, hasLength(1));
      final sent = adapter.sentMessageBodies.single;
      expect(sent['text'], 'Hello atlas');
      expect(sent['blocks'], isA<List<Object?>>());
      expect(sent.containsKey('model_selection'), isFalse);
      expect(sent['selection'], equals(<String, Object?>{'mode': 'cloud'}));
      expect(adapter.sentIdempotencyKeys.single, isNotEmpty);

      expect(find.text('Hello atlas'), findsOneWidget);
    },
  );
}
