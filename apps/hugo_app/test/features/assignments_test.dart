import 'dart:async';
import 'dart:io';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/events.gen.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/screen_state.dart';
import 'package:hugo_app/data/data.dart';
import 'package:hugo_app/features/assignments/assignments.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

class _FakeAssignmentsDataSource implements AssignmentsDataSource {
  _FakeAssignmentsDataSource({
    List<Assignment>? items,
    this.listError,
  }) : _items = List<Assignment>.from(items ?? _defaultAssignments());

  final List<Assignment> _items;
  Object? listError;
  final Map<String, Completer<Assignment>> detailCompleters =
      <String, Completer<Assignment>>{};
  Completer<Assignment>? cancelCompleter;
  Completer<AssignmentListResponse>? listCompleter;
  final List<String?> recordedStatusFilters = <String?>[];
  final List<String?> recordedRootIds = <String?>[];
  final List<String> cancelledIds = <String>[];

  static List<Assignment> _defaultAssignments() => <Assignment>[
        Assignment(
          id: 'asg_root_01',
          rootId: 'asg_root_01',
          rootRunId: 'run_100',
          depth: 1,
          origin: AssignmentOriginEnum.person,
          policyMode: AssignmentPolicyModeEnum.ask,
          tainted: false,
          requester: AssignmentParty(
            kind: AssignmentPartyKindEnum.bot,
            id: 'bot_atlas',
            botId: 'bot_atlas',
            delegatedByUser: 'usr_owner',
          ),
          assignee: AssignmentParty(
            kind: AssignmentPartyKindEnum.bot,
            id: 'bot_scout',
            botId: 'bot_scout',
          ),
          brief: 'Audit Q4 vendor invoices',
          mode: AssignmentModeEnum.work,
          status: AssignmentStatusEnum.working,
          payload: const <String, Object?>{
            'quarter': 'Q4',
            'currency': 'USD',
          },
          artifactRefs: <ArtifactRef>[
            ArtifactRef(
              blobId: 'blob_inv_01',
              sha256:
                  'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855',
              mimeType: 'application/pdf',
              filename: 'q4-invoices.pdf',
              sizeBytes: 4096,
            ),
          ],
          delegatedByUserId: 'usr_owner',
          routedDeviceId: 'dev_host_01',
          routedCommandId: 'cmd_a2a_01',
        ),
        Assignment(
          id: 'asg_child_02',
          rootId: 'asg_root_01',
          parentId: 'asg_root_01',
          rootRunId: 'run_100',
          depth: 2,
          origin: AssignmentOriginEnum.person,
          policyMode: AssignmentPolicyModeEnum.ask,
          tainted: true,
          requester: AssignmentParty(
            kind: AssignmentPartyKindEnum.bot,
            id: 'bot_scout',
            botId: 'bot_scout',
          ),
          assignee: AssignmentParty(
            kind: AssignmentPartyKindEnum.bot,
            id: 'bot_ledger',
            botId: 'bot_ledger',
          ),
          brief: 'Cross-check ERP ledger totals',
          mode: AssignmentModeEnum.consult,
          status: AssignmentStatusEnum.done,
          result: 'Totals reconciled with zero discrepancies.',
          delegatedByUserId: 'usr_owner',
        ),
      ];

  @override
  Future<AssignmentListResponse> listAssignments({
    String? status,
    String? rootId,
    bool includeClosed = true,
    int limit = 50,
  }) async {
    if (rootId != null && rootId.isNotEmpty) {
      recordedRootIds.add(rootId);
    } else {
      recordedStatusFilters.add(status);
    }
    if (listError != null) throw listError!;
    if (listCompleter != null && status != null && status.isNotEmpty) {
      final pending = listCompleter!;
      listCompleter = null;
      return pending.future;
    }
    final filtered = _items.where((Assignment a) {
      if (rootId != null && rootId.isNotEmpty && a.rootId != rootId) {
        return false;
      }
      if (status != null && status.isNotEmpty && a.status.value != status) {
        return false;
      }
      return true;
    }).toList(growable: false);
    return AssignmentListResponse(
      items: filtered,
      columns: groupAssignmentsByColumn(filtered),
    );
  }

  @override
  Future<Assignment> getAssignment(String id) async {
    final completer = detailCompleters[id];
    if (completer != null) return completer.future;
    return _items.firstWhere((Assignment a) => a.id == id);
  }

  @override
  Future<Assignment> createAssignment({
    required CreateAssignmentRequest request,
    String? idempotencyKey,
  }) async {
    throw UnimplementedError();
  }

  @override
  Future<Assignment> cancelAssignment({
    required String id,
    CancelAssignmentRequest? request,
    String? idempotencyKey,
  }) async {
    cancelledIds.add(id);
    if (cancelCompleter != null) {
      final resolved = await cancelCompleter!.future;
      final idx = _items.indexWhere((Assignment a) => a.id == resolved.id);
      if (idx >= 0) {
        _items[idx] = resolved;
      }
      return resolved;
    }
    final idx = _items.indexWhere((Assignment a) => a.id == id);
    final updated = _items[idx].copyWith(status: AssignmentStatusEnum.cancelled);
    _items[idx] = updated;
    return updated;
  }
}

ShellPermissions _ownerAssignmentPermissions() => ShellPermissions.fromPairs(
      const <PermissionRequirement>[
        PermissionRequirement('assignment', 'read'),
        PermissionRequirement('assignment', 'write'),
        PermissionRequirement('bot', 'delegate'),
      ],
    );

ShellPermissions _viewerAssignmentPermissions() => ShellPermissions.fromPairs(
      const <PermissionRequirement>[
        PermissionRequirement('assignment', 'read'),
      ],
    );

Future<void> _pumpAssignments(
  WidgetTester tester, {
  required _FakeAssignmentsDataSource dataSource,
  ShellPermissions? permissions,
  HugoScreenStatus? forcedStatus,
  Stream<HugoEvent>? events,
  Size size = const Size(1280, 800),
  Key? scopeKey,
}) async {
  tester.view.physicalSize = size;
  tester.view.devicePixelRatio = 1.0;
  addTearDown(tester.view.resetPhysicalSize);
  addTearDown(tester.view.resetDevicePixelRatio);

  final tokenStore = InMemoryAuthTokenStore(
    const AuthSessionTokens(
      accessToken: 'tok_test_a2a',
      refreshToken: 'ref_test_a2a',
      accountId: 'acct_acme',
    ),
  );
  addTearDown(tokenStore.dispose);

  await tester.pumpWidget(
    ProviderScope(
      key: scopeKey,
      overrides: [
        authTokenStoreProvider.overrideWithValue(tokenStore),
        assignmentsDataSourceProvider.overrideWithValue(dataSource),
        allEventsProvider.overrideWith(
          (ref) => events ?? const Stream<HugoEvent>.empty(),
        ),
        shellPermissionsProvider.overrideWith(
          (ref) async => permissions ?? _ownerAssignmentPermissions(),
        ),
      ],
      child: MaterialApp(
        theme: HugoTheme.build(mode: HugoThemeMode.dark),
        home: Scaffold(
          body: AssignmentsScreen(forcedStatus: forcedStatus),
        ),
      ),
    ),
  );
  await tester.pumpAndSettle();
}

void main() {
  testWidgets(
    'AC1: assignment-filter-status filters board and assignment-row opens tree, payload, artifacts, and audit trail',
    (WidgetTester tester) async {
      final dataSource = _FakeAssignmentsDataSource();
      await _pumpAssignments(tester, dataSource: dataSource);

      expect(find.byKey(const Key('assignments-page')), findsOneWidget);
      expect(find.byKey(const Key('assignment-row')), findsNWidgets(2));
      expect(find.byKey(const Key('assignment-column-open')), findsOneWidget);
      expect(find.byKey(const Key('assignment-column-working')), findsOneWidget);
      expect(find.byKey(const Key('assignment-column-waiting')), findsOneWidget);
      expect(find.byKey(const Key('assignment-column-done')), findsOneWidget);
      expect(find.byKey(const Key('assignment-column-failed')), findsOneWidget);
      expect(
        find.byKey(const Key('assignment-column-cancelled')),
        findsOneWidget,
      );

      // Filter by 'working' via assignment-filter-status popup menu.
      await tester.tap(find.byKey(const Key('assignment-filter-status')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('assignment-filter-option-working')));
      await tester.pumpAndSettle();

      expect(dataSource.recordedStatusFilters.last, 'working');
      expect(find.byKey(const Key('assignment-row')), findsOneWidget);

      // Open detail pane via assignment-row.
      await tester.tap(find.byKey(const Key('assignment-row')).first);
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('assignment-detail-pane')), findsOneWidget);
      expect(find.byKey(const Key('assignment-detail-payload')), findsOneWidget);
      expect(find.textContaining('"quarter": "Q4"'), findsOneWidget);
      expect(
        find.byKey(const Key('assignment-detail-artifacts')),
        findsOneWidget,
      );
      expect(find.textContaining('q4-invoices.pdf'), findsOneWidget);
      expect(find.byKey(const Key('assignment-detail-audit')), findsOneWidget);
      expect(find.textContaining('cmd_a2a_01'), findsOneWidget);
    },
  );

  testWidgets(
    'AC2: assignment-cancel prompts confirmation and cancels active assignment',
    (WidgetTester tester) async {
      final dataSource = _FakeAssignmentsDataSource();
      await _pumpAssignments(tester, dataSource: dataSource);

      await tester.tap(find.byKey(const Key('assignment-row')).first);
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('assignment-cancel')), findsOneWidget);

      await tester.tap(find.byKey(const Key('assignment-cancel')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('assignment-cancel-dialog')), findsOneWidget);

      await tester.tap(find.byKey(const Key('assignment-cancel-confirm')));
      await tester.pumpAndSettle();

      expect(dataSource.cancelledIds, contains('asg_root_01'));
      expect(
        find.byKey(const Key('assignment-cancel-feedback')),
        findsOneWidget,
      );
      expect(find.text('Cancelled'), findsWidgets);
    },
  );

  testWidgets(
    'AC3: all five states render cleanly at wide and narrow viewports',
    (WidgetTester tester) async {
      final dataSource = _FakeAssignmentsDataSource();

      for (final size in <Size>[const Size(1280, 800), const Size(390, 844)]) {
        for (final status in HugoScreenStatus.values) {
          await _pumpAssignments(
            tester,
            dataSource: dataSource,
            forcedStatus: status,
            size: size,
          );
          expect(find.byKey(const Key('assignments-page')), findsOneWidget);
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
    'AC4: viewer@acme.test with assignment:read only hides assignment-cancel',
    (WidgetTester tester) async {
      final dataSource = _FakeAssignmentsDataSource();
      await _pumpAssignments(
        tester,
        dataSource: dataSource,
        permissions: _viewerAssignmentPermissions(),
      );

      await tester.tap(find.byKey(const Key('assignment-row')).first);
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('assignment-detail-pane')), findsOneWidget);
      expect(find.byKey(const Key('assignment-cancel')), findsNothing);
    },
  );

  testWidgets(
    'AC5: 403 and offline failures show retry and recover cleanly; NFR guard passes',
    (WidgetTester tester) async {
      final dataSource = _FakeAssignmentsDataSource(
        listError: const HugoApiException(statusCode: 403, message: 'forbidden'),
      );
      await _pumpAssignments(tester, dataSource: dataSource);
      expect(find.byKey(const Key('screen-state-error')), findsOneWidget);

      dataSource.listError = const SocketException('offline');
      await tester.tap(find.byKey(const Key('screen-error-retry')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);
      expect(find.byKey(const Key('offline-banner')), findsOneWidget);

      dataSource.listError = null;
      await tester.tap(find.byKey(const Key('assignments-refresh')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);
      expect(tester.takeException(), isNull);

      final dir = Directory('lib/features/assignments');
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
    'AC6: status filter keeps unfiltered column counts, root_id loads full tree, stale getAssignment race is discarded, and missing assignment:read renders 403',
    (WidgetTester tester) async {
      final dataSource = _FakeAssignmentsDataSource();
      await _pumpAssignments(tester, dataSource: dataSource);

      // Filter to 'working' — 'Done (1)' column badge must remain intact.
      await tester.tap(find.byKey(const Key('assignment-filter-status')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('assignment-filter-option-working')));
      await tester.pumpAndSettle();
      expect(find.text('Done (1)'), findsOneWidget);
      expect(find.text('Working (1)'), findsOneWidget);

      // Selecting the working root fetches full tree via root_id so child node
      // in 'done' status is still present in selectedTree.
      final container = ProviderScope.containerOf(
        tester.element(find.byType(AssignmentsScreen)),
      );
      await tester.tap(find.byKey(const Key('assignment-row')).first);
      await tester.pumpAndSettle();
      expect(dataSource.recordedRootIds, contains('asg_root_01'));
      expect(container.read(assignmentsControllerProvider).selectedTree.length, 2);

      // Out-of-order detail fetch race: slow first request must not overwrite
      // the newer second selection.
      final slowFirst = Completer<Assignment>();
      dataSource.detailCompleters['asg_root_01'] = slowFirst;
      final items = _FakeAssignmentsDataSource._defaultAssignments();
      final firstFuture = container
          .read(assignmentsControllerProvider.notifier)
          .selectAssignment(items[0]);
      await container
          .read(assignmentsControllerProvider.notifier)
          .selectAssignment(items[1]);
      slowFirst.complete(items[0]);
      await firstFuture;
      expect(
        container.read(assignmentsControllerProvider).selectedAssignment?.id,
        'asg_child_02',
      );

      // Sign-out wipes cached assignments immediately.
      container.read(authStateProvider.notifier).signOut();
      await tester.pumpAndSettle();
      expect(container.read(assignmentsControllerProvider).items, isEmpty);

      // Missing assignment:read renders 403 view and avoids listing assignments.
      final deniedSource = _FakeAssignmentsDataSource();
      await _pumpAssignments(
        tester,
        dataSource: deniedSource,
        permissions: ShellPermissions.fromPairs(
          const <PermissionRequirement>[PermissionRequirement('self', 'read')],
        ),
        scopeKey: const Key('denied-assignments-scope'),
      );
      expect(find.byKey(const Key('assignments-forbidden')), findsOneWidget);
      expect(find.byKey(const Key('assignment-filter-status')), findsNothing);
      expect(deniedSource.recordedStatusFilters, isEmpty);
    },
  );

  testWidgets(
    'AC7: concurrent AssignmentUpdatedEvent during cancelAssignment never deadlocks isCancelling',
    (WidgetTester tester) async {
      final events = StreamController<HugoEvent>.broadcast();
      addTearDown(events.close);

      final cancelCompleter = Completer<Assignment>();
      final dataSource = _FakeAssignmentsDataSource()
        ..cancelCompleter = cancelCompleter;
      await _pumpAssignments(
        tester,
        dataSource: dataSource,
        events: events.stream,
      );

      final container = ProviderScope.containerOf(
        tester.element(find.byType(AssignmentsScreen)),
      );
      final cancelFuture = container
          .read(assignmentsControllerProvider.notifier)
          .cancelAssignment('asg_root_01', reason: 'operator override');
      await tester.pump();
      expect(container.read(assignmentsControllerProvider).isCancelling, isTrue);

      // Emit a live AssignmentUpdatedEvent while cancel is still in flight;
      // this triggers refresh(silent: true) and advances _generation.
      events.add(
        AssignmentUpdatedEvent(
          seq: 1,
          fence: 1,
          at: DateTime.utc(2026, 12, 12, 12, 1),
          accountId: '01J0000000000000000000ACME',
          deviceId: 'dev_host_01',
          data: const AssignmentUpdatedData(
            assignmentId: 'asg_root_01',
            rootId: 'asg_root_01',
            requesterBotId: 'bot_atlas',
            assigneeBotId: 'bot_scout',
            mode: 'work',
            status: 'working',
            depth: 1,
            artifactCount: 1,
          ),
        ),
      );
      await tester.pumpAndSettle();

      cancelCompleter.complete(
        _FakeAssignmentsDataSource._defaultAssignments()
            .first
            .copyWith(status: AssignmentStatusEnum.cancelled),
      );
      final firstCancelled = await cancelFuture;
      await tester.pumpAndSettle();

      expect(firstCancelled, isTrue);
      expect(
        container.read(assignmentsControllerProvider).isCancelling,
        isFalse,
      );

      // A subsequent cancel call must proceed cleanly instead of deadlocking.
      dataSource.cancelCompleter = null;
      final secondCancelled = await container
          .read(assignmentsControllerProvider.notifier)
          .cancelAssignment('asg_child_02');
      expect(secondCancelled, isTrue);
      expect(
        container.read(assignmentsControllerProvider).isCancelling,
        isFalse,
      );
      expect(dataSource.cancelledIds, <String>['asg_root_01', 'asg_child_02']);
    },
  );

  testWidgets(
    'AC8: cancelAssignment resolving while a status-filter load() is in flight never aborts the filter fetch or stalls loading',
    (WidgetTester tester) async {
      final dataSource = _FakeAssignmentsDataSource();
      await _pumpAssignments(tester, dataSource: dataSource);

      final container = ProviderScope.containerOf(
        tester.element(find.byType(AssignmentsScreen)),
      );

      // Start a status-filtered load('done') and hold its response pending.
      final filterLoadCompleter = Completer<AssignmentListResponse>();
      dataSource.listCompleter = filterLoadCompleter;
      final filterLoadFuture = container
          .read(assignmentsControllerProvider.notifier)
          .load(statusFilter: 'done');
      await tester.pump();
      expect(
        container.read(assignmentsControllerProvider).status,
        HugoScreenStatus.loading,
      );

      // Complete cancelAssignment('asg_root_01') while load('done') is pending.
      final cancelled = await container
          .read(assignmentsControllerProvider.notifier)
          .cancelAssignment('asg_root_01', reason: 'superseded');
      expect(cancelled, isTrue);
      expect(
        container.read(assignmentsControllerProvider).isCancelling,
        isFalse,
      );

      // Resolve the pending 'done' filter fetch (returning pre-cancel snapshot).
      final doneItem = _FakeAssignmentsDataSource._defaultAssignments()[1];
      filterLoadCompleter.complete(
        AssignmentListResponse(
          items: <Assignment>[doneItem],
          columns: groupAssignmentsByColumn(
            _FakeAssignmentsDataSource._defaultAssignments(),
          ),
        ),
      );
      await filterLoadFuture;
      await tester.pumpAndSettle();

      final settled = container.read(assignmentsControllerProvider);
      expect(settled.status, HugoScreenStatus.ready);
      expect(settled.statusFilter, 'done');
      expect(settled.items.map((a) => a.id).toList(), <String>['asg_child_02']);
      expect(
        settled.resolvedColumns.cancelled.any((a) => a.id == 'asg_root_01'),
        isTrue,
      );

      // When activeFilter == 'cancelled' load() was in flight before
      // cancelAssignment resolved, reconciling the empty pre-cancel response
      // must insert the newly cancelled assignment instead of showing empty.
      final cancelledFilterCompleter = Completer<AssignmentListResponse>();
      dataSource.listCompleter = cancelledFilterCompleter;
      final cancelledFilterFuture = container
          .read(assignmentsControllerProvider.notifier)
          .load(statusFilter: 'cancelled');
      await tester.pump();

      final secondCancelled = await container
          .read(assignmentsControllerProvider.notifier)
          .cancelAssignment('asg_child_02', reason: 'aborted');
      expect(secondCancelled, isTrue);

      cancelledFilterCompleter.complete(
        AssignmentListResponse(
          items: const <Assignment>[],
          columns: groupAssignmentsByColumn(
            _FakeAssignmentsDataSource._defaultAssignments(),
          ),
        ),
      );
      await cancelledFilterFuture;
      await tester.pumpAndSettle();

      final settledCancelled = container.read(assignmentsControllerProvider);
      expect(settledCancelled.status, HugoScreenStatus.ready);
      expect(settledCancelled.statusFilter, 'cancelled');
      expect(
        settledCancelled.items.map((a) => a.id).toList(),
        <String>['asg_child_02'],
      );
      expect(
        settledCancelled.resolvedColumns.cancelled
            .any((a) => a.id == 'asg_child_02'),
        isTrue,
      );
    },
  );
}
