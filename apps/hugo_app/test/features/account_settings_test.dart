import 'dart:async';
import 'dart:io';

import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/app.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/router.dart';
import 'package:hugo_app/app/screen_state.dart';
import 'package:hugo_app/app/version_footer.dart';
import 'package:hugo_app/data/data.dart';
import 'package:hugo_app/features/account_settings/account_settings.dart';
import 'package:hugo_app/features/health/health.dart';
import 'package:hugo_app/features/profile/profile.dart';
import 'package:hugo_app/platform/build_info.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

const UiBuildInfo _stampedBuild = UiBuildInfo(
  version: '0.1.0.55.abc123def',
  baseVersion: '0.1.0',
  build: '55',
  commit: 'abc123def456789012345678901234567890abcd',
  shortHash: 'abc123def',
  buildDate: '2026-12-12T12:00:00Z',
);

class _FakeAccountSettingsDataSource implements AccountSettingsDataSource {
  _FakeAccountSettingsDataSource({
    this.loadError,
    this.registerCompleter,
  });

  Object? loadError;
  Object? endpointsError;
  Completer<AccountSettingsSnapshot>? loadCompleter;
  Completer<PushToken>? registerCompleter;
  List<NotificationEndpoint>? customEndpoints;
  VoidCallback? onLogout;

  int registerCalls = 0;
  int deleteCalls = 0;
  int logoutCalls = 0;
  int listEndpointsCalls = 0;
  RegisterPushTokenRequest? lastRegisterRequest;
  String? lastDeletedTokenId;
  bool _registered = false;
  String? _activeTokenId;

  List<NotificationEndpoint> _currentEndpoints() {
    if (customEndpoints != null) return customEndpoints!;
    return <NotificationEndpoint>[
      NotificationEndpoint(
        deviceId: 'dev_current',
        deviceName: 'Owner Workstation',
        endpointKind: resolveEndpointKind(),
        eligibleForNotifications: true,
        pushRegistered: _registered,
        pushTokenId: _registered ? _activeTokenId : null,
        appVersion: _stampedBuild.version,
      ),
      NotificationEndpoint(
        deviceId: 'dev_comp_1',
        deviceName: 'Atlas Companion',
        endpointKind: NotificationEndpointKind.NotificationEndpointKindCompanion,
        eligibleForNotifications: false,
        pushRegistered: true,
        pushTokenId: 'ptok_companion_ignored',
        appVersion: _stampedBuild.version,
      ),
    ];
  }

  @override
  Future<AccountSettingsSnapshot> load() async {
    if (loadError != null) throw loadError!;
    if (loadCompleter != null) {
      final pending = loadCompleter!;
      loadCompleter = null;
      return pending.future;
    }
    List<NotificationEndpoint> endpoints = const <NotificationEndpoint>[];
    if (endpointsError == null) {
      endpoints = _currentEndpoints();
    }
    return AccountSettingsSnapshot(
      me: Me(
        id: 'usr_owner',
        userId: 'usr_owner',
        sub: 'user:usr_owner',
        email: 'owner@acme.test',
        displayName: 'Acme Owner',
        accountId: 'acct_acme',
        accountSlug: 'acme',
        acct: 'acct_acme',
        domain: 'acct:acct_acme',
      ),
      account: Account(
        id: 'acct_acme',
        name: 'Acme Corp',
        slug: 'acme',
        planId: 'plan_team',
        status: AccountStatusEnum.active,
      ),
      profile: UserProfile(
        userId: 'usr_owner',
        email: 'owner@acme.test',
        displayName: 'Acme Owner',
        locale: 'en-US',
        timezone: 'America/New_York',
        updatedAt: DateTime.utc(2026, 12, 12, 10, 0),
      ),
      endpoints: endpoints,
      activePushTokenId: selectActivePushTokenId(endpoints),
    );
  }

  @override
  Future<List<NotificationEndpoint>> listNotificationEndpoints() async {
    listEndpointsCalls++;
    if (endpointsError != null) throw endpointsError!;
    return _currentEndpoints();
  }

  @override
  Future<PushToken> registerPushToken({
    required RegisterPushTokenRequest request,
    String? idempotencyKey,
  }) async {
    registerCalls++;
    lastRegisterRequest = request;
    if (registerCompleter != null) {
      final tok = await registerCompleter!.future;
      _registered = true;
      _activeTokenId = tok.id;
      return tok;
    }
    _registered = true;
    _activeTokenId = 'ptok_01';
    return PushToken(
      id: 'ptok_01',
      userId: 'usr_owner',
      platform: PushTokenPlatformEnum.apns,
      createdAt: DateTime.utc(2026, 12, 12, 12, 0),
      endpointKind: request.endpointKind,
      deviceName: request.deviceName,
      notificationsEnabled: true,
      appVersion: request.appVersion,
    );
  }

  @override
  Future<void> deletePushToken({
    required String tokenId,
    String? idempotencyKey,
  }) async {
    deleteCalls++;
    lastDeletedTokenId = tokenId;
    _registered = false;
    _activeTokenId = null;
  }

  @override
  Future<void> logout() async {
    logoutCalls++;
    onLogout?.call();
  }
}

class _SignedInAuthController extends AuthStateController {
  @override
  AuthState build() => const AuthState.signedIn(
        userId: 'usr_owner',
        accountId: 'acct_acme',
      );
}

ShellPermissions _ownerSettingsPermissions() => ShellPermissions.fromPairs(
      const <PermissionRequirement>[
        PermissionRequirement('self', 'read'),
        PermissionRequirement('self', 'write'),
        PermissionRequirement('account', 'read'),
        PermissionRequirement('account', 'admin'),
      ],
    );

ShellPermissions _viewerReadOnlyPermissions() => ShellPermissions.fromPairs(
      const <PermissionRequirement>[
        PermissionRequirement('self', 'read'),
      ],
    );

FleetReport _matchingFleet() => FleetReport(
      status: 'ok',
      service: 'hugo-cloud-api',
      mode: 'live',
      checkedAt: '2026-12-12T12:00:00Z',
      version: _stampedBuild.version,
      allUp: true,
      allVersionMatch: true,
      totalServices: 1,
      upServices: 1,
      matchedServices: 1,
      services: <FleetServiceRow>[
        FleetServiceRow(
          service: 'hugo-cloud-api',
          program: 'Platform',
          module: 'API',
          kind: 'gateway',
          status: 'ok',
          version: _stampedBuild.version,
          versionMatch: true,
        ),
      ],
      runnerd: const <FleetServiceRow>[],
    );

class _StubProfileDataSource implements ProfileDataSource {
  static final UserProfile _profile = UserProfile(
    userId: 'usr_owner',
    email: 'owner@acme.test',
    displayName: 'Acme Owner',
    locale: 'en-US',
    timezone: 'America/New_York',
    updatedAt: DateTime.utc(2026, 12, 12, 12, 0),
  );

  @override
  Future<ProfileSnapshot> load() async => ProfileSnapshot(
        profile: _profile,
        authMethods: const <LinkedAuthMethod>[],
        tokens: const <UserTokenSummary>[],
        reauthRequests: const <ReauthRequest>[],
      );

  @override
  Future<UserProfile> updateProfile(UserProfileUpdateRequest request) async =>
      _profile;

  @override
  Future<void> revokeToken(String tokenId) async {}

  @override
  Future<void> decideReauth(String requestId, ReauthDecision decision) async {}
}

Future<void> _pumpSettingsApp(
  WidgetTester tester, {
  required _FakeAccountSettingsDataSource dataSource,
  ShellPermissions? permissions,
  Size size = const Size(1280, 800),
}) async {
  tester.view.physicalSize = size;
  tester.view.devicePixelRatio = 1.0;
  addTearDown(tester.view.resetPhysicalSize);
  addTearDown(tester.view.resetDevicePixelRatio);

  await tester.pumpWidget(
    ProviderScope(
      overrides: [
        initialRouteLocationProvider.overrideWithValue(HugoRoutes.settings),
        authStateProvider.overrideWith(_SignedInAuthController.new),
        buildInfoProvider.overrideWithValue(_stampedBuild),
        fleetVersionCheckIntervalProvider.overrideWithValue(Duration.zero),
        healthAutoRefreshIntervalProvider.overrideWithValue(Duration.zero),
        fleetVersionFetcherProvider.overrideWithValue(() async => _matchingFleet()),
        accountSettingsDataSourceProvider.overrideWithValue(dataSource),
        profileDataSourceProvider.overrideWithValue(_StubProfileDataSource()),
        shellPermissionsProvider.overrideWith(
          (ref) async => permissions ?? _ownerSettingsPermissions(),
        ),
      ],
      child: const HugoApp(),
    ),
  );
  await tester.pumpAndSettle();
}

void main() {
  testWidgets(
    'AC1: settings-theme switches theme and settings-open-profile navigates to /settings/profile',
    (WidgetTester tester) async {
      final dataSource = _FakeAccountSettingsDataSource();
      await _pumpSettingsApp(tester, dataSource: dataSource);

      expect(find.byKey(const Key('settings-page')), findsOneWidget);
      expect(find.text('Theme: Dark'), findsOneWidget);

      await tester.tap(find.byKey(const Key('settings-theme')));
      await tester.pumpAndSettle();
      expect(find.text('Theme: Light'), findsOneWidget);

      await tester.tap(find.byKey(const Key('settings-theme')));
      await tester.pumpAndSettle();
      expect(find.text('Theme: High contrast'), findsOneWidget);

      await tester.tap(find.byKey(const Key('settings-open-profile')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-settings-profile')), findsOneWidget);
    },
  );

  testWidgets(
    'AC2: settings-logout signs out and returns to /login',
    (WidgetTester tester) async {
      final dataSource = _FakeAccountSettingsDataSource();
      await _pumpSettingsApp(tester, dataSource: dataSource);

      await tester.tap(find.byKey(const Key('settings-logout')));
      await tester.pumpAndSettle();

      expect(dataSource.logoutCalls, 1);
      expect(find.byKey(const Key('login-page')), findsOneWidget);
    },
  );

  testWidgets(
    'AC3: settings-push-toggle registers/deletes push token and About dialog works',
    (WidgetTester tester) async {
      final completer = Completer<PushToken>();
      final dataSource = _FakeAccountSettingsDataSource(
        registerCompleter: completer,
      );
      await _pumpSettingsApp(tester, dataSource: dataSource);

      expect(find.text('Push off'), findsOneWidget);
      await tester.tap(find.byKey(const Key('settings-push-toggle')));
      await tester.pump();
      expect(dataSource.registerCalls, 1);

      completer.complete(
        PushToken(
          id: 'ptok_live_1',
          userId: 'usr_owner',
          platform: PushTokenPlatformEnum.web,
          createdAt: DateTime.utc(2026, 12, 12, 12, 0),
          notificationsEnabled: true,
        ),
      );
      await tester.pumpAndSettle();
      expect(find.text('Push enabled'), findsOneWidget);

      await tester.tap(find.byKey(const Key('settings-push-toggle')));
      await tester.pumpAndSettle();
      expect(dataSource.deleteCalls, 1);
      expect(dataSource.lastDeletedTokenId, 'ptok_live_1');
      expect(find.text('Push off'), findsOneWidget);

      String? copiedClipboardText;
      TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
          .setMockMethodCallHandler(SystemChannels.platform, (call) async {
        if (call.method == 'Clipboard.setData') {
          final args = call.arguments as Map<dynamic, dynamic>;
          copiedClipboardText = args['text'] as String?;
        }
        return null;
      });
      addTearDown(() {
        TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
            .setMockMethodCallHandler(SystemChannels.platform, null);
      });

      // About HuGo dialog surfaces stamped build version, copies, and opens /health.
      await tester.tap(find.byKey(const Key('settings-about-open')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('about-dialog')), findsOneWidget);
      expect(find.text('v${_stampedBuild.version}'), findsWidgets);

      await tester.tap(find.byKey(const Key('about-version-copy')));
      await tester.pumpAndSettle();
      expect(copiedClipboardText, contains(_stampedBuild.version));
      expect(find.text('Copied'), findsOneWidget);

      await tester.tap(find.byKey(const Key('about-open-health')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('system-health-page')), findsOneWidget);
    },
  );

  testWidgets(
    'AC4: all five states render cleanly at wide and narrow viewports with human/companion endpoint badges',
    (WidgetTester tester) async {
      final dataSource = _FakeAccountSettingsDataSource();

      for (final size in <Size>[const Size(1280, 800), const Size(390, 844)]) {
        tester.view.physicalSize = size;
        tester.view.devicePixelRatio = 1.0;
        addTearDown(tester.view.resetPhysicalSize);
        addTearDown(tester.view.resetDevicePixelRatio);

        for (final status in HugoScreenStatus.values) {
          await tester.pumpWidget(
            ProviderScope(
              overrides: [
                authStateProvider.overrideWith(_SignedInAuthController.new),
                buildInfoProvider.overrideWithValue(_stampedBuild),
                fleetVersionCheckIntervalProvider
                    .overrideWithValue(Duration.zero),
                fleetVersionFetcherProvider
                    .overrideWithValue(() async => _matchingFleet()),
                accountSettingsDataSourceProvider.overrideWithValue(dataSource),
                shellPermissionsProvider
                    .overrideWith((ref) async => _ownerSettingsPermissions()),
              ],
              child: MaterialApp(
                theme: HugoTheme.build(mode: HugoThemeMode.dark),
                home: Scaffold(
                  body: AccountSettingsScreen(forcedStatus: status),
                ),
              ),
            ),
          );
          await tester.pumpAndSettle();
          expect(
            find.byKey(Key('screen-state-${status.name}')),
            findsOneWidget,
          );
          if (status == HugoScreenStatus.ready) {
            expect(find.text('Companion · Skipped'), findsOneWidget);
          }
          expect(tester.takeException(), isNull);
        }
      }
    },
  );

  testWidgets(
    'AC5: viewer@acme.test without self:write hides settings-push-toggle',
    (WidgetTester tester) async {
      final dataSource = _FakeAccountSettingsDataSource();
      await _pumpSettingsApp(
        tester,
        dataSource: dataSource,
        permissions: _viewerReadOnlyPermissions(),
      );

      expect(find.byKey(const Key('settings-page')), findsOneWidget);
      expect(find.byKey(const Key('settings-push-toggle')), findsNothing);
      expect(find.byKey(const Key('settings-theme')), findsOneWidget);
      expect(find.byKey(const Key('settings-logout')), findsOneWidget);
    },
  );

  testWidgets(
    'AC6: 403 and offline failures show retry and recover cleanly; NFR guard passes',
    (WidgetTester tester) async {
      final dataSource = _FakeAccountSettingsDataSource(
        loadError: const HugoApiException(statusCode: 403, message: 'forbidden'),
      );
      await _pumpSettingsApp(tester, dataSource: dataSource);
      expect(find.byKey(const Key('screen-state-error')), findsOneWidget);

      dataSource.loadError = const SocketException('offline');
      await tester.tap(find.byKey(const Key('screen-error-retry')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);
      expect(
        find.descendant(
          of: find.byKey(const Key('settings-page')),
          matching: find.byKey(const Key('offline-banner')),
        ),
        findsOneWidget,
      );

      dataSource.loadError = null;
      await tester.tap(find.byKey(const Key('settings-offline-retry')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);
      expect(find.text('owner@acme.test'), findsOneWidget);
      expect(tester.takeException(), isNull);

      final dir = Directory('lib/features/account_settings');
      expect(dir.existsSync(), isTrue);
      final forbiddenRoleCheck = RegExp(
        r'\b(role\s*==|role\s*!=|\.role\b|isAdmin|isOwner|isOperator)\b',
      );
      for (final entity in dir.listSync(recursive: true).whereType<File>()) {
        if (!entity.path.endsWith('.dart')) continue;
        final src = entity.readAsStringSync();
        expect(forbiddenRoleCheck.hasMatch(src), isFalse, reason: entity.path);
      }
    },
  );

  testWidgets(
    'AC7: unreachable fleet shows UNREACHABLE in version card, 501 endpoints keeps push token ID locally, and companion/other-platform tokens are never selected',
    (WidgetTester tester) async {
      // Pure unit check on selectActivePushTokenId.
      final endpoints = <NotificationEndpoint>[
        NotificationEndpoint(
          deviceId: 'dev_comp',
          endpointKind:
              NotificationEndpointKind.NotificationEndpointKindCompanion,
          eligibleForNotifications: false,
          pushRegistered: true,
          pushTokenId: 'ptok_companion',
        ),
        NotificationEndpoint(
          deviceId: 'dev_ios',
          endpointKind: NotificationEndpointKind.NotificationEndpointKindIos,
          eligibleForNotifications: true,
          pushRegistered: true,
          pushTokenId: 'ptok_ios',
        ),
      ];
      expect(
        selectActivePushTokenId(
          endpoints,
          expectedKind: NotificationEndpointKind.NotificationEndpointKindWeb,
        ),
        isNull,
      );

      final dataSource = _FakeAccountSettingsDataSource()
        ..endpointsError =
            const HugoApiException(statusCode: 501, message: 'planned');

      tester.view.physicalSize = const Size(1280, 800);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.resetPhysicalSize);
      addTearDown(tester.view.resetDevicePixelRatio);

      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            initialRouteLocationProvider.overrideWithValue(HugoRoutes.settings),
            authStateProvider.overrideWith(_SignedInAuthController.new),
            buildInfoProvider.overrideWithValue(_stampedBuild),
            fleetVersionCheckIntervalProvider.overrideWithValue(Duration.zero),
            fleetVersionFetcherProvider.overrideWithValue(
              () async => throw const SocketException('fleet offline'),
            ),
            accountSettingsDataSourceProvider.overrideWithValue(dataSource),
            shellPermissionsProvider
                .overrideWith((ref) async => _ownerSettingsPermissions()),
          ],
          child: const HugoApp(),
        ),
      );
      await tester.pumpAndSettle();

      // settings-version-card matches About dialog parity when fleet is unreachable.
      expect(
        find.descendant(
          of: find.byKey(const Key('settings-version-card')),
          matching: find.text('UNREACHABLE'),
        ),
        findsOneWidget,
      );

      // Register push when /notifications/endpoints returns 501 and verify
      // reload keeps enabled state & stable token string.
      await tester.ensureVisible(find.byKey(const Key('settings-push-toggle')));
      await tester.tap(find.byKey(const Key('settings-push-toggle')));
      await tester.pumpAndSettle();
      final firstToken = dataSource.lastRegisterRequest?.token;
      expect(firstToken, isNotNull);
      expect(find.text('Push enabled'), findsOneWidget);

      final container = ProviderScope.containerOf(
        tester.element(find.byType(HugoApp)),
      );
      await container.read(accountSettingsControllerProvider.notifier).load();
      await tester.pumpAndSettle();
      expect(find.text('Push enabled'), findsOneWidget);

      // Logout wipes cached account settings immediately.
      await container.read(accountSettingsControllerProvider.notifier).logout();
      await tester.pumpAndSettle();
      expect(container.read(accountSettingsControllerProvider).me, isNull);
      expect(
        container.read(accountSettingsControllerProvider).activePushTokenId,
        isNull,
      );
    },
  );

  testWidgets(
    'AC7: stableDevicePushTokenProvider is unique per container, concurrent load() never sticks isUpdatingPush, and logout clears localPushTokenIdStore even when signOut fires inside logout()',
    (WidgetTester tester) async {
      final containerA = ProviderContainer();
      final containerB = ProviderContainer();
      addTearDown(containerA.dispose);
      addTearDown(containerB.dispose);
      final tokenA = containerA.read(stableDevicePushTokenProvider);
      final tokenB = containerB.read(stableDevicePushTokenProvider);
      expect(tokenA, startsWith('hugo-device-token-'));
      expect(tokenA, isNot(equals(tokenB)));

      final registerCompleter = Completer<PushToken>();
      final dataSource = _FakeAccountSettingsDataSource(
        registerCompleter: registerCompleter,
      )..endpointsError =
          const HugoApiException(statusCode: 501, message: 'planned');

      await _pumpSettingsApp(tester, dataSource: dataSource);
      final container = ProviderScope.containerOf(
        tester.element(find.byType(HugoApp)),
      );

      final toggleFuture = container
          .read(accountSettingsControllerProvider.notifier)
          .togglePushNotifications();
      await tester.pump();
      expect(
        container.read(accountSettingsControllerProvider).isUpdatingPush,
        isTrue,
      );

      // Concurrent load() advances _generation while togglePushNotifications()
      // is awaiting registerPushToken.
      await container.read(accountSettingsControllerProvider.notifier).load();
      await tester.pump();

      registerCompleter.complete(
        PushToken(
          id: 'ptok_concurrent_1',
          userId: 'usr_owner',
          platform: PushTokenPlatformEnum.web,
          createdAt: DateTime.utc(2026, 12, 12, 12, 0),
          notificationsEnabled: true,
        ),
      );
      await toggleFuture;
      await tester.pumpAndSettle();

      final settled = container.read(accountSettingsControllerProvider);
      expect(settled.isUpdatingPush, isFalse);
      expect(settled.activePushTokenId, 'ptok_concurrent_1');
      expect(container.read(localPushTokenIdStoreProvider), isNotEmpty);

      // Simulate AuthRepository.logout() signing out authStateProvider BEFORE
      // dataSource.logout() returns.
      dataSource.onLogout = () {
        container.read(authStateProvider.notifier).signOut();
      };
      final signedOut = await container
          .read(accountSettingsControllerProvider.notifier)
          .logout();
      await tester.pumpAndSettle();
      expect(signedOut, isTrue);
      expect(container.read(localPushTokenIdStoreProvider), isEmpty);
    },
  );

  testWidgets(
    'AC8: togglePushNotifications completing during initial load never stalls loading, and stableDevicePushTokenProvider scopes tokens per (userId, accountId)',
    (WidgetTester tester) async {
      // 1. Verify push token scoping across account switches and user switches.
      final tokenContainer = ProviderContainer();
      addTearDown(tokenContainer.dispose);

      tokenContainer.read(authStateProvider.notifier).signIn(
            accountId: '01J0000000000000000000ACME',
            userId: 'usr_owner',
          );
      final acmeOwnerTok1 = tokenContainer.read(stableDevicePushTokenProvider);
      final acmeOwnerTok2 = tokenContainer.read(stableDevicePushTokenProvider);
      expect(acmeOwnerTok1, equals(acmeOwnerTok2));

      tokenContainer
          .read(activeAccountIdProvider.notifier)
          .setAccountId('01J0000000000000000000GLOB');
      final globOwnerTok = tokenContainer.read(stableDevicePushTokenProvider);
      expect(globOwnerTok, isNot(equals(acmeOwnerTok1)));

      tokenContainer
          .read(activeAccountIdProvider.notifier)
          .setAccountId('01J0000000000000000000ACME');
      expect(
        tokenContainer.read(stableDevicePushTokenProvider),
        equals(acmeOwnerTok1),
      );

      tokenContainer.read(authStateProvider.notifier).signOut();
      tokenContainer.read(authStateProvider.notifier).signIn(
            accountId: '01J0000000000000000000ACME',
            userId: 'usr_member',
          );
      final acmeMemberTok = tokenContainer.read(stableDevicePushTokenProvider);
      expect(acmeMemberTok, isNot(equals(acmeOwnerTok1)));
      expect(acmeMemberTok, isNot(equals(globOwnerTok)));

      // 2. Verify push toggle finishing while initial load() is in flight does
      // not abort load() or leave the screen stuck in HugoScreenStatus.loading.
      final loadCompleter = Completer<AccountSettingsSnapshot>();
      final dataSource = _FakeAccountSettingsDataSource()
        ..loadCompleter = loadCompleter
        ..endpointsError =
            const HugoApiException(statusCode: 501, message: 'planned');

      final container = ProviderContainer(
        overrides: [
          authStateProvider.overrideWith(_SignedInAuthController.new),
          buildInfoProvider.overrideWithValue(_stampedBuild),
          accountSettingsDataSourceProvider.overrideWithValue(dataSource),
        ],
      );
      addTearDown(container.dispose);

      final sub = container.listen(
        accountSettingsControllerProvider,
        (_, _) {},
        fireImmediately: true,
      );
      addTearDown(sub.close);

      // Allow build()'s initial microtask load() to start and suspend on
      // loadCompleter.
      await tester.pump();
      expect(
        container.read(accountSettingsControllerProvider).status,
        HugoScreenStatus.loading,
      );
      expect(container.read(accountSettingsControllerProvider).me, isNull);

      // Complete push registration while initial load() is still awaiting.
      await container
          .read(accountSettingsControllerProvider.notifier)
          .togglePushNotifications();
      expect(
        container.read(accountSettingsControllerProvider).status,
        HugoScreenStatus.loading,
      );
      expect(container.read(accountSettingsControllerProvider).me, isNull);
      expect(
        container.read(accountSettingsControllerProvider).activePushTokenId,
        'ptok_01',
      );
      expect(
        container.read(accountSettingsControllerProvider).isUpdatingPush,
        isFalse,
      );

      // Now resolve initial load() with pre-toggle server endpoints and a
      // distinct email so only loadCompleter can satisfy the assertion.
      final existingMobileEndpoint = NotificationEndpoint(
        deviceId: 'dev_ios_existing',
        deviceName: 'Owner iPhone',
        endpointKind: NotificationEndpointKind.NotificationEndpointKindIos,
        eligibleForNotifications: true,
        pushRegistered: true,
        pushTokenId: 'ptok_ios_existing',
        appVersion: _stampedBuild.version,
      );
      final existingCompanionEndpoint = NotificationEndpoint(
        deviceId: 'dev_comp_existing',
        deviceName: 'Atlas Companion',
        endpointKind:
            NotificationEndpointKind.NotificationEndpointKindCompanion,
        eligibleForNotifications: false,
        pushRegistered: true,
        pushTokenId: 'ptok_comp_existing',
        appVersion: _stampedBuild.version,
      );
      loadCompleter.complete(
        AccountSettingsSnapshot(
          me: Me(
            id: 'usr_owner',
            userId: 'usr_owner',
            sub: 'user:usr_owner',
            email: 'initial-load@acme.test',
            displayName: 'Acme Owner',
            accountId: '01J0000000000000000000ACME',
            accountSlug: 'acme',
            acct: '01J0000000000000000000ACME',
            domain: 'acct:01J0000000000000000000ACME',
          ),
          endpoints: <NotificationEndpoint>[
            existingMobileEndpoint,
            existingCompanionEndpoint,
          ],
          activePushTokenId: null,
        ),
      );
      await tester.pumpAndSettle();

      final finalState = container.read(accountSettingsControllerProvider);
      expect(finalState.status, HugoScreenStatus.ready);
      expect(finalState.me?.email, 'initial-load@acme.test');
      expect(finalState.activePushTokenId, 'ptok_01');
      expect(
        finalState.endpoints.map((e) => e.pushTokenId).toList(),
        <String?>['ptok_ios_existing', 'ptok_comp_existing', 'ptok_01'],
      );

      // 3. Verify disabling push during an in-flight reload excludes the
      // deleted token from snapshot.endpoints while preserving other endpoints.
      final reloadCompleter = Completer<AccountSettingsSnapshot>();
      dataSource.loadCompleter = reloadCompleter;
      final reloadFuture =
          container.read(accountSettingsControllerProvider.notifier).load();
      await tester.pump();
      expect(
        container.read(accountSettingsControllerProvider).status,
        HugoScreenStatus.loading,
      );

      await container
          .read(accountSettingsControllerProvider.notifier)
          .togglePushNotifications();
      expect(
        container.read(accountSettingsControllerProvider).pushEnabled,
        isFalse,
      );

      reloadCompleter.complete(
        AccountSettingsSnapshot(
          me: finalState.me!,
          endpoints: <NotificationEndpoint>[
            NotificationEndpoint(
              deviceId: 'dev_current',
              deviceName: 'HuGo linux',
              endpointKind: resolveEndpointKind(),
              eligibleForNotifications: true,
              pushRegistered: true,
              pushTokenId: 'ptok_01',
              appVersion: _stampedBuild.version,
            ),
            existingMobileEndpoint,
            existingCompanionEndpoint,
          ],
          activePushTokenId: 'ptok_01',
        ),
      );
      await reloadFuture;
      await tester.pumpAndSettle();

      final afterDisable = container.read(accountSettingsControllerProvider);
      expect(afterDisable.status, HugoScreenStatus.ready);
      expect(afterDisable.pushEnabled, isFalse);
      expect(
        afterDisable.endpoints.map((e) => e.pushTokenId).toList(),
        <String?>['ptok_ios_existing', 'ptok_comp_existing'],
      );
    },
  );
}
