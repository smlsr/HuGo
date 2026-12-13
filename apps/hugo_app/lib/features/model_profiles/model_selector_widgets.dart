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

/// Glob matcher mirroring `internal/inference/selector/policy.go`'s `globMatch`:
/// supports `*` (matching any sequence including `/`) and `?` (matching one rune).
bool modelPolicyGlobMatch(String pattern, String value) {
  if (pattern == '*') return true;
  if (!pattern.contains('*') && !pattern.contains('?')) {
    return pattern == value;
  }
  final p = pattern.runes.toList(growable: false);
  final v = value.runes.toList(growable: false);
  var pi = 0;
  var vi = 0;
  var starIdx = -1;
  var matchIdx = 0;
  while (vi < v.length) {
    if (pi < p.length && (p[pi] == 0x3F /* ? */ || p[pi] == v[vi])) {
      pi++;
      vi++;
    } else if (pi < p.length && p[pi] == 0x2A /* * */) {
      starIdx = pi;
      matchIdx = vi;
      pi++;
    } else if (starIdx != -1) {
      pi = starIdx + 1;
      matchIdx++;
      vi = matchIdx;
    } else {
      return false;
    }
  }
  while (pi < p.length && p[pi] == 0x2A /* * */) {
    pi++;
  }
  return pi == p.length;
}

/// Case-sensitive cloud model allowlist matcher mirroring
/// `internal/inference/selector/policy.go`'s `AllowsCandidateRef` /
/// `matchesAnyGlob(canon, policy.AllowedCloudModels, false)` and
/// `pkg/ports/modelselect/types.go`'s `EffectiveModelPolicy.AllowsCloudModel`:
/// matches strictly against canonical `cloud:<provider>/<model>` and returns
/// `false` when [patterns] contains only blank entries.
bool matchesAllowedCloudModel(
  SelectionCandidate candidate,
  List<String> patterns,
) {
  final trimmedRef = candidate.modelRef.trim();
  final String canonRef;
  if (trimmedRef.startsWith('cloud:')) {
    canonRef = trimmedRef;
  } else if (!trimmedRef.contains(':') && trimmedRef.contains('/')) {
    canonRef = 'cloud:$trimmedRef';
  } else {
    final provider = candidate.provider.trim();
    final modelId = candidate.modelId.trim();
    if (provider.isEmpty || modelId.isEmpty) return false;
    canonRef = 'cloud:$provider/$modelId';
  }
  for (final raw in patterns) {
    final p = raw.trim();
    if (p.isEmpty) continue;
    if (modelPolicyGlobMatch(p, canonRef)) return true;
  }
  return false;
}

/// Case-insensitive local provider allowlist matcher mirroring
/// `internal/inference/selector/policy.go`'s `matchesAnyLocalProviderGlob` and
/// `pkg/ports/modelselect/types.go`'s `EffectiveModelPolicy.AllowsLocalProvider`:
/// returns `false` when [patterns] contains only blank entries.
bool matchesAllowedLocalProvider(
  SelectionCandidate candidate,
  List<String> patterns,
) {
  final normProvider = candidate.provider.trim().toLowerCase();
  final trimmedRef = candidate.modelRef.trim().toLowerCase();
  final String normRef;
  if (trimmedRef.startsWith('local:')) {
    normRef = trimmedRef;
  } else if (!trimmedRef.contains(':') && trimmedRef.contains('/')) {
    normRef = 'local:$trimmedRef';
  } else if (normProvider.isNotEmpty && candidate.modelId.trim().isNotEmpty) {
    normRef = 'local:$normProvider/${candidate.modelId.trim().toLowerCase()}';
  } else {
    normRef = trimmedRef;
  }
  for (final raw in patterns) {
    final p = raw.trim().toLowerCase();
    if (p.isEmpty) continue;
    if (p.startsWith('local:')) {
      if (modelPolicyGlobMatch(p, normRef)) return true;
      var stripped = p.substring('local:'.length);
      final slashIdx = stripped.indexOf('/');
      if (slashIdx >= 0) {
        stripped = stripped.substring(0, slashIdx);
      }
      if (modelPolicyGlobMatch(stripped, normProvider)) return true;
      continue;
    }
    if (modelPolicyGlobMatch(p, normProvider)) return true;
  }
  return false;
}

int _effortRank(ModelSelectionReasoningEffortEnum effort) => switch (effort) {
      ModelSelectionReasoningEffortEnum.auto => 0,
      ModelSelectionReasoningEffortEnum.none => 0,
      ModelSelectionReasoningEffortEnum.low => 1,
      ModelSelectionReasoningEffortEnum.medium => 2,
      ModelSelectionReasoningEffortEnum.high => 3,
      ModelSelectionReasoningEffortEnum.max => 4,
    };

int _policyMaxEffortRank(ModelReasoningEffort maxEffort) => switch (maxEffort) {
      ModelReasoningEffort.auto => 4,
      ModelReasoningEffort.none => 0,
      ModelReasoningEffort.low => 1,
      ModelReasoningEffort.medium => 2,
      ModelReasoningEffort.high => 3,
      ModelReasoningEffort.max => 4,
    };

int _costTierRank(ModelCostTier tier) => switch (tier) {
      ModelCostTier.economy => 0,
      ModelCostTier.standard => 1,
      ModelCostTier.flagship => 2,
      ModelCostTier.unlimited => 3,
    };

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

  bool get _isLockedCloud =>
      widget.effectivePolicy.lockMode == ModelLockMode.cloudAutoOnly;

  bool get _isProfileLocked =>
      widget.effectivePolicy.lockMode == ModelLockMode.profileLocked;

  bool get _canCloud =>
      _isLockedCloud ||
      (!_isProfileLocked &&
          widget.effectivePolicy.allowedModes.contains(ModelRoutingMode.cloud));

  bool get _canProfile =>
      !_isLockedCloud &&
      (_isProfileLocked ||
          widget.effectivePolicy.allowedModes
              .contains(ModelRoutingMode.profile));

  bool get _canManual =>
      !_isLockedCloud &&
      !_isProfileLocked &&
      widget.effectivePolicy.allowedModes.contains(ModelRoutingMode.manual);

  bool _isEffortAllowed(ModelSelectionReasoningEffortEnum effort) {
    final rank = _effortRank(effort);
    if (rank == 0) return true; // `auto` always respects policy ceiling
    return rank <= _policyMaxEffortRank(widget.effectivePolicy.maxReasoningEffort);
  }

  ModelSelectionModeEnum _coerceMode(ModelSelectionModeEnum requested) {
    if (_isLockedCloud) return ModelSelectionModeEnum.cloud;
    if (_isProfileLocked) return ModelSelectionModeEnum.profile;
    return switch (requested) {
      ModelSelectionModeEnum.cloud => _canCloud
          ? ModelSelectionModeEnum.cloud
          : (_canProfile
              ? ModelSelectionModeEnum.profile
              : ModelSelectionModeEnum.manual),
      ModelSelectionModeEnum.profile => _canProfile
          ? ModelSelectionModeEnum.profile
          : (_canCloud
              ? ModelSelectionModeEnum.cloud
              : ModelSelectionModeEnum.manual),
      ModelSelectionModeEnum.manual => _canManual
          ? ModelSelectionModeEnum.manual
          : (_canCloud
              ? ModelSelectionModeEnum.cloud
              : ModelSelectionModeEnum.profile),
    };
  }

  List<SelectionCandidate> _visibleCandidates() {
    final policy = widget.effectivePolicy;
    final allowedCloud = policy.allowedCloudModels;
    final allowedLocal = policy.allowedLocalProviders;
    final maxCostRank = _costTierRank(policy.maxCostTier);
    return widget.candidates.where((c) {
      if (c.providerScope == ModelProviderScope.local) {
        if (!policy.allowLocalByok ||
            policy.lockMode == ModelLockMode.cloudAutoOnly) {
          return false;
        }
        if (allowedLocal != null &&
            allowedLocal.isNotEmpty &&
            !matchesAllowedLocalProvider(c, allowedLocal)) {
          return false;
        }
      } else {
        if (allowedCloud != null &&
            allowedCloud.isNotEmpty &&
            !matchesAllowedCloudModel(c, allowedCloud)) {
          return false;
        }
      }
      if (_costTierRank(c.costTier) > maxCostRank) {
        return false;
      }
      return true;
    }).toList(growable: false);
  }

  String? _resolveAllowedModelRef(
    String? requested,
    List<SelectionCandidate> visible,
  ) {
    if (visible.isEmpty) return null;
    if (requested != null && visible.any((c) => c.modelRef == requested)) {
      return requested;
    }
    return visible.first.modelRef;
  }

  @override
  void initState() {
    super.initState();
    _mode = _coerceMode(widget.initialSelection.mode);
    final initialCustom = widget.initialSelection.profileText?.trim();
    if (_isProfileLocked) {
      _selectedProfileId = widget.effectivePolicy.lockedProfileId ??
          (widget.profiles.isNotEmpty ? widget.profiles.first.id : null);
    } else if (initialCustom != null &&
        initialCustom.isNotEmpty &&
        widget.effectivePolicy.allowCustomProfileText) {
      _customTextController.text = initialCustom;
      _selectedProfileId = null;
    } else {
      _selectedProfileId = widget.initialSelection.profileId ??
          (widget.profiles.isNotEmpty ? widget.profiles.first.id : null);
    }
    _selectedModelRef = _resolveAllowedModelRef(
      widget.initialSelection.modelRef,
      _visibleCandidates(),
    );
    final initialEffort = widget.initialSelection.reasoningEffort ??
        ModelSelectionReasoningEffortEnum.auto;
    _effort = _isEffortAllowed(initialEffort)
        ? initialEffort
        : ModelSelectionReasoningEffortEnum.auto;
  }

  @override
  void didUpdateWidget(covariant ModelPickerSheet oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.effectivePolicy != widget.effectivePolicy ||
        oldWidget.candidates != widget.candidates ||
        oldWidget.profiles != widget.profiles ||
        oldWidget.initialSelection != widget.initialSelection) {
      _mode = _coerceMode(_mode);
      if (_isProfileLocked) {
        _selectedProfileId = widget.effectivePolicy.lockedProfileId ??
            (widget.profiles.isNotEmpty ? widget.profiles.first.id : null);
        _customTextController.clear();
      } else if (!widget.effectivePolicy.allowCustomProfileText) {
        _customTextController.clear();
        _selectedProfileId ??=
            widget.profiles.isNotEmpty ? widget.profiles.first.id : null;
      }
      _selectedModelRef = _resolveAllowedModelRef(
        _selectedModelRef,
        _visibleCandidates(),
      );
      if (!_isEffortAllowed(_effort)) {
        _effort = ModelSelectionReasoningEffortEnum.auto;
      }
    }
  }

  @override
  void dispose() {
    _customTextController.dispose();
    super.dispose();
  }

  void _emit() {
    final customText = _customTextController.text.trim();
    final useCustomText = _mode == ModelSelectionModeEnum.profile &&
        !_isProfileLocked &&
        widget.effectivePolicy.allowCustomProfileText &&
        customText.isNotEmpty;
    final rawProfileId = _mode == ModelSelectionModeEnum.profile
        ? (_isProfileLocked
            ? (widget.effectivePolicy.lockedProfileId ?? _selectedProfileId)
            : (useCustomText ? null : _selectedProfileId))
        : null;
    final effectiveProfileId =
        rawProfileId != null && rawProfileId.trim().isNotEmpty
            ? rawProfileId.trim()
            : null;
    final rawModelRef = _mode == ModelSelectionModeEnum.manual
        ? _resolveAllowedModelRef(_selectedModelRef, _visibleCandidates())
        : null;
    final effectiveModelRef =
        rawModelRef != null && rawModelRef.trim().isNotEmpty
            ? rawModelRef.trim()
            : null;
    if (_mode == ModelSelectionModeEnum.manual) {
      _selectedModelRef = effectiveModelRef;
    }

    // Enforce backend ModelSelection.Validate() invariants before emitting:
    // manual requires a non-empty allowed modelRef; profile requires either a
    // saved profileId or non-empty custom profileText.
    if (_mode == ModelSelectionModeEnum.manual && effectiveModelRef == null) {
      return;
    }
    if (_mode == ModelSelectionModeEnum.profile &&
        effectiveProfileId == null &&
        !useCustomText) {
      return;
    }

    widget.onSelectionChanged(
      ModelSelection(
        mode: _mode,
        profileId: effectiveProfileId,
        profileText: useCustomText ? customText : null,
        modelRef: effectiveModelRef,
        reasoningEffort: _effort,
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final policy = widget.effectivePolicy;
    final tokens = context.hugoTokens;
    final visibleProfiles = _isProfileLocked && policy.lockedProfileId != null
        ? widget.profiles
            .where((p) => p.id == policy.lockedProfileId)
            .toList(growable: false)
        : widget.profiles;
    final visibleCandidates = _visibleCandidates();

    return HugoSheet(
      title: 'Model Selection',
      subtitle: _isLockedCloud
          ? 'Managed by your organization — automatic cloud routing'
          : (_isProfileLocked
              ? 'Locked by your organization to the assigned routing profile.'
              : 'Choose CLOUD auto, a natural-language PROFILE, or a MANUAL model.'),
      child: SingleChildScrollView(
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          mainAxisSize: MainAxisSize.min,
          children: <Widget>[
            Wrap(
              spacing: 8,
              runSpacing: 8,
              children: <Widget>[
                if (_canCloud)
                  HugoChip(
                    key: const ValueKey<String>('model-mode-cloud'),
                    label: 'CLOUD',
                    selected: _mode == ModelSelectionModeEnum.cloud,
                    onTap: _isLockedCloud
                        ? null
                        : () {
                            setState(
                              () => _mode = ModelSelectionModeEnum.cloud,
                            );
                            _emit();
                          },
                  ),
                if (_canProfile)
                  HugoChip(
                    key: const ValueKey<String>('model-mode-profile'),
                    label: 'PROFILE',
                    selected: _mode == ModelSelectionModeEnum.profile,
                    onTap: _isProfileLocked
                        ? null
                        : () {
                            setState(
                              () => _mode = ModelSelectionModeEnum.profile,
                            );
                            _emit();
                          },
                  ),
                if (_canManual)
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
            if (_mode == ModelSelectionModeEnum.profile && _canProfile) ...<Widget>[
              Wrap(
                spacing: 6,
                runSpacing: 6,
                children: <Widget>[
                  for (var i = 0; i < visibleProfiles.length; i++)
                    HugoChip(
                      key: i == 0
                          ? const ValueKey<String>('model-profile-pick')
                          : ValueKey<String>(
                              'model-profile-pick-${visibleProfiles[i].id}',
                            ),
                      label: visibleProfiles[i].name,
                      selected: _selectedProfileId == visibleProfiles[i].id &&
                          _customTextController.text.trim().isEmpty,
                      onTap: _isProfileLocked
                          ? null
                          : () {
                              _customTextController.clear();
                              setState(
                                () => _selectedProfileId = visibleProfiles[i].id,
                              );
                              _emit();
                            },
                    ),
                ],
              ),
              if (!_isProfileLocked && policy.allowCustomProfileText) ...<Widget>[
                const SizedBox(height: 10),
                HugoTextField(
                  key: const ValueKey<String>('model-profile-custom-input'),
                  controller: _customTextController,
                  label: 'Ad-hoc routing instructions',
                  hintText:
                      'Use fast cloud models for Q&A, deep reasoning for code',
                  onChanged: (String value) {
                    if (value.trim().isNotEmpty && _selectedProfileId != null) {
                      setState(() => _selectedProfileId = null);
                    }
                    _emit();
                  },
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
            if (_mode == ModelSelectionModeEnum.manual && _canManual) ...<Widget>[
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
              'Reasoning Effort (max: ${policy.maxReasoningEffort.value})',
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
                  Builder(
                    builder: (BuildContext _) {
                      final effort = ModelSelectionReasoningEffortEnum.values[i];
                      final allowed = _isEffortAllowed(effort);
                      return HugoChip(
                        key: i == 0
                            ? const ValueKey<String>('model-effort-pick')
                            : ValueKey<String>(
                                'model-effort-${effort.value}',
                              ),
                        label: effort.value,
                        selected: _effort == effort,
                        onTap: allowed
                            ? () {
                                setState(() => _effort = effort);
                                _emit();
                              }
                            : null,
                      );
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
