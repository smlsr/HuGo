import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/router.dart';
import '../../app/screen_state.dart';
import '../../app/shell.dart';
import '../../data/data.dart';
import 'controller.dart';

/// `S05` Bot panel screen (`FL-BOT-PANEL`, route `/bots/:botId/panel`).
///
/// Configures one bot across tabbed sections (`panel-tab`): overview &
/// instructions (`putBotInstructions`), approval mode (`bot-mode-pick`),
/// 4-role model selector with `xAI` Grok badges & vision filtering on
/// `computer` (`bot-model-pick`, `bot-selection-default`), capability grants
/// (`getBotGrants`/`putBotGrants`), compute placement & browser routing link
/// (`bot-placement-pick`, `bot-browser-routing`), and export (`bot-export`).
class BotPanelScreen extends ConsumerStatefulWidget {
  const BotPanelScreen({
    super.key,
    required this.botId,
    this.onOpenBrowserRouting,
  });

  final String botId;
  final ValueChanged<String>? onOpenBrowserRouting;

  @override
  ConsumerState<BotPanelScreen> createState() => _BotPanelScreenState();
}

class _BotPanelScreenState extends ConsumerState<BotPanelScreen> {
  final TextEditingController _instructionsController = TextEditingController();
  final TextEditingController _grantRefController = TextEditingController();
  final TextEditingController _profileTextController = TextEditingController();
  String _grantKind = 'mcp';
  String? _seededInstructionsBotId;

  @override
  void dispose() {
    _instructionsController.dispose();
    _grantRefController.dispose();
    _profileTextController.dispose();
    super.dispose();
  }

  void _syncInstructions(Bot? bot) {
    if (bot == null) return;
    if (_seededInstructionsBotId != bot.id) {
      _seededInstructionsBotId = bot.id;
      _instructionsController.text = bot.instructions ?? '';
      _profileTextController.text = bot.defaultSelection?.profileText ?? '';
    }
  }

  void _openBrowserRouting() {
    final route =
        '${HugoRoutes.browserBackends}?bot=${Uri.encodeQueryComponent(widget.botId)}';
    final cb = widget.onOpenBrowserRouting;
    if (cb != null) {
      cb(route);
      return;
    }
    GoRouter.maybeOf(context)?.go(route);
  }

  @override
  Widget build(BuildContext context) {
    final state = ref.watch(botPanelControllerProvider(widget.botId));
    final controller =
        ref.read(botPanelControllerProvider(widget.botId).notifier);
    final connectivity = ref.watch(connectivityStatusProvider);
    final permissions = ref.watch(shellPermissionsProvider).maybeWhen(
          data: (ShellPermissions p) => p,
          orElse: ShellPermissions.empty,
        );
    final canWriteBot = permissions.can('bot', 'write');
    final insideShell =
        context.findAncestorWidgetOfExactType<HugoAppShell>() != null;
    final shellHandlesOfflineBanner =
        insideShell && connectivity == ConnectivityStatus.offline;

    _syncInstructions(state.bot);

    final effectiveStatus = connectivity == ConnectivityStatus.offline &&
            state.status == HugoScreenStatus.ready
        ? HugoScreenStatus.offline
        : state.status;

    return Column(
      key: const Key('bot-panel-page'),
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: <Widget>[
        _BotPanelHeader(
          state: state,
          canWriteBot: canWriteBot,
          onSelectSection: controller.selectSection,
        ),
        if (state.actionError != null)
          _PanelFeedbackBanner(
            key: const Key('bot-panel-action-error'),
            kind: HugoStatusKind.error,
            label: 'Error',
            message: state.actionError!,
          )
        else if (state.actionNotice != null)
          _PanelFeedbackBanner(
            key: const Key('bot-panel-action-notice'),
            kind: HugoStatusKind.ok,
            label: 'Saved',
            message: state.actionNotice!,
          ),
        Expanded(
          child: _buildBody(
            context,
            state: state,
            controller: controller,
            effectiveStatus: effectiveStatus,
            shellHandlesOfflineBanner: shellHandlesOfflineBanner,
            canWriteBot: canWriteBot,
          ),
        ),
      ],
    );
  }

  Widget _buildBody(
    BuildContext context, {
    required BotPanelState state,
    required BotPanelController controller,
    required HugoScreenStatus effectiveStatus,
    required bool shellHandlesOfflineBanner,
    required bool canWriteBot,
  }) {
    final readyContent = SingleChildScrollView(
      padding: const EdgeInsets.all(20),
      child: _buildActiveSection(
        context,
        state: state,
        controller: controller,
        canWriteBot: canWriteBot,
      ),
    );

    if (effectiveStatus == HugoScreenStatus.offline &&
        shellHandlesOfflineBanner) {
      return KeyedSubtree(
        key: const Key('screen-state-offline'),
        child: readyContent,
      );
    }

    return HugoScreenStateView(
      status: effectiveStatus,
      title: 'Bot not found',
      emptyMessage: 'No configuration found for bot ${widget.botId}.',
      errorMessage: state.errorMessage ?? 'Unable to load bot configuration.',
      offlineMessage: 'Offline — showing cached bot configuration',
      animateSkeleton: false,
      onRetry: controller.refresh,
      readyChild: readyContent,
    );
  }

  Widget _buildActiveSection(
    BuildContext context, {
    required BotPanelState state,
    required BotPanelController controller,
    required bool canWriteBot,
  }) {
    switch (state.activeSection) {
      case BotPanelSection.overview:
        return _OverviewSection(
          state: state,
          canWriteBot: canWriteBot,
          instructionsController: _instructionsController,
          onSaveInstructions: () =>
              controller.saveInstructions(_instructionsController.text),
          onPickMode: controller.saveApprovalMode,
          onOpenModels: () => controller.selectSection(BotPanelSection.models),
          onOpenPlacement: () =>
              controller.selectSection(BotPanelSection.placement),
          onOpenExport: () =>
              controller.selectSection(BotPanelSection.exportSection),
        );
      case BotPanelSection.models:
        return _ModelsSection(
          state: state,
          canWriteBot: canWriteBot,
          profileController: _profileTextController,
          onSelectRole: controller.selectModelRole,
          onPickModel: (String modelRef) =>
              controller.saveModelForRole(state.selectedModelRole, modelRef),
          onPickDefaultSelection: (ModelSelectionModeEnum mode) {
            final fallbackManualRef = isCanonicalBotModelRef(
                    state.modelsByRole['main'])
                ? state.modelsByRole['main']
                : state.catalog
                    .map((BotModelCatalogEntry e) => e.ref)
                    .firstWhere(
                      isCanonicalBotModelRef,
                      orElse: () => 'cloud:xai/grok-4',
                    );
            controller.saveDefaultSelection(
              mode,
              profileText: _profileTextController.text,
              modelRef:
                  mode == ModelSelectionModeEnum.manual ? fallbackManualRef : null,
            );
          },
        );
      case BotPanelSection.grants:
        return _GrantsSection(
          state: state,
          canWriteBot: canWriteBot,
          grantKind: _grantKind,
          grantRefController: _grantRefController,
          onChangeGrantKind: (String next) =>
              setState(() => _grantKind = next),
          onAddGrant: () {
            final refText = _grantRefController.text.trim();
            if (refText.isEmpty) return;
            final updated = <BotGrant>[
              ...state.grants,
              BotGrant(kind: _grantKind, ref: refText),
            ];
            _grantRefController.clear();
            controller.saveGrants(updated);
          },
          onRemoveGrant: (BotGrant target) {
            final updated = state.grants
                .where(
                  (BotGrant g) =>
                      !(g.kind == target.kind && g.ref == target.ref),
                )
                .toList(growable: false);
            controller.saveGrants(updated);
          },
        );
      case BotPanelSection.placement:
        return _PlacementSection(
          state: state,
          canWriteBot: canWriteBot,
          onPickPlacement: controller.savePlacement,
          onOpenBrowserRouting: _openBrowserRouting,
        );
      case BotPanelSection.exportSection:
        return _ExportSection(
          state: state,
          onExport: controller.exportBot,
        );
    }
  }
}

class _BotPanelHeader extends StatelessWidget {
  const _BotPanelHeader({
    required this.state,
    required this.canWriteBot,
    required this.onSelectSection,
  });

  final BotPanelState state;
  final bool canWriteBot;
  final ValueChanged<BotPanelSection> onSelectSection;

  @override
  Widget build(BuildContext context) {
    final hugo = context.hugoTheme;
    final tokens = hugo.tokens;
    final botName = state.bot?.name?.trim().isNotEmpty == true
        ? state.bot!.name!.trim()
        : state.botId;

    return DecoratedBox(
      decoration: BoxDecoration(
        color: tokens.surfaceCanvas,
        border: Border(
          bottom: BorderSide(
            color: hugo.isHighContrast
                ? tokens.fillBorderStrong
                : tokens.fillBorder,
          ),
        ),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        mainAxisSize: MainAxisSize.min,
        children: <Widget>[
          Padding(
            padding: const EdgeInsets.fromLTRB(20, 14, 20, 8),
            child: Row(
              children: <Widget>[
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: <Widget>[
                      Text(
                        'Bot panel · $botName',
                        style: Theme.of(context).textTheme.headlineSmall,
                      ),
                      const SizedBox(height: 2),
                      Text(
                        'Configure instructions, models, approval mode, grants, placement, and export.',
                        style: TextStyle(
                          fontSize: tokens.typeCaptionSize,
                          color: tokens.inkSecondary,
                        ),
                      ),
                    ],
                  ),
                ),
                const SizedBox(width: 8),
                HugoStatusPill(
                  key: const Key('bot-panel-access-pill'),
                  kind: canWriteBot ? HugoStatusKind.ok : HugoStatusKind.idle,
                  label: canWriteBot ? 'Editable' : 'Read only',
                ),
              ],
            ),
          ),
          Padding(
            padding: const EdgeInsets.symmetric(horizontal: 12),
            child: HugoTabs(
              selectedIndex: state.activeSection.index,
              onSelected: (int index) =>
                  onSelectSection(BotPanelSection.values[index]),
              items: <HugoTabItem>[
                const HugoTabItem(
                  id: 'overview',
                  label: 'Overview',
                  itemKey: Key('panel-tab-overview'),
                ),
                const HugoTabItem(
                  id: 'models',
                  label: 'Models',
                  itemKey: Key('panel-tab'),
                ),
                HugoTabItem(
                  id: 'grants',
                  label: 'Tools & Grants',
                  badgeCount: state.grants.length,
                  itemKey: const Key('panel-tab-grants'),
                ),
                const HugoTabItem(
                  id: 'placement',
                  label: 'Placement',
                  itemKey: Key('panel-tab-placement'),
                ),
                const HugoTabItem(
                  id: 'export',
                  label: 'Export',
                  itemKey: Key('panel-tab-export'),
                ),
              ],
            ),
          ),
        ],
      ),
    );
  }
}

class _OverviewSection extends StatelessWidget {
  const _OverviewSection({
    required this.state,
    required this.canWriteBot,
    required this.instructionsController,
    required this.onSaveInstructions,
    required this.onPickMode,
    required this.onOpenModels,
    required this.onOpenPlacement,
    required this.onOpenExport,
  });

  final BotPanelState state;
  final bool canWriteBot;
  final TextEditingController instructionsController;
  final VoidCallback onSaveInstructions;
  final ValueChanged<String> onPickMode;
  final VoidCallback onOpenModels;
  final VoidCallback onOpenPlacement;
  final VoidCallback onOpenExport;

  String _nextApprovalMode(String current) {
    final idx = kBotApprovalModes.indexOf(current);
    return kBotApprovalModes[(idx + 1) % kBotApprovalModes.length];
  }

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final activeMode = state.currentApprovalMode;

    return Column(
      key: const Key('panel-section-overview'),
      crossAxisAlignment: CrossAxisAlignment.stretch,
      mainAxisSize: MainAxisSize.min,
      children: <Widget>[
        _PanelCard(
          title: 'Instructions',
          subtitle: 'Standing guidance applied to every conversation with this bot.',
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: <Widget>[
              HugoTextField(
                key: const Key('bot-instructions-input'),
                controller: instructionsController,
                maxLines: 5,
                enabled: canWriteBot && !state.busy,
                hintText: 'Describe how this bot should work and report back...',
              ),
              const SizedBox(height: 12),
              Align(
                alignment: Alignment.centerLeft,
                child: HugoButton(
                  key: const Key('bot-instructions-save'),
                  label: 'Save instructions',
                  loading: state.busy,
                  onPressed:
                      canWriteBot && !state.busy ? onSaveInstructions : null,
                ),
              ),
            ],
          ),
        ),
        const SizedBox(height: 16),
        _PanelCard(
          title: 'Approval mode',
          subtitle:
              'Controls when side effects pause for an inline approval card.',
          trailing: HugoStatusPill(
            key: const Key('bot-mode-status'),
            kind: activeMode == 'ask'
                ? HugoStatusKind.info
                : (activeMode == 'auto'
                    ? HugoStatusKind.warn
                    : HugoStatusKind.ok),
            label: 'Mode: ${activeMode.toUpperCase()}',
          ),
          child: Wrap(
            spacing: 8,
            runSpacing: 8,
            crossAxisAlignment: WrapCrossAlignment.center,
            children: <Widget>[
              HugoButton(
                key: const Key('bot-mode-pick'),
                label: 'Switch approval mode (${activeMode.toUpperCase()})',
                size: HugoButtonSize.sm,
                variant: HugoButtonVariant.secondary,
                onPressed: canWriteBot && !state.busy
                    ? () => onPickMode(_nextApprovalMode(activeMode))
                    : null,
              ),
              for (final mode in kBotApprovalModes)
                HugoChip(
                  key: Key('bot-mode-option-$mode'),
                  label: mode.toUpperCase(),
                  selected: activeMode == mode,
                  enabled: canWriteBot && !state.busy,
                  onTap: canWriteBot && !state.busy
                      ? () => onPickMode(mode)
                      : null,
                ),
            ],
          ),
        ),
        const SizedBox(height: 16),
        Wrap(
          spacing: 8,
          runSpacing: 8,
          children: <Widget>[
            HugoButton(
              label: 'Configure models',
              size: HugoButtonSize.sm,
              variant: HugoButtonVariant.ghost,
              onPressed: onOpenModels,
            ),
            HugoButton(
              label: 'Placement & browser routing',
              size: HugoButtonSize.sm,
              variant: HugoButtonVariant.ghost,
              onPressed: onOpenPlacement,
            ),
            HugoButton(
              label: 'Export bot',
              size: HugoButtonSize.sm,
              variant: HugoButtonVariant.ghost,
              onPressed: onOpenExport,
            ),
          ],
        ),
        if (!canWriteBot) ...<Widget>[
          const SizedBox(height: 12),
          Text(
            'Editing controls are disabled because your permissions do not include bot:write.',
            style: TextStyle(
              fontSize: tokens.typeCaptionSize,
              color: tokens.inkSecondary,
            ),
          ),
        ],
      ],
    );
  }
}

class _ModelsSection extends StatelessWidget {
  const _ModelsSection({
    required this.state,
    required this.canWriteBot,
    required this.profileController,
    required this.onSelectRole,
    required this.onPickModel,
    required this.onPickDefaultSelection,
  });

  final BotPanelState state;
  final bool canWriteBot;
  final TextEditingController profileController;
  final ValueChanged<String> onSelectRole;
  final ValueChanged<String> onPickModel;
  final ValueChanged<ModelSelectionModeEnum> onPickDefaultSelection;

  ModelSelectionModeEnum _nextDefaultMode(ModelSelectionModeEnum current) {
    const modes = ModelSelectionModeEnum.values;
    return modes[(modes.indexOf(current) + 1) % modes.length];
  }

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final activeRole = state.selectedModelRole;
    final currentRef = state.modelsByRole[activeRole] ?? 'cloud:xai/grok-4';
    final defaultMode = state.currentDefaultSelectionMode;

    // Pick next allowed model for the primary `bot-model-pick` action.
    final allowedEntries = state.catalog
        .where(
          (BotModelCatalogEntry e) => state.isModelAllowedForRole(e, activeRole),
        )
        .toList(growable: false);
    final curIdx = allowedEntries
        .indexWhere((BotModelCatalogEntry e) => e.ref == currentRef);
    final nextEntry = allowedEntries.isNotEmpty
        ? allowedEntries[(curIdx + 1) % allowedEntries.length]
        : null;

    return Column(
      key: const Key('panel-section-models'),
      crossAxisAlignment: CrossAxisAlignment.stretch,
      mainAxisSize: MainAxisSize.min,
      children: <Widget>[
        _PanelCard(
          title: 'Default conversation selection',
          subtitle: state.isCloudAutoLocked
              ? 'Managed by your organization — Auto Lockdown (cloud_auto_only) enforces automatic cloud routing.'
              : 'Choose whether new conversations start in CLOUD, PROFILE, or MANUAL routing.',
          trailing: HugoStatusPill(
            key: const Key('bot-selection-default-status'),
            kind: state.isCloudAutoLocked
                ? HugoStatusKind.warn
                : HugoStatusKind.info,
            label: state.isCloudAutoLocked
                ? 'CLOUD (Managed)'
                : defaultMode.value.toUpperCase(),
          ),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            mainAxisSize: MainAxisSize.min,
            children: <Widget>[
              Wrap(
                spacing: 8,
                runSpacing: 8,
                crossAxisAlignment: WrapCrossAlignment.center,
                children: <Widget>[
                  HugoButton(
                    key: const Key('bot-selection-default'),
                    label: state.isCloudAutoLocked
                        ? 'Locked to CLOUD'
                        : 'Default selection: ${defaultMode.value.toUpperCase()}',
                    size: HugoButtonSize.sm,
                    variant: HugoButtonVariant.secondary,
                    onPressed:
                        canWriteBot && !state.busy && !state.isCloudAutoLocked
                            ? () => onPickDefaultSelection(
                                  _nextDefaultMode(defaultMode),
                                )
                            : null,
                  ),
                  for (final mode in ModelSelectionModeEnum.values)
                    HugoChip(
                      key: Key('bot-selection-mode-${mode.value}'),
                      label: mode.value.toUpperCase(),
                      selected: defaultMode == mode,
                      enabled:
                          canWriteBot && !state.busy && !state.isCloudAutoLocked,
                      onTap:
                          canWriteBot && !state.busy && !state.isCloudAutoLocked
                              ? () => onPickDefaultSelection(mode)
                              : null,
                    ),
                ],
              ),
              if (!state.isCloudAutoLocked) ...<Widget>[
                const SizedBox(height: 10),
                TextField(
                  key: const Key('bot-selection-profile-input'),
                  controller: profileController,
                  enabled: canWriteBot && !state.busy,
                  decoration: const InputDecoration(
                    labelText: 'Profile preference text (required for PROFILE mode)',
                    isDense: true,
                  ),
                ),
              ],
            ],
          ),
        ),
        const SizedBox(height: 16),
        _PanelCard(
          title: 'Model roles',
          subtitle: activeRole == 'computer'
              ? 'Computer role requires vision-capable models; non-vision models are disabled.'
              : 'Assign a model per role across HUGO Cloud, xAI (Grok), Anthropic, and OpenAI.',
          trailing: HugoStatusPill(
            key: const Key('bot-model-role-status'),
            kind: HugoStatusKind.ok,
            label: '$activeRole: $currentRef',
          ),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: <Widget>[
              Wrap(
                spacing: 6,
                runSpacing: 6,
                children: <Widget>[
                  for (final role in kBotModelRoles)
                    HugoChip(
                      key: Key('bot-model-role-$role'),
                      label: role,
                      selected: activeRole == role,
                      onTap: () => onSelectRole(role),
                    ),
                ],
              ),
              const SizedBox(height: 12),
              Align(
                alignment: Alignment.centerLeft,
                child: HugoButton(
                  key: const Key('bot-model-pick'),
                  label: nextEntry != null
                      ? 'Save $activeRole model (${nextEntry.displayName})'
                      : 'Save $activeRole model',
                  size: HugoButtonSize.sm,
                  loading: state.busy,
                  onPressed: canWriteBot && !state.busy && nextEntry != null
                      ? () => onPickModel(nextEntry.ref)
                      : null,
                ),
              ),
              const SizedBox(height: 12),
              for (var i = 0; i < state.catalog.length; i++) ...<Widget>[
                if (i > 0) const SizedBox(height: 6),
                _ModelCatalogRow(
                  entry: state.catalog[i],
                  role: activeRole,
                  selected: state.catalog[i].ref == currentRef,
                  allowedForRole:
                      state.isModelAllowedForRole(state.catalog[i], activeRole),
                  enabled: canWriteBot && !state.busy,
                  onSelect: () => onPickModel(state.catalog[i].ref),
                ),
              ],
            ],
          ),
        ),
        if (activeRole == 'computer') ...<Widget>[
          const SizedBox(height: 8),
          Text(
            'Vision capability is enforced for computer-use models.',
            style: TextStyle(
              fontSize: tokens.typeCaptionSize,
              color: tokens.inkSecondary,
            ),
          ),
        ],
      ],
    );
  }
}

class _ModelCatalogRow extends StatelessWidget {
  const _ModelCatalogRow({
    required this.entry,
    required this.role,
    required this.selected,
    required this.allowedForRole,
    required this.enabled,
    required this.onSelect,
  });

  final BotModelCatalogEntry entry;
  final String role;
  final bool selected;
  final bool allowedForRole;
  final bool enabled;
  final VoidCallback onSelect;

  @override
  Widget build(BuildContext context) {
    final canPick = enabled && allowedForRole;
    final capLabels = <String>[
      entry.providerLabel,
      if (entry.supportsVision) 'Vision' else 'No vision',
      if (entry.supportsReasoning) 'Reasoning',
      if (entry.supportsTools) 'Tools',
    ];

    return HugoListRow(
      key: Key('bot-model-option-${entry.ref}'),
      title: entry.displayName,
      subtitle: '${entry.ref} · ${capLabels.join(' · ')}',
      selected: selected,
      enabled: canPick,
      trailing: Wrap(
        spacing: 6,
        children: <Widget>[
          HugoStatusPill(
            kind: entry.providerLabel == 'xAI'
                ? HugoStatusKind.info
                : HugoStatusKind.idle,
            label: entry.providerLabel,
          ),
          if (!allowedForRole)
            HugoStatusPill(
              kind: HugoStatusKind.warn,
              label: 'No vision',
            )
          else if (selected)
            HugoStatusPill(
              kind: HugoStatusKind.ok,
              label: 'Selected',
            ),
        ],
      ),
      onTap: canPick ? onSelect : null,
    );
  }
}

class _GrantsSection extends StatelessWidget {
  const _GrantsSection({
    required this.state,
    required this.canWriteBot,
    required this.grantKind,
    required this.grantRefController,
    required this.onChangeGrantKind,
    required this.onAddGrant,
    required this.onRemoveGrant,
  });

  final BotPanelState state;
  final bool canWriteBot;
  final String grantKind;
  final TextEditingController grantRefController;
  final ValueChanged<String> onChangeGrantKind;
  final VoidCallback onAddGrant;
  final ValueChanged<BotGrant> onRemoveGrant;

  static const List<String> _grantKinds = <String>[
    'mcp',
    'skill',
    'tool',
    'browser',
    'plugin',
  ];

  @override
  Widget build(BuildContext context) {
    return Column(
      key: const Key('panel-section-grants'),
      crossAxisAlignment: CrossAxisAlignment.stretch,
      mainAxisSize: MainAxisSize.min,
      children: <Widget>[
        _PanelCard(
          title: 'Attached tool & capability grants',
          subtitle: 'Non-secret capabilities granted to this bot.',
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: <Widget>[
              if (state.grants.isEmpty)
                Padding(
                  padding: const EdgeInsets.only(bottom: 12),
                  child: HugoStatusPill(
                    kind: HugoStatusKind.idle,
                    label: 'No grants attached',
                  ),
                )
              else
                for (var i = 0; i < state.grants.length; i++) ...<Widget>[
                  if (i > 0) const SizedBox(height: 6),
                  HugoListRow(
                    key: Key('bot-grant-row-${state.grants[i].kind}-${state.grants[i].ref}'),
                    title: state.grants[i].ref,
                    subtitle: 'Kind: ${state.grants[i].kind}',
                    trailing: canWriteBot
                        ? HugoButton(
                            label: 'Remove',
                            size: HugoButtonSize.sm,
                            variant: HugoButtonVariant.danger,
                            onPressed: state.busy
                                ? null
                                : () => onRemoveGrant(state.grants[i]),
                          )
                        : HugoStatusPill(
                            kind: HugoStatusKind.ok,
                            label: state.grants[i].kind,
                          ),
                  ),
                ],
              const SizedBox(height: 12),
              Wrap(
                spacing: 6,
                runSpacing: 6,
                children: <Widget>[
                  for (final kind in _grantKinds)
                    HugoChip(
                      key: Key('bot-grant-kind-$kind'),
                      label: kind,
                      selected: grantKind == kind,
                      enabled: canWriteBot && !state.busy,
                      onTap: canWriteBot && !state.busy
                          ? () => onChangeGrantKind(kind)
                          : null,
                    ),
                ],
              ),
              const SizedBox(height: 10),
              HugoTextField(
                key: const Key('bot-grant-ref-input'),
                controller: grantRefController,
                label: 'Grant reference',
                hintText: 'e.g. github-mcp or browser:stealth',
                enabled: canWriteBot && !state.busy,
                onSubmitted: (_) {
                  if (canWriteBot && !state.busy) onAddGrant();
                },
              ),
              const SizedBox(height: 10),
              Align(
                alignment: Alignment.centerLeft,
                child: HugoButton(
                  key: const Key('bot-grants-save'),
                  label: 'Add grant',
                  size: HugoButtonSize.sm,
                  loading: state.busy,
                  onPressed: canWriteBot && !state.busy ? onAddGrant : null,
                ),
              ),
            ],
          ),
        ),
      ],
    );
  }
}

class _PlacementSection extends StatelessWidget {
  const _PlacementSection({
    required this.state,
    required this.canWriteBot,
    required this.onPickPlacement,
    required this.onOpenBrowserRouting,
  });

  final BotPanelState state;
  final bool canWriteBot;
  final ValueChanged<String> onPickPlacement;
  final VoidCallback onOpenBrowserRouting;

  String _nextPlacement(String current) {
    final idx = kBotPlacements.indexOf(current);
    return kBotPlacements[(idx + 1) % kBotPlacements.length];
  }

  String _placementLabel(String placement) {
    switch (placement) {
      case 'companion':
        return 'Companion';
      case 'host_with_failover':
        return 'Host with failover';
      default:
        return 'Host';
    }
  }

  @override
  Widget build(BuildContext context) {
    final activePlacement = state.currentPlacement;

    return Column(
      key: const Key('panel-section-placement'),
      crossAxisAlignment: CrossAxisAlignment.stretch,
      mainAxisSize: MainAxisSize.min,
      children: <Widget>[
        _PanelCard(
          title: 'Compute placement',
          subtitle:
              'Choose whether this bot runs on your host, a cloud companion, or host with failover.',
          trailing: HugoStatusPill(
            key: const Key('bot-placement-status'),
            kind: HugoStatusKind.ok,
            label: _placementLabel(activePlacement),
          ),
          child: Wrap(
            spacing: 8,
            runSpacing: 8,
            crossAxisAlignment: WrapCrossAlignment.center,
            children: <Widget>[
              HugoButton(
                key: const Key('bot-placement-pick'),
                label: 'Save placement (${_placementLabel(_nextPlacement(activePlacement))})',
                size: HugoButtonSize.sm,
                variant: HugoButtonVariant.secondary,
                loading: state.busy,
                onPressed: canWriteBot && !state.busy
                    ? () => onPickPlacement(_nextPlacement(activePlacement))
                    : null,
              ),
              for (final placement in kBotPlacements)
                HugoChip(
                  key: Key('bot-placement-option-$placement'),
                  label: _placementLabel(placement),
                  selected: activePlacement == placement,
                  enabled: canWriteBot && !state.busy,
                  onTap: canWriteBot && !state.busy
                      ? () => onPickPlacement(placement)
                      : null,
                ),
            ],
          ),
        ),
        const SizedBox(height: 16),
        _PanelCard(
          title: 'Browser routing',
          subtitle:
              'Controls how this bot selects Companion Chrome, Stealth MCP, or Local Extension backends (S34).',
          trailing: HugoStatusPill(
            key: const Key('bot-browser-routing-badge'),
            kind: HugoStatusKind.info,
            label: 'Browser: ${state.browserRoutingLabel}',
          ),
          child: Align(
            alignment: Alignment.centerLeft,
            child: HugoButton(
              key: const Key('bot-browser-routing'),
              label: 'Configure browser routing (${state.browserRoutingLabel})',
              leadingIcon: Icons.public,
              size: HugoButtonSize.sm,
              variant: HugoButtonVariant.secondary,
              onPressed: onOpenBrowserRouting,
            ),
          ),
        ),
      ],
    );
  }
}

class _ExportSection extends StatelessWidget {
  const _ExportSection({
    required this.state,
    required this.onExport,
  });

  final BotPanelState state;
  final VoidCallback onExport;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;

    return Column(
      key: const Key('panel-section-export'),
      crossAxisAlignment: CrossAxisAlignment.stretch,
      mainAxisSize: MainAxisSize.min,
      children: <Widget>[
        _PanelCard(
          title: 'Export bot definition',
          subtitle:
              'Produces a portable JSON definition without secrets for sharing or backup.',
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: <Widget>[
              Align(
                alignment: Alignment.centerLeft,
                child: HugoButton(
                  key: const Key('bot-export'),
                  label: 'Export bot JSON',
                  leadingIcon: Icons.download,
                  loading: state.busy,
                  onPressed: state.busy ? null : onExport,
                ),
              ),
              if (state.exportJson != null) ...<Widget>[
                const SizedBox(height: 12),
                DecoratedBox(
                  key: const Key('bot-export-preview'),
                  decoration: BoxDecoration(
                    color: tokens.surfaceCanvas,
                    borderRadius: BorderRadius.circular(tokens.radiusMd),
                    border: Border.all(color: tokens.fillBorderStrong),
                  ),
                  child: Padding(
                    padding: const EdgeInsets.all(12),
                    child: SelectableText(
                      state.exportJson!,
                      style: TextStyle(
                        fontFamily: tokens.typeFontMono.split(',').first.trim(),
                        fontSize: tokens.typeMonoSize,
                        color: tokens.inkCode,
                      ),
                    ),
                  ),
                ),
              ],
            ],
          ),
        ),
      ],
    );
  }
}

class _PanelCard extends StatelessWidget {
  const _PanelCard({
    required this.title,
    required this.subtitle,
    required this.child,
    this.trailing,
  });

  final String title;
  final String subtitle;
  final Widget child;
  final Widget? trailing;

  @override
  Widget build(BuildContext context) {
    final hugo = context.hugoTheme;
    final tokens = hugo.tokens;

    return DecoratedBox(
      decoration: BoxDecoration(
        color: tokens.surfaceCard,
        borderRadius: BorderRadius.circular(tokens.radiusLg),
        border: Border.all(
          color: hugo.isHighContrast
              ? tokens.fillBorderStrong
              : tokens.fillBorder,
        ),
      ),
      child: Padding(
        padding: const EdgeInsets.all(16),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          mainAxisSize: MainAxisSize.min,
          children: <Widget>[
            Row(
              children: <Widget>[
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: <Widget>[
                      Text(
                        title,
                        style: Theme.of(context).textTheme.titleMedium,
                      ),
                      const SizedBox(height: 2),
                      Text(
                        subtitle,
                        style: TextStyle(
                          fontSize: tokens.typeCaptionSize,
                          color: tokens.inkSecondary,
                        ),
                      ),
                    ],
                  ),
                ),
                if (trailing != null) ...<Widget>[
                  const SizedBox(width: 10),
                  trailing!,
                ],
              ],
            ),
            const SizedBox(height: 12),
            child,
          ],
        ),
      ),
    );
  }
}

class _PanelFeedbackBanner extends StatelessWidget {
  const _PanelFeedbackBanner({
    super.key,
    required this.kind,
    required this.label,
    required this.message,
  });

  final HugoStatusKind kind;
  final String label;
  final String message;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final bg = kind == HugoStatusKind.error
        ? tokens.statusErrorSurface
        : tokens.statusOkSurface;
    final border = kind == HugoStatusKind.error
        ? tokens.statusError
        : tokens.statusOk;
    return DecoratedBox(
      decoration: BoxDecoration(
        color: bg,
        border: Border(bottom: BorderSide(color: border)),
      ),
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 20, vertical: 8),
        child: Row(
          children: <Widget>[
            HugoStatusPill(kind: kind, label: label),
            const SizedBox(width: 8),
            Expanded(
              child: Text(
                message,
                style: TextStyle(
                  fontSize: tokens.typeCaptionSize,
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
