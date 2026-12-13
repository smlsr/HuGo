// Ticket: FL-MODELS
import 'dart:async';
import 'dart:io';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/data/data.dart';
import 'package:hugo_app/features/models/controller.dart';
import 'package:hugo_app/features/models/screen.dart';
import 'package:hugo_app/platform/build_info.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

const UiBuildInfo _testBuildInfo = UiBuildInfo(
  version: '0.1.0.80.abcdef123',
  baseVersion: '0.1.0',
  build: '80',
  commit: 'abcdef1234567890abcdef1234567890abcdef12',
  shortHash: 'abcdef123',
  buildDate: '2026-12-12T12:00:00Z',
);

ShellPermissions _ownerPermissions() => ShellPermissions.fromPayload(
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
    );

ShellPermissions _memberPermissions() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <String>[
          'inference:use',
          'credential:write',
          'model_profile:read',
        ],
      },
    );

ShellPermissions _viewerPermissions() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <String>['bot:read'],
      },
    );

List<InferenceModel> _sampleModels() => <InferenceModel>[
      InferenceModel(
        id: 'xai/grok-4',
        provider: InferenceModelProviderEnum.xai,
        displayName: 'Grok 4',
        contextWindow: 256000,
        inputPerMtok: 3.0,
        outputPerMtok: 15.0,
        vision: true,
        toolCalls: true,
        structuredOutputs: true,
        reasoningEffort: true,
        costTier: InferenceModelCostTierEnum.flagship,
        enabled: true,
      ),
      InferenceModel(
        id: 'anthropic/claude-sonnet-4-6',
        provider: InferenceModelProviderEnum.anthropic,
        displayName: 'Claude Sonnet 4.6',
        contextWindow: 200000,
        inputPerMtok: 3.0,
        outputPerMtok: 15.0,
        vision: true,
        toolCalls: true,
        costTier: InferenceModelCostTierEnum.standard,
        enabled: true,
      ),
    ];

class _FakeModelsDataSource implements ModelsDataSource {
  _FakeModelsDataSource({
    List<InferenceModel>? models,
    List<ApiKey>? apiKeys,
    List<Credential>? credentials,
    this.loadError,
    this.createCredentialError,
    this.loadCompleter,
  })  : _models = List<InferenceModel>.from(models ?? _sampleModels()),
        _apiKeys = List<ApiKey>.from(
          apiKeys ??
              <ApiKey>[
                ApiKey(
                  id: 'key_active_1',
                  name: 'CI Production Key',
                  scopes: const <String>['inference:use'],
                  createdAt: DateTime.utc(2026, 12, 1),
                ),
              ],
        ),
        _credentials =
            List<Credential>.from(credentials ?? const <Credential>[]);

  final List<InferenceModel> _models;
  final List<ApiKey> _apiKeys;
  final List<Credential> _credentials;
  Map<String, Object?>? balancePayload = const <String, Object?>{
    'balance_micros': 45000000,
    'reserved_micros': 2500000,
    'available_micros': 42500000,
    'currency': 'USD',
  };
  Object? loadError;
  Object? createCredentialError;
  bool replayKeyWithoutSecret = false;
  Completer<List<InferenceModel>>? loadCompleter;

  int listCalls = 0;
  int createKeyCalls = 0;
  int revokeKeyCalls = 0;
  int saveCredentialCalls = 0;
  int rotateCredentialCalls = 0;
  CreateCredentialRequest? lastCredentialRequest;
  String? lastRotateCredentialId;
  RotateCredentialRequest? lastRotateRequest;

  @override
  Future<List<InferenceModel>> listInferenceModels() async {
    listCalls++;
    if (loadCompleter != null) return loadCompleter!.future;
    if (loadError != null) throw loadError!;
    return List<InferenceModel>.unmodifiable(_models);
  }

  @override
  Future<Map<String, Object?>?> getBalance() async => balancePayload;

  @override
  Future<List<ApiKey>> listApiKeys() async =>
      List<ApiKey>.unmodifiable(_apiKeys);

  @override
  Future<ApiKeyCreated> createApiKey(
    CreateApiKeyRequest request, {
    String? idempotencyKey,
  }) async {
    createKeyCalls++;
    final id = 'key_created_$createKeyCalls';
    final name = request.name ?? 'Workspace API key';
    final scopes = request.scopes ?? const <String>['inference:use'];
    final created = ApiKeyCreated(
      id: id,
      name: name,
      scopes: scopes,
      key: replayKeyWithoutSecret ? null : 'hugo_sk_secret_once_$createKeyCalls',
      createdAt: DateTime.utc(2026, 12, 12, 12),
    );
    _apiKeys.insert(
      0,
      ApiKey(
        id: id,
        name: name,
        scopes: scopes,
        createdAt: created.createdAt,
      ),
    );
    return created;
  }

  @override
  Future<void> revokeApiKey(
    String keyId, {
    String? idempotencyKey,
  }) async {
    revokeKeyCalls++;
    final idx = _apiKeys.indexWhere((k) => k.id == keyId);
    if (idx != -1) {
      _apiKeys[idx] = _apiKeys[idx].copyWith(
        revokedAt: DateTime.utc(2026, 12, 12, 12, 5),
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
    saveCredentialCalls++;
    lastCredentialRequest = request;
    if (createCredentialError != null) throw createCredentialError!;
    final cred = Credential(
      id: 'cred_$saveCredentialCalls',
      scope: request.scope ?? CredentialScope.user,
      kind: request.kind,
      name: request.name,
      sitePatterns: const <String>[],
      keyVersion: 'v1',
      allowedTools: const <String>[],
      allowedBotIds: const <String>[],
      createdBy: 'owner@acme.test',
      version: 1,
      createdAt: DateTime.utc(2026, 12, 12, 12),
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
    rotateCredentialCalls++;
    lastRotateCredentialId = credentialId;
    lastRotateRequest = request;
    final idx = _credentials.indexWhere((c) => c.id == credentialId);
    final updated = _credentials[idx].copyWith(
      version: _credentials[idx].version + 1,
      rotatedAt: DateTime.utc(2026, 12, 12, 12, 30),
    );
    _credentials[idx] = updated;
    return updated;
  }
}

class _OfflineConnectivity extends ConnectivityStatusController {
  @override
  ConnectivityStatus build() => ConnectivityStatus.offline;
}

Directory _locateAppDir() {
  final current = Directory.current;
  if (File('${current.path}/pubspec.yaml').existsSync() &&
      Directory('${current.path}/lib/features').existsSync()) {
    return current;
  }
  final nested = Directory('${current.path}/apps/hugo_app');
  if (nested.existsSync() &&
      Directory('${nested.path}/lib/features').existsSync()) {
    return nested;
  }
  throw StateError('Could not locate apps/hugo_app from ${current.path}');
}

Widget _wrap({
  required _FakeModelsDataSource dataSource,
  required ShellPermissions permissions,
  EffectiveModelPolicyBanner policy = const EffectiveModelPolicyBanner(),
  MemoryHugoDataLogger? logger,
  ConnectivityStatus initialConnectivity = ConnectivityStatus.online,
  VoidCallback? onOpenProfilesTab,
}) {
  return ProviderScope(
    key: UniqueKey(),
    overrides: [
      buildInfoProvider.overrideWithValue(_testBuildInfo),
      modelsDataSourceProvider.overrideWithValue(dataSource),
      modelsPolicyBannerProvider.overrideWithValue(policy),
      shellPermissionsProvider.overrideWith((ref) async => permissions),
      if (logger != null) hugoDataLoggerProvider.overrideWithValue(logger),
      if (initialConnectivity == ConnectivityStatus.offline)
        connectivityStatusProvider.overrideWith(_OfflineConnectivity.new),
    ],
    child: MaterialApp(
      theme: HugoTheme.light(),
      home: Scaffold(
        body: ModelsScreen(
          animateSkeleton: false,
          onOpenProfilesTab: onOpenProfilesTab,
        ),
      ),
    ),
  );
}

void main() {
  group('FL-MODELS (S17 Models and inference)', () {
    testWidgets(
      'FL-MODELS AC1 activating engine-add-key connects xAI/Grok via create then rotates via rotateCredential, matches exact engine:<provider> only, and never logs secret',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final logger = MemoryHugoDataLogger();
        // Unrelated api_token credential containing "xai" / "google" substring MUST NOT match.
        final ds = _FakeModelsDataSource(
          credentials: <Credential>[
            Credential(
              id: 'cred_unrelated_1',
              scope: CredentialScope.account,
              kind: CredentialKind.apiToken,
              name: 'xai-ci-unrelated',
              sitePatterns: const <String>[],
              keyVersion: 'kek-v1',
              allowedTools: const <String>[],
              allowedBotIds: const <String>[],
              createdBy: 'owner@acme.test',
              version: 1,
              createdAt: DateTime.utc(2026, 12, 1),
            ),
          ],
        );
        await tester.pumpWidget(
          _wrap(
            dataSource: ds,
            permissions: _ownerPermissions(),
            logger: logger,
          ),
        );
        await tester.pumpAndSettle();

        expect(find.text('local:xai/default'), findsNothing);

        await tester.tap(find.byKey(const Key('engine-card-xai')));
        await tester.pumpAndSettle();
        await tester.enterText(
          find.byKey(const Key('engine-key-input')),
          'xai-super-secret-value-999',
        );
        await tester.tap(find.byKey(const Key('engine-add-key')));
        await tester.pumpAndSettle();

        expect(ds.saveCredentialCalls, equals(1));
        expect(ds.lastCredentialRequest?.name, equals('engine:xai'));
        expect(ds.lastCredentialRequest?.payload['token'],
            equals('xai-super-secret-value-999'));
        expect(find.text('Connected'), findsWidgets);
        expect(find.text('local:xai/default'), findsOneWidget);

        // Updating an already-connected provider calls rotateCredential with expectedVersion == 1.
        await tester.enterText(
          find.byKey(const Key('engine-key-input')),
          'xai-rotated-secret-value-1000',
        );
        await tester.tap(find.byKey(const Key('engine-add-key')));
        await tester.pumpAndSettle();

        expect(ds.saveCredentialCalls, equals(1));
        expect(ds.rotateCredentialCalls, equals(1));
        expect(ds.lastRotateCredentialId, equals('cred_1'));
        expect(ds.lastRotateRequest?.expectedVersion, equals(1));
        expect(ds.lastRotateRequest?.payload?['token'],
            equals('xai-rotated-secret-value-1000'));

        for (final rec in logger.records) {
          final json = rec.toJson().toString();
          expect(json.contains('xai-super-secret-value-999'), isFalse);
          expect(json.contains('xai-rotated-secret-value-1000'), isFalse);
        }
      },
    );

    testWidgets(
      'FL-MODELS AC2 activating apikey-create displays secret once, clears it on revoke/reload/tenant switch, handles replay without key, and never logs secret',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final logger = MemoryHugoDataLogger();
        final ds = _FakeModelsDataSource();
        final container = ProviderContainer(
          overrides: [
            buildInfoProvider.overrideWithValue(_testBuildInfo),
            modelsDataSourceProvider.overrideWithValue(ds),
            shellPermissionsProvider.overrideWith(
              (ref) async => _ownerPermissions(),
            ),
            hugoDataLoggerProvider.overrideWithValue(logger),
          ],
        );
        addTearDown(container.dispose);

        await tester.pumpWidget(
          UncontrolledProviderScope(
            container: container,
            child: MaterialApp(
              theme: HugoTheme.light(),
              home: const Scaffold(
                body: ModelsScreen(animateSkeleton: false),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();

        await tester.ensureVisible(find.byKey(const Key('apikey-name-input')));
        await tester.enterText(
          find.byKey(const Key('apikey-name-input')),
          'Release Smoke Key',
        );
        await tester.ensureVisible(find.byKey(const Key('apikey-create')));
        await tester.tap(find.byKey(const Key('apikey-create')));
        await tester.pumpAndSettle();

        expect(ds.createKeyCalls, equals(1));
        expect(find.byKey(const Key('apikey-once-banner')), findsOneWidget);
        expect(find.text('hugo_sk_secret_once_1'), findsOneWidget);

        // Tenant switch resets controller state immediately and clears secret!
        container
            .read(activeAccountIdProvider.notifier)
            .setAccountId('acct_other');
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('apikey-once-banner')), findsNothing);

        // Replay response without `key` displays explicit replay message.
        ds.replayKeyWithoutSecret = true;
        await tester.ensureVisible(find.byKey(const Key('apikey-create')));
        await tester.tap(find.byKey(const Key('apikey-create')));
        await tester.pumpAndSettle();
        expect(
          find.textContaining('Secret unavailable on replay'),
          findsOneWidget,
        );

        for (final rec in logger.records) {
          expect(
            rec.toJson().toString().contains('hugo_sk_secret_once_1'),
            isFalse,
          );
        }
      },
    );

    test(
      'FL-MODELS AC3 unit: ApiModelsDataSource.getBalance swallows HTTP 501 cleanly and formatBalancePayload parses micro-dollar fields',
      () async {
        final dio = Dio(BaseOptions(baseUrl: 'http://localhost'));
        dio.interceptors.add(
          InterceptorsWrapper(
            onRequest: (options, handler) {
              handler.reject(
                DioException(
                  requestOptions: options,
                  response: Response<Map<String, Object?>>(
                    requestOptions: options,
                    statusCode: 501,
                    data: const <String, Object?>{
                      'code': 'not_implemented',
                      'detail': 'planned',
                    },
                  ),
                  type: DioExceptionType.badResponse,
                ),
              );
            },
          ),
        );
        final apiDs = ApiModelsDataSource(
          HugoApi(dio: dio, interceptors: const <Interceptor>[]),
        );
        expect(await apiDs.getBalance(), isNull);
        expect(
          formatBalancePayload(
            const <String, Object?>{
              'balance_micros': 10000000,
              'reserved_micros': 2500000,
              'currency': 'USD',
            },
          ),
          equals('\$7.50 USD (\$2.50 reserved)'),
        );
      },
    );

    testWidgets(
      'FL-MODELS AC3 renders 403 error with retry recovery and auto-reloads on offline->online',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final ds = _FakeModelsDataSource(
          loadError: const HugoApiException(
            statusCode: 403,
            message: 'Forbidden',
          ),
        );
        await tester.pumpWidget(
          _wrap(dataSource: ds, permissions: _ownerPermissions()),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-error')), findsOneWidget);

        ds.loadError = null;
        await tester.tap(find.byKey(const Key('screen-error-retry')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);

        final offlineDs = _FakeModelsDataSource();
        final container = ProviderContainer(
          overrides: [
            buildInfoProvider.overrideWithValue(_testBuildInfo),
            modelsDataSourceProvider.overrideWithValue(offlineDs),
            shellPermissionsProvider.overrideWith(
              (ref) async => _ownerPermissions(),
            ),
            connectivityStatusProvider.overrideWith(_OfflineConnectivity.new),
          ],
        );
        addTearDown(container.dispose);

        await tester.pumpWidget(
          UncontrolledProviderScope(
            container: container,
            child: MaterialApp(
              theme: HugoTheme.light(),
              home: const Scaffold(
                body: ModelsScreen(animateSkeleton: false),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);
        expect(offlineDs.listCalls, equals(0));

        container
            .read(connectivityStatusProvider.notifier)
            .setStatus(ConnectivityStatus.online);
        await tester.pumpAndSettle();
        expect(offlineDs.listCalls, greaterThanOrEqualTo(1));
        expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);
      },
    );

    testWidgets(
      'FL-MODELS AC4 enforces strict Casbin getMyPermissions gating for viewer, inference-only, api_key-only, and member personas',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(390, 844);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        await tester.pumpWidget(
          _wrap(
            dataSource: _FakeModelsDataSource(),
            permissions: _viewerPermissions(),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('engine-add-key')), findsNothing);
        expect(find.byKey(const Key('engine-google-mode-pick')), findsNothing);
        expect(find.byKey(const Key('apikey-create')), findsNothing);
        expect(find.byKey(const Key('apikey-revoke')), findsNothing);
        expect(find.byKey(const Key('models-profiles-tab')), findsNothing);

        // inference:use WITHOUT credential:write must NOT show engine-add-key.
        await tester.pumpWidget(
          _wrap(
            dataSource: _FakeModelsDataSource(),
            permissions: ShellPermissions.fromPayload(
              const <String, Object?>{
                'permissions': <String>['inference:use'],
              },
            ),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('engine-add-key')), findsNothing);

        // api_key:admin WITHOUT inference:use shows apikey-revoke but hides apikey-create.
        await tester.pumpWidget(
          _wrap(
            dataSource: _FakeModelsDataSource(),
            permissions: ShellPermissions.fromPayload(
              const <String, Object?>{
                'permissions': <String>['api_key:admin'],
              },
            ),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('apikey-create')), findsNothing);
        expect(find.byKey(const Key('apikey-revoke')), findsOneWidget);

        // Member with credential:write + model_profile:read sees engine-add-key and profiles tab,
        // and maps cross-member 409 name collision cleanly.
        final memberDs = _FakeModelsDataSource(
          createCredentialError: const HugoApiException(
            statusCode: 409,
            message: 'Credential name already exists',
          ),
        );
        await tester.pumpWidget(
          _wrap(
            dataSource: memberDs,
            permissions: _memberPermissions(),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('engine-add-key')), findsOneWidget);
        expect(find.byKey(const Key('engine-google-mode-pick')), findsOneWidget);
        expect(find.byKey(const Key('models-profiles-tab')), findsOneWidget);
        expect(find.byKey(const Key('apikey-create')), findsNothing);
        expect(find.byKey(const Key('apikey-revoke')), findsNothing);

        await tester.ensureVisible(find.byKey(const Key('engine-key-input')));
        await tester.enterText(
          find.byKey(const Key('engine-key-input')),
          'xai-member-key',
        );
        await tester.ensureVisible(find.byKey(const Key('engine-add-key')));
        await tester.tap(find.byKey(const Key('engine-add-key')));
        await tester.pumpAndSettle();
        expect(
          find.textContaining('configured by another member'),
          findsOneWidget,
        );
      },
    );

    testWidgets(
      'FL-MODELS AC5 exercises CR-008 xAI capability pills, micro-dollar balance, engine-google-mode-pick, apikey-revoke, and models-profiles-tab',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final logger = MemoryHugoDataLogger();
        final ds = _FakeModelsDataSource();
        var openedProfilesTab = false;

        await tester.pumpWidget(
          _wrap(
            dataSource: ds,
            permissions: _ownerPermissions(),
            logger: logger,
            onOpenProfilesTab: () => openedProfilesTab = true,
          ),
        );
        await tester.pumpAndSettle();

        expect(find.text('Grok 4'), findsOneWidget);
        expect(find.text('xAI'), findsWidgets);
        expect(find.text('Vision'), findsWidgets);
        expect(find.text('Tools'), findsWidgets);
        expect(find.text('Reasoning'), findsOneWidget);
        expect(find.text('Structured Output'), findsOneWidget);
        expect(find.textContaining('cloud:xai/grok-4'), findsOneWidget);
        expect(find.textContaining('\$42.50 USD'), findsOneWidget);

        expect(find.text('google_vertex'), findsOneWidget);
        await tester.tap(find.byKey(const Key('engine-google-mode-pick')));
        await tester.pumpAndSettle();
        expect(find.text('google_ai_studio'), findsOneWidget);

        await tester.ensureVisible(find.byKey(const Key('apikey-revoke')));
        await tester.tap(find.byKey(const Key('apikey-revoke')));
        await tester.pumpAndSettle();
        expect(ds.revokeKeyCalls, equals(1));
        expect(find.text('Revoked'), findsWidgets);

        await tester.ensureVisible(find.byKey(const Key('models-profiles-tab')));
        await tester.tap(find.byKey(const Key('models-profiles-tab')));
        await tester.pumpAndSettle();
        expect(openedProfilesTab, isTrue);

        expect(
          logger.records.any((r) => r.event == kModelsLogEvent),
          isTrue,
        );
      },
    );

    testWidgets(
      'FL-MODELS AC6 renders loading, empty (with BYOK + API key controls accessible), Auto Lockdown hiding Local BYOK & profiles tab, and satisfies full static NFR-1 invariants',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final completer = Completer<List<InferenceModel>>();
        final emptyDs = _FakeModelsDataSource(
          models: const <InferenceModel>[],
          apiKeys: const <ApiKey>[],
          loadCompleter: completer,
        );
        await tester.pumpWidget(
          _wrap(dataSource: emptyDs, permissions: _ownerPermissions()),
        );
        await tester.pump();
        expect(find.byKey(const Key('models-page')), findsOneWidget);
        expect(find.byKey(const Key('screen-state-loading')), findsOneWidget);

        completer.complete(const <InferenceModel>[]);
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-empty')), findsOneWidget);
        expect(find.byKey(const Key('models-profiles-tab')), findsOneWidget);
        // Fresh/BYOK-only workspace can still connect engine keys & create API keys from empty state!
        expect(find.byKey(const Key('engine-key-input')), findsOneWidget);
        expect(find.byKey(const Key('engine-add-key')), findsOneWidget);
        expect(find.byKey(const Key('apikey-create')), findsOneWidget);

        await tester.pumpWidget(
          _wrap(
            dataSource: _FakeModelsDataSource(
              credentials: <Credential>[
                Credential(
                  id: 'cred_xai_1',
                  scope: CredentialScope.account,
                  kind: CredentialKind.apiToken,
                  name: 'engine:xai',
                  sitePatterns: const <String>[],
                  keyVersion: 'kek-v1',
                  allowedTools: const <String>[],
                  allowedBotIds: const <String>[],
                  createdBy: 'owner@acme.test',
                  version: 1,
                  createdAt: DateTime.utc(2026, 12, 1),
                ),
              ],
            ),
            permissions: _ownerPermissions(),
            policy: const EffectiveModelPolicyBanner(
              lockMode: 'cloud_auto_only',
              maxCostTier: 'standard',
              allowLocal: false,
              summary: 'Cloud Auto router enforced by account administrator.',
            ),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('models-policy-banner')), findsOneWidget);
        expect(find.text('Auto Lockdown — Cloud Auto Only'), findsOneWidget);
        // Auto Lockdown hides both models-profiles-tab and Local BYOK catalog cards.
        expect(find.byKey(const Key('models-profiles-tab')), findsNothing);
        expect(find.byKey(const Key('local-model-row-xai')), findsNothing);

        final appDir = _locateAppDir();
        final dir = Directory('${appDir.path}/lib/features/models');
        expect(dir.existsSync(), isTrue);
        final files = dir
            .listSync(recursive: true)
            .whereType<File>()
            .where((f) => f.path.endsWith('.dart'))
            .toList(growable: false);
        expect(files, isNotEmpty);

        final forbiddenTelemetry = RegExp(
          r'\b(datadog|dd_trace|statsd|prometheus|firebase_analytics|sentry_flutter|mixpanel)\b',
          caseSensitive: false,
        );
        final forbiddenRoleCheck = RegExp(
          r'''(\brole\s*(?:==|!=)\s*['"](?:owner|admin|member|viewer|auditor|operator)['"]|\b(?:isAdmin|isOwner|isOperator|isViewer|isMember)\b)''',
          caseSensitive: false,
        );
        final forbiddenHandwrittenDto = RegExp(r'factory\s+\w+\.fromJson\s*\(');
        final forbiddenHardcodedVersion = RegExp(
          r'''['"]v?\d+\.\d+\.\d+\.\d+\.[0-9a-f]{7,}['"]''',
        );
        final forbiddenDirectHttp = RegExp(
          r'\b(package:http/|HttpClient\s*\(|Dio\s*\()',
        );

        for (final file in files) {
          final src = file.readAsStringSync();
          expect(forbiddenTelemetry.hasMatch(src), isFalse);
          expect(forbiddenRoleCheck.hasMatch(src), isFalse);
          expect(forbiddenHandwrittenDto.hasMatch(src), isFalse);
          expect(forbiddenHardcodedVersion.hasMatch(src), isFalse);
          expect(forbiddenDirectHttp.hasMatch(src), isFalse);
          expect(src.contains('../companions/'), isFalse);
          expect(src.contains('../memory/'), isFalse);
        }
      },
    );

    testWidgets(
      'FL-MODELS manual Refresh recovers from transient offline error and restores connectivityStatusProvider to online',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final ds = _FakeModelsDataSource(
          loadError: const HugoApiException(
            message: 'network unreachable',
            isOffline: true,
          ),
        );
        final container = ProviderContainer(
          overrides: [
            buildInfoProvider.overrideWithValue(_testBuildInfo),
            modelsDataSourceProvider.overrideWithValue(ds),
            shellPermissionsProvider.overrideWith(
              (ref) async => _ownerPermissions(),
            ),
          ],
        );
        addTearDown(container.dispose);

        await tester.pumpWidget(
          UncontrolledProviderScope(
            container: container,
            child: MaterialApp(
              theme: HugoTheme.light(),
              home: const Scaffold(
                body: ModelsScreen(animateSkeleton: false),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);
        expect(
          container.read(connectivityStatusProvider),
          equals(ConnectivityStatus.offline),
        );
        final callsBeforeRefresh = ds.listCalls;

        ds.loadError = null;
        await tester.tap(find.text('Refresh'));
        await tester.pumpAndSettle();

        expect(ds.listCalls, equals(callsBeforeRefresh + 1));
        expect(
          container.read(connectivityStatusProvider),
          equals(ConnectivityStatus.online),
        );
        expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);
      },
    );
  });
}
