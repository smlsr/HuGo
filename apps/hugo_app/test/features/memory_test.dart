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
              ],
        ),
        _journal = List<MemoryJournalEntry>.from(
          journal ??
              <MemoryJournalEntry>[
                MemoryJournalEntry(
                  id: 'jnl_1',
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
  final List<MemoryJournalEntry> _journal;
  final Map<KnowledgeLayer, List<KnowledgeEntry>> _knowledge;
  Object? loadError;
  Object? saveError;
  Completer<List<MemoryFile>>? loadCompleter;
  bool memoryOn = true;

  int saveCalls = 0;
  int undoCalls = 0;
  int toggleCalls = 0;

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
    final restored = MemoryFile(
      botId: botId,
      path: 'MEMORY.md',
      content: '# Agent Memory\nRestored previous memory.',
      rev: 4,
      updatedAt: DateTime.utc(2026, 12, 12, 12, 1),
    );
    if (_files.isNotEmpty) {
      _files[0] = restored;
    }
    return restored;
  }

  @override
  Future<List<MemoryJournalEntry>> listMemoryJournal(
    String botId, {
    String? path,
  }) async =>
      List<MemoryJournalEntry>.unmodifiable(_journal);

  @override
  Future<MemoryFile?> getSharedMemory() async => null;

  @override
  Future<MemoryFile> putSharedMemory({
    required String content,
    required int baseRev,
    String? idempotencyKey,
  }) async {
    saveCalls++;
    if (saveError != null) throw saveError!;
    return MemoryFile(
      botId: 'acct_acme',
      path: 'shared/MEMORY.md',
      content: content,
      rev: baseRev + 1,
      updatedAt: DateTime.utc(2026, 12, 12, 12),
    );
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
  ) async =>
      <KnowledgeRevision>[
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

  @override
  Future<KnowledgeEntry> undoKnowledgeEntry(
    String entryId, {
    required UndoKnowledgeEntryRequest request,
    String? idempotencyKey,
  }) async {
    undoCalls++;
    final existing = _knowledge.values
        .expand((v) => v)
        .firstWhere((e) => e.id == entryId);
    return existing.copyWith(rev: existing.rev + 1);
  }
}

class _OfflineConnectivity extends ConnectivityStatusController {
  @override
  ConnectivityStatus build() => ConnectivityStatus.offline;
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
      'FL-MEMORY AC1 activating memory-save persists a new revision and displays 409 conflict banner on concurrent write',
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
      },
    );

    testWidgets(
      'FL-MEMORY AC2 activating memory-undo restores previous memory revision',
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

        await tester.tap(find.byKey(const Key('memory-undo')));
        await tester.pumpAndSettle();
        expect(ds.undoCalls, equals(1));
        expect(
          find.textContaining('Restored previous memory.'),
          findsOneWidget,
        );
      },
    );

    testWidgets(
      'FL-MEMORY AC3 renders 403/500 error with retry recovery and offline state cleanly',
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

        await tester.pumpWidget(
          _wrap(
            dataSource: _FakeMemoryDataSource(),
            permissions: _ownerPermissions(),
            initialConnectivity: ConnectivityStatus.offline,
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);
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
      'FL-MEMORY AC5 switches multi-layer tabs, opens learning journal with run provenance, toggles memory, and handles MemoryChangedEvent',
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

        await tester.tap(find.byKey(const Key('memory-toggle')));
        await tester.pumpAndSettle();
        expect(ds.toggleCalls, equals(1));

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

        expect(
          logger.records.any((r) => r.event == kMemoryLogEvent),
          isTrue,
        );
      },
    );

    testWidgets(
      'FL-MEMORY AC6 renders loading and empty states cleanly and satisfies static NFR invariants',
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

        final dir = Directory('${Directory.current.path}/lib/features/memory');
        final files = dir
            .listSync(recursive: true)
            .whereType<File>()
            .where((f) => f.path.endsWith('.dart'));
        for (final file in files) {
          final src = file.readAsStringSync();
          expect(
            RegExp(r'\b(role\s*==|\.role\b|isAdmin\b|isOwner\b)').hasMatch(src),
            isFalse,
          );
          expect(RegExp(r'factory\s+\w+\.fromJson\s*\(').hasMatch(src), isFalse);
          expect(src.contains('../models/'), isFalse);
          expect(src.contains('../devices/'), isFalse);
        }
      },
    );
  });
}
