// Ticket: FL-MEMORY
import 'dart:async';
import 'dart:io';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/events.gen.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/data/data.dart';
import 'package:hugo_app/features/memory/controller.dart';
import 'package:hugo_app/features/memory/screen.dart';
import 'package:hugo_app/platform/build_info.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

const UiBuildInfo _testBuildInfo = UiBuildInfo(
  version: '0.1.0.80.abcdef123',
  baseVersion: '0.1.0',
  build: '80',
  commit: 'abcdef1234567890abcdef1234567890abcdef12',
  shortHash: 'abcdef123',
  buildDate: '2026-12-12T12:00:00Z',
);

ShellPermissions _ownerPermissions() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <String>[
          'memory:read',
          'memory:write',
          'knowledge:read',
          'knowledge:write',
          'knowledge:admin',
          'bot:write',
        ],
      },
    );

ShellPermissions _memberPermissions() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <String>[
          'memory:read',
          'memory:write',
          'knowledge:read',
          'knowledge:write',
          'bot:write',
        ],
      },
    );

ShellPermissions _viewerPermissions() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <String>['memory:read', 'knowledge:read'],
      },
    );

class _FakeMemoryDataSource implements MemoryDataSource {
  _FakeMemoryDataSource({
    List<MemoryFile>? files,
    this.sharedMemory,
    List<MemoryJournalEntry>? journal,
    Map<KnowledgeLayer, List<KnowledgeEntry>>? knowledge,
    this.loadError,
    this.loadCompleter,
  })  : _files = List<MemoryFile>.from(
          files ??
              <MemoryFile>[
                MemoryFile(
                  botId: 'bot_atlas',
                  path: 'MEMORY.md',
                  content: '# Agent Memory\nAlways cite tickets.',
                  rev: 3,
                  updatedAt: DateTime.utc(2026, 12, 12, 10),
                ),
                MemoryFile(
                  botId: 'bot_atlas',
                  path: 'SOUL.md',
                  content: '# Soul\nBe concise.',
                  rev: 1,
                  updatedAt: DateTime.utc(2026, 12, 12, 9),
                ),
              ],
        ),
        _journal = List<MemoryJournalEntry>.from(
          journal ??
              <MemoryJournalEntry>[
                MemoryJournalEntry(
                  id: '01J00000000000000000000001',
                  botId: 'bot_atlas',
                  path: 'MEMORY.md',
                  before: 'Old note.',
                  after: 'Cite issues.',
                  runId: 'run_87',
                  actor: 'bot:atlas',
                  createdAt: DateTime.utc(2026, 12, 12, 9),
                ),
                MemoryJournalEntry(
                  id: '01J00000000000000000000002',
                  botId: 'bot_atlas',
                  path: 'MEMORY.md',
                  before: 'Cite issues.',
                  after: 'Always cite tickets.',
                  runId: 'run_88',
                  actor: 'bot:atlas',
                  createdAt: DateTime.utc(2026, 12, 12, 10),
                ),
              ],
        ),
        _knowledge = Map<KnowledgeLayer, List<KnowledgeEntry>>.from(
          knowledge ??
              <KnowledgeLayer, List<KnowledgeEntry>>{
                KnowledgeLayer.agentKnowledge: <KnowledgeEntry>[
                  // Mirrored key matching MEMORY.md MUST be filtered out so
                  // putKnowledgeEntry can never wedge the Markdown file.
                  KnowledgeEntry(
                    id: 'kn_mirrored_memory_md',
                    layer: KnowledgeLayer.agentKnowledge,
                    scopeId: 'bot_atlas',
                    key: 'MEMORY.md',
                    title: 'Mirrored MEMORY.md',
                    content: '# Mirrored',
                    status: KnowledgeStatus.active,
                    rev: 3,
                    updatedBy: 'bot:atlas',
                    updatedAt: DateTime.utc(2026, 12, 12, 10),
                    createdAt: DateTime.utc(2026, 12, 12, 8),
                  ),
                  KnowledgeEntry(
                    id: 'kn_agent_custom_1',
                    layer: KnowledgeLayer.agentKnowledge,
                    scopeId: 'bot_atlas',
                    key: 'playbook/triage',
                    title: 'Triage playbook',
                    content: '# Agent Structured\nTriage P0s first.',
                    status: KnowledgeStatus.active,
                    rev: 2,
                    updatedBy: 'owner@acme.test',
                    updatedAt: DateTime.utc(2026, 12, 12, 10),
                    createdAt: DateTime.utc(2026, 12, 12, 8),
                  ),
                ],
                KnowledgeLayer.taskKnowledge: <KnowledgeEntry>[
                  KnowledgeEntry(
                    id: 'kn_task_1',
                    layer: KnowledgeLayer.taskKnowledge,
                    scopeId: 'task_release',
                    key: 'runbook',
                    title: 'Release runbook',
                    content: '# Task Knowledge\nRun flutter test before PR.',
                    status: KnowledgeStatus.active,
                    rev: 2,
                    sourceRunId: 'run_90',
                    updatedBy: 'owner@acme.test',
                    updatedAt: DateTime.utc(2026, 12, 12, 9),
                    createdAt: DateTime.utc(2026, 12, 12, 8),
                  ),
                ],
                KnowledgeLayer.globalKnowledge: <KnowledgeEntry>[
                  KnowledgeEntry(
                    id: 'kn_global_1',
                    layer: KnowledgeLayer.globalKnowledge,
                    scopeId: 'acct_acme',
                    key: 'security',
                    title: 'Org security rules',
                    content: '# Global Knowledge\nNever leak secrets.',
                    status: KnowledgeStatus.active,
                    rev: 1,
                    updatedBy: 'owner@acme.test',
                    updatedAt: DateTime.utc(2026, 12, 12, 8),
                    createdAt: DateTime.utc(2026, 12, 12, 8),
                  ),
                ],
              },
        );

  final List<MemoryFile> _files;
  MemoryFile? sharedMemory;
  final List<MemoryJournalEntry> _journal;
  final Map<KnowledgeLayer, List<KnowledgeEntry>> _knowledge;
  Object? loadError;
  Object? saveError;
  Completer<List<MemoryFile>>? loadCompleter;
  bool memoryOn = true;

  int listCalls = 0;
  int saveCalls = 0;
  int undoCalls = 0;
  int toggleCalls = 0;
  int revisionListCalls = 0;
  final List<String?> journalPathsRequested = <String?>[];
  String? lastMemoryUndoJournalId;
  UndoKnowledgeEntryRequest? lastKnowledgeUndoRequest;
  PutKnowledgeEntryRequest? lastKnowledgePutRequest;

  @override
  Future<Bot?> getBot(String botId) async => Bot(
        id: botId,
        name: 'Atlas',
        memoryOn: memoryOn,
      );

  @override
  Future<Bot> setBotMemoryOn(
    String botId, {
    required bool memoryOn,
    String? idempotencyKey,
  }) async {
    toggleCalls++;
    this.memoryOn = memoryOn;
    return Bot(id: botId, name: 'Atlas', memoryOn: memoryOn);
  }

  @override
  Future<List<MemoryFile>> listMemoryFiles(String botId) async {
    listCalls++;
    if (loadCompleter != null) return loadCompleter!.future;
    if (loadError != null) throw loadError!;
    return List<MemoryFile>.unmodifiable(_files);
  }

  @override
  Future<MemoryFile> readMemoryFile(String botId, {String? path}) async {
    final target = path ?? 'MEMORY.md';
    return _files.firstWhere(
      (f) => f.path == target,
      orElse: () => MemoryFile(
        botId: botId,
        path: target,
        content: '',
        rev: 0,
        updatedAt: DateTime.utc(2026, 12, 12),
      ),
    );
  }

  @override
  Future<MemoryFile> writeMemoryFile(
    String botId, {
    required String path,
    required String content,
    required int baseRev,
    String? idempotencyKey,
  }) async {
    saveCalls++;
    if (saveError != null) throw saveError!;
    final idx = _files.indexWhere((f) => f.path == path);
    final updated = MemoryFile(
      botId: botId,
      path: path,
      content: content,
      rev: baseRev + 1,
      updatedAt: DateTime.utc(2026, 12, 12, 12),
    );
    if (idx >= 0) {
      _files[idx] = updated;
    } else {
      _files.add(updated);
    }
    return updated;
  }

  @override
  Future<MemoryFile> undoMemoryChange(
    String botId, {
    required String journalId,
    String? idempotencyKey,
  }) async {
    undoCalls++;
    lastMemoryUndoJournalId = journalId;
    final entry = _journal.firstWhere(
      (e) => e.id == journalId,
      orElse: () => _journal.last,
    );
    final restored = MemoryFile(
      botId: botId,
      path: entry.path,
      content: '# Agent Memory\nRestored previous memory.',
      rev: 4,
      updatedAt: DateTime.utc(2026, 12, 12, 12, 1),
    );
    final idx = _files.indexWhere((f) => f.path == entry.path);
    if (idx >= 0) {
      _files[idx] = restored;
    }
    _journal.add(
      MemoryJournalEntry(
        id: '01J0000000000000000000099$undoCalls',
        botId: botId,
        path: entry.path,
        before: entry.after,
        after: restored.content,
        actor: 'undo:$journalId',
        createdAt: DateTime.utc(2026, 12, 12, 12, 1 + undoCalls),
      ),
    );
    return restored;
  }

  @override
  Future<List<MemoryJournalEntry>> listMemoryJournal(
    String botId, {
    String? path,
  }) async {
    journalPathsRequested.add(path);
    if (path != null && path.startsWith('shared/')) {
      throw const HugoApiException(
        statusCode: 422,
        message: 'shared memory paths are not indexed under bot journal routes',
      );
    }
    final filtered = path == null
        ? _journal
        : _journal.where((e) => e.path == path).toList(growable: false);
    return List<MemoryJournalEntry>.unmodifiable(filtered);
  }

  @override
  Future<MemoryFile?> getSharedMemory() async => sharedMemory;

  @override
  Future<MemoryFile> putSharedMemory({
    required String content,
    required int baseRev,
    String? idempotencyKey,
  }) async {
    saveCalls++;
    if (saveError != null) throw saveError!;
    final updated = MemoryFile(
      botId: 'acct_acme',
      path: 'shared/MEMORY.md',
      content: content,
      rev: baseRev + 1,
      updatedAt: DateTime.utc(2026, 12, 12, 12),
    );
    sharedMemory = updated;
    return updated;
  }

  @override
  Future<List<KnowledgeEntry>> listKnowledgeEntries({
    required KnowledgeLayer layer,
    String? scopeId,
  }) async =>
      List<KnowledgeEntry>.unmodifiable(
        _knowledge[layer] ?? const <KnowledgeEntry>[],
      );

  @override
  Future<KnowledgeEntry> putKnowledgeEntry(
    PutKnowledgeEntryRequest request, {
    String? idempotencyKey,
  }) async {
    saveCalls++;
    lastKnowledgePutRequest = request;
    if (saveError != null) throw saveError!;
    final list = _knowledge.putIfAbsent(request.layer, () => <KnowledgeEntry>[]);
    final idx = list.indexWhere((e) => e.key == request.key);
    final nextRev = (idx >= 0 ? list[idx].rev : 0) + 1;
    final entry = KnowledgeEntry(
      id: idx >= 0 ? list[idx].id : 'kn_new_$saveCalls',
      layer: request.layer,
      scopeId: request.scopeId ?? 'acct_acme',
      key: request.key,
      title: request.title ?? request.key,
      content: request.content,
      status: KnowledgeStatus.active,
      rev: nextRev,
      updatedBy: 'owner@acme.test',
      updatedAt: DateTime.utc(2026, 12, 12, 12),
      createdAt: DateTime.utc(2026, 12, 12, 12),
    );
    if (idx >= 0) {
      list[idx] = entry;
    } else {
      list.add(entry);
    }
    return entry;
  }

  @override
  Future<List<KnowledgeRevision>> listKnowledgeRevisions(
    String entryId,
  ) async {
    revisionListCalls++;
    return <KnowledgeRevision>[
      KnowledgeRevision(
        id: 'rev_1',
        entryId: entryId,
        layer: KnowledgeLayer.taskKnowledge,
        scopeId: 'task_release',
        key: 'runbook',
        rev: 2,
        before: 'Old checklist',
        after: 'Run flutter test before PR.',
        summary: 'Updated checklist',
        runId: 'run_90',
        actor: 'owner@acme.test',
        createdAt: DateTime.utc(2026, 12, 12, 9),
      ),
    ];
  }

  @override
  Future<KnowledgeEntry> undoKnowledgeEntry(
    String entryId, {
    required UndoKnowledgeEntryRequest request,
    String? idempotencyKey,
  }) async {
    undoCalls++;
    lastKnowledgeUndoRequest = request;
    final list = _knowledge.values.firstWhere(
      (items) => items.any((e) => e.id == entryId),
    );
    final idx = list.indexWhere((e) => e.id == entryId);
    final existing = list[idx];
    final updated = request.archiveOnRev1 == true
        ? existing.copyWith(
            rev: existing.rev + 1,
            content: '',
            status: KnowledgeStatus.archived,
          )
        : existing.copyWith(
            rev: existing.rev + 1,
            content: 'Restored to rev ${request.targetRev ?? 1}',
          );
    list[idx] = updated;
    return updated;
  }
}

class _OfflineConnectivity extends ConnectivityStatusController {
  @override
  ConnectivityStatus build() => ConnectivityStatus.offline;
}

Directory _locateAppDir() {
  final current = Directory.current;
  if (File('${current.path}/pubspec.yaml').existsSync() &&
      Directory('${current.path}/lib/features').existsSync()) {
    return current;
  }
  final nested = Directory('${current.path}/apps/hugo_app');
  if (nested.existsSync() &&
      Directory('${nested.path}/lib/features').existsSync()) {
    return nested;
  }
  throw StateError('Could not locate apps/hugo_app from ${current.path}');
}

Widget _wrap({
  required _FakeMemoryDataSource dataSource,
  required ShellPermissions permissions,
  Stream<HugoEvent>? events,
  MemoryHugoDataLogger? logger,
  ConnectivityStatus initialConnectivity = ConnectivityStatus.online,
}) {
  return ProviderScope(
    key: UniqueKey(),
    overrides: [
      buildInfoProvider.overrideWithValue(_testBuildInfo),
      memoryDataSourceProvider.overrideWithValue(dataSource),
      shellPermissionsProvider.overrideWith((ref) async => permissions),
      allEventsProvider.overrideWith(
        (ref) => events ?? const Stream<HugoEvent>.empty(),
      ),
      if (logger != null) hugoDataLoggerProvider.overrideWithValue(logger),
      if (initialConnectivity == ConnectivityStatus.offline)
        connectivityStatusProvider.overrideWith(_OfflineConnectivity.new),
    ],
    child: MaterialApp(
      theme: HugoTheme.light(),
      home: const Scaffold(
        body: MemoryScreen(botId: 'bot_atlas', animateSkeleton: false),
      ),
    ),
  );
}

void main() {
  group('FL-MEMORY (S18 Memory & Multi-layer Knowledge)', () {
    testWidgets(
      'FL-MEMORY AC1 activating memory-save persists a new revision, displays 409 conflict banner, and updates shared/MEMORY.md without 422 journal calls',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final ds = _FakeMemoryDataSource(
          sharedMemory: MemoryFile(
            botId: 'acct_acme',
            path: 'shared/MEMORY.md',
            content: '# Shared\nOrg wide note.',
            rev: 1,
            updatedAt: DateTime.utc(2026, 12, 12, 8),
          ),
        );
        await tester.pumpWidget(
          _wrap(dataSource: ds, permissions: _ownerPermissions()),
        );
        await tester.pumpAndSettle();

        await tester.enterText(
          find.byKey(const Key('memory-editor')),
          '# Agent Memory\nUpdated standing note.',
        );
        await tester.pump();
        await tester.tap(find.byKey(const Key('memory-save')));
        await tester.pumpAndSettle();
        expect(ds.saveCalls, equals(1));

        ds.saveError = const HugoApiException(
          statusCode: 409,
          message: 'Conflict',
        );
        await tester.enterText(
          find.byKey(const Key('memory-editor')),
          '# Agent Memory\nConflicting edit.',
        );
        await tester.pump();
        await tester.tap(find.byKey(const Key('memory-save')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('memory-conflict-banner')), findsOneWidget);

        ds.saveError = null;
        await tester.tap(find.byKey(const Key('memory-conflict-reload')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('memory-conflict-banner')), findsNothing);

        // Select shared/MEMORY.md: journal & undo must be skipped/disabled, save updates rev cleanly.
        await tester.tap(find.byKey(const Key('memory-file-shared/MEMORY.md')));
        await tester.pumpAndSettle();
        expect(
          ds.journalPathsRequested.any((p) => p != null && p.startsWith('shared/')),
          isFalse,
        );
        await tester.enterText(
          find.byKey(const Key('memory-editor')),
          '# Shared\nUpdated shared note.',
        );
        await tester.pump();
        await tester.tap(find.byKey(const Key('memory-save')));
        await tester.pumpAndSettle();
        expect(find.text('rev 2'), findsWidgets);
        expect(
          ds.journalPathsRequested.any((p) => p != null && p.startsWith('shared/')),
          isFalse,
        );
      },
    );

    testWidgets(
      'FL-MEMORY AC2 activating memory-undo restores previous revision, skips undo:* rows on second undo, and sends targetRev/archiveOnRev1 on knowledge layers',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final ds = _FakeMemoryDataSource();
        await tester.pumpWidget(
          _wrap(dataSource: ds, permissions: _ownerPermissions()),
        );
        await tester.pumpAndSettle();

        // Initial load passes path filter to listMemoryJournal.
        expect(ds.journalPathsRequested.first, equals('MEMORY.md'));

        // First undo reverts latest non-undo entry (`...00002`).
        await tester.tap(find.byKey(const Key('memory-undo')));
        await tester.pumpAndSettle();
        expect(ds.undoCalls, equals(1));
        expect(ds.lastMemoryUndoJournalId, equals('01J00000000000000000000002'));
        expect(
          find.textContaining('Restored previous memory.'),
          findsOneWidget,
        );

        // Second undo skips `undo:...00002` and `...00002`, reverting `...00001` instead of redoing!
        await tester.tap(find.byKey(const Key('memory-undo')));
        await tester.pumpAndSettle();
        expect(ds.undoCalls, equals(2));
        expect(ds.lastMemoryUndoJournalId, equals('01J00000000000000000000001'));

        // Task knowledge rev == 2 undo passes targetRev = 1 and refreshes revisions.
        await tester.tap(find.byKey(const Key('memory-layer-task_knowledge')));
        await tester.pumpAndSettle();
        final revsBeforeTaskUndo = ds.revisionListCalls;
        await tester.tap(find.byKey(const Key('memory-undo')));
        await tester.pumpAndSettle();
        expect(ds.lastKnowledgeUndoRequest?.targetRev, equals(1));
        expect(ds.lastKnowledgeUndoRequest?.expectedRev, equals(2));
        expect(ds.revisionListCalls, greaterThan(revsBeforeTaskUndo));

        // Global knowledge rev == 1 undo passes archiveOnRev1: true and omits targetRev.
        await tester.tap(find.byKey(const Key('memory-layer-global_knowledge')));
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const Key('memory-undo')));
        await tester.pumpAndSettle();
        expect(ds.lastKnowledgeUndoRequest?.archiveOnRev1, isTrue);
        expect(ds.lastKnowledgeUndoRequest?.targetRev, isNull);
      },
    );

    testWidgets(
      'FL-MEMORY AC3 renders 403/500 error with retry recovery and offline fallback with online auto-reload',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final ds = _FakeMemoryDataSource(
          loadError: const HugoApiException(statusCode: 403, message: 'Denied'),
        );
        await tester.pumpWidget(
          _wrap(dataSource: ds, permissions: _ownerPermissions()),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-error')), findsOneWidget);

        ds.loadError = null;
        await tester.tap(find.byKey(const Key('screen-error-retry')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);

        final offlineDs = _FakeMemoryDataSource();
        final container = ProviderContainer(
          overrides: [
            buildInfoProvider.overrideWithValue(_testBuildInfo),
            memoryDataSourceProvider.overrideWithValue(offlineDs),
            shellPermissionsProvider.overrideWith(
              (ref) async => _ownerPermissions(),
            ),
            allEventsProvider.overrideWith(
              (ref) => const Stream<HugoEvent>.empty(),
            ),
            connectivityStatusProvider.overrideWith(_OfflineConnectivity.new),
          ],
        );
        addTearDown(container.dispose);

        await tester.pumpWidget(
          UncontrolledProviderScope(
            container: container,
            child: MaterialApp(
              theme: HugoTheme.light(),
              home: const Scaffold(
                body: MemoryScreen(botId: 'bot_atlas', animateSkeleton: false),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);
        expect(offlineDs.listCalls, equals(0));

        container
            .read(connectivityStatusProvider.notifier)
            .setStatus(ConnectivityStatus.online);
        await tester.pumpAndSettle();
        expect(offlineDs.listCalls, greaterThanOrEqualTo(1));
        expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);
      },
    );

    testWidgets(
      'FL-MEMORY AC4 enforces Casbin gating for viewer@acme.test and D-043 knowledge:admin on global_knowledge',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        await tester.pumpWidget(
          _wrap(
            dataSource: _FakeMemoryDataSource(),
            permissions: _viewerPermissions(),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('memory-save')), findsNothing);
        expect(find.byKey(const Key('memory-undo')), findsNothing);
        expect(find.byKey(const Key('memory-toggle')), findsNothing);

        await tester.pumpWidget(
          _wrap(
            dataSource: _FakeMemoryDataSource(),
            permissions: _memberPermissions(),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('memory-save')), findsOneWidget);

        await tester.tap(find.byKey(const Key('memory-layer-global_knowledge')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('memory-save')), findsNothing);
        expect(
          find.byKey(const Key('memory-global-readonly-banner')),
          findsOneWidget,
        );
      },
    );

    testWidgets(
      'FL-MEMORY AC5 exercises memory-layer-tab, structured agent_knowledge (excluding mirrored keys), learning journal, memory-toggle UI change, and MemoryChangedEvent UI conflict banner',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final eventsController = StreamController<HugoEvent>.broadcast();
        addTearDown(eventsController.close);
        final logger = MemoryHugoDataLogger();
        final ds = _FakeMemoryDataSource();

        await tester.pumpWidget(
          _wrap(
            dataSource: ds,
            permissions: _ownerPermissions(),
            events: eventsController.stream,
            logger: logger,
          ),
        );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('memory-layer-tab')), findsOneWidget);

        // Mirrored agent_knowledge entry (`MEMORY.md`) is excluded; non-mirrored entry renders & edits with scopeId == botId.
        expect(
          find.byKey(const Key('knowledge-entry-kn_mirrored_memory_md')),
          findsNothing,
        );
        expect(
          find.byKey(const Key('knowledge-entry-kn_agent_custom_1')),
          findsOneWidget,
        );
        await tester.tap(
          find.byKey(const Key('knowledge-entry-kn_agent_custom_1')),
        );
        await tester.pumpAndSettle();
        expect(find.textContaining('Triage P0s first.'), findsOneWidget);
        await tester.tap(find.byKey(const Key('memory-save')));
        await tester.pumpAndSettle();
        expect(ds.lastKnowledgePutRequest?.scopeId, equals('bot_atlas'));

        // Switch layers via memory-layer-tab items.
        await tester.tap(find.byKey(const Key('memory-layer-task_knowledge')));
        await tester.pumpAndSettle();
        expect(
          find.textContaining('Run flutter test before PR.'),
          findsOneWidget,
        );

        await tester.tap(find.byKey(const Key('memory-layer-agent_knowledge')));
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const Key('memory-journal-open')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('memory-journal-panel')), findsOneWidget);
        expect(find.textContaining('run_88'), findsOneWidget);

        // Toggle memory switch and assert visible pill + banner state change.
        expect(find.text('Memory On'), findsOneWidget);
        await tester.tap(find.byKey(const Key('memory-toggle')));
        await tester.pumpAndSettle();
        expect(ds.toggleCalls, equals(1));
        expect(find.text('Memory Off'), findsOneWidget);
        expect(find.text('Bot memory paused.'), findsOneWidget);

        // Emit live MemoryChangedEvent and assert visible conflict banner appears.
        eventsController.add(
          MemoryChangedEvent(
            accountId: 'acct_acme',
            deviceId: 'dev_1',
            seq: 3,
            fence: 1,
            at: DateTime.utc(2026, 12, 12, 12, 10),
            botId: 'bot_atlas',
            data: const MemoryChangedData(path: 'MEMORY.md', rev: 5),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('memory-conflict-banner')), findsOneWidget);
        expect(find.textContaining('New revision (5)'), findsOneWidget);

        expect(
          logger.records.any((r) => r.event == kMemoryLogEvent),
          isTrue,
        );
      },
    );

    testWidgets(
      'FL-MEMORY AC6 renders loading and empty states cleanly and satisfies full static NFR-1 invariants',
      (WidgetTester tester) async {
        final completer = Completer<List<MemoryFile>>();
        final emptyDs = _FakeMemoryDataSource(
          files: const <MemoryFile>[],
          journal: const <MemoryJournalEntry>[],
          knowledge: const <KnowledgeLayer, List<KnowledgeEntry>>{},
          loadCompleter: completer,
        );
        await tester.pumpWidget(
          _wrap(dataSource: emptyDs, permissions: _ownerPermissions()),
        );
        await tester.pump();
        expect(find.byKey(const Key('bot-memory-page')), findsOneWidget);
        expect(find.byKey(const Key('screen-state-loading')), findsOneWidget);

        completer.complete(const <MemoryFile>[]);
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-empty')), findsOneWidget);

        final appDir = _locateAppDir();
        final dir = Directory('${appDir.path}/lib/features/memory');
        expect(dir.existsSync(), isTrue);
        final files = dir
            .listSync(recursive: true)
            .whereType<File>()
            .where((f) => f.path.endsWith('.dart'))
            .toList(growable: false);
        expect(files, isNotEmpty);

        final forbiddenTelemetry = RegExp(
          r'\b(datadog|dd_trace|statsd|prometheus|firebase_analytics|sentry_flutter|mixpanel)\b',
          caseSensitive: false,
        );
        final forbiddenRoleCheck = RegExp(
          r'''(\brole\s*(?:==|!=)\s*['"](?:owner|admin|member|viewer|auditor|operator)['"]|\b(?:isAdmin|isOwner|isOperator|isViewer|isMember)\b)''',
          caseSensitive: false,
        );
        final forbiddenHandwrittenDto = RegExp(r'factory\s+\w+\.fromJson\s*\(');
        final forbiddenHardcodedVersion = RegExp(
          r'''['"]v?\d+\.\d+\.\d+\.\d+\.[0-9a-f]{7,}['"]''',
        );
        final forbiddenDirectHttp = RegExp(
          r'\b(package:http/|HttpClient\s*\(|Dio\s*\()',
        );

        for (final file in files) {
          final src = file.readAsStringSync();
          expect(forbiddenTelemetry.hasMatch(src), isFalse);
          expect(forbiddenRoleCheck.hasMatch(src), isFalse);
          expect(forbiddenHandwrittenDto.hasMatch(src), isFalse);
          expect(forbiddenHardcodedVersion.hasMatch(src), isFalse);
          expect(forbiddenDirectHttp.hasMatch(src), isFalse);
          expect(src.contains('../models/'), isFalse);
          expect(src.contains('../devices/'), isFalse);
        }
      },
    );

    testWidgets(
      'FL-MEMORY manual Refresh recovers from transient offline error and restores connectivityStatusProvider to online',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final ds = _FakeMemoryDataSource(
          loadError: const HugoApiException(
            message: 'network unreachable',
            isOffline: true,
          ),
        );
        final container = ProviderContainer(
          overrides: [
            buildInfoProvider.overrideWithValue(_testBuildInfo),
            memoryDataSourceProvider.overrideWithValue(ds),
            shellPermissionsProvider.overrideWith(
              (ref) async => _ownerPermissions(),
            ),
            allEventsProvider.overrideWith(
              (ref) => const Stream<HugoEvent>.empty(),
            ),
          ],
        );
        addTearDown(container.dispose);

        await tester.pumpWidget(
          UncontrolledProviderScope(
            container: container,
            child: MaterialApp(
              theme: HugoTheme.light(),
              home: const Scaffold(
                body: MemoryScreen(botId: 'bot_atlas', animateSkeleton: false),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);
        expect(
          container.read(connectivityStatusProvider),
          equals(ConnectivityStatus.offline),
        );
        final callsBeforeRefresh = ds.listCalls;

        ds.loadError = null;
        await tester.tap(find.text('Refresh'));
        await tester.pumpAndSettle();

        expect(ds.listCalls, equals(callsBeforeRefresh + 1));
        expect(
          container.read(connectivityStatusProvider),
          equals(ConnectivityStatus.online),
        );
        expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);
      },
    );
  });
}
