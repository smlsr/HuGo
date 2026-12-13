import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/router.dart';
import '../../app/screen_state.dart';
import 'controller.dart';

/// `S14` MCP servers screen (`/mcp`, ticket `FL-MCP-SERVERS` + CR-009).
///
/// Supports paste-anything server onboarding (`mcp-paste-add`), live server
/// testing (`mcp-test`), OAuth sign-in (`mcp-signin`), per-tool policy editing
/// (`mcp-tool-policy`), server toggle (`mcp-toggle`), CR-009 domain
/// force-browser routing (`mcp-deny-force-browser`), and navigation to the
/// Integrations Hub (`mcp-open-integrations-hub`).
class McpServersScreen extends ConsumerStatefulWidget {
  const McpServersScreen({
    super.key,
    this.animateSkeleton = false,
    this.onOpenIntegrationsHub,
  });

  final bool animateSkeleton;
  final VoidCallback? onOpenIntegrationsHub;

  @override
  ConsumerState<McpServersScreen> createState() => _McpServersScreenState();
}

class _McpServersScreenState extends ConsumerState<McpServersScreen> {
  final TextEditingController _pasteController = TextEditingController();
  final TextEditingController _draftNameController = TextEditingController();
  final TextEditingController _draftTransportController =
      TextEditingController(text: 'http');
  final TextEditingController _draftUrlController = TextEditingController();
  final TextEditingController _draftCommandController = TextEditingController();
  final TextEditingController _domainController = TextEditingController();
  final Map<String, TextEditingController> _envControllers =
      <String, TextEditingController>{};
  final Map<String, TextEditingController> _headerControllers =
      <String, TextEditingController>{};
  final List<TextEditingController> _retiredControllers =
      <TextEditingController>[];

  String? _syncedDraftSignature;
  String? _syncedDomainServerId;

  @override
  void initState() {
    super.initState();
    ref.listenManual<McpServersState>(
      mcpServersControllerProvider,
      (_, McpServersState next) => _syncFromState(next),
      fireImmediately: true,
    );
  }

  void _retire(TextEditingController controller) {
    _retiredControllers.add(controller);
  }

  void _retireAll(Map<String, TextEditingController> controllers) {
    if (controllers.isEmpty) return;
    for (final ctrl in controllers.values) {
      _retire(ctrl);
    }
    controllers.clear();
  }

  void _disposeRetiredAfterFrame() {
    if (_retiredControllers.isEmpty) return;
    final batch = List<TextEditingController>.of(_retiredControllers);
    _retiredControllers.clear();
    WidgetsBinding.instance.addPostFrameCallback((_) {
      for (final ctrl in batch) {
        ctrl.dispose();
      }
    });
  }

  @override
  void dispose() {
    _pasteController.dispose();
    _draftNameController.dispose();
    _draftTransportController.dispose();
    _draftUrlController.dispose();
    _draftCommandController.dispose();
    _domainController.dispose();
    for (final ctrl in _envControllers.values) {
      ctrl.dispose();
    }
    for (final ctrl in _headerControllers.values) {
      ctrl.dispose();
    }
    for (final ctrl in _retiredControllers) {
      ctrl.dispose();
    }
    _retiredControllers.clear();
    super.dispose();
  }

  void _syncFromState(McpServersState state) {
    _syncDraftFields(
      state.parsedDrafts.isNotEmpty ? state.parsedDrafts.first : null,
    );
    _syncDomainField(state.selectedServer);
  }

  void _syncDraftFields(McpParseDraft? draft) {
    if (draft == null) {
      if (_syncedDraftSignature != null ||
          _envControllers.isNotEmpty ||
          _headerControllers.isNotEmpty) {
        _syncedDraftSignature = null;
        _retireAll(_envControllers);
        _retireAll(_headerControllers);
      }
      return;
    }
    final envKeys = draft.envKeys ?? const <String>[];
    final headerKeys = draft.headerKeys ?? const <String>[];
    final sig =
        '${draft.name}|${draft.transport}|${draft.url}|${draft.command}|${envKeys.join(',')}|${headerKeys.join(',')}';
    if (_syncedDraftSignature == sig) return;
    _syncedDraftSignature = sig;
    _draftNameController.text = draft.name;
    _draftTransportController.text = draft.transport;
    _draftUrlController.text = draft.url ?? '';
    _draftCommandController.text = draft.command ?? '';

    _retireAll(_envControllers);
    for (final key in envKeys) {
      _envControllers[key] = TextEditingController();
    }
    _retireAll(_headerControllers);
    for (final key in headerKeys) {
      _headerControllers[key] = TextEditingController();
    }
  }

  void _syncDomainField(McpServer? server) {
    if (server == null) return;
    if (_syncedDomainServerId == server.id) return;
    _syncedDomainServerId = server.id;
    _domainController.text = deriveServerDomain(server);
  }

  @override
  Widget build(BuildContext context) {
    _disposeRetiredAfterFrame();
    final state = ref.watch(mcpServersControllerProvider);
    final controller = ref.read(mcpServersControllerProvider.notifier);
    final perms = ref
        .watch(shellPermissionsProvider)
        .maybeWhen(data: (p) => p, orElse: ShellPermissions.empty);
    final canWriteMcp = perms.can('mcp_server', 'write');
    final canAdminIntegrationPolicy = perms.can('integration_policy', 'admin');

    final effectiveStatus = state.status == HugoScreenStatus.empty &&
            (state.parsedDrafts.isNotEmpty ||
                state.errorMessage != null ||
                state.feedbackMessage != null ||
                state.busyAction == 'parse' ||
                state.busyAction == 'create')
        ? HugoScreenStatus.ready
        : state.status;

    return KeyedSubtree(
      key: const Key('mcp-page'),
      child: HugoScreenStateView(
        status: effectiveStatus,
        title: 'MCP servers',
        emptyMessage:
            'No MCP servers configured yet. Paste a server snippet or URL to add one.',
        errorMessage: state.errorMessage ?? 'Unable to load MCP servers.',
        animateSkeleton: widget.animateSkeleton,
        onRetry: controller.load,
        emptyAction: _buildEmptyActions(
          context,
          state,
          controller,
          canWriteMcp: canWriteMcp,
        ),
        readyChild: _buildBody(
          context,
          state,
          controller,
          canWriteMcp: canWriteMcp,
          canAdminIntegrationPolicy: canAdminIntegrationPolicy,
        ),
      ),
    );
  }

  Widget _buildEmptyActions(
    BuildContext context,
    McpServersState state,
    McpServersController controller, {
    required bool canWriteMcp,
  }) {
    return ConstrainedBox(
      constraints: const BoxConstraints(maxWidth: 460),
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: <Widget>[
          if (canWriteMcp) ...<Widget>[
            HugoTextField(
              key: const Key('mcp-paste-input'),
              controller: _pasteController,
              label: 'Paste MCP config, URL, or command',
              hintText: 'https://mcp.example.com/sse or {"mcpServers": ...}',
            ),
            const SizedBox(height: 10),
            HugoButton(
              key: const Key('mcp-paste-add'),
              label: 'Parse & add server',
              loading: state.busyAction == 'parse',
              onPressed: state.isBusy
                  ? null
                  : () => controller.parsePaste(_pasteController.text),
            ),
            const SizedBox(height: 8),
          ],
          HugoButton(
            key: const Key('mcp-open-integrations-hub'),
            label: 'Open Integrations Hub',
            variant: HugoButtonVariant.secondary,
            onPressed: () => _openIntegrationsHub(context),
          ),
        ],
      ),
    );
  }

  Widget _buildBody(
    BuildContext context,
    McpServersState state,
    McpServersController controller, {
    required bool canWriteMcp,
    required bool canAdminIntegrationPolicy,
  }) {
    final tokens = context.hugoTokens;
    final selected = state.selectedServer;

    return SingleChildScrollView(
      padding: const EdgeInsets.all(20),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: <Widget>[
          Wrap(
            spacing: 12,
            runSpacing: 8,
            crossAxisAlignment: WrapCrossAlignment.center,
            alignment: WrapAlignment.spaceBetween,
            children: <Widget>[
              Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: <Widget>[
                  Text(
                    'MCP servers',
                    style: Theme.of(context).textTheme.headlineSmall,
                  ),
                  const SizedBox(height: 4),
                  Text(
                    'Paste server configs, test tool discovery, sign in with OAuth, and control tool policies.',
                    style: TextStyle(
                      fontSize: tokens.typeBodySize,
                      color: tokens.inkSecondary,
                    ),
                  ),
                ],
              ),
              HugoButton(
                key: const Key('mcp-open-integrations-hub'),
                label: 'Open Integrations Hub',
                variant: HugoButtonVariant.secondary,
                onPressed: () => _openIntegrationsHub(context),
              ),
            ],
          ),
          if (state.feedbackMessage != null) ...<Widget>[
            const SizedBox(height: 12),
            HugoToast(
              key: const Key('mcp-feedback-toast'),
              kind: HugoStatusKind.ok,
              statusLabel: 'Updated',
              message: state.feedbackMessage!,
            ),
          ],
          if (state.errorMessage != null) ...<Widget>[
            const SizedBox(height: 12),
            HugoToast(
              key: const Key('mcp-error-toast'),
              kind: HugoStatusKind.error,
              statusLabel: 'Error',
              message: state.errorMessage!,
            ),
          ],
          if (canWriteMcp) ...<Widget>[
            const SizedBox(height: 16),
            _buildPasteAddPanel(context, state, controller),
          ],
          const SizedBox(height: 16),
          LayoutBuilder(
            builder: (BuildContext context, BoxConstraints constraints) {
              final wide = constraints.maxWidth >= 860;
              final listPane = _buildServerList(context, state, controller);
              final detailPane = selected == null
                  ? const SizedBox.shrink()
                  : _buildServerDetail(
                      context,
                      state,
                      controller,
                      selected,
                      canWriteMcp: canWriteMcp,
                      canAdminIntegrationPolicy: canAdminIntegrationPolicy,
                    );
              if (wide) {
                return Row(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: <Widget>[
                    SizedBox(width: 300, child: listPane),
                    const SizedBox(width: 16),
                    Expanded(child: detailPane),
                  ],
                );
              }
              return Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: <Widget>[
                  listPane,
                  const SizedBox(height: 16),
                  detailPane,
                ],
              );
            },
          ),
        ],
      ),
    );
  }

  Widget _panelCard(
    BuildContext context, {
    Key? key,
    required Widget child,
  }) {
    final tokens = context.hugoTokens;
    return DecoratedBox(
      key: key,
      decoration: BoxDecoration(
        color: tokens.surfaceCard,
        borderRadius: BorderRadius.circular(tokens.radiusLg),
        border: Border.all(color: tokens.fillBorder),
      ),
      child: Padding(
        padding: const EdgeInsets.all(14),
        child: child,
      ),
    );
  }

  Widget _buildPasteAddPanel(
    BuildContext context,
    McpServersState state,
    McpServersController controller,
  ) {
    final tokens = context.hugoTokens;
    final draft =
        state.parsedDrafts.isNotEmpty ? state.parsedDrafts.first : null;

    return _panelCard(
      context,
      key: const Key('mcp-paste-panel'),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: <Widget>[
          Text(
            'Paste-anything MCP onboarding',
            style: Theme.of(context).textTheme.titleMedium,
          ),
          const SizedBox(height: 8),
          Row(
            crossAxisAlignment: CrossAxisAlignment.end,
            children: <Widget>[
              Expanded(
                child: HugoTextField(
                  key: const Key('mcp-paste-input'),
                  controller: _pasteController,
                  label: 'Paste URL, claude mcp add, CLI command, or JSON',
                  hintText: 'https://mcp.linear.app/sse',
                ),
              ),
              const SizedBox(width: 10),
              HugoButton(
                key: const Key('mcp-paste-add'),
                label: 'Paste & add',
                loading: state.busyAction == 'parse',
                onPressed: state.isBusy
                    ? null
                    : () => controller.parsePaste(_pasteController.text),
              ),
            ],
          ),
          if (draft != null) ...<Widget>[
            const SizedBox(height: 12),
            DecoratedBox(
              key: const Key('mcp-parsed-draft-form'),
              decoration: BoxDecoration(
                color: tokens.fillSubtle,
                borderRadius: BorderRadius.circular(tokens.radiusMd),
                border: Border.all(color: tokens.fillBorder),
              ),
              child: Padding(
                padding: const EdgeInsets.all(12),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: <Widget>[
                    Wrap(
                      spacing: 8,
                      runSpacing: 6,
                      crossAxisAlignment: WrapCrossAlignment.center,
                      children: <Widget>[
                        Text(
                          'Parsed draft (${state.parsedKind ?? 'mcp'})',
                          style: Theme.of(context).textTheme.titleSmall,
                        ),
                        if (draft.missingFields != null &&
                            draft.missingFields!.isNotEmpty)
                          HugoStatusPill(
                            kind: HugoStatusKind.warn,
                            label:
                                'Missing: ${draft.missingFields!.join(', ')}',
                          ),
                      ],
                    ),
                    if (draft.warnings != null &&
                        draft.warnings!.isNotEmpty) ...<Widget>[
                      const SizedBox(height: 6),
                      Text(
                        draft.warnings!.join(' · '),
                        style: TextStyle(
                          fontSize: tokens.typeCaptionSize,
                          color: tokens.statusWarn,
                        ),
                      ),
                    ],
                    const SizedBox(height: 10),
                    HugoTextField(
                      key: const Key('mcp-draft-name'),
                      controller: _draftNameController,
                      label: 'Server name',
                    ),
                    const SizedBox(height: 8),
                    HugoTextField(
                      key: const Key('mcp-draft-transport'),
                      controller: _draftTransportController,
                      label: 'Transport (http, sse, stdio)',
                    ),
                    const SizedBox(height: 8),
                    HugoTextField(
                      key: const Key('mcp-draft-url'),
                      controller: _draftUrlController,
                      label: 'URL (for http/sse)',
                    ),
                    const SizedBox(height: 8),
                    HugoTextField(
                      key: const Key('mcp-draft-command'),
                      controller: _draftCommandController,
                      label: 'Command (for stdio)',
                    ),
                    for (final envKey in draft.envKeys ?? const <String>[]) ...<Widget>[
                      const SizedBox(height: 8),
                      HugoTextField(
                        key: Key('mcp-draft-env-$envKey'),
                        controller: _envControllers.putIfAbsent(
                          envKey,
                          TextEditingController.new,
                        ),
                        label: 'Environment secret ref: $envKey',
                        hintText: 'vault:$envKey or secret:$envKey',
                      ),
                    ],
                    for (final headerKey in draft.headerKeys ?? const <String>[]) ...<Widget>[
                      const SizedBox(height: 8),
                      HugoTextField(
                        key: Key('mcp-draft-header-$headerKey'),
                        controller: _headerControllers.putIfAbsent(
                          headerKey,
                          TextEditingController.new,
                        ),
                        label: 'HTTP header secret ref: $headerKey',
                        hintText: 'Bearer vault:$headerKey',
                      ),
                    ],
                    const SizedBox(height: 10),
                    Wrap(
                      spacing: 8,
                      children: <Widget>[
                        HugoButton(
                          key: const Key('mcp-draft-create'),
                          label: state.parsedDrafts.length > 1
                              ? 'Add server (${state.parsedDrafts.length} pending)'
                              : 'Add server',
                          loading: state.busyAction == 'create',
                          onPressed: state.isBusy
                              ? null
                              : () {
                                  final env = <String, String>{};
                                  for (final k in draft.envKeys ?? const <String>[]) {
                                    final v = _envControllers[k]?.text.trim() ?? '';
                                    if (v.isNotEmpty) env[k] = v;
                                  }
                                  final headers = <String, String>{};
                                  for (final k in draft.headerKeys ?? const <String>[]) {
                                    final v = _headerControllers[k]?.text.trim() ?? '';
                                    if (v.isNotEmpty) headers[k] = v;
                                  }
                                  controller.createFromDraft(
                                    name: _draftNameController.text,
                                    transport: _draftTransportController.text,
                                    url: _draftUrlController.text,
                                    command: _draftCommandController.text,
                                    args: draft.args ?? const <String>[],
                                    runsOn: draft.runsOn,
                                    scope: draft.scope ?? 'account',
                                    env: env.isEmpty ? null : env,
                                    headers: headers.isEmpty ? null : headers,
                                    draftIndex: 0,
                                  );
                                },
                        ),
                        HugoButton(
                          label: 'Cancel',
                          variant: HugoButtonVariant.ghost,
                          onPressed: controller.clearParsedDrafts,
                        ),
                      ],
                    ),
                  ],
                ),
              ),
            ),
          ],
        ],
      ),
    );
  }

  Widget _buildServerList(
    BuildContext context,
    McpServersState state,
    McpServersController controller,
  ) {
    return _panelCard(
      context,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: <Widget>[
          Text(
            'Servers (${state.servers.length})',
            style: Theme.of(context).textTheme.titleMedium,
          ),
          const SizedBox(height: 8),
          for (final server in state.servers) ...<Widget>[
            HugoListRow(
              key: Key('mcp-server-row-${server.id ?? server.name}'),
              title: server.name ?? server.id ?? 'mcp',
              subtitle:
                  '${server.transport ?? 'http'} · ${(server.enabled ?? true) ? 'Enabled' : 'Disabled'}',
              selected: server.id == state.selectedServerId,
              trailing: _healthPill(server.health),
              onTap: server.id == null
                  ? null
                  : () => controller.selectServer(server.id!),
            ),
            const SizedBox(height: 6),
          ],
        ],
      ),
    );
  }

  Widget _buildServerDetail(
    BuildContext context,
    McpServersState state,
    McpServersController controller,
    McpServer server, {
    required bool canWriteMcp,
    required bool canAdminIntegrationPolicy,
  }) {
    final tokens = context.hugoTokens;
    final enabled = server.enabled ?? true;
    final testResult = state.lastTestResult;
    final oauthStart = state.lastOAuthStart;

    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: <Widget>[
        _panelCard(
          context,
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: <Widget>[
              Wrap(
                spacing: 8,
                runSpacing: 6,
                crossAxisAlignment: WrapCrossAlignment.center,
                children: <Widget>[
                  Text(
                    server.name ?? server.id ?? 'Server',
                    style: Theme.of(context).textTheme.titleLarge,
                  ),
                  _healthPill(server.health),
                  HugoStatusPill(
                    kind: enabled ? HugoStatusKind.ok : HugoStatusKind.idle,
                    label: enabled ? 'Enabled' : 'Disabled',
                  ),
                  if (server.oauthConnected == true)
                    HugoStatusPill(
                      kind: HugoStatusKind.ok,
                      label: 'OAuth connected',
                    ),
                ],
              ),
              const SizedBox(height: 6),
              Text(
                'Transport: ${server.transport ?? 'http'} · Scope: ${server.scope ?? 'account'} · Endpoint: ${server.url ?? server.command ?? 'n/a'}',
                style: TextStyle(
                  fontSize: tokens.typeCaptionSize,
                  color: tokens.inkSecondary,
                ),
              ),
              const SizedBox(height: 12),
              Wrap(
                spacing: 8,
                runSpacing: 8,
                children: <Widget>[
                  if (canWriteMcp) ...<Widget>[
                    HugoButton(
                      key: const Key('mcp-test'),
                      label: 'Test connection',
                      variant: HugoButtonVariant.secondary,
                      loading: state.busyAction == 'test',
                      onPressed:
                          state.isBusy ? null : controller.testSelectedServer,
                    ),
                    HugoButton(
                      key: const Key('mcp-signin'),
                      label: 'Sign in with OAuth',
                      variant: HugoButtonVariant.secondary,
                      loading: state.busyAction == 'oauth',
                      onPressed:
                          state.isBusy ? null : controller.startSelectedOAuth,
                    ),
                    HugoButton(
                      key: const Key('mcp-toggle'),
                      label: enabled ? 'Disable server' : 'Enable server',
                      variant: HugoButtonVariant.ghost,
                      loading: state.busyAction == 'toggle',
                      onPressed: state.isBusy
                          ? null
                          : controller.toggleSelectedServer,
                    ),
                  ],
                ],
              ),
              if (testResult != null) ...<Widget>[
                const SizedBox(height: 12),
                DecoratedBox(
                  key: const Key('mcp-test-result'),
                  decoration: BoxDecoration(
                    color: testResult.ok
                        ? tokens.statusOkSurface
                        : tokens.statusErrorSurface,
                    borderRadius: BorderRadius.circular(tokens.radiusMd),
                    border: Border.all(
                      color: testResult.ok
                          ? tokens.statusOk
                          : tokens.statusError,
                    ),
                  ),
                  child: Padding(
                    padding: const EdgeInsets.all(10),
                    child: Text(
                      testResult.ok
                          ? 'Connected: ${testResult.toolCount ?? testResult.tools?.length ?? 0} tools'
                          : 'Test failed (${testResult.health}): ${testResult.detail ?? testResult.policyReason ?? 'unreachable'}',
                      style: TextStyle(
                        fontSize: tokens.typeBodySize,
                        color: testResult.ok
                            ? tokens.statusOk
                            : tokens.statusError,
                      ),
                    ),
                  ),
                ),
              ],
              if (oauthStart != null) ...<Widget>[
                const SizedBox(height: 12),
                DecoratedBox(
                  key: const Key('mcp-oauth-banner'),
                  decoration: BoxDecoration(
                    color: tokens.statusInfoSurface,
                    borderRadius: BorderRadius.circular(tokens.radiusMd),
                    border: Border.all(color: tokens.statusInfo),
                  ),
                  child: Padding(
                    padding: const EdgeInsets.all(10),
                    child: SelectableText(
                      'Authorization URL (${oauthStart.callbackMode.value}): ${oauthStart.authorizationUrl}',
                      style: TextStyle(
                        fontSize: tokens.typeCaptionSize,
                        color: tokens.statusInfo,
                      ),
                    ),
                  ),
                ),
              ],
            ],
          ),
        ),
        const SizedBox(height: 14),
        _panelCard(
          context,
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: <Widget>[
              Text(
                'Discovered tools (${state.tools.length})',
                style: Theme.of(context).textTheme.titleMedium,
              ),
              const SizedBox(height: 8),
              if (state.tools.isEmpty)
                Text(
                  'No tools discovered yet. Run Test connection to inspect tools.',
                  style: TextStyle(
                    fontSize: tokens.typeCaptionSize,
                    color: tokens.inkMuted,
                  ),
                )
              else
                for (var i = 0; i < state.tools.length; i++) ...<Widget>[
                  _buildToolRow(
                    context,
                    state,
                    controller,
                    state.tools[i],
                    isPrimaryPolicyTarget: i == 0,
                    canWriteMcp: canWriteMcp,
                  ),
                  const SizedBox(height: 6),
                ],
            ],
          ),
        ),
        if (deriveServerDomain(server).isNotEmpty) ...<Widget>[
          const SizedBox(height: 14),
          _panelCard(
            context,
            key: const Key('mcp-domain-routing-card'),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: <Widget>[
                Text(
                  'Integration routing & browser fallback (CR-009)',
                  style: Theme.of(context).textTheme.titleMedium,
                ),
                const SizedBox(height: 4),
                Text(
                  'Deny MCP for a domain to force future tasks to run through the browser instead.',
                  style: TextStyle(
                    fontSize: tokens.typeCaptionSize,
                    color: tokens.inkSecondary,
                  ),
                ),
                const SizedBox(height: 10),
                Row(
                  crossAxisAlignment: CrossAxisAlignment.end,
                  children: <Widget>[
                    Expanded(
                      child: HugoTextField(
                        key: const Key('mcp-domain-input'),
                        controller: _domainController,
                        label: 'Target domain',
                        hintText: 'salesforce.com',
                        enabled: canAdminIntegrationPolicy,
                      ),
                    ),
                    const SizedBox(width: 10),
                    if (canAdminIntegrationPolicy)
                      HugoButton(
                        key: const Key('mcp-deny-force-browser'),
                        label: 'Deny & use browser instead',
                        variant: HugoButtonVariant.danger,
                        loading: state.busyAction == 'force-browser',
                        onPressed: state.isBusy
                            ? null
                            : () => controller.denyAndForceBrowser(
                                  domain: _domainController.text,
                                  connectorName: server.name,
                                ),
                      ),
                  ],
                ),
                if (state.domainPolicies.isNotEmpty) ...<Widget>[
                  const SizedBox(height: 10),
                  for (final policy in state.domainPolicies) ...<Widget>[
                    HugoListRow(
                      key: Key('domain-policy-${policy.domain}'),
                      title: policy.domain,
                      subtitle: policy.reason ?? 'Domain routing policy',
                      trailing: HugoStatusPill(
                        kind: policy.routingMode ==
                                IntegrationDomainPolicyRoutingModeEnum
                                    .forceBrowser
                            ? HugoStatusKind.warn
                            : HugoStatusKind.info,
                        label: _routingModeLabel(policy.routingMode),
                      ),
                    ),
                    const SizedBox(height: 6),
                  ],
                ],
              ],
            ),
          ),
        ],
      ],
    );
  }

  Widget _buildToolRow(
    BuildContext context,
    McpServersState state,
    McpServersController controller,
    McpTool tool, {
    required bool isPrimaryPolicyTarget,
    required bool canWriteMcp,
  }) {
    final nextPolicy = _cyclePolicy(tool.policy);
    return HugoListRow(
      key: Key('mcp-tool-${tool.name}'),
      title: tool.name,
      subtitle: tool.description ?? 'MCP tool',
      trailing: Wrap(
        spacing: 8,
        crossAxisAlignment: WrapCrossAlignment.center,
        children: <Widget>[
          HugoStatusPill(
            kind: _policyKind(tool.policy),
            label: _policyLabel(tool.policy),
          ),
          if (canWriteMcp)
            HugoButton(
              key: isPrimaryPolicyTarget
                  ? const Key('mcp-tool-policy')
                  : Key('mcp-tool-policy-${tool.name}'),
              label: 'Set ${nextPolicy.value}',
              size: HugoButtonSize.sm,
              variant: HugoButtonVariant.secondary,
              loading: state.busyAction == 'policy:${tool.name}',
              onPressed: state.isBusy
                  ? null
                  : () => controller.setToolPolicy(tool.name, nextPolicy),
            ),
        ],
      ),
    );
  }

  void _openIntegrationsHub(BuildContext context) {
    if (widget.onOpenIntegrationsHub != null) {
      widget.onOpenIntegrationsHub!();
      return;
    }
    GoRouter.maybeOf(context)?.go(HugoRoutes.integrations);
  }

  McpToolPolicyEnum _cyclePolicy(McpToolPolicyEnum current) {
    switch (current) {
      case McpToolPolicyEnum.allow:
        return McpToolPolicyEnum.ask;
      case McpToolPolicyEnum.ask:
        return McpToolPolicyEnum.block;
      case McpToolPolicyEnum.block:
        return McpToolPolicyEnum.allow;
    }
  }

  HugoStatusKind _policyKind(McpToolPolicyEnum policy) {
    switch (policy) {
      case McpToolPolicyEnum.allow:
        return HugoStatusKind.ok;
      case McpToolPolicyEnum.ask:
        return HugoStatusKind.warn;
      case McpToolPolicyEnum.block:
        return HugoStatusKind.error;
    }
  }

  String _policyLabel(McpToolPolicyEnum policy) {
    switch (policy) {
      case McpToolPolicyEnum.allow:
        return 'Allow';
      case McpToolPolicyEnum.ask:
        return 'Ask';
      case McpToolPolicyEnum.block:
        return 'Block';
    }
  }

  String _routingModeLabel(IntegrationDomainPolicyRoutingModeEnum mode) {
    switch (mode) {
      case IntegrationDomainPolicyRoutingModeEnum.digitalPreferred:
        return 'Digital preferred';
      case IntegrationDomainPolicyRoutingModeEnum.askOnDiscover:
        return 'Ask on discover';
      case IntegrationDomainPolicyRoutingModeEnum.forceBrowser:
        return 'Force browser';
      case IntegrationDomainPolicyRoutingModeEnum.digitalOnly:
        return 'Digital only';
    }
  }

  HugoStatusPill _healthPill(String? health) {
    final normalized = (health ?? 'unknown').toLowerCase();
    if (normalized == 'ok' ||
        normalized == 'healthy' ||
        normalized == 'connected') {
      return HugoStatusPill(kind: HugoStatusKind.ok, label: 'Healthy');
    }
    if (normalized == 'degraded' || normalized == 'warn') {
      return HugoStatusPill(kind: HugoStatusKind.warn, label: 'Degraded');
    }
    if (normalized == 'error' ||
        normalized == 'failed' ||
        normalized == 'down') {
      return HugoStatusPill(kind: HugoStatusKind.error, label: 'Failed');
    }
    return HugoStatusPill(kind: HugoStatusKind.idle, label: 'Unknown');
  }
}
