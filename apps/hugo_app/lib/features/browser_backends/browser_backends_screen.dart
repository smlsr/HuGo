import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import '../../data/repos/bot_repository.dart';
import '../../data/repos/repo_result.dart';
import 'controller.dart';

/// `S34 Browser Backends & Routing` (`/browser-backends`,
/// `/portal/browser-backends`, `?bot=:botId`).
///
/// Implements multi-backend Browser MCP configuration, metadata-only BYOK
/// credential handling (input obscured and cleared on save; never displays
/// plaintext secrets), org-level Chrome DevTools MCP availability (with
/// device-local `hugod` opt-in/consent notice), org/bot hierarchical routing
/// rules with VPN non-downgrade validation, and interactive URL routing
/// preview (`CR-007`, `D-047`, `D-048`).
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
  final TextEditingController _secretRefController = TextEditingController();
  final TextEditingController _secretController = TextEditingController();
  final TextEditingController _ruleDomainController = TextEditingController();
  final TextEditingController _previewUrlController = TextEditingController(
    text: 'https://intranet.corp.acme.test/portal',
  );

  bool _showAddForm = false;
  BrowserBackendKind _newKind = BrowserBackendKind.playwrightMcp;
  BrowserRunsOn _newRunsOn = BrowserRunsOn.host;
  BrowserCredentialSource _newCredSource = BrowserCredentialSource.none;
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
        if (!mounted) return;
        ref
            .read(browserBackendsControllerProvider.notifier)
            .setRoutingScope(widget.initialBotId);
      });
    }
  }

  @override
  void didUpdateWidget(covariant BrowserBackendsScreen oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.initialBotId != widget.initialBotId) {
      Future<void>.microtask(() {
        if (!mounted) return;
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
    _secretRefController.dispose();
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
          secretRef: _secretRefController.text,
          secret: secretValue.isNotEmpty ? secretValue : null,
        );
    // Immediately clear secret text after save attempt so plaintext never
    // lingers in widget state.
    _secretController.clear();
    if (ok && mounted) {
      _backendNameController.clear();
      _endpointUrlController.clear();
      _secretRefController.clear();
      setState(() {
        _showAddForm = false;
        _newCredSource = BrowserCredentialSource.none;
      });
    }
  }

  List<String> _scopeCandidateBotIds(List<Bot> availableBots) {
    final ids = <String>[];
    if (widget.initialBotId != null && widget.initialBotId!.trim().isNotEmpty) {
      ids.add(widget.initialBotId!.trim());
    }
    for (final bot in availableBots) {
      final id = bot.id?.trim();
      if (id != null &&
          id.isNotEmpty &&
          bot.deletedAt == null &&
          !ids.contains(id)) {
        ids.add(id);
      }
    }
    return ids;
  }

  String _botLabel(List<Bot> availableBots, String botId) {
    for (final bot in availableBots) {
      if (bot.id == botId && bot.name != null && bot.name!.isNotEmpty) {
        return '${bot.name} ($botId)';
      }
    }
    return botId;
  }

  @override
  Widget build(BuildContext context) {
    final state = ref.watch(browserBackendsControllerProvider);
    final controller = ref.read(browserBackendsControllerProvider.notifier);
    final availableBots = ref.watch(botsSnapshotProvider).maybeWhen(
          data: (CachedSnapshot<List<Bot>> snap) => snap.data,
          orElse: () => const <Bot>[],
        );
    final perms = ref.watch(shellPermissionsProvider).maybeWhen(
          data: (ShellPermissions p) => p,
          orElse: ShellPermissions.empty,
        );
    final canBackendAdmin = perms.can('browser_backend', 'admin');
    final canBackendTest =
        perms.can('browser_backend', 'write') || canBackendAdmin;
    final canOrgRoutingAdmin = perms.can('browser_routing', 'admin');
    final canBotRoutingWrite =
        perms.can('browser_routing', 'write') || canOrgRoutingAdmin;
    final canEditCurrentRoutingScope = state.routingScopeBotId == null
        ? canOrgRoutingAdmin
        : canBotRoutingWrite;

    final tokens = context.hugoTokens;
    final selected = state.selectedBackend;
    final effectiveStatus =
        (state.status == HugoScreenStatus.empty && _showAddForm)
            ? HugoScreenStatus.ready
            : state.status;
    final candidateBotIds = _scopeCandidateBotIds(availableBots);

    return HugoScreenStateView(
      status: effectiveStatus,
      title: 'Browser Backends & Routing',
      emptyMessage: 'No browser backends registered for this account yet.',
      errorMessage:
          state.errorMessage ?? 'Unable to load browser backends & routing.',
      offlineMessage:
          'Offline — showing cached browser backend status and routing rules.',
      onRetry: controller.load,
      animateSkeleton: false,
      emptyAction: canBackendAdmin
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
                        'Manage Browser MCP adapters, metadata-only BYOK credentials, Chrome DevTools org availability, and domain routing rules.',
                        style: TextStyle(
                          fontSize: tokens.typeBodySize,
                          color: tokens.inkSecondary,
                        ),
                      ),
                    ],
                  ),
                ),
                if (canBackendAdmin)
                  HugoButton(
                    key: const ValueKey<String>('browser-backend-add'),
                    label: _showAddForm ? 'Close form' : 'Add backend',
                    leadingIcon: Icons.add,
                    onPressed: () =>
                        setState(() => _showAddForm = !_showAddForm),
                  ),
              ],
            ),
            if (state.errorMessage != null) ...<Widget>[
              const SizedBox(height: 12),
              _StatusCallout(
                key: const ValueKey<String>('browser-error-banner'),
                kind: HugoStatusKind.error,
                label: 'Error',
                text: state.errorMessage!,
              ),
            ],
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
            if (_showAddForm && canBackendAdmin) ...<Widget>[
              const SizedBox(height: 16),
              _AddBackendCard(
                nameController: _backendNameController,
                endpointController: _endpointUrlController,
                secretRefController: _secretRefController,
                secretController: _secretController,
                selectedKind: _newKind,
                selectedRunsOn: _newRunsOn,
                selectedCredSource: _newCredSource,
                supportedKinds: _supportedKinds,
                isMutating: state.isMutating,
                onSelectKind: (BrowserBackendKind k) =>
                    setState(() => _newKind = k),
                onSelectRunsOn: (BrowserRunsOn r) =>
                    setState(() => _newRunsOn = r),
                onSelectCredSource: (BrowserCredentialSource c) =>
                    setState(() => _newCredSource = c),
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
                  if (canBackendTest)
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
            _DevtoolsOrgCard(
              orgEnabled: state.devtoolsOrgEnabled,
              canAdmin: canBackendAdmin,
              isMutating: state.isMutating,
              onToggleOrgAvailability: controller.toggleDevtoolsOrgAvailability,
            ),
            const SizedBox(height: 20),
            _RoutingPolicyCard(
              state: state,
              canWrite: canEditCurrentRoutingScope,
              candidateBotIds: candidateBotIds,
              botLabelBuilder: (String id) => _botLabel(availableBots, id),
              ruleDomainController: _ruleDomainController,
              newRuleMode: _newRuleMode,
              newRuleOffline: _newRuleOffline,
              previewUrlController: _previewUrlController,
              previewHostOnline: _previewHostOnline,
              onCycleScope: () {
                if (candidateBotIds.isEmpty) {
                  if (state.routingScopeBotId != null) {
                    controller.setRoutingScope(null);
                  }
                  return;
                }
                final current = state.routingScopeBotId;
                if (current == null) {
                  controller.setRoutingScope(candidateBotIds.first);
                } else {
                  final idx = candidateBotIds.indexOf(current);
                  if (idx >= 0 && idx + 1 < candidateBotIds.length) {
                    controller.setRoutingScope(candidateBotIds[idx + 1]);
                  } else {
                    controller.setRoutingScope(null);
                  }
                }
              },
              onSelectScopeBot: (String? botId) =>
                  controller.setRoutingScope(botId),
              onCycleMode: () {
                const modes = BrowserRoutingMode.values;
                final next = modes[
                    (modes.indexOf(state.draftMode) + 1) % modes.length];
                controller.setDraftMode(next);
              },
              onSelectOfflineFallback: controller.setDraftOfflineFallback,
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
    required this.secretRefController,
    required this.secretController,
    required this.selectedKind,
    required this.selectedRunsOn,
    required this.selectedCredSource,
    required this.supportedKinds,
    required this.isMutating,
    required this.onSelectKind,
    required this.onSelectRunsOn,
    required this.onSelectCredSource,
    required this.onSave,
  });

  final TextEditingController nameController;
  final TextEditingController endpointController;
  final TextEditingController secretRefController;
  final TextEditingController secretController;
  final BrowserBackendKind selectedKind;
  final BrowserRunsOn selectedRunsOn;
  final BrowserCredentialSource selectedCredSource;
  final List<BrowserBackendKind> supportedKinds;
  final bool isMutating;
  final ValueChanged<BrowserBackendKind> onSelectKind;
  final ValueChanged<BrowserRunsOn> onSelectRunsOn;
  final ValueChanged<BrowserCredentialSource> onSelectCredSource;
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
            Wrap(
              spacing: 6,
              runSpacing: 6,
              children: <Widget>[
                for (final cred in BrowserCredentialSource.values)
                  HugoChip(
                    key: ValueKey<String>('browser-cred-source-${cred.value}'),
                    label: 'Credentials: ${cred.value}',
                    selected: selectedCredSource == cred,
                    onTap: () => onSelectCredSource(cred),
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
            if (selectedCredSource ==
                BrowserCredentialSource.vaultRef) ...<Widget>[
              const SizedBox(height: 10),
              HugoTextField(
                key: const ValueKey<String>('browser-backend-secret-ref-input'),
                controller: secretRefController,
                label: 'Secret reference (vault / env / keychain)',
                hintText: 'vault:acme/browserbase-api-key',
              ),
            ],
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

class _DevtoolsOrgCard extends StatelessWidget {
  const _DevtoolsOrgCard({
    required this.orgEnabled,
    required this.canAdmin,
    required this.isMutating,
    required this.onToggleOrgAvailability,
  });

  final bool orgEnabled;
  final bool canAdmin;
  final bool isMutating;
  final VoidCallback onToggleOrgAvailability;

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
                    'Chrome DevTools MCP (Org Availability & Local hugod)',
                    style: Theme.of(context).textTheme.titleMedium,
                  ),
                ),
                HugoStatusPill(
                  kind: orgEnabled ? HugoStatusKind.warn : HugoStatusKind.idle,
                  label: orgEnabled ? 'Org enabled' : 'Org disabled',
                ),
              ],
            ),
            const SizedBox(height: 6),
            Text(
              'Org toggle controls whether chrome-devtools-mcp is permitted. Device opt-in (BROWSER_CHROME_DEVTOOLS_ENABLED on loopback 127.0.0.1) and per-tab consent revocation are device-local on each host\'s hugod tray banner (D-047).',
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
                    label: orgEnabled
                        ? 'Disable DevTools org availability'
                        : 'Enable DevTools org availability',
                    variant: HugoButtonVariant.secondary,
                    onPressed: isMutating ? null : onToggleOrgAvailability,
                  ),
                  const HugoButton(
                    key: ValueKey<String>('devtools-revoke-tabs'),
                    label: 'Revoke tabs (host-local on hugod)',
                    variant: HugoButtonVariant.danger,
                    onPressed: null,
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
    required this.candidateBotIds,
    required this.botLabelBuilder,
    required this.ruleDomainController,
    required this.newRuleMode,
    required this.newRuleOffline,
    required this.previewUrlController,
    required this.previewHostOnline,
    required this.onCycleScope,
    required this.onSelectScopeBot,
    required this.onCycleMode,
    required this.onSelectOfflineFallback,
    required this.onSelectNewRuleMode,
    required this.onSelectNewRuleOffline,
    required this.onAddRule,
    required this.onSavePolicy,
    required this.onTogglePreviewHostOnline,
    required this.onRunPreview,
  });

  final BrowserBackendsState state;
  final bool canWrite;
  final List<String> candidateBotIds;
  final String Function(String botId) botLabelBuilder;
  final TextEditingController ruleDomainController;
  final BrowserRoutingMode newRuleMode;
  final BrowserOfflineFallback newRuleOffline;
  final TextEditingController previewUrlController;
  final bool previewHostOnline;
  final VoidCallback onCycleScope;
  final ValueChanged<String?> onSelectScopeBot;
  final VoidCallback onCycleMode;
  final ValueChanged<BrowserOfflineFallback> onSelectOfflineFallback;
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
                      : 'Bot: ${botLabelBuilder(state.routingScopeBotId!)}',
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
                      : 'Scope: Bot (${botLabelBuilder(state.routingScopeBotId!)})',
                  variant: HugoButtonVariant.secondary,
                  onPressed: (candidateBotIds.isEmpty &&
                          state.routingScopeBotId == null)
                      ? null
                      : onCycleScope,
                ),
                HugoButton(
                  key: const ValueKey<String>('routing-mode-pick'),
                  label: 'Mode: ${state.draftMode.value}',
                  variant: HugoButtonVariant.secondary,
                  onPressed: canWrite ? onCycleMode : null,
                ),
              ],
            ),
            if (candidateBotIds.isNotEmpty) ...<Widget>[
              const SizedBox(height: 8),
              Wrap(
                spacing: 6,
                runSpacing: 6,
                children: <Widget>[
                  HugoChip(
                    key: const ValueKey<String>('routing-scope-org'),
                    label: 'Org Default',
                    selected: state.routingScopeBotId == null,
                    onTap: () => onSelectScopeBot(null),
                  ),
                  for (final botId in candidateBotIds)
                    HugoChip(
                      key: ValueKey<String>('routing-scope-bot-$botId'),
                      label: botLabelBuilder(botId),
                      selected: state.routingScopeBotId == botId,
                      onTap: () => onSelectScopeBot(botId),
                    ),
                ],
              ),
            ],
            const SizedBox(height: 10),
            Text(
              'Policy Offline Fallback',
              style: Theme.of(context).textTheme.titleSmall,
            ),
            const SizedBox(height: 6),
            Wrap(
              spacing: 6,
              runSpacing: 6,
              children: <Widget>[
                for (final f in BrowserOfflineFallback.values)
                  HugoChip(
                    key: ValueKey<String>('routing-offline-fallback-${f.value}'),
                    label: f.value,
                    selected: state.draftOfflineFallback == f,
                    onTap: (!canWrite ||
                            (state.draftMode == BrowserRoutingMode.localOnly &&
                                f ==
                                    BrowserOfflineFallback
                                        .fallbackCloudStealth))
                        ? null
                        : () => onSelectOfflineFallback(f),
                  ),
              ],
            ),
            if (state.inheritedOrgRules.isNotEmpty) ...<Widget>[
              const SizedBox(height: 12),
              Text(
                'Inherited Org Rules (${state.inheritedOrgRules.length}, read-only)',
                style: Theme.of(context).textTheme.titleSmall,
              ),
              const SizedBox(height: 6),
              for (final rule in state.inheritedOrgRules) ...<Widget>[
                HugoListRow(
                  key: ValueKey<String>(
                    'routing-inherited-rule-${rule.id ?? rule.domainPattern}',
                  ),
                  title: '#${rule.priority} ${rule.domainPattern}',
                  subtitle:
                      'Inherited · Mode: ${rule.mode.value} · Offline: ${rule.offlineFallback.value}',
                  trailing: rule.locked == true
                      ? HugoStatusPill(
                          kind: HugoStatusKind.warn,
                          label: 'Org Locked',
                        )
                      : HugoStatusPill(
                          kind: HugoStatusKind.idle,
                          label: rule.mode.value,
                        ),
                ),
                const SizedBox(height: 6),
              ],
            ],
            const SizedBox(height: 12),
            Text(
              'Ordered Domain Rules (${state.draftRules.length})',
              style: Theme.of(context).textTheme.titleSmall,
            ),
            const SizedBox(height: 6),
            for (final rule in state.draftRules) ...<Widget>[
              HugoListRow(
                key: ValueKey<String>(
                  'routing-rule-${rule.id ?? rule.domainPattern}',
                ),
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
