import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import 'controller.dart';

/// `S34 Browser Backends & Routing` (`/browser-backends`,
/// `/portal/browser-backends`, `?bot=:botId`).
///
/// Implements multi-backend Browser MCP configuration, metadata-only BYOK
/// credential handling (input obscured and cleared on save; never displays
/// plaintext secrets), local `hugod` Chrome DevTools MCP opt-in + tab consent
/// revocation, org/bot hierarchical routing rules with VPN non-downgrade
/// validation, and interactive URL routing preview (`CR-007`, `D-047`, `D-048`).
class BrowserBackendsScreen extends ConsumerStatefulWidget {
  const BrowserBackendsScreen({
    super.key,
    this.initialBotId,
    this.portalMode = false,
  });

  final String? initialBotId;
  final bool portalMode;

  @override
  ConsumerState<BrowserBackendsScreen> createState() =>
      _BrowserBackendsScreenState();
}

class _BrowserBackendsScreenState extends ConsumerState<BrowserBackendsScreen> {
  final TextEditingController _backendNameController = TextEditingController();
  final TextEditingController _endpointUrlController = TextEditingController();
  final TextEditingController _secretController = TextEditingController();
  final TextEditingController _ruleDomainController = TextEditingController();
  final TextEditingController _previewUrlController = TextEditingController(
    text: 'https://intranet.corp.acme.test/portal',
  );

  bool _showAddForm = false;
  BrowserBackendKind _newKind = BrowserBackendKind.playwrightMcp;
  BrowserRunsOn _newRunsOn = BrowserRunsOn.host;
  final BrowserCredentialSource _newCredSource = BrowserCredentialSource.byok;
  BrowserRoutingMode _newRuleMode = BrowserRoutingMode.localOnly;
  BrowserOfflineFallback _newRuleOffline =
      BrowserOfflineFallback.queueAndNotify;
  bool _previewHostOnline = true;

  static const List<BrowserBackendKind> _supportedKinds = <BrowserBackendKind>[
    BrowserBackendKind.playwrightMcp,
    BrowserBackendKind.playwrightPersistentMcp,
    BrowserBackendKind.chromeDevtoolsMcp,
    BrowserBackendKind.browserbaseMcp,
    BrowserBackendKind.kernelMcp,
    BrowserBackendKind.customMcpBrowser,
  ];

  @override
  void initState() {
    super.initState();
    if (widget.initialBotId != null && widget.initialBotId!.isNotEmpty) {
      Future<void>.microtask(() {
        ref
            .read(browserBackendsControllerProvider.notifier)
            .setRoutingScope(widget.initialBotId);
      });
    }
  }

  @override
  void dispose() {
    _backendNameController.dispose();
    _endpointUrlController.dispose();
    _secretController.dispose();
    _ruleDomainController.dispose();
    _previewUrlController.dispose();
    super.dispose();
  }

  Future<void> _saveNewBackend() async {
    final name = _backendNameController.text.trim();
    if (name.isEmpty) return;
    final secretValue = _secretController.text;
    final ok = await ref
        .read(browserBackendsControllerProvider.notifier)
        .createBackend(
          name: name,
          kind: _newKind,
          runsOn: _newRunsOn,
          endpointUrl: _endpointUrlController.text,
          credentialSource: secretValue.isNotEmpty
              ? BrowserCredentialSource.byok
              : _newCredSource,
          secret: secretValue.isNotEmpty ? secretValue : null,
        );
    // Immediately clear secret text after save attempt so plaintext never
    // lingers in widget state.
    _secretController.clear();
    if (ok && mounted) {
      _backendNameController.clear();
      _endpointUrlController.clear();
      setState(() => _showAddForm = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final state = ref.watch(browserBackendsControllerProvider);
    final controller = ref.read(browserBackendsControllerProvider.notifier);
    final perms = ref.watch(shellPermissionsProvider).maybeWhen(
          data: (ShellPermissions p) => p,
          orElse: ShellPermissions.empty,
        );
    final canBackendWrite = perms.can('browser_backend', 'write');
    final canBackendAdmin = perms.can('browser_backend', 'admin');
    final canRoutingWrite = perms.can('browser_routing', 'write') ||
        perms.can('browser_routing', 'admin');

    final tokens = context.hugoTokens;
    final selected = state.selectedBackend;

    return HugoScreenStateView(
      status: state.status,
      title: 'Browser Backends & Routing',
      emptyMessage: 'No browser backends registered for this account yet.',
      errorMessage:
          state.errorMessage ?? 'Unable to load browser backends & routing.',
      offlineMessage:
          'Offline — showing cached browser backend status and routing rules.',
      onRetry: controller.load,
      animateSkeleton: false,
      emptyAction: canBackendWrite
          ? HugoButton(
              key: const ValueKey<String>('browser-backend-add'),
              label: 'Add backend',
              onPressed: () => setState(() => _showAddForm = true),
            )
          : null,
      readyChild: SingleChildScrollView(
        key: const ValueKey<String>('browser-backends-page'),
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
                        widget.portalMode
                            ? 'Browser Backends & Routing (Portal)'
                            : 'Browser Backends & Routing',
                        style: Theme.of(context).textTheme.headlineSmall,
                      ),
                      const SizedBox(height: 4),
                      Text(
                        'Manage Browser MCP adapters, metadata-only BYOK credentials, local Chrome DevTools opt-in, and domain routing rules.',
                        style: TextStyle(
                          fontSize: tokens.typeBodySize,
                          color: tokens.inkSecondary,
                        ),
                      ),
                    ],
                  ),
                ),
                if (canBackendWrite)
                  HugoButton(
                    key: const ValueKey<String>('browser-backend-add'),
                    label: _showAddForm ? 'Close form' : 'Add backend',
                    leadingIcon: Icons.add,
                    onPressed: () =>
                        setState(() => _showAddForm = !_showAddForm),
                  ),
              ],
            ),
            if (state.statusMessage != null) ...<Widget>[
              const SizedBox(height: 12),
              _StatusCallout(
                key: const ValueKey<String>('browser-status-banner'),
                kind: HugoStatusKind.ok,
                label: 'Updated',
                text: state.statusMessage!,
              ),
            ],
            if (state.conflictMessage != null) ...<Widget>[
              const SizedBox(height: 12),
              _StatusCallout(
                key: const ValueKey<String>('browser-conflict-banner'),
                kind: HugoStatusKind.warn,
                label: 'Conflict 409',
                text: state.conflictMessage!,
              ),
            ],
            if (_showAddForm && canBackendWrite) ...<Widget>[
              const SizedBox(height: 16),
              _AddBackendCard(
                nameController: _backendNameController,
                endpointController: _endpointUrlController,
                secretController: _secretController,
                selectedKind: _newKind,
                selectedRunsOn: _newRunsOn,
                supportedKinds: _supportedKinds,
                isMutating: state.isMutating,
                onSelectKind: (BrowserBackendKind k) =>
                    setState(() => _newKind = k),
                onSelectRunsOn: (BrowserRunsOn r) =>
                    setState(() => _newRunsOn = r),
                onSave: _saveNewBackend,
              ),
            ],
            const SizedBox(height: 16),
            Text(
              'Configured Backends (${state.backends.length})',
              style: Theme.of(context).textTheme.titleMedium,
            ),
            const SizedBox(height: 8),
            for (final backend in state.backends) ...<Widget>[
              HugoListRow(
                key: ValueKey<String>('browser-backend-row-${backend.id}'),
                title: '${backend.name} · ${backend.kind.value}',
                subtitle:
                    'Tier: ${backend.tier.value} · Runs on: ${backend.runsOn.value} · '
                    '${backend.hasSecret ? "Secret stored (metadata only)" : "No secret"}',
                selected: selected?.id == backend.id,
                trailing: Wrap(
                  spacing: 6,
                  children: <Widget>[
                    HugoStatusPill(
                      kind: backend.enabled
                          ? HugoStatusKind.ok
                          : HugoStatusKind.idle,
                      label: backend.enabled ? 'Enabled' : 'Disabled',
                    ),
                    HugoStatusPill(
                      kind: _healthKind(backend.health),
                      label: _healthLabel(backend.health),
                    ),
                  ],
                ),
                onTap: () => controller.selectBackend(backend.id),
              ),
              const SizedBox(height: 8),
            ],
            if (selected != null) ...<Widget>[
              const SizedBox(height: 6),
              Wrap(
                spacing: 8,
                runSpacing: 8,
                children: <Widget>[
                  if (canBackendAdmin)
                    HugoButton(
                      key: const ValueKey<String>('browser-backend-toggle'),
                      label: selected.enabled
                          ? 'Disable ${selected.name}'
                          : 'Enable ${selected.name}',
                      variant: HugoButtonVariant.secondary,
                      onPressed: state.isMutating
                          ? null
                          : () => controller.toggleBackendEnabled(selected),
                    ),
                  HugoButton(
                    key: const ValueKey<String>('browser-backend-test'),
                    label: 'Test health',
                    variant: HugoButtonVariant.secondary,
                    onPressed: state.isMutating
                        ? null
                        : () => controller.testBackend(selected),
                  ),
                ],
              ),
              if (state.lastTestResult != null) ...<Widget>[
                const SizedBox(height: 10),
                _StatusCallout(
                  key: const ValueKey<String>('browser-test-result'),
                  kind: state.lastTestResult!.ok
                      ? HugoStatusKind.ok
                      : HugoStatusKind.error,
                  label: _healthLabel(state.lastTestResult!.health),
                  text:
                      '${state.lastTestResult!.kind.value} · ${state.lastTestResult!.latencyMs ?? 0} ms · '
                      '${state.lastTestResult!.message ?? (state.lastTestResult!.ok ? "Healthy probe" : "Probe failed")}',
                ),
              ],
            ],
            const SizedBox(height: 20),
            _DevtoolsLocalCard(
              optIn: state.devtoolsOptIn,
              activeTabCount: state.activeDevtoolsTabConsents,
              canAdmin: canBackendAdmin,
              onToggleOptIn: controller.toggleDevtoolsOptIn,
              onRevokeTabs: controller.revokeDevtoolsTabs,
            ),
            const SizedBox(height: 20),
            _RoutingPolicyCard(
              state: state,
              canWrite: canRoutingWrite,
              ruleDomainController: _ruleDomainController,
              newRuleMode: _newRuleMode,
              newRuleOffline: _newRuleOffline,
              previewUrlController: _previewUrlController,
              previewHostOnline: _previewHostOnline,
              onToggleScope: () {
                final nextScope =
                    state.routingScopeBotId == null ? 'bot_atlas' : null;
                controller.setRoutingScope(nextScope);
              },
              onCycleMode: () {
                const modes = BrowserRoutingMode.values;
                final next = modes[
                    (modes.indexOf(state.draftMode) + 1) % modes.length];
                controller.setDraftMode(next);
              },
              onSelectNewRuleMode: (BrowserRoutingMode m) =>
                  setState(() => _newRuleMode = m),
              onSelectNewRuleOffline: (BrowserOfflineFallback f) =>
                  setState(() => _newRuleOffline = f),
              onAddRule: () {
                final added = controller.addDraftRule(
                  domainPattern: _ruleDomainController.text,
                  mode: _newRuleMode,
                  offlineFallback: _newRuleOffline,
                );
                if (added) {
                  _ruleDomainController.clear();
                }
              },
              onSavePolicy: controller.saveRoutingPolicy,
              onTogglePreviewHostOnline: () =>
                  setState(() => _previewHostOnline = !_previewHostOnline),
              onRunPreview: () => controller.runRoutingPreview(
                url: _previewUrlController.text,
                hostOnline: _previewHostOnline,
              ),
            ),
          ],
        ),
      ),
    );
  }

  static HugoStatusKind _healthKind(BrowserBackendHealthState health) =>
      switch (health) {
        BrowserBackendHealthState.healthy => HugoStatusKind.ok,
        BrowserBackendHealthState.degraded => HugoStatusKind.warn,
        BrowserBackendHealthState.unhealthy => HugoStatusKind.error,
        BrowserBackendHealthState.disabled => HugoStatusKind.idle,
        BrowserBackendHealthState.unknown => HugoStatusKind.info,
      };

  static String _healthLabel(BrowserBackendHealthState health) =>
      switch (health) {
        BrowserBackendHealthState.healthy => 'Healthy',
        BrowserBackendHealthState.degraded => 'Degraded',
        BrowserBackendHealthState.unhealthy => 'Unhealthy',
        BrowserBackendHealthState.disabled => 'Disabled',
        BrowserBackendHealthState.unknown => 'Unknown',
      };
}

class _AddBackendCard extends StatelessWidget {
  const _AddBackendCard({
    required this.nameController,
    required this.endpointController,
    required this.secretController,
    required this.selectedKind,
    required this.selectedRunsOn,
    required this.supportedKinds,
    required this.isMutating,
    required this.onSelectKind,
    required this.onSelectRunsOn,
    required this.onSave,
  });

  final TextEditingController nameController;
  final TextEditingController endpointController;
  final TextEditingController secretController;
  final BrowserBackendKind selectedKind;
  final BrowserRunsOn selectedRunsOn;
  final List<BrowserBackendKind> supportedKinds;
  final bool isMutating;
  final ValueChanged<BrowserBackendKind> onSelectKind;
  final ValueChanged<BrowserRunsOn> onSelectRunsOn;
  final VoidCallback onSave;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    return DecoratedBox(
      key: const ValueKey<String>('browser-backend-form'),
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
            Text(
              'Configure Browser Backend',
              style: Theme.of(context).textTheme.titleMedium,
            ),
            const SizedBox(height: 10),
            HugoTextField(
              key: const ValueKey<String>('browser-backend-name-input'),
              controller: nameController,
              label: 'Backend name',
              hintText: 'e.g. Browserbase Stealth',
            ),
            const SizedBox(height: 10),
            Wrap(
              spacing: 6,
              runSpacing: 6,
              children: <Widget>[
                for (final kind in supportedKinds)
                  HugoChip(
                    key: ValueKey<String>('browser-kind-${kind.value}'),
                    label: kind.value,
                    selected: selectedKind == kind,
                    onTap: () => onSelectKind(kind),
                  ),
              ],
            ),
            const SizedBox(height: 10),
            Wrap(
              spacing: 6,
              runSpacing: 6,
              children: <Widget>[
                for (final runsOn in BrowserRunsOn.values)
                  HugoChip(
                    key: ValueKey<String>('browser-runson-${runsOn.value}'),
                    label: 'Runs on: ${runsOn.value}',
                    selected: selectedRunsOn == runsOn,
                    onTap: () => onSelectRunsOn(runsOn),
                  ),
              ],
            ),
            const SizedBox(height: 10),
            HugoTextField(
              key: const ValueKey<String>('browser-backend-endpoint-input'),
              controller: endpointController,
              label: 'Endpoint URL (optional)',
              hintText: 'https://mcp.browserbase.example/sse',
            ),
            const SizedBox(height: 10),
            HugoTextField(
              key: const ValueKey<String>('browser-backend-secret-input'),
              controller: secretController,
              label: 'BYOK API key (write-only, never shown after save)',
              hintText: 'Encrypted at rest; cleared immediately on save',
              obscureText: true,
            ),
            const SizedBox(height: 12),
            HugoButton(
              key: const ValueKey<String>('browser-backend-save'),
              label: 'Save backend',
              loading: isMutating,
              onPressed: isMutating ? null : onSave,
            ),
          ],
        ),
      ),
    );
  }
}

class _DevtoolsLocalCard extends StatelessWidget {
  const _DevtoolsLocalCard({
    required this.optIn,
    required this.activeTabCount,
    required this.canAdmin,
    required this.onToggleOptIn,
    required this.onRevokeTabs,
  });

  final bool optIn;
  final int activeTabCount;
  final bool canAdmin;
  final VoidCallback onToggleOptIn;
  final VoidCallback onRevokeTabs;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    return DecoratedBox(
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
            Row(
              children: <Widget>[
                Expanded(
                  child: Text(
                    'Local hugod Chrome DevTools MCP',
                    style: Theme.of(context).textTheme.titleMedium,
                  ),
                ),
                HugoStatusPill(
                  kind: optIn ? HugoStatusKind.warn : HugoStatusKind.idle,
                  label: optIn ? 'Opted in (Loopback)' : 'Opt-in off',
                ),
              ],
            ),
            const SizedBox(height: 6),
            Text(
              'Strict loopback-only (127.0.0.1) attachment with explicit domain allowlist and per-tab user consent. Active tab consents: $activeTabCount.',
              style: TextStyle(
                fontSize: tokens.typeCaptionSize,
                color: tokens.inkSecondary,
              ),
            ),
            const SizedBox(height: 12),
            if (canAdmin)
              Wrap(
                spacing: 8,
                runSpacing: 8,
                children: <Widget>[
                  HugoButton(
                    key: const ValueKey<String>('devtools-optin-toggle'),
                    label: optIn
                        ? 'Disable DevTools opt-in'
                        : 'Enable DevTools opt-in',
                    variant: HugoButtonVariant.secondary,
                    onPressed: onToggleOptIn,
                  ),
                  HugoButton(
                    key: const ValueKey<String>('devtools-revoke-tabs'),
                    label: 'Revoke all tab consents',
                    variant: HugoButtonVariant.danger,
                    onPressed: onRevokeTabs,
                  ),
                ],
              ),
          ],
        ),
      ),
    );
  }
}

class _RoutingPolicyCard extends StatelessWidget {
  const _RoutingPolicyCard({
    required this.state,
    required this.canWrite,
    required this.ruleDomainController,
    required this.newRuleMode,
    required this.newRuleOffline,
    required this.previewUrlController,
    required this.previewHostOnline,
    required this.onToggleScope,
    required this.onCycleMode,
    required this.onSelectNewRuleMode,
    required this.onSelectNewRuleOffline,
    required this.onAddRule,
    required this.onSavePolicy,
    required this.onTogglePreviewHostOnline,
    required this.onRunPreview,
  });

  final BrowserBackendsState state;
  final bool canWrite;
  final TextEditingController ruleDomainController;
  final BrowserRoutingMode newRuleMode;
  final BrowserOfflineFallback newRuleOffline;
  final TextEditingController previewUrlController;
  final bool previewHostOnline;
  final VoidCallback onToggleScope;
  final VoidCallback onCycleMode;
  final ValueChanged<BrowserRoutingMode> onSelectNewRuleMode;
  final ValueChanged<BrowserOfflineFallback> onSelectNewRuleOffline;
  final VoidCallback onAddRule;
  final VoidCallback onSavePolicy;
  final VoidCallback onTogglePreviewHostOnline;
  final VoidCallback onRunPreview;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    return DecoratedBox(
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
            Row(
              children: <Widget>[
                Expanded(
                  child: Text(
                    'Hierarchical Browser Routing Policy',
                    style: Theme.of(context).textTheme.titleMedium,
                  ),
                ),
                HugoStatusPill(
                  kind: HugoStatusKind.info,
                  label: state.routingScopeBotId == null
                      ? 'Org Default'
                      : 'Bot: ${state.routingScopeBotId}',
                ),
              ],
            ),
            const SizedBox(height: 12),
            Wrap(
              spacing: 8,
              runSpacing: 8,
              children: <Widget>[
                HugoButton(
                  key: const ValueKey<String>('routing-scope-pick'),
                  label: state.routingScopeBotId == null
                      ? 'Scope: Org Default'
                      : 'Scope: Bot (${state.routingScopeBotId})',
                  variant: HugoButtonVariant.secondary,
                  onPressed: onToggleScope,
                ),
                HugoButton(
                  key: const ValueKey<String>('routing-mode-pick'),
                  label: 'Mode: ${state.draftMode.value}',
                  variant: HugoButtonVariant.secondary,
                  onPressed: canWrite ? onCycleMode : null,
                ),
              ],
            ),
            const SizedBox(height: 12),
            Text(
              'Ordered Domain Rules (${state.draftRules.length})',
              style: Theme.of(context).textTheme.titleSmall,
            ),
            const SizedBox(height: 6),
            for (final rule in state.draftRules) ...<Widget>[
              HugoListRow(
                key: ValueKey<String>('routing-rule-${rule.id ?? rule.domainPattern}'),
                title: '#${rule.priority} ${rule.domainPattern}',
                subtitle:
                    'Mode: ${rule.mode.value} · Offline: ${rule.offlineFallback.value}',
                trailing: rule.locked == true ||
                        rule.mode == BrowserRoutingMode.localOnly
                    ? HugoStatusPill(
                        kind: HugoStatusKind.warn,
                        label: 'VPN Locked',
                      )
                    : HugoStatusPill(
                        kind: HugoStatusKind.info,
                        label: rule.mode.value,
                      ),
              ),
              const SizedBox(height: 6),
            ],
            if (canWrite) ...<Widget>[
              const SizedBox(height: 10),
              HugoTextField(
                key: const ValueKey<String>('routing-rule-domain-input'),
                controller: ruleDomainController,
                label: 'New domain pattern',
                hintText: '*.corp.acme.test',
                errorText: state.ruleValidationError,
              ),
              const SizedBox(height: 8),
              Wrap(
                spacing: 6,
                runSpacing: 6,
                children: <Widget>[
                  for (final m in BrowserRoutingMode.values)
                    HugoChip(
                      key: ValueKey<String>('new-rule-mode-${m.value}'),
                      label: m.value,
                      selected: newRuleMode == m,
                      onTap: () => onSelectNewRuleMode(m),
                    ),
                ],
              ),
              const SizedBox(height: 6),
              Wrap(
                spacing: 6,
                runSpacing: 6,
                children: <Widget>[
                  for (final f in BrowserOfflineFallback.values)
                    HugoChip(
                      key: ValueKey<String>('new-rule-offline-${f.value}'),
                      label: f.value,
                      selected: newRuleOffline == f,
                      onTap: () => onSelectNewRuleOffline(f),
                    ),
                ],
              ),
              const SizedBox(height: 10),
              Wrap(
                spacing: 8,
                runSpacing: 8,
                children: <Widget>[
                  HugoButton(
                    key: const ValueKey<String>('routing-rule-add'),
                    label: 'Add rule',
                    variant: HugoButtonVariant.secondary,
                    onPressed: onAddRule,
                  ),
                  HugoButton(
                    key: const ValueKey<String>('routing-rule-save'),
                    label: 'Save routing policy',
                    loading: state.isMutating,
                    onPressed: state.isMutating ? null : onSavePolicy,
                  ),
                ],
              ),
            ],
            const SizedBox(height: 16),
            Text(
              'Routing Preview Simulator',
              style: Theme.of(context).textTheme.titleSmall,
            ),
            const SizedBox(height: 8),
            HugoTextField(
              key: const ValueKey<String>('routing-preview-url-input'),
              controller: previewUrlController,
              label: 'Target URL',
            ),
            const SizedBox(height: 8),
            Wrap(
              spacing: 8,
              runSpacing: 8,
              children: <Widget>[
                HugoChip(
                  key: const ValueKey<String>('routing-preview-host-toggle'),
                  label: previewHostOnline ? 'Host: Online' : 'Host: Offline',
                  selected: previewHostOnline,
                  onTap: onTogglePreviewHostOnline,
                ),
                HugoButton(
                  key: const ValueKey<String>('routing-preview-run'),
                  label: 'Simulate route',
                  variant: HugoButtonVariant.primary,
                  onPressed: state.isMutating ? null : onRunPreview,
                ),
              ],
            ),
            if (state.previewResult != null) ...<Widget>[
              const SizedBox(height: 10),
              _StatusCallout(
                key: const ValueKey<String>('routing-preview-result'),
                kind: HugoStatusKind.info,
                label: state.previewResult!.tier.value,
                text:
                    'Backend: ${state.previewResult!.backendKind.value} · '
                    'Mode: ${state.previewResult!.mode.value} · '
                    'Runs on: ${state.previewResult!.runsOn.value} · '
                    'Offline: ${state.previewResult!.offlineAction?.value ?? "none"}'
                    '${state.previewResult!.locked == true ? " · VPN Non-Downgrade Locked" : ""}',
              ),
            ],
          ],
        ),
      ),
    );
  }
}

class _StatusCallout extends StatelessWidget {
  const _StatusCallout({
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
