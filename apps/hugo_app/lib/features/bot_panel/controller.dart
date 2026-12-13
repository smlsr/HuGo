import 'dart:async';
import 'dart:convert';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:meta/meta.dart';

import '../../app/screen_state.dart';
import '../../data/data.dart';

/// Sections rendered by `HugoTabs` on `S05` Bot panel.
enum BotPanelSection {
  overview,
  models,
  grants,
  placement,
  exportSection;

  String get label {
    switch (this) {
      case BotPanelSection.overview:
        return 'Overview';
      case BotPanelSection.models:
        return 'Models';
      case BotPanelSection.grants:
        return 'Tools & Grants';
      case BotPanelSection.placement:
        return 'Placement';
      case BotPanelSection.exportSection:
        return 'Export';
    }
  }
}

/// Catalog entry shown in the `S05` model role picker (`grok-engine-ticket-overlay`).
@immutable
class BotModelCatalogEntry {
  const BotModelCatalogEntry({
    required this.ref,
    required this.displayName,
    required this.providerLabel,
    required this.supportsVision,
    this.supportsTools = true,
    this.supportsReasoning = false,
  });

  final String ref;
  final String displayName;
  final String providerLabel;
  final bool supportsVision;
  final bool supportsTools;
  final bool supportsReasoning;
}

/// Validates canonical CR-010 `model_ref` format (`cloud:<provider>/<model>`
/// or `local:<engine>/<model>`).
bool isCanonicalBotModelRef(String? raw) {
  if (raw == null) return false;
  return RegExp(r'^(cloud|local):[^/\s]+/[^\s]+$').hasMatch(raw.trim());
}

/// Default inference catalog used before `listModels` settles or when running
/// offline, including `xAI` Grok models and vision capability flags.
List<BotModelCatalogEntry> defaultBotModelCatalog() =>
    const <BotModelCatalogEntry>[
      BotModelCatalogEntry(
        ref: 'cloud:xai/grok-4',
        displayName: 'grok-4',
        providerLabel: 'xAI',
        supportsVision: true,
        supportsReasoning: true,
      ),
      BotModelCatalogEntry(
        ref: 'cloud:xai/grok-4-fast-reasoning',
        displayName: 'grok-4-fast-reasoning',
        providerLabel: 'xAI',
        supportsVision: true,
        supportsReasoning: true,
      ),
      BotModelCatalogEntry(
        ref: 'cloud:xai/grok-4-fast-non-reasoning',
        displayName: 'grok-4-fast-non-reasoning',
        providerLabel: 'xAI',
        supportsVision: true,
      ),
      BotModelCatalogEntry(
        ref: 'cloud:xai/grok-code-fast-1',
        displayName: 'grok-code-fast-1',
        providerLabel: 'xAI',
        supportsVision: false,
      ),
      BotModelCatalogEntry(
        ref: 'cloud:xai/grok-2-vision-1212',
        displayName: 'grok-2-vision-1212',
        providerLabel: 'xAI',
        supportsVision: true,
      ),
      BotModelCatalogEntry(
        ref: 'cloud:anthropic/claude-sonnet-4-6',
        displayName: 'claude-sonnet-4-6',
        providerLabel: 'Anthropic',
        supportsVision: true,
        supportsReasoning: true,
      ),
      BotModelCatalogEntry(
        ref: 'cloud:openai/gpt-5.4',
        displayName: 'gpt-5.4',
        providerLabel: 'OpenAI',
        supportsVision: true,
        supportsReasoning: true,
      ),
      BotModelCatalogEntry(
        ref: 'local:ollama/llama3.3',
        displayName: 'llama3.3 (Local)',
        providerLabel: 'Local',
        supportsVision: false,
      ),
    ];

const List<String> kBotModelRoles = <String>[
  'main',
  'computer',
  'approval',
  'upkeep',
];

const List<String> kBotApprovalModes = <String>['ask', 'auto', 'full'];

const List<String> kBotPlacements = <String>[
  'host',
  'companion',
  'host_with_failover',
];

/// Controls whether `FL-BOT-PANEL` automatically subscribes on build.
final botPanelAutoLoadProvider = Provider<bool>((ref) => true);

/// Optional organization model policy lock mode (`cloud_auto_only` under CR-010).
final botPanelLockModeProvider = Provider<String?>((ref) => null);

/// Immutable view state for `S05` Bot panel (`FL-BOT-PANEL`).
@immutable
class BotPanelState {
  const BotPanelState({
    required this.botId,
    required this.status,
    this.bot,
    this.grants = const <BotGrant>[],
    this.catalog = const <BotModelCatalogEntry>[],
    this.activeSection = BotPanelSection.overview,
    this.selectedModelRole = 'main',
    this.browserRoutingMode = 'auto',
    this.exportJson,
    this.busy = false,
    this.errorMessage,
    this.actionError,
    this.actionNotice,
    this.lockMode,
  });

  final String botId;
  final HugoScreenStatus status;
  final Bot? bot;
  final List<BotGrant> grants;
  final List<BotModelCatalogEntry> catalog;
  final BotPanelSection activeSection;
  final String selectedModelRole;
  final String browserRoutingMode;
  final String? exportJson;
  final bool busy;
  final String? errorMessage;
  final String? actionError;
  final String? actionNotice;
  final String? lockMode;

  bool get isCloudAutoLocked => lockMode == 'cloud_auto_only';

  /// Preserves the raw JSON map on `bot.models` (including nested structured
  /// objects or lists) so `PATCH /api/v1/bots/:botId` never corrupts sibling
  /// keys with `.toString()`.
  Map<String, Object?> get rawModelsMap {
    final raw = bot?.models;
    if (raw is Map) {
      return <String, Object?>{
        for (final entry in raw.entries) entry.key.toString(): entry.value,
      };
    }
    return const <String, Object?>{};
  }

  /// Display-only string role map for the UI badges (never serialized to PATCH).
  Map<String, String> get modelsByRole {
    final raw = bot?.models;
    if (raw is Map) {
      final result = <String, String>{};
      for (final entry in raw.entries) {
        final v = entry.value;
        if (v is String && v.isNotEmpty) {
          result[entry.key.toString()] = v;
        } else if (v is Map && v['model_ref'] is String) {
          result[entry.key.toString()] = v['model_ref'] as String;
        }
      }
      return result;
    }
    return const <String, String>{};
  }

  String get currentApprovalMode =>
      (bot?.approvalMode ?? 'ask').trim().toLowerCase();

  String get currentPlacement =>
      (bot?.placement ?? 'host').trim().toLowerCase();

  ModelSelectionModeEnum get currentDefaultSelectionMode =>
      bot?.defaultSelection?.mode ?? ModelSelectionModeEnum.cloud;

  String get browserRoutingLabel {
    switch (browserRoutingMode.trim().toLowerCase()) {
      case 'companion':
        return 'Companion Chrome';
      case 'stealth':
        return 'Stealth MCP';
      case 'extension':
        return 'Local Extension';
      default:
        return 'Auto';
    }
  }

  /// Catalog entries annotated for the active role; `computer` role requires
  /// vision capability (`grok-engine-ticket-overlay`).
  bool isModelAllowedForRole(BotModelCatalogEntry entry, String role) {
    if (role == 'computer') return entry.supportsVision;
    return true;
  }

  BotPanelState copyWith({
    HugoScreenStatus? status,
    Bot? bot,
    List<BotGrant>? grants,
    List<BotModelCatalogEntry>? catalog,
    BotPanelSection? activeSection,
    String? selectedModelRole,
    String? browserRoutingMode,
    String? exportJson,
    bool? busy,
    String? errorMessage,
    bool clearError = false,
    String? actionError,
    bool clearActionError = false,
    String? actionNotice,
    bool clearActionNotice = false,
    String? lockMode,
  }) {
    return BotPanelState(
      botId: botId,
      status: status ?? this.status,
      bot: bot ?? this.bot,
      grants: grants ?? this.grants,
      catalog: catalog ?? this.catalog,
      activeSection: activeSection ?? this.activeSection,
      selectedModelRole: selectedModelRole ?? this.selectedModelRole,
      browserRoutingMode: browserRoutingMode ?? this.browserRoutingMode,
      exportJson: exportJson ?? this.exportJson,
      busy: busy ?? this.busy,
      errorMessage: clearError ? null : (errorMessage ?? this.errorMessage),
      actionError:
          clearActionError ? null : (actionError ?? this.actionError),
      actionNotice:
          clearActionNotice ? null : (actionNotice ?? this.actionNotice),
      lockMode: lockMode ?? this.lockMode,
    );
  }
}

/// Riverpod controller powering `S05` Bot panel (`FL-BOT-PANEL`).
class BotPanelController extends Notifier<BotPanelState> {
  BotPanelController(this.botId);

  final String botId;
  StreamSubscription<CachedSnapshot<Bot?>>? _botSub;

  @override
  BotPanelState build() {
    ref.onDispose(() {
      unawaited(_botSub?.cancel());
      _botSub = null;
    });

    final lockMode = ref.watch(botPanelLockModeProvider);
    if (ref.watch(botPanelAutoLoadProvider)) {
      Future<void>.microtask(() {
        if (!ref.mounted) return;
        unawaited(refresh());
      });
    }

    return BotPanelState(
      botId: botId,
      status: HugoScreenStatus.loading,
      catalog: defaultBotModelCatalog(),
      lockMode: lockMode,
    );
  }

  Future<void> refresh() async {
    final prevSub = _botSub;
    _botSub = null;
    state = state.copyWith(
      status: state.bot == null ? HugoScreenStatus.loading : state.status,
      clearError: true,
    );
    await prevSub?.cancel();
    if (!ref.mounted) return;

    final botRepo = ref.read(botRepositoryProvider);
    unawaited(_loadGrants(botRepo));
    unawaited(_loadCatalog());

    _botSub = botRepo.watchBot(botId).listen(
      (CachedSnapshot<Bot?> snapshot) {
        if (!ref.mounted) return;
        final bot = snapshot.data;
        if (snapshot.isOffline) {
          state = state.copyWith(
            status: HugoScreenStatus.offline,
            bot: bot ?? state.bot,
            grants: bot?.grants ?? state.grants,
            clearError: true,
          );
          return;
        }
        if (bot == null) {
          state = state.copyWith(
            status: snapshot.source == DataSource.cache
                ? HugoScreenStatus.loading
                : HugoScreenStatus.empty,
            clearError: true,
          );
          return;
        }
        state = state.copyWith(
          status: HugoScreenStatus.ready,
          bot: bot,
          grants: bot.grants ?? state.grants,
          clearError: true,
        );
      },
      onError: (Object err, StackTrace _) {
        if (!ref.mounted) return;
        final apiErr = err is HugoApiException ? err : null;
        if (apiErr != null && apiErr.isOffline) {
          state = state.copyWith(
            status: HugoScreenStatus.offline,
            errorMessage: apiErr.message,
          );
          return;
        }
        state = state.copyWith(
          status: HugoScreenStatus.error,
          errorMessage: _formatError(err),
        );
      },
    );
  }

  Future<void> _loadGrants(BotRepository botRepo) async {
    try {
      final result = await botRepo.getBotGrants(botId);
      if (!ref.mounted) return;
      state = state.copyWith(
        grants: List<BotGrant>.unmodifiable(result.grants ?? const <BotGrant>[]),
      );
    } catch (_) {
      // Keep grants embedded on Bot snapshot if separate fetch fails.
    }
  }

  Future<void> _loadCatalog() async {
    try {
      final page = await ref.read(inferenceRepositoryProvider).listModels();
      if (!ref.mounted || page.data.isEmpty) return;
      final parsed = <BotModelCatalogEntry>[];
      for (final row in page.data) {
        final refStr =
            (row['model_ref'] ?? row['id'] ?? row['model'] ?? '').toString();
        if (refStr.isEmpty) continue;
        final provider = _normalizeProviderLabel(
          (row['provider'] ?? _inferProvider(refStr)).toString(),
        );
        final display =
            (row['display_name'] ?? row['name'] ?? refStr).toString();
        final caps = row['capabilities'];
        var vision = true;
        var tools = true;
        var reasoning = false;
        if (caps is List) {
          final lower = caps.map((Object? e) => e.toString().toLowerCase()).toSet();
          vision = lower.contains('vision') || lower.contains('image');
          tools = lower.contains('tools') || lower.contains('function_calling');
          reasoning = lower.contains('reasoning') || lower.contains('thinking');
        } else if (row['vision'] is bool) {
          vision = row['vision'] as bool;
        } else if (refStr.contains('grok-code-fast-1')) {
          vision = false;
        }
        parsed.add(
          BotModelCatalogEntry(
            ref: refStr,
            displayName: display,
            providerLabel: provider,
            supportsVision: vision,
            supportsTools: tools,
            supportsReasoning: reasoning,
          ),
        );
      }
      if (parsed.isNotEmpty) {
        state = state.copyWith(
          catalog: List<BotModelCatalogEntry>.unmodifiable(parsed),
        );
      }
    } catch (_) {
      // Retain built-in fallback catalog when offline or unavailable.
    }
  }

  void selectSection(BotPanelSection section) {
    state = state.copyWith(activeSection: section);
  }

  void selectModelRole(String role) {
    if (kBotModelRoles.contains(role)) {
      state = state.copyWith(selectedModelRole: role);
    }
  }

  /// Saves bot instructions (`putBotInstructions`).
  Future<bool> saveInstructions(String instructions) async {
    state = state.copyWith(
      busy: true,
      clearActionError: true,
      clearActionNotice: true,
    );
    try {
      final updated = await ref
          .read(botRepositoryProvider)
          .putBotInstructions(botId, <String, Object?>{
        'instructions': instructions,
      });
      if (!ref.mounted) return false;
      state = state.copyWith(
        bot: updated,
        busy: false,
        actionNotice: 'Instructions saved.',
      );
      return true;
    } on HugoApiException catch (err) {
      if (!ref.mounted) return false;
      state = state.copyWith(busy: false, actionError: _formatError(err));
      return false;
    }
  }

  /// Saves one model role mapping (`bot-model-pick` -> `updateBot`).
  Future<bool> saveModelForRole(String role, String modelRef) async {
    final matching = state.catalog.where((BotModelCatalogEntry e) => e.ref == modelRef);
    if (matching.isNotEmpty && !state.isModelAllowedForRole(matching.first, role)) {
      state = state.copyWith(
        actionError:
            'Model $modelRef does not support vision and cannot be assigned to the computer role.',
      );
      return false;
    }

    state = state.copyWith(
      busy: true,
      clearActionError: true,
      clearActionNotice: true,
    );
    final nextModels = <String, Object?>{
      ...state.rawModelsMap,
      role: modelRef,
    };
    try {
      final updated = await ref.read(botRepositoryProvider).updateBot(
        botId,
        <String, Object?>{
          'models': nextModels,
          if (state.bot?.version != null) 'base_version': state.bot!.version,
        },
      );
      if (!ref.mounted) return false;
      state = state.copyWith(
        bot: updated,
        busy: false,
        actionNotice: 'Saved $role model: $modelRef.',
      );
      return true;
    } on HugoApiException catch (err) {
      if (!ref.mounted) return false;
      state = state.copyWith(busy: false, actionError: _formatError(err));
      return false;
    }
  }

  /// Saves bot default model selection mode (`bot-selection-default` -> `updateBot`)
  /// strictly enforcing backend `ValidateModelSelection` invariants:
  /// - `cloud`: no `profile_id`, `profile_text`, or `model_ref`
  /// - `profile`: requires strictly one of `profile_id` or `profile_text`
  /// - `manual`: requires canonical `cloud:<provider>/<model>` or
  ///   `local:<engine>/<model>` `model_ref`
  Future<bool> saveDefaultSelection(
    ModelSelectionModeEnum mode, {
    String? profileId,
    String? profileText,
    String? modelRef,
  }) async {
    if (state.isCloudAutoLocked) {
      state = state.copyWith(
        actionError: 'Model selection is locked to CLOUD by organization policy.',
      );
      return false;
    }

    final Map<String, Object?> selectionPayload;
    switch (mode) {
      case ModelSelectionModeEnum.cloud:
        selectionPayload = const <String, Object?>{'mode': 'cloud'};
      case ModelSelectionModeEnum.profile:
        final explicitId = profileId?.trim() ?? '';
        final explicitText = profileText?.trim() ?? '';
        if (explicitId.isNotEmpty && explicitText.isNotEmpty) {
          state = state.copyWith(
            actionError:
                'Choose a saved profile or profile text, not both.',
          );
          return false;
        }
        final stored = state.bot?.defaultSelection;
        final storedId = stored?.profileId?.trim() ?? '';
        final storedText = stored?.profileText?.trim() ?? '';
        if (explicitText.isNotEmpty) {
          selectionPayload = <String, Object?>{
            'mode': 'profile',
            'profile_text': explicitText,
          };
        } else if (explicitId.isNotEmpty) {
          selectionPayload = <String, Object?>{
            'mode': 'profile',
            'profile_id': explicitId,
          };
        } else if (storedId.isNotEmpty) {
          selectionPayload = <String, Object?>{
            'mode': 'profile',
            'profile_id': storedId,
          };
        } else if (storedText.isNotEmpty) {
          selectionPayload = <String, Object?>{
            'mode': 'profile',
            'profile_text': storedText,
          };
        } else {
          state = state.copyWith(
            actionError:
                'Profile mode requires a profile ID or profile preference text.',
          );
          return false;
        }
      case ModelSelectionModeEnum.manual:
        final candidate = (modelRef ??
                state.bot?.defaultSelection?.modelRef ??
                state.modelsByRole['main'] ??
                '')
            .trim();
        if (!isCanonicalBotModelRef(candidate)) {
          state = state.copyWith(
            actionError:
                'Manual mode requires a canonical model_ref (cloud:<provider>/<model> or local:<engine>/<model>).',
          );
          return false;
        }
        selectionPayload = <String, Object?>{
          'mode': 'manual',
          'model_ref': candidate,
        };
    }

    state = state.copyWith(
      busy: true,
      clearActionError: true,
      clearActionNotice: true,
    );
    try {
      final updated = await ref.read(botRepositoryProvider).updateBot(
        botId,
        <String, Object?>{
          'default_selection': selectionPayload,
          if (state.bot?.version != null) 'base_version': state.bot!.version,
        },
      );
      if (!ref.mounted) return false;
      state = state.copyWith(
        bot: updated,
        busy: false,
        actionNotice: 'Default selection saved: ${mode.value.toUpperCase()}.',
      );
      return true;
    } on HugoApiException catch (err) {
      if (!ref.mounted) return false;
      state = state.copyWith(busy: false, actionError: _formatError(err));
      return false;
    }
  }

  /// Saves approval policy mode (`bot-mode-pick` -> `updateBot`).
  Future<bool> saveApprovalMode(String mode) async {
    state = state.copyWith(
      busy: true,
      clearActionError: true,
      clearActionNotice: true,
    );
    try {
      final updated = await ref.read(botRepositoryProvider).updateBot(
        botId,
        <String, Object?>{
          'approval_mode': mode,
          if (state.bot?.version != null) 'base_version': state.bot!.version,
        },
      );
      if (!ref.mounted) return false;
      state = state.copyWith(
        bot: updated,
        busy: false,
        actionNotice: 'Approval mode saved: ${mode.toUpperCase()}.',
      );
      return true;
    } on HugoApiException catch (err) {
      if (!ref.mounted) return false;
      state = state.copyWith(busy: false, actionError: _formatError(err));
      return false;
    }
  }

  /// Replaces bot capability grants (`putBotGrants`).
  Future<bool> saveGrants(List<BotGrant> nextGrants) async {
    state = state.copyWith(
      busy: true,
      clearActionError: true,
      clearActionNotice: true,
    );
    try {
      final updated = await ref.read(botRepositoryProvider).putBotGrants(
        botId,
        <String, Object?>{
          'grants': nextGrants
              .map((BotGrant g) => <String, Object?>{'kind': g.kind, 'ref': g.ref})
              .toList(growable: false),
        },
      );
      if (!ref.mounted) return false;
      state = state.copyWith(
        bot: updated,
        grants: List<BotGrant>.unmodifiable(updated.grants ?? nextGrants),
        busy: false,
        actionNotice: 'Bot grants saved.',
      );
      return true;
    } on HugoApiException catch (err) {
      if (!ref.mounted) return false;
      state = state.copyWith(busy: false, actionError: _formatError(err));
      return false;
    }
  }

  /// Saves compute placement (`bot-placement-pick` -> `setBotPlacement`).
  Future<bool> savePlacement(String placement) async {
    state = state.copyWith(
      busy: true,
      clearActionError: true,
      clearActionNotice: true,
    );
    try {
      final updated = await ref.read(botRepositoryProvider).setBotPlacement(
        botId,
        <String, Object?>{'placement': placement},
      );
      if (!ref.mounted) return false;
      state = state.copyWith(
        bot: updated,
        busy: false,
        actionNotice: 'Placement saved: $placement.',
      );
      return true;
    } on HugoApiException catch (err) {
      if (!ref.mounted) return false;
      state = state.copyWith(busy: false, actionError: _formatError(err));
      return false;
    }
  }

  /// Exports bot configuration (`bot-export` -> `exportBot`).
  Future<bool> exportBot() async {
    state = state.copyWith(
      busy: true,
      clearActionError: true,
      clearActionNotice: true,
    );
    try {
      final exported = await ref.read(botRepositoryProvider).exportBot(
        botId,
        const <String, Object?>{},
      );
      if (!ref.mounted) return false;
      final pretty = const JsonEncoder.withIndent('  ').convert(exported.toJson());
      state = state.copyWith(
        busy: false,
        exportJson: pretty,
        actionNotice: 'Bot export ready for download.',
      );
      return true;
    } on HugoApiException catch (err) {
      if (!ref.mounted) return false;
      state = state.copyWith(busy: false, actionError: _formatError(err));
      return false;
    }
  }

  void setStateForTesting(BotPanelState next) {
    state = next;
  }

  String _inferProvider(String ref) {
    if (ref.startsWith('cloud:xai/') || ref.contains('grok')) return 'xai';
    if (ref.startsWith('cloud:anthropic/')) return 'anthropic';
    if (ref.startsWith('cloud:openai/')) return 'openai';
    if (ref.startsWith('hugo/')) return 'hugo';
    return 'cloud';
  }

  String _normalizeProviderLabel(String raw) {
    switch (raw.trim().toLowerCase()) {
      case 'xai':
        return 'xAI';
      case 'anthropic':
        return 'Anthropic';
      case 'openai':
        return 'OpenAI';
      case 'hugo':
        return 'HUGO Cloud';
      default:
        return raw.isEmpty ? 'Cloud' : raw;
    }
  }

  String _formatError(Object err) {
    if (err is HugoApiException) {
      if (err.statusCode == 403) {
        return 'Permission denied (403). You do not have permission to edit this bot.';
      }
      if (err.statusCode == 404) {
        return 'Bot not found (404).';
      }
      if (err.statusCode == 409) {
        return 'Bot configuration was modified elsewhere (409). Refresh and retry.';
      }
      return err.message;
    }
    return 'Bot panel action failed.';
  }
}

final botPanelControllerProvider =
    NotifierProvider.family<BotPanelController, BotPanelState, String>(
  BotPanelController.new,
);
