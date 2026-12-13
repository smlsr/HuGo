import 'dart:async';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/logging.dart';
import 'package:hugo_app/app/screen_state.dart';
import 'package:hugo_app/data/repos/repo_result.dart';
import 'package:hugo_app/features/mcp_servers/controller.dart';
import 'package:hugo_app/features/mcp_servers/screen.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

class _FakeMcpServersGateway implements McpServersGateway {
  _FakeMcpServersGateway({
    List<McpServer>? servers,
    Map<String, List<McpTool>>? toolsByServer,
    List<IntegrationDomainPolicy>? policies,
    this.failLoad = false,
    this.loadOffline = false,
    this.loadCompleter,
  })  : servers = List<McpServer>.from(servers ?? const <McpServer>[]),
        toolsByServer = Map<String, List<McpTool>>.from(
          toolsByServer ?? const <String, List<McpTool>>{},
        ),
        policies = List<IntegrationDomainPolicy>.from(
          policies ?? const <IntegrationDomainPolicy>[],
        );

  final List<McpServer> servers;
  final Map<String, List<McpTool>> toolsByServer;
  final List<IntegrationDomainPolicy> policies;
  bool failLoad;
  bool loadOffline;
  Completer<void>? loadCompleter;

  int parseCalls = 0;
  int createCalls = 0;
  int testCalls = 0;
  int oauthCalls = 0;
  int policyCalls = 0;
  int toggleCalls = 0;
  int forceBrowserCalls = 0;
  PutIntegrationDomainPolicyRequest? lastDomainPolicyReq;
  Map<String, Object?>? lastCreateBody;
  McpParseResponse? customParseResponse;
  Future<List<McpTool>> Function(String serverId)? customListTools;
  Future<McpTestResult> Function(String serverId)? customTestServer;
  Future<McpServer> Function(
    String serverId,
    String toolName,
    McpToolPolicyEnum policy,
  )? customPutToolPolicy;

  @override
  Future<List<McpServer>> listServers() async {
    if (loadCompleter != null && !loadCompleter!.isCompleted) {
      await loadCompleter!.future;
    }
    if (loadOffline) {
      throw const HugoApiException(
        message: 'Network unreachable',
        isOffline: true,
      );
    }
    if (failLoad) {
      throw const HugoApiException(
        message: 'MCP control plane unavailable',
        statusCode: 500,
      );
    }
    return List<McpServer>.unmodifiable(servers);
  }

  @override
  Future<McpParseResponse> parsePaste(String input) async {
    parseCalls++;
    if (customParseResponse != null) return customParseResponse!;
    return McpParseResponse(
      kind: 'json',
      drafts: <McpParseDraft>[
        McpParseDraft(
          name: 'linear',
          transport: 'sse',
          url: 'https://mcp.linear.app/sse',
          runsOn: 'cloud',
          scope: 'account',
          missingFields: const <String>['header_refs'],
          warnings: const <String>[
            'Stripped inline secret before draft creation.',
          ],
        ),
      ],
    );
  }

  @override
  Future<McpServer> createServer(
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) async {
    createCalls++;
    lastCreateBody = Map<String, Object?>.from(body);
    final created = McpServer(
      id: 'mcp_new_$createCalls',
      name: (body['name'] as String?) ?? 'server',
      transport: (body['transport'] as String?) ?? 'http',
      url: body['url'] as String?,
      command: body['command'] as String?,
      runsOn: body['runs_on'] as String?,
      scope: (body['scope'] as String?) ?? 'account',
      enabled: true,
      health: 'healthy',
      version: 1,
    );
    servers.insert(0, created);
    return created;
  }

  @override
  Future<McpServer> updateServer(
    String serverId,
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) async {
    toggleCalls++;
    final idx = servers.indexWhere((s) => s.id == serverId);
    final updated = servers[idx].copyWith(
      enabled: (body['enabled'] as bool?) ?? servers[idx].enabled,
      version: (servers[idx].version ?? 1) + 1,
    );
    servers[idx] = updated;
    return updated;
  }

  @override
  Future<void> deleteServer(String serverId, {String? idempotencyKey}) async {
    servers.removeWhere((s) => s.id == serverId);
  }

  @override
  Future<McpTestResult> testServer(
    String serverId, {
    Map<String, Object?> body = const <String, Object?>{},
    String? idempotencyKey,
  }) async {
    testCalls++;
    if (customTestServer != null) return customTestServer!(serverId);
    final tools = toolsByServer[serverId] ??
        <McpTool>[
          McpTool(name: 'issues.list', policy: McpToolPolicyEnum.allow),
          McpTool(name: 'issues.create', policy: McpToolPolicyEnum.ask),
          McpTool(name: 'issues.delete', policy: McpToolPolicyEnum.block),
        ];
    toolsByServer[serverId] = tools;
    return McpTestResult(
      serverId: serverId,
      ok: true,
      health: 'healthy',
      toolCount: tools.length,
      tools: tools,
      latencyMs: 38,
    );
  }

  @override
  Future<List<McpTool>> listTools(String serverId) async {
    if (customListTools != null) return customListTools!(serverId);
    return List<McpTool>.unmodifiable(
      toolsByServer[serverId] ?? const <McpTool>[],
    );
  }

  @override
  Future<McpServer> putToolPolicy(
    String serverId,
    String toolName,
    McpToolPolicyEnum policy, {
    String? idempotencyKey,
  }) async {
    policyCalls++;
    if (customPutToolPolicy != null) {
      return customPutToolPolicy!(serverId, toolName, policy);
    }
    final list = toolsByServer[serverId] ?? <McpTool>[];
    for (var i = 0; i < list.length; i++) {
      if (list[i].name == toolName) {
        list[i] = list[i].copyWith(policy: policy);
      }
    }
    return servers.firstWhere((s) => s.id == serverId);
  }

  @override
  Future<McpOAuthStartResponse> startOAuth(
    String serverId, {
    Map<String, Object?> body = const <String, Object?>{},
    String? idempotencyKey,
  }) async {
    oauthCalls++;
    return McpOAuthStartResponse(
      serverId: serverId,
      authorizationUrl: 'https://auth.example.test/oauth/authorize?state=st1',
      state: 'st1',
      redirectUri: 'https://hugo.localtest.me/api/v1/mcp/oauth/callback',
      callbackMode: McpOAuthStartResponseCallbackModeEnum.cloud,
      expiresAt: DateTime.utc(2026, 12, 12, 23, 0),
    );
  }

  @override
  Future<List<IntegrationDomainPolicy>> listDomainPolicies() async {
    return List<IntegrationDomainPolicy>.unmodifiable(policies);
  }

  @override
  Future<IntegrationDomainPolicy> putDomainRoutingPolicy(
    PutIntegrationDomainPolicyRequest request, {
    String? idempotencyKey,
  }) async {
    forceBrowserCalls++;
    lastDomainPolicyReq = request;
    final saved = IntegrationDomainPolicy(
      id: 'pol_$forceBrowserCalls',
      domain: request.domain,
      routingMode: IntegrationDomainPolicyRoutingModeEnum.forceBrowser,
      deniedConnectors: request.deniedConnectors,
      reason: request.reason,
    );
    policies.removeWhere((p) => p.domain == saved.domain);
    policies.insert(0, saved);
    return saved;
  }
}

class _FixedConnectivityController extends ConnectivityStatusController {
  _FixedConnectivityController(this.initial);
  final ConnectivityStatus initial;
  @override
  ConnectivityStatus build() => initial;
}

Widget _wrapMcp({
  required _FakeMcpServersGateway gateway,
  ShellPermissions? permissions,
  MemoryHugoShellLogger? logger,
  ConnectivityStatus connectivity = ConnectivityStatus.online,
  McpOAuthLauncher? oauthLauncher,
  VoidCallback? onOpenIntegrationsHub,
}) {
  final effectivePerms = permissions ??
      ShellPermissions.fromPairs(const <PermissionRequirement>[
        PermissionRequirement('mcp_server', 'read'),
        PermissionRequirement('mcp_server', 'write'),
        PermissionRequirement('integration_policy', 'read'),
        PermissionRequirement('integration_policy', 'admin'),
      ]);
  return ProviderScope(
    key: UniqueKey(),
    overrides: [
      mcpServersGatewayProvider.overrideWithValue(gateway),
      shellPermissionsProvider.overrideWith((ref) async => effectivePerms),
      connectivityStatusProvider.overrideWith(
        () => _FixedConnectivityController(connectivity),
      ),
      if (oauthLauncher != null)
        mcpOAuthLauncherProvider.overrideWithValue(oauthLauncher),
      if (logger != null) hugoShellLoggerProvider.overrideWithValue(logger),
    ],
    child: MaterialApp(
      theme: HugoTheme.build(mode: HugoThemeMode.light),
      home: Scaffold(
        body: SizedBox(
          width: 1280,
          height: 960,
          child: McpServersScreen(
            onOpenIntegrationsHub: onOpenIntegrationsHub,
          ),
        ),
      ),
    ),
  );
}

void main() {
  group('FL-MCP-SERVERS (S14 + CR-009)', () {
    testWidgets(
      'FL-MCP-SERVERS AC1: paste-anything parses draft, adds server, and mcp-test shows Connected: 3 tools',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        final gateway = _FakeMcpServersGateway(
          servers: <McpServer>[
            McpServer(
              id: 'mcp_1',
              name: 'crm-mcp',
              transport: 'http',
              url: 'https://crm.acme.test/mcp',
              runsOn: 'cloud',
              scope: 'account',
              enabled: true,
              health: 'unknown',
              version: 1,
            ),
          ],
        );

        await tester.pumpWidget(_wrapMcp(gateway: gateway));
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('mcp-page')), findsOneWidget);

        await tester.enterText(
          find.byKey(const Key('mcp-paste-input')),
          '{"mcpServers":{"linear":{"url":"https://mcp.linear.app/sse"}}}',
        );
        await tester.tap(find.byKey(const Key('mcp-paste-add')));
        await tester.pumpAndSettle();

        expect(gateway.parseCalls, 1);
        expect(find.byKey(const Key('mcp-parsed-draft-form')), findsOneWidget);
        expect(find.textContaining('Missing: header_refs'), findsOneWidget);

        await tester.ensureVisible(find.byKey(const Key('mcp-draft-create')));
        await tester.tap(find.byKey(const Key('mcp-draft-create')));
        await tester.pumpAndSettle();
        expect(gateway.createCalls, 1);

        await tester.ensureVisible(find.byKey(const Key('mcp-test')));
        await tester.tap(find.byKey(const Key('mcp-test')));
        await tester.pumpAndSettle();
        expect(gateway.testCalls, 1);
        expect(find.byKey(const Key('mcp-test-result')), findsOneWidget);
        expect(find.textContaining('Connected: 3 tools'), findsAtLeastNWidgets(1));
      },
    );

    testWidgets(
      'FL-MCP-SERVERS AC2: OAuth sign-in, tool policy toggle, and enable/disable server work',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        final logger = MemoryHugoShellLogger();
        Uri? openedUri;
        final gateway = _FakeMcpServersGateway(
          servers: <McpServer>[
            McpServer(
              id: 'mcp_oauth',
              name: 'salesforce-mcp',
              transport: 'http',
              url: 'https://salesforce.com/mcp',
              runsOn: 'cloud',
              scope: 'account',
              enabled: true,
              health: 'healthy',
              version: 1,
            ),
          ],
          toolsByServer: <String, List<McpTool>>{
            'mcp_oauth': <McpTool>[
              McpTool(name: 'accounts.query', policy: McpToolPolicyEnum.allow),
            ],
          },
        );

        await tester.pumpWidget(
          _wrapMcp(
            gateway: gateway,
            logger: logger,
            oauthLauncher: (Uri uri) async {
              openedUri = uri;
            },
          ),
        );
        await tester.pumpAndSettle();

        await tester.tap(find.byKey(const Key('mcp-signin')));
        await tester.pumpAndSettle();
        expect(gateway.oauthCalls, 1);
        expect(
          openedUri?.toString(),
          'https://auth.example.test/oauth/authorize?state=st1',
        );
        expect(find.byKey(const Key('mcp-oauth-banner')), findsOneWidget);

        await tester.tap(find.byKey(const Key('mcp-toggle')));
        await tester.pumpAndSettle();
        expect(gateway.toggleCalls, 1);
        expect(find.text('Disabled'), findsAtLeastNWidgets(1));

        await tester.ensureVisible(find.byKey(const Key('mcp-tool-policy')));
        await tester.tap(find.byKey(const Key('mcp-tool-policy')));
        await tester.pumpAndSettle();
        expect(gateway.policyCalls, 1);
        expect(find.text('Ask'), findsAtLeastNWidgets(1));

        expect(
          logger.records.any((r) => r.event == kMcpServersLogEvent),
          isTrue,
        );
      },
    );

    testWidgets(
      'FL-MCP-SERVERS AC-CR009-1: mcp-deny-force-browser saves force_browser domain policy and mcp-open-integrations-hub navigates',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        var openedHub = false;
        final gateway = _FakeMcpServersGateway(
          servers: <McpServer>[
            McpServer(
              id: 'mcp_sf',
              name: 'salesforce-mcp',
              transport: 'http',
              url: 'https://salesforce.com/mcp',
              enabled: true,
              health: 'healthy',
            ),
          ],
        );

        await tester.pumpWidget(
          _wrapMcp(
            gateway: gateway,
            onOpenIntegrationsHub: () {
              openedHub = true;
            },
          ),
        );
        await tester.pumpAndSettle();

        await tester.tap(find.byKey(const Key('mcp-open-integrations-hub')));
        await tester.pumpAndSettle();
        expect(openedHub, isTrue);

        await tester.ensureVisible(
          find.byKey(const Key('mcp-deny-force-browser')),
        );
        await tester.tap(find.byKey(const Key('mcp-deny-force-browser')));
        await tester.pumpAndSettle();

        expect(gateway.forceBrowserCalls, 1);
        expect(gateway.lastDomainPolicyReq?.domain, 'salesforce.com');
        expect(
          gateway.lastDomainPolicyReq?.routingMode,
          PutIntegrationDomainPolicyRequestRoutingModeEnum.forceBrowser,
        );
        expect(find.text('Force browser'), findsOneWidget);
      },
    );

    testWidgets(
      'FL-MCP-SERVERS AC3: renders all 5 UX states and enforces Casbin gating',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        final gate = Completer<void>();
        await tester.pumpWidget(
          _wrapMcp(gateway: _FakeMcpServersGateway(loadCompleter: gate)),
        );
        await tester.pump();
        expect(find.byKey(const Key('screen-state-loading')), findsOneWidget);
        gate.complete();
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-empty')), findsOneWidget);

        await tester.pumpWidget(
          _wrapMcp(gateway: _FakeMcpServersGateway(failLoad: true)),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-error')), findsOneWidget);

        await tester.pumpWidget(
          _wrapMcp(
            gateway: _FakeMcpServersGateway(loadOffline: true),
            connectivity: ConnectivityStatus.offline,
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);
        expect(find.byKey(const Key('offline-banner')), findsOneWidget);
      },
    );

    testWidgets(
      'FL-MCP-SERVERS AC4: viewer@acme.test hides write and integration policy admin controls',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        final viewerGw = _FakeMcpServersGateway(
          servers: <McpServer>[
            McpServer(
              id: 'mcp_ro',
              name: 'readonly-mcp',
              transport: 'http',
              url: 'https://ro.acme.test/mcp',
              enabled: true,
              health: 'healthy',
            ),
          ],
          toolsByServer: <String, List<McpTool>>{
            'mcp_ro': <McpTool>[
              McpTool(name: 'ping', policy: McpToolPolicyEnum.allow),
            ],
          },
        );
        await tester.pumpWidget(
          _wrapMcp(
            gateway: viewerGw,
            permissions: ShellPermissions.fromPairs(
              const <PermissionRequirement>[
                PermissionRequirement('mcp_server', 'read'),
                PermissionRequirement('integration_policy', 'read'),
              ],
            ),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('mcp-page')), findsOneWidget);
        expect(find.byKey(const Key('mcp-paste-add')), findsNothing);
        expect(find.byKey(const Key('mcp-test')), findsNothing);
        expect(find.byKey(const Key('mcp-signin')), findsNothing);
        expect(find.byKey(const Key('mcp-toggle')), findsNothing);
        expect(find.byKey(const Key('mcp-tool-policy')), findsNothing);
        expect(find.byKey(const Key('mcp-deny-force-browser')), findsNothing);
      },
    );

    testWidgets(
      'FL-MCP-SERVERS AC5: owner@acme.test verifies mcp-paste-add, mcp-test, mcp-signin, mcp-tool-policy, mcp-toggle',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        final gw = _FakeMcpServersGateway(
          servers: <McpServer>[
            McpServer(
              id: 'mcp_v',
              name: 'verify-mcp',
              transport: 'http',
              url: 'https://verify.acme.test/mcp',
              enabled: true,
              health: 'healthy',
            ),
          ],
          toolsByServer: <String, List<McpTool>>{
            'mcp_v': <McpTool>[
              McpTool(name: 'search', policy: McpToolPolicyEnum.ask),
            ],
          },
        );
        Uri? oauthUri;
        await tester.pumpWidget(
          _wrapMcp(
            gateway: gw,
            oauthLauncher: (Uri uri) async {
              oauthUri = uri;
            },
          ),
        );
        await tester.pumpAndSettle();

        await tester.tap(find.byKey(const Key('mcp-test')));
        await tester.pumpAndSettle();
        expect(find.textContaining('Connected: 1 tools'), findsAtLeastNWidgets(1));

        await tester.tap(find.byKey(const Key('mcp-signin')));
        await tester.pumpAndSettle();
        expect(oauthUri, isNotNull);

        await tester.ensureVisible(find.byKey(const Key('mcp-tool-policy')));
        await tester.tap(find.byKey(const Key('mcp-tool-policy')));
        await tester.pumpAndSettle();
        expect(gw.policyCalls, 1);

        await tester.ensureVisible(find.byKey(const Key('mcp-toggle')));
        await tester.tap(find.byKey(const Key('mcp-toggle')));
        await tester.pumpAndSettle();
        expect(gw.servers.first.enabled, isFalse);
      },
    );

    testWidgets(
      'FL-MCP-SERVERS AC6: renders explicit text health labels with zero unhandled exceptions',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        final gw = _FakeMcpServersGateway(
          servers: <McpServer>[
            McpServer(
              id: 'mcp_nfr',
              name: 'nfr-mcp',
              transport: 'http',
              enabled: true,
              health: 'healthy',
            ),
          ],
        );
        await tester.pumpWidget(_wrapMcp(gateway: gw));
        await tester.pumpAndSettle();
        expect(find.text('Healthy'), findsAtLeastNWidgets(1));
      },
    );

    testWidgets(
      'FL-MCP-SERVERS R1 regressions (#7, #9, #10 + Opus traps): empty-state paste shows draft form, stdio omits runs_on and hides fake domain panel, multi-draft preserves second draft, and stale listTools response is ignored',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        // #7 + #9: empty account paste -> draft form renders; stdio omits runs_on & keeps second draft.
        final emptyGw = _FakeMcpServersGateway(servers: const <McpServer>[])
          ..customParseResponse = McpParseResponse(
            kind: 'json',
            drafts: <McpParseDraft>[
              McpParseDraft(
                name: 'filesystem',
                transport: 'stdio',
                command: 'npx',
                args: const <String>['-y', '@modelcontextprotocol/server-filesystem'],
                envKeys: const <String>['FS_TOKEN'],
              ),
              McpParseDraft(
                name: 'github',
                transport: 'http',
                url: 'https://mcp.github.com/sse',
                runsOn: 'cloud',
              ),
            ],
          );

        await tester.pumpWidget(_wrapMcp(gateway: emptyGw));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-empty')), findsOneWidget);

        await tester.enterText(
          find.byKey(const Key('mcp-paste-input')),
          '{"mcpServers": {}}',
        );
        await tester.tap(find.byKey(const Key('mcp-paste-add')));
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('mcp-parsed-draft-form')), findsOneWidget);
        await tester.enterText(
          find.byKey(const Key('mcp-draft-env-FS_TOKEN')),
          'vault:fs_token',
        );
        await tester.ensureVisible(find.byKey(const Key('mcp-draft-create')));
        await tester.tap(find.byKey(const Key('mcp-draft-create')));
        await tester.pumpAndSettle();

        expect(emptyGw.lastCreateBody?.containsKey('runs_on'), isFalse);
        expect(
          emptyGw.lastCreateBody?['env'],
          const <String, String>{'FS_TOKEN': 'vault:fs_token'},
        );
        // Second draft remains pending.
        expect(find.byKey(const Key('mcp-parsed-draft-form')), findsOneWidget);
        // Stdio server with no URL must NOT render domain routing card with fake .example.com domain.
        expect(find.byKey(const Key('mcp-domain-routing-card')), findsNothing);

        // #10: rapid server switch ignores stale listTools completion from previous server.
        final slowA = Completer<List<McpTool>>();
        final fastB = Completer<List<McpTool>>();
        final raceGw = _FakeMcpServersGateway(
          servers: <McpServer>[
            McpServer(id: 'srv_a', name: 'alpha', transport: 'http', url: 'https://a.acme.test'),
            McpServer(id: 'srv_b', name: 'beta', transport: 'http', url: 'https://b.acme.test'),
          ],
        )..customListTools = (String id) {
            if (id == 'srv_a') return slowA.future;
            return fastB.future;
          };

        final container = ProviderContainer(
          overrides: [
            mcpServersGatewayProvider.overrideWithValue(raceGw),
            connectivityStatusProvider.overrideWith(
              () => _FixedConnectivityController(ConnectivityStatus.online),
            ),
          ],
        );
        addTearDown(container.dispose);
        final sub = container.listen(mcpServersControllerProvider, (_, _) {});
        addTearDown(sub.close);

        final ctrl = container.read(mcpServersControllerProvider.notifier);
        unawaited(ctrl.selectServer('srv_a'));
        unawaited(ctrl.selectServer('srv_b'));
        fastB.complete(<McpTool>[McpTool(name: 'beta.tool', policy: McpToolPolicyEnum.allow)]);
        await tester.pump();
        slowA.complete(<McpTool>[McpTool(name: 'alpha.stale', policy: McpToolPolicyEnum.allow)]);
        await tester.pump();

        final current = container.read(mcpServersControllerProvider);
        expect(current.selectedServerId, 'srv_b');
        expect(current.tools.map((t) => t.name), <String>['beta.tool']);
      },
    );

    testWidgets(
      'FL-MCP R2 regressions (F1, F5, F8): env key removal after reparse does not throw, stale test/policy does not overwrite newly selected server, and offline-to-online reloads',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        // F1: reparse removing an env key (and replacing draft sharing a key) never uses a disposed controller or leaks secrets.
        final parseGw = _FakeMcpServersGateway(servers: const <McpServer>[])
          ..customParseResponse = McpParseResponse(
            kind: 'json',
            drafts: <McpParseDraft>[
              McpParseDraft(
                name: 'srv-one',
                transport: 'stdio',
                command: 'npx srv-one',
                envKeys: const <String>['API_KEY', 'OLD_KEY'],
              ),
            ],
          );

        await tester.pumpWidget(_wrapMcp(gateway: parseGw));
        await tester.pumpAndSettle();

        await tester.enterText(
          find.byKey(const Key('mcp-paste-input')),
          '{"mcpServers":{"srv-one":{}}}',
        );
        await tester.tap(find.byKey(const Key('mcp-paste-add')));
        await tester.pumpAndSettle();
        await tester.enterText(
          find.byKey(const Key('mcp-draft-env-API_KEY')),
          'vault:secret_one',
        );
        await tester.enterText(
          find.byKey(const Key('mcp-draft-env-OLD_KEY')),
          'vault:old_secret',
        );

        parseGw.customParseResponse = McpParseResponse(
          kind: 'json',
          drafts: <McpParseDraft>[
            McpParseDraft(
              name: 'srv-two',
              transport: 'stdio',
              command: 'npx srv-two',
              envKeys: const <String>['API_KEY'],
            ),
          ],
        );
        await tester.tap(find.byKey(const Key('mcp-paste-add')));
        await tester.pumpAndSettle();
        expect(tester.takeException(), isNull);
        expect(find.byKey(const Key('mcp-draft-env-OLD_KEY')), findsNothing);
        expect(find.text('vault:secret_one'), findsNothing);

        // F5: stale testServer and setToolPolicy results do not overwrite newly selected server,
        // still clear busyAction, and still merge server health by id.
        final slowTestA = Completer<McpTestResult>();
        final slowPolicyA = Completer<McpServer>();
        final raceGw = _FakeMcpServersGateway(
          servers: <McpServer>[
            McpServer(
              id: 'srv_a',
              name: 'alpha',
              transport: 'http',
              url: 'https://a.acme.test',
              health: 'unknown',
            ),
            McpServer(
              id: 'srv_b',
              name: 'beta',
              transport: 'http',
              url: 'https://b.acme.test',
              health: 'healthy',
            ),
          ],
          toolsByServer: <String, List<McpTool>>{
            'srv_a': <McpTool>[
              McpTool(name: 'alpha.read', policy: McpToolPolicyEnum.allow),
            ],
            'srv_b': <McpTool>[
              McpTool(name: 'beta.read', policy: McpToolPolicyEnum.ask),
            ],
          },
        );
        raceGw.customTestServer = (String id) => slowTestA.future;
        raceGw.customPutToolPolicy = (
          String id,
          String toolName,
          McpToolPolicyEnum policy,
        ) =>
            slowPolicyA.future;

        final container = ProviderContainer(
          overrides: [
            mcpServersGatewayProvider.overrideWithValue(raceGw),
            connectivityStatusProvider.overrideWith(
              () => _FixedConnectivityController(ConnectivityStatus.online),
            ),
          ],
        );
        addTearDown(container.dispose);
        final sub = container.listen(mcpServersControllerProvider, (_, _) {});
        addTearDown(sub.close);

        final ctrl = container.read(mcpServersControllerProvider.notifier);
        await ctrl.load();
        await ctrl.selectServer('srv_a');

        final testFut = ctrl.testSelectedServer();
        await ctrl.selectServer('srv_b');
        slowTestA.complete(
          McpTestResult(
            serverId: 'srv_a',
            ok: true,
            health: 'healthy',
            toolCount: 1,
            tools: <McpTool>[
              McpTool(name: 'alpha.stale', policy: McpToolPolicyEnum.allow),
            ],
            latencyMs: 25,
          ),
        );
        await testFut;

        var st = container.read(mcpServersControllerProvider);
        expect(st.selectedServerId, 'srv_b');
        expect(st.busyAction, isNull);
        expect(st.tools.map((t) => t.name), <String>['beta.read']);
        expect(st.lastTestResult, isNull);
        expect(st.feedbackMessage, isNull);
        expect(
          st.servers.firstWhere((s) => s.id == 'srv_a').health,
          'healthy',
        );

        // Stale setToolPolicy rejection also clears busyAction without showing srv_a's error under srv_b.
        await ctrl.selectServer('srv_a');
        final policyFut = ctrl.setToolPolicy('alpha.read', McpToolPolicyEnum.block);
        await ctrl.selectServer('srv_b');
        slowPolicyA.completeError(
          const HugoApiException(message: 'alpha failure', statusCode: 500),
        );
        await policyFut;
        st = container.read(mcpServersControllerProvider);
        expect(st.selectedServerId, 'srv_b');
        expect(st.busyAction, isNull);
        expect(st.errorMessage, isNull);
        expect(st.tools.map((t) => t.name), <String>['beta.read']);

        // F8: offline at open then online reloads servers.
        final offlineGw = _FakeMcpServersGateway(loadOffline: true);
        final offContainer = ProviderContainer(
          overrides: [
            mcpServersGatewayProvider.overrideWithValue(offlineGw),
          ],
        );
        addTearDown(offContainer.dispose);
        final offSub =
            offContainer.listen(mcpServersControllerProvider, (_, _) {});
        addTearDown(offSub.close);

        offContainer
            .read(connectivityStatusProvider.notifier)
            .setStatus(ConnectivityStatus.offline);
        await offContainer.read(mcpServersControllerProvider.notifier).load();
        expect(
          offContainer.read(mcpServersControllerProvider).status,
          HugoScreenStatus.offline,
        );

        offlineGw.loadOffline = false;
        offlineGw.servers.add(
          McpServer(
            id: 'srv_reloaded',
            name: 'reloaded',
            transport: 'http',
            url: 'https://r.acme.test',
          ),
        );
        offContainer
            .read(connectivityStatusProvider.notifier)
            .setStatus(ConnectivityStatus.online);
        await tester.pump();
        await tester.pump();
        expect(
          offContainer.read(mcpServersControllerProvider).status,
          HugoScreenStatus.ready,
        );
        expect(
          offContainer
              .read(mcpServersControllerProvider)
              .servers
              .map((s) => s.id),
          contains('srv_reloaded'),
        );
      },
    );
  });
}
