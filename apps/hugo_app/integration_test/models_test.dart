// Ticket: FL-MODELS
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/app.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/router.dart';
import 'package:hugo_app/app/version_footer.dart';
import 'package:hugo_app/data/data.dart';
import 'package:hugo_app/features/models/controller.dart';
import 'package:hugo_app/platform/build_info.dart';
import 'package:material_ui/material_ui.dart';

const UiBuildInfo _buildInfo = UiBuildInfo(
  version: '0.1.0.80.123456789',
  baseVersion: '0.1.0',
  build: '80',
  commit: '1234567890abcdef1234567890abcdef12345678',
  shortHash: '123456789',
  buildDate: '2026-12-12T12:00:00Z',
);

class _FakeIntegrationModelsDataSource implements ModelsDataSource {
  @override
  Future<List<InferenceModel>> listInferenceModels() async => <InferenceModel>[
        InferenceModel(
          id: 'xai/grok-4',
          provider: InferenceModelProviderEnum.xai,
          displayName: 'Grok 4',
          contextWindow: 256000,
          inputPerMtok: 3.0,
          outputPerMtok: 15.0,
          vision: true,
          toolCalls: true,
          costTier: InferenceModelCostTierEnum.flagship,
          enabled: true,
        ),
      ];

  @override
  Future<Map<String, Object?>?> getBalance() async =>
      const <String, Object?>{'balance_usd': 100.0};

  @override
  Future<List<ApiKey>> listApiKeys() async => const <ApiKey>[];

  @override
  Future<ApiKeyCreated> createApiKey(
    CreateApiKeyRequest request, {
    String? idempotencyKey,
  }) async =>
      ApiKeyCreated(
        id: 'key_int_1',
        name: request.name ?? 'Integration Key',
        scopes: request.scopes ?? const <String>['inference:use'],
        key: 'hugo_sk_int_once',
        createdAt: DateTime.utc(2026, 12, 12),
      );

  @override
  Future<void> revokeApiKey(String keyId, {String? idempotencyKey}) async {}

  @override
  Future<List<Credential>> listEngineCredentials() async =>
      const <Credential>[];

  @override
  Future<Credential> saveEngineCredential(
    CreateCredentialRequest request, {
    String? idempotencyKey,
  }) async =>
      Credential(
        id: 'cred_int_1',
        scope: request.scope ?? CredentialScope.account,
        kind: request.kind,
        name: request.name,
        sitePatterns: const <String>[],
        keyVersion: 'v1',
        allowedTools: const <String>[],
        allowedBotIds: const <String>[],
        createdBy: 'owner@acme.test',
        version: 1,
        createdAt: DateTime.utc(2026, 12, 12),
      );
}

void main() {
  testWidgets(
    'FL-MODELS integration: signed-in owner loads /models, sees Grok 4 (xAI) + cloud: ref, and navigates to /models/profiles (S38)',
    (WidgetTester tester) async {
      tester.view.physicalSize = const Size(1280, 900);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(() {
        tester.view.resetPhysicalSize();
        tester.view.resetDevicePixelRatio();
      });

      final tokenStore = InMemoryAuthTokenStore(
        const AuthSessionTokens(
          accessToken: 'tok_owner',
          accountId: 'acct_acme',
        ),
      );
      addTearDown(tokenStore.dispose);

      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            buildInfoProvider.overrideWithValue(_buildInfo),
            authTokenStoreProvider.overrideWithValue(tokenStore),
            initialRouteLocationProvider.overrideWithValue(HugoRoutes.models),
            modelsDataSourceProvider.overrideWithValue(
              _FakeIntegrationModelsDataSource(),
            ),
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
              (ref) async => ShellPermissions.fromPayload(
                const <String, Object?>{
                  'permissions': <String>[
                    'inference:use',
                    'credential:write',
                    'credential:admin',
                    'api_key:admin',
                    'billing:read',
                  ],
                },
              ),
            ),
          ],
          child: const HugoApp(),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('models-page')), findsOneWidget);
      expect(find.text('Grok 4'), findsOneWidget);
      expect(find.textContaining('cloud:xai/grok-4'), findsOneWidget);

      await tester.tap(find.byKey(const Key('models-profiles-tab')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('model-profiles-page')), findsOneWidget);
    },
  );
}
