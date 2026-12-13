// Ticket: FL-AUDIT
import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/events.gen.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/app.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/router.dart';
import 'package:hugo_app/app/version_footer.dart';
import 'package:hugo_app/data/data.dart';
import 'package:hugo_app/features/audit/audit.dart';
import 'package:hugo_app/platform/build_info.dart';
import 'package:integration_test/integration_test.dart';
import 'package:material_ui/material_ui.dart';

const UiBuildInfo _buildInfo = UiBuildInfo(
  version: '0.1.0.80.123456789',
  baseVersion: '0.1.0',
  build: '80',
  commit: '1234567890abcdef1234567890abcdef12345678',
  shortHash: '123456789',
  buildDate: '2026-12-12T12:00:00Z',
);

Uri? _resolveLiveBaseUrl(Uri? override) {
  if (override != null) return override;
  const fromDefine = String.fromEnvironment('HUGO_BASE_URL');
  if (fromDefine.trim().isNotEmpty) return Uri.parse(fromDefine.trim());
  final fromEnv = Platform.environment['HUGO_BASE_URL']?.trim() ?? '';
  if (fromEnv.isNotEmpty) return Uri.parse(fromEnv);
  final liveFlag = Platform.environment['INTEGRATION_LIVE']?.trim() ?? '';
  if (liveFlag == '1' || liveFlag.toLowerCase() == 'true') {
    return Uri.parse('https://hugo.localtest.me');
  }
  return null;
}

class _AuditWireAdapter implements HttpClientAdapter {
  _AuditWireAdapter(this.events);

  final List<AuditEvent> events;
  final List<Uri> recordedUris = <Uri>[];

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    recordedUris.add(options.uri);
    final path = options.uri.path;

    if (path == '/api/v1/audit/events') {
      final outcome = options.queryParameters['outcome']?.toString();
      final filtered = events.where((e) {
        if (outcome != null && outcome.isNotEmpty && e.outcome != outcome) {
          return false;
        }
        return true;
      }).toList(growable: false);

      final body = jsonEncode(<String, Object?>{
        'items': filtered.map((e) => e.toJson()).toList(growable: false),
      });
      return ResponseBody.fromString(
        body,
        200,
        headers: const <String, List<String>>{
          Headers.contentTypeHeader: <String>[Headers.jsonContentType],
        },
      );
    }

    if (path == '/api/v1/audit/export') {
      const csv =
          'id,action,outcome,actor\naud_01,bot.send_message,allow,owner@acme.test\n';
      return ResponseBody.fromString(
        csv,
        200,
        headers: const <String, List<String>>{
          Headers.contentTypeHeader: <String>['text/csv; charset=utf-8'],
        },
      );
    }

    return ResponseBody.fromString('{}', 404);
  }

  @override
  void close({bool force = false}) {}
}

void registerAuditIntegrationTests({Uri? liveBaseUrl}) {
  testWidgets(
    'FL-AUDIT integration: signed-in /audit filters, exports CSV, and reloads on AuditAppendedEvent via real HugoApi',
    (WidgetTester tester) async {
      tester.view.physicalSize = const Size(1280, 800);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.resetPhysicalSize);
      addTearDown(tester.view.resetDevicePixelRatio);

      final resolvedLive = _resolveLiveBaseUrl(liveBaseUrl);
      if (resolvedLive != null) {
        final accessToken = Platform.environment['HUGO_ACCESS_TOKEN'] ?? '';
        final refreshToken = Platform.environment['HUGO_REFRESH_TOKEN'] ?? '';
        final accountId = Platform.environment['HUGO_ACCOUNT_ID'] ?? 'acct_acme';
        final tokenStore = InMemoryAuthTokenStore(
          accessToken.isNotEmpty
              ? AuthSessionTokens(
                  accessToken: accessToken,
                  refreshToken: refreshToken,
                  accountId: accountId,
                )
              : null,
        );
        addTearDown(tokenStore.dispose);
        final dio = Dio(
          BaseOptions(
            baseUrl: resolvedLive.toString(),
            headers: <String, Object?>{
              if (accessToken.isNotEmpty) 'Authorization': 'Bearer $accessToken',
              if (accountId.isNotEmpty) 'X-Hugo-Account': accountId,
            },
          ),
        );
        final api = HugoApi(dio: dio);

        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              authTokenStoreProvider.overrideWithValue(tokenStore),
              hugoApiProvider.overrideWithValue(api),
              initialRouteLocationProvider.overrideWithValue(HugoRoutes.audit),
            ],
            child: const HugoApp(),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('audit-page')), findsOneWidget);
        return;
      }

      final wire = _AuditWireAdapter(<AuditEvent>[
        AuditEvent(
          id: 'aud_01',
          at: DateTime.utc(2026, 12, 12, 12, 0),
          actor: 'user:owner@acme.test',
          botId: 'bot_atlas',
          action: 'bot.send_message',
          outcome: 'allow',
          target: 'bot_atlas',
          kind: 'policy',
        ),
        AuditEvent(
          id: 'aud_02',
          at: DateTime.utc(2026, 12, 12, 11, 55),
          actor: 'user:member@acme.test',
          botId: 'bot_atlas',
          action: 'credential.revoke',
          outcome: 'deny',
          target: 'cred_github',
          kind: 'vault',
        ),
      ]);

      final dio = Dio(BaseOptions(baseUrl: 'https://hugo.localtest.me'))
        ..httpClientAdapter = wire;
      final api = HugoApi(dio: dio);

      final tokenStore = InMemoryAuthTokenStore(
        const AuthSessionTokens(
          accessToken: 'tok_int_audit',
          refreshToken: 'ref_int_audit',
          accountId: 'acct_acme',
        ),
      );
      addTearDown(tokenStore.dispose);

      final eventController = StreamController<HugoEvent>.broadcast();
      addTearDown(eventController.close);

      String? exportedCsv;

      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            buildInfoProvider.overrideWithValue(_buildInfo),
            authTokenStoreProvider.overrideWithValue(tokenStore),
            hugoApiProvider.overrideWithValue(api),
            initialRouteLocationProvider.overrideWithValue(HugoRoutes.audit),
            fleetVersionCheckIntervalProvider.overrideWithValue(Duration.zero),
            fleetVersionFetcherProvider.overrideWithValue(
              () async => FleetReport(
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
              ),
            ),
            shellPermissionsProvider.overrideWith(
              (ref) async => ShellPermissions.fromPairs(
                const <PermissionRequirement>[
                  PermissionRequirement('audit', 'read'),
                  PermissionRequirement('self', 'read'),
                ],
              ),
            ),
            allEventsProvider.overrideWith((ref) => eventController.stream),
            auditExportSaverProvider.overrideWithValue(
              (String filename, String csv) async {
                exportedCsv = csv;
                return filename;
              },
            ),
          ],
          child: const HugoApp(),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('audit-page')), findsOneWidget);
      expect(find.byKey(const Key('audit-row-aud_01')), findsOneWidget);
      expect(find.byKey(const Key('audit-row-aud_02')), findsOneWidget);

      await tester.tap(find.byKey(const Key('audit-outcome-deny')));
      await tester.pump();
      await tester.tap(find.byKey(const Key('audit-filter')));
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('audit-row-aud_02')), findsOneWidget);
      expect(find.byKey(const Key('audit-row-aud_01')), findsNothing);
      expect(
        wire.recordedUris.any(
          (u) =>
              u.path == '/api/v1/audit/events' &&
              u.queryParameters['outcome'] == 'deny',
        ),
        isTrue,
      );

      await tester.tap(find.byKey(const Key('audit-export')));
      await tester.pumpAndSettle();
      expect(exportedCsv, contains('bot.send_message'));
      expect(
        wire.recordedUris.any((u) => u.path == '/api/v1/audit/export'),
        isTrue,
      );

      wire.events.insert(
        0,
        AuditEvent(
          id: 'aud_03_live',
          at: DateTime.utc(2026, 12, 12, 12, 5),
          actor: 'user:owner@acme.test',
          botId: 'bot_atlas',
          action: 'policy.evaluate',
          outcome: 'deny',
          target: 'bot_atlas',
          kind: 'policy',
        ),
      );
      eventController.add(
        AuditAppendedEvent(
          seq: 1,
          fence: 1,
          at: DateTime.utc(2026, 12, 12, 12, 5),
          accountId: 'acct_acme',
          deviceId: 'dev_host_01',
          data: const AuditAppendedData(
            id: 'aud_03_live',
            action: 'policy.evaluate',
            outcome: 'deny',
            actor: 'user:owner@acme.test',
            kind: 'policy',
            target: 'bot_atlas',
          ),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('audit-row-aud_03_live')), findsOneWidget);
    },
  );
}

void main() {
  IntegrationTestWidgetsFlutterBinding.ensureInitialized();
  registerAuditIntegrationTests();
}
