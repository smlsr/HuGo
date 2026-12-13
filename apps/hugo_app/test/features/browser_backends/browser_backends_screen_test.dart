// Ticket: CAP-BRW-FL
import 'dart:async';
import 'dart:io';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/data/repos/bot_repository.dart';
import 'package:hugo_app/data/repos/repo_result.dart';
import 'package:hugo_app/features/browser_backends/browser_backends.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

class _FakeBrowserApi implements BrowserApi {
  _FakeBrowserApi({
    List<BrowserBackend>? initialBackends,
    this.listCompleter,
    this.failWith,
  }) : backends = List<BrowserBackend>.from(initialBackends ?? <BrowserBackend>[]);

  final List<BrowserBackend> backends;
  final Completer<ListBrowserBackends200Response>? listCompleter;
  Object? failWith;
  int policyVersion = 1;
  String? lastSubmittedSecret;
  CreateBrowserBackendRequest? lastCreateRequest;
  String? lastPutBotId;
  PutBrowserRoutingRequest? lastPutRoutingRequest;
  Future<BrowserRoutingPolicy> Function(String botId)? botRoutingHandler;
  Future<BrowserRoutingPolicy> Function(
    String botId,
    PutBrowserRoutingRequest req,
  )? putBotRoutingHandler;
  Completer<BrowserBackend>? createBackendCompleter;

  Response<T> _ok<T>(T data, String path) => Response<T>(
        data: data,
        statusCode: 200,
        requestOptions: RequestOptions(path: path),
      );

  @override
  Future<Response<ListBrowserBackends200Response>> listBrowserBackends({
    String? cursor,
    int? limit = 50,
    BrowserBackendKind? kind,
    BrowserRunsOn? runsOn,
    BrowserBackendHealthState? health,
    bool? enabled,
    String? name,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    if (listCompleter != null) {
      return _ok(await listCompleter!.future, '/api/v1/browser/backends');
    }
    if (failWith != null) throw failWith!;
    return _ok(
      ListBrowserBackends200Response(items: List<BrowserBackend>.from(backends)),
      '/api/v1/browser/backends',
    );
  }

  @override
  Future<Response<BrowserBackend>> createBrowserBackend({
    required CreateBrowserBackendRequest createBrowserBackendRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    lastCreateRequest = createBrowserBackendRequest;
    lastSubmittedSecret = createBrowserBackendRequest.secret;
    if (createBackendCompleter != null) {
      final created = await createBackendCompleter!.future;
      if (!backends.any((b) => b.id == created.id)) {
        backends.add(created);
      }
      return _ok(created, '/api/v1/browser/backends');
    }
    final now = DateTime.utc(2026, 12, 12, 12, 0);
    final created = BrowserBackend(
      id: 'brw_${backends.length + 1}',
      name: createBrowserBackendRequest.name,
      kind: createBrowserBackendRequest.kind,
      tier: BrowserTier.tier3CloudStealth,
      runsOn: createBrowserBackendRequest.runsOn ?? BrowserRunsOn.cloud,
      enabled: true,
      endpointUrl: createBrowserBackendRequest.endpointUrl,
      credentialSource: createBrowserBackendRequest.credentialSource ??
          BrowserCredentialSource.byok,
      hasSecret: createBrowserBackendRequest.secret != null &&
          createBrowserBackendRequest.secret!.isNotEmpty,
      health: BrowserBackendHealthState.healthy,
      version: 1,
      createdAt: now,
      updatedAt: now,
    );
    backends.add(created);
    return _ok(created, '/api/v1/browser/backends');
  }

  @override
  Future<Response<BrowserBackend>> updateBrowserBackend({
    required String backendId,
    required UpdateBrowserBackendRequest updateBrowserBackendRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final idx = backends.indexWhere((b) => b.id == backendId);
    final updated = backends[idx].copyWith(
      enabled: updateBrowserBackendRequest.enabled ?? backends[idx].enabled,
      version: backends[idx].version + 1,
    );
    backends[idx] = updated;
    return _ok(updated, '/api/v1/browser/backends/$backendId');
  }

  @override
  Future<Response<BrowserBackendTestResult>> testBrowserBackend({
    required String backendId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final b = backends.firstWhere((item) => item.id == backendId);
    return _ok(
      BrowserBackendTestResult(
        backendId: b.id,
        kind: b.kind,
        ok: true,
        health: BrowserBackendHealthState.healthy,
        latencyMs: 42,
        message: 'MCP ping ok',
        checkedAt: DateTime.utc(2026, 12, 12, 12, 5),
      ),
      '/api/v1/browser/backends/$backendId/test',
    );
  }

  BrowserRoutingPolicy _policy(BrowserRoutingPolicyScopeEnum scope, String? botId) {
    return BrowserRoutingPolicy(
      id: 'pol_${scope.value}',
      scope: scope,
      botId: botId,
      mode: BrowserRoutingMode.auto,
      offlineFallback: BrowserOfflineFallback.queueAndNotify,
      snapshotFirst: true,
      screenshotMode: BrowserScreenshotMode.onDemand,
      rules: <BrowserRoutingRule>[
        BrowserRoutingRule(
          id: 'rule-corp',
          priority: 10,
          domainPattern: '*.corp.acme.test',
          mode: BrowserRoutingMode.localOnly,
          offlineFallback: BrowserOfflineFallback.queueAndNotify,
          locked: true,
        ),
      ],
      version: policyVersion,
      updatedAt: DateTime.utc(2026, 12, 12, 12, 0),
    );
  }

  @override
  Future<Response<BrowserRoutingPolicy>> getOrgBrowserRouting({
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    return _ok(
      _policy(BrowserRoutingPolicyScopeEnum.org, null),
      '/api/v1/browser/routing',
    );
  }

  @override
  Future<Response<BrowserRoutingPolicy>> getBotBrowserRouting({
    required String botId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    if (botRoutingHandler != null) {
      return _ok(
        await botRoutingHandler!(botId),
        '/api/v1/bots/$botId/browser/routing',
      );
    }
    return _ok(
      _policy(BrowserRoutingPolicyScopeEnum.bot, botId),
      '/api/v1/bots/$botId/browser/routing',
    );
  }

  @override
  Future<Response<BrowserRoutingPolicy>> putOrgBrowserRouting({
    required PutBrowserRoutingRequest putBrowserRoutingRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    lastPutBotId = null;
    lastPutRoutingRequest = putBrowserRoutingRequest;
    policyVersion++;
    return _ok(
      _policy(BrowserRoutingPolicyScopeEnum.org, null).copyWith(
        mode: putBrowserRoutingRequest.mode,
        offlineFallback: putBrowserRoutingRequest.offlineFallback,
        rules: putBrowserRoutingRequest.rules ?? const <BrowserRoutingRule>[],
        version: policyVersion,
      ),
      '/api/v1/browser/routing',
    );
  }

  @override
  Future<Response<BrowserRoutingPolicy>> putBotBrowserRouting({
    required String botId,
    required PutBrowserRoutingRequest putBrowserRoutingRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    lastPutBotId = botId;
    lastPutRoutingRequest = putBrowserRoutingRequest;
    if (putBotRoutingHandler != null) {
      return _ok(
        await putBotRoutingHandler!(botId, putBrowserRoutingRequest),
        '/api/v1/bots/$botId/browser/routing',
      );
    }
    policyVersion++;
    return _ok(
      _policy(BrowserRoutingPolicyScopeEnum.bot, botId).copyWith(
        mode: putBrowserRoutingRequest.mode,
        offlineFallback: putBrowserRoutingRequest.offlineFallback,
        rules: putBrowserRoutingRequest.rules ?? const <BrowserRoutingRule>[],
        version: policyVersion,
      ),
      '/api/v1/bots/$botId/browser/routing',
    );
  }

  @override
  Future<Response<BrowserRoutingPreviewResponse>> previewBrowserRouting({
    required BrowserRoutingPreviewRequest browserRoutingPreviewRequest,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    return _ok(
      BrowserRoutingPreviewResponse(
        tier: BrowserTier.tier2LocalPortal,
        mode: BrowserRoutingMode.localOnly,
        backendKind: BrowserBackendKind.playwrightPersistentMcp,
        runsOn: BrowserRunsOn.host,
        offlineAction: BrowserOfflineFallback.queueAndNotify,
        locked: true,
        snapshotFirst: true,
        screenshotMode: BrowserScreenshotMode.onDemand,
        reason: 'Matched *.corp.acme.test VPN non-downgrade rule',
      ),
      '/api/v1/browser/routing/preview',
    );
  }

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

List<BrowserBackend> _seededBackends() {
  final now = DateTime.utc(2026, 12, 12, 11, 0);
  return <BrowserBackend>[
    BrowserBackend(
      id: 'brw_pw_local',
      name: 'Local Persistent Playwright',
      kind: BrowserBackendKind.playwrightPersistentMcp,
      tier: BrowserTier.tier2LocalPortal,
      runsOn: BrowserRunsOn.host,
      enabled: true,
      credentialSource: BrowserCredentialSource.none,
      hasSecret: false,
      health: BrowserBackendHealthState.healthy,
      version: 1,
      createdAt: now,
      updatedAt: now,
    ),
    BrowserBackend(
      id: 'brw_cloud_stealth',
      name: 'Browserbase Cloud',
      kind: BrowserBackendKind.browserbaseMcp,
      tier: BrowserTier.tier3CloudStealth,
      runsOn: BrowserRunsOn.cloud,
      enabled: true,
      credentialSource: BrowserCredentialSource.byok,
      hasSecret: true,
      health: BrowserBackendHealthState.degraded,
      version: 1,
      createdAt: now,
      updatedAt: now,
    ),
  ];
}

ShellPermissions _ownerPerms() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <String>[
          'browser_backend:read',
          'browser_backend:write',
          'browser_backend:admin',
          'browser_routing:read',
          'browser_routing:write',
          'browser_routing:admin',
        ],
      },
    );

ShellPermissions _viewerPerms() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <String>[
          'browser_backend:read',
          'browser_routing:read',
        ],
      },
    );

const String _kAtlasBotUlid = '01J00000000000000000000001';

Future<void> _pumpBrowserScreen(
  WidgetTester tester, {
  required _FakeBrowserApi api,
  required ShellPermissions perms,
  List<Bot>? bots,
}) async {
  tester.view.physicalSize = const Size(1280, 2400);
  tester.view.devicePixelRatio = 1.0;
  addTearDown(() {
    tester.view.resetPhysicalSize();
    tester.view.resetDevicePixelRatio();
  });

  final seededBots = bots ??
      <Bot>[
        Bot(id: _kAtlasBotUlid, name: 'Atlas'),
      ];

  await tester.pumpWidget(
    ProviderScope(
      key: UniqueKey(),
      overrides: [
        browserApiProvider.overrideWithValue(api),
        shellPermissionsProvider.overrideWith((ref) async => perms),
        botsSnapshotProvider.overrideWith(
          (ref) => Stream<CachedSnapshot<List<Bot>>>.value(
            CachedSnapshot<List<Bot>>(
              data: seededBots,
              source: DataSource.network,
            ),
          ),
        ),
      ],
      child: MaterialApp(
        theme: HugoTheme.dark(),
        home: const Scaffold(body: BrowserBackendsScreen()),
      ),
    ),
  );
}

void main() {
  testWidgets(
    'CAP-BRW-FL AC1 renders all 5 states with text status labels and zero plaintext BYOK secrets',
    (WidgetTester tester) async {
      final completer = Completer<ListBrowserBackends200Response>();
      await _pumpBrowserScreen(
        tester,
        api: _FakeBrowserApi(listCompleter: completer),
        perms: _ownerPerms(),
      );
      await tester.pump();
      expect(find.byKey(const Key('screen-state-loading')), findsOneWidget);
      completer.complete(
        ListBrowserBackends200Response(items: _seededBackends()),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);
      expect(find.text('Healthy'), findsOneWidget);
      expect(find.text('Degraded'), findsOneWidget);
      expect(find.textContaining('Secret stored (metadata only)'), findsOneWidget);

      // Empty
      await _pumpBrowserScreen(
        tester,
        api: _FakeBrowserApi(initialBackends: const <BrowserBackend>[]),
        perms: _ownerPerms(),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-empty')), findsOneWidget);

      // Error
      await _pumpBrowserScreen(
        tester,
        api: _FakeBrowserApi(failWith: StateError('500 error')),
        perms: _ownerPerms(),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-error')), findsOneWidget);

      // Offline
      await _pumpBrowserScreen(
        tester,
        api: _FakeBrowserApi(failWith: const SocketException('offline')),
        perms: _ownerPerms(),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);
    },
  );

  testWidgets(
    'CAP-BRW-FL AC2 exercises all 11 S34 widget keys, clears BYOK secret after save, strips locked org rules on bot save, and blocks local_only + fallback_cloud_stealth',
    (WidgetTester tester) async {
      final api = _FakeBrowserApi(initialBackends: _seededBackends());
      await _pumpBrowserScreen(tester, api: api, perms: _ownerPerms());
      await tester.pumpAndSettle();

      // 1 & 2: browser-backend-add & browser-backend-save (secret obscured + cleared; select byok explicitly)
      await tester.tap(find.byKey(const ValueKey<String>('browser-backend-add')));
      await tester.pumpAndSettle();
      await tester.tap(
        find.byKey(const ValueKey<String>('browser-cred-source-byok')),
      );
      await tester.pumpAndSettle();
      await tester.enterText(
        find.byKey(const ValueKey<String>('browser-backend-name-input')),
        'Kernel Stealth',
      );
      const secretText = 'sk_live_never_render_me';
      await tester.enterText(
        find.byKey(const ValueKey<String>('browser-backend-secret-input')),
        secretText,
      );
      await tester.tap(find.byKey(const ValueKey<String>('browser-backend-save')));
      await tester.pumpAndSettle();
      expect(api.lastSubmittedSecret, equals(secretText));
      expect(
        api.lastCreateRequest?.credentialSource,
        equals(BrowserCredentialSource.byok),
      );
      expect(find.textContaining(secretText), findsNothing);
      expect(find.textContaining('Kernel Stealth'), findsWidgets);

      // 3: browser-backend-toggle
      await tester.tap(
        find.byKey(const ValueKey<String>('browser-backend-toggle')),
      );
      await tester.pumpAndSettle();
      expect(find.textContaining('is now Disabled'), findsOneWidget);

      // 4: browser-backend-test
      await tester.tap(find.byKey(const ValueKey<String>('browser-backend-test')));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey<String>('browser-test-result')), findsOneWidget);
      expect(find.textContaining('42 ms'), findsWidgets);

      // 5 & 6: devtools-optin-toggle calls BrowserApi; devtools-revoke-tabs is disabled host-local per D-047
      await tester.tap(
        find.byKey(const ValueKey<String>('devtools-optin-toggle')),
      );
      await tester.pumpAndSettle();
      expect(find.text('Org enabled'), findsOneWidget);
      expect(
        find.byKey(const ValueKey<String>('devtools-revoke-tabs')),
        findsOneWidget,
      );
      final revokeBtn = tester.widget<HugoButton>(
        find.byKey(const ValueKey<String>('devtools-revoke-tabs')),
      );
      expect(revokeBtn.onPressed, isNull);

      // 7 & 8: routing-scope-pick selects real ULID bot; selecting fallback_cloud_stealth then switching to local_only auto-resets offlineFallback to fail_host_offline
      await tester.tap(find.byKey(const ValueKey<String>('routing-scope-pick')));
      await tester.pumpAndSettle();
      expect(find.text('Bot: Atlas ($_kAtlasBotUlid)'), findsOneWidget);
      await tester.tap(
        find.byKey(
          const ValueKey<String>(
            'routing-offline-fallback-fallback_cloud_stealth',
          ),
        ),
      );
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey<String>('routing-mode-pick')));
      await tester.pumpAndSettle();
      expect(find.text('Mode: local_only'), findsOneWidget);

      // 9: routing-rule-add — VPN non-downgrade validation rejects local_only + fallback_cloud_stealth
      await tester.enterText(
        find.byKey(const ValueKey<String>('routing-rule-domain-input')),
        '*.vpn.acme.test',
      );
      await tester.tap(
        find.byKey(const ValueKey<String>('new-rule-offline-fallback_cloud_stealth')),
      );
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey<String>('routing-rule-add')));
      await tester.pumpAndSettle();
      expect(find.textContaining('VPN non-downgrade violation'), findsOneWidget);

      // Fix offline action -> succeeds (and omits id; strips locked org rules on bot save)
      await tester.tap(
        find.byKey(const ValueKey<String>('new-rule-offline-queue_and_notify')),
      );
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey<String>('routing-rule-add')));
      await tester.pumpAndSettle();
      expect(find.text('#20 *.vpn.acme.test'), findsOneWidget);

      // 10: routing-rule-save -> sends real ULID, omits rule id, strips locked org rule, uses fail_host_offline
      await tester.tap(find.byKey(const ValueKey<String>('routing-rule-save')));
      await tester.pumpAndSettle();
      expect(find.textContaining('Saved routing policy'), findsOneWidget);
      expect(api.lastPutBotId, equals(_kAtlasBotUlid));
      expect(
        api.lastPutRoutingRequest?.offlineFallback,
        equals(BrowserOfflineFallback.failHostOffline),
      );
      final sentRules = api.lastPutRoutingRequest?.rules ?? const <BrowserRoutingRule>[];
      expect(sentRules.length, equals(1));
      expect(sentRules.single.id, isNull);
      expect(sentRules.single.locked, isNull);
      expect(sentRules.single.domainPattern, equals('*.vpn.acme.test'));

      // 11: routing-preview-run
      await tester.tap(find.byKey(const ValueKey<String>('routing-preview-run')));
      await tester.pumpAndSettle();
      expect(
        find.byKey(const ValueKey<String>('routing-preview-result')),
        findsOneWidget,
      );
      expect(
        find.textContaining('playwright-persistent-mcp'),
        findsWidgets,
      );
    },
  );

  testWidgets(
    'CAP-BRW-FL AC3 hides write and admin controls including browser-backend-test for viewer permission set',
    (WidgetTester tester) async {
      final api = _FakeBrowserApi(initialBackends: _seededBackends());
      await _pumpBrowserScreen(tester, api: api, perms: _viewerPerms());
      await tester.pumpAndSettle();

      expect(find.byKey(const ValueKey<String>('browser-backend-add')), findsNothing);
      expect(
        find.byKey(const ValueKey<String>('browser-backend-toggle')),
        findsNothing,
      );
      expect(
        find.byKey(const ValueKey<String>('browser-backend-test')),
        findsNothing,
      );
      expect(
        find.byKey(const ValueKey<String>('devtools-optin-toggle')),
        findsNothing,
      );
      expect(
        find.byKey(const ValueKey<String>('routing-rule-add')),
        findsNothing,
      );
      expect(
        find.byKey(const ValueKey<String>('routing-rule-save')),
        findsNothing,
      );
      // Read-only route preview remains available with browser_routing:read.
      expect(
        find.byKey(const ValueKey<String>('routing-preview-run')),
        findsOneWidget,
      );
    },
  );

  testWidgets(
    'CAP-BRW-FL AC4 ProviderLiveViewPane takes over when liveViewUrl is initially null, gates on sign_in:write, supports handback, and completes signin-finish',
    (WidgetTester tester) async {
      String? openedUrl;
      var handedBack = false;
      var finished = false;
      final req = SignInRequest(
        id: 'si_live_1',
        site: 'sso.acme.test',
        status: 'pending',
        handoffMode: SignInRequestHandoffModeEnum.providerLiveView,
        backendKind: SignInRequestBackendKindEnum.browserbaseMcp,
        liveViewUrl: null,
      );

      final signInWriterPerms = ShellPermissions.fromPayload(
        const <String, Object?>{
          'permissions': <String>['sign_in:read', 'sign_in:write'],
        },
      );

      await tester.pumpWidget(
        ProviderScope(
          key: UniqueKey(),
          overrides: [
            shellPermissionsProvider.overrideWith((ref) async => signInWriterPerms),
          ],
          child: MaterialApp(
            theme: HugoTheme.dark(),
            home: Scaffold(
              body: ProviderLiveViewPane(
                signInRequest: req,
                onOpenLiveViewUrl: (String u) => openedUrl = u,
                onTakeOver: (SignInRequest r) async => r.copyWith(
                  status: 'taken_over',
                  liveViewUrl:
                      'https://live.browserbase.example/session/signed-token',
                ),
                onHandBack: () => handedBack = true,
                onFinish: (SignInRequest r) async {
                  finished = true;
                  return r.copyWith(status: 'finished');
                },
              ),
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();

      await tester.tap(find.byKey(const ValueKey<String>('screen-takeover')));
      await tester.pumpAndSettle();
      expect(
        openedUrl,
        equals('https://live.browserbase.example/session/signed-token'),
      );
      expect(find.text('Taken over'), findsOneWidget);

      await tester.tap(find.byKey(const ValueKey<String>('screen-handback')));
      await tester.pumpAndSettle();
      expect(handedBack, isTrue);

      await tester.tap(find.byKey(const ValueKey<String>('signin-finish')));
      await tester.pumpAndSettle();
      expect(finished, isTrue);
      expect(find.text('Completed'), findsOneWidget);
      expect(find.textContaining('Sign-in finished cleanly'), findsOneWidget);

      // Without sign_in:write, takeover/handback/finish controls are hidden.
      final signInViewerPerms = ShellPermissions.fromPayload(
        const <String, Object?>{
          'permissions': <String>['sign_in:read'],
        },
      );
      await tester.pumpWidget(
        ProviderScope(
          key: UniqueKey(),
          overrides: [
            shellPermissionsProvider.overrideWith((ref) async => signInViewerPerms),
          ],
          child: MaterialApp(
            theme: HugoTheme.dark(),
            home: Scaffold(
              body: ProviderLiveViewPane(signInRequest: req),
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey<String>('screen-takeover')), findsNothing);
      expect(find.byKey(const ValueKey<String>('screen-handback')), findsNothing);
      expect(find.byKey(const ValueKey<String>('signin-finish')), findsNothing);
    },
  );

  testWidgets(
    'CAP-BRW-FL AC6 renders add-backend form from empty state and supports vault_ref secretRef',
    (WidgetTester tester) async {
      final api = _FakeBrowserApi(initialBackends: const <BrowserBackend>[]);
      await _pumpBrowserScreen(tester, api: api, perms: _ownerPerms());
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-empty')), findsOneWidget);

      await tester.tap(find.byKey(const ValueKey<String>('browser-backend-add')));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey<String>('browser-backend-form')), findsOneWidget);

      await tester.tap(
        find.byKey(const ValueKey<String>('browser-cred-source-vault_ref')),
      );
      await tester.pumpAndSettle();
      await tester.enterText(
        find.byKey(const ValueKey<String>('browser-backend-name-input')),
        'Vault Stealth',
      );
      await tester.enterText(
        find.byKey(const ValueKey<String>('browser-backend-secret-ref-input')),
        'vault://secrets/browserbase-prod',
      );
      await tester.tap(find.byKey(const ValueKey<String>('browser-backend-save')));
      await tester.pumpAndSettle();
      expect(
        api.lastCreateRequest?.credentialSource,
        equals(BrowserCredentialSource.vaultRef),
      );
      expect(
        api.lastCreateRequest?.secretRef,
        equals('vault://secrets/browserbase-prod'),
      );
    },
  );

  testWidgets(
    'CAP-BRW-FL AC7 validates scheme/IPv6 private patterns, partitions bot save rules, guards setRoutingScope races, and handles 202 queued finish',
    (WidgetTester tester) async {
      // 1. Scheme & IPv6 loopback/private/IPv4-mapped patterns reject fallback_cloud_stealth
      for (final pattern in const <String>[
        'https://internal.corp/admin',
        'http://127.0.0.1:8080/login',
        'https://[::1]:8443/app',
        '::1',
        '0:0:0:0:0:0:0:1',
        '[fd12::1]:9000',
        'fc00::1',
        'fe80::1',
        '::ffff:127.0.0.1',
        '::ffff:10.0.0.5',
        'http://localhost:3000',
      ]) {
        expect(
          validateBrowserRoutingRule(
            domainPattern: pattern,
            mode: BrowserRoutingMode.auto,
            offlineFallback: BrowserOfflineFallback.fallbackCloudStealth,
          ),
          isNotNull,
          reason: '$pattern should be rejected with fallback_cloud_stealth',
        );
      }
      expect(
        validateBrowserRoutingRule(
          domainPattern: 'https://example.com/app',
          mode: BrowserRoutingMode.auto,
          offlineFallback: BrowserOfflineFallback.fallbackCloudStealth,
        ),
        isNull,
      );

      // 2 & 3. Bot save partitions locked org rules vs editable bot rules + setRoutingScope race guard
      final now = DateTime.utc(2026, 12, 12, 12, 0);
      final slowBotACompleter = Completer<BrowserRoutingPolicy>();
      final lockedOrgRule = BrowserRoutingRule(
        id: '01J00000000000000000000099',
        priority: 10,
        domainPattern: '*.corp.acme.test',
        mode: BrowserRoutingMode.localOnly,
        offlineFallback: BrowserOfflineFallback.failHostOffline,
        locked: true,
      );
      final unlockedOrgRule = BrowserRoutingRule(
        id: '01J00000000000000000000098',
        priority: 20,
        domainPattern: 'docs.acme.test',
        mode: BrowserRoutingMode.auto,
        offlineFallback: BrowserOfflineFallback.queueAndNotify,
        locked: false,
      );
      final api = _FakeBrowserApi(initialBackends: _seededBackends());
      api.botRoutingHandler = (String botId) async {
        if (botId == '01J0000000000000000000000A') {
          return slowBotACompleter.future;
        }
        return BrowserRoutingPolicy(
          id: 'pol_$botId',
          scope: BrowserRoutingPolicyScopeEnum.bot,
          botId: botId,
          inheritsOrgDefault: true,
          mode: BrowserRoutingMode.auto,
          offlineFallback: BrowserOfflineFallback.queueAndNotify,
          snapshotFirst: true,
          screenshotMode: BrowserScreenshotMode.onDemand,
          rules: <BrowserRoutingRule>[lockedOrgRule, unlockedOrgRule],
          version: 0,
          updatedAt: now,
        );
      };
      api.putBotRoutingHandler = (String botId, PutBrowserRoutingRequest req) async {
        return BrowserRoutingPolicy(
          id: 'pol_$botId',
          scope: BrowserRoutingPolicyScopeEnum.bot,
          botId: botId,
          inheritsOrgDefault: false,
          mode: req.mode,
          offlineFallback: req.offlineFallback,
          snapshotFirst: req.snapshotFirst ?? true,
          screenshotMode: req.screenshotMode ?? BrowserScreenshotMode.onDemand,
          // Backend returns merged locked org rule + saved editable bot rules
          rules: <BrowserRoutingRule>[
            lockedOrgRule,
            ...(req.rules ?? const <BrowserRoutingRule>[]),
          ],
          version: 1,
          updatedAt: now,
        );
      };

      final container = ProviderContainer(
        overrides: [
          browserApiProvider.overrideWithValue(api),
        ],
      );
      addTearDown(container.dispose);
      final notifier = container.read(browserBackendsControllerProvider.notifier);

      // Start slow botA scope load, then immediately switch to botB before botA finishes
      final loadAFuture = notifier.setRoutingScope('01J0000000000000000000000A');
      await notifier.setRoutingScope('01J0000000000000000000000B');

      // Now complete stale botA load -> must NOT overwrite botB!
      slowBotACompleter.complete(
        BrowserRoutingPolicy(
          id: 'pol_stale_A',
          scope: BrowserRoutingPolicyScopeEnum.bot,
          botId: '01J0000000000000000000000A',
          inheritsOrgDefault: false,
          mode: BrowserRoutingMode.cloudStealth,
          offlineFallback: BrowserOfflineFallback.fallbackCloudStealth,
          snapshotFirst: true,
          screenshotMode: BrowserScreenshotMode.onDemand,
          rules: const <BrowserRoutingRule>[],
          version: 9,
          updatedAt: now,
        ),
      );
      await loadAFuture;

      var s = container.read(browserBackendsControllerProvider);
      expect(s.routingScopeBotId, equals('01J0000000000000000000000B'));
      expect(s.policy?.botId, equals('01J0000000000000000000000B'));
      expect(s.inheritedOrgRules.length, equals(2)); // locked + unlocked while inheriting org default

      // Add a bot rule and save -> inheritsOrgDefault becomes false; unlocked org rule dropped, locked org rule stays in inheritedOrgRules, editable bot rule stays in draftRules
      expect(
        notifier.addDraftRule(
          domainPattern: 'billing.example.com',
          mode: BrowserRoutingMode.auto,
          offlineFallback: BrowserOfflineFallback.queueAndNotify,
        ),
        isTrue,
      );
      await notifier.saveRoutingPolicy();
      s = container.read(browserBackendsControllerProvider);
      expect(s.inheritedOrgRules.map((r) => r.domainPattern), equals(<String>['*.corp.acme.test']));
      expect(s.draftRules.map((r) => r.domainPattern), equals(<String>['billing.example.com']));

      // 4. ProviderLiveViewPane 202 queued finish (status: 'finished' + queued: true) clears takeover and reports queued status
      final queuedReq = SignInRequest(
        id: 'si_queued_1',
        site: 'erp.acme.test',
        status: 'pending',
        handoffMode: SignInRequestHandoffModeEnum.providerLiveView,
        backendKind: SignInRequestBackendKindEnum.browserbaseMcp,
      );
      final signInWriterPerms = ShellPermissions.fromPayload(
        const <String, Object?>{
          'permissions': <String>['sign_in:read', 'sign_in:write'],
        },
      );
      await tester.pumpWidget(
        ProviderScope(
          key: UniqueKey(),
          overrides: [
            shellPermissionsProvider.overrideWith((ref) async => signInWriterPerms),
          ],
          child: MaterialApp(
            theme: HugoTheme.dark(),
            home: Scaffold(
              body: ProviderLiveViewPane(
                signInRequest: queuedReq,
                onTakeOver: (SignInRequest r) async => r.copyWith(
                  status: 'taken_over',
                  liveViewUrl: 'https://live.browserbase.example/session/q1',
                ),
                onFinish: (SignInRequest r) async => r.copyWith(
                  status: 'finished',
                  queued: true,
                ),
              ),
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();

      await tester.tap(find.byKey(const ValueKey<String>('screen-takeover')));
      await tester.pumpAndSettle();
      expect(find.text('Taken over'), findsOneWidget);

      await tester.tap(find.byKey(const ValueKey<String>('signin-finish')));
      await tester.pumpAndSettle();
      expect(find.text('Queued (202)'), findsOneWidget);
      expect(
        find.textContaining('Sign-in finish queued (202 Accepted)'),
        findsOneWidget,
      );
      final handbackBtn = tester.widget<HugoButton>(
        find.byKey(const ValueKey<String>('screen-handback')),
      );
      expect(handbackBtn.onPressed, isNull);
    },
  );

  test(
    'CAP-BRW-FL AC8 load() and setRoutingScope() never wedge isMutating during in-flight mutations',
    () async {
      final now = DateTime.utc(2026, 12, 12, 12, 0);
      final createCompleter = Completer<BrowserBackend>();
      final saveBotACompleter = Completer<BrowserRoutingPolicy>();
      final api = _FakeBrowserApi(initialBackends: _seededBackends());
      api.createBackendCompleter = createCompleter;
      api.putBotRoutingHandler = (String botId, PutBrowserRoutingRequest req) {
        if (botId == '01J0000000000000000000000A') {
          return saveBotACompleter.future;
        }
        return Future<BrowserRoutingPolicy>.value(
          BrowserRoutingPolicy(
            id: 'pol_$botId',
            scope: BrowserRoutingPolicyScopeEnum.bot,
            botId: botId,
            inheritsOrgDefault: false,
            mode: req.mode,
            offlineFallback: req.offlineFallback,
            snapshotFirst: true,
            screenshotMode: BrowserScreenshotMode.onDemand,
            rules: req.rules ?? const <BrowserRoutingRule>[],
            version: 1,
            updatedAt: now,
          ),
        );
      };

      final container = ProviderContainer(
        overrides: [
          browserApiProvider.overrideWithValue(api),
        ],
      );
      addTearDown(container.dispose);
      final notifier =
          container.read(browserBackendsControllerProvider.notifier);
      await notifier.load();

      // 1. Start in-flight createBackend(), then trigger load() and setRoutingScope().
      // Neither may abort createBackend or wedge isMutating: true.
      final createFuture = notifier.createBackend(
        name: 'Async Stealth',
        kind: BrowserBackendKind.browserbaseMcp,
        runsOn: BrowserRunsOn.cloud,
      );
      expect(container.read(browserBackendsControllerProvider).isMutating, isTrue);

      await notifier.load();
      await notifier.setRoutingScope('01J0000000000000000000000A');
      expect(container.read(browserBackendsControllerProvider).isMutating, isTrue);

      createCompleter.complete(
        BrowserBackend(
          id: 'brw_async_1',
          name: 'Async Stealth',
          kind: BrowserBackendKind.browserbaseMcp,
          tier: BrowserTier.tier3CloudStealth,
          runsOn: BrowserRunsOn.cloud,
          enabled: true,
          credentialSource: BrowserCredentialSource.none,
          hasSecret: false,
          health: BrowserBackendHealthState.healthy,
          version: 1,
          createdAt: now,
          updatedAt: now,
        ),
      );
      expect(await createFuture, isTrue);
      var s = container.read(browserBackendsControllerProvider);
      expect(s.isMutating, isFalse);
      expect(s.backends.any((b) => b.id == 'brw_async_1'), isTrue);

      // 2. Start in-flight saveRoutingPolicy() on botA, then switch scope to botB.
      // isMutating must clear immediately and stay false after stale botA save resolves.
      final saveAFuture = notifier.saveRoutingPolicy();
      expect(container.read(browserBackendsControllerProvider).isMutating, isTrue);

      await notifier.setRoutingScope('01J0000000000000000000000B');
      expect(container.read(browserBackendsControllerProvider).isMutating, isFalse);

      saveBotACompleter.complete(
        BrowserRoutingPolicy(
          id: 'pol_stale_save_A',
          scope: BrowserRoutingPolicyScopeEnum.bot,
          botId: '01J0000000000000000000000A',
          inheritsOrgDefault: false,
          mode: BrowserRoutingMode.cloudStealth,
          offlineFallback: BrowserOfflineFallback.fallbackCloudStealth,
          snapshotFirst: true,
          screenshotMode: BrowserScreenshotMode.onDemand,
          rules: const <BrowserRoutingRule>[],
          version: 99,
          updatedAt: now,
        ),
      );
      await saveAFuture;

      s = container.read(browserBackendsControllerProvider);
      expect(s.isMutating, isFalse);
      expect(s.routingScopeBotId, equals('01J0000000000000000000000B'));
      expect(s.policy?.botId, equals('01J0000000000000000000000B'));
    },
  );

  test(
    'CAP-BRW-FL AC9 deduplicates created backend by id across concurrent load() and setRoutingScope() in createBackend and toggleDevtoolsOrgAvailability',
    () async {
      final now = DateTime.utc(2026, 12, 12, 12, 0);
      final createCompleter = Completer<BrowserBackend>();
      final api = _FakeBrowserApi(
        initialBackends: _seededBackends()
            .where((b) => b.kind != BrowserBackendKind.chromeDevtoolsMcp)
            .toList(),
      );
      api.createBackendCompleter = createCompleter;

      final container = ProviderContainer(
        overrides: [
          browserApiProvider.overrideWithValue(api),
        ],
      );
      addTearDown(container.dispose);
      final notifier =
          container.read(browserBackendsControllerProvider.notifier);
      await notifier.load();

      // 1. createBackend(): concurrent load() + setRoutingScope() already fetches created id.
      final createdBackend = BrowserBackend(
        id: 'brw_concurrent_create',
        name: 'Concurrent Stealth',
        kind: BrowserBackendKind.browserbaseMcp,
        tier: BrowserTier.tier3CloudStealth,
        runsOn: BrowserRunsOn.cloud,
        enabled: true,
        credentialSource: BrowserCredentialSource.none,
        hasSecret: false,
        health: BrowserBackendHealthState.healthy,
        version: 1,
        createdAt: now,
        updatedAt: now,
      );
      final createFuture = notifier.createBackend(
        name: 'Concurrent Stealth',
        kind: BrowserBackendKind.browserbaseMcp,
        runsOn: BrowserRunsOn.cloud,
      );

      // Server has already persisted the backend before create response arrives.
      api.backends.add(createdBackend);
      await notifier.load();
      await notifier.setRoutingScope('01J0000000000000000000000A');
      expect(
        container
            .read(browserBackendsControllerProvider)
            .backends
            .where((b) => b.id == createdBackend.id)
            .length,
        equals(1),
      );

      createCompleter.complete(createdBackend.copyWith(version: 2));
      expect(await createFuture, isTrue);

      var s = container.read(browserBackendsControllerProvider);
      final matchingCreated =
          s.backends.where((b) => b.id == createdBackend.id).toList();
      expect(matchingCreated.length, equals(1));
      expect(matchingCreated.single.version, equals(2));
      expect(s.selectedBackendId, equals(createdBackend.id));

      // 2. toggleDevtoolsOrgAvailability(true) create branch: concurrent load() already fetches created id.
      final devtoolsCompleter = Completer<BrowserBackend>();
      api.createBackendCompleter = devtoolsCompleter;
      final createdDevtools = BrowserBackend(
        id: 'brw_devtools_concurrent',
        name: 'Local Chrome DevTools MCP',
        kind: BrowserBackendKind.chromeDevtoolsMcp,
        tier: BrowserTier.tier2LocalPortal,
        runsOn: BrowserRunsOn.host,
        enabled: true,
        credentialSource: BrowserCredentialSource.none,
        hasSecret: false,
        health: BrowserBackendHealthState.healthy,
        version: 1,
        createdAt: now,
        updatedAt: now,
      );

      final toggleFuture = notifier.toggleDevtoolsOrgAvailability();

      // Server has already persisted the Chrome DevTools backend before create response arrives.
      api.backends.add(createdDevtools);
      await notifier.load();
      expect(
        container
            .read(browserBackendsControllerProvider)
            .backends
            .where((b) => b.id == createdDevtools.id)
            .length,
        equals(1),
      );

      devtoolsCompleter.complete(createdDevtools.copyWith(version: 2));
      await toggleFuture;

      s = container.read(browserBackendsControllerProvider);
      final matchingDevtools =
          s.backends.where((b) => b.id == createdDevtools.id).toList();
      expect(matchingDevtools.length, equals(1));
      expect(matchingDevtools.single.version, equals(2));
      expect(s.devtoolsOrgEnabled, isTrue);
    },
  );

  test(
    'CAP-BRW-FL AC5 verifies feature isolation and NFR compliance',
    () {
      final dir = Directory('lib/features/browser_backends');
      final files = dir
          .listSync(recursive: true)
          .whereType<File>()
          .where((f) => f.path.endsWith('.dart'))
          .toList();
      expect(files, isNotEmpty);
      final forbidden = RegExp(
        r'(\brole\s*==|\bisAdmin\b|\bisOwner\b|factory\s+\w+\.fromJson|package:http/|Dio\s*\(|features/(?!browser_backends/))',
      );
      for (final file in files) {
        expect(forbidden.hasMatch(file.readAsStringSync()), isFalse);
      }
    },
  );
}
