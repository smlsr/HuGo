import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

/// Presentation-only composer pill (`S03 Chat` / `S38` live preview) obeying
/// `CR-010` (`D-068`, `D-069`) Auto Lockdown (`cloud_auto_only`) and
/// `profile_locked` policies with zero cross-feature imports.
class ModelSelectorPill extends StatelessWidget {
  const ModelSelectorPill({
    super.key,
    required this.selection,
    required this.effectivePolicy,
    this.lockedProfileName,
    this.onTap,
  });

  final ModelSelection selection;
  final EffectiveModelPolicy effectivePolicy;
  final String? lockedProfileName;
  final VoidCallback? onTap;

  bool get _isCloudAutoLocked =>
      effectivePolicy.lockMode == ModelLockMode.cloudAutoOnly;

  bool get _isProfileLocked =>
      effectivePolicy.lockMode == ModelLockMode.profileLocked;

  @override
  Widget build(BuildContext context) {
    if (_isCloudAutoLocked) {
      return Semantics(
        label: 'Managed by your organization — automatic cloud routing',
        child: Tooltip(
          message: 'Managed by your organization — automatic cloud routing',
          child: Row(
            key: const ValueKey<String>('model-selector-pill'),
            mainAxisSize: MainAxisSize.min,
            children: <Widget>[
              HugoStatusPill(
                kind: HugoStatusKind.info,
                icon: Icons.lock_outline,
                label: 'CLOUD (Managed)',
              ),
            ],
          ),
        ),
      );
    }

    if (_isProfileLocked) {
      return Semantics(
        label: 'Profile locked by organization policy',
        child: Row(
          key: const ValueKey<String>('model-selector-pill'),
          mainAxisSize: MainAxisSize.min,
          children: <Widget>[
            HugoStatusPill(
              kind: HugoStatusKind.warn,
              icon: Icons.lock_outline,
              label: lockedProfileName != null
                  ? 'PROFILE (Locked: $lockedProfileName)'
                  : 'PROFILE (Locked)',
            ),
          ],
        ),
      );
    }

    final label = switch (selection.mode) {
      ModelSelectionModeEnum.cloud => 'CLOUD · Auto',
      ModelSelectionModeEnum.profile =>
        'PROFILE · ${selection.profileId ?? "Custom"}',
      ModelSelectionModeEnum.manual =>
        'MANUAL · ${selection.modelRef ?? "Pick model"}',
    };

    return HugoChip(
      key: const ValueKey<String>('model-selector-pill'),
      label: label,
      icon: Icons.tune,
      selected: selection.mode != ModelSelectionModeEnum.cloud,
      onTap: onTap,
    );
  }
}

/// Presentation-only model selector sheet supporting `CLOUD`, `PROFILE`, and
/// `MANUAL` (`cloud:` & `local:` grouped with explicit text scope, capability,
/// and cost-tier labels) plus reasoning effort and inline profile saving.
class ModelPickerSheet extends StatefulWidget {
  const ModelPickerSheet({
    super.key,
    required this.initialSelection,
    required this.effectivePolicy,
    required this.profiles,
    required this.candidates,
    required this.onSelectionChanged,
    this.onSaveInlineProfile,
    this.onManageProfiles,
  });

  final ModelSelection initialSelection;
  final EffectiveModelPolicy effectivePolicy;
  final List<ModelProfile> profiles;
  final List<SelectionCandidate> candidates;
  final ValueChanged<ModelSelection> onSelectionChanged;
  final ValueChanged<String>? onSaveInlineProfile;
  final VoidCallback? onManageProfiles;

  @override
  State<ModelPickerSheet> createState() => _ModelPickerSheetState();
}

class _ModelPickerSheetState extends State<ModelPickerSheet> {
  late ModelSelectionModeEnum _mode;
  String? _selectedProfileId;
  String? _selectedModelRef;
  late ModelSelectionReasoningEffortEnum _effort;
  final TextEditingController _customTextController = TextEditingController();

  @override
  void initState() {
    super.initState();
    _mode = widget.initialSelection.mode;
    _selectedProfileId = widget.initialSelection.profileId ??
        (widget.profiles.isNotEmpty ? widget.profiles.first.id : null);
    _selectedModelRef = widget.initialSelection.modelRef ??
        (widget.candidates.isNotEmpty ? widget.candidates.first.modelRef : null);
    _effort = widget.initialSelection.reasoningEffort ??
        ModelSelectionReasoningEffortEnum.auto;
    if (widget.initialSelection.profileText != null) {
      _customTextController.text = widget.initialSelection.profileText!;
    }
  }

  @override
  void dispose() {
    _customTextController.dispose();
    super.dispose();
  }

  void _emit() {
    widget.onSelectionChanged(
      ModelSelection(
        mode: _mode,
        profileId: _mode == ModelSelectionModeEnum.profile
            ? _selectedProfileId
            : null,
        profileText: _mode == ModelSelectionModeEnum.profile &&
                _customTextController.text.trim().isNotEmpty
            ? _customTextController.text.trim()
            : null,
        modelRef: _mode == ModelSelectionModeEnum.manual
            ? _selectedModelRef
            : null,
        reasoningEffort: _effort,
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final policy = widget.effectivePolicy;
    final tokens = context.hugoTokens;
    final isLockedCloud = policy.lockMode == ModelLockMode.cloudAutoOnly;
    final canProfile = !isLockedCloud &&
        policy.allowedModes.contains(ModelRoutingMode.profile);
    final canManual = !isLockedCloud &&
        policy.allowedModes.contains(ModelRoutingMode.manual);
    final visibleCandidates = widget.candidates.where((c) {
      if (c.providerScope == ModelProviderScope.local &&
          !policy.allowLocalByok) {
        return false;
      }
      return true;
    }).toList(growable: false);

    return HugoSheet(
      title: 'Model Selection',
      subtitle: isLockedCloud
          ? 'Managed by your organization — automatic cloud routing'
          : 'Choose CLOUD auto, a natural-language PROFILE, or a MANUAL model.',
      child: SingleChildScrollView(
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          mainAxisSize: MainAxisSize.min,
          children: <Widget>[
            Wrap(
              spacing: 8,
              runSpacing: 8,
              children: <Widget>[
                HugoChip(
                  key: const ValueKey<String>('model-mode-cloud'),
                  label: 'CLOUD',
                  selected: _mode == ModelSelectionModeEnum.cloud,
                  onTap: () {
                    setState(() => _mode = ModelSelectionModeEnum.cloud);
                    _emit();
                  },
                ),
                if (canProfile)
                  HugoChip(
                    key: const ValueKey<String>('model-mode-profile'),
                    label: 'PROFILE',
                    selected: _mode == ModelSelectionModeEnum.profile,
                    onTap: () {
                      setState(() => _mode = ModelSelectionModeEnum.profile);
                      _emit();
                    },
                  ),
                if (canManual)
                  HugoChip(
                    key: const ValueKey<String>('model-mode-manual'),
                    label: 'MANUAL',
                    selected: _mode == ModelSelectionModeEnum.manual,
                    onTap: () {
                      setState(() => _mode = ModelSelectionModeEnum.manual);
                      _emit();
                    },
                  ),
              ],
            ),
            const SizedBox(height: 12),
            if (_mode == ModelSelectionModeEnum.profile && canProfile) ...<Widget>[
              Wrap(
                spacing: 6,
                runSpacing: 6,
                children: <Widget>[
                  for (var i = 0; i < widget.profiles.length; i++)
                    HugoChip(
                      key: i == 0
                          ? const ValueKey<String>('model-profile-pick')
                          : ValueKey<String>(
                              'model-profile-pick-${widget.profiles[i].id}',
                            ),
                      label: widget.profiles[i].name,
                      selected: _selectedProfileId == widget.profiles[i].id,
                      onTap: () {
                        setState(
                          () => _selectedProfileId = widget.profiles[i].id,
                        );
                        _emit();
                      },
                    ),
                ],
              ),
              if (policy.allowCustomProfileText) ...<Widget>[
                const SizedBox(height: 10),
                HugoTextField(
                  key: const ValueKey<String>('model-profile-custom-input'),
                  controller: _customTextController,
                  label: 'Ad-hoc routing instructions',
                  hintText: 'Use fast cloud models for Q&A, deep reasoning for code',
                  onChanged: (_) => _emit(),
                ),
                const SizedBox(height: 8),
                if (widget.onSaveInlineProfile != null)
                  HugoButton(
                    key: const ValueKey<String>('model-profile-save-inline'),
                    label: 'Save as profile',
                    size: HugoButtonSize.sm,
                    variant: HugoButtonVariant.secondary,
                    onPressed: () {
                      final text = _customTextController.text.trim();
                      if (text.isNotEmpty) {
                        widget.onSaveInlineProfile!(text);
                      }
                    },
                  ),
              ],
            ],
            if (_mode == ModelSelectionModeEnum.manual && canManual) ...<Widget>[
              for (var i = 0; i < visibleCandidates.length; i++) ...<Widget>[
                HugoListRow(
                  key: i == 0
                      ? const ValueKey<String>('model-manual-pick')
                      : ValueKey<String>(
                          'model-manual-pick-${visibleCandidates[i].modelRef}',
                        ),
                  title:
                      '${visibleCandidates[i].displayName ?? visibleCandidates[i].modelId} (${visibleCandidates[i].modelRef})',
                  subtitle: _candidateSubtitle(visibleCandidates[i]),
                  selected: _selectedModelRef == visibleCandidates[i].modelRef,
                  trailing: Wrap(
                    spacing: 4,
                    children: <Widget>[
                      HugoStatusPill(
                        kind: visibleCandidates[i].providerScope ==
                                ModelProviderScope.cloud
                            ? HugoStatusKind.info
                            : HugoStatusKind.ok,
                        label: visibleCandidates[i].providerScope ==
                                ModelProviderScope.cloud
                            ? 'Cloud'
                            : 'Local',
                      ),
                      HugoStatusPill(
                        kind: HugoStatusKind.idle,
                        label: visibleCandidates[i].costTier.value,
                      ),
                    ],
                  ),
                  onTap: () {
                    setState(
                      () => _selectedModelRef = visibleCandidates[i].modelRef,
                    );
                    _emit();
                  },
                ),
                const SizedBox(height: 6),
              ],
            ],
            const SizedBox(height: 12),
            Text(
              'Reasoning Effort',
              style: TextStyle(
                fontSize: tokens.typeCaptionSize,
                color: tokens.inkSecondary,
              ),
            ),
            const SizedBox(height: 6),
            Wrap(
              spacing: 6,
              runSpacing: 6,
              children: <Widget>[
                for (var i = 0;
                    i < ModelSelectionReasoningEffortEnum.values.length;
                    i++)
                  HugoChip(
                    key: i == 0
                        ? const ValueKey<String>('model-effort-pick')
                        : ValueKey<String>(
                            'model-effort-${ModelSelectionReasoningEffortEnum.values[i].value}',
                          ),
                    label: ModelSelectionReasoningEffortEnum.values[i].value,
                    selected:
                        _effort == ModelSelectionReasoningEffortEnum.values[i],
                    onTap: () {
                      setState(
                        () => _effort =
                            ModelSelectionReasoningEffortEnum.values[i],
                      );
                      _emit();
                    },
                  ),
              ],
            ),
            if (widget.onManageProfiles != null) ...<Widget>[
              const SizedBox(height: 12),
              HugoButton(
                key: const ValueKey<String>('model-manage-profiles'),
                label: 'Manage model profiles',
                variant: HugoButtonVariant.ghost,
                onPressed: widget.onManageProfiles,
              ),
            ],
          ],
        ),
      ),
    );
  }

  static String _candidateSubtitle(SelectionCandidate c) {
    final caps = <String>[
      if (c.supportsTools == true) 'Tools',
      if (c.supportsVision == true) 'Vision',
      if (c.supportsReasoningEffort == true) 'Thinking',
    ];
    return '${c.provider} · ${caps.isEmpty ? "Standard" : caps.join(" · ")}';
  }
}
