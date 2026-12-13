// Ticket: CAP-KNOWLEDGE-FL
import 'dart:async';
import 'dart:io';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/data/repos/repo_result.dart';
import 'package:hugo_app/features/knowledge/knowledge.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

class _FakeKnowledgeApi implements KnowledgeApi {
  _FakeKnowledgeApi({
    List<KnowledgeEntry>? initialEntries,
    this.listCompleter,
    this.failListWith,
  }) : entries = List<KnowledgeEntry>.from(initialEntries ?? <KnowledgeEntry>[]);

  final List<KnowledgeEntry> entries;
  final Completer<KnowledgeEntryList>? listCompleter;
  Object? failListWith;
  bool failPutWith409 = false;
  UndoKnowledgeEntryRequest? lastUndoRequest;

  Response<T> _ok<T>(T data, String path) => Response<T>(
        data: data,
        statusCode: 200,
        requestOptions: RequestOptions(path: path),
      );

  @override
  Future<Response<KnowledgeEntryList>> listKnowledgeEntries({
    String? cursor,
    int? limit = 50,
    KnowledgeLayer? layer,
    String? scopeId,
    KnowledgeStatus? status,
    String? key,
    String? q,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    if (listCompleter != null) {
      final list = await listCompleter!.future;
      return _ok(list, '/api/v1/knowledge');
    }
    if (failListWith != null) {
      throw failListWith!;
    }
    return _ok(
      KnowledgeEntryList(items: List<KnowledgeEntry>.from(entries)),
      '/api/v1/knowledge',
    );
  }

  @override
  Future<Response<KnowledgeRevisionList>> listKnowledgeRevisions({
    required String entryId,
    String? cursor,
    int? limit = 50,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final now = DateTime.utc(2026, 12, 12, 10, 0);
    final entry = entries.firstWhere((e) => e.id == entryId);
    return _ok(
      KnowledgeRevisionList(
        items: <KnowledgeRevision>[
          KnowledgeRevision(
            id: 'rev_${entry.id}_2',
            entryId: entry.id,
            layer: entry.layer,
            scopeId: entry.scopeId,
            key: entry.key,
            rev: entry.rev,
            after: entry.content,
            summary: 'Latest edit',
            actor: entry.updatedBy,
            createdAt: now,
          ),
          KnowledgeRevision(
            id: 'rev_${entry.id}_1',
            entryId: entry.id,
            layer: entry.layer,
            scopeId: entry.scopeId,
            key: entry.key,
            rev: 1,
            after: 'Initial seeded content',
            summary: 'Initial seed',
            actor: 'seed',
            createdAt: now.subtract(const Duration(hours: 2)),
          ),
        ],
      ),
      '/api/v1/knowledge/$entryId/revisions',
    );
  }

  @override
  Future<Response<KnowledgeEntry>> putKnowledgeEntry({
    required PutKnowledgeEntryRequest putKnowledgeEntryRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    if (failPutWith409) {
      throw DioException(
        requestOptions: RequestOptions(path: '/api/v1/knowledge'),
        response: Response<Object?>(
          statusCode: 409,
          requestOptions: RequestOptions(path: '/api/v1/knowledge'),
        ),
        type: DioExceptionType.badResponse,
      );
    }
    final idx = entries.indexWhere((e) => e.id == putKnowledgeEntryRequest.entryId);
    final prev = entries[idx];
    final updated = prev.copyWith(
      title: putKnowledgeEntryRequest.title ?? prev.title,
      content: putKnowledgeEntryRequest.content,
      rev: prev.rev + 1,
      updatedAt: DateTime.utc(2026, 12, 12, 11, 0),
    );
    entries[idx] = updated;
    return _ok(updated, '/api/v1/knowledge');
  }

  @override
  Future<Response<KnowledgeEntry>> approveKnowledgeProposal({
    required String entryId,
    required ApproveKnowledgeProposalRequest approveKnowledgeProposalRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final idx = entries.indexWhere((e) => e.id == entryId);
    final updated = entries[idx].copyWith(
      status: KnowledgeStatus.active,
      rev: entries[idx].rev + 1,
      approvedBy: 'owner@acme.test',
    );
    entries[idx] = updated;
    return _ok(updated, '/api/v1/knowledge/$entryId/approve');
  }

  @override
  Future<Response<KnowledgeEntry>> rejectKnowledgeProposal({
    required String entryId,
    required RejectKnowledgeProposalRequest rejectKnowledgeProposalRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final idx = entries.indexWhere((e) => e.id == entryId);
    final updated = entries[idx].copyWith(
      status: KnowledgeStatus.rejected,
      rev: entries[idx].rev + 1,
    );
    entries[idx] = updated;
    return _ok(updated, '/api/v1/knowledge/$entryId/reject');
  }

  @override
  Future<Response<KnowledgeEntry>> promoteKnowledgeEntry({
    required String entryId,
    String? idempotencyKey,
    PromoteKnowledgeEntryRequest? promoteKnowledgeEntryRequest,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final src = entries.firstWhere((e) => e.id == entryId);
    final promoted = src.copyWith(
      id: 'know_promoted_${src.id}',
      layer: KnowledgeLayer.globalKnowledge,
      status: KnowledgeStatus.active,
      rev: 1,
    );
    entries.insert(0, promoted);
    return _ok(promoted, '/api/v1/knowledge/$entryId/promote');
  }

  @override
  Future<Response<KnowledgeEntry>> undoKnowledgeEntry({
    required String entryId,
    required UndoKnowledgeEntryRequest undoKnowledgeEntryRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    lastUndoRequest = undoKnowledgeEntryRequest;
    final idx = entries.indexWhere((e) => e.id == entryId);
    final prev = entries[idx];
    final restored = prev.copyWith(
      content: 'Initial seeded content',
      status: undoKnowledgeEntryRequest.archiveOnRev1 == true
          ? KnowledgeStatus.archived
          : prev.status,
      rev: prev.rev + 1,
    );
    entries[idx] = restored;
    return _ok(restored, '/api/v1/knowledge/$entryId/undo');
  }

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

List<KnowledgeEntry> _seededEntries() {
  final now = DateTime.utc(2026, 12, 12, 9, 0);
  return <KnowledgeEntry>[
    KnowledgeEntry(
      id: 'know_agent_1',
      layer: KnowledgeLayer.agentKnowledge,
      scopeId: 'bot_atlas',
      key: 'atlas.tone',
      title: 'Atlas Response Style',
      content: 'Prefer concise tables for ops status updates.',
      status: KnowledgeStatus.active,
      rev: 2,
      updatedBy: 'owner@acme.test',
      updatedAt: now,
      createdAt: now,
    ),
    KnowledgeEntry(
      id: 'know_task_1',
      layer: KnowledgeLayer.taskKnowledge,
      scopeId: 'task_billing',
      key: 'billing.close',
      title: 'Month-End Close Playbook',
      content: 'Always verify ledger totals before issuing invoices.',
      status: KnowledgeStatus.active,
      rev: 2,
      updatedBy: 'atlas',
      updatedAt: now,
      createdAt: now,
    ),
    KnowledgeEntry(
      id: 'know_global_prop',
      layer: KnowledgeLayer.globalKnowledge,
      scopeId: 'acct_acme',
      key: 'sec.vpn.rule',
      title: 'VPN Intranet Routing Learning',
      content: 'Keep corp intranet routes locked to local host browser.',
      status: KnowledgeStatus.proposed,
      rev: 1,
      updatedBy: 'atlas',
      updatedAt: now,
      createdAt: now,
    ),
    KnowledgeEntry(
      id: 'know_global_prop_2',
      layer: KnowledgeLayer.globalKnowledge,
      scopeId: 'acct_acme',
      key: 'ops.retry.draft',
      title: 'Draft Retry Heuristic',
      content: 'Proposed retry backoff note.',
      status: KnowledgeStatus.proposed,
      rev: 1,
      updatedBy: 'atlas',
      updatedAt: now,
      createdAt: now,
    ),
  ];
}

ShellPermissions _ownerPerms() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <String>[
          'knowledge:read',
          'knowledge:write',
          'knowledge:admin',
        ],
      },
    );

ShellPermissions _memberPerms() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <String>[
          'knowledge:read',
          'knowledge:write',
        ],
      },
    );

Future<void> _pumpKnowledge(
  WidgetTester tester, {
  required _FakeKnowledgeApi api,
  required ShellPermissions perms,
  ConnectivityStatus connectivity = ConnectivityStatus.online,
}) async {
  tester.view.physicalSize = const Size(1280, 1400);
  tester.view.devicePixelRatio = 1.0;
  addTearDown(() {
    tester.view.resetPhysicalSize();
    tester.view.resetDevicePixelRatio();
  });

  await tester.pumpWidget(
    ProviderScope(
      key: UniqueKey(),
      overrides: [
        knowledgeApiProvider.overrideWithValue(api),
        shellPermissionsProvider.overrideWith((ref) async => perms),
      ],
      child: MaterialApp(
        theme: HugoTheme.dark(),
        home: const Scaffold(body: KnowledgeScreen()),
      ),
    ),
  );
  if (connectivity == ConnectivityStatus.offline) {
    final container =
        ProviderScope.containerOf(tester.element(find.byType(KnowledgeScreen)));
    container
        .read(connectivityStatusProvider.notifier)
        .setStatus(ConnectivityStatus.offline);
  }
}

void main() {
  testWidgets(
    'CAP-KNOWLEDGE-FL AC1 exercises all 6 S33 widget keys and 5 screen states with 409 conflict handling',
    (WidgetTester tester) async {
      // 1. Loading state
      final completer = Completer<KnowledgeEntryList>();
      await _pumpKnowledge(
        tester,
        api: _FakeKnowledgeApi(listCompleter: completer),
        perms: _ownerPerms(),
      );
      await tester.pump();
      expect(find.byKey(const Key('screen-state-loading')), findsOneWidget);
      completer.complete(KnowledgeEntryList(items: _seededEntries()));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);
      expect(find.byKey(const ValueKey<String>('knowledge-page')), findsOneWidget);

      // 2. Empty state
      await _pumpKnowledge(
        tester,
        api: _FakeKnowledgeApi(initialEntries: const <KnowledgeEntry>[]),
        perms: _ownerPerms(),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-empty')), findsOneWidget);

      // 3. Error state
      await _pumpKnowledge(
        tester,
        api: _FakeKnowledgeApi(failListWith: StateError('backend 500')),
        perms: _ownerPerms(),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-error')), findsOneWidget);

      // 4. Offline state
      await _pumpKnowledge(
        tester,
        api: _FakeKnowledgeApi(
          failListWith: const SocketException('unreachable'),
        ),
        perms: _ownerPerms(),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);
      expect(find.byKey(const Key('offline-banner')), findsOneWidget);

      // 5. Ready state — exercise all 6 S33 widget keys
      final api = _FakeKnowledgeApi(initialEntries: _seededEntries());
      await _pumpKnowledge(tester, api: api, perms: _ownerPerms());
      await tester.pumpAndSettle();

      // Key 1: knowledge-layer-filter
      await tester.tap(find.byKey(const ValueKey<String>('knowledge-layer-filter')));
      await tester.pumpAndSettle();
      expect(find.textContaining('Layer: Agent knowledge'), findsOneWidget);

      // Key 2: knowledge-save + optimistic 409 conflict
      await tester.enterText(
        find.byKey(const ValueKey<String>('knowledge-content-input')),
        'Updated ops table formatting guideline.',
      );
      await tester.tap(find.byKey(const ValueKey<String>('knowledge-save')));
      await tester.pumpAndSettle();
      expect(find.textContaining('Saved atlas.tone at rev 3'), findsOneWidget);

      api.failPutWith409 = true;
      await tester.tap(find.byKey(const ValueKey<String>('knowledge-save')));
      await tester.pumpAndSettle();
      expect(
        find.byKey(const ValueKey<String>('knowledge-conflict-banner')),
        findsOneWidget,
      );
      api.failPutWith409 = false;

      // Key 3: knowledge-undo
      await tester.tap(find.byKey(const ValueKey<String>('knowledge-undo')));
      await tester.pumpAndSettle();
      expect(find.textContaining('Restored atlas.tone'), findsOneWidget);

      // Key 4: knowledge-promote
      await tester.tap(find.byKey(const ValueKey<String>('knowledge-promote')));
      await tester.pumpAndSettle();
      expect(
        find.textContaining('Promoted atlas.tone to global_knowledge'),
        findsOneWidget,
      );

      // Switch to global_knowledge to exercise approve & reject
      await tester.tap(
        find.byKey(const ValueKey<String>('knowledge-layer-globalKnowledge')),
      );
      await tester.pumpAndSettle();

      // Select first proposal -> Key 5: knowledge-proposal-approve
      await tester.tap(
        find.byKey(const ValueKey<String>('knowledge-entry-know_global_prop')),
      );
      await tester.pumpAndSettle();
      await tester.tap(
        find.byKey(const ValueKey<String>('knowledge-proposal-approve')),
      );
      await tester.pumpAndSettle();
      expect(
        find.textContaining('Approved proposal sec.vpn.rule'),
        findsOneWidget,
      );

      // Select second proposal -> Key 6: knowledge-proposal-reject
      await tester.tap(
        find.byKey(const ValueKey<String>('knowledge-entry-know_global_prop_2')),
      );
      await tester.pumpAndSettle();
      await tester.tap(
        find.byKey(const ValueKey<String>('knowledge-proposal-reject')),
      );
      await tester.pumpAndSettle();
      expect(
        find.textContaining('Rejected proposal ops.retry.draft'),
        findsOneWidget,
      );
    },
  );

  testWidgets(
    'CAP-KNOWLEDGE-FL AC2 hides admin-only approve/reject/promote buttons for member permission set',
    (WidgetTester tester) async {
      final api = _FakeKnowledgeApi(initialEntries: _seededEntries());
      await _pumpKnowledge(tester, api: api, perms: _memberPerms());
      await tester.pumpAndSettle();

      // Member retains write controls (save/undo), loses promote/approve/reject.
      expect(find.byKey(const ValueKey<String>('knowledge-save')), findsOneWidget);
      expect(find.byKey(const ValueKey<String>('knowledge-undo')), findsOneWidget);
      expect(
        find.byKey(const ValueKey<String>('knowledge-promote')),
        findsNothing,
      );

      // Switch to a proposed global entry and verify approve/reject/save/undo stay hidden for non-admin.
      await tester.tap(
        find.byKey(const ValueKey<String>('knowledge-entry-know_global_prop')),
      );
      await tester.pumpAndSettle();
      expect(
        find.byKey(const ValueKey<String>('knowledge-save')),
        findsNothing,
      );
      expect(
        find.byKey(const ValueKey<String>('knowledge-undo')),
        findsNothing,
      );
      expect(
        find.byKey(const ValueKey<String>('knowledge-proposal-approve')),
        findsNothing,
      );
      expect(
        find.byKey(const ValueKey<String>('knowledge-proposal-reject')),
        findsNothing,
      );
    },
  );

  testWidgets(
    'CAP-KNOWLEDGE-FL AC4 sends archive_on_rev1 without target_rev when undoing a rev 1 entry',
    (WidgetTester tester) async {
      final now = DateTime.utc(2026, 12, 12, 9, 0);
      final rev1Entry = KnowledgeEntry(
        id: 'know_rev1',
        layer: KnowledgeLayer.agentKnowledge,
        scopeId: 'bot_atlas',
        key: 'atlas.first',
        title: 'First Rev Entry',
        content: 'Initial content at rev 1',
        status: KnowledgeStatus.active,
        rev: 1,
        updatedBy: 'atlas',
        updatedAt: now,
        createdAt: now,
      );
      final api = _FakeKnowledgeApi(initialEntries: <KnowledgeEntry>[rev1Entry]);
      await _pumpKnowledge(tester, api: api, perms: _ownerPerms());
      await tester.pumpAndSettle();

      await tester.tap(find.byKey(const ValueKey<String>('knowledge-undo')));
      await tester.pumpAndSettle();
      expect(api.lastUndoRequest?.archiveOnRev1, isTrue);
      expect(api.lastUndoRequest?.targetRev, isNull);
      expect(api.lastUndoRequest?.expectedRev, equals(1));
    },
  );

  test(
    'CAP-KNOWLEDGE-FL AC3 enforces NFR-1 with zero role checks, vendor telemetry, hand-written DTOs, or cross-feature imports',
    () {
      final dir = Directory('lib/features/knowledge');
      final files = dir
          .listSync(recursive: true)
          .whereType<File>()
          .where((f) => f.path.endsWith('.dart'))
          .toList();
      expect(files, isNotEmpty);
      final forbidden = RegExp(
        r'(\brole\s*==|\bisAdmin\b|\bisOwner\b|factory\s+\w+\.fromJson|package:http/|Dio\s*\(|datadog|statsd|features/(?!knowledge/))',
      );
      for (final file in files) {
        expect(
          forbidden.hasMatch(file.readAsStringSync()),
          isFalse,
          reason: '${file.path} violated NFR-1 or feature isolation rules',
        );
      }
    },
  );
}
