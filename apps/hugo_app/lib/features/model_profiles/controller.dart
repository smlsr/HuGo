import 'dart:io';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:meta/meta.dart';
import 'package:uuid/uuid.dart';

import '../../app/screen_state.dart';
import '../../data/api_provider.dart';
import '../../data/repos/repo_result.dart';

/// Generated [ModelsApi] client sourced from [hugoApiProvider].
final modelsApiProvider = Provider<ModelsApi>((ref) {
  return ref.watch(hugoApiProvider).getModelsApi();
});

@immutable
class ModelProfilesState {
  const ModelProfilesState({
    this.status = HugoScreenStatus.loading,
    this.profiles = const <ModelProfile>[],
    this.selectedProfileId,
    this.catalog,
    this.policyBundle,
    this.effectivePolicy,
    this.testDecision,
    this.draftScope = ModelProfileScope.user,
    this.draftLockMode = ModelLockMode.curated,
    this.draftLockedProfileId,
    this.draftAllowLocalByok = true,
    this.draftAllowCustomProfileText = true,
    this.conflictMessage,
    this.statusMessage,
    this.errorMessage,
    this.isMutating = false,
  });

  final HugoScreenStatus status;
  final List<ModelProfile> profiles;
  final String? selectedProfileId;
  final SelectableModelCatalog? catalog;
  final AccountModelPolicyBundle? policyBundle;
  final EffectiveModelPolicy? effectivePolicy;
  final SelectDecision? testDecision;
  final ModelProfileScope draftScope;
  final ModelLockMode draftLockMode;
  final String? draftLockedProfileId;
  final bool draftAllowLocalByok;
  final bool draftAllowCustomProfileText;
  final String? conflictMessage;
  final String? statusMessage;
  final String? errorMessage;
  final bool isMutating;

  ModelProfile? get selectedProfile {
    if (profiles.isEmpty) return null;
    if (selectedProfileId != null) {
      for (final p in profiles) {
        if (p.id == selectedProfileId) return p;
      }
    }
    return profiles.first;
  }

  ModelProfilesState copyWith({
    HugoScreenStatus? status,
    List<ModelProfile>? profiles,
    String? selectedProfileId,
    bool clearSelection = false,
    SelectableModelCatalog? catalog,
    AccountModelPolicyBundle? policyBundle,
    EffectiveModelPolicy? effectivePolicy,
    SelectDecision? testDecision,
    bool clearTestDecision = false,
    ModelProfileScope? draftScope,
    ModelLockMode? draftLockMode,
    String? draftLockedProfileId,
    bool clearLockedProfile = false,
    bool? draftAllowLocalByok,
    bool? draftAllowCustomProfileText,
    String? conflictMessage,
    bool clearConflict = false,
    String? statusMessage,
    bool clearStatusMessage = false,
    String? errorMessage,
    bool clearError = false,
    bool? isMutating,
  }) {
    return ModelProfilesState(
      status: status ?? this.status,
      profiles: profiles ?? this.profiles,
      selectedProfileId:
          clearSelection ? null : (selectedProfileId ?? this.selectedProfileId),
      catalog: catalog ?? this.catalog,
      policyBundle: policyBundle ?? this.policyBundle,
      effectivePolicy: effectivePolicy ?? this.effectivePolicy,
      testDecision:
          clearTestDecision ? null : (testDecision ?? this.testDecision),
      draftScope: draftScope ?? this.draftScope,
      draftLockMode: draftLockMode ?? this.draftLockMode,
      draftLockedProfileId: clearLockedProfile
          ? null
          : (draftLockedProfileId ?? this.draftLockedProfileId),
      draftAllowLocalByok: draftAllowLocalByok ?? this.draftAllowLocalByok,
      draftAllowCustomProfileText:
          draftAllowCustomProfileText ?? this.draftAllowCustomProfileText,
      conflictMessage:
          clearConflict ? null : (conflictMessage ?? this.conflictMessage),
      statusMessage:
          clearStatusMessage ? null : (statusMessage ?? this.statusMessage),
      errorMessage: clearError ? null : (errorMessage ?? this.errorMessage),
      isMutating: isMutating ?? this.isMutating,
    );
  }
}

class ModelProfilesController extends Notifier<ModelProfilesState> {
  static const Uuid _uuid = Uuid();

  @override
  ModelProfilesState build() {
    final connectivity = ref.watch(connectivityStatusProvider);
    Future<void>.microtask(load);
    return ModelProfilesState(
      status: connectivity == ConnectivityStatus.offline
          ? HugoScreenStatus.offline
          : HugoScreenStatus.loading,
    );
  }

  Future<void> load() async {
    final api = ref.read(modelsApiProvider);
    final connectivity = ref.read(connectivityStatusProvider);
    if (state.profiles.isEmpty && state.effectivePolicy == null) {
      state = state.copyWith(
        status: HugoScreenStatus.loading,
        clearError: true,
        clearConflict: true,
      );
    }
    try {
      final profilesResp = await api.listModelProfiles(limit: 50);
      final catalogResp = await api.listSelectableModels();
      final policyResp = await api.getAccountModelPolicy();
      final effectiveResp = await api.getEffectiveModelPolicy();
      if (!ref.mounted) return;
      final items = profilesResp.data?.items ?? const <ModelProfile>[];
      final bundle = policyResp.data;
      final defaultPolicy = bundle?.defaultPolicy;
      final effective =
          effectiveResp.data ?? catalogResp.data?.effectivePolicy;
      final nextStatus = connectivity == ConnectivityStatus.offline
          ? HugoScreenStatus.offline
          : (items.isEmpty && defaultPolicy == null
              ? HugoScreenStatus.empty
              : HugoScreenStatus.ready);
      final chosenId = items.isNotEmpty
          ? (items.any((p) => p.id == state.selectedProfileId)
              ? state.selectedProfileId
              : items.first.id)
          : null;
      state = state.copyWith(
        status: nextStatus,
        profiles: items,
        selectedProfileId: chosenId,
        clearSelection: chosenId == null,
        catalog: catalogResp.data,
        policyBundle: bundle,
        effectivePolicy: effective,
        draftLockMode: defaultPolicy?.lockMode ??
            effective?.lockMode ??
            ModelLockMode.curated,
        draftLockedProfileId:
            defaultPolicy?.lockedProfileId ?? effective?.lockedProfileId,
        draftAllowLocalByok:
            defaultPolicy?.allowLocalByok ?? effective?.allowLocalByok ?? true,
        draftAllowCustomProfileText: defaultPolicy?.allowCustomProfileText ??
            effective?.allowCustomProfileText ??
            true,
        clearError: true,
      );
    } catch (err) {
      if (!ref.mounted) return;
      if (_isOfflineError(err)) {
        state = state.copyWith(
          status: HugoScreenStatus.offline,
          errorMessage: 'Offline — showing cached model profiles and policy.',
        );
      } else {
        state = state.copyWith(
          status: HugoScreenStatus.error,
          errorMessage: _describeError(err),
        );
      }
    }
  }

  void selectProfile(String profileId) {
    final found = state.profiles.where((p) => p.id == profileId);
    state = state.copyWith(
      selectedProfileId: profileId,
      draftScope: found.isNotEmpty ? found.first.scope : state.draftScope,
      clearTestDecision: true,
      clearConflict: true,
      clearStatusMessage: true,
    );
  }

  void setDraftScope(ModelProfileScope scope) {
    state = state.copyWith(draftScope: scope);
  }

  Future<bool> saveProfile({
    ModelProfile? existing,
    required String name,
    required String slug,
    required String instructions,
    required String fallbackModelRef,
    required ModelProfileScope scope,
    ModelReasoningEffort defaultReasoningEffort = ModelReasoningEffort.medium,
  }) async {
    if (name.trim().isEmpty || instructions.trim().isEmpty) return false;
    final api = ref.read(modelsApiProvider);
    state = state.copyWith(
      isMutating: true,
      clearConflict: true,
      clearStatusMessage: true,
    );
    try {
      ModelProfile? saved;
      if (existing != null) {
        final resp = await api.updateModelProfile(
          profileId: existing.id,
          idempotencyKey: _uuid.v4(),
          updateModelProfileRequest: UpdateModelProfileRequest(
            version: existing.version,
            slug: slug.trim().isEmpty ? existing.slug : slug.trim(),
            name: name.trim(),
            instructions: instructions.trim(),
            fallbackModelRef: fallbackModelRef.trim().isEmpty
                ? existing.fallbackModelRef
                : fallbackModelRef.trim(),
            defaultReasoningEffort: defaultReasoningEffort,
          ),
        );
        saved = resp.data;
      } else {
        final derivedSlug = slug.trim().isNotEmpty
            ? slug.trim()
            : name
                .trim()
                .toLowerCase()
                .replaceAll(RegExp(r'[^a-z0-9]+'), '-');
        final resp = await api.createModelProfile(
          idempotencyKey: _uuid.v4(),
          createModelProfileRequest: CreateModelProfileRequest(
            scope: scope,
            slug: derivedSlug,
            name: name.trim(),
            instructions: instructions.trim(),
            fallbackModelRef: fallbackModelRef.trim().isEmpty
                ? 'cloud:anthropic/claude-sonnet-4-5'
                : fallbackModelRef.trim(),
            defaultReasoningEffort: defaultReasoningEffort,
          ),
        );
        saved = resp.data;
      }
      if (!ref.mounted) return false;
      if (saved != null) {
        final exists = state.profiles.any((p) => p.id == saved!.id);
        final next = exists
            ? state.profiles
                .map((p) => p.id == saved!.id ? saved : p)
                .toList(growable: false)
            : <ModelProfile>[saved, ...state.profiles];
        state = state.copyWith(
          status: HugoScreenStatus.ready,
          profiles: next,
          selectedProfileId: saved.id,
          statusMessage:
              'Saved model profile "${saved.name}" (v${saved.version})',
          isMutating: false,
        );
        return true;
      }
      state = state.copyWith(isMutating: false);
      return false;
    } catch (err) {
      if (!ref.mounted) return false;
      state = state.copyWith(
        isMutating: false,
        conflictMessage: _isConflictError(err)
            ? 'Optimistic version conflict (409) saving profile.'
            : null,
        errorMessage: _isConflictError(err) ? null : _describeError(err),
      );
      return false;
    }
  }

  Future<void> deleteProfile(ModelProfile profile) async {
    final api = ref.read(modelsApiProvider);
    state = state.copyWith(
      isMutating: true,
      clearConflict: true,
      clearStatusMessage: true,
    );
    try {
      await api.deleteModelProfile(profileId: profile.id);
      if (!ref.mounted) return;
      final remaining = state.profiles
          .where((p) => p.id != profile.id)
          .toList(growable: false);
      state = state.copyWith(
        profiles: remaining,
        selectedProfileId: remaining.isNotEmpty ? remaining.first.id : null,
        clearSelection: remaining.isEmpty,
        statusMessage: 'Deleted profile "${profile.name}"',
        isMutating: false,
      );
    } catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        isMutating: false,
        conflictMessage: _isConflictError(err)
            ? 'Cannot delete "${profile.name}" (409): referenced by an active locked model policy.'
            : null,
        errorMessage: _isConflictError(err) ? null : _describeError(err),
      );
    }
  }

  Future<void> testProfile({
    String? profileId,
    String? profileText,
    String? fallbackModelRef,
    required String samplePrompt,
  }) async {
    if (samplePrompt.trim().isEmpty) return;
    final api = ref.read(modelsApiProvider);
    state = state.copyWith(isMutating: true, clearError: true);
    try {
      final resp = await api.testModelProfile(
        testModelProfileRequest: TestModelProfileRequest(
          profileId: profileId,
          profileText: profileText,
          fallbackModelRef: fallbackModelRef,
          samplePrompt: samplePrompt.trim(),
        ),
      );
      if (!ref.mounted) return;
      state = state.copyWith(
        testDecision: resp.data,
        statusMessage: resp.data != null
            ? 'Dry-run resolved ${resp.data!.resolvedTarget} (${resp.data!.reasoningEffort.value})'
            : null,
        isMutating: false,
      );
    } catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        isMutating: false,
        errorMessage: _describeError(err),
      );
    }
  }

  void setDraftLockMode(ModelLockMode mode) {
    final nextLockedId = mode == ModelLockMode.profileLocked
        ? (state.draftLockedProfileId ??
            (state.profiles.isNotEmpty ? state.profiles.first.id : null))
        : null;
    state = state.copyWith(
      draftLockMode: mode,
      draftLockedProfileId: nextLockedId,
      clearLockedProfile: nextLockedId == null,
    );
  }

  void setDraftLockedProfileId(String? id) {
    state = state.copyWith(
      draftLockedProfileId: id,
      clearLockedProfile: id == null,
    );
  }

  void toggleAllowLocalByok() {
    state = state.copyWith(draftAllowLocalByok: !state.draftAllowLocalByok);
  }

  void toggleAllowCustomProfileText() {
    state = state.copyWith(
      draftAllowCustomProfileText: !state.draftAllowCustomProfileText,
    );
  }

  Future<void> saveGovernancePolicy() async {
    final api = ref.read(modelsApiProvider);
    final currentVersion = state.policyBundle?.defaultPolicy?.version ?? 1;
    state = state.copyWith(
      isMutating: true,
      clearConflict: true,
      clearStatusMessage: true,
    );
    final allowedModes = switch (state.draftLockMode) {
      ModelLockMode.cloudAutoOnly => <ModelRoutingMode>[ModelRoutingMode.cloud],
      ModelLockMode.profileLocked => <ModelRoutingMode>[
          ModelRoutingMode.profile,
        ],
      ModelLockMode.curated => <ModelRoutingMode>[
          ModelRoutingMode.cloud,
          ModelRoutingMode.profile,
          ModelRoutingMode.manual,
        ],
      ModelLockMode.unrestricted => ModelRoutingMode.values.toList(),
    };
    try {
      final resp = await api.putAccountModelPolicy(
        idempotencyKey: _uuid.v4(),
        putAccountModelPolicyRequest: PutAccountModelPolicyRequest(
          lockMode: state.draftLockMode,
          allowedModes: allowedModes,
          lockedProfileId: state.draftLockMode == ModelLockMode.profileLocked
              ? state.draftLockedProfileId
              : null,
          allowLocalByok: state.draftAllowLocalByok,
          allowCustomProfileText: state.draftAllowCustomProfileText,
          version: currentVersion,
        ),
      );
      if (!ref.mounted) return;
      final saved = resp.data;
      final nextEffective = EffectiveModelPolicy(
        lockMode: saved?.lockMode ?? state.draftLockMode,
        allowedModes: saved?.allowedModes ?? allowedModes,
        lockedProfileId: saved?.lockedProfileId,
        defaultCloudModel: saved?.defaultCloudModel,
        allowedCloudModels: saved?.allowedCloudModels,
        allowedLocalProviders: saved?.allowedLocalProviders,
        allowLocalByok: saved?.allowLocalByok ?? state.draftAllowLocalByok,
        allowCustomProfileText: saved?.allowCustomProfileText ??
            state.draftAllowCustomProfileText,
        maxReasoningEffort:
            saved?.maxReasoningEffort ?? ModelReasoningEffort.high,
        maxCostTier: saved?.maxCostTier ?? ModelCostTier.flagship,
        appliedPolicyIds: <String>[if (saved != null) saved.id],
      );
      state = state.copyWith(
        policyBundle: saved != null
            ? AccountModelPolicyBundle(
                defaultPolicy: saved,
                items: state.policyBundle?.items ?? <AccountModelPolicy>[saved],
              )
            : state.policyBundle,
        effectivePolicy: nextEffective,
        statusMessage:
            'Saved governance policy: lock_mode = ${nextEffective.lockMode.value}',
        isMutating: false,
      );
    } catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        isMutating: false,
        conflictMessage: _isConflictError(err)
            ? 'Version conflict (409) saving account model policy.'
            : null,
        errorMessage: _isConflictError(err) ? null : _describeError(err),
      );
    }
  }

  static bool _isConflictError(Object err) =>
      err is DioException && err.response?.statusCode == 409;

  static bool _isOfflineError(Object err) {
    if (err is SocketException) return true;
    if (err is DioException) {
      return err.type == DioExceptionType.connectionError ||
          err.type == DioExceptionType.connectionTimeout ||
          err.error is SocketException;
    }
    return false;
  }

  static String _describeError(Object err) {
    if (err is DioException) {
      return err.message ?? 'Models API error (${err.response?.statusCode})';
    }
    return err.toString();
  }
}

final modelProfilesControllerProvider =
    NotifierProvider<ModelProfilesController, ModelProfilesState>(
  ModelProfilesController.new,
);
