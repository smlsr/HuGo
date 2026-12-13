import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/router.dart';
import '../../app/screen_state.dart';
import '../../app/shell.dart';
import '../../data/api_provider.dart';
import 'controller.dart';

/// `S15 Companions` (`/companions`) — create, wake, sleep, resize, and destroy
/// companion computers with entitlement limit visibility and Casbin gating.
class CompanionsScreen extends ConsumerStatefulWidget {
  const CompanionsScreen({
    super.key,
    this.animateSkeleton = true,
    this.onOpenPlanLink,
  });

  final bool animateSkeleton;
  final VoidCallback? onOpenPlanLink;

  @override
  ConsumerState<CompanionsScreen> createState() => _CompanionsScreenState();
}

class _CompanionsScreenState extends ConsumerState<CompanionsScreen> {
  final TextEditingController _nameController = TextEditingController();
  final TextEditingController _regionController =
      TextEditingController(text: 'us-east-1');
  String _selectedProvider = 'e2b';
  String _selectedSize = 'standard';
  bool _alwaysOn = false;
  bool _planLinkNoticeShown = false;

  @override
  void dispose() {
    _nameController.dispose();
    _regionController.dispose();
    super.dispose();
  }

  Future<void> _confirmDestroy(Computer computer) async {
    final id = computer.id;
    if (id == null || id.isEmpty) return;
    final confirmed = await showHugoDialog<bool>(
      context: context,
      builder: (BuildContext dialogContext) => HugoDialog(
        title: 'Destroy companion?',
        description:
            'Remove ${computer.name ?? id} permanently. Running sessions on this companion will stop.',
        actions: <Widget>[
          HugoButton(
            label: 'Cancel',
            variant: HugoButtonVariant.secondary,
            onPressed: () => Navigator.of(dialogContext).pop(false),
          ),
          HugoButton(
            key: const ValueKey<String>('companion-destroy-confirm'),
            label: 'Destroy',
            variant: HugoButtonVariant.danger,
            onPressed: () => Navigator.of(dialogContext).pop(true),
          ),
        ],
      ),
    );
    if (confirmed == true && mounted) {
      await ref.read(companionsControllerProvider.notifier).destroyCompanion(id);
    }
  }

  String? _resolvePlanPortalUrl() {
    final endpoint = ref.read(hugoEndpointProvider);
    if (!endpoint.isLocal &&
        endpoint.baseUri.hasScheme &&
        endpoint.baseUri.host.isNotEmpty) {
      return endpoint.baseUri.resolve('/portal/plan').toString();
    }
    return null;
  }

  void _openPlanLink() {
    setState(() {
      _planLinkNoticeShown = true;
    });
    final callback = widget.onOpenPlanLink;
    if (callback != null) {
      callback();
      return;
    }
    GoRouter.maybeOf(context)?.go(HugoRoutes.settings);
  }

  @override
  Widget build(BuildContext context) {
    final state = ref.watch(companionsControllerProvider);
    final controller = ref.read(companionsControllerProvider.notifier);
    final permissions = ref.watch(shellPermissionsProvider).maybeWhen(
          data: (ShellPermissions p) => p,
          orElse: ShellPermissions.empty,
        );

    final canWrite = permissions.can('computer', 'write');
    final canAdmin = permissions.can('computer', 'admin');
    final tokens = context.hugoTokens;

    final allowedProviders = _resolveAllowedProviders(state.entitlements);
    final allowedSizes = _resolveAllowedSizes(state.entitlements);
    final effectiveProvider =
        _reconcileProvider(_selectedProvider, allowedProviders);
    final effectiveSize = _reconcileSize(_selectedSize, allowedSizes);

    final emptyAction = canWrite
        ? HugoButton(
            key: const ValueKey<String>('companion-new'),
            label: 'New companion',
            leadingIcon: Icons.add,
            onPressed: controller.openCreateForm,
          )
        : null;

    return SizedBox.expand(
      key: const ValueKey<String>('companions-page'),
      child: HugoScreenStateView(
        status: state.showCreateForm && state.status == HugoScreenStatus.empty
            ? HugoScreenStatus.ready
            : state.status,
        title: 'No companion computers yet',
        emptyMessage:
            'Create a companion computer to give your bots an isolated browser and terminal.',
        errorMessage: state.errorMessage ?? 'Unable to load companion computers.',
        animateSkeleton: widget.animateSkeleton,
        onRetry: () => controller.load(force: true),
        emptyAction: emptyAction,
        readyChild: LayoutBuilder(
          builder: (BuildContext context, BoxConstraints constraints) {
            final isWide = constraints.maxWidth >= kShellWideBreakpoint;
            return SingleChildScrollView(
              padding: const EdgeInsets.all(20),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: <Widget>[
                  _CompanionsHeader(
                    state: state,
                    canWrite: canWrite,
                    onNewPressed: controller.openCreateForm,
                    onRefreshPressed: () => controller.load(force: true),
                  ),
                  if (state.entitlements != null) ...<Widget>[
                    const SizedBox(height: 14),
                    _EntitlementSummaryCard(entitlements: state.entitlements!),
                  ],
                  if (state.isAtCompanionLimit) ...<Widget>[
                    const SizedBox(height: 12),
                    _CompanionLimitBanner(
                      message: state.effectiveLimitMessage,
                      planLinkNoticeShown: _planLinkNoticeShown,
                      showUpgradeLink: !state.isMemberAllocationLimit,
                      planPortalUrl: _resolvePlanPortalUrl(),
                      onOpenPlans: _openPlanLink,
                    ),
                  ],
                  if (state.bannerMessage != null &&
                      state.bannerMessage!.isNotEmpty) ...<Widget>[
                    const SizedBox(height: 12),
                    _InfoBanner(
                      key: const ValueKey<String>('companions-feedback-banner'),
                      message: state.bannerMessage!,
                    ),
                  ],
                  if (state.showCreateForm && canWrite) ...<Widget>[
                    const SizedBox(height: 16),
                    _CreateCompanionCard(
                      nameController: _nameController,
                      regionController: _regionController,
                      allowedProviders: allowedProviders,
                      allowedSizes: allowedSizes,
                      selectedProvider: effectiveProvider,
                      selectedSize: effectiveSize,
                      alwaysOn: _alwaysOn,
                      isSubmitting: state.isSubmitting,
                      onProviderChanged: (String v) =>
                          setState(() => _selectedProvider = v),
                      onSizeChanged: (String v) =>
                          setState(() => _selectedSize = v),
                      onAlwaysOnChanged: (bool v) =>
                          setState(() => _alwaysOn = v),
                      onCancel: controller.closeCreateForm,
                      onSubmit: () async {
                        final ok = await controller.createCompanion(
                          name: _nameController.text,
                          provider: effectiveProvider,
                          size: effectiveSize,
                          region: _regionController.text,
                          alwaysOn: _alwaysOn,
                        );
                        if (ok && mounted) {
                          _nameController.clear();
                        }
                      },
                    ),
                  ],
                  const SizedBox(height: 16),
                  if (state.computers.isEmpty)
                    Container(
                      padding: const EdgeInsets.all(20),
                      decoration: BoxDecoration(
                        color: tokens.surfaceCard,
                        borderRadius: BorderRadius.circular(tokens.radiusLg),
                        border: Border.all(color: tokens.fillBorder),
                      ),
                      child: Text(
                        'No companion computers configured yet.',
                        style: TextStyle(
                          fontSize: tokens.typeBodySize,
                          color: tokens.inkSecondary,
                        ),
                      ),
                    )
                  else if (isWide)
                    Row(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: <Widget>[
                        Expanded(
                          flex: 5,
                          child: _CompanionList(
                            computers: state.computers,
                            selectedId: state.selectedComputer?.id,
                            onSelect: controller.selectComputer,
                          ),
                        ),
                        const SizedBox(width: 16),
                        Expanded(
                          flex: 6,
                          child: _CompanionDetailCard(
                            computer: state.selectedComputer!,
                            allowedSizes: allowedSizes,
                            canWrite: canWrite,
                            canAdmin: canAdmin,
                            isSubmitting: state.isSubmitting,
                            isOffline: state.status == HugoScreenStatus.offline,
                            onWake: () => controller
                                .wakeCompanion(state.selectedComputer!.id ?? ''),
                            onSleep: () => controller.sleepCompanion(
                              state.selectedComputer!.id ?? '',
                            ),
                            onResize: (String size) => controller.resizeCompanion(
                              state.selectedComputer!.id ?? '',
                              size: size,
                            ),
                            onDestroy: () =>
                                _confirmDestroy(state.selectedComputer!),
                          ),
                        ),
                      ],
                    )
                  else
                    Column(
                      crossAxisAlignment: CrossAxisAlignment.stretch,
                      children: <Widget>[
                        _CompanionList(
                          computers: state.computers,
                          selectedId: state.selectedComputer?.id,
                          onSelect: controller.selectComputer,
                        ),
                        const SizedBox(height: 16),
                        _CompanionDetailCard(
                          computer: state.selectedComputer!,
                          allowedSizes: allowedSizes,
                          canWrite: canWrite,
                          canAdmin: canAdmin,
                          isSubmitting: state.isSubmitting,
                          isOffline: state.status == HugoScreenStatus.offline,
                          onWake: () => controller
                              .wakeCompanion(state.selectedComputer!.id ?? ''),
                          onSleep: () => controller.sleepCompanion(
                            state.selectedComputer!.id ?? '',
                          ),
                          onResize: (String size) => controller.resizeCompanion(
                            state.selectedComputer!.id ?? '',
                            size: size,
                          ),
                          onDestroy: () =>
                              _confirmDestroy(state.selectedComputer!),
                        ),
                      ],
                    ),
                ],
              ),
            );
          },
        ),
      ),
    );
  }
}

class _CompanionsHeader extends StatelessWidget {
  const _CompanionsHeader({
    required this.state,
    required this.canWrite,
    required this.onNewPressed,
    required this.onRefreshPressed,
  });

  final CompanionsState state;
  final bool canWrite;
  final VoidCallback onNewPressed;
  final VoidCallback onRefreshPressed;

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
              'Companions',
              style: Theme.of(context).textTheme.headlineSmall,
            ),
            const SizedBox(height: 4),
            Text(
              'Managed cloud and local companion computers for your bots.',
              style: TextStyle(
                fontSize: tokens.typeBodySize,
                color: tokens.inkSecondary,
              ),
            ),
          ],
        ),
        Row(
          mainAxisSize: MainAxisSize.min,
          children: <Widget>[
            HugoButton(
              label: 'Refresh',
              variant: HugoButtonVariant.secondary,
              size: HugoButtonSize.sm,
              onPressed: state.isSubmitting ? null : onRefreshPressed,
            ),
            if (canWrite) ...<Widget>[
              const SizedBox(width: 8),
              HugoButton(
                key: const ValueKey<String>('companion-new'),
                label: 'New companion',
                leadingIcon: Icons.add,
                size: HugoButtonSize.sm,
                onPressed: state.isSubmitting ? null : onNewPressed,
              ),
            ],
          ],
        ),
      ],
    );
  }
}

class _EntitlementSummaryCard extends StatelessWidget {
  const _EntitlementSummaryCard({required this.entitlements});

  final Entitlements entitlements;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final usage = entitlements.usage;
    final limits = entitlements.limits;
    final atCap = usage.companions >= limits.maxCompanions;

    return Container(
      padding: const EdgeInsets.all(14),
      decoration: BoxDecoration(
        color: tokens.surfaceCard,
        borderRadius: BorderRadius.circular(tokens.radiusLg),
        border: Border.all(color: tokens.fillBorder),
      ),
      child: Wrap(
        spacing: 16,
        runSpacing: 8,
        crossAxisAlignment: WrapCrossAlignment.center,
        children: <Widget>[
          HugoStatusPill(
            kind: atCap ? HugoStatusKind.warn : HugoStatusKind.ok,
            label: atCap ? 'Plan limit reached' : 'Plan: ${entitlements.planName}',
          ),
          Text(
            'Companions: ${usage.companions} / ${limits.maxCompanions}',
            style: TextStyle(
              fontSize: tokens.typeBodySize,
              color: tokens.inkPrimary,
            ),
          ),
          Text(
            'Always-on: ${usage.alwaysOn} / ${limits.maxAlwaysOn}',
            style: TextStyle(
              fontSize: tokens.typeBodySize,
              color: tokens.inkSecondary,
            ),
          ),
          Text(
            'Included hours: ${usage.computerHoursUsed.toStringAsFixed(1)} / ${limits.computerHoursPerMo} h',
            style: TextStyle(
              fontSize: tokens.typeBodySize,
              color: tokens.inkSecondary,
            ),
          ),
        ],
      ),
    );
  }
}

class _CompanionLimitBanner extends StatelessWidget {
  const _CompanionLimitBanner({
    required this.message,
    required this.planLinkNoticeShown,
    required this.showUpgradeLink,
    required this.planPortalUrl,
    required this.onOpenPlans,
  });

  final String message;
  final bool planLinkNoticeShown;
  final bool showUpgradeLink;
  final String? planPortalUrl;
  final VoidCallback onOpenPlans;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final portalHint = planPortalUrl != null
        ? 'Manage plan at $planPortalUrl or in Settings (/settings)'
        : 'Manage plan in Settings (/settings)';
    return Container(
      padding: const EdgeInsets.all(14),
      decoration: BoxDecoration(
        color: tokens.statusWarnSurface,
        borderRadius: BorderRadius.circular(tokens.radiusLg),
        border: Border.all(color: tokens.statusWarn),
      ),
      child: Wrap(
        alignment: WrapAlignment.spaceBetween,
        crossAxisAlignment: WrapCrossAlignment.center,
        spacing: 12,
        runSpacing: 8,
        children: <Widget>[
          Row(
            mainAxisSize: MainAxisSize.min,
            children: <Widget>[
              HugoStatusPill(
                kind: HugoStatusKind.warn,
                label: 'Limit reached',
              ),
              const SizedBox(width: 10),
              ConstrainedBox(
                constraints: const BoxConstraints(maxWidth: 460),
                child: Text(
                  planLinkNoticeShown ? '$message ($portalHint)' : message,
                  style: TextStyle(
                    fontSize: tokens.typeBodySize,
                    color: tokens.inkPrimary,
                  ),
                ),
              ),
            ],
          ),
          if (showUpgradeLink)
            HugoButton(
              key: const ValueKey<String>('companion-limit'),
              label: 'Upgrade plan',
              variant: HugoButtonVariant.secondary,
              size: HugoButtonSize.sm,
              onPressed: onOpenPlans,
            ),
        ],
      ),
    );
  }
}

class _InfoBanner extends StatelessWidget {
  const _InfoBanner({super.key, required this.message});

  final String message;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    return Container(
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

class _CreateCompanionCard extends StatelessWidget {
  const _CreateCompanionCard({
    required this.nameController,
    required this.regionController,
    required this.allowedProviders,
    required this.allowedSizes,
    required this.selectedProvider,
    required this.selectedSize,
    required this.alwaysOn,
    required this.isSubmitting,
    required this.onProviderChanged,
    required this.onSizeChanged,
    required this.onAlwaysOnChanged,
    required this.onCancel,
    required this.onSubmit,
  });

  final TextEditingController nameController;
  final TextEditingController regionController;
  final List<String> allowedProviders;
  final List<String> allowedSizes;
  final String selectedProvider;
  final String selectedSize;
  final bool alwaysOn;
  final bool isSubmitting;
  final ValueChanged<String> onProviderChanged;
  final ValueChanged<String> onSizeChanged;
  final ValueChanged<bool> onAlwaysOnChanged;
  final VoidCallback onCancel;
  final VoidCallback onSubmit;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;

    return Container(
      key: const ValueKey<String>('companion-create-form'),
      padding: const EdgeInsets.all(16),
      decoration: BoxDecoration(
        color: tokens.surfaceElevated,
        borderRadius: BorderRadius.circular(tokens.radiusLg),
        border: Border.all(color: tokens.fillBorderStrong),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: <Widget>[
          Text(
            'Create companion computer',
            style: Theme.of(context).textTheme.titleMedium,
          ),
          const SizedBox(height: 12),
          HugoTextField(
            key: const ValueKey<String>('companion-name-input'),
            controller: nameController,
            label: 'Companion name',
            hintText: 'e.g. atlas-box-2',
            enabled: !isSubmitting,
          ),
          const SizedBox(height: 12),
          Text(
            'Provider',
            style: TextStyle(
              fontSize: tokens.typeCaptionSize,
              color: tokens.inkSecondary,
            ),
          ),
          const SizedBox(height: 6),
          Wrap(
            spacing: 8,
            runSpacing: 8,
            children: <Widget>[
              for (final p in allowedProviders)
                HugoChip(
                  key: ValueKey<String>('companion-provider-$p'),
                  label: p.toUpperCase(),
                  selected: selectedProvider == p,
                  enabled: !isSubmitting,
                  onTap: () => onProviderChanged(p),
                ),
            ],
          ),
          const SizedBox(height: 12),
          Text(
            'Size',
            style: TextStyle(
              fontSize: tokens.typeCaptionSize,
              color: tokens.inkSecondary,
            ),
          ),
          const SizedBox(height: 6),
          Wrap(
            spacing: 8,
            runSpacing: 8,
            children: <Widget>[
              for (final s in allowedSizes)
                HugoChip(
                  key: ValueKey<String>('companion-size-$s'),
                  label: s,
                  selected: selectedSize == s,
                  enabled: !isSubmitting,
                  onTap: () => onSizeChanged(s),
                ),
            ],
          ),
          const SizedBox(height: 12),
          HugoTextField(
            key: const ValueKey<String>('companion-region-input'),
            controller: regionController,
            label: 'Region',
            hintText: 'us-east-1',
            enabled: !isSubmitting,
          ),
          const SizedBox(height: 10),
          Row(
            children: <Widget>[
              Switch(
                key: const ValueKey<String>('companion-always-on-toggle'),
                value: alwaysOn,
                onChanged: isSubmitting ? null : onAlwaysOnChanged,
              ),
              const SizedBox(width: 8),
              Text(
                'Keep always-on',
                style: TextStyle(
                  fontSize: tokens.typeBodySize,
                  color: tokens.inkPrimary,
                ),
              ),
            ],
          ),
          const SizedBox(height: 14),
          Row(
            mainAxisAlignment: MainAxisAlignment.end,
            children: <Widget>[
              HugoButton(
                label: 'Cancel',
                variant: HugoButtonVariant.secondary,
                onPressed: isSubmitting ? null : onCancel,
              ),
              const SizedBox(width: 8),
              HugoButton(
                key: const ValueKey<String>('companion-create'),
                label: 'Create companion',
                loading: isSubmitting,
                onPressed: isSubmitting ? null : onSubmit,
              ),
            ],
          ),
        ],
      ),
    );
  }
}

class _CompanionList extends StatelessWidget {
  const _CompanionList({
    required this.computers,
    required this.selectedId,
    required this.onSelect,
  });

  final List<Computer> computers;
  final String? selectedId;
  final ValueChanged<String> onSelect;

  @override
  Widget build(BuildContext context) {
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: <Widget>[
        for (var i = 0; i < computers.length; i++) ...<Widget>[
          if (i > 0) const SizedBox(height: 8),
          HugoListRow(
            key: ValueKey<String>('companion-row-${computers[i].id ?? i}'),
            title: computers[i].name ?? computers[i].id ?? 'Companion',
            subtitle:
                '${(computers[i].provider ?? 'cloud').toUpperCase()} · ${computers[i].size ?? 'standard'} · ${computers[i].region ?? 'default'}',
            selected: computers[i].id == selectedId,
            trailing: _computerStatusPill(computers[i].state),
            onTap: () {
              final id = computers[i].id;
              if (id != null) onSelect(id);
            },
          ),
        ],
      ],
    );
  }
}

class _CompanionDetailCard extends StatelessWidget {
  const _CompanionDetailCard({
    required this.computer,
    required this.allowedSizes,
    required this.canWrite,
    required this.canAdmin,
    required this.isSubmitting,
    required this.isOffline,
    required this.onWake,
    required this.onSleep,
    required this.onResize,
    required this.onDestroy,
  });

  final Computer computer;
  final List<String> allowedSizes;
  final bool canWrite;
  final bool canAdmin;
  final bool isSubmitting;
  final bool isOffline;
  final VoidCallback onWake;
  final VoidCallback onSleep;
  final ValueChanged<String> onResize;
  final VoidCallback onDestroy;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final stateStr = (computer.state ?? 'stopped').toLowerCase();
    final isRunning = stateStr == 'running';
    final isCreating = stateStr == 'creating';
    final id = computer.id ?? '';

    return Container(
      key: const ValueKey<String>('companion-detail-card'),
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
                  computer.name ?? id,
                  style: Theme.of(context).textTheme.titleMedium,
                ),
              ),
              _computerStatusPill(computer.state),
            ],
          ),
          const SizedBox(height: 10),
          Wrap(
            spacing: 12,
            runSpacing: 6,
            children: <Widget>[
              HugoChip(
                label: 'Provider: ${(computer.provider ?? 'cloud').toUpperCase()}',
              ),
              HugoChip(label: 'Size: ${computer.size ?? 'standard'}'),
              HugoChip(label: 'Region: ${computer.region ?? 'default'}'),
              HugoChip(
                label: (computer.alwaysOn ?? false) ? 'Always-on' : 'On-demand',
              ),
            ],
          ),
          const SizedBox(height: 16),
          Wrap(
            spacing: 8,
            runSpacing: 8,
            children: <Widget>[
              if (id.isNotEmpty)
                HugoButton(
                  label: 'Open live screen',
                  variant: HugoButtonVariant.secondary,
                  size: HugoButtonSize.sm,
                  onPressed: () => GoRouter.maybeOf(context)
                      ?.go(HugoRoutes.liveComputerPath(id)),
                ),
              if (canWrite) ...<Widget>[
                HugoButton(
                  key: const ValueKey<String>('companion-wake'),
                  label: 'Wake',
                  leadingIcon: Icons.play_arrow,
                  size: HugoButtonSize.sm,
                  loading: isSubmitting && !isRunning,
                  onPressed:
                      isSubmitting || isOffline || isRunning || isCreating
                          ? null
                          : onWake,
                ),
                HugoButton(
                  key: const ValueKey<String>('companion-sleep'),
                  label: 'Sleep',
                  leadingIcon: Icons.bedtime_outlined,
                  variant: HugoButtonVariant.secondary,
                  size: HugoButtonSize.sm,
                  loading: isSubmitting && isRunning,
                  onPressed: isSubmitting || isOffline || !isRunning
                      ? null
                      : onSleep,
                ),
              ],
              if (canAdmin)
                HugoButton(
                  key: const ValueKey<String>('companion-destroy'),
                  label: 'Destroy',
                  leadingIcon: Icons.delete_outline,
                  variant: HugoButtonVariant.danger,
                  size: HugoButtonSize.sm,
                  onPressed: isSubmitting || isOffline ? null : onDestroy,
                ),
            ],
          ),
          if (canWrite) ...<Widget>[
            const SizedBox(height: 14),
            Text(
              'Resize companion',
              style: TextStyle(
                fontSize: tokens.typeCaptionSize,
                color: tokens.inkSecondary,
              ),
            ),
            const SizedBox(height: 6),
            Wrap(
              spacing: 8,
              runSpacing: 8,
              children: <Widget>[
                for (final size in allowedSizes)
                  HugoChip(
                    key: ValueKey<String>('companion-resize-$size'),
                    label: size,
                    selected: computer.size == size,
                    enabled: !isSubmitting && !isOffline,
                    onTap: computer.size == size ? null : () => onResize(size),
                  ),
              ],
            ),
          ],
        ],
      ),
    );
  }
}

List<String> _resolveAllowedProviders(Entitlements? entitlements) {
  final raw = entitlements?.limits.allowedProviders
      .map((EntitlementLimitsAllowedProvidersEnum e) => e.value)
      .where((String p) => p.toLowerCase() != 'host')
      .toList(growable: false);
  if (raw != null && raw.isNotEmpty) return raw;
  return const <String>['e2b', 'fly', 'docker'];
}

List<String> _resolveAllowedSizes(Entitlements? entitlements) {
  final raw = entitlements?.limits.allowedSizes
      .map((EntitlementLimitsAllowedSizesEnum e) => e.value)
      .toList(growable: false);
  if (raw != null && raw.isNotEmpty) return raw;
  return const <String>['small', 'standard', 'large'];
}

String _reconcileProvider(String selected, List<String> allowed) {
  if (allowed.contains(selected)) return selected;
  for (final provider in allowed) {
    if (provider.toLowerCase() != 'docker') {
      return provider;
    }
  }
  return allowed.first;
}

String _reconcileSize(String selected, List<String> allowed) {
  if (allowed.contains(selected)) return selected;
  if (allowed.contains('standard')) return 'standard';
  return allowed.first;
}

HugoStatusPill _computerStatusPill(String? rawState) {
  switch ((rawState ?? 'stopped').toLowerCase()) {
    case 'running':
      return HugoStatusPill(kind: HugoStatusKind.ok, label: 'Running');
    case 'creating':
      return HugoStatusPill(kind: HugoStatusKind.info, label: 'Creating');
    case 'paused':
      return HugoStatusPill(kind: HugoStatusKind.warn, label: 'Paused');
    case 'error':
      return HugoStatusPill(kind: HugoStatusKind.error, label: 'Error');
    case 'gone':
      return HugoStatusPill(kind: HugoStatusKind.idle, label: 'Gone');
    case 'stopped':
    default:
      return HugoStatusPill(kind: HugoStatusKind.idle, label: 'Stopped');
  }
}
