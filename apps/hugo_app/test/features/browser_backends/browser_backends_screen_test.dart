// Ticket: CAP-BRW-FL
import 'dart:async';
import 'dart:io';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/auth_state.dart';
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
    lastSubmittedSecret = createBrowserBackendRequest.secret;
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
    policyVersion++;
    return _ok(
      _policy(BrowserRoutingPolicyScopeEnum.org, null).copyWith(
        mode: putBrowserRoutingRequest.mode,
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
    policyVersion++;
    return _ok(
      _policy(BrowserRoutingPolicyScopeEnum.bot, botId).copyWith(
        mode: putBrowserRoutingRequest.mode,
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

Future<void> _pumpBrowserScreen(
  WidgetTester tester, {
  required _FakeBrowserApi api,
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
        browserApiProvider.overrideWithValue(api),
        shellPermissionsProvider.overrideWith((ref) async => perms),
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
    'CAP-BRW-FL AC2 exercises all 11 S34 widget keys, clears BYOK secret after save, and blocks local_only + fallback_cloud_stealth',
    (WidgetTester tester) async {
      final api = _FakeBrowserApi(initialBackends: _seededBackends());
      await _pumpBrowserScreen(tester, api: api, perms: _ownerPerms());
      await tester.pumpAndSettle();

      // 1 & 2: browser-backend-add & browser-backend-save (secret obscured + cleared)
      await tester.tap(find.byKey(const ValueKey<String>('browser-backend-add')));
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

      // 5 & 6: devtools-optin-toggle & devtools-revoke-tabs
      await tester.tap(
        find.byKey(const ValueKey<String>('devtools-optin-toggle')),
      );
      await tester.pumpAndSettle();
      expect(find.textContaining('Opted in (Loopback)'), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey<String>('devtools-revoke-tabs')));
      await tester.pumpAndSettle();
      expect(
        find.textContaining('Revoked all active Chrome DevTools MCP tab consents'),
        findsOneWidget,
      );

      // 7 & 8: routing-scope-pick & routing-mode-pick
      await tester.tap(find.byKey(const ValueKey<String>('routing-scope-pick')));
      await tester.pumpAndSettle();
      expect(find.textContaining('Bot: bot_atlas'), findsOneWidget);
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

      // Fix offline action -> succeeds
      await tester.tap(
        find.byKey(const ValueKey<String>('new-rule-offline-queue_and_notify')),
      );
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey<String>('routing-rule-add')));
      await tester.pumpAndSettle();
      expect(find.text('#20 *.vpn.acme.test'), findsOneWidget);

      // 10: routing-rule-save
      await tester.tap(find.byKey(const ValueKey<String>('routing-rule-save')));
      await tester.pumpAndSettle();
      expect(find.textContaining('Saved routing policy'), findsOneWidget);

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
    'CAP-BRW-FL AC3 hides/disables write and admin controls for viewer permission set',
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
      // Read-only probe and route preview remain available.
      expect(
        find.byKey(const ValueKey<String>('browser-backend-test')),
        findsOneWidget,
      );
      expect(
        find.byKey(const ValueKey<String>('routing-preview-run')),
        findsOneWidget,
      );
    },
  );

  testWidgets(
    'CAP-BRW-FL AC4 ProviderLiveViewPane opens signed URL on screen-takeover, supports handback, and completes signin-finish',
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
        liveViewUrl: 'https://live.browserbase.example/session/signed-token',
      );

      await tester.pumpWidget(
        ProviderScope(
          child: MaterialApp(
            theme: HugoTheme.dark(),
            home: Scaffold(
              body: ProviderLiveViewPane(
                signInRequest: req,
                onOpenLiveViewUrl: (String u) => openedUrl = u,
                onTakeOver: (SignInRequest r) async => r.copyWith(
                  status: 'taken_over',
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
