import 'dart:async';
import 'dart:io';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/events.gen.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/screen_state.dart';
import 'package:hugo_app/data/data.dart';
import 'package:hugo_app/features/audit/audit.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

class _FakeAuditDataSource implements AuditDataSource {
  _FakeAuditDataSource({
    List<AuditEvent>? events,
    this.listError,
    this.exportCompleter,
  }) : _events = events ?? _defaultEvents();

  final List<AuditEvent> _events;
  Object? listError;
  Completer<String>? exportCompleter;

  final List<AuditFilter> recordedListFilters = <AuditFilter>[];
  final List<AuditFilter> recordedExportFilters = <AuditFilter>[];

  static List<AuditEvent> _defaultEvents() => <AuditEvent>[
        AuditEvent(
          id: 'aud_01',
          at: DateTime.utc(2026, 12, 12, 10, 0, 0),
          actor: 'user:owner@acme.test',
          botId: 'bot_atlas',
          action: 'policy.decide',
          kind: 'policy',
          target: 'bot:atlas/shell.exec',
          ruleId: 'rule_allow_ls',
          outcome: 'allow',
        ),
        AuditEvent(
          id: 'aud_02',
          at: DateTime.utc(2026, 12, 12, 10, 5, 0),
          actor: 'bot:atlas',
          botId: 'bot_atlas',
          action: 'credential.resolve',
          kind: 'vault',
          target: 'cred_erp',
          ruleId: 'rule_deny_ungranted',
          outcome: 'deny',
        ),
        AuditEvent(
          id: 'aud_03',
          at: DateTime.utc(2026, 12, 12, 10, 10, 0),
          actor: 'user:owner@acme.test',
          botId: 'bot_atlas',
          action: 'approval.request',
          kind: 'approval',
          target: 'run_42',
          outcome: 'ask',
        ),
      ];

  @override
  Future<NetworkPage<List<AuditEvent>>> listEvents({
    AuditFilter filter = const AuditFilter(),
    String? cursor,
    int limit = 50,
  }) async {
    recordedListFilters.add(filter);
    if (listError != null) throw listError!;
    final filtered = _events.where((AuditEvent e) {
      if (filter.actorParam != null &&
          !(e.actor ?? '')
              .toLowerCase()
              .contains(filter.actorParam!.toLowerCase())) {
        return false;
      }
      if (filter.actionParam != null &&
          !(e.action ?? '')
              .toLowerCase()
              .contains(filter.actionParam!.toLowerCase())) {
        return false;
      }
      if (filter.targetParam != null &&
          !(e.target ?? '')
              .toLowerCase()
              .contains(filter.targetParam!.toLowerCase())) {
        return false;
      }
      if (filter.outcomeParam != null &&
          (e.outcome ?? '').toLowerCase() !=
              filter.outcomeParam!.toLowerCase()) {
        return false;
      }
      return true;
    }).toList(growable: false);
    return NetworkPage<List<AuditEvent>>(filtered);
  }

  @override
  Future<String> exportCsv({
    AuditFilter filter = const AuditFilter(),
    int limit = 200,
  }) async {
    recordedExportFilters.add(filter);
    if (exportCompleter != null) return exportCompleter!.future;
    return 'id,at,actor,action,target,outcome\n'
        'aud_1,2026-12-12T10:00:00Z,user:owner@acme.test,policy.decide,bot:atlas,allow\n';
  }
}

ShellPermissions _ownerAuditPermissions() => ShellPermissions.fromPairs(
      const <PermissionRequirement>[
        PermissionRequirement('audit', 'read'),
        PermissionRequirement('self', 'read'),
      ],
    );

ShellPermissions _viewerPermissions() => ShellPermissions.fromPairs(
      const <PermissionRequirement>[
        PermissionRequirement('self', 'read'),
        PermissionRequirement('bot', 'read'),
      ],
    );

Future<void> _pumpAudit(
  WidgetTester tester, {
  required _FakeAuditDataSource dataSource,
  ShellPermissions? permissions,
  HugoScreenStatus? forcedStatus,
  AuditExportSaver? exportSaver,
  Size size = const Size(1280, 800),
}) async {
  tester.view.physicalSize = size;
  tester.view.devicePixelRatio = 1.0;
  addTearDown(tester.view.resetPhysicalSize);
  addTearDown(tester.view.resetDevicePixelRatio);

  final tokenStore = InMemoryAuthTokenStore(
    const AuthSessionTokens(
      accessToken: 'tok_test_audit',
      refreshToken: 'ref_test_audit',
      accountId: 'acct_acme',
    ),
  );
  addTearDown(tokenStore.dispose);

  await tester.pumpWidget(
    ProviderScope(
      overrides: [
        authTokenStoreProvider.overrideWithValue(tokenStore),
        auditDataSourceProvider.overrideWithValue(dataSource),
        allEventsProvider.overrideWith(
          (ref) => const Stream<HugoEvent>.empty(),
        ),
        shellPermissionsProvider.overrideWith(
          (ref) async => permissions ?? _ownerAuditPermissions(),
        ),
        if (exportSaver != null)
          auditExportSaverProvider.overrideWithValue(exportSaver),
      ],
      child: MaterialApp(
        theme: HugoTheme.build(mode: HugoThemeMode.dark),
        home: Scaffold(
          body: AuditScreen(forcedStatus: forcedStatus),
        ),
      ),
    ),
  );
  await tester.pumpAndSettle();
}

void main() {
  testWidgets(
    'AC1: owner@acme.test activates audit-filter and filters visible audit rows',
    (WidgetTester tester) async {
      final dataSource = _FakeAuditDataSource();
      await _pumpAudit(tester, dataSource: dataSource);

      expect(find.byKey(const Key('audit-page')), findsOneWidget);
      expect(find.byKey(const Key('audit-row-aud_01')), findsOneWidget);
      expect(find.byKey(const Key('audit-row-aud_02')), findsOneWidget);
      expect(find.byKey(const Key('audit-row-aud_03')), findsOneWidget);

      await tester.tap(find.byKey(const Key('audit-outcome-deny')));
      await tester.pump();
      await tester.tap(find.byKey(const Key('audit-filter')));
      await tester.pumpAndSettle();

      expect(dataSource.recordedListFilters.last.outcomeParam, 'deny');
      expect(find.byKey(const Key('audit-row-aud_02')), findsOneWidget);
      expect(find.byKey(const Key('audit-row-aud_01')), findsNothing);
      expect(find.byKey(const Key('audit-row-aud_03')), findsNothing);
      expect(find.text('1 events'), findsOneWidget);
    },
  );

  testWidgets(
    'AC2: owner@acme.test activates audit-export, disables while pending, and downloads CSV',
    (WidgetTester tester) async {
      final exportCompleter = Completer<String>();
      final dataSource = _FakeAuditDataSource(exportCompleter: exportCompleter);
      String? savedFilename;
      String? savedCsv;

      await _pumpAudit(
        tester,
        dataSource: dataSource,
        exportSaver: (String filename, String csv) async {
          savedFilename = filename;
          savedCsv = csv;
          return 'audit-export.csv';
        },
      );

      await tester.tap(find.byKey(const Key('audit-export')));
      await tester.pump();

      // Pending state disables export button while request is in flight.
      expect(find.text('Exporting…'), findsOneWidget);

      exportCompleter.complete(
        'id,at,actor,action,target,outcome\n'
        'aud_01,2026-12-12T10:00:00Z,user:owner@acme.test,policy.decide,bot:atlas,allow\n'
        'aud_02,2026-12-12T10:05:00Z,bot:atlas,credential.resolve,cred_erp,deny\n',
      );
      await tester.pumpAndSettle();

      expect(savedFilename, isNotNull);
      expect(savedCsv, contains('policy.decide'));
      expect(find.byKey(const Key('audit-export-result')), findsOneWidget);
      expect(find.text('Exported'), findsOneWidget);
      expect(find.textContaining('audit-export.csv (2 rows'), findsOneWidget);
    },
  );

  testWidgets(
    'AC3: all five states render cleanly at wide and narrow viewports',
    (WidgetTester tester) async {
      final dataSource = _FakeAuditDataSource();

      for (final size in <Size>[const Size(1280, 800), const Size(390, 844)]) {
        for (final status in HugoScreenStatus.values) {
          await _pumpAudit(
            tester,
            dataSource: dataSource,
            forcedStatus: status,
            size: size,
          );
          expect(find.byKey(const Key('audit-page')), findsOneWidget);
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
    'AC4: viewer@acme.test without audit:read hides audit-filter and audit-export',
    (WidgetTester tester) async {
      final dataSource = _FakeAuditDataSource();
      await _pumpAudit(
        tester,
        dataSource: dataSource,
        permissions: _viewerPermissions(),
      );

      expect(find.byKey(const Key('audit-filter')), findsNothing);
      expect(find.byKey(const Key('audit-export')), findsNothing);
      expect(find.byKey(const Key('audit-permission-denied')), findsOneWidget);
      expect(find.text('Restricted'), findsOneWidget);
    },
  );

  testWidgets(
    'AC5: 403 and offline failures show retry states and recover cleanly',
    (WidgetTester tester) async {
      final dataSource = _FakeAuditDataSource(
        listError: const HugoApiException(
          statusCode: 403,
          message: 'forbidden',
        ),
      );
      await _pumpAudit(tester, dataSource: dataSource);

      expect(find.byKey(const Key('screen-state-error')), findsOneWidget);
      expect(find.textContaining('403'), findsOneWidget);

      // Recover after error via Retry button.
      dataSource.listError = null;
      await tester.tap(find.byKey(const Key('screen-error-retry')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);
      expect(find.byKey(const Key('audit-row-aud_01')), findsOneWidget);

      // Network offline transition.
      dataSource.listError = const SocketException('unreachable');
      await tester.tap(find.byKey(const Key('audit-filter')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);
      expect(find.byKey(const Key('offline-banner')), findsOneWidget);
      expect(tester.takeException(), isNull);
    },
  );

  test('AC6: NFR static checks pass for lib/features/audit/', () {
    final dir = Directory('lib/features/audit');
    expect(dir.existsSync(), isTrue);
    final forbiddenTelemetry = RegExp(
      r'\b(datadog|dd_trace|statsd|prometheus|firebase_analytics|sentry_flutter|mixpanel)\b',
      caseSensitive: false,
    );
    final forbiddenRoleCheck = RegExp(
      r'\b(role\s*==|role\s*!=|\.role\b|isAdmin|isOwner|isOperator)\b',
    );
    final forbiddenDirectHttp = RegExp(
      r'\b(package:http/|HttpClient\s*\(|Dio\s*\()',
    );
    for (final entity in dir.listSync(recursive: true).whereType<File>()) {
      if (!entity.path.endsWith('.dart')) continue;
      final src = entity.readAsStringSync();
      expect(forbiddenTelemetry.hasMatch(src), isFalse, reason: entity.path);
      expect(forbiddenRoleCheck.hasMatch(src), isFalse, reason: entity.path);
      expect(forbiddenDirectHttp.hasMatch(src), isFalse, reason: entity.path);
      expect(
        RegExp(r'factory\s+\w+\.fromJson\s*\(').hasMatch(src),
        isFalse,
        reason: entity.path,
      );
    }
  });

  testWidgets(
    'AC7: sign-out and tenant switch wipe cached audit events/CSV and remount restores active filter controls',
    (WidgetTester tester) async {
      tester.view.physicalSize = const Size(1280, 800);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.resetPhysicalSize);
      addTearDown(tester.view.resetDevicePixelRatio);

      final dataSource = _FakeAuditDataSource();
      final tokenStore = InMemoryAuthTokenStore(
        const AuthSessionTokens(
          accessToken: 'tok_test_audit',
          refreshToken: 'ref_test_audit',
          accountId: 'acct_acme',
        ),
      );
      addTearDown(tokenStore.dispose);

      final container = ProviderContainer(
        overrides: [
          authTokenStoreProvider.overrideWithValue(tokenStore),
          auditDataSourceProvider.overrideWithValue(dataSource),
          allEventsProvider.overrideWith(
            (ref) => const Stream<HugoEvent>.empty(),
          ),
          shellPermissionsProvider.overrideWith(
            (ref) async => _ownerAuditPermissions(),
          ),
          auditExportSaverProvider.overrideWithValue(
            (String filename, String csv) async => filename,
          ),
        ],
      );
      addTearDown(container.dispose);

      await tester.pumpWidget(
        UncontrolledProviderScope(
          container: container,
          child: MaterialApp(
            theme: HugoTheme.build(mode: HugoThemeMode.dark),
            home: const Scaffold(
              body: AuditScreen(key: Key('initial-audit')),
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();

      await container.read(auditControllerProvider.notifier).applyFilter(
            const AuditFilter(actor: 'owner@acme.test', outcome: 'allow'),
          );
      await container.read(auditControllerProvider.notifier).exportCsv();
      await tester.pumpAndSettle();
      expect(container.read(auditControllerProvider).events, isNotEmpty);
      expect(container.read(auditControllerProvider).lastExport, isNotNull);

      // Remounting AuditScreen seeds text controllers & outcome from controller filter.
      await tester.pumpWidget(
        UncontrolledProviderScope(
          container: container,
          child: MaterialApp(
            theme: HugoTheme.build(mode: HugoThemeMode.dark),
            home: const Scaffold(
              body: AuditScreen(key: Key('remounted-audit')),
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();
      final actorField = tester.widget<HugoTextField>(
        find.byKey(const Key('audit-filter-actor')),
      );
      expect(actorField.controller?.text, 'owner@acme.test');
      final allowChip = tester.widget<HugoChip>(
        find.byKey(const Key('audit-outcome-allow')),
      );
      expect(allowChip.selected, isTrue);

      // Switching activeAccountIdProvider wipes cached events/export
      // synchronously and triggers a reload for the new tenant.
      final callsBeforeSwitch = dataSource.recordedListFilters.length;
      container
          .read(activeAccountIdProvider.notifier)
          .setAccountId('01J0000000000000000000GLOB');
      final afterSwitch = container.read(auditControllerProvider);
      expect(afterSwitch.events, isEmpty);
      expect(afterSwitch.lastExport, isNull);
      expect(afterSwitch.status, HugoScreenStatus.loading);
      await tester.pumpAndSettle();
      expect(
        dataSource.recordedListFilters.length,
        greaterThan(callsBeforeSwitch),
      );

      // Sign-out wipes cached events and lastExport immediately.
      await container.read(auditControllerProvider.notifier).exportCsv();
      await tester.pumpAndSettle();
      expect(container.read(auditControllerProvider).lastExport, isNotNull);
      container.read(authStateProvider.notifier).signOut();
      await tester.pumpAndSettle();
      expect(container.read(auditControllerProvider).events, isEmpty);
      expect(container.read(auditControllerProvider).lastExport, isNull);
    },
  );
}
