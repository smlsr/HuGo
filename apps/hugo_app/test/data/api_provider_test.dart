// Ticket: UIF-FL-DATA
import 'dart:convert';
import 'dart:io';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_app/data/data.dart';

void main() {
  group('HugoEndpoint resolution and UDS transport', () {
    test('selects local hugod Unix domain socket when present and routes HugoApi over UDS', () async {
      final tempDir = Directory.systemTemp.createTempSync('hugo_uds_test_');
      addTearDown(() => tempDir.deleteSync(recursive: true));

      final socketPath = '${tempDir.path}/hugod.sock';
      String? capturedAuth;
      String? capturedRequestId;

      final server = await HttpServer.bind(
        InternetAddress(socketPath, type: InternetAddressType.unix),
        0,
      );
      addTearDown(() => server.close(force: true));

      server.listen((req) async {
        capturedAuth = req.headers.value(HttpHeaders.authorizationHeader);
        capturedRequestId = req.headers.value('x-request-id');
        req.response
          ..statusCode = HttpStatus.ok
          ..headers.contentType = ContentType.json
          ..write(
            jsonEncode(<String, Object?>{
              'items': <Object?>[
                <String, Object?>{'id': 'bot_atlas', 'name': 'Atlas'},
              ],
            }),
          );
        await req.response.close();
      });

      final endpoint = await resolveHugoEndpoint(
        socketPathOverride: socketPath,
        cloudBaseUri: Uri.parse('https://hugo.localtest.me'),
      );
      expect(endpoint.mode, HugoEndpointMode.localSocket);
      expect(endpoint.unixSocketPath, socketPath);
      expect(endpoint.wsUri.path, '/api/v1/events');

      final container = ProviderContainer(
        overrides: [
          localTokenReaderProvider.overrideWithValue(
            () async => 'hugo_local_test_install_token',
          ),
        ],
      );
      addTearDown(container.dispose);

      container.read(hugoEndpointProvider.notifier).setEndpoint(endpoint);
      final resp = await container.read(hugoApiProvider).getBotsApi().listBots();

      expect(resp.statusCode, HttpStatus.ok);
      expect(resp.data?.items, hasLength(1));
      expect(resp.data?.items.first.id, 'bot_atlas');
      expect(resp.data?.items.first.name, 'Atlas');
      expect(capturedAuth, 'Bearer hugo_local_test_install_token');
      expect(capturedRequestId, isNotNull);
      expect(capturedRequestId, isNotEmpty);
    });

    test('falls back to hugo-cloud when local socket is absent or HUGOD_SOCKET=none', () async {
      final missingPath =
          '${Directory.systemTemp.path}/nonexistent_hugod_${DateTime.now().microsecondsSinceEpoch}.sock';
      final endpointMissing = await resolveHugoEndpoint(
        socketPathOverride: missingPath,
        cloudBaseUri: Uri.parse('https://hugo.localtest.me'),
      );
      expect(endpointMissing.mode, HugoEndpointMode.cloud);
      expect(endpointMissing.baseUri.toString(), 'https://hugo.localtest.me');
      expect(
        endpointMissing.wsUri.toString(),
        'wss://hugo.localtest.me/api/v1/events',
      );

      final socketNone = defaultHugodSocketPath(
        env: const <String, String>{'HUGOD_SOCKET': 'none'},
        supportsUnixSockets: true,
      );
      expect(socketNone, isNull);
    });
  });

  group('HugoAuthInterceptor single-flight refresh and secret redaction', () {
    test('coalesces concurrent 401 responses into one refreshSession call and retries all requests', () async {
      var refreshCalls = 0;
      var botsCallsWithFreshToken = 0;
      String? publicAuthHeader;

      final server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
      addTearDown(() => server.close(force: true));

      server.listen((req) async {
        final path = req.uri.path;
        if (path == '/api/v1/auth/refresh') {
          refreshCalls++;
          final rawBody = await utf8.decoder.bind(req).join();
          final body = jsonDecode(rawBody) as Map<String, dynamic>;
          expect(body['refresh_token'], 'rt_initial_secret');
          // Small delay so all 5 concurrent 401s coalesce onto one refresh.
          await Future<void>.delayed(const Duration(milliseconds: 40));
          req.response
            ..statusCode = HttpStatus.ok
            ..headers.contentType = ContentType.json
            ..write(
              jsonEncode(<String, Object?>{
                'access_token': 'at_rotated_secret',
                'refresh_token': 'rt_rotated_secret',
                'expires_in': 900,
                'account_id': 'acct_acme',
              }),
            );
          await req.response.close();
          return;
        }

        if (path == '/api/v1/healthz') {
          publicAuthHeader = req.headers.value(HttpHeaders.authorizationHeader);
          req.response
            ..statusCode = HttpStatus.ok
            ..headers.contentType = ContentType.json
            ..write(
              jsonEncode(<String, Object?>{
                'status': 'ok',
                'service': 'hugo-cloud-api',
                'mode': 'cloud',
                'checkedAt': '2026-12-12T00:00:00Z',
                'version': '0.1.0.1.abcdef123',
                'baseVersion': '0.1.0',
                'build': '1',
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
          await req.response.close();
          return;
        }

        if (path == '/api/v1/bots') {
          final auth = req.headers.value(HttpHeaders.authorizationHeader);
          if (auth == 'Bearer at_expired_secret') {
            req.response
              ..statusCode = HttpStatus.unauthorized
              ..headers.contentType = ContentType.json
              ..write(
                jsonEncode(<String, Object?>{
                  'type': 'https://hugo.ai/problems/unauthorized',
                  'title': 'Unauthorized',
                  'status': 401,
                  'code': 'unauthorized',
                }),
              );
            await req.response.close();
            return;
          }
          if (auth == 'Bearer at_rotated_secret') {
            botsCallsWithFreshToken++;
            req.response
              ..statusCode = HttpStatus.ok
              ..headers.contentType = ContentType.json
              ..write(
                jsonEncode(<String, Object?>{
                  'items': <Object?>[
                    <String, Object?>{'id': 'bot_atlas', 'name': 'Atlas'},
                  ],
                }),
              );
            await req.response.close();
            return;
          }
        }

        req.response.statusCode = HttpStatus.notFound;
        await req.response.close();
      });

      final tokenStore = InMemoryAuthTokenStore(
        const AuthSessionTokens(
          accessToken: 'at_expired_secret',
          refreshToken: 'rt_initial_secret',
          accountId: 'acct_acme',
        ),
      );
      final logger = MemoryHugoDataLogger();
      final container = ProviderContainer(
        overrides: [
          authTokenStoreProvider.overrideWithValue(tokenStore),
          hugoDataLoggerProvider.overrideWithValue(logger),
        ],
      );
      addTearDown(container.dispose);

      container.read(hugoEndpointProvider.notifier).setEndpoint(
            HugoEndpoint.cloud(
              Uri.parse('http://127.0.0.1:${server.port}'),
            ),
          );

      final api = container.read(hugoApiProvider);

      // Public route must not send stale bearer token.
      final health = await api.getHealthApi().getFleetHealth();
      expect(health.statusCode, HttpStatus.ok);
      expect(publicAuthHeader, isNull);

      // Fire 5 concurrent authenticated requests that all hit 401.
      final results = await Future.wait(
        List.generate(5, (_) => api.getBotsApi().listBots()),
      );

      expect(refreshCalls, 1);
      expect(botsCallsWithFreshToken, 5);
      for (final resp in results) {
        expect(resp.statusCode, HttpStatus.ok);
        expect(resp.data?.items.first.id, 'bot_atlas');
      }

      final updated = await tokenStore.read();
      expect(updated?.accessToken, 'at_rotated_secret');
      expect(updated?.refreshToken, 'rt_rotated_secret');

      // Verify zero secret tokens ever appeared in structured logs or toString().
      expect(updated.toString(), isNot(contains('at_rotated_secret')));
      expect(updated.toString(), isNot(contains('rt_rotated_secret')));
      final serializedLogs = jsonEncode(
        logger.records.map((r) => r.toJson()).toList(),
      );
      expect(serializedLogs, contains('auth_refresh_succeeded'));
      expect(serializedLogs, isNot(contains('at_expired_secret')));
      expect(serializedLogs, isNot(contains('at_rotated_secret')));
      expect(serializedLogs, isNot(contains('rt_initial_secret')));
      expect(serializedLogs, isNot(contains('rt_rotated_secret')));
    });

    test('clears tokens and signals session expiry when refresh fails without logging secrets or email', () async {
      final server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
      addTearDown(() => server.close(force: true));

      server.listen((req) async {
        req.response
          ..statusCode = HttpStatus.unauthorized
          ..headers.contentType = ContentType.json
          ..write(
            jsonEncode(<String, Object?>{
              'type': 'https://hugo.ai/problems/unauthorized',
              'title': 'Unauthorized',
              'status': 401,
              'code': 'refresh_revoked',
            }),
          );
        await req.response.close();
      });

      final tokenStore = InMemoryAuthTokenStore(
        const AuthSessionTokens(
          accessToken: 'at_secret_owner_token',
          refreshToken: 'rt_revoked_secret_token',
          accountId: 'acct_acme',
        ),
      );
      final logger = MemoryHugoDataLogger();
      final container = ProviderContainer(
        overrides: [
          authTokenStoreProvider.overrideWithValue(tokenStore),
          hugoDataLoggerProvider.overrideWithValue(logger),
        ],
      );
      addTearDown(container.dispose);

      container.read(hugoEndpointProvider.notifier).setEndpoint(
            HugoEndpoint.cloud(
              Uri.parse('http://127.0.0.1:${server.port}'),
            ),
          );

      await expectLater(
        () => container.read(hugoApiProvider).getBotsApi().listBots(),
        throwsA(isA<DioException>()),
      );

      expect(await tokenStore.read(), isNull);
      expect(container.read(sessionExpiredCounterProvider), 1);

      final serializedLogs = jsonEncode(
        logger.records.map((r) => r.toJson()).toList(),
      );
      expect(serializedLogs, contains('auth_refresh_failed'));
      expect(serializedLogs, isNot(contains('at_secret_owner_token')));
      expect(serializedLogs, isNot(contains('rt_revoked_secret_token')));
      expect(serializedLogs, isNot(contains('owner@acme.test')));
    });
  });
}
