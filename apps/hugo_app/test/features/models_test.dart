// Ticket: FL-MODELS
import 'dart:async';
import 'dart:io';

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
        ],
      },
    );

ShellPermissions _memberPermissions() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <String>[
          'inference:use',
          'credential:write',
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
  Object? loadError;
  Completer<List<InferenceModel>>? loadCompleter;

  int createKeyCalls = 0;
  int revokeKeyCalls = 0;
  int saveCredentialCalls = 0;
  CreateCredentialRequest? lastCredentialRequest;

  @override
  Future<List<InferenceModel>> listInferenceModels() async {
    if (loadCompleter != null) return loadCompleter!.future;
    if (loadError != null) throw loadError!;
    return List<InferenceModel>.unmodifiable(_models);
  }

  @override
  Future<Map<String, Object?>?> getBalance() async =>
      const <String, Object?>{'balance_usd': 42.50};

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
      key: 'hugo_sk_secret_once_$createKeyCalls',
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
}

class _OfflineConnectivity extends ConnectivityStatusController {
  @override
  ConnectivityStatus build() => ConnectivityStatus.offline;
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
      'FL-MODELS AC1 activating engine-add-key connects xAI/Grok (XAI_API_KEY) and marks engine Connected without logging secret',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final logger = MemoryHugoDataLogger();
        final ds = _FakeModelsDataSource();
        await tester.pumpWidget(
          _wrap(
            dataSource: ds,
            permissions: _ownerPermissions(),
            logger: logger,
          ),
        );
        await tester.pumpAndSettle();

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
        expect(find.text('Connected'), findsWidgets);
        expect(find.text('local:xai/default'), findsOneWidget);
        for (final rec in logger.records) {
          expect(
            rec.toJson().toString().contains('xai-super-secret-value-999'),
            isFalse,
          );
        }
      },
    );

    testWidgets(
      'FL-MODELS AC2 activating apikey-create displays secret once without logging it',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final logger = MemoryHugoDataLogger();
        final ds = _FakeModelsDataSource();
        await tester.pumpWidget(
          _wrap(
            dataSource: ds,
            permissions: _ownerPermissions(),
            logger: logger,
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
        for (final rec in logger.records) {
          expect(
            rec.toJson().toString().contains('hugo_sk_secret_once_1'),
            isFalse,
          );
        }
      },
    );

    testWidgets(
      'FL-MODELS AC3 renders 403/500 error with retry recovery and offline fallback cleanly',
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

        await tester.pumpWidget(
          _wrap(
            dataSource: _FakeModelsDataSource(),
            permissions: _ownerPermissions(),
            initialConnectivity: ConnectivityStatus.offline,
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);
      },
    );

    testWidgets(
      'FL-MODELS AC4 enforces Casbin getMyPermissions gating for viewer@acme.test and member@acme.test on narrow viewports',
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

        await tester.pumpWidget(
          _wrap(
            dataSource: _FakeModelsDataSource(),
            permissions: _memberPermissions(),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('engine-add-key')), findsOneWidget);
        expect(find.byKey(const Key('engine-google-mode-pick')), findsOneWidget);
        expect(find.byKey(const Key('apikey-create')), findsNothing);
        expect(find.byKey(const Key('apikey-revoke')), findsNothing);
      },
    );

    testWidgets(
      'FL-MODELS AC5 exercises CR-008 xAI capability pills, CR-010 policy banner, engine-google-mode-pick, apikey-revoke, and models-profiles-tab',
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
      'FL-MODELS AC6 renders loading, empty, and Auto Lockdown banner states and satisfies static NFR invariants',
      (WidgetTester tester) async {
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

        await tester.pumpWidget(
          _wrap(
            dataSource: _FakeModelsDataSource(),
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

        final dir = Directory('${Directory.current.path}/lib/features/models');
        final files = dir
            .listSync(recursive: true)
            .whereType<File>()
            .where((f) => f.path.endsWith('.dart'));
        for (final file in files) {
          final src = file.readAsStringSync();
          expect(
            RegExp(r'\b(role\s*==|\.role\b|isAdmin\b|isOwner\b)').hasMatch(src),
            isFalse,
          );
          expect(RegExp(r'factory\s+\w+\.fromJson\s*\(').hasMatch(src), isFalse);
          expect(src.contains('../companions/'), isFalse);
          expect(src.contains('../memory/'), isFalse);
        }
      },
    );
  });
}
