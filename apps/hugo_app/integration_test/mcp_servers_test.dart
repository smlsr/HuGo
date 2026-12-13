import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/app.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/router.dart';
import 'package:hugo_app/data/data.dart';
import 'package:hugo_app/features/mcp_servers/controller.dart';
import 'package:material_ui/material_ui.dart';

class _IntegrationsHubAdapter implements HttpClientAdapter {
  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    final Object payload;
    if (options.path == '/api/v1/integrations/top20') {
      payload = ListTop20Integrations200Response(
        items: <IntegrationTemplate>[
          IntegrationTemplate(
            id: 'slack',
            vendorName: 'Slack',
            category: 'Messaging',
            connectorKind: 'mcp',
            domains: const <String>['slack.com'],
            defaultTransport: 'streamable_http',
            defaultUrl: 'https://mcp.slack.com',
            authMethod: 'oauth21',
            trustTier: 'verified_first_party',
            summary: 'Team channels and direct notifications',
          ),
        ],
      ).toJson();
    } else if (options.path == '/api/v1/integrations/directory' ||
        options.path == '/api/v1/integrations/domain-policies') {
      payload = <String, Object?>{'items': <Object?>[]};
    } else {
      payload = <String, Object?>{};
    }
    return ResponseBody.fromString(
      jsonEncode(payload),
      200,
      headers: <String, List<String>>{
        Headers.contentTypeHeader: <String>[Headers.jsonContentType],
      },
    );
  }

  @override
  void close({bool force = false}) {}
}

class _SeededMcpGateway implements McpServersGateway {
  final List<McpServer> _servers = <McpServer>[
    McpServer(
      id: 'mcp_sf',
      name: 'salesforce-mcp',
      transport: 'http',
      url: 'https://salesforce.com/mcp',
      enabled: true,
      health: 'healthy',
    ),
  ];

  @override
  Future<List<McpServer>> listServers() async =>
      List<McpServer>.unmodifiable(_servers);

  @override
  Future<McpParseResponse> parsePaste(String input) async =>
      McpParseResponse(kind: 'url', drafts: const <McpParseDraft>[]);

  @override
  Future<McpServer> createServer(
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) async =>
      _servers.first;

  @override
  Future<McpServer> updateServer(
    String serverId,
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) async =>
      _servers.first;

  @override
  Future<void> deleteServer(String serverId, {String? idempotencyKey}) async {}

  @override
  Future<McpTestResult> testServer(
    String serverId, {
    Map<String, Object?> body = const <String, Object?>{},
    String? idempotencyKey,
  }) async =>
      McpTestResult(
        serverId: serverId,
        ok: true,
        health: 'healthy',
        toolCount: 2,
        tools: <McpTool>[
          McpTool(name: 'crm.search', policy: McpToolPolicyEnum.allow),
          McpTool(name: 'crm.update', policy: McpToolPolicyEnum.ask),
        ],
      );

  @override
  Future<List<McpTool>> listTools(String serverId) async => const <McpTool>[];

  @override
  Future<McpServer> putToolPolicy(
    String serverId,
    String toolName,
    McpToolPolicyEnum policy, {
    String? idempotencyKey,
  }) async =>
      _servers.first;

  @override
  Future<McpOAuthStartResponse> startOAuth(
    String serverId, {
    Map<String, Object?> body = const <String, Object?>{},
    String? idempotencyKey,
  }) async =>
      McpOAuthStartResponse(
        serverId: serverId,
        authorizationUrl: 'https://auth.example.test/oauth',
        state: 's',
        redirectUri: 'https://hugo.localtest.me/cb',
        callbackMode: McpOAuthStartResponseCallbackModeEnum.cloud,
        expiresAt: DateTime.utc(2026, 12, 12, 23, 0),
      );

  @override
  Future<List<IntegrationDomainPolicy>> listDomainPolicies() async =>
      const <IntegrationDomainPolicy>[];

  @override
  Future<IntegrationDomainPolicy> putDomainRoutingPolicy(
    PutIntegrationDomainPolicyRequest request, {
    String? idempotencyKey,
  }) async =>
      IntegrationDomainPolicy(
        id: 'pol_int_1',
        domain: request.domain,
        routingMode: IntegrationDomainPolicyRoutingModeEnum.forceBrowser,
      );
}

void main() {
  testWidgets(
    'FL-MCP-SERVERS integration AC1: signed-in owner@acme.test routes to /mcp, tests server, and saves force_browser policy',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(1280, 960));
      addTearDown(() => tester.binding.setSurfaceSize(null));

      final dio = Dio(BaseOptions(baseUrl: 'https://hugo.localtest.me'))
        ..httpClientAdapter = _IntegrationsHubAdapter();

      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            initialRouteLocationProvider.overrideWithValue(HugoRoutes.mcp),
            authStateProvider.overrideWith(() => _SignedInAuthController()),
            hugoApiProvider.overrideWithValue(createHugoApiClient(dio)),
            shellPermissionsProvider.overrideWith(
              (ref) async => ShellPermissions.fromPairs(
                const <PermissionRequirement>[
                  PermissionRequirement('mcp_server', 'read'),
                  PermissionRequirement('mcp_server', 'write'),
                  PermissionRequirement('integration_policy', 'read'),
                  PermissionRequirement('integration_policy', 'admin'),
                ],
              ),
            ),
            mcpServersGatewayProvider.overrideWithValue(_SeededMcpGateway()),
          ],
          child: const HugoApp(),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('mcp-page')), findsOneWidget);
      await tester.tap(find.byKey(const Key('mcp-test')));
      await tester.pumpAndSettle();
      expect(find.textContaining('Connected: 2 tools'), findsAtLeastNWidgets(1));

      await tester.ensureVisible(
        find.byKey(const Key('mcp-deny-force-browser')),
      );
      await tester.tap(find.byKey(const Key('mcp-deny-force-browser')));
      await tester.pumpAndSettle();
      expect(find.text('Force browser'), findsOneWidget);

      await tester.ensureVisible(
        find.byKey(const Key('mcp-open-integrations-hub')),
      );
      await tester.tap(find.byKey(const Key('mcp-open-integrations-hub')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('integrations-page')), findsOneWidget);
    },
  );
}

class _SignedInAuthController extends AuthStateController {
  @override
  AuthState build() => const AuthState.signedIn(
        accountId: 'acme',
        userId: 'usr_owner',
        displayName: 'owner@acme.test',
      );
}
