// Ticket: UIF-FL-DATA
import 'dart:convert';
import 'dart:io';

import 'package:drift/drift.dart' show driftRuntimeOptions;
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/events.gen.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/data/data.dart';
import 'package:material_ui/material_ui.dart';

/// Restores real `dart:io` loopback sockets when running alongside
/// `TestWidgetsFlutterBinding` (which otherwise stubs every `HttpClient` to 400).
class _LoopbackHttpOverrides extends HttpOverrides {}

/// Minimal chat view bound strictly to [chatSessionProvider] used to verify
/// AC-1 offline rendering and banner visibility.
class _ChatOfflineView extends ConsumerWidget {
  const _ChatOfflineView({required this.conversationId});

  final String conversationId;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final asyncState = ref.watch(chatSessionProvider(conversationId));
    return MaterialApp(
      home: Scaffold(
        body: asyncState.when(
          loading: () => const Text('Loading', key: Key('chat-loading')),
          error: (err, _) => Text('Error: $err', key: Key('chat-error')),
          data: (state) => Column(
            children: <Widget>[
              if (state.isOffline)
                Container(
                  key: const Key('offline-banner'),
                  child: Text(
                    state.offlineBanner ?? RunStreamState.defaultOfflineBanner,
                  ),
                ),
              Expanded(
                child: ListView(
                  children: state.messages
                      .map(
                        (m) => Text(
                          m.plainText,
                          key: Key('chat-msg-${m.id}'),
                        ),
                      )
                      .toList(growable: false),
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}

void main() {
  setUpAll(() {
    driftRuntimeOptions.dontWarnAboutMultipleDatabases = true;
  });

  testWidgets(
    'UIF-FL-DATA AC1 cached messages render and banner says offline when network is down',
    (tester) async {
      final previousOverrides = HttpOverrides.current;
      HttpOverrides.global = _LoopbackHttpOverrides();
      addTearDown(() => HttpOverrides.global = previousOverrides);
      // Phase 1: Start a mock server, hydrate messages into the Drift cache,
      // then shut the server completely down to simulate network loss.
      late HugoCacheDb db;
      late int deadPort;

      await tester.runAsync(() async {
        final server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
        deadPort = server.port;
        server.listen((req) async {
          if (req.uri.path == '/api/v1/conversations/conv_atlas_1/messages') {
            req.response
              ..statusCode = HttpStatus.ok
              ..headers.contentType = ContentType.json
              ..write(
                jsonEncode(<String, Object?>{
                  'items': <Object?>[
                    <String, Object?>{
                      'id': 'msg_1',
                      'conversation_id': 'conv_atlas_1',
                      'role': 'user',
                      'blocks': <Object?>[
                        <String, Object?>{
                          'kind': 'text',
                          'text': 'Status of Acme robotics fleet?',
                        },
                      ],
                      'created_at': '2026-12-12T10:00:00Z',
                    },
                    <String, Object?>{
                      'id': 'msg_2',
                      'conversation_id': 'conv_atlas_1',
                      'role': 'assistant',
                      'blocks': <Object?>[
                        <String, Object?>{
                          'kind': 'text',
                          'text': 'Atlas confirms all bots are green.',
                        },
                      ],
                      'created_at': '2026-12-12T10:00:05Z',
                    },
                  ],
                }),
              );
            await req.response.close();
            return;
          }
          req.response.statusCode = HttpStatus.notFound;
          await req.response.close();
        });

        db = HugoCacheDb.inMemory();
        final seedContainer = ProviderContainer(
          overrides: [
            hugoCacheDbProvider.overrideWithValue(db),
          ],
        );
        seedContainer
            .read(activeAccountIdProvider.notifier)
            .setAccountId('acct_acme');
        seedContainer.read(hugoEndpointProvider.notifier).setEndpoint(
              HugoEndpoint.cloud(Uri.parse('http://127.0.0.1:$deadPort')),
            );

        // Hydrate cache online first.
        final initialSnapshots = await seedContainer
            .read(conversationRepositoryProvider)
            .watchMessages('conv_atlas_1')
            .toList();
        expect(initialSnapshots.last.source, DataSource.network);
        expect(initialSnapshots.last.data, hasLength(2));

        seedContainer.dispose();
        // Shut down the server so the network is completely down.
        await server.close(force: true);
      });

      // Phase 2: Open chat screen while network is down.
      final offlineEndpoint =
          HugoEndpoint.cloud(Uri.parse('http://127.0.0.1:$deadPort'));

      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            hugoCacheDbProvider.overrideWithValue(db),
            chatSessionRealtimeEnabledProvider.overrideWithValue(false),
            hugoDioProvider.overrideWith((ref) {
              final dio = createHugoDio(
                endpoint: offlineEndpoint,
                tokenStore: ref.watch(authTokenStoreProvider),
                eventEmitter: ref.watch(hugoDataEventEmitterProvider),
                connectTimeout: const Duration(milliseconds: 500),
                receiveTimeout: const Duration(milliseconds: 500),
              );
              ref.onDispose(() => dio.close(force: true));
              return dio;
            }),
            activeAccountIdProvider
                .overrideWith(() => _FixedAccountController('acct_acme')),
          ],
          child: const _ChatOfflineView(conversationId: 'conv_atlas_1'),
        ),
      );

      // Let real dart:io SQLite + SocketException complete inside runAsync,
      // pumping frames between polls.
      for (var i = 0; i < 40; i++) {
        await tester.runAsync(
          () => Future<void>.delayed(const Duration(milliseconds: 25)),
        );
        await tester.pump(const Duration(milliseconds: 50));
        if (find.byKey(const Key('offline-banner')).evaluate().isNotEmpty) {
          break;
        }
      }

      expect(find.text('Status of Acme robotics fleet?'), findsOneWidget);
      expect(find.text('Atlas confirms all bots are green.'), findsOneWidget);
      expect(find.byKey(const Key('offline-banner')), findsOneWidget);
      expect(find.textContaining('Offline'), findsOneWidget);

      await tester.pumpWidget(const SizedBox.shrink());
      await tester.pump();
      await tester.runAsync(() => db.close());
    },
  );

  group('Cache-first-then-network repositories against mock HTTP server', () {
    test('emits cache first then network for bots, conversations, messages, and approvals', () async {
      final previousOverrides = HttpOverrides.current;
      HttpOverrides.global = _LoopbackHttpOverrides();
      addTearDown(() => HttpOverrides.global = previousOverrides);
      final capturedIdempotencyKeys = <String, String>{};
      final server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
      addTearDown(() => server.close(force: true));

      server.listen((req) async {
        final idem = req.headers.value('idempotency-key');
        if (idem != null) {
          capturedIdempotencyKeys['${req.method} ${req.uri.path}'] = idem;
        }

        req.response.headers.contentType = ContentType.json;
        if (req.method == 'GET' && req.uri.path == '/api/v1/bots') {
          req.response.write(
            jsonEncode(<String, Object?>{
              'items': <Object?>[
                <String, Object?>{'id': 'bot_atlas', 'name': 'Atlas Fresh'},
                <String, Object?>{'id': 'bot_nova', 'name': 'Nova'},
              ],
              'next_cursor': 'cur_bots_2',
            }),
          );
        } else if (req.method == 'POST' && req.uri.path == '/api/v1/bots') {
          req.response.statusCode = HttpStatus.created;
          req.response.write(
            jsonEncode(<String, Object?>{'id': 'bot_created', 'name': 'Created'}),
          );
        } else if (req.method == 'GET' &&
            req.uri.path == '/api/v1/bots/bot_atlas/conversations') {
          req.response.write(
            jsonEncode(<String, Object?>{
              'items': <Object?>[
                <String, Object?>{
                  'id': 'conv_1',
                  'bot_id': 'bot_atlas',
                  'title': 'Updated conversation',
                },
              ],
            }),
          );
        } else if (req.method == 'GET' && req.uri.path == '/api/v1/approvals') {
          req.response.write(
            jsonEncode(<String, Object?>{
              'items': <Object?>[
                <String, Object?>{
                  'id': 'apr_1',
                  'summary': 'Fresh approval summary',
                  'status': 'pending',
                },
              ],
            }),
          );
        } else if (req.method == 'POST' &&
            req.uri.path == '/api/v1/approvals/apr_1/answer') {
          req.response.write(
            jsonEncode(<String, Object?>{
              'id': 'apr_1',
              'summary': 'Fresh approval summary',
              'status': 'answered',
              'answer': 'allow_once',
            }),
          );
        } else if (req.method == 'POST' &&
            req.uri.path == '/api/v1/conversations/conv_1/messages') {
          req.response.statusCode = HttpStatus.created;
          req.response.write(
            jsonEncode(<String, Object?>{
              'id': 'msg_sent_1',
              'bot_id': 'bot_atlas',
              'created_at': '2026-12-12T12:00:00Z',
            }),
          );
        } else if (req.method == 'GET' && req.uri.path == '/api/v1/bots/bot_403') {
          req.response.statusCode = HttpStatus.forbidden;
          req.response.write(
            jsonEncode(<String, Object?>{
              'type': 'https://hugo.ai/problems/forbidden',
              'title': 'Forbidden',
              'status': 403,
              'code': 'forbidden',
              'detail': 'missing bots.read permission',
            }),
          );
        } else if (req.method == 'POST' && req.uri.path == '/api/v1/auth/logout') {
          req.response.write(jsonEncode(<String, Object?>{'ok': true}));
        } else if (req.method == 'GET' && req.uri.path == '/api/v1/healthz') {
          req.response.write(
            jsonEncode(<String, Object?>{
              'status': 'ok',
              'service': 'hugo-cloud-api',
              'mode': 'cloud',
              'checkedAt': '2026-12-12T00:00:00Z',
              'version': '0.1.0.50.abcdef123',
              'baseVersion': '0.1.0',
              'build': '50',
              'shortHash': 'abcdef123',
              'buildDate': '2026-12-12T00:00:00Z',
              'allUp': true,
              'allVersionMatch': true,
              'totalServices': 1,
              'upServices': 1,
              'matchedServices': 1,
              'services': <Object?>[],
              'runnerd': <Object?>[],
            }),
          );
        } else {
          req.response.statusCode = HttpStatus.notFound;
        }
        await req.response.close();
      });

      final db = HugoCacheDb.inMemory();
      addTearDown(db.close);

      // Seed stale cached records before querying.
      await db.upsertBot(
        Bot(id: 'bot_atlas', name: 'Atlas Cached'),
        accountId: 'acct_acme',
      );
      await db.upsertConversation(
        Conversation(id: 'conv_1', botId: 'bot_atlas', title: 'Cached conv'),
        accountId: 'acct_acme',
      );
      await db.upsertApproval(
        Approval(id: 'apr_1', summary: 'Cached approval', status: 'pending'),
        accountId: 'acct_acme',
      );

      final tokenStore = InMemoryAuthTokenStore(
        const AuthSessionTokens(
          accessToken: 'at_valid',
          refreshToken: 'rt_valid',
          accountId: 'acct_acme',
        ),
      );
      final container = ProviderContainer(
        overrides: [
          hugoCacheDbProvider.overrideWithValue(db),
          authTokenStoreProvider.overrideWithValue(tokenStore),
        ],
      );
      addTearDown(container.dispose);
      container.read(activeAccountIdProvider.notifier).setAccountId('acct_acme');
      container.read(hugoEndpointProvider.notifier).setEndpoint(
            HugoEndpoint.cloud(Uri.parse('http://127.0.0.1:${server.port}')),
          );

      // Bots: cache first, then network.
      final botSnaps = await container.read(botRepositoryProvider).watchBots().toList();
      expect(botSnaps, hasLength(2));
      expect(botSnaps[0].source, DataSource.cache);
      expect(botSnaps[0].data.single.name, 'Atlas Cached');
      expect(botSnaps[1].source, DataSource.network);
      expect(botSnaps[1].data.map((b) => b.name), <String>['Atlas Fresh', 'Nova']);
      expect(botSnaps[1].nextCursor, 'cur_bots_2');

      // Conversations: cache first, then network.
      final convSnaps = await container
          .read(conversationRepositoryProvider)
          .watchConversations('bot_atlas')
          .toList();
      expect(convSnaps, hasLength(2));
      expect(convSnaps[0].source, DataSource.cache);
      expect(convSnaps[0].data.single.title, 'Cached conv');
      expect(convSnaps[1].source, DataSource.network);
      expect(convSnaps[1].data.single.title, 'Updated conversation');

      // Approvals: cache first, then network.
      final aprSnaps =
          await container.read(approvalRepositoryProvider).watchApprovals().toList();
      expect(aprSnaps, hasLength(2));
      expect(aprSnaps[0].source, DataSource.cache);
      expect(aprSnaps[0].data.single.summary, 'Cached approval');
      expect(aprSnaps[1].source, DataSource.network);
      expect(aprSnaps[1].data.single.summary, 'Fresh approval summary');

      // Mutations carry Idempotency-Key and update local cache.
      final created = await container.read(botRepositoryProvider).createBot(
        <String, Object?>{'name': 'Created'},
        idempotencyKey: 'idem_bot_1',
      );
      expect(created.id, 'bot_created');
      expect(capturedIdempotencyKeys['POST /api/v1/bots'], 'idem_bot_1');
      expect(await db.getBot('bot_created', accountId: 'acct_acme'), isNotNull);

      final answered = await container
          .read(approvalRepositoryProvider)
          .answerApproval(
            'apr_1',
            <String, Object?>{'answer': 'allow_once'},
            idempotencyKey: 'idem_apr_1',
          );
      expect(answered.status, 'answered');
      expect(
        capturedIdempotencyKeys['POST /api/v1/approvals/apr_1/answer'],
        'idem_apr_1',
      );
      expect(
        (await db.getApproval('apr_1', accountId: 'acct_acme'))?.answer,
        'allow_once',
      );

      await container.read(conversationRepositoryProvider).sendMessage(
        'conv_1',
        <String, Object?>{
          'role': 'user',
          'blocks': <Object?>[
            const EventMessageBlock(kind: 'text', text: 'Hello Atlas').toJson(),
          ],
        },
        idempotencyKey: 'idem_msg_1',
      );
      expect(
        capturedIdempotencyKeys['POST /api/v1/conversations/conv_1/messages'],
        'idem_msg_1',
      );
      final cachedMsgs = await db.listMessages(
        accountId: 'acct_acme',
        conversationId: 'conv_1',
      );
      expect(cachedMsgs.map((m) => m.id), contains('msg_sent_1'));

      // Authoritative 403 Problem must throw HugoApiException (not offline).
      await expectLater(
        () => container.read(botRepositoryProvider).watchBot('bot_403').toList(),
        throwsA(
          isA<HugoApiException>()
              .having((e) => e.statusCode, 'statusCode', 403)
              .having((e) => e.code, 'code', 'forbidden')
              .having((e) => e.isOffline, 'isOffline', isFalse),
        ),
      );

      // Fleet health returns typed FleetReport.
      final report =
          await container.read(healthRepositoryProvider).getFleetHealth(all: true);
      expect(report.allUp, isTrue);
      expect(report.allVersionMatch, isTrue);

      // Logout clears both token store and tenant Drift cache.
      await container.read(authRepositoryProvider).logout(accountId: 'acct_acme');
      expect(await tokenStore.read(), isNull);
      expect(await db.listBots(accountId: 'acct_acme'), isEmpty);
    });

    test('AUTH-LOGIN-CHOOSER AuthRepository.login preserves 202 ChooserChallenge and completes chooseAccount', () async {
      final previousOverrides = HttpOverrides.current;
      HttpOverrides.global = _LoopbackHttpOverrides();
      addTearDown(() => HttpOverrides.global = previousOverrides);

      final capturedRequests = <String, Map<String, Object?>>{};
      final capturedIdem = <String, String>{};
      final server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
      addTearDown(() => server.close(force: true));

      server.listen((req) async {
        req.response.headers.contentType = ContentType.json;
        final idem = req.headers.value('idempotency-key');
        if (idem != null) {
          capturedIdem['${req.method} ${req.uri.path}'] = idem;
        }
        final rawBody = await utf8.decoder.bind(req).join();
        final decodedBody = rawBody.isEmpty
            ? <String, Object?>{}
            : Map<String, Object?>.from(jsonDecode(rawBody) as Map);
        capturedRequests['${req.method} ${req.uri.path}'] = decodedBody;

        if (req.method == 'POST' && req.uri.path == '/api/v1/auth/login') {
          if (decodedBody['auth_type'] == 'test') {
            req.response.statusCode = HttpStatus.ok;
            req.response.write(
              jsonEncode(<String, Object?>{
                'session_id': '01J00000000000000000000088',
                'account_id': '01J00000000000000000000010',
                'account_slug': 'acme',
                'user_id': '01J00000000000000000000001',
                'access_token': 'at_acme_direct',
                'refresh_token': 'rt_acme_direct',
                'token_type': 'Bearer',
                'expires_in': 900,
              }),
            );
          } else {
            req.response.statusCode = HttpStatus.accepted;
            req.response.write(
              jsonEncode(<String, Object?>{
                'chooser_ticket': 'ct_multi_account_ticket_1',
                'expires_in': 300,
                'expires_at': '2026-12-12T12:05:00Z',
                'accounts': <Object?>[
                  <String, Object?>{
                    'account_id': '01J00000000000000000000010',
                    'account_slug': 'acme',
                    'user_id': '01J00000000000000000000002',
                  },
                  <String, Object?>{
                    'account_id': '01J00000000000000000000020',
                    'account_slug': 'globex',
                    'user_id': '01J00000000000000000000002',
                  },
                ],
              }),
            );
          }
        } else if (req.method == 'POST' &&
            req.uri.path == '/api/v1/auth/choose-account') {
          req.response.statusCode = HttpStatus.ok;
          req.response.write(
            jsonEncode(<String, Object?>{
              'session_id': '01J00000000000000000000099',
              'account_id': '01J00000000000000000000020',
              'account_slug': 'globex',
              'user_id': '01J00000000000000000000002',
              'access_token': 'at_globex_chosen',
              'refresh_token': 'rt_globex_chosen',
              'token_type': 'Bearer',
              'expires_in': 900,
            }),
          );
        } else {
          req.response.statusCode = HttpStatus.notFound;
        }
        await req.response.close();
      });

      final db = HugoCacheDb.inMemory();
      addTearDown(db.close);
      final tokenStore = InMemoryAuthTokenStore();
      final container = ProviderContainer(
        overrides: [
          hugoCacheDbProvider.overrideWithValue(db),
          authTokenStoreProvider.overrideWithValue(tokenStore),
        ],
      );
      addTearDown(container.dispose);
      container.read(hugoEndpointProvider.notifier).setEndpoint(
            HugoEndpoint.cloud(Uri.parse('http://127.0.0.1:${server.port}')),
          );

      final repo = container.read(authRepositoryProvider);
      final challenge = await repo.login(
        <String, Object?>{
          'auth_type': 'sso',
          'idp': 'fake',
          'id_token': 'fake_id_token',
          'nonce': 'nonce_1',
        },
        idempotencyKey: 'idem_login_202',
      );

      expect(challenge['chooser_ticket'], 'ct_multi_account_ticket_1');
      expect(challenge['expires_in'], 300);
      expect(challenge['accounts'], isA<List<Object?>>());
      final accounts = challenge['accounts']! as List<Object?>;
      expect(accounts, hasLength(2));
      expect(
        (accounts[1]! as Map<String, Object?>)['account_slug'],
        'globex',
      );
      expect(capturedIdem['POST /api/v1/auth/login'], 'idem_login_202');
      // 202 ChooserChallenge must NOT store empty/partial tokens yet.
      expect(await tokenStore.read(), isNull);

      final session = await repo.chooseAccount(
        <String, Object?>{
          'chooser_ticket': challenge['chooser_ticket'],
          'account_id': '01J00000000000000000000020',
        },
        idempotencyKey: 'idem_choose_1',
      );
      expect(session['access_token'], 'at_globex_chosen');
      expect(session['account_id'], '01J00000000000000000000020');
      expect(
        capturedRequests['POST /api/v1/auth/choose-account']?['chooser_ticket'],
        'ct_multi_account_ticket_1',
      );
      expect(
        capturedIdem['POST /api/v1/auth/choose-account'],
        'idem_choose_1',
      );

      final stored = await tokenStore.read();
      expect(stored, isNotNull);
      expect(stored!.accessToken, 'at_globex_chosen');
      expect(stored.refreshToken, 'rt_globex_chosen');
      expect(stored.accountId, '01J00000000000000000000020');

      // Single-account 200 OK login also deserializes Session and stores tokens.
      final directSession = await repo.login(
        <String, Object?>{
          'auth_type': 'test',
          'token': 'dev_test_jwt',
        },
        idempotencyKey: 'idem_login_200',
      );
      expect(directSession['access_token'], 'at_acme_direct');
      final storedDirect = await tokenStore.read();
      expect(storedDirect?.accessToken, 'at_acme_direct');
      expect(storedDirect?.accountId, '01J00000000000000000000010');
    });
  });
}

class _FixedAccountController extends ActiveAccountIdController {
  _FixedAccountController(this._id);
  final String _id;

  @override
  String build() => _id;
}
