// Ticket: FL-MODELS
import 'dart:io';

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

bool get _isLiveStack =>
    const bool.fromEnvironment('INTEGRATION_LIVE') ||
    Platform.environment['INTEGRATION_LIVE'] == '1';

class _LiveEndpointController extends HugoEndpointController {
  _LiveEndpointController(this._baseUri);
  final Uri _baseUri;

  @override
  HugoEndpoint build() => HugoEndpoint.cloud(_baseUri);
}

class _FakeIntegrationModelsDataSource implements ModelsDataSource {
  final List<ApiKey> _apiKeys = <ApiKey>[];
  final List<Credential> _credentials = <Credential>[];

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
  Future<Map<String, Object?>?> getBalance() async => const <String, Object?>{
        'balance_micros': 100000000,
        'reserved_micros': 0,
        'available_micros': 100000000,
        'currency': 'USD',
      };

  @override
  Future<List<ApiKey>> listApiKeys() async =>
      List<ApiKey>.unmodifiable(_apiKeys);

  @override
  Future<ApiKeyCreated> createApiKey(
    CreateApiKeyRequest request, {
    String? idempotencyKey,
  }) async {
    final created = ApiKeyCreated(
      id: 'key_int_${_apiKeys.length + 1}',
      name: request.name ?? 'Integration Key',
      scopes: request.scopes ?? const <String>['inference:use'],
      key: 'hugo_sk_int_once',
      createdAt: DateTime.utc(2026, 12, 12),
    );
    _apiKeys.insert(
      0,
      ApiKey(
        id: created.id,
        name: created.name,
        scopes: created.scopes,
        createdAt: created.createdAt,
      ),
    );
    return created;
  }

  @override
  Future<void> revokeApiKey(String keyId, {String? idempotencyKey}) async {
    final idx = _apiKeys.indexWhere((k) => k.id == keyId);
    if (idx != -1) {
      _apiKeys[idx] = _apiKeys[idx].copyWith(
        revokedAt: DateTime.utc(2026, 12, 12, 1),
      );
    }
  }

  @override
  Future<List<Credential>> listEngineCredentials() async =>
      List<Credential>.unmodifiable(_credentials);

  @override
  Future<Credential> saveEngineCredential(
    CreateCredentialRequest request, {
    String? idempotencyKey,
  }) async {
    final cred = Credential(
      id: 'cred_int_${_credentials.length + 1}',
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
    _credentials.add(cred);
    return cred;
  }

  @override
  Future<Credential> rotateEngineCredential(
    String credentialId,
    RotateCredentialRequest request, {
    String? idempotencyKey,
  }) async {
    final idx = _credentials.indexWhere((c) => c.id == credentialId);
    final updated = _credentials[idx].copyWith(
      version: _credentials[idx].version + 1,
      rotatedAt: DateTime.utc(2026, 12, 12, 1),
    );
    _credentials[idx] = updated;
    return updated;
  }
}

void main() {
  IntegrationTestWidgetsFlutterBinding.ensureInitialized();

  testWidgets(
    'FL-MODELS integration: signed-in owner loads /models, connects & rotates engine key, toggles Google mode, creates & revokes API key, and navigates to /models/profiles (S38)',
    (WidgetTester tester) async {
      tester.view.physicalSize = const Size(1280, 900);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(() {
        tester.view.resetPhysicalSize();
        tester.view.resetDevicePixelRatio();
      });

      final baseUrl = Platform.environment['HUGO_BASE_URL'] ??
          const String.fromEnvironment(
            'HUGO_BASE_URL',
            defaultValue: 'https://hugo.localtest.me',
          );
      final tokenStore = InMemoryAuthTokenStore(
        AuthSessionTokens(
          accessToken: Platform.environment['HUGO_ACCESS_TOKEN'] ?? 'tok_owner',
          accountId: Platform.environment['HUGO_ACCOUNT_ID'] ?? 'acct_acme',
        ),
      );
      addTearDown(tokenStore.dispose);

      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            buildInfoProvider.overrideWithValue(_buildInfo),
            authTokenStoreProvider.overrideWithValue(tokenStore),
            initialRouteLocationProvider.overrideWithValue(HugoRoutes.models),
            if (_isLiveStack)
              hugoEndpointProvider.overrideWith(
                () => _LiveEndpointController(Uri.parse(baseUrl)),
              )
            else ...[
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
                      'model_profile:read',
                      'model_policy:read',
                    ],
                  },
                ),
              ),
            ],
          ],
          child: const HugoApp(),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('models-page')), findsOneWidget);

      if (!_isLiveStack) {
        expect(find.text('Grok 4'), findsOneWidget);
        expect(find.textContaining('cloud:xai/grok-4'), findsOneWidget);
        expect(find.textContaining('\$100.00 USD'), findsOneWidget);

        await tester.enterText(
          find.byKey(const Key('engine-key-input')),
          'xai-integration-secret',
        );
        await tester.tap(find.byKey(const Key('engine-add-key')));
        await tester.pumpAndSettle();
        expect(find.text('Connected'), findsWidgets);

        await tester.enterText(
          find.byKey(const Key('engine-key-input')),
          'xai-integration-rotated',
        );
        await tester.tap(find.byKey(const Key('engine-add-key')));
        await tester.pumpAndSettle();
        expect(find.text('Connected'), findsWidgets);

        await tester.tap(find.byKey(const Key('engine-google-mode-pick')));
        await tester.pumpAndSettle();
        expect(find.text('google_ai_studio'), findsOneWidget);

        await tester.ensureVisible(find.byKey(const Key('apikey-create')));
        await tester.tap(find.byKey(const Key('apikey-create')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('apikey-once-banner')), findsOneWidget);

        await tester.ensureVisible(find.byKey(const Key('apikey-revoke')));
        await tester.tap(find.byKey(const Key('apikey-revoke')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('apikey-once-banner')), findsNothing);
        expect(find.text('Revoked'), findsWidgets);

        await tester.ensureVisible(find.byKey(const Key('models-profiles-tab')));
        await tester.tap(find.byKey(const Key('models-profiles-tab')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('model-profiles-page')), findsOneWidget);
      }
    },
  );
}
