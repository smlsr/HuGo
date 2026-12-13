// Ticket: CAP-MDL-FL
import 'dart:async';
import 'dart:io';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/data/repos/bot_repository.dart';
import 'package:hugo_app/data/repos/repo_result.dart';
import 'package:hugo_app/features/model_profiles/model_profiles.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

class _FakeModelsApi implements ModelsApi {
  _FakeModelsApi({
    List<ModelProfile>? profiles,
    this.defaultPolicy,
    this.effectivePolicy,
    this.profilesCompleter,
    this.failWith,
  }) : profiles = List<ModelProfile>.from(profiles ?? <ModelProfile>[]);

  final List<ModelProfile> profiles;
  AccountModelPolicy? defaultPolicy;
  EffectiveModelPolicy? effectivePolicy;
  final Completer<ModelProfileList>? profilesCompleter;
  Object? failWith;
  bool failDeleteWith409 = false;
  CreateModelProfileRequest? lastCreateRequest;
  TestModelProfileRequest? lastTestRequest;
  PutAccountModelPolicyRequest? lastPutPolicyRequest;

  Response<T> _ok<T>(T data, String path) => Response<T>(
        data: data,
        statusCode: 200,
        requestOptions: RequestOptions(path: path),
      );

  @override
  Future<Response<ModelProfileList>> listModelProfiles({
    ModelProfileScope? scope,
    String? botId,
    String? cursor,
    int? limit = 50,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    if (profilesCompleter != null) {
      return _ok(await profilesCompleter!.future, '/api/v1/models/profiles');
    }
    if (failWith != null) throw failWith!;
    return _ok(
      ModelProfileList(items: List<ModelProfile>.from(profiles)),
      '/api/v1/models/profiles',
    );
  }

  @override
  Future<Response<SelectableModelCatalog>> listSelectableModels({
    String? botId,
    ModelProviderScope? scope,
    bool? requiresTools,
    bool? requiresVision,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final eff = effectivePolicy ?? _curatedEffectivePolicy();
    return _ok(
      SelectableModelCatalog(
        items: <SelectionCandidate>[
          SelectionCandidate(
            modelRef: 'cloud:anthropic/claude-sonnet-4-5',
            providerScope: ModelProviderScope.cloud,
            provider: 'anthropic',
            modelId: 'claude-sonnet-4-5',
            displayName: 'Claude Sonnet 4.5',
            costTier: ModelCostTier.standard,
            supportsTools: true,
            supportsVision: true,
            supportsReasoningEffort: true,
          ),
          SelectionCandidate(
            modelRef: 'local:ollama/qwen3-32b',
            providerScope: ModelProviderScope.local,
            provider: 'ollama',
            modelId: 'qwen3-32b',
            displayName: 'Qwen3 32B Local',
            costTier: ModelCostTier.economy,
            supportsTools: true,
          ),
        ],
        effectivePolicy: eff,
      ),
      '/api/v1/models/catalog',
    );
  }

  @override
  Future<Response<AccountModelPolicyBundle>> getAccountModelPolicy({
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    return _ok(
      AccountModelPolicyBundle(
        defaultPolicy: defaultPolicy,
        items: <AccountModelPolicy>[?defaultPolicy],
      ),
      '/api/v1/models/policy',
    );
  }

  @override
  Future<Response<EffectiveModelPolicy>> getEffectiveModelPolicy({
    String? botId,
    String? roleName,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    return _ok(
      effectivePolicy ?? _curatedEffectivePolicy(),
      '/api/v1/models/policy/effective',
    );
  }

  @override
  Future<Response<ModelProfile>> createModelProfile({
    required CreateModelProfileRequest createModelProfileRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final now = DateTime.utc(2026, 12, 12, 12, 0);
    lastCreateRequest = createModelProfileRequest;
    final created = ModelProfile(
      id: 'prof_${profiles.length + 1}',
      scope: createModelProfileRequest.scope,
      botId: createModelProfileRequest.botId,
      slug: createModelProfileRequest.slug,
      name: createModelProfileRequest.name,
      instructions: createModelProfileRequest.instructions,
      fallbackModelRef: createModelProfileRequest.fallbackModelRef,
      defaultReasoningEffort:
          createModelProfileRequest.defaultReasoningEffort ??
              ModelReasoningEffort.medium,
      isDefault: false,
      lockedByOrg: false,
      version: 1,
      createdAt: now,
      updatedAt: now,
    );
    profiles.insert(0, created);
    return _ok(created, '/api/v1/models/profiles');
  }

  @override
  Future<Response<ModelProfile>> updateModelProfile({
    required String profileId,
    required UpdateModelProfileRequest updateModelProfileRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final idx = profiles.indexWhere((p) => p.id == profileId);
    final updated = profiles[idx].copyWith(
      name: updateModelProfileRequest.name ?? profiles[idx].name,
      instructions:
          updateModelProfileRequest.instructions ?? profiles[idx].instructions,
      version: profiles[idx].version + 1,
    );
    profiles[idx] = updated;
    return _ok(updated, '/api/v1/models/profiles/$profileId');
  }

  @override
  Future<Response<void>> deleteModelProfile({
    required String profileId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    if (failDeleteWith409) {
      throw DioException(
        requestOptions: RequestOptions(path: '/api/v1/models/profiles/$profileId'),
        response: Response<Object?>(
          statusCode: 409,
          requestOptions:
              RequestOptions(path: '/api/v1/models/profiles/$profileId'),
        ),
        type: DioExceptionType.badResponse,
      );
    }
    profiles.removeWhere((p) => p.id == profileId);
    return Response<void>(
      statusCode: 204,
      requestOptions: RequestOptions(path: '/api/v1/models/profiles/$profileId'),
    );
  }

  @override
  Future<Response<SelectDecision>> testModelProfile({
    required TestModelProfileRequest testModelProfileRequest,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    lastTestRequest = testModelProfileRequest;
    return _ok(
      SelectDecision(
        selectionId: 'sel_1',
        modeRequested: ModelRoutingMode.profile,
        profileId: testModelProfileRequest.profileId,
        resolvedTarget: 'cloud:anthropic/claude-opus-4-5',
        providerScope: ModelProviderScope.cloud,
        provider: 'anthropic',
        modelId: 'claude-opus-4-5',
        reasoningEffort: ModelReasoningEffort.high,
        complexity: ModelComplexity.large,
        rationaleShort: 'Complex multi-file refactor selected flagship reasoning.',
        decisionSource: ModelDecisionSource.routerFast,
        routerLatencyMs: 28,
        staged: false,
      ),
      '/api/v1/models/profiles/test',
    );
  }

  @override
  Future<Response<AccountModelPolicy>> putAccountModelPolicy({
    required PutAccountModelPolicyRequest putAccountModelPolicyRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    lastPutPolicyRequest = putAccountModelPolicyRequest;
    final saved = AccountModelPolicy(
      id: 'pol_acct_1',
      lockMode: putAccountModelPolicyRequest.lockMode,
      allowedModes: putAccountModelPolicyRequest.allowedModes ??
          <ModelRoutingMode>[ModelRoutingMode.cloud],
      defaultCloudModel: putAccountModelPolicyRequest.defaultCloudModel,
      allowedCloudModels: putAccountModelPolicyRequest.allowedCloudModels,
      allowedLocalProviders: putAccountModelPolicyRequest.allowedLocalProviders,
      lockedProfileId: putAccountModelPolicyRequest.lockedProfileId,
      allowLocalByok: putAccountModelPolicyRequest.allowLocalByok ?? true,
      allowCustomProfileText:
          putAccountModelPolicyRequest.allowCustomProfileText ?? true,
      maxReasoningEffort: putAccountModelPolicyRequest.maxReasoningEffort ??
          ModelReasoningEffort.high,
      maxCostTier:
          putAccountModelPolicyRequest.maxCostTier ?? ModelCostTier.flagship,
      version: (defaultPolicy?.version ?? 0) + 1,
      updatedAt: DateTime.utc(2026, 12, 12, 12, 15),
    );
    defaultPolicy = saved;
    effectivePolicy = EffectiveModelPolicy(
      lockMode: saved.lockMode,
      allowedModes: saved.allowedModes,
      defaultCloudModel: saved.defaultCloudModel,
      allowedCloudModels: saved.allowedCloudModels,
      allowedLocalProviders: saved.allowedLocalProviders,
      lockedProfileId: saved.lockedProfileId,
      allowLocalByok: saved.allowLocalByok,
      allowCustomProfileText: saved.allowCustomProfileText,
      maxReasoningEffort: saved.maxReasoningEffort,
      maxCostTier: saved.maxCostTier,
      appliedPolicyIds: <String>[saved.id],
    );
    return _ok(saved, '/api/v1/models/policy');
  }

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

AccountModelPolicy _curatedAccountPolicy() => AccountModelPolicy(
      id: 'pol_acct_1',
      lockMode: ModelLockMode.curated,
      allowedModes: const <ModelRoutingMode>[
        ModelRoutingMode.cloud,
        ModelRoutingMode.profile,
        ModelRoutingMode.manual,
      ],
      allowLocalByok: true,
      allowCustomProfileText: true,
      maxReasoningEffort: ModelReasoningEffort.high,
      maxCostTier: ModelCostTier.flagship,
      version: 1,
      updatedAt: DateTime.utc(2026, 12, 12, 12, 0),
    );

EffectiveModelPolicy _curatedEffectivePolicy() => EffectiveModelPolicy(
      lockMode: ModelLockMode.curated,
      allowedModes: const <ModelRoutingMode>[
        ModelRoutingMode.cloud,
        ModelRoutingMode.profile,
        ModelRoutingMode.manual,
      ],
      allowLocalByok: true,
      allowCustomProfileText: true,
      maxReasoningEffort: ModelReasoningEffort.high,
      maxCostTier: ModelCostTier.flagship,
      appliedPolicyIds: const <String>['pol_acct_1'],
    );

List<ModelProfile> _seededProfiles() {
  final now = DateTime.utc(2026, 12, 12, 10, 0);
  return <ModelProfile>[
    ModelProfile(
      id: 'prof_balanced',
      scope: ModelProfileScope.account,
      slug: 'balanced-auto',
      name: 'Balanced Auto',
      instructions: 'Fast models for simple chat, flagship reasoning for code.',
      fallbackModelRef: 'cloud:anthropic/claude-sonnet-4-5',
      defaultReasoningEffort: ModelReasoningEffort.medium,
      isDefault: true,
      lockedByOrg: false,
      version: 1,
      createdAt: now,
      updatedAt: now,
    ),
    ModelProfile(
      id: 'prof_local_first',
      scope: ModelProfileScope.user,
      slug: 'local-first',
      name: 'Local First',
      instructions: 'Prefer local Ollama for drafts; fall back to cloud.',
      fallbackModelRef: 'local:ollama/qwen3-32b',
      defaultReasoningEffort: ModelReasoningEffort.low,
      isDefault: false,
      lockedByOrg: false,
      version: 1,
      createdAt: now,
      updatedAt: now,
    ),
    ModelProfile(
      id: 'prof_deep_code',
      scope: ModelProfileScope.bot,
      botId: 'bot_atlas',
      slug: 'deep-code',
      name: 'Deep Code',
      instructions: 'Always select high-effort flagship model for code audits.',
      fallbackModelRef: 'cloud:anthropic/claude-opus-4-5',
      defaultReasoningEffort: ModelReasoningEffort.high,
      isDefault: false,
      lockedByOrg: true,
      version: 1,
      createdAt: now,
      updatedAt: now,
    ),
  ];
}

ShellPermissions _ownerPerms() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <String>[
          'model_profile:read',
          'model_profile:write',
          'model_profile:admin',
          'model_policy:read',
          'model_policy:admin',
        ],
      },
    );

ShellPermissions _viewerPerms() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <String>[
          'model_profile:read',
          'model_policy:read',
        ],
      },
    );

const String _kAtlasBotUlid = '01J00000000000000000000001';

Future<void> _pumpModelProfiles(
  WidgetTester tester, {
  required _FakeModelsApi api,
  required ShellPermissions perms,
  List<Bot>? bots,
}) async {
  tester.view.physicalSize = const Size(1280, 2400);
  tester.view.devicePixelRatio = 1.0;
  addTearDown(() {
    tester.view.resetPhysicalSize();
    tester.view.resetDevicePixelRatio();
  });

  final seededBots = bots ??
      <Bot>[
        Bot(id: _kAtlasBotUlid, name: 'Atlas'),
      ];

  await tester.pumpWidget(
    ProviderScope(
      key: UniqueKey(),
      overrides: [
        modelsApiProvider.overrideWithValue(api),
        shellPermissionsProvider.overrideWith((ref) async => perms),
        botsSnapshotProvider.overrideWith(
          (ref) => Stream<CachedSnapshot<List<Bot>>>.value(
            CachedSnapshot<List<Bot>>(
              data: seededBots,
              source: DataSource.network,
            ),
          ),
        ),
      ],
      child: MaterialApp(
        theme: HugoTheme.dark(),
        home: const Scaffold(body: ModelProfilesScreen()),
      ),
    ),
  );
}

void main() {
  testWidgets(
    'CAP-MDL-FL AC1 renders all 5 states, 3 seeded profiles, and curated governance policy with text status labels',
    (WidgetTester tester) async {
      final completer = Completer<ModelProfileList>();
      await _pumpModelProfiles(
        tester,
        api: _FakeModelsApi(
          profilesCompleter: completer,
          defaultPolicy: _curatedAccountPolicy(),
          effectivePolicy: _curatedEffectivePolicy(),
        ),
        perms: _ownerPerms(),
      );
      await tester.pump();
      expect(find.byKey(const Key('screen-state-loading')), findsOneWidget);
      completer.complete(ModelProfileList(items: _seededProfiles()));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);
      expect(find.textContaining('Balanced Auto'), findsWidgets);
      expect(find.textContaining('Local First'), findsWidgets);
      expect(find.textContaining('Deep Code'), findsWidgets);
      expect(find.text('Curated'), findsOneWidget);

      // Empty
      await _pumpModelProfiles(
        tester,
        api: _FakeModelsApi(profiles: const <ModelProfile>[]),
        perms: _ownerPerms(),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-empty')), findsOneWidget);

      // Error
      await _pumpModelProfiles(
        tester,
        api: _FakeModelsApi(failWith: StateError('500')),
        perms: _ownerPerms(),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-error')), findsOneWidget);

      // Offline
      await _pumpModelProfiles(
        tester,
        api: _FakeModelsApi(failWith: const SocketException('offline')),
        perms: _ownerPerms(),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);
    },
  );

  testWidgets(
    'CAP-MDL-FL AC2 exercises all 10 S38 widget keys and ModelSelectorPill / ModelPickerSheet including Auto Lockdown CLOUD (Managed)',
    (WidgetTester tester) async {
      final api = _FakeModelsApi(
        profiles: _seededProfiles(),
        defaultPolicy: _curatedAccountPolicy(),
        effectivePolicy: _curatedEffectivePolicy(),
      );
      await _pumpModelProfiles(tester, api: api, perms: _ownerPerms());
      await tester.pumpAndSettle();

      // 1-3: profile-new, profile-scope-pick, profile-save
      await tester.tap(find.byKey(const ValueKey<String>('profile-new')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey<String>('profile-scope-pick')));
      await tester.pumpAndSettle();
      await tester.enterText(
        find.byKey(const ValueKey<String>('profile-name-input')),
        'Finance Guard',
      );
      await tester.enterText(
        find.byKey(const ValueKey<String>('profile-instructions-input')),
        'Route ledger checks to high-accuracy reasoning.',
      );
      await tester.tap(find.byKey(const ValueKey<String>('profile-save')));
      await tester.pumpAndSettle();
      expect(
        find.textContaining('Saved model profile "Finance Guard"'),
        findsOneWidget,
      );
      expect(api.lastCreateRequest?.scope, equals(ModelProfileScope.bot));
      expect(api.lastCreateRequest?.botId, equals(_kAtlasBotUlid));

      // 4: profile-test-run (strictly mutually exclusive profileId vs profileText)
      await tester.tap(find.byKey(const ValueKey<String>('profile-test-run')));
      await tester.pumpAndSettle();
      expect(
        find.byKey(const ValueKey<String>('profile-test-result')),
        findsOneWidget,
      );
      expect(
        find.textContaining('cloud:anthropic/claude-opus-4-5'),
        findsWidgets,
      );
      expect(
        (api.lastTestRequest?.profileId != null) !=
            (api.lastTestRequest?.profileText != null),
        isTrue,
      );

      // 5: profile-delete (first verify 409 locked conflict, then clean delete)
      api.failDeleteWith409 = true;
      await tester.tap(find.byKey(const ValueKey<String>('profile-delete')));
      await tester.pumpAndSettle();
      await tester.tap(
        find.byKey(const ValueKey<String>('profile-delete-confirm')),
      );
      await tester.pumpAndSettle();
      expect(
        find.byKey(const ValueKey<String>('model-profiles-conflict-banner')),
        findsOneWidget,
      );

      api.failDeleteWith409 = false;
      await tester.tap(find.byKey(const ValueKey<String>('profile-delete')));
      await tester.pumpAndSettle();
      await tester.tap(
        find.byKey(const ValueKey<String>('profile-delete-confirm')),
      );
      await tester.pumpAndSettle();
      expect(find.textContaining('Deleted profile'), findsOneWidget);

      // 6-10: policy-lock-mode-pick -> profile_locked -> policy-locked-profile-pick ->
      // cloud_auto_only, policy-allow-local-toggle, policy-allow-custom-toggle, policy-save
      await tester.tap(
        find.byKey(const ValueKey<String>('policy-lock-mode-pick')),
      );
      await tester.pumpAndSettle();
      expect(
        find.byKey(const ValueKey<String>('policy-locked-profile-pick')),
        findsOneWidget,
      );
      await tester.tap(
        find.byKey(const ValueKey<String>('policy-locked-profile-pick')),
      );
      await tester.pumpAndSettle();

      // Advance once more to cloud_auto_only (Auto Lockdown)
      await tester.tap(
        find.byKey(const ValueKey<String>('policy-lock-mode-pick')),
      );
      await tester.pumpAndSettle();
      // Under cloud_auto_only, local BYOK and custom profile text toggles are forced disabled (invalid under Auto Lockdown).
      expect(
        find.byKey(const ValueKey<String>('policy-allow-local-toggle')),
        findsOneWidget,
      );
      expect(
        find.byKey(const ValueKey<String>('policy-allow-custom-toggle')),
        findsOneWidget,
      );
      await tester.tap(find.byKey(const ValueKey<String>('policy-save')));
      await tester.pumpAndSettle();
      expect(find.text('CLOUD (Managed)'), findsWidgets);
      expect(
        find.textContaining('Managed by your organization — automatic cloud routing'),
        findsWidgets,
      );
      expect(api.lastPutPolicyRequest?.allowLocalByok, isFalse);
      expect(api.lastPutPolicyRequest?.allowCustomProfileText, isFalse);

      // Exercise ModelPickerSheet keys directly under curated policy
      ModelSelection? picked;
      String? inlineSaved;
      await tester.pumpWidget(
        MaterialApp(
          theme: HugoTheme.dark(),
          home: Scaffold(
            body: ModelPickerSheet(
              initialSelection: ModelSelection(
                mode: ModelSelectionModeEnum.cloud,
                reasoningEffort: ModelSelectionReasoningEffortEnum.auto,
              ),
              effectivePolicy: _curatedEffectivePolicy(),
              profiles: _seededProfiles(),
              candidates: <SelectionCandidate>[
                SelectionCandidate(
                  modelRef: 'cloud:anthropic/claude-sonnet-4-5',
                  providerScope: ModelProviderScope.cloud,
                  provider: 'anthropic',
                  modelId: 'claude-sonnet-4-5',
                  displayName: 'Claude Sonnet 4.5',
                  costTier: ModelCostTier.standard,
                  supportsTools: true,
                  supportsVision: true,
                ),
              ],
              onSelectionChanged: (ModelSelection s) => picked = s,
              onSaveInlineProfile: (String txt) => inlineSaved = txt,
              onManageProfiles: () {},
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();

      await tester.tap(find.byKey(const ValueKey<String>('model-mode-profile')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey<String>('model-profile-pick')));
      await tester.pumpAndSettle();
      await tester.enterText(
        find.byKey(const ValueKey<String>('model-profile-custom-input')),
        'Prefer concise cloud reasoning',
      );
      await tester.tap(
        find.byKey(const ValueKey<String>('model-profile-save-inline')),
      );
      await tester.pumpAndSettle();
      expect(inlineSaved, equals('Prefer concise cloud reasoning'));

      await tester.tap(find.byKey(const ValueKey<String>('model-mode-manual')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey<String>('model-manual-pick')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey<String>('model-effort-pick')));
      await tester.pumpAndSettle();
      expect(picked?.mode, equals(ModelSelectionModeEnum.manual));
      expect(
        find.byKey(const ValueKey<String>('model-manage-profiles')),
        findsOneWidget,
      );
    },
  );

  testWidgets(
    'CAP-MDL-FL AC3 hides write and admin governance controls for viewer permission set',
    (WidgetTester tester) async {
      final api = _FakeModelsApi(
        profiles: _seededProfiles(),
        defaultPolicy: _curatedAccountPolicy(),
        effectivePolicy: _curatedEffectivePolicy(),
      );
      await _pumpModelProfiles(tester, api: api, perms: _viewerPerms());
      await tester.pumpAndSettle();

      expect(find.byKey(const ValueKey<String>('profile-new')), findsNothing);
      expect(find.byKey(const ValueKey<String>('profile-save')), findsNothing);
      expect(find.byKey(const ValueKey<String>('profile-delete')), findsNothing);
      expect(
        find.byKey(const ValueKey<String>('policy-lock-mode-pick')),
        findsNothing,
      );
      expect(find.byKey(const ValueKey<String>('policy-save')), findsNothing);
      // Simulator remains usable for read-only inspection.
      expect(
        find.byKey(const ValueKey<String>('profile-test-run')),
        findsOneWidget,
      );
    },
  );

  testWidgets(
    'CAP-MDL-FL AC6 supports creating from empty state, blocks non-admin edit/delete on account/lockedByOrg profiles, and enforces picker policy & mutual exclusion',
    (WidgetTester tester) async {
      // 1. Empty state -> profile-new mounts profile-editor-card
      final emptyApi = _FakeModelsApi(profiles: const <ModelProfile>[]);
      await _pumpModelProfiles(tester, api: emptyApi, perms: _ownerPerms());
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-empty')), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey<String>('profile-new')));
      await tester.pumpAndSettle();
      expect(
        find.byKey(const ValueKey<String>('profile-editor-card')),
        findsOneWidget,
      );

      // 2. Member with model_profile:write (no admin) cannot edit/delete account or lockedByOrg profile
      final memberPerms = ShellPermissions.fromPayload(
        const <String, Object?>{
          'permissions': <String>[
            'model_profile:read',
            'model_profile:write',
            'model_policy:read',
          ],
        },
      );
      final seededApi = _FakeModelsApi(
        profiles: _seededProfiles(),
        defaultPolicy: _curatedAccountPolicy(),
        effectivePolicy: _curatedEffectivePolicy(),
      );
      await _pumpModelProfiles(tester, api: seededApi, perms: memberPerms);
      await tester.pumpAndSettle();
      // First selected profile is prof_balanced (scope: account) -> save & delete hidden
      expect(find.byKey(const ValueKey<String>('profile-save')), findsNothing);
      expect(find.byKey(const ValueKey<String>('profile-delete')), findsNothing);

      // Selecting user-scoped prof_local_first shows save & delete
      await tester.tap(
        find.byKey(const ValueKey<String>('model-profile-row-prof_local_first')),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey<String>('profile-save')), findsOneWidget);
      expect(find.byKey(const ValueKey<String>('profile-delete')), findsOneWidget);

      // 3. ModelPickerSheet enforces mutual exclusion (profileId vs profileText) & allowLocalByok: false
      ModelSelection? picked;
      final restrictedPolicy = EffectiveModelPolicy(
        lockMode: ModelLockMode.curated,
        allowedModes: const <ModelRoutingMode>[
          ModelRoutingMode.cloud,
          ModelRoutingMode.profile,
          ModelRoutingMode.manual,
        ],
        allowLocalByok: false,
        allowCustomProfileText: true,
        maxReasoningEffort: ModelReasoningEffort.medium,
        maxCostTier: ModelCostTier.standard,
        appliedPolicyIds: const <String>['pol_restricted'],
      );
      await tester.pumpWidget(
        MaterialApp(
          theme: HugoTheme.dark(),
          home: Scaffold(
            body: ModelPickerSheet(
              initialSelection: ModelSelection(
                mode: ModelSelectionModeEnum.cloud,
                reasoningEffort: ModelSelectionReasoningEffortEnum.auto,
              ),
              effectivePolicy: restrictedPolicy,
              profiles: _seededProfiles(),
              candidates: <SelectionCandidate>[
                SelectionCandidate(
                  modelRef: 'cloud:anthropic/claude-sonnet-4-5',
                  providerScope: ModelProviderScope.cloud,
                  provider: 'anthropic',
                  modelId: 'claude-sonnet-4-5',
                  displayName: 'Claude Sonnet 4.5',
                  costTier: ModelCostTier.standard,
                  supportsTools: true,
                ),
                SelectionCandidate(
                  modelRef: 'local:ollama/qwen3-32b',
                  providerScope: ModelProviderScope.local,
                  provider: 'ollama',
                  modelId: 'qwen3-32b',
                  displayName: 'Qwen3 32B Local',
                  costTier: ModelCostTier.economy,
                  supportsTools: true,
                ),
              ],
              onSelectionChanged: (ModelSelection s) => picked = s,
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();

      await tester.tap(find.byKey(const ValueKey<String>('model-mode-profile')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey<String>('model-profile-pick')));
      await tester.pumpAndSettle();
      expect(picked?.profileId, isNotNull);
      expect(picked?.profileText, isNull);

      await tester.enterText(
        find.byKey(const ValueKey<String>('model-profile-custom-input')),
        'Concise cloud only',
      );
      await tester.pumpAndSettle();
      expect(picked?.profileId, isNull);
      expect(picked?.profileText, equals('Concise cloud only'));

      // Switching to manual only allows cloud candidate (local filtered out by allowLocalByok: false)
      await tester.tap(find.byKey(const ValueKey<String>('model-mode-manual')));
      await tester.pumpAndSettle();
      expect(find.textContaining('Qwen3 32B Local'), findsNothing);
      expect(
        picked?.modelRef,
        equals('cloud:anthropic/claude-sonnet-4-5'),
      );

      // 4. Unmount Step 3 and mount a distinctly keyed ModelPickerSheet so initState
      // genuinely runs: even when disallowed local candidate is FIRST and passed as
      // initialSelection.modelRef, initState never initializes or emits it.
      await tester.pumpWidget(const SizedBox.shrink());
      await tester.pumpAndSettle();

      ModelSelection? pickedFromDisallowedInitial;
      await tester.pumpWidget(
        MaterialApp(
          theme: HugoTheme.dark(),
          home: Scaffold(
            body: ModelPickerSheet(
              key: const ValueKey<String>('picker-disallowed-initial'),
              initialSelection: ModelSelection(
                mode: ModelSelectionModeEnum.cloud,
                modelRef: 'local:ollama/qwen3-32b',
                reasoningEffort: ModelSelectionReasoningEffortEnum.auto,
              ),
              effectivePolicy: restrictedPolicy,
              profiles: _seededProfiles(),
              candidates: <SelectionCandidate>[
                SelectionCandidate(
                  modelRef: 'local:ollama/qwen3-32b',
                  providerScope: ModelProviderScope.local,
                  provider: 'ollama',
                  modelId: 'qwen3-32b',
                  displayName: 'Qwen3 32B Local',
                  costTier: ModelCostTier.economy,
                  supportsTools: true,
                ),
                SelectionCandidate(
                  modelRef: 'cloud:anthropic/claude-sonnet-4-5',
                  providerScope: ModelProviderScope.cloud,
                  provider: 'anthropic',
                  modelId: 'claude-sonnet-4-5',
                  displayName: 'Claude Sonnet 4.5',
                  costTier: ModelCostTier.standard,
                  supportsTools: true,
                ),
              ],
              onSelectionChanged: (ModelSelection s) =>
                  pickedFromDisallowedInitial = s,
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();

      await tester.tap(find.byKey(const ValueKey<String>('model-mode-manual')));
      await tester.pumpAndSettle();
      expect(
        pickedFromDisallowedInitial?.modelRef,
        equals('cloud:anthropic/claude-sonnet-4-5'),
      );
    },
  );

  testWidgets(
    'CAP-MDL-FL AC7 supports Go-parity cloud/local policy glob matching and blocks invalid empty manual/profile emissions',
    (WidgetTester tester) async {
      // 1. Strict case-sensitive canonical cloud:<provider>/<model> globs and
      //    case-insensitive local provider globs (mirrors selector/policy.go).
      final globPolicy = EffectiveModelPolicy(
        lockMode: ModelLockMode.curated,
        allowedModes: const <ModelRoutingMode>[
          ModelRoutingMode.cloud,
          ModelRoutingMode.profile,
          ModelRoutingMode.manual,
        ],
        allowedCloudModels: const <String>[
          'cloud:openai/*',
          'cloud:anthropic/claude-sonnet-4-?',
        ],
        allowedLocalProviders: const <String>[
          'LOCAL:Ollama/*',
          'LMStudio',
        ],
        allowLocalByok: true,
        allowCustomProfileText: true,
        maxReasoningEffort: ModelReasoningEffort.high,
        maxCostTier: ModelCostTier.flagship,
        appliedPolicyIds: const <String>['pol_glob'],
      );

      final emitted = <ModelSelection>[];
      await tester.pumpWidget(
        MaterialApp(
          theme: HugoTheme.dark(),
          home: Scaffold(
            body: ModelPickerSheet(
              key: const ValueKey<String>('picker-glob-policy'),
              initialSelection: ModelSelection(
                mode: ModelSelectionModeEnum.manual,
                reasoningEffort: ModelSelectionReasoningEffortEnum.auto,
              ),
              effectivePolicy: globPolicy,
              profiles: _seededProfiles(),
              candidates: <SelectionCandidate>[
                SelectionCandidate(
                  modelRef: 'cloud:google/gemini-2-5-pro',
                  providerScope: ModelProviderScope.cloud,
                  provider: 'google',
                  modelId: 'gemini-2-5-pro',
                  displayName: 'Gemini 2.5 Pro',
                  costTier: ModelCostTier.standard,
                  supportsTools: true,
                ),
                SelectionCandidate(
                  modelRef: 'cloud:openai/gpt-5',
                  providerScope: ModelProviderScope.cloud,
                  provider: 'openai',
                  modelId: 'gpt-5',
                  displayName: 'GPT-5 Cloud',
                  costTier: ModelCostTier.standard,
                  supportsTools: true,
                ),
                SelectionCandidate(
                  modelRef: 'cloud:anthropic/claude-sonnet-4-5',
                  providerScope: ModelProviderScope.cloud,
                  provider: 'anthropic',
                  modelId: 'claude-sonnet-4-5',
                  displayName: 'Claude Sonnet 4.5',
                  costTier: ModelCostTier.standard,
                  supportsTools: true,
                ),
                SelectionCandidate(
                  modelRef: 'local:ollama/qwen3-32b',
                  providerScope: ModelProviderScope.local,
                  provider: 'ollama',
                  modelId: 'qwen3-32b',
                  displayName: 'Qwen3 32B Ollama',
                  costTier: ModelCostTier.economy,
                  supportsTools: true,
                ),
                SelectionCandidate(
                  modelRef: 'local:lmstudio/llama-3',
                  providerScope: ModelProviderScope.local,
                  provider: 'lmstudio',
                  modelId: 'llama-3',
                  displayName: 'Llama 3 LMStudio',
                  costTier: ModelCostTier.economy,
                  supportsTools: true,
                ),
                SelectionCandidate(
                  modelRef: 'local:vllm/mistral',
                  providerScope: ModelProviderScope.local,
                  provider: 'vllm',
                  modelId: 'mistral',
                  displayName: 'Mistral vLLM',
                  costTier: ModelCostTier.economy,
                  supportsTools: true,
                ),
              ],
              onSelectionChanged: emitted.add,
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();

      // Allowed glob/case-insensitive candidates render; disallowed ones are hidden.
      expect(find.textContaining('GPT-5 Cloud'), findsOneWidget);
      expect(find.textContaining('Claude Sonnet 4.5'), findsOneWidget);
      expect(find.textContaining('Qwen3 32B Ollama'), findsOneWidget);
      expect(find.textContaining('Llama 3 LMStudio'), findsOneWidget);
      expect(find.textContaining('Gemini 2.5 Pro'), findsNothing);
      expect(find.textContaining('Mistral vLLM'), findsNothing);

      // 2. Empty manual candidates and empty profile selection MUST NOT emit invalid ModelSelection.
      await tester.pumpWidget(const SizedBox.shrink());
      await tester.pumpAndSettle();

      emitted.clear();
      final strictEmptyPolicy = EffectiveModelPolicy(
        lockMode: ModelLockMode.curated,
        allowedModes: const <ModelRoutingMode>[
          ModelRoutingMode.cloud,
          ModelRoutingMode.profile,
          ModelRoutingMode.manual,
        ],
        allowedCloudModels: const <String>['cloud:openai/nonexistent'],
        allowLocalByok: false,
        allowCustomProfileText: true,
        maxReasoningEffort: ModelReasoningEffort.high,
        maxCostTier: ModelCostTier.standard,
        appliedPolicyIds: const <String>['pol_empty'],
      );
      await tester.pumpWidget(
        MaterialApp(
          theme: HugoTheme.dark(),
          home: Scaffold(
            body: ModelPickerSheet(
              key: const ValueKey<String>('picker-empty-guard'),
              initialSelection: ModelSelection(
                mode: ModelSelectionModeEnum.cloud,
                reasoningEffort: ModelSelectionReasoningEffortEnum.auto,
              ),
              effectivePolicy: strictEmptyPolicy,
              profiles: const <ModelProfile>[],
              candidates: <SelectionCandidate>[
                SelectionCandidate(
                  modelRef: 'cloud:anthropic/claude-sonnet-4-5',
                  providerScope: ModelProviderScope.cloud,
                  provider: 'anthropic',
                  modelId: 'claude-sonnet-4-5',
                  displayName: 'Claude Sonnet 4.5',
                  costTier: ModelCostTier.standard,
                  supportsTools: true,
                ),
              ],
              onSelectionChanged: emitted.add,
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();

      // Switching to manual when no candidates match policy must not emit null modelRef.
      await tester.tap(find.byKey(const ValueKey<String>('model-mode-manual')));
      await tester.pumpAndSettle();
      expect(emitted, isEmpty);

      // Switching to profile with zero profiles and empty text must not emit empty profile.
      await tester.tap(find.byKey(const ValueKey<String>('model-mode-profile')));
      await tester.pumpAndSettle();
      expect(emitted, isEmpty);

      // Typing custom profile text emits valid profile selection; clearing it does NOT emit empty profile.
      await tester.enterText(
        find.byKey(const ValueKey<String>('model-profile-custom-input')),
        'Prefer concise responses',
      );
      await tester.pumpAndSettle();
      expect(emitted.length, equals(1));
      expect(emitted.single.mode, equals(ModelSelectionModeEnum.profile));
      expect(emitted.single.profileId, isNull);
      expect(emitted.single.profileText, equals('Prefer concise responses'));

      await tester.enterText(
        find.byKey(const ValueKey<String>('model-profile-custom-input')),
        '   ',
      );
      await tester.pumpAndSettle();
      expect(emitted.length, equals(1));
    },
  );

  testWidgets(
    'CAP-MDL-FL AC8 enforces exact Go backend parity for cloud (case-sensitive canonical cloud:) and local allowlists including blank-only patterns',
    (WidgetTester tester) async {
      final cloudCandidate = SelectionCandidate(
        modelRef: 'cloud:openai/gpt-5',
        providerScope: ModelProviderScope.cloud,
        provider: 'openai',
        modelId: 'gpt-5',
        displayName: 'GPT-5 Cloud',
        costTier: ModelCostTier.standard,
        supportsTools: true,
      );
      final unprefixedCloudCandidate = SelectionCandidate(
        modelRef: 'openai/gpt-5',
        providerScope: ModelProviderScope.cloud,
        provider: 'openai',
        modelId: 'gpt-5',
        displayName: 'GPT-5 Normalized',
        costTier: ModelCostTier.standard,
        supportsTools: true,
      );
      final localCandidate = SelectionCandidate(
        modelRef: 'local:ollama/qwen3-32b',
        providerScope: ModelProviderScope.local,
        provider: 'ollama',
        modelId: 'qwen3-32b',
        displayName: 'Qwen3 32B Ollama',
        costTier: ModelCostTier.economy,
        supportsTools: true,
      );

      // Cloud allowlist: strictly case-sensitive canonical cloud:<provider>/<model>
      expect(
        matchesAllowedCloudModel(cloudCandidate, const <String>['cloud:openai/*']),
        isTrue,
      );
      expect(
        matchesAllowedCloudModel(
          unprefixedCloudCandidate,
          const <String>['cloud:openai/gpt-5'],
        ),
        isTrue,
      );
      expect(
        matchesAllowedCloudModel(cloudCandidate, const <String>['cloud:OpenAI/*']),
        isFalse,
      );
      expect(
        matchesAllowedCloudModel(cloudCandidate, const <String>['CLOUD:openai/gpt-5']),
        isFalse,
      );
      expect(
        matchesAllowedCloudModel(cloudCandidate, const <String>['openai/*']),
        isFalse,
      );
      expect(
        matchesAllowedCloudModel(cloudCandidate, const <String>['gpt-5']),
        isFalse,
      );
      // Non-empty allowlist with only blank entries must return false (fail closed).
      expect(
        matchesAllowedCloudModel(cloudCandidate, const <String>['   ', '']),
        isFalse,
      );

      // Local allowlist: case-insensitive provider / local: globs, blank-only fails closed.
      expect(
        matchesAllowedLocalProvider(
          localCandidate,
          const <String>['LOCAL:Ollama/*'],
        ),
        isTrue,
      );
      expect(
        matchesAllowedLocalProvider(localCandidate, const <String>['OLLAMA']),
        isTrue,
      );
      expect(
        matchesAllowedLocalProvider(localCandidate, const <String>['   ', '']),
        isFalse,
      );

      // End-to-end ModelPickerSheet hides candidates under non-canonical cloud patterns
      // and blank-only allowlists.
      final strictCaseAndBlankPolicy = EffectiveModelPolicy(
        lockMode: ModelLockMode.curated,
        allowedModes: const <ModelRoutingMode>[
          ModelRoutingMode.cloud,
          ModelRoutingMode.manual,
        ],
        allowedCloudModels: const <String>[
          'cloud:OpenAI/*',
          'openai/*',
          'gpt-5',
          '   ',
        ],
        allowedLocalProviders: const <String>['   '],
        allowLocalByok: true,
        allowCustomProfileText: false,
        maxReasoningEffort: ModelReasoningEffort.high,
        maxCostTier: ModelCostTier.flagship,
        appliedPolicyIds: const <String>['pol_parity'],
      );
      await tester.pumpWidget(
        MaterialApp(
          theme: HugoTheme.dark(),
          home: Scaffold(
            body: ModelPickerSheet(
              key: const ValueKey<String>('picker-parity-check'),
              initialSelection: ModelSelection(
                mode: ModelSelectionModeEnum.manual,
                reasoningEffort: ModelSelectionReasoningEffortEnum.auto,
              ),
              effectivePolicy: strictCaseAndBlankPolicy,
              profiles: const <ModelProfile>[],
              candidates: <SelectionCandidate>[cloudCandidate, localCandidate],
              onSelectionChanged: (_) {},
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.textContaining('GPT-5 Cloud'), findsNothing);
      expect(find.textContaining('Qwen3 32B Ollama'), findsNothing);
    },
  );

  test(
    'CAP-MDL-FL AC4 and AC5 strictly enforce FRONTEND.md no-cross-feature-import and NFR rules',
    () {
      final dir = Directory('lib/features/model_profiles');
      final files = dir
          .listSync(recursive: true)
          .whereType<File>()
          .where((f) => f.path.endsWith('.dart'))
          .toList();
      expect(files, isNotEmpty);
      final forbidden = RegExp(
        r'(\brole\s*==|\bisAdmin\b|\bisOwner\b|factory\s+\w+\.fromJson|package:http/|Dio\s*\(|datadog|statsd|features/(?!model_profiles/))',
      );
      for (final file in files) {
        expect(
          forbidden.hasMatch(file.readAsStringSync()),
          isFalse,
          reason: '${file.path} violated FRONTEND.md isolation or NFR rules',
        );
      }
    },
  );
}
