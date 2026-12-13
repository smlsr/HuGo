// Ticket: CAP-INTEGRATIONS-FL
import 'dart:async';
import 'dart:io';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/features/integrations/integrations.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

class _FakeIntegrationsMcpApi implements McpApi {
  _FakeIntegrationsMcpApi({
    List<IntegrationTemplate>? top20,
    List<KnownConnectorDirectoryEntry>? directory,
    List<IntegrationDomainPolicy>? policies,
    this.top20Completer,
    this.failWith,
  })  : top20 = List<IntegrationTemplate>.from(top20 ?? <IntegrationTemplate>[]),
        directory = List<KnownConnectorDirectoryEntry>.from(
          directory ?? <KnownConnectorDirectoryEntry>[],
        ),
        policies = List<IntegrationDomainPolicy>.from(
          policies ?? <IntegrationDomainPolicy>[],
        );

  final List<IntegrationTemplate> top20;
  final List<KnownConnectorDirectoryEntry> directory;
  final List<IntegrationDomainPolicy> policies;
  final Completer<ListTop20Integrations200Response>? top20Completer;
  Object? failWith;
  Map<String, Object?>? lastCreateMcpBody;
  String? lastOAuthServerId;

  Response<T> _ok<T>(T data, String path) => Response<T>(
        data: data,
        statusCode: 200,
        requestOptions: RequestOptions(path: path),
      );

  @override
  Future<Response<ListTop20Integrations200Response>> listTop20Integrations({
    String? category,
    String? connectorKind,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    if (top20Completer != null) {
      return _ok(
        await top20Completer!.future,
        '/api/v1/integrations/top20',
      );
    }
    if (failWith != null) throw failWith!;
    return _ok(
      ListTop20Integrations200Response(items: top20),
      '/api/v1/integrations/top20',
    );
  }

  @override
  Future<Response<ListKnownDirectory200Response>> listKnownDirectory({
    String? cursor,
    int? limit = 50,
    String? domain,
    String? connectorKind,
    String? trustTier,
    String? vendorName,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    if (failWith != null) throw failWith!;
    return _ok(
      ListKnownDirectory200Response(items: directory),
      '/api/v1/integrations/directory',
    );
  }

  @override
  Future<Response<ListDomainPolicies200Response>> listDomainPolicies({
    String? cursor,
    int? limit = 50,
    String? domain,
    String? botId,
    String? routingMode,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    if (failWith != null) throw failWith!;
    return _ok(
      ListDomainPolicies200Response(items: policies),
      '/api/v1/integrations/policies',
    );
  }

  @override
  Future<Response<McpServer>> createMcpServer({
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    lastCreateMcpBody = Map<String, Object?>.from(requestBody);
    return _ok(
      McpServer(
        id: 'mcp_created_1',
        name: (requestBody['name'] ?? 'Connector').toString(),
      ),
      '/api/v1/mcp/servers',
    );
  }

  @override
  Future<Response<McpOAuthStartResponse>> startMcpOAuth({
    required String serverId,
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    lastOAuthServerId = serverId;
    return _ok(
      McpOAuthStartResponse(
        serverId: serverId,
        authorizationUrl: 'https://auth.slack.com/oauth/v2/authorize?state=st_1',
        state: 'st_1',
        redirectUri: 'https://hugo.localtest.me/oauth/callback',
        callbackMode: McpOAuthStartResponseCallbackModeEnum.cloud,
        expiresAt: DateTime.utc(2026, 12, 12, 13, 0),
      ),
      '/api/v1/mcp/servers/$serverId/oauth/start',
    );
  }

  @override
  Future<Response<IntegrationDiscoverResponse>> discoverDomainIntegrations({
    required IntegrationDiscoverRequest integrationDiscoverRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final domain = integrationDiscoverRequest.domain;
    return _ok(
      IntegrationDiscoverResponse(
        domain: domain,
        routingMode: IntegrationDiscoverResponseRoutingModeEnum.askOnDiscover,
        autoInstall: false,
        items: <DiscoveredIntegration>[
          DiscoveredIntegration(
            id: 'disc_verified_1',
            domain: domain,
            connectorKind: 'mcp',
            endpointUrl: 'https://mcp.$domain/v1',
            trustTier: 'verified_vendor',
            discoverySource: 'well_known',
            status: DiscoveredIntegrationStatusEnum.discovered,
          ),
          DiscoveredIntegration(
            id: 'disc_untrusted_2',
            domain: 'legacy.$domain',
            connectorKind: 'openapi',
            endpointUrl: 'https://legacy.$domain/openapi.json',
            trustTier: 'untrusted',
            discoverySource: 'dns_poppy',
            status: DiscoveredIntegrationStatusEnum.discovered,
          ),
        ],
      ),
      '/api/v1/integrations/discover',
    );
  }

  @override
  Future<Response<IntegrationDecisionResponse>> decideDiscoveredIntegration({
    required String id,
    required IntegrationDecisionRequest integrationDecisionRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final isForceBrowser = integrationDecisionRequest.decision ==
        IntegrationDecisionRequestDecisionEnum.denyAndForceBrowser;
    final domain = isForceBrowser ? 'legacy.linear.app' : 'linear.app';
    return _ok(
      IntegrationDecisionResponse(
        integration: DiscoveredIntegration(
          id: id,
          domain: domain,
          connectorKind: 'mcp',
          trustTier: isForceBrowser ? 'untrusted' : 'verified_vendor',
          status: isForceBrowser
              ? DiscoveredIntegrationStatusEnum.denied
              : DiscoveredIntegrationStatusEnum.approved,
        ),
        policy: isForceBrowser
            ? IntegrationDomainPolicy(
                id: 'pol_force_1',
                domain: domain,
                routingMode:
                    IntegrationDomainPolicyRoutingModeEnum.forceBrowser,
                reason: integrationDecisionRequest.reason,
              )
            : null,
      ),
      '/api/v1/integrations/discovered/$id/decide',
    );
  }

  @override
  Future<Response<IntegrationDomainPolicy>> putDomainRoutingPolicy({
    required PutIntegrationDomainPolicyRequest
        putIntegrationDomainPolicyRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final mode = switch (putIntegrationDomainPolicyRequest.routingMode) {
      PutIntegrationDomainPolicyRequestRoutingModeEnum.digitalPreferred =>
        IntegrationDomainPolicyRoutingModeEnum.digitalPreferred,
      PutIntegrationDomainPolicyRequestRoutingModeEnum.askOnDiscover =>
        IntegrationDomainPolicyRoutingModeEnum.askOnDiscover,
      PutIntegrationDomainPolicyRequestRoutingModeEnum.forceBrowser =>
        IntegrationDomainPolicyRoutingModeEnum.forceBrowser,
      PutIntegrationDomainPolicyRequestRoutingModeEnum.digitalOnly =>
        IntegrationDomainPolicyRoutingModeEnum.digitalOnly,
    };
    return _ok(
      IntegrationDomainPolicy(
        id: 'pol_${putIntegrationDomainPolicyRequest.domain}',
        domain: putIntegrationDomainPolicyRequest.domain,
        routingMode: mode,
      ),
      '/api/v1/integrations/policies',
    );
  }

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

List<IntegrationTemplate> _seededTop20() => <IntegrationTemplate>[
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
    ];

List<KnownConnectorDirectoryEntry> _seededDir() =>
    <KnownConnectorDirectoryEntry>[
      KnownConnectorDirectoryEntry(
        id: 'dir_github',
        domain: 'github.com',
        vendorName: 'GitHub',
        connectorKind: 'mcp',
        endpointUrl: 'https://api.githubcopilot.com/mcp',
        trustTier: 'verified_vendor',
      ),
    ];

List<IntegrationDomainPolicy> _seededPolicies() => <IntegrationDomainPolicy>[
      IntegrationDomainPolicy(
        id: 'pol_1',
        domain: 'erp.acme.test',
        routingMode: IntegrationDomainPolicyRoutingModeEnum.askOnDiscover,
        reason: 'Require consent on ERP discovery',
      ),
    ];

ShellPermissions _ownerPerms() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <String>[
          'mcp_server:read',
          'mcp_server:write',
          'integration_policy:read',
          'integration_policy:write',
          'integration_policy:admin',
        ],
      },
    );

ShellPermissions _viewerPerms() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <String>[
          'mcp_server:read',
          'integration_policy:read',
        ],
      },
    );

Future<void> _pumpIntegrations(
  WidgetTester tester, {
  required _FakeIntegrationsMcpApi api,
  required ShellPermissions perms,
}) async {
  tester.view.physicalSize = const Size(1280, 2200);
  tester.view.devicePixelRatio = 1.0;
  addTearDown(() {
    tester.view.resetPhysicalSize();
    tester.view.resetDevicePixelRatio();
  });

  await tester.pumpWidget(
    ProviderScope(
      key: UniqueKey(),
      overrides: [
        integrationsMcpApiProvider.overrideWithValue(api),
        shellPermissionsProvider.overrideWith((ref) async => perms),
      ],
      child: MaterialApp(
        theme: HugoTheme.dark(),
        home: const Scaffold(body: IntegrationsScreen()),
      ),
    ),
  );
}

void main() {
  testWidgets(
    'CAP-INTEGRATIONS-FL AC1 renders all 5 states, exercises all 7 S37 clickables, Origin Verified vs Untrusted badges, and Browser Forced (CR-007)',
    (WidgetTester tester) async {
      final completer = Completer<ListTop20Integrations200Response>();
      await _pumpIntegrations(
        tester,
        api: _FakeIntegrationsMcpApi(
          top20Completer: completer,
          directory: _seededDir(),
          policies: _seededPolicies(),
        ),
        perms: _ownerPerms(),
      );
      await tester.pump();
      expect(find.byKey(const Key('screen-state-loading')), findsOneWidget);
      completer.complete(
        ListTop20Integrations200Response(items: _seededTop20()),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);

      // Empty
      await _pumpIntegrations(
        tester,
        api: _FakeIntegrationsMcpApi(),
        perms: _ownerPerms(),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-empty')), findsOneWidget);

      // Error
      await _pumpIntegrations(
        tester,
        api: _FakeIntegrationsMcpApi(failWith: StateError('500')),
        perms: _ownerPerms(),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-error')), findsOneWidget);

      // Offline
      await _pumpIntegrations(
        tester,
        api: _FakeIntegrationsMcpApi(failWith: const SocketException('offline')),
        perms: _ownerPerms(),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);

      // Ready + all 7 S37 clickables
      final api = _FakeIntegrationsMcpApi(
        top20: _seededTop20(),
        directory: _seededDir(),
        policies: _seededPolicies(),
      );
      await _pumpIntegrations(tester, api: api, perms: _ownerPerms());
      await tester.pumpAndSettle();

      // 1 & 2: Top 20 card + connect button
      await tester.tap(
        find.byKey(const ValueKey<String>('integration-top20-card-slack')),
      );
      await tester.pumpAndSettle();
      expect(
        find.byKey(const ValueKey<String>('integration-setup-drawer')),
        findsOneWidget,
      );
      await tester.tap(
        find.byKey(const ValueKey<String>('integration-connect-btn-slack')),
      );
      await tester.pumpAndSettle();
      expect(find.text('Connected'), findsOneWidget);
      expect(api.lastCreateMcpBody?['source'], equals('catalog:slack'));
      expect(api.lastCreateMcpBody?['connector_id'], equals('slack'));
      expect(api.lastOAuthServerId, equals('mcp_created_1'));

      // 3 & 4: discovery input + discover button -> Origin Verified & Untrusted badges
      await tester.enterText(
        find.byKey(const ValueKey<String>('integration-discover-input')),
        'linear.app',
      );
      await tester.tap(
        find.byKey(const ValueKey<String>('integration-discover-btn')),
      );
      await tester.pumpAndSettle();
      expect(find.text('Origin Verified'), findsOneWidget);
      expect(find.text('Untrusted'), findsOneWidget);

      // 5: consent approve
      await tester.tap(
        find.byKey(
          const ValueKey<String>('integration-consent-approve-disc_verified_1'),
        ),
      );
      await tester.pumpAndSettle();
      expect(find.textContaining('Approved connector linear.app'), findsOneWidget);

      // 6: consent deny & force browser -> Browser Forced (CR-007)
      await tester.tap(
        find.byKey(
          const ValueKey<String>(
            'integration-consent-force-browser-legacy.linear.app',
          ),
        ),
      );
      await tester.pumpAndSettle();
      expect(find.text('Browser Forced (CR-007)'), findsOneWidget);

      // 7: cycle per-domain routing policy mode -> ask_on_discover -> force_browser
      await tester.tap(
        find.byKey(
          const ValueKey<String>('integration-policy-mode-erp.acme.test'),
        ),
      );
      await tester.pumpAndSettle();
      expect(find.text('Browser Forced (CR-007)'), findsNWidgets(2));
    },
  );

  testWidgets(
    'CAP-INTEGRATIONS-FL AC2 hides policy admin and connect controls without integration_policy:admin or mcp_server:write',
    (WidgetTester tester) async {
      final api = _FakeIntegrationsMcpApi(
        top20: _seededTop20(),
        directory: _seededDir(),
        policies: _seededPolicies(),
      );
      await _pumpIntegrations(tester, api: api, perms: _viewerPerms());
      await tester.pumpAndSettle();

      expect(
        find.byKey(const ValueKey<String>('integration-connect-btn-slack')),
        findsNothing,
      );
      expect(
        find.byKey(const ValueKey<String>('integration-discover-btn')),
        findsNothing,
      );
      expect(
        find.byKey(
          const ValueKey<String>('integration-policy-mode-erp.acme.test'),
        ),
        findsNothing,
      );
    },
  );

  test(
    'CAP-INTEGRATIONS-FL AC3 verifies feature isolation and NFR compliance',
    () {
      final dir = Directory('lib/features/integrations');
      final files = dir
          .listSync(recursive: true)
          .whereType<File>()
          .where((f) => f.path.endsWith('.dart'))
          .toList();
      expect(files, isNotEmpty);
      final forbidden = RegExp(
        r'(\brole\s*==|\bisAdmin\b|\bisOwner\b|factory\s+\w+\.fromJson|package:http/|Dio\s*\(|features/(?!integrations/))',
      );
      for (final file in files) {
        expect(forbidden.hasMatch(file.readAsStringSync()), isFalse);
      }
    },
  );
}
