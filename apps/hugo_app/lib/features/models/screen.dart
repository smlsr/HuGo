import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/router.dart';
import '../../app/screen_state.dart';
import '../../app/shell.dart';
import 'controller.dart';

/// `S17 Models and inference` (`/models`) — provider engines (including xAI /
/// Grok with `XAI_API_KEY` and Google Gemini `google_vertex` /
/// `google_ai_studio` switching), unified `cloud:` / `local:` catalog with
/// capability pills and pricing, active account policy banner (`CR-010`),
/// HUGO Inference balance, and API key management.
class ModelsScreen extends ConsumerStatefulWidget {
  const ModelsScreen({
    super.key,
    this.animateSkeleton = true,
    this.onOpenProfilesTab,
  });

  final bool animateSkeleton;
  final VoidCallback? onOpenProfilesTab;

  @override
  ConsumerState<ModelsScreen> createState() => _ModelsScreenState();
}

class _ModelsScreenState extends ConsumerState<ModelsScreen> {
  final TextEditingController _engineKeyController = TextEditingController();
  final TextEditingController _apiKeyNameController = TextEditingController();
  ModelsController? _controller;

  @override
  void dispose() {
    final ctrl = _controller;
    if (ctrl != null) {
      Future<void>.microtask(ctrl.dismissCreatedApiKey);
    }
    _engineKeyController.dispose();
    _apiKeyNameController.dispose();
    super.dispose();
  }

  void _openProfiles() {
    final override = widget.onOpenProfilesTab;
    if (override != null) {
      override();
      return;
    }
    GoRouter.maybeOf(context)?.go(HugoRoutes.modelProfiles);
  }

  @override
  Widget build(BuildContext context) {
    final state = ref.watch(modelsControllerProvider);
    final controller = ref.read(modelsControllerProvider.notifier);
    _controller = controller;
    final policy = ref.watch(modelsPolicyBannerProvider);
    final permissions = ref.watch(shellPermissionsProvider).maybeWhen(
          data: (ShellPermissions p) => p,
          orElse: ShellPermissions.empty,
        );

    final canUseInference = permissions.can('inference', 'use');
    final canWriteCredentials = permissions.can('credential', 'write');
    final canAdminCredentials = permissions.can('credential', 'admin');
    final canManageEngines = canWriteCredentials;
    final canAdminApiKeys = permissions.can('api_key', 'admin');
    final canCreateApiKey = canAdminApiKeys && canUseInference;
    final showProfilesTab = (permissions.can('model_profile', 'read') ||
            permissions.can('model_policy', 'read')) &&
        !policy.isAutoLockdown;
    final allowLocalByok = policy.allowLocal && !policy.isAutoLockdown;
    final isOffline = state.status == HugoScreenStatus.offline;

    Widget buildWorkspace({required bool showEmptyCatalogBanner}) {
      return LayoutBuilder(
        builder: (BuildContext context, BoxConstraints constraints) {
          final isWide = constraints.maxWidth >= kShellWideBreakpoint;
          final enginesSection = _EnginesSection(
            state: state,
            policy: policy,
            keyController: _engineKeyController,
            canManageEngines: canManageEngines,
            canAdminCredentials: canAdminCredentials,
            isOffline: isOffline,
            onSelectProvider: controller.selectProvider,
            onToggleGoogleMode: controller.toggleGoogleEngineMode,
            onAddKey: () async {
              final ok = await controller.addEngineKey(
                provider: state.selectedProvider,
                apiKeyValue: _engineKeyController.text,
                canAdminCredentials: canAdminCredentials,
              );
              if (ok && mounted) {
                _engineKeyController.clear();
              }
            },
          );
          final apiKeysSection = canAdminApiKeys
              ? _ApiKeysSection(
                  state: state,
                  nameController: _apiKeyNameController,
                  canCreateApiKey: canCreateApiKey,
                  isOffline: isOffline,
                  onSelectKey: controller.selectApiKey,
                  onCreateKey: () async {
                    final ok = await controller.createApiKey(
                      name: _apiKeyNameController.text,
                    );
                    if (ok && mounted) {
                      _apiKeyNameController.clear();
                    }
                  },
                  onDismissOnce: controller.dismissCreatedApiKey,
                  onRevokeSelected: () {
                    final target = state.selectedApiKey;
                    if (target != null) {
                      controller.revokeApiKey(target.id);
                    }
                  },
                )
              : null;

          final catalogWidget = showEmptyCatalogBanner
              ? _EmptyCatalogCard(
                  onRefresh: () => controller.load(force: true),
                )
              : _ModelCatalogSection(
                  models: state.models,
                  connectedProviders: state.connectedProviders,
                  allowLocalByok: allowLocalByok,
                );

          return SingleChildScrollView(
            padding: const EdgeInsets.all(20),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: <Widget>[
                _ModelsHeader(
                  formattedBalance: state.formattedBalance,
                  showProfilesTab: showProfilesTab,
                  onRefresh: () => controller.load(force: true),
                  onOpenProfiles: _openProfiles,
                  isSubmitting: state.isSubmitting,
                ),
                const SizedBox(height: 12),
                _ModelPolicyBanner(policy: policy),
                if (state.bannerMessage != null &&
                    state.bannerMessage!.isNotEmpty) ...<Widget>[
                  const SizedBox(height: 12),
                  _ModelsFeedbackBanner(message: state.bannerMessage!),
                ],
                const SizedBox(height: 16),
                if (isWide)
                  Row(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: <Widget>[
                      Expanded(flex: 6, child: catalogWidget),
                      const SizedBox(width: 16),
                      Expanded(
                        flex: 5,
                        child: Column(
                          crossAxisAlignment: CrossAxisAlignment.stretch,
                          children: <Widget>[
                            enginesSection,
                            if (apiKeysSection != null) ...<Widget>[
                              const SizedBox(height: 16),
                              apiKeysSection,
                            ],
                          ],
                        ),
                      ),
                    ],
                  )
                else
                  Column(
                    crossAxisAlignment: CrossAxisAlignment.stretch,
                    children: <Widget>[
                      enginesSection,
                      const SizedBox(height: 16),
                      catalogWidget,
                      if (apiKeysSection != null) ...<Widget>[
                        const SizedBox(height: 16),
                        apiKeysSection,
                      ],
                    ],
                  ),
              ],
            ),
          );
        },
      );
    }

    return SizedBox.expand(
      key: const ValueKey<String>('models-page'),
      child: state.status == HugoScreenStatus.empty
          ? KeyedSubtree(
              key: const Key('screen-state-empty'),
              child: buildWorkspace(showEmptyCatalogBanner: true),
            )
          : HugoScreenStateView(
              status: state.status,
              title: 'No models available',
              emptyMessage:
                  'Connect a model provider key or configure HUGO Inference to see available models.',
              errorMessage:
                  state.errorMessage ?? 'Unable to load models catalog.',
              animateSkeleton: widget.animateSkeleton,
              onRetry: () => controller.load(force: true),
              readyChild: buildWorkspace(showEmptyCatalogBanner: false),
            ),
    );
  }
}

class _EmptyCatalogCard extends StatelessWidget {
  const _EmptyCatalogCard({required this.onRefresh});

  final VoidCallback onRefresh;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    return Container(
      padding: const EdgeInsets.all(20),
      decoration: BoxDecoration(
        color: tokens.surfaceCard,
        borderRadius: BorderRadius.circular(tokens.radiusLg),
        border: Border.all(color: tokens.fillBorder),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: <Widget>[
          HugoStatusPill(kind: HugoStatusKind.idle, label: 'Empty'),
          const SizedBox(height: 10),
          Text(
            'No models available',
            style: Theme.of(context).textTheme.titleMedium,
          ),
          const SizedBox(height: 6),
          Text(
            'Connect a model provider key or configure HUGO Inference to see available models.',
            style: TextStyle(
              fontSize: tokens.typeBodySize,
              color: tokens.inkSecondary,
            ),
          ),
          const SizedBox(height: 12),
          HugoButton(
            label: 'Refresh',
            variant: HugoButtonVariant.secondary,
            size: HugoButtonSize.sm,
            onPressed: onRefresh,
          ),
        ],
      ),
    );
  }
}

class _ModelsHeader extends StatelessWidget {
  const _ModelsHeader({
    required this.formattedBalance,
    required this.showProfilesTab,
    required this.onRefresh,
    required this.onOpenProfiles,
    required this.isSubmitting,
  });

  final String formattedBalance;
  final bool showProfilesTab;
  final VoidCallback onRefresh;
  final VoidCallback onOpenProfiles;
  final bool isSubmitting;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    return Wrap(
      alignment: WrapAlignment.spaceBetween,
      crossAxisAlignment: WrapCrossAlignment.center,
      spacing: 12,
      runSpacing: 10,
      children: <Widget>[
        Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: <Widget>[
            Text(
              'Models and inference',
              style: Theme.of(context).textTheme.headlineSmall,
            ),
            const SizedBox(height: 4),
            Text(
              'HUGO Inference balance: $formattedBalance',
              style: TextStyle(
                fontSize: tokens.typeBodySize,
                color: tokens.inkSecondary,
              ),
            ),
          ],
        ),
        Wrap(
          spacing: 8,
          runSpacing: 8,
          children: <Widget>[
            if (showProfilesTab)
              HugoButton(
                key: const ValueKey<String>('models-profiles-tab'),
                label: 'Model profiles',
                leadingIcon: Icons.tune,
                variant: HugoButtonVariant.secondary,
                size: HugoButtonSize.sm,
                onPressed: onOpenProfiles,
              ),
            HugoButton(
              label: 'Refresh',
              variant: HugoButtonVariant.secondary,
              size: HugoButtonSize.sm,
              onPressed: isSubmitting ? null : onRefresh,
            ),
          ],
        ),
      ],
    );
  }
}

class _ModelPolicyBanner extends StatelessWidget {
  const _ModelPolicyBanner({required this.policy});

  final EffectiveModelPolicyBanner policy;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final kind = policy.isAutoLockdown
        ? HugoStatusKind.warn
        : (policy.lockMode == 'unrestricted'
            ? HugoStatusKind.ok
            : HugoStatusKind.info);

    return Container(
      key: const ValueKey<String>('models-policy-banner'),
      padding: const EdgeInsets.all(12),
      decoration: BoxDecoration(
        color: policy.isAutoLockdown
            ? tokens.statusWarnSurface
            : tokens.surfaceCard,
        borderRadius: BorderRadius.circular(tokens.radiusLg),
        border: Border.all(
          color: policy.isAutoLockdown ? tokens.statusWarn : tokens.fillBorder,
        ),
      ),
      child: Wrap(
        spacing: 10,
        runSpacing: 6,
        crossAxisAlignment: WrapCrossAlignment.center,
        children: <Widget>[
          HugoStatusPill(kind: kind, label: policy.badgeLabel),
          Text(
            policy.summary,
            style: TextStyle(
              fontSize: tokens.typeBodySize,
              color: tokens.inkPrimary,
            ),
          ),
          HugoChip(label: 'Max tier: ${policy.maxCostTier}'),
          HugoChip(
            label: policy.allowLocal ? 'Local BYOK allowed' : 'Cloud only',
          ),
        ],
      ),
    );
  }
}

class _ModelsFeedbackBanner extends StatelessWidget {
  const _ModelsFeedbackBanner({required this.message});

  final String message;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    return Container(
      key: const ValueKey<String>('models-feedback-banner'),
      padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 10),
      decoration: BoxDecoration(
        color: tokens.statusInfoSurface,
        borderRadius: BorderRadius.circular(tokens.radiusMd),
        border: Border.all(color: tokens.statusInfo),
      ),
      child: Text(
        message,
        style: TextStyle(
          fontSize: tokens.typeBodySize,
          color: tokens.inkPrimary,
        ),
      ),
    );
  }
}

class _EnginesSection extends StatelessWidget {
  const _EnginesSection({
    required this.state,
    required this.policy,
    required this.keyController,
    required this.canManageEngines,
    required this.canAdminCredentials,
    required this.isOffline,
    required this.onSelectProvider,
    required this.onToggleGoogleMode,
    required this.onAddKey,
  });

  final ModelsState state;
  final EffectiveModelPolicyBanner policy;
  final TextEditingController keyController;
  final bool canManageEngines;
  final bool canAdminCredentials;
  final bool isOffline;
  final ValueChanged<EngineProviderId> onSelectProvider;
  final VoidCallback onToggleGoogleMode;
  final VoidCallback onAddKey;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final selected = state.selectedProvider;
    final localBlocked = !policy.allowLocal || policy.isAutoLockdown;
    final existingCred = state.engineCredentials[selected];
    final rotationBlockedByScope = existingCred != null &&
        existingCred.scope == CredentialScope.account &&
        !canAdminCredentials;
    final keyActionDisabled =
        state.isSubmitting || isOffline || localBlocked || rotationBlockedByScope;

    return Container(
      padding: const EdgeInsets.all(16),
      decoration: BoxDecoration(
        color: tokens.surfaceCard,
        borderRadius: BorderRadius.circular(tokens.radiusLg),
        border: Border.all(color: tokens.fillBorder),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: <Widget>[
          Text(
            'Provider engines (BYOK)',
            style: Theme.of(context).textTheme.titleMedium,
          ),
          const SizedBox(height: 10),
          for (final provider in EngineProviderId.values) ...<Widget>[
            _EngineProviderCard(
              provider: provider,
              connected: state.connectedProviders.contains(provider),
              selected: selected == provider,
              googleMode:
                  provider == EngineProviderId.google ? state.googleMode : null,
              onSelect: () => onSelectProvider(provider),
            ),
            const SizedBox(height: 8),
          ],
          if (canManageEngines) ...<Widget>[
            const SizedBox(height: 6),
            Wrap(
              spacing: 8,
              runSpacing: 8,
              crossAxisAlignment: WrapCrossAlignment.center,
              children: <Widget>[
                HugoStatusPill(
                  kind: HugoStatusKind.info,
                  label: state.googleMode.wireValue,
                ),
                HugoButton(
                  key: const ValueKey<String>('engine-google-mode-pick'),
                  label: state.googleMode == GoogleEngineMode.googleVertex
                      ? 'Use google_ai_studio'
                      : 'Use google_vertex',
                  variant: HugoButtonVariant.secondary,
                  size: HugoButtonSize.sm,
                  onPressed: isOffline || localBlocked
                      ? null
                      : onToggleGoogleMode,
                ),
              ],
            ),
            const SizedBox(height: 12),
            HugoTextField(
              key: const ValueKey<String>('engine-key-input'),
              controller: keyController,
              label: '${selected.displayName} API key (${selected.envHint})',
              hintText: 'Paste ${selected.envHint} secret',
              helperText: rotationBlockedByScope
                  ? 'Account-scoped credential requires credential:admin to rotate.'
                  : null,
              obscureText: true,
              enabled: !keyActionDisabled,
            ),
            const SizedBox(height: 10),
            HugoButton(
              key: const ValueKey<String>('engine-add-key'),
              label: existingCred != null
                  ? 'Rotate ${selected.badge} key'
                  : 'Connect ${selected.badge} key',
              leadingIcon: Icons.vpn_key_outlined,
              loading: state.isSubmitting,
              onPressed: keyActionDisabled ? null : onAddKey,
            ),
          ],
        ],
      ),
    );
  }
}

class _EngineProviderCard extends StatelessWidget {
  const _EngineProviderCard({
    required this.provider,
    required this.connected,
    required this.selected,
    required this.googleMode,
    required this.onSelect,
  });

  final EngineProviderId provider;
  final bool connected;
  final bool selected;
  final GoogleEngineMode? googleMode;
  final VoidCallback onSelect;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final subtitle = googleMode != null
        ? '${provider.envHint} · ${googleMode!.label}'
        : provider.envHint;
    return InkWell(
      key: ValueKey<String>('engine-card-${provider.id}'),
      borderRadius: BorderRadius.circular(tokens.radiusMd),
      onTap: onSelect,
      child: Container(
        padding: const EdgeInsets.all(12),
        decoration: BoxDecoration(
          color: selected ? tokens.surfaceElevated : tokens.surfaceCard,
          borderRadius: BorderRadius.circular(tokens.radiusMd),
          border: Border.all(
            color: selected
                ? context.hugoTheme.accentColor
                : tokens.fillBorder,
          ),
        ),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: <Widget>[
            Wrap(
              spacing: 8,
              runSpacing: 6,
              crossAxisAlignment: WrapCrossAlignment.center,
              children: <Widget>[
                HugoChip(label: provider.badge),
                Text(
                  provider.displayName,
                  style: TextStyle(
                    fontSize: tokens.typeBodySize,
                    fontWeight: hugoFontWeight(tokens.typeTitleWeight),
                    color: tokens.inkPrimary,
                  ),
                ),
                HugoStatusPill(
                  kind: connected ? HugoStatusKind.ok : HugoStatusKind.idle,
                  label: connected ? 'Connected' : 'Not connected',
                ),
              ],
            ),
            const SizedBox(height: 4),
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
    );
  }
}

class _ModelCatalogSection extends StatelessWidget {
  const _ModelCatalogSection({
    required this.models,
    required this.connectedProviders,
    required this.allowLocalByok,
  });

  final List<InferenceModel> models;
  final Set<EngineProviderId> connectedProviders;
  final bool allowLocalByok;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    return Container(
      padding: const EdgeInsets.all(16),
      decoration: BoxDecoration(
        color: tokens.surfaceCard,
        borderRadius: BorderRadius.circular(tokens.radiusLg),
        border: Border.all(color: tokens.fillBorder),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: <Widget>[
          Row(
            children: <Widget>[
              Expanded(
                child: Text(
                  'Unified model catalog',
                  style: Theme.of(context).textTheme.titleMedium,
                ),
              ),
              HugoStatusPill(
                kind: HugoStatusKind.info,
                label: '${models.length} cloud',
              ),
            ],
          ),
          const SizedBox(height: 12),
          for (final model in models) ...<Widget>[
            _ModelCatalogCard(model: model),
            const SizedBox(height: 10),
          ],
          if (allowLocalByok)
            for (final provider in connectedProviders) ...<Widget>[
              _LocalEngineCatalogCard(provider: provider),
              const SizedBox(height: 10),
            ],
        ],
      ),
    );
  }
}

class _ModelCatalogCard extends StatelessWidget {
  const _ModelCatalogCard({required this.model});

  final InferenceModel model;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final canonicalRef = model.id.startsWith('cloud:')
        ? model.id
        : 'cloud:${model.id}';
    final providerBadge = _providerBadgeLabel(model.provider);
    final costTierLabel = _costTierLabel(model.costTier);
    final contextLabel = _formatContextWindow(model.contextWindow);
    final pricingLabel = _formatPricing(model);

    return Container(
      key: ValueKey<String>('model-row-${model.id}'),
      padding: const EdgeInsets.all(12),
      decoration: BoxDecoration(
        color: tokens.surfaceElevated,
        borderRadius: BorderRadius.circular(tokens.radiusMd),
        border: Border.all(color: tokens.fillBorder),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: <Widget>[
          Wrap(
            alignment: WrapAlignment.spaceBetween,
            crossAxisAlignment: WrapCrossAlignment.center,
            spacing: 8,
            runSpacing: 6,
            children: <Widget>[
              Text(
                model.displayName,
                style: TextStyle(
                  fontSize: tokens.typeBodySize,
                  fontWeight: hugoFontWeight(tokens.typeTitleWeight),
                  color: tokens.inkPrimary,
                ),
              ),
              HugoStatusPill(
                kind: (model.enabled ?? true)
                    ? HugoStatusKind.ok
                    : HugoStatusKind.idle,
                label: (model.enabled ?? true) ? 'Cloud' : 'Disabled',
              ),
            ],
          ),
          const SizedBox(height: 4),
          Text(
            '$canonicalRef · $contextLabel · $pricingLabel',
            style: TextStyle(
              fontSize: tokens.typeCaptionSize,
              color: tokens.inkSecondary,
            ),
          ),
          const SizedBox(height: 8),
          Wrap(
            spacing: 6,
            runSpacing: 6,
            children: <Widget>[
              HugoChip(label: providerBadge),
              if (costTierLabel != null) HugoChip(label: costTierLabel),
              if (model.vision == true) const HugoChip(label: 'Vision'),
              if (model.toolCalls == true) const HugoChip(label: 'Tools'),
              if (model.reasoningEffort == true ||
                  model.supportsReasoningEffort == true)
                const HugoChip(label: 'Reasoning'),
              if (model.structuredOutputs == true)
                const HugoChip(label: 'Structured Output'),
            ],
          ),
        ],
      ),
    );
  }
}

class _LocalEngineCatalogCard extends StatelessWidget {
  const _LocalEngineCatalogCard({required this.provider});

  final EngineProviderId provider;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    return Container(
      key: ValueKey<String>('local-model-row-${provider.id}'),
      padding: const EdgeInsets.all(12),
      decoration: BoxDecoration(
        color: tokens.surfaceElevated,
        borderRadius: BorderRadius.circular(tokens.radiusMd),
        border: Border.all(color: tokens.fillBorder),
      ),
      child: Wrap(
        alignment: WrapAlignment.spaceBetween,
        crossAxisAlignment: WrapCrossAlignment.center,
        spacing: 8,
        runSpacing: 6,
        children: <Widget>[
          Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: <Widget>[
              Text(
                '${provider.displayName} (BYOK)',
                style: TextStyle(
                  fontSize: tokens.typeBodySize,
                  fontWeight: hugoFontWeight(tokens.typeTitleWeight),
                  color: tokens.inkPrimary,
                ),
              ),
              Text(
                'local:${provider.id}/default',
                style: TextStyle(
                  fontSize: tokens.typeCaptionSize,
                  color: tokens.inkSecondary,
                ),
              ),
            ],
          ),
          Row(
            mainAxisSize: MainAxisSize.min,
            children: <Widget>[
              HugoChip(label: provider.badge),
              const SizedBox(width: 6),
              HugoStatusPill(kind: HugoStatusKind.ok, label: 'Local BYOK'),
            ],
          ),
        ],
      ),
    );
  }
}

class _ApiKeysSection extends StatelessWidget {
  const _ApiKeysSection({
    required this.state,
    required this.nameController,
    required this.canCreateApiKey,
    required this.isOffline,
    required this.onSelectKey,
    required this.onCreateKey,
    required this.onDismissOnce,
    required this.onRevokeSelected,
  });

  final ModelsState state;
  final TextEditingController nameController;
  final bool canCreateApiKey;
  final bool isOffline;
  final ValueChanged<String> onSelectKey;
  final VoidCallback onCreateKey;
  final VoidCallback onDismissOnce;
  final VoidCallback onRevokeSelected;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final selected = state.selectedApiKey;
    final selectedRevoked = selected == null || selected.revokedAt != null;
    final createdKey = state.lastCreatedApiKey;
    final createdSecret = createdKey?.key;
    final hasSecret = createdSecret != null && createdSecret.isNotEmpty;

    return Container(
      padding: const EdgeInsets.all(16),
      decoration: BoxDecoration(
        color: tokens.surfaceCard,
        borderRadius: BorderRadius.circular(tokens.radiusLg),
        border: Border.all(color: tokens.fillBorder),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: <Widget>[
          Text(
            'HUGO Inference API keys',
            style: Theme.of(context).textTheme.titleMedium,
          ),
          const SizedBox(height: 10),
          if (createdKey != null) ...<Widget>[
            Container(
              key: const ValueKey<String>('apikey-once-banner'),
              padding: const EdgeInsets.all(12),
              decoration: BoxDecoration(
                color: hasSecret
                    ? tokens.statusOkSurface
                    : tokens.statusWarnSurface,
                borderRadius: BorderRadius.circular(tokens.radiusMd),
                border: Border.all(
                  color: hasSecret ? tokens.statusOk : tokens.statusWarn,
                ),
              ),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: <Widget>[
                  Row(
                    children: <Widget>[
                      HugoStatusPill(
                        kind: hasSecret
                            ? HugoStatusKind.ok
                            : HugoStatusKind.warn,
                        label: hasSecret ? 'Shown once' : 'Secret unavailable',
                      ),
                      const SizedBox(width: 8),
                      Expanded(
                        child: Text(
                          createdKey.name,
                          style: Theme.of(context).textTheme.titleSmall,
                        ),
                      ),
                    ],
                  ),
                  const SizedBox(height: 6),
                  SelectableText(
                    hasSecret
                        ? createdSecret
                        : 'Secret unavailable on replay — revoke and recreate this key.',
                    style: TextStyle(
                      fontSize: tokens.typeCaptionSize,
                      color: tokens.inkPrimary,
                    ),
                  ),
                  const SizedBox(height: 8),
                  HugoButton(
                    label: 'Done',
                    variant: HugoButtonVariant.secondary,
                    size: HugoButtonSize.sm,
                    onPressed: onDismissOnce,
                  ),
                ],
              ),
            ),
            const SizedBox(height: 12),
          ],
          if (canCreateApiKey) ...<Widget>[
            HugoTextField(
              key: const ValueKey<String>('apikey-name-input'),
              controller: nameController,
              label: 'New API key label',
              hintText: 'e.g. CI inference key',
              enabled: !state.isSubmitting && !isOffline,
            ),
            const SizedBox(height: 8),
          ],
          Wrap(
            spacing: 8,
            runSpacing: 8,
            children: <Widget>[
              if (canCreateApiKey)
                HugoButton(
                  key: const ValueKey<String>('apikey-create'),
                  label: 'Create API key',
                  leadingIcon: Icons.add,
                  size: HugoButtonSize.sm,
                  loading: state.isSubmitting,
                  onPressed: state.isSubmitting || isOffline ? null : onCreateKey,
                ),
              HugoButton(
                key: const ValueKey<String>('apikey-revoke'),
                label: 'Revoke selected',
                leadingIcon: Icons.block,
                variant: HugoButtonVariant.danger,
                size: HugoButtonSize.sm,
                onPressed:
                    selectedRevoked || state.isSubmitting || isOffline
                        ? null
                        : onRevokeSelected,
              ),
            ],
          ),
          const SizedBox(height: 12),
          if (state.apiKeys.isEmpty)
            Text(
              'No API keys created yet.',
              style: TextStyle(
                fontSize: tokens.typeBodySize,
                color: tokens.inkSecondary,
              ),
            )
          else
            for (var i = 0; i < state.apiKeys.length; i++) ...<Widget>[
              if (i > 0) const SizedBox(height: 8),
              HugoListRow(
                key: ValueKey<String>('apikey-row-${state.apiKeys[i].id}'),
                title: state.apiKeys[i].name,
                subtitle: state.apiKeys[i].scopes.join(', '),
                selected: state.apiKeys[i].id == selected?.id,
                trailing: HugoStatusPill(
                  kind: state.apiKeys[i].revokedAt != null
                      ? HugoStatusKind.error
                      : HugoStatusKind.ok,
                  label:
                      state.apiKeys[i].revokedAt != null ? 'Revoked' : 'Active',
                ),
                onTap: () => onSelectKey(state.apiKeys[i].id),
              ),
            ],
        ],
      ),
    );
  }
}

String _providerBadgeLabel(InferenceModelProviderEnum provider) {
  switch (provider) {
    case InferenceModelProviderEnum.xai:
      return 'xAI';
    case InferenceModelProviderEnum.anthropic:
      return 'Anthropic';
    case InferenceModelProviderEnum.openai:
      return 'OpenAI';
    case InferenceModelProviderEnum.google:
      return 'Google';
    case InferenceModelProviderEnum.vertex:
      return 'Vertex';
    case InferenceModelProviderEnum.hugo:
      return 'HuGo';
    case InferenceModelProviderEnum.compat:
      return 'Compat';
  }
}

String? _costTierLabel(InferenceModelCostTierEnum? tier) {
  switch (tier) {
    case InferenceModelCostTierEnum.economy:
      return 'Economy';
    case InferenceModelCostTierEnum.standard:
      return 'Standard';
    case InferenceModelCostTierEnum.flagship:
      return 'Flagship';
    case InferenceModelCostTierEnum.unlimited:
      return 'Unlimited';
    case null:
      return null;
  }
}

String _formatContextWindow(int? ctx) {
  if (ctx == null || ctx <= 0) return 'Standard ctx';
  if (ctx >= 1000000) {
    return '${(ctx / 1000000).toStringAsFixed(1)}M ctx';
  }
  if (ctx >= 1000) {
    return '${(ctx / 1000).round()}K ctx';
  }
  return '$ctx ctx';
}

String _formatPricing(InferenceModel model) {
  final inUsd = model.inputPerMtok?.toDouble() ??
      (model.inputPerMtokMicros != null
          ? model.inputPerMtokMicros! / 1000000.0
          : null);
  final outUsd = model.outputPerMtok?.toDouble() ??
      (model.outputPerMtokMicros != null
          ? model.outputPerMtokMicros! / 1000000.0
          : null);
  if (inUsd == null && outUsd == null) return 'Included';
  final inStr = inUsd != null ? '\$${inUsd.toStringAsFixed(2)}' : '-';
  final outStr = outUsd != null ? '\$${outUsd.toStringAsFixed(2)}' : '-';
  return '$inStr / $outStr per 1M';
}
