import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import '../../data/repos/bot_repository.dart';
import '../../data/repos/repo_result.dart';
import 'controller.dart';
import 'model_selector_widgets.dart';

/// `S38 Model Profiles & Governance` (`/models/profiles`,
/// `/portal/model-governance`).
///
/// Manages natural-language routing profiles (`user`, `bot`, `account` scopes),
/// interactive `testModelProfile` dry-run simulation, and admin governance
/// policies including `cloud_auto_only` Auto Lockdown, `profile_locked`, and
/// `curated` allowlists (`CR-010`, `D-068`, `D-069`).
class ModelProfilesScreen extends ConsumerStatefulWidget {
  const ModelProfilesScreen({
    super.key,
    this.governanceMode = false,
  });

  final bool governanceMode;

  @override
  ConsumerState<ModelProfilesScreen> createState() =>
      _ModelProfilesScreenState();
}

class _ModelProfilesScreenState extends ConsumerState<ModelProfilesScreen> {
  final TextEditingController _nameController = TextEditingController();
  final TextEditingController _slugController = TextEditingController();
  final TextEditingController _instructionsController = TextEditingController();
  final TextEditingController _fallbackController = TextEditingController(
    text: 'cloud:anthropic/claude-sonnet-4-5',
  );
  final TextEditingController _samplePromptController = TextEditingController(
    text: 'Refactor the billing reconciliation job with full unit tests',
  );

  bool _creatingNew = false;
  String? _syncedProfileId;
  int? _syncedProfileVersion;
  ModelSelection _previewSelection = ModelSelection(
    mode: ModelSelectionModeEnum.cloud,
    reasoningEffort: ModelSelectionReasoningEffortEnum.auto,
  );

  @override
  void dispose() {
    _nameController.dispose();
    _slugController.dispose();
    _instructionsController.dispose();
    _fallbackController.dispose();
    _samplePromptController.dispose();
    super.dispose();
  }

  void _syncProfileEditor(ModelProfile? profile) {
    if (_creatingNew || profile == null) return;
    if (_syncedProfileId == profile.id &&
        _syncedProfileVersion == profile.version) {
      return;
    }
    _syncedProfileId = profile.id;
    _syncedProfileVersion = profile.version;
    _nameController.text = profile.name;
    _slugController.text = profile.slug;
    _instructionsController.text = profile.instructions;
    _fallbackController.text = profile.fallbackModelRef;
  }

  void _startNewProfile() {
    ref
        .read(modelProfilesControllerProvider.notifier)
        .setDraftScope(ModelProfileScope.user);
    setState(() {
      _creatingNew = true;
      _syncedProfileId = null;
      _syncedProfileVersion = null;
      _nameController.clear();
      _slugController.clear();
      _instructionsController.clear();
      _fallbackController.text = 'cloud:anthropic/claude-sonnet-4-5';
    });
  }

  Future<void> _confirmDeleteProfile(ModelProfile profile) async {
    final confirmed = await showHugoDialog<bool>(
      context: context,
      builder: (BuildContext dialogContext) => HugoDialog(
        title: 'Delete model profile?',
        description:
            'Delete "${profile.name}" (${profile.slug}). Profiles referenced by an active locked policy cannot be deleted.',
        actions: <Widget>[
          HugoButton(
            key: const ValueKey<String>('profile-delete-cancel'),
            label: 'Cancel',
            variant: HugoButtonVariant.ghost,
            onPressed: () => Navigator.of(dialogContext).pop(false),
          ),
          HugoButton(
            key: const ValueKey<String>('profile-delete-confirm'),
            label: 'Delete',
            variant: HugoButtonVariant.danger,
            onPressed: () => Navigator.of(dialogContext).pop(true),
          ),
        ],
      ),
    );
    if (confirmed == true) {
      await ref
          .read(modelProfilesControllerProvider.notifier)
          .deleteProfile(profile);
    }
  }

  @override
  Widget build(BuildContext context) {
    final state = ref.watch(modelProfilesControllerProvider);
    final controller = ref.read(modelProfilesControllerProvider.notifier);
    final availableBots = ref.watch(botsSnapshotProvider).maybeWhen(
          data: (CachedSnapshot<List<Bot>> snap) => snap.data
              .where(
                (b) => b.id != null && b.id!.trim().isNotEmpty && b.deletedAt == null,
              )
              .toList(growable: false),
          orElse: () => const <Bot>[],
        );
    final perms = ref.watch(shellPermissionsProvider).maybeWhen(
          data: (ShellPermissions p) => p,
          orElse: ShellPermissions.empty,
        );
    final canProfileWrite = perms.can('model_profile', 'write');
    final canProfileAdmin = perms.can('model_profile', 'admin');
    final canPolicyAdmin = perms.can('model_policy', 'admin');
    final tokens = context.hugoTokens;

    final selected = state.selectedProfile;
    _syncProfileEditor(selected);

    final bool canEditCurrentProfile;
    if (_creatingNew) {
      canEditCurrentProfile = state.draftScope == ModelProfileScope.account
          ? canProfileAdmin
          : (canProfileWrite || canProfileAdmin);
    } else if (selected != null) {
      canEditCurrentProfile =
          (selected.scope == ModelProfileScope.account || selected.lockedByOrg)
              ? canProfileAdmin
              : (canProfileWrite || canProfileAdmin);
    } else {
      canEditCurrentProfile = false;
    }

    final effective = state.effectivePolicy;
    final lockedProfileMatch = effective?.lockedProfileId != null
        ? state.profiles.where((p) => p.id == effective!.lockedProfileId)
        : const Iterable<ModelProfile>.empty();
    final lockedProfileName =
        lockedProfileMatch.isNotEmpty ? lockedProfileMatch.first.name : null;

    final effectiveStatus =
        (state.status == HugoScreenStatus.empty && _creatingNew)
            ? HugoScreenStatus.ready
            : state.status;
    final effectiveDraftBotId = state.draftBotId ??
        (availableBots.isNotEmpty ? availableBots.first.id : null);

    return HugoScreenStateView(
      status: effectiveStatus,
      title: widget.governanceMode
          ? 'Model Governance'
          : 'Model Profiles & Governance',
      emptyMessage:
          'No model routing profiles or governance policies configured yet.',
      errorMessage:
          state.errorMessage ?? 'Unable to load model profiles & governance.',
      offlineMessage:
          'Offline — showing cached model profiles and effective governance policy.',
      onRetry: controller.load,
      animateSkeleton: false,
      emptyAction: (canProfileWrite || canProfileAdmin)
          ? HugoButton(
              key: const ValueKey<String>('profile-new'),
              label: 'New profile',
              onPressed: _startNewProfile,
            )
          : null,
      readyChild: SingleChildScrollView(
        key: const ValueKey<String>('model-profiles-page'),
        padding: const EdgeInsets.all(20),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: <Widget>[
            Row(
              children: <Widget>[
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: <Widget>[
                      Text(
                        widget.governanceMode
                            ? 'Model Governance'
                            : 'Model Profiles & Governance',
                        style: Theme.of(context).textTheme.headlineSmall,
                      ),
                      const SizedBox(height: 4),
                      Text(
                        'Author natural-language model routing profiles, test sample prompts, and govern organization Auto Lockdown policies.',
                        style: TextStyle(
                          fontSize: tokens.typeBodySize,
                          color: tokens.inkSecondary,
                        ),
                      ),
                    ],
                  ),
                ),
                if (effective != null)
                  ModelSelectorPill(
                    selection: _previewSelection,
                    effectivePolicy: effective,
                    lockedProfileName: lockedProfileName,
                    onTap: () => showHugoSheet<void>(
                      context: context,
                      builder: (BuildContext sheetContext) => ModelPickerSheet(
                        initialSelection: _previewSelection,
                        effectivePolicy: effective,
                        profiles: state.profiles,
                        candidates: state.catalog?.items ??
                            const <SelectionCandidate>[],
                        onSelectionChanged: (ModelSelection next) =>
                            setState(() => _previewSelection = next),
                      ),
                    ),
                  ),
              ],
            ),
            const SizedBox(height: 12),
            if (effective != null)
              _GovernanceBanner(
                key: const ValueKey<String>('effective-model-policy-banner'),
                effective: effective,
              ),
            if (state.errorMessage != null) ...<Widget>[
              const SizedBox(height: 10),
              _ProfileCallout(
                key: const ValueKey<String>('model-profiles-error-banner'),
                kind: HugoStatusKind.error,
                label: 'Error',
                text: state.errorMessage!,
              ),
            ],
            if (state.statusMessage != null) ...<Widget>[
              const SizedBox(height: 10),
              _ProfileCallout(
                key: const ValueKey<String>('model-profiles-status-banner'),
                kind: HugoStatusKind.ok,
                label: 'Updated',
                text: state.statusMessage!,
              ),
            ],
            if (state.conflictMessage != null) ...<Widget>[
              const SizedBox(height: 10),
              _ProfileCallout(
                key: const ValueKey<String>('model-profiles-conflict-banner'),
                kind: HugoStatusKind.warn,
                label: 'Conflict 409',
                text: state.conflictMessage!,
              ),
            ],
            const SizedBox(height: 16),
            // 1. Saved profiles list + New Profile action
            Row(
              children: <Widget>[
                Expanded(
                  child: Text(
                    'Routing Profiles (${state.profiles.length})',
                    style: Theme.of(context).textTheme.titleMedium,
                  ),
                ),
                if (canProfileWrite || canProfileAdmin)
                  HugoButton(
                    key: const ValueKey<String>('profile-new'),
                    label: 'New profile',
                    leadingIcon: Icons.add,
                    onPressed: _startNewProfile,
                  ),
              ],
            ),
            const SizedBox(height: 8),
            for (final profile in state.profiles) ...<Widget>[
              HugoListRow(
                key: ValueKey<String>('model-profile-row-${profile.id}'),
                title: '${profile.name} (${profile.slug})',
                subtitle:
                    'Scope: ${profile.scope.value} · Fallback: ${profile.fallbackModelRef} · '
                    'Effort: ${profile.defaultReasoningEffort.value}',
                selected: !_creatingNew && selected?.id == profile.id,
                trailing: Wrap(
                  spacing: 6,
                  children: <Widget>[
                    HugoStatusPill(
                      kind: profile.lockedByOrg
                          ? HugoStatusKind.warn
                          : HugoStatusKind.info,
                      label: profile.lockedByOrg
                          ? 'Org Locked'
                          : profile.scope.value,
                    ),
                    if (profile.isDefault)
                      HugoStatusPill(kind: HugoStatusKind.ok, label: 'Default'),
                  ],
                ),
                onTap: () {
                  setState(() => _creatingNew = false);
                  controller.selectProfile(profile.id);
                },
              ),
              const SizedBox(height: 8),
            ],
            const SizedBox(height: 14),
            // 2. Natural-language Profile Editor + Test Profile Simulator
            DecoratedBox(
              key: const ValueKey<String>('profile-editor-card'),
              decoration: BoxDecoration(
                color: tokens.surfaceCard,
                borderRadius: BorderRadius.circular(tokens.radiusLg),
                border: Border.all(color: tokens.fillBorder),
              ),
              child: Padding(
                padding: const EdgeInsets.all(16),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: <Widget>[
                    Text(
                      _creatingNew
                          ? 'Create Model Profile'
                          : 'Edit Profile · ${selected?.name ?? "None"}',
                      style: Theme.of(context).textTheme.titleMedium,
                    ),
                    const SizedBox(height: 10),
                    Wrap(
                      spacing: 8,
                      runSpacing: 8,
                      children: <Widget>[
                        HugoButton(
                          key: const ValueKey<String>('profile-scope-pick'),
                          label: 'Scope: ${state.draftScope.value}',
                          variant: HugoButtonVariant.secondary,
                          onPressed: (_creatingNew &&
                                  (canProfileWrite || canProfileAdmin))
                              ? () {
                                  final allowed = <ModelProfileScope>[
                                    ModelProfileScope.user,
                                    ModelProfileScope.bot,
                                    if (canProfileAdmin)
                                      ModelProfileScope.account,
                                  ];
                                  final idx = allowed.indexOf(state.draftScope);
                                  final next =
                                      allowed[(idx + 1) % allowed.length];
                                  controller.setDraftScope(
                                    next,
                                    defaultBotId: availableBots.isNotEmpty
                                        ? availableBots.first.id
                                        : null,
                                  );
                                }
                              : null,
                        ),
                      ],
                    ),
                    if (_creatingNew &&
                        state.draftScope == ModelProfileScope.bot) ...<Widget>[
                      const SizedBox(height: 8),
                      if (availableBots.isEmpty)
                        Text(
                          'No bots available in this tenant for a bot-scoped profile.',
                          style: TextStyle(
                            fontSize: tokens.typeCaptionSize,
                            color: tokens.statusWarn,
                          ),
                        )
                      else
                        Wrap(
                          spacing: 6,
                          runSpacing: 6,
                          children: <Widget>[
                            for (final bot in availableBots)
                              HugoChip(
                                key: ValueKey<String>(
                                  'profile-bot-pick-${bot.id}',
                                ),
                                label: bot.name ?? bot.id ?? 'Bot',
                                selected: effectiveDraftBotId == bot.id,
                                onTap: () => controller.setDraftBotId(bot.id),
                              ),
                          ],
                        ),
                    ],
                    const SizedBox(height: 10),
                    HugoTextField(
                      key: const ValueKey<String>('profile-name-input'),
                      controller: _nameController,
                      label: 'Profile name',
                      enabled: canEditCurrentProfile && !state.isMutating,
                    ),
                    const SizedBox(height: 10),
                    HugoTextField(
                      key: const ValueKey<String>('profile-slug-input'),
                      controller: _slugController,
                      label: 'Slug',
                      enabled: canEditCurrentProfile && !state.isMutating,
                    ),
                    const SizedBox(height: 10),
                    HugoTextField(
                      key: const ValueKey<String>('profile-instructions-input'),
                      controller: _instructionsController,
                      label: 'Natural-language routing instructions',
                      maxLines: 4,
                      enabled: canEditCurrentProfile && !state.isMutating,
                    ),
                    const SizedBox(height: 10),
                    HugoTextField(
                      key: const ValueKey<String>('profile-fallback-input'),
                      controller: _fallbackController,
                      label: 'Fallback model reference (cloud: or local:)',
                      enabled: canEditCurrentProfile && !state.isMutating,
                    ),
                    const SizedBox(height: 12),
                    Wrap(
                      spacing: 8,
                      runSpacing: 8,
                      children: <Widget>[
                        if (canEditCurrentProfile)
                          HugoButton(
                            key: const ValueKey<String>('profile-save'),
                            label: _creatingNew
                                ? 'Create profile'
                                : 'Save profile',
                            loading: state.isMutating,
                            onPressed: (state.isMutating ||
                                    (_creatingNew &&
                                        state.draftScope ==
                                            ModelProfileScope.bot &&
                                        (effectiveDraftBotId == null ||
                                            effectiveDraftBotId.isEmpty)))
                                ? null
                                : () async {
                                    final ok = await controller.saveProfile(
                                      existing: _creatingNew ? null : selected,
                                      name: _nameController.text,
                                      slug: _slugController.text,
                                      instructions:
                                          _instructionsController.text,
                                      fallbackModelRef:
                                          _fallbackController.text,
                                      scope: state.draftScope,
                                      botId: state.draftScope ==
                                              ModelProfileScope.bot
                                          ? effectiveDraftBotId
                                          : null,
                                    );
                                    if (ok && mounted) {
                                      setState(() => _creatingNew = false);
                                    }
                                  },
                          ),
                        if (canEditCurrentProfile &&
                            !_creatingNew &&
                            selected != null)
                          HugoButton(
                            key: const ValueKey<String>('profile-delete'),
                            label: 'Delete profile',
                            variant: HugoButtonVariant.danger,
                            onPressed: state.isMutating
                                ? null
                                : () => _confirmDeleteProfile(selected),
                          ),
                      ],
                    ),
                    const SizedBox(height: 16),
                    Text(
                      'Test Profile Dry-Run Simulator',
                      style: Theme.of(context).textTheme.titleSmall,
                    ),
                    const SizedBox(height: 8),
                    HugoTextField(
                      key: const ValueKey<String>('profile-test-prompt-input'),
                      controller: _samplePromptController,
                      label: 'Sample prompt',
                      maxLines: 2,
                    ),
                    const SizedBox(height: 8),
                    HugoButton(
                      key: const ValueKey<String>('profile-test-run'),
                      label: 'Test profile',
                      variant: HugoButtonVariant.secondary,
                      onPressed: state.isMutating
                          ? null
                          : () {
                              final draftText =
                                  _instructionsController.text.trim();
                              final isUnmodifiedSaved = !_creatingNew &&
                                  selected != null &&
                                  draftText == selected.instructions.trim();
                              controller.testProfile(
                                profileId:
                                    isUnmodifiedSaved ? selected.id : null,
                                profileText:
                                    isUnmodifiedSaved ? null : draftText,
                                fallbackModelRef: _fallbackController.text,
                                samplePrompt: _samplePromptController.text,
                              );
                            },
                    ),
                    if (state.testDecision != null) ...<Widget>[
                      const SizedBox(height: 10),
                      _ProfileCallout(
                        key: const ValueKey<String>('profile-test-result'),
                        kind: HugoStatusKind.info,
                        label: state.testDecision!.providerScope.value,
                        text:
                            'Target: ${state.testDecision!.resolvedTarget} · '
                            'Effort: ${state.testDecision!.reasoningEffort.value} · '
                            'Complexity: ${state.testDecision!.complexity?.value ?? "n/a"} · '
                            '${state.testDecision!.rationaleShort ?? ""}',
                      ),
                    ],
                  ],
                ),
              ),
            ),
            // 3. Admin Governance & Auto Lockdown panel (`model_policy:admin`)
            if (canPolicyAdmin) ...<Widget>[
              const SizedBox(height: 20),
              DecoratedBox(
                key: const ValueKey<String>('model-governance-card'),
                decoration: BoxDecoration(
                  color: tokens.surfaceCard,
                  borderRadius: BorderRadius.circular(tokens.radiusLg),
                  border: Border.all(color: tokens.fillBorderStrong),
                ),
                child: Padding(
                  padding: const EdgeInsets.all(16),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: <Widget>[
                      Row(
                        children: <Widget>[
                          Expanded(
                            child: Text(
                              'Organization Model Governance',
                              style: Theme.of(context).textTheme.titleMedium,
                            ),
                          ),
                          HugoStatusPill(
                            kind: state.draftLockMode ==
                                    ModelLockMode.cloudAutoOnly
                                ? HugoStatusKind.warn
                                : HugoStatusKind.info,
                            label: _lockModeLabel(state.draftLockMode),
                          ),
                        ],
                      ),
                      const SizedBox(height: 12),
                      Wrap(
                        spacing: 8,
                        runSpacing: 8,
                        children: <Widget>[
                          HugoButton(
                            key: const ValueKey<String>('policy-lock-mode-pick'),
                            label:
                                'Lock mode: ${_lockModeLabel(state.draftLockMode)}',
                            variant: HugoButtonVariant.secondary,
                            onPressed: () {
                              const modes = ModelLockMode.values;
                              final next = modes[
                                  (modes.indexOf(state.draftLockMode) + 1) %
                                      modes.length];
                              controller.setDraftLockMode(next);
                            },
                          ),
                          if (state.draftLockMode ==
                                  ModelLockMode.profileLocked &&
                              state.profiles.isNotEmpty)
                            HugoButton(
                              key: const ValueKey<String>(
                                'policy-locked-profile-pick',
                              ),
                              label:
                                  'Locked profile: ${_lockedProfileName(state)}',
                              variant: HugoButtonVariant.secondary,
                              onPressed: () {
                                final ids = state.profiles
                                    .map((p) => p.id)
                                    .toList(growable: false);
                                final currentIdx = state.draftLockedProfileId !=
                                        null
                                    ? ids.indexOf(state.draftLockedProfileId!)
                                    : -1;
                                final nextId =
                                    ids[(currentIdx + 1) % ids.length];
                                controller.setDraftLockedProfileId(nextId);
                              },
                            ),
                        ],
                      ),
                      const SizedBox(height: 10),
                      Wrap(
                        spacing: 8,
                        runSpacing: 8,
                        children: <Widget>[
                          HugoChip(
                            key: const ValueKey<String>(
                              'policy-allow-local-toggle',
                            ),
                            label: state.draftAllowLocalByok
                                ? 'Local BYOK: Allowed'
                                : 'Local BYOK: Blocked',
                            selected: state.draftAllowLocalByok,
                            onTap: state.draftLockMode ==
                                    ModelLockMode.cloudAutoOnly
                                ? null
                                : controller.toggleAllowLocalByok,
                          ),
                          HugoChip(
                            key: const ValueKey<String>(
                              'policy-allow-custom-toggle',
                            ),
                            label: state.draftAllowCustomProfileText
                                ? 'Custom profile text: Allowed'
                                : 'Custom profile text: Blocked',
                            selected: state.draftAllowCustomProfileText,
                            onTap: (state.draftLockMode ==
                                        ModelLockMode.cloudAutoOnly ||
                                    state.draftLockMode ==
                                        ModelLockMode.profileLocked)
                                ? null
                                : controller.toggleAllowCustomProfileText,
                          ),
                        ],
                      ),
                      const SizedBox(height: 12),
                      HugoButton(
                        key: const ValueKey<String>('policy-save'),
                        label: 'Save governance policy',
                        loading: state.isMutating,
                        onPressed: (state.isMutating ||
                                (state.draftLockMode ==
                                        ModelLockMode.profileLocked &&
                                    (state.draftLockedProfileId == null ||
                                        state.draftLockedProfileId!.isEmpty)))
                            ? null
                            : controller.saveGovernancePolicy,
                      ),
                    ],
                  ),
                ),
              ),
            ],
          ],
        ),
      ),
    );
  }

  static String _lockedProfileName(ModelProfilesState state) {
    final id = state.draftLockedProfileId;
    if (id != null) {
      for (final p in state.profiles) {
        if (p.id == id) return p.name;
      }
    }
    return state.profiles.first.name;
  }

  static String _lockModeLabel(ModelLockMode mode) => switch (mode) {
        ModelLockMode.unrestricted => 'Unrestricted',
        ModelLockMode.curated => 'Curated',
        ModelLockMode.profileLocked => 'Profile Locked',
        ModelLockMode.cloudAutoOnly => 'Cloud Auto Only (Auto Lockdown)',
      };
}

class _GovernanceBanner extends StatelessWidget {
  const _GovernanceBanner({
    super.key,
    required this.effective,
  });

  final EffectiveModelPolicy effective;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final isLockdown = effective.lockMode == ModelLockMode.cloudAutoOnly;
    return DecoratedBox(
      decoration: BoxDecoration(
        color: tokens.surfaceElevated,
        borderRadius: BorderRadius.circular(tokens.radiusMd),
        border: Border.all(color: tokens.fillBorderStrong),
      ),
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 10),
        child: Row(
          children: <Widget>[
            HugoStatusPill(
              kind: isLockdown ? HugoStatusKind.warn : HugoStatusKind.ok,
              label: isLockdown
                  ? 'CLOUD (Managed)'
                  : effective.lockMode.value,
            ),
            const SizedBox(width: 10),
            Expanded(
              child: Text(
                isLockdown
                    ? 'Managed by your organization — automatic cloud routing'
                    : 'Effective policy: ${effective.lockMode.value} · '
                        'Local BYOK: ${effective.allowLocalByok ? "allowed" : "blocked"} · '
                        'Max effort: ${effective.maxReasoningEffort.value}',
                style: TextStyle(
                  fontSize: tokens.typeBodySize,
                  color: tokens.inkPrimary,
                ),
              ),
            ),
          ],
        ),
      ),
    );
  }
}

class _ProfileCallout extends StatelessWidget {
  const _ProfileCallout({
    super.key,
    required this.kind,
    required this.label,
    required this.text,
  });

  final HugoStatusKind kind;
  final String label;
  final String text;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    return DecoratedBox(
      decoration: BoxDecoration(
        color: tokens.surfaceElevated,
        borderRadius: BorderRadius.circular(tokens.radiusMd),
        border: Border.all(color: tokens.fillBorderStrong),
      ),
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 10),
        child: Row(
          children: <Widget>[
            HugoStatusPill(kind: kind, label: label),
            const SizedBox(width: 10),
            Expanded(
              child: Text(
                text,
                style: TextStyle(
                  fontSize: tokens.typeBodySize,
                  color: tokens.inkPrimary,
                ),
              ),
            ),
          ],
        ),
      ),
    );
  }
}
