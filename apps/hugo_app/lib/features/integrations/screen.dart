import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import 'controller.dart';

/// `S37 Top 20 Integrations & Discovery Policies` (`/integrations`).
///
/// Renders the baked-in Top 20 catalog with 1-click setup drawer, Cloud Known
/// Directory trust-tier badges, on-demand multi-protocol discovery
/// (Cloud Directory + DNS/Poppy + `.well-known`) with explicit
/// `Origin Verified` vs. `Untrusted` badges, consent approve / Force-Browser
/// decisions, and per-domain routing policies displaying `'Browser Forced (CR-007)'`
/// (`CR-009`, `D-053`, `D-058`).
class IntegrationsScreen extends ConsumerStatefulWidget {
  const IntegrationsScreen({super.key});

  @override
  ConsumerState<IntegrationsScreen> createState() => _IntegrationsScreenState();
}

class _IntegrationsScreenState extends ConsumerState<IntegrationsScreen> {
  final TextEditingController _discoverController = TextEditingController();

  @override
  void dispose() {
    _discoverController.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final state = ref.watch(integrationsControllerProvider);
    final controller = ref.read(integrationsControllerProvider.notifier);
    final perms = ref.watch(shellPermissionsProvider).maybeWhen(
          data: (ShellPermissions p) => p,
          orElse: ShellPermissions.empty,
        );
    final canConnect = perms.can('mcp_server', 'write');
    final canPolicyWrite = perms.can('integration_policy', 'write');
    final canPolicyAdmin = perms.can('integration_policy', 'admin');
    final tokens = context.hugoTokens;
    final selectedTemplate = state.selectedTemplate;

    return HugoScreenStateView(
      status: state.status,
      title: 'Integrations Hub',
      emptyMessage:
          'No Top 20 integrations, directory entries, or domain routing policies loaded.',
      errorMessage:
          state.errorMessage ?? 'Unable to load Integrations Hub data.',
      offlineMessage:
          'Offline — showing cached integrations catalog and domain policies.',
      onRetry: controller.load,
      animateSkeleton: false,
      readyChild: SingleChildScrollView(
        key: const ValueKey<String>('integrations-page'),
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
                        'Integrations Hub',
                        style: Theme.of(context).textTheme.headlineSmall,
                      ),
                      const SizedBox(height: 4),
                      Text(
                        'Connect baked-in Top 20 defaults, discover DNS/Poppy/.well-known connectors, and govern Digital-First vs. Force-Browser routing.',
                        style: TextStyle(
                          fontSize: tokens.typeBodySize,
                          color: tokens.inkSecondary,
                        ),
                      ),
                    ],
                  ),
                ),
                HugoStatusPill(
                  kind: HugoStatusKind.info,
                  label: '${state.top20.length} Top 20',
                ),
              ],
            ),
            if (state.errorMessage != null) ...<Widget>[
              const SizedBox(height: 12),
              _InfoStrip(
                key: const ValueKey<String>('integrations-error-banner'),
                kind: HugoStatusKind.error,
                label: 'Error',
                text: state.errorMessage!,
              ),
            ],
            if (state.statusMessage != null) ...<Widget>[
              const SizedBox(height: 12),
              _InfoStrip(
                key: const ValueKey<String>('integrations-status-banner'),
                kind: HugoStatusKind.ok,
                label: 'Updated',
                text: state.statusMessage!,
              ),
            ],
            const SizedBox(height: 16),
            // 1. Top 20 Catalog
            Text(
              'Top 20 Default Integrations (${state.top20.length})',
              style: Theme.of(context).textTheme.titleMedium,
            ),
            const SizedBox(height: 8),
            for (final tpl in state.top20) ...<Widget>[
              HugoListRow(
                key: ValueKey<String>('integration-top20-card-${tpl.id}'),
                title: '${tpl.vendorName} · ${tpl.category}',
                subtitle:
                    '${tpl.connectorKind} · Auth: ${tpl.authMethod} · ${tpl.summary ?? tpl.domains.join(", ")}',
                selected: selectedTemplate?.id == tpl.id,
                trailing: Wrap(
                  spacing: 6,
                  crossAxisAlignment: WrapCrossAlignment.center,
                  children: <Widget>[
                    HugoStatusPill(
                      kind: state.connectedTemplateIds.contains(tpl.id)
                          ? HugoStatusKind.ok
                          : _trustKind(tpl.trustTier),
                      label: state.connectedTemplateIds.contains(tpl.id)
                          ? 'Connected'
                          : _trustLabel(tpl.trustTier),
                    ),
                    if (canConnect)
                      HugoButton(
                        key: ValueKey<String>(
                          'integration-connect-btn-${tpl.id}',
                        ),
                        label: state.connectedTemplateIds.contains(tpl.id)
                            ? 'Reconnect'
                            : 'Connect',
                        size: HugoButtonSize.sm,
                        onPressed: state.isMutating
                            ? null
                            : () => controller.connectTop20(tpl),
                      ),
                  ],
                ),
                onTap: () => controller.selectTemplate(tpl.id),
              ),
              const SizedBox(height: 8),
            ],
            if (selectedTemplate != null) ...<Widget>[
              const SizedBox(height: 8),
              DecoratedBox(
                key: const ValueKey<String>('integration-setup-drawer'),
                decoration: BoxDecoration(
                  color: tokens.surfaceElevated,
                  borderRadius: BorderRadius.circular(tokens.radiusLg),
                  border: Border.all(color: tokens.fillBorderStrong),
                ),
                child: Padding(
                  padding: const EdgeInsets.all(14),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: <Widget>[
                      Text(
                        '1-Click Setup · ${selectedTemplate.vendorName}',
                        style: Theme.of(context).textTheme.titleSmall,
                      ),
                      const SizedBox(height: 4),
                      Text(
                        'Domains: ${selectedTemplate.domains.join(", ")} · '
                        'Transport: ${selectedTemplate.defaultTransport ?? "streamable_http"} · '
                        'Auth: ${selectedTemplate.authMethod}',
                        style: TextStyle(
                          fontSize: tokens.typeCaptionSize,
                          color: tokens.inkSecondary,
                        ),
                      ),
                    ],
                  ),
                ),
              ),
            ],
            const SizedBox(height: 20),
            // 2. On-demand Multi-Protocol Domain Discovery
            Text(
              'Multi-Protocol Domain Discovery',
              style: Theme.of(context).textTheme.titleMedium,
            ),
            const SizedBox(height: 8),
            DecoratedBox(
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
                    if (canPolicyWrite) ...<Widget>[
                      HugoTextField(
                        key: const ValueKey<String>(
                          'integration-discover-input',
                        ),
                        controller: _discoverController,
                        label:
                            'Domain to scan (Cloud Directory + DNS/Poppy + .well-known)',
                        hintText: 'linear.app',
                      ),
                      const SizedBox(height: 10),
                      HugoButton(
                        key: const ValueKey<String>('integration-discover-btn'),
                        label: 'Discover connectors',
                        loading: state.isMutating,
                        onPressed: state.isMutating
                            ? null
                            : () => controller
                                .discoverDomain(_discoverController.text),
                      ),
                    ] else
                      Text(
                        'Discovery scanning requires integration_policy:write permission.',
                        style: TextStyle(
                          fontSize: tokens.typeCaptionSize,
                          color: tokens.inkSecondary,
                        ),
                      ),
                    if (state.discovered.isNotEmpty) ...<Widget>[
                      const SizedBox(height: 12),
                      for (final item in state.discovered) ...<Widget>[
                        _DiscoveredRow(
                          item: item,
                          canDecide: canPolicyWrite,
                          isMutating: state.isMutating,
                          onApprove: () => controller.decideDiscovered(
                            item,
                            decision: IntegrationDecisionRequestDecisionEnum
                                .approve,
                          ),
                          onForceBrowser: () => controller.decideDiscovered(
                            item,
                            decision: IntegrationDecisionRequestDecisionEnum
                                .denyAndForceBrowser,
                            reason: 'Pinned to Browser MCP (CR-007)',
                          ),
                        ),
                        const SizedBox(height: 8),
                      ],
                    ],
                  ],
                ),
              ),
            ),
            const SizedBox(height: 20),
            // 3. Per-Domain Routing Policies
            Text(
              'Domain Routing Policies (${state.policies.length})',
              style: Theme.of(context).textTheme.titleMedium,
            ),
            const SizedBox(height: 8),
            for (final policy in state.policies) ...<Widget>[
              HugoListRow(
                key: ValueKey<String>('integration-policy-row-${policy.domain}'),
                title: policy.domain,
                subtitle:
                    'Mode: ${policy.routingMode.value}'
                    '${policy.reason != null ? " · ${policy.reason}" : ""}',
                trailing: Wrap(
                  spacing: 6,
                  crossAxisAlignment: WrapCrossAlignment.center,
                  children: <Widget>[
                    HugoStatusPill(
                      kind: _policyKind(policy.routingMode),
                      label: _policyLabel(policy.routingMode),
                    ),
                    if (canPolicyAdmin)
                      HugoButton(
                        key: ValueKey<String>(
                          'integration-policy-mode-${policy.domain}',
                        ),
                        label: 'Cycle mode',
                        size: HugoButtonSize.sm,
                        variant: HugoButtonVariant.secondary,
                        onPressed: state.isMutating
                            ? null
                            : () => controller.updateDomainPolicyMode(
                                  policy.domain,
                                  _nextPolicyMode(policy.routingMode),
                                ),
                      ),
                  ],
                ),
              ),
              const SizedBox(height: 8),
            ],
            const SizedBox(height: 20),
            // 4. Cloud Known Directory
            Text(
              'Cloud Known Directory (${state.directory.length})',
              style: Theme.of(context).textTheme.titleMedium,
            ),
            const SizedBox(height: 8),
            for (final entry in state.directory) ...<Widget>[
              HugoListRow(
                key: ValueKey<String>('integration-directory-${entry.id}'),
                title: '${entry.vendorName} (${entry.domain})',
                subtitle:
                    '${entry.connectorKind} · ${entry.endpointUrl ?? "directory record"}',
                trailing: HugoStatusPill(
                  kind: _trustKind(entry.trustTier),
                  label: _trustLabel(entry.trustTier),
                ),
              ),
              const SizedBox(height: 6),
            ],
          ],
        ),
      ),
    );
  }

  static PutIntegrationDomainPolicyRequestRoutingModeEnum _nextPolicyMode(
    IntegrationDomainPolicyRoutingModeEnum current,
  ) {
    return switch (current) {
      IntegrationDomainPolicyRoutingModeEnum.digitalPreferred =>
        PutIntegrationDomainPolicyRequestRoutingModeEnum.askOnDiscover,
      IntegrationDomainPolicyRoutingModeEnum.askOnDiscover =>
        PutIntegrationDomainPolicyRequestRoutingModeEnum.forceBrowser,
      IntegrationDomainPolicyRoutingModeEnum.forceBrowser =>
        PutIntegrationDomainPolicyRequestRoutingModeEnum.digitalOnly,
      IntegrationDomainPolicyRoutingModeEnum.digitalOnly =>
        PutIntegrationDomainPolicyRequestRoutingModeEnum.digitalPreferred,
    };
  }

  static HugoStatusKind _policyKind(
    IntegrationDomainPolicyRoutingModeEnum mode,
  ) =>
      switch (mode) {
        IntegrationDomainPolicyRoutingModeEnum.digitalPreferred =>
          HugoStatusKind.ok,
        IntegrationDomainPolicyRoutingModeEnum.askOnDiscover =>
          HugoStatusKind.info,
        IntegrationDomainPolicyRoutingModeEnum.forceBrowser =>
          HugoStatusKind.warn,
        IntegrationDomainPolicyRoutingModeEnum.digitalOnly =>
          HugoStatusKind.ok,
      };

  static String _policyLabel(IntegrationDomainPolicyRoutingModeEnum mode) =>
      switch (mode) {
        IntegrationDomainPolicyRoutingModeEnum.digitalPreferred =>
          'Digital Preferred',
        IntegrationDomainPolicyRoutingModeEnum.askOnDiscover =>
          'Ask on Discover',
        IntegrationDomainPolicyRoutingModeEnum.forceBrowser =>
          'Browser Forced (CR-007)',
        IntegrationDomainPolicyRoutingModeEnum.digitalOnly => 'Digital Only',
      };

  static HugoStatusKind _trustKind(String tier) {
    final norm = tier.trim().toLowerCase();
    if (norm == 'verified' ||
        norm == 'official' ||
        norm == 'verified_first_party' ||
        norm == 'verified_vendor' ||
        norm == 'origin_verified') {
      return HugoStatusKind.ok;
    }
    if (norm == 'community') return HugoStatusKind.info;
    if (norm == 'untrusted') return HugoStatusKind.error;
    if (norm == 'unverified') return HugoStatusKind.warn;
    return HugoStatusKind.warn;
  }

  static String _trustLabel(String tier) {
    final norm = tier.trim().toLowerCase();
    if (norm == 'official') return 'Official';
    if (norm == 'verified') return 'Verified';
    if (norm == 'verified_first_party') return 'Verified 1st Party';
    if (norm == 'verified_vendor') return 'Verified Vendor';
    if (norm == 'origin_verified') return 'Origin Verified';
    if (norm == 'community') return 'Community';
    if (norm == 'unverified') return 'Unverified';
    if (norm == 'untrusted') return 'Untrusted';
    return tier;
  }
}

class _DiscoveredRow extends StatelessWidget {
  const _DiscoveredRow({
    required this.item,
    required this.canDecide,
    required this.isMutating,
    required this.onApprove,
    required this.onForceBrowser,
  });

  final DiscoveredIntegration item;
  final bool canDecide;
  final bool isMutating;
  final VoidCallback onApprove;
  final VoidCallback onForceBrowser;

  bool get _isOriginVerified {
    final t = item.trustTier.trim().toLowerCase();
    return t == 'official' ||
        t == 'verified' ||
        t == 'verified_first_party' ||
        t == 'verified_vendor' ||
        t == 'origin_verified';
  }

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    return DecoratedBox(
      key: ValueKey<String>('integration-discovered-${item.id}'),
      decoration: BoxDecoration(
        color: tokens.surfaceElevated,
        borderRadius: BorderRadius.circular(tokens.radiusMd),
        border: Border.all(color: tokens.fillBorderStrong),
      ),
      child: Padding(
        padding: const EdgeInsets.all(12),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: <Widget>[
            Row(
              children: <Widget>[
                Expanded(
                  child: Text(
                    '${item.domain} · ${item.connectorKind}',
                    style: Theme.of(context).textTheme.titleSmall,
                  ),
                ),
                Wrap(
                  spacing: 6,
                  children: <Widget>[
                    HugoStatusPill(
                      kind: _isOriginVerified
                          ? HugoStatusKind.ok
                          : HugoStatusKind.warn,
                      label: _isOriginVerified ? 'Origin Verified' : 'Untrusted',
                    ),
                    HugoStatusPill(
                      kind: item.status ==
                              DiscoveredIntegrationStatusEnum.approved
                          ? HugoStatusKind.ok
                          : item.status ==
                                  DiscoveredIntegrationStatusEnum.denied
                              ? HugoStatusKind.error
                              : HugoStatusKind.info,
                      label: item.status.value,
                    ),
                  ],
                ),
              ],
            ),
            if (item.endpointUrl != null) ...<Widget>[
              const SizedBox(height: 4),
              Text(
                '${item.endpointUrl} · source: ${item.discoverySource ?? "multi-protocol"}',
                style: TextStyle(
                  fontSize: tokens.typeCaptionSize,
                  color: tokens.inkSecondary,
                ),
              ),
            ],
            if (canDecide) ...<Widget>[
              const SizedBox(height: 10),
              Wrap(
                spacing: 8,
                runSpacing: 8,
                children: <Widget>[
                  HugoButton(
                    key: ValueKey<String>(
                      'integration-consent-approve-${item.id}',
                    ),
                    label: 'Approve connector',
                    size: HugoButtonSize.sm,
                    onPressed: isMutating ? null : onApprove,
                  ),
                  HugoButton(
                    key: ValueKey<String>(
                      'integration-consent-force-browser-${item.domain}',
                    ),
                    label: 'Deny & Force Browser',
                    size: HugoButtonSize.sm,
                    variant: HugoButtonVariant.danger,
                    onPressed: isMutating ? null : onForceBrowser,
                  ),
                ],
              ),
            ],
          ],
        ),
      ),
    );
  }
}

class _InfoStrip extends StatelessWidget {
  const _InfoStrip({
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
