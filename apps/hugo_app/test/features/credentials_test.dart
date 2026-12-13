import 'dart:async';
import 'dart:io';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/events.gen.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/screen_state.dart';
import 'package:hugo_app/data/data.dart';
import 'package:hugo_app/features/credentials/credentials.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

class _FakeCredentialsDataSource implements CredentialsDataSource {
  _FakeCredentialsDataSource({
    List<Credential>? items,
    this.listError,
  }) : _items = List<Credential>.from(items ?? _defaultCredentials());

  final List<Credential> _items;
  Object? listError;
  Completer<CredentialList>? listCompleter;

  final List<CreateCredentialRequest> createdRequests =
      <CreateCredentialRequest>[];
  final List<RotateCredentialRequest> rotatedRequests =
      <RotateCredentialRequest>[];
  final List<PutCredentialGrantsRequest> grantRequests =
      <PutCredentialGrantsRequest>[];
  final List<String> revokedIds = <String>[];

  static List<Credential> _defaultCredentials() => <Credential>[
        Credential(
          id: 'cred_01',
          scope: CredentialScope.user,
          ownerUserId: 'usr_owner',
          name: 'Acme ERP Login',
          kind: CredentialKind.login,
          sitePatterns: const <String>['https://erp.acme.test/*'],
          usernameHint: 'ops@acme.test',
          keyVersion: 'kek-v1',
          allowedTools: const <String>['browser.fill'],
          allowedBotIds: const <String>['bot_atlas'],
          createdBy: 'usr_owner',
          version: 1,
          createdAt: DateTime.utc(2026, 12, 10, 9, 0),
        ),
        Credential(
          id: 'cred_acct_02',
          scope: CredentialScope.account,
          name: 'Shared Stripe API',
          kind: CredentialKind.apiToken,
          sitePatterns: const <String>['https://api.stripe.com/*'],
          keyVersion: 'kek-v1',
          allowedTools: const <String>['http.fetch'],
          allowedBotIds: const <String>['bot_atlas', 'bot_ledger'],
          createdBy: 'usr_owner',
          version: 2,
          createdAt: DateTime.utc(2026, 12, 11, 9, 0),
        ),
      ];

  @override
  Future<CredentialList> listCredentials({
    CredentialScope? scope,
    CredentialKind? kind,
    bool includeRevoked = true,
    int limit = 50,
  }) async {
    if (listError != null) throw listError!;
    if (listCompleter != null) {
      final pending = listCompleter!;
      listCompleter = null;
      return pending.future;
    }
    final filtered = _items.where((Credential c) {
      if (scope != null && c.scope != scope) return false;
      if (kind != null && c.kind != kind) return false;
      return true;
    }).toList(growable: false);
    return CredentialList(items: filtered);
  }

  @override
  Future<Credential> createCredential({
    required CreateCredentialRequest request,
    String? idempotencyKey,
  }) async {
    createdRequests.add(request);
    final created = Credential(
      id: 'cred_new_${createdRequests.length}',
      scope: request.scope ?? CredentialScope.user,
      ownerUserId: 'usr_owner',
      name: request.name,
      kind: request.kind,
      sitePatterns: request.sitePatterns ?? const <String>[],
      usernameHint: request.usernameHint,
      keyVersion: 'kek-v1',
      allowedTools: const <String>[],
      allowedBotIds: const <String>[],
      createdBy: 'usr_owner',
      version: 1,
      createdAt: DateTime.utc(2026, 12, 12, 12, 0),
    );
    _items.insert(0, created);
    return created;
  }

  @override
  Future<Credential> rotateCredential({
    required String credentialId,
    required RotateCredentialRequest request,
    String? idempotencyKey,
  }) async {
    rotatedRequests.add(request);
    final idx = _items.indexWhere((Credential c) => c.id == credentialId);
    final updated = _items[idx].copyWith(
      version: _items[idx].version + 1,
      rotatedAt: DateTime.utc(2026, 12, 12, 13, 0),
    );
    _items[idx] = updated;
    return updated;
  }

  @override
  Future<Credential> putCredentialGrants({
    required String credentialId,
    required PutCredentialGrantsRequest request,
    String? idempotencyKey,
  }) async {
    grantRequests.add(request);
    final idx = _items.indexWhere((Credential c) => c.id == credentialId);
    final updated = _items[idx].copyWith(
      allowedBotIds: request.allowedBotIds,
    );
    _items[idx] = updated;
    return updated;
  }

  @override
  Future<void> revokeCredential({
    required String credentialId,
    String? idempotencyKey,
  }) async {
    revokedIds.add(credentialId);
    final idx = _items.indexWhere((Credential c) => c.id == credentialId);
    _items[idx] = _items[idx].copyWith(
      revokedAt: DateTime.utc(2026, 12, 12, 14, 0),
    );
  }
}

ShellPermissions _ownerVaultPermissions() => ShellPermissions.fromPairs(
      const <PermissionRequirement>[
        PermissionRequirement('credential', 'read'),
        PermissionRequirement('credential', 'write'),
        PermissionRequirement('credential', 'admin'),
      ],
    );

ShellPermissions _memberVaultPermissions() => ShellPermissions.fromPairs(
      const <PermissionRequirement>[
        PermissionRequirement('credential', 'read'),
        PermissionRequirement('credential', 'write'),
      ],
    );

ShellPermissions _viewerVaultPermissions() => ShellPermissions.fromPairs(
      const <PermissionRequirement>[
        PermissionRequirement('self', 'read'),
      ],
    );

Future<void> _pumpVault(
  WidgetTester tester, {
  required _FakeCredentialsDataSource dataSource,
  ShellPermissions? permissions,
  HugoScreenStatus? forcedStatus,
  Size size = const Size(1280, 800),
  Key? scopeKey,
}) async {
  tester.view.physicalSize = size;
  tester.view.devicePixelRatio = 1.0;
  addTearDown(tester.view.resetPhysicalSize);
  addTearDown(tester.view.resetDevicePixelRatio);

  final tokenStore = InMemoryAuthTokenStore(
    const AuthSessionTokens(
      accessToken: 'tok_test_vault',
      refreshToken: 'ref_test_vault',
      accountId: 'acct_acme',
    ),
  );
  addTearDown(tokenStore.dispose);

  await tester.pumpWidget(
    ProviderScope(
      key: scopeKey,
      overrides: [
        authTokenStoreProvider.overrideWithValue(tokenStore),
        credentialsDataSourceProvider.overrideWithValue(dataSource),
        allEventsProvider.overrideWith(
          (ref) => const Stream<HugoEvent>.empty(),
        ),
        shellPermissionsProvider.overrideWith(
          (ref) async => permissions ?? _ownerVaultPermissions(),
        ),
      ],
      child: MaterialApp(
        theme: HugoTheme.build(mode: HugoThemeMode.dark),
        home: Scaffold(
          body: CredentialsScreen(forcedStatus: forcedStatus),
        ),
      ),
    ),
  );
  await tester.pumpAndSettle();
}

void main() {
  testWidgets(
    'AC1: credential-new opens masked form, credential-save seals secret and NEVER displays plaintext',
    (WidgetTester tester) async {
      const secretPlaintext = 'SuperSecret-P@ssw0rd-9911!';
      final dataSource = _FakeCredentialsDataSource();
      await _pumpVault(tester, dataSource: dataSource);

      expect(find.byKey(const Key('credentials-page')), findsOneWidget);
      await tester.tap(find.byKey(const Key('credential-new')));
      await tester.pumpAndSettle();

      // Verify secret input strictly obscures text (D-044).
      final secretField = tester.widget<HugoTextField>(
        find.byKey(const Key('credential-secret-input')),
      );
      expect(secretField.obscureText, isTrue);

      await tester.enterText(
        find.byKey(const Key('credential-name-input')),
        'Acme Billing Portal',
      );
      await tester.enterText(
        find.byKey(const Key('credential-username-input')),
        'billing@acme.test',
      );
      await tester.enterText(
        find.byKey(const Key('credential-sites-input')),
        'https://billing.acme.test/*',
      );
      await tester.enterText(
        find.byKey(const Key('credential-secret-input')),
        secretPlaintext,
      );

      await tester.tap(find.byKey(const Key('credential-save')));
      await tester.pumpAndSettle();

      expect(dataSource.createdRequests, hasLength(1));
      expect(
        dataSource.createdRequests.single.payload['password'],
        secretPlaintext,
      );
      expect(find.text('Acme Billing Portal'), findsWidgets);
      expect(find.textContaining('billing@acme.test'), findsWidgets);
      // Plaintext MUST NEVER appear anywhere in the rendered widget tree.
      expect(find.textContaining(secretPlaintext), findsNothing);
    },
  );

  testWidgets(
    'AC2: credential-rotate, credential-grants-save, and credential-revoke work end-to-end',
    (WidgetTester tester) async {
      const rotatedSecret = 'Rotated-Secret-XYZ-2026!';
      final dataSource = _FakeCredentialsDataSource();
      await _pumpVault(tester, dataSource: dataSource);

      // Rotate secret (masked input).
      final rotateField = tester.widget<HugoTextField>(
        find.byKey(const Key('credential-rotate-secret-input')),
      );
      expect(rotateField.obscureText, isTrue);

      await tester.enterText(
        find.byKey(const Key('credential-rotate-secret-input')),
        rotatedSecret,
      );
      await tester.tap(find.byKey(const Key('credential-rotate')));
      await tester.pumpAndSettle();

      expect(dataSource.rotatedRequests, hasLength(1));
      expect(dataSource.rotatedRequests.single.expectedVersion, 1);
      expect(find.textContaining('Version: v2'), findsOneWidget);
      expect(find.textContaining(rotatedSecret), findsNothing);

      // Update per-bot grants.
      await tester.enterText(
        find.byKey(const Key('credential-grants-input')),
        'bot_atlas, bot_scout',
      );
      await tester.tap(find.byKey(const Key('credential-grants-save')));
      await tester.pumpAndSettle();

      expect(dataSource.grantRequests.last.allowedBotIds, <String>[
        'bot_atlas',
        'bot_scout',
      ]);
      expect(find.text('Bot: bot_scout'), findsOneWidget);

      // Revoke credential with confirmation.
      await tester.ensureVisible(find.byKey(const Key('credential-revoke')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('credential-revoke')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('credential-revoke-dialog')), findsOneWidget);

      await tester.tap(find.byKey(const Key('credential-revoke-confirm')));
      await tester.pumpAndSettle();

      expect(dataSource.revokedIds, contains('cred_01'));
      expect(find.text('Revoked'), findsWidgets);
      expect(find.byKey(const Key('credential-revoke')), findsNothing);
    },
  );

  testWidgets(
    'AC3: all five states render cleanly at wide and narrow viewports',
    (WidgetTester tester) async {
      final dataSource = _FakeCredentialsDataSource();

      for (final size in <Size>[const Size(1280, 800), const Size(390, 844)]) {
        for (final status in HugoScreenStatus.values) {
          await _pumpVault(
            tester,
            dataSource: dataSource,
            forcedStatus: status,
            size: size,
          );
          expect(find.byKey(const Key('credentials-page')), findsOneWidget);
          expect(
            find.byKey(Key('screen-state-${status.name}')),
            findsOneWidget,
          );
          expect(tester.takeException(), isNull);
        }
      }
    },
  );

  testWidgets(
    'AC4: viewer hides all vault mutations and member cannot mutate account-scoped credential without credential:admin',
    (WidgetTester tester) async {
      final dataSource = _FakeCredentialsDataSource();

      // Viewer without credential:read / credential:write.
      await _pumpVault(
        tester,
        dataSource: dataSource,
        permissions: _viewerVaultPermissions(),
      );
      expect(find.byKey(const Key('credential-new')), findsNothing);
      expect(find.byKey(const Key('credential-rotate')), findsNothing);
      expect(find.byKey(const Key('credential-grants-save')), findsNothing);
      expect(find.byKey(const Key('credential-revoke')), findsNothing);
      expect(
        find.byKey(const Key('credentials-permission-denied')),
        findsOneWidget,
      );

      // Member with credential:read + credential:write but NOT credential:admin.
      await _pumpVault(
        tester,
        dataSource: dataSource,
        permissions: _memberVaultPermissions(),
        scopeKey: const Key('member-vault-scope'),
      );
      await tester.tap(find.byKey(const Key('credential-row-cred_acct_02')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('credential-rotate')), findsNothing);
      expect(find.byKey(const Key('credential-grants-save')), findsNothing);
      expect(find.byKey(const Key('credential-revoke')), findsNothing);
    },
  );

  testWidgets(
    'AC5: 403 and offline failures recover cleanly via retry; NFR static checks pass',
    (WidgetTester tester) async {
      final dataSource = _FakeCredentialsDataSource(
        listError: const HugoApiException(statusCode: 403, message: 'forbidden'),
      );
      await _pumpVault(tester, dataSource: dataSource);
      expect(find.byKey(const Key('screen-state-error')), findsOneWidget);

      dataSource.listError = const SocketException('offline');
      await tester.tap(find.byKey(const Key('screen-error-retry')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);
      expect(find.byKey(const Key('offline-banner')), findsOneWidget);

      dataSource.listError = null;
      await tester.tap(find.byKey(const Key('credentials-refresh')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);
      expect(tester.takeException(), isNull);

      final dir = Directory('lib/features/credentials');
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
    'AC6: payload keys match Vault contract (totp_seed, login username+password on rotate), selection/revoke clears secret input & resyncs grants, and sign-out wipes vault state',
    (WidgetTester tester) async {
      // Payload key contract verification.
      expect(
        buildCredentialPayload(
          kind: CredentialKind.totpSeed,
          secretValue: 'JBSWY3DPEHPK3PXP',
        ),
        const <String, String>{'totp_seed': 'JBSWY3DPEHPK3PXP'},
      );
      expect(
        buildCredentialPayload(
          kind: CredentialKind.login,
          secretValue: 'Secret!1',
          usernameHint: 'ops@acme.test',
        ),
        const <String, String>{
          'username': 'ops@acme.test',
          'password': 'Secret!1',
        },
      );
      expect(
        buildCredentialPayload(
          kind: CredentialKind.apiToken,
          secretValue: 'tok_123',
        ),
        const <String, String>{'token': 'tok_123'},
      );

      final dataSource = _FakeCredentialsDataSource();
      await _pumpVault(tester, dataSource: dataSource);

      // Rotating login credential preserves username from usernameHint.
      await tester.ensureVisible(
        find.byKey(const Key('credential-rotate-secret-input')),
      );
      await tester.enterText(
        find.byKey(const Key('credential-rotate-secret-input')),
        'NewPassword!2',
      );
      await tester.tap(find.byKey(const Key('credential-rotate')));
      await tester.pumpAndSettle();
      expect(dataSource.rotatedRequests.last.payload?['username'], 'ops@acme.test');
      expect(dataSource.rotatedRequests.last.payload?['password'], 'NewPassword!2');

      // Typing a draft secret then revoking clears the rotate secret input.
      await tester.enterText(
        find.byKey(const Key('credential-rotate-secret-input')),
        'DraftSecretBeforeRevoke',
      );
      await tester.ensureVisible(find.byKey(const Key('credential-revoke')));
      await tester.tap(find.byKey(const Key('credential-revoke')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('credential-revoke-confirm')));
      await tester.pumpAndSettle();
      expect(find.textContaining('DraftSecretBeforeRevoke'), findsNothing);

      // Switching to cred_acct_02 syncs its exact allowedBotIds.
      await tester.tap(find.byKey(const Key('credential-row-cred_acct_02')));
      await tester.pumpAndSettle();
      final grantsField = tester.widget<HugoTextField>(
        find.byKey(const Key('credential-grants-input')),
      );
      expect(grantsField.controller?.text, 'bot_atlas, bot_ledger');

      // Sign-out wipes cached credentials immediately.
      final container = ProviderScope.containerOf(
        tester.element(find.byType(CredentialsScreen)),
      );
      container.read(authStateProvider.notifier).signOut();
      await tester.pumpAndSettle();
      expect(container.read(credentialsControllerProvider).items, isEmpty);
    },
  );

  testWidgets(
    'AC4_NarrowCreateForm: opening create credential form at 390x844 scrolls cleanly without overflow and saves',
    (WidgetTester tester) async {
      final dataSource = _FakeCredentialsDataSource();
      await _pumpVault(
        tester,
        dataSource: dataSource,
        size: const Size(390, 844),
      );

      await tester.tap(find.byKey(const Key('credential-new')));
      await tester.pumpAndSettle();
      expect(tester.takeException(), isNull);

      await tester.ensureVisible(
        find.byKey(const Key('credential-name-input')),
      );
      await tester.enterText(
        find.byKey(const Key('credential-name-input')),
        'Mobile Vault Key',
      );
      await tester.ensureVisible(
        find.byKey(const Key('credential-secret-input')),
      );
      await tester.pumpAndSettle();
      await tester.enterText(
        find.byKey(const Key('credential-secret-input')),
        'MobileSecret-DoNotLeak-999',
      );
      await tester.pumpAndSettle();
      await tester.ensureVisible(find.byKey(const Key('credential-save')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('credential-save')));
      await tester.pumpAndSettle();

      expect(tester.takeException(), isNull);
      expect(dataSource.createdRequests.length, 1);
      expect(find.textContaining('MobileSecret-DoNotLeak-999'), findsNothing);
    },
  );

  testWidgets(
    'AC7: scope filter hides non-matching newly created credential and mutations invalidate stale list fetches',
    (WidgetTester tester) async {
      final dataSource = _FakeCredentialsDataSource();
      await _pumpVault(tester, dataSource: dataSource);

      final container = ProviderScope.containerOf(
        tester.element(find.byType(CredentialsScreen)),
      );

      // Filter strictly to bot-scoped credentials, then create a user-scoped
      // credential — it must NOT be prepended into the bot-filtered list.
      await container
          .read(credentialsControllerProvider.notifier)
          .setScopeFilter(CredentialScope.bot);
      await tester.pumpAndSettle();
      expect(container.read(credentialsControllerProvider).items, isEmpty);

      final createdHidden = await container
          .read(credentialsControllerProvider.notifier)
          .createCredential(
            name: 'User Only Token',
            kind: CredentialKind.apiToken,
            scope: CredentialScope.user,
            sitePatterns: const <String>['https://user.acme.test/*'],
            secretValue: 'tok_hidden_from_bot_filter',
          );
      await tester.pumpAndSettle();
      expect(createdHidden, isTrue);
      final hiddenState = container.read(credentialsControllerProvider);
      expect(hiddenState.items, isEmpty);
      expect(hiddenState.feedbackMessage, contains('hidden by current filter'));

      // Switch back to all scopes, start an in-flight refresh, commit a
      // mutation while refresh is pending, then resolve the stale refresh.
      await container
          .read(credentialsControllerProvider.notifier)
          .setScopeFilter(null);
      await tester.pumpAndSettle();

      final staleRefresh = Completer<CredentialList>();
      dataSource.listCompleter = staleRefresh;
      final refreshFuture = container
          .read(credentialsControllerProvider.notifier)
          .refresh(silent: true);

      final createdVisible = await container
          .read(credentialsControllerProvider.notifier)
          .createCredential(
            name: 'Fresh Post-Mutation Entry',
            kind: CredentialKind.apiToken,
            scope: CredentialScope.user,
            sitePatterns: const <String>['https://fresh.acme.test/*'],
            secretValue: 'tok_fresh_visible',
          );
      expect(createdVisible, isTrue);

      // Resolve the older list fetch with an empty list — must be discarded.
      staleRefresh.complete(CredentialList(items: const <Credential>[]));
      await refreshFuture;
      await tester.pumpAndSettle();

      expect(
        container
            .read(credentialsControllerProvider)
            .items
            .any((Credential c) => c.name == 'Fresh Post-Mutation Entry'),
        isTrue,
      );
    },
  );

  testWidgets(
    'AC8: mutations completing during initial load() or setScopeFilter() never stall loading or discard the new scope',
    (WidgetTester tester) async {
      // Part A: createCredential completing during initial load() must not
      // abort load() or strand the screen in HugoScreenStatus.loading.
      final initialLoadCompleter = Completer<CredentialList>();
      final dataSource = _FakeCredentialsDataSource()
        ..listCompleter = initialLoadCompleter;

      final container = ProviderContainer(
        overrides: [
          credentialsDataSourceProvider.overrideWithValue(dataSource),
          allEventsProvider.overrideWith(
            (ref) => const Stream<HugoEvent>.empty(),
          ),
        ],
      );
      addTearDown(container.dispose);

      container.read(authStateProvider.notifier).signIn(
            accountId: '01J0000000000000000000ACME',
            userId: 'usr_owner',
          );
      final sub = container.listen(
        credentialsControllerProvider,
        (_, _) {},
        fireImmediately: true,
      );
      addTearDown(sub.close);

      // Allow build()'s initial microtask load() to start and suspend on
      // initialLoadCompleter.
      await tester.pump();
      expect(
        container.read(credentialsControllerProvider).status,
        HugoScreenStatus.loading,
      );

      final createdDuringLoad = await container
          .read(credentialsControllerProvider.notifier)
          .createCredential(
            name: 'Created During Load',
            kind: CredentialKind.apiToken,
            scope: CredentialScope.user,
            sitePatterns: const <String>['https://during-load.acme.test/*'],
            secretValue: 'tok_created_during_load',
          );
      expect(createdDuringLoad, isTrue);
      expect(container.read(credentialsControllerProvider).isSaving, isFalse);

      initialLoadCompleter.complete(
        CredentialList(
          items: <Credential>[
            _FakeCredentialsDataSource._defaultCredentials().first,
          ],
        ),
      );
      await tester.pumpAndSettle();

      final afterLoad = container.read(credentialsControllerProvider);
      expect(afterLoad.status, HugoScreenStatus.ready);
      expect(
        afterLoad.items.any((Credential c) => c.name == 'Created During Load'),
        isTrue,
      );
      expect(
        afterLoad.items.any((Credential c) => c.id == 'cred_01'),
        isTrue,
      );

      // Part B: rotateCredential completing while setScopeFilter(account) is
      // in flight must not abort the scope switch or leave stale user items.
      await container
          .read(credentialsControllerProvider.notifier)
          .setScopeFilter(CredentialScope.user);
      final userCred = container
          .read(credentialsControllerProvider)
          .items
          .firstWhere((Credential c) => c.id == 'cred_01');

      final scopeSwitchCompleter = Completer<CredentialList>();
      dataSource.listCompleter = scopeSwitchCompleter;
      final scopeSwitchFuture = container
          .read(credentialsControllerProvider.notifier)
          .setScopeFilter(CredentialScope.account);

      final rotated = await container
          .read(credentialsControllerProvider.notifier)
          .rotateCredential(
            credential: userCred,
            newSecretValue: 'RotatedDuringScopeSwitch!1',
          );
      expect(rotated, isTrue);
      expect(container.read(credentialsControllerProvider).isRotating, isFalse);

      final acctCred = _FakeCredentialsDataSource._defaultCredentials()[1];
      scopeSwitchCompleter.complete(
        CredentialList(items: <Credential>[acctCred]),
      );
      await scopeSwitchFuture;

      final afterScopeSwitch = container.read(credentialsControllerProvider);
      expect(afterScopeSwitch.status, HugoScreenStatus.ready);
      expect(afterScopeSwitch.scopeFilter, CredentialScope.account);
      expect(
        afterScopeSwitch.items.map((Credential c) => c.id).toList(),
        <String>['cred_acct_02'],
      );

      // Part C: createCredential followed immediately by rotateCredential while
      // an initial pre-create load() is still in flight must preserve isCreate
      // so the rotated new credential is inserted when load() resolves.
      final preCreateLoadCompleter = Completer<CredentialList>();
      final createRotateDataSource = _FakeCredentialsDataSource()
        ..listCompleter = preCreateLoadCompleter;
      final createRotateContainer = ProviderContainer(
        overrides: [
          credentialsDataSourceProvider
              .overrideWithValue(createRotateDataSource),
          allEventsProvider.overrideWith(
            (ref) => const Stream<HugoEvent>.empty(),
          ),
        ],
      );
      addTearDown(createRotateContainer.dispose);
      createRotateContainer.read(authStateProvider.notifier).signIn(
            accountId: '01J0000000000000000000ACME',
            userId: 'usr_owner',
          );
      final createRotateSub = createRotateContainer.listen(
        credentialsControllerProvider,
        (_, _) {},
        fireImmediately: true,
      );
      addTearDown(createRotateSub.close);

      await tester.pump();
      expect(
        createRotateContainer.read(credentialsControllerProvider).status,
        HugoScreenStatus.loading,
      );

      final createdOk = await createRotateContainer
          .read(credentialsControllerProvider.notifier)
          .createCredential(
            name: 'Created Then Rotated',
            kind: CredentialKind.apiToken,
            scope: CredentialScope.user,
            sitePatterns: const <String>['https://rotate-new.acme.test/*'],
            secretValue: 'tok_initial_v1',
          );
      expect(createdOk, isTrue);

      final newlyCreatedId =
          createRotateContainer.read(credentialsControllerProvider).selectedId!;
      final newlyCreatedPlaceholder = Credential(
        id: newlyCreatedId,
        scope: CredentialScope.user,
        ownerUserId: 'usr_owner',
        name: 'Created Then Rotated',
        kind: CredentialKind.apiToken,
        sitePatterns: const <String>['https://rotate-new.acme.test/*'],
        keyVersion: 'kek-v1',
        allowedTools: const <String>[],
        allowedBotIds: const <String>[],
        createdBy: 'usr_owner',
        version: 1,
        createdAt: DateTime.utc(2026, 12, 12, 12, 0),
      );
      final rotatedNewOk = await createRotateContainer
          .read(credentialsControllerProvider.notifier)
          .rotateCredential(
            credential: newlyCreatedPlaceholder,
            newSecretValue: 'tok_rotated_v2',
          );
      expect(rotatedNewOk, isTrue);

      preCreateLoadCompleter.complete(
        CredentialList(
          items: <Credential>[
            _FakeCredentialsDataSource._defaultCredentials().first,
          ],
        ),
      );
      await tester.pumpAndSettle();

      final afterCreateRotateLoad =
          createRotateContainer.read(credentialsControllerProvider);
      expect(afterCreateRotateLoad.status, HugoScreenStatus.ready);
      expect(
        afterCreateRotateLoad.items.map((Credential c) => c.id).toList(),
        <String>[newlyCreatedId, 'cred_01'],
      );
      expect(
        afterCreateRotateLoad.items
            .firstWhere((Credential c) => c.id == newlyCreatedId)
            .version,
        2,
      );
    },
  );
}
