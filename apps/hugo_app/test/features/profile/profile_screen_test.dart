// Ticket: CAP-USER-PROFILE (AC3 Flutter S44 Profile screen)
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/screen_state.dart';
import 'package:hugo_app/data/repos/repo_result.dart';
import 'package:hugo_app/features/profile/profile.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

class _FakeProfileDataSource implements ProfileDataSource {
  _FakeProfileDataSource({
    this.throwOnLoad = false,
    ProfileSnapshot? initial,
  }) : _snapshot = initial ?? _defaultSnapshot();

  final bool throwOnLoad;
  ProfileSnapshot _snapshot;
  final List<UserProfileUpdateRequest> savedRequests =
      <UserProfileUpdateRequest>[];
  final List<String> revokedTokenIds = <String>[];
  final List<(String, ReauthDecision)> reauthDecisions =
      <(String, ReauthDecision)>[];

  static ProfileSnapshot _defaultSnapshot() {
    final now = DateTime.utc(2026, 12, 12, 18, 0);
    return ProfileSnapshot(
      profile: UserProfile(
        userId: '01J00000000000000000000001',
        email: 'owner@acme.test',
        displayName: 'Acme Owner',
        avatarUrl: 'https://hugo.localtest.me/assets/avatars/owner-acme.png',
        locale: 'en-US',
        timezone: 'America/New_York',
        bio: 'Platform owner at Acme Robotics',
        jobTitle: 'Founder',
        notificationPreferences: NotificationPreferences(
          reauthAlerts: true,
          approvalAlerts: true,
          systemAlerts: true,
        ),
        updatedAt: now,
      ),
      authMethods: <LinkedAuthMethod>[
        LinkedAuthMethod(
          id: '01J0000000000000000000P001',
          idp: 'google',
          providerPreset: OidcProviderPreset.OidcProviderPresetGoogle,
          email: 'owner@acme.test',
          verified: true,
          linkedAt: now,
        ),
      ],
      tokens: <UserTokenSummary>[
        UserTokenSummary(
          id: '01J0000000000000000000S001',
          tokenClass: TokenClass.TokenClassWebSession,
          label: 'Web session',
          current: true,
          reauthRequired: false,
          expiresAt: now.add(const Duration(days: 7)),
          createdAt: now,
        ),
        UserTokenSummary(
          id: '01J0000000000000000000S002',
          tokenClass: TokenClass.TokenClassCompanionDaemon,
          label: 'MacBook Companion',
          current: false,
          reauthRequired: true,
          expiresAt: now.add(const Duration(days: 14)),
          createdAt: now,
        ),
      ],
      reauthRequests: <ReauthRequest>[
        ReauthRequest(
          id: '01J0000000000000000000R001',
          tokenClass: TokenClass.TokenClassCompanionDaemon,
          deviceName: 'MacBook Companion',
          status: ReauthStatus.ReauthStatusPending,
          reason: 'Companion refresh token expired',
          expiresAt: now.add(const Duration(hours: 2)),
          createdAt: now,
        ),
      ],
    );
  }

  @override
  Future<ProfileSnapshot> load() async {
    if (throwOnLoad) {
      throw StateError('load failed');
    }
    return _snapshot;
  }

  @override
  Future<UserProfile> updateProfile(UserProfileUpdateRequest request) async {
    savedRequests.add(request);
    final current = _snapshot.profile!;
    final updated = UserProfile(
      userId: current.userId,
      email: current.email,
      displayName: request.displayName ?? current.displayName,
      avatarUrl: request.avatarUrl ?? current.avatarUrl,
      locale: request.locale ?? current.locale,
      timezone: request.timezone ?? current.timezone,
      bio: request.bio ?? current.bio,
      jobTitle: request.jobTitle ?? current.jobTitle,
      notificationPreferences:
          request.notificationPreferences ?? current.notificationPreferences,
      updatedAt: DateTime.utc(2026, 12, 12, 18, 5),
    );
    _snapshot = _snapshot.copyWith(profile: updated);
    return updated;
  }

  @override
  Future<void> revokeToken(String tokenId) async {
    revokedTokenIds.add(tokenId);
    _snapshot = _snapshot.copyWith(
      tokens: _snapshot.tokens
          .where((UserTokenSummary t) => t.id != tokenId)
          .toList(growable: false),
    );
  }

  @override
  Future<void> decideReauth(String requestId, ReauthDecision decision) async {
    reauthDecisions.add((requestId, decision));
    _snapshot = _snapshot.copyWith(
      reauthRequests: _snapshot.reauthRequests
          .where((ReauthRequest r) => r.id != requestId)
          .toList(growable: false),
    );
  }
}

Widget _wrapProfile({
  required ProfileDataSource dataSource,
  required ShellPermissions permissions,
  HugoScreenStatus? forcedStatus,
}) {
  return ProviderScope(
    overrides: [
      profileDataSourceProvider.overrideWithValue(dataSource),
      shellPermissionsProvider.overrideWith((Ref ref) async => permissions),
    ],
    child: MaterialApp(
      theme: HugoTheme.dark(),
      home: Scaffold(
        body: ProfileScreen(forcedStatus: forcedStatus),
      ),
    ),
  );
}

void main() {
  testWidgets(
    'AC3 Flutter S44 renders all test IDs, saves profile, revokes token, and approves reauth',
    (WidgetTester tester) async {
      tester.view.physicalSize = const Size(1280, 1600);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.reset);

      final fake = _FakeProfileDataSource();
      final perms = ShellPermissions.fromPayload(<String, dynamic>{
        'permissions': <String>['self:read', 'self:write'],
      });

      await tester.pumpWidget(_wrapProfile(dataSource: fake, permissions: perms));
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('screen-settings-profile')), findsOneWidget);
      expect(find.byKey(const Key('profile-email-readonly')), findsOneWidget);
      expect(find.byKey(const Key('profile-display-name')), findsOneWidget);
      expect(find.byKey(const Key('profile-avatar-url')), findsOneWidget);
      expect(find.byKey(const Key('profile-locale')), findsOneWidget);
      expect(find.byKey(const Key('profile-timezone')), findsOneWidget);
      expect(find.byKey(const Key('profile-bio')), findsOneWidget);
      expect(find.byKey(const Key('profile-job-title')), findsOneWidget);
      expect(find.byKey(const Key('profile-save')), findsOneWidget);
      expect(find.byKey(const Key('profile-auth-methods')), findsOneWidget);
      expect(find.byKey(const Key('profile-tokens-list')), findsOneWidget);
      expect(find.byKey(const Key('profile-reauth-list')), findsOneWidget);
      expect(find.text('owner@acme.test'), findsWidgets);

      // Update display name and tap Save.
      final nameField = find.descendant(
        of: find.byKey(const Key('profile-display-name')),
        matching: find.byType(TextField),
      );
      await tester.enterText(nameField, 'Ada Lovelace');
      await tester.ensureVisible(find.byKey(const Key('profile-save')));
      await tester.tap(find.byKey(const Key('profile-save')));
      await tester.pumpAndSettle();

      expect(fake.savedRequests.length, 1);
      expect(fake.savedRequests.single.displayName, 'Ada Lovelace');
      expect(find.byKey(const Key('profile-feedback')), findsOneWidget);

      // Revoke secondary token and confirm visible removal.
      final revokeBtn = find.byKey(
        const Key('profile-token-revoke-01J0000000000000000000S002'),
      );
      await tester.ensureVisible(revokeBtn);
      await tester.tap(revokeBtn);
      await tester.pumpAndSettle();

      expect(fake.revokedTokenIds, <String>['01J0000000000000000000S002']);
      expect(revokeBtn, findsNothing);

      // Approve pending reauth prompt and confirm visible removal.
      final approveBtn = find.byKey(
        const Key('profile-reauth-approve-01J0000000000000000000R001'),
      );
      await tester.ensureVisible(approveBtn);
      await tester.tap(approveBtn);
      await tester.pumpAndSettle();

      expect(fake.reauthDecisions, <(String, ReauthDecision)>[
        ('01J0000000000000000000R001', ReauthDecision.ReauthDecisionApprove),
      ]);
      expect(approveBtn, findsNothing);
    },
  );

  testWidgets(
    'AC3 Flutter S44 hides write controls when self:write permission is absent',
    (WidgetTester tester) async {
      final fake = _FakeProfileDataSource();
      final readOnlyPerms = ShellPermissions.fromPayload(<String, dynamic>{
        'permissions': <String>['self:read'],
      });

      await tester.pumpWidget(
        _wrapProfile(dataSource: fake, permissions: readOnlyPerms),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('profile-save')), findsNothing);
      expect(
        find.byKey(const Key('profile-token-revoke-01J0000000000000000000S001')),
        findsNothing,
      );
      expect(
        find.byKey(
          const Key('profile-reauth-approve-01J0000000000000000000R001'),
        ),
        findsNothing,
      );
    },
  );

  testWidgets(
    'AC3 Flutter S44 renders loading, empty, error, ready, and offline states with text labels',
    (WidgetTester tester) async {
      final fake = _FakeProfileDataSource();
      final perms = ShellPermissions.fromPayload(<String, dynamic>{
        'permissions': <String>['self:read', 'self:write'],
      });

      final cases = <(HugoScreenStatus, Key, String)>[
        (HugoScreenStatus.loading, const Key('screen-state-loading'), 'Loading'),
        (HugoScreenStatus.empty, const Key('screen-state-empty'), 'Empty'),
        (HugoScreenStatus.error, const Key('screen-state-error'), 'Error'),
        (HugoScreenStatus.offline, const Key('screen-state-offline'), 'Offline'),
        (HugoScreenStatus.ready, const Key('screen-state-ready'), 'Ready'),
      ];

      for (final (status, expectedKey, expectedLabel) in cases) {
        await tester.pumpWidget(
          _wrapProfile(
            dataSource: fake,
            permissions: perms,
            forcedStatus: status,
          ),
        );
        await tester.pumpAndSettle();

        expect(find.byKey(expectedKey), findsOneWidget);
        expect(find.text(expectedLabel), findsWidgets);
      }
    },
  );

  testWidgets(
    'AC3 Flutter S44 shows error state when ProfileDataSource.load throws',
    (WidgetTester tester) async {
      final failing = _FakeProfileDataSource(throwOnLoad: true);
      final perms = ShellPermissions.fromPayload(<String, dynamic>{
        'permissions': <String>['self:read', 'self:write'],
      });
      await tester.pumpWidget(
        _wrapProfile(dataSource: failing, permissions: perms),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-error')), findsOneWidget);
      expect(find.text('Error'), findsWidgets);
    },
  );

  testWidgets(
    'ProfileScreen reacts live to connectivityStatusProvider offline and online transitions',
    (WidgetTester tester) async {
      tester.view.physicalSize = const Size(1280, 1600);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.reset);

      final fake = _FakeProfileDataSource();
      final perms = ShellPermissions.fromPayload(<String, dynamic>{
        'permissions': <String>['self:read', 'self:write'],
      });
      final container = ProviderContainer(
        overrides: [
          profileDataSourceProvider.overrideWithValue(fake),
          shellPermissionsProvider.overrideWith((Ref ref) async => perms),
        ],
      );
      addTearDown(container.dispose);

      await tester.pumpWidget(
        UncontrolledProviderScope(
          container: container,
          child: MaterialApp(
            theme: HugoTheme.dark(),
            home: const Scaffold(body: ProfileScreen()),
          ),
        ),
      );
      await tester.pumpAndSettle();

      // Initially online -> Ready state with enabled inputs and mutations.
      expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);
      expect(find.text('Ready'), findsWidgets);
      final nameFieldFinder = find.descendant(
        of: find.byKey(const Key('profile-display-name')),
        matching: find.byType(TextField),
      );
      expect(tester.widget<TextField>(nameFieldFinder).enabled, isTrue);

      // Transition live to offline -> offline state pill, banner, disabled inputs/mutations.
      container
          .read(connectivityStatusProvider.notifier)
          .setStatus(ConnectivityStatus.offline);
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);
      expect(find.text('Offline'), findsWidgets);
      expect(tester.widget<TextField>(nameFieldFinder).enabled, isFalse);

      await tester.ensureVisible(find.byKey(const Key('profile-save')));
      await tester.tap(find.byKey(const Key('profile-save')), warnIfMissed: false);
      await tester.pumpAndSettle();
      expect(fake.savedRequests, isEmpty);

      final revokeBtn = find.byKey(
        const Key('profile-token-revoke-01J0000000000000000000S002'),
      );
      await tester.ensureVisible(revokeBtn);
      await tester.tap(revokeBtn, warnIfMissed: false);
      await tester.pumpAndSettle();
      expect(fake.revokedTokenIds, isEmpty);

      // Transition back online -> Ready state restored and Save works.
      container
          .read(connectivityStatusProvider.notifier)
          .setStatus(ConnectivityStatus.online);
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);
      expect(find.text('Ready'), findsWidgets);
      expect(tester.widget<TextField>(nameFieldFinder).enabled, isTrue);

      await tester.ensureVisible(find.byKey(const Key('profile-save')));
      await tester.tap(find.byKey(const Key('profile-save')));
      await tester.pumpAndSettle();
      expect(fake.savedRequests.length, 1);
    },
  );
}
