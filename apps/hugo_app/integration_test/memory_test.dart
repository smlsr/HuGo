// Ticket: FL-MEMORY
import 'dart:io';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/events.gen.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/app.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/router.dart';
import 'package:hugo_app/app/version_footer.dart';
import 'package:hugo_app/data/data.dart';
import 'package:hugo_app/features/memory/controller.dart';
import 'package:hugo_app/platform/build_info.dart';
import 'package:integration_test/integration_test.dart';
import 'package:material_ui/material_ui.dart';

const UiBuildInfo _buildInfo = UiBuildInfo(
  version: '0.1.0.80.123456789',
  baseVersion: '0.1.0',
  build: '80',
  commit: '1234567890abcdef1234567890abcdef12345678',
  shortHash: '123456789',
  buildDate: '2026-12-12T12:00:00Z',
);

bool get _isLiveStack =>
    const bool.fromEnvironment('INTEGRATION_LIVE') ||
    Platform.environment['INTEGRATION_LIVE'] == '1';

class _LiveEndpointController extends HugoEndpointController {
  _LiveEndpointController(this._baseUri);
  final Uri _baseUri;

  @override
  HugoEndpoint build() => HugoEndpoint.cloud(_baseUri);
}

class _FakeIntegrationMemoryDataSource implements MemoryDataSource {
  MemoryFile _file = MemoryFile(
    botId: 'bot_atlas',
    path: 'MEMORY.md',
    content: '# Atlas\nInitial note.',
    rev: 1,
    updatedAt: DateTime.utc(2026, 12, 12),
  );
  bool _memoryOn = true;

  final List<MemoryJournalEntry> _journal = <MemoryJournalEntry>[
    MemoryJournalEntry(
      id: '01J00000000000000000000010',
      botId: 'bot_atlas',
      path: 'MEMORY.md',
      before: 'Old',
      after: '# Atlas\nInitial note.',
      runId: 'run_int_1',
      actor: 'owner@acme.test',
      createdAt: DateTime.utc(2026, 12, 12),
    ),
  ];

  final Map<KnowledgeLayer, List<KnowledgeEntry>> _knowledge =
      <KnowledgeLayer, List<KnowledgeEntry>>{
    KnowledgeLayer.taskKnowledge: <KnowledgeEntry>[
      KnowledgeEntry(
        id: 'kn_int_task_1',
        layer: KnowledgeLayer.taskKnowledge,
        scopeId: 'task_release',
        key: 'checklist',
        title: 'Release Checklist',
        content: '# Task\nRun integration tests.',
        status: KnowledgeStatus.active,
        rev: 2,
        updatedBy: 'owner@acme.test',
        updatedAt: DateTime.utc(2026, 12, 12),
        createdAt: DateTime.utc(2026, 12, 12),
      ),
    ],
    KnowledgeLayer.globalKnowledge: <KnowledgeEntry>[
      KnowledgeEntry(
        id: 'kn_int_global_1',
        layer: KnowledgeLayer.globalKnowledge,
        scopeId: 'acct_acme',
        key: 'security',
        title: 'Org Policy',
        content: '# Global\nNo secret leaks.',
        status: KnowledgeStatus.active,
        rev: 1,
        updatedBy: 'owner@acme.test',
        updatedAt: DateTime.utc(2026, 12, 12),
        createdAt: DateTime.utc(2026, 12, 12),
      ),
    ],
  };

  @override
  Future<Bot?> getBot(String botId) async =>
      Bot(id: botId, name: 'Atlas', memoryOn: _memoryOn);

  @override
  Future<Bot> setBotMemoryOn(
    String botId, {
    required bool memoryOn,
    String? idempotencyKey,
  }) async {
    _memoryOn = memoryOn;
    return Bot(id: botId, name: 'Atlas', memoryOn: memoryOn);
  }

  @override
  Future<List<MemoryFile>> listMemoryFiles(String botId) async =>
      <MemoryFile>[_file];

  @override
  Future<MemoryFile> readMemoryFile(String botId, {String? path}) async =>
      _file;

  @override
  Future<MemoryFile> writeMemoryFile(
    String botId, {
    required String path,
    required String content,
    required int baseRev,
    String? idempotencyKey,
  }) async {
    _file = _file.copyWith(content: content, rev: baseRev + 1);
    _journal.add(
      MemoryJournalEntry(
        id: '01J000000000000000000000${10 + _journal.length}',
        botId: botId,
        path: path,
        before: 'Previous',
        after: content,
        runId: 'run_int_save',
        actor: 'owner@acme.test',
        createdAt: DateTime.utc(2026, 12, 12, 1),
      ),
    );
    return _file;
  }

  @override
  Future<MemoryFile> undoMemoryChange(
    String botId, {
    required String journalId,
    String? idempotencyKey,
  }) async {
    _file = _file.copyWith(
      content: '# Atlas\nRestored note.',
      rev: _file.rev + 1,
    );
    return _file;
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
  }) async =>
      _file;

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
  }) async =>
      KnowledgeEntry(
        id: 'kn_1',
        layer: request.layer,
        scopeId: request.scopeId ?? 'acct_acme',
        key: request.key,
        title: request.title ?? request.key,
        content: request.content,
        status: KnowledgeStatus.active,
        rev: 1,
        updatedBy: 'owner@acme.test',
        updatedAt: DateTime.utc(2026, 12, 12),
        createdAt: DateTime.utc(2026, 12, 12),
      );

  @override
  Future<List<KnowledgeRevision>> listKnowledgeRevisions(
    String entryId,
  ) async =>
      const <KnowledgeRevision>[];

  @override
  Future<KnowledgeEntry> undoKnowledgeEntry(
    String entryId, {
    required UndoKnowledgeEntryRequest request,
    String? idempotencyKey,
  }) async =>
      KnowledgeEntry(
        id: entryId,
        layer: KnowledgeLayer.taskKnowledge,
        scopeId: 'task_release',
        key: 'checklist',
        title: 'Release Checklist',
        content: '# Task\nRestored.',
        status: KnowledgeStatus.active,
        rev: 3,
        updatedBy: 'owner@acme.test',
        updatedAt: DateTime.utc(2026, 12, 12),
        createdAt: DateTime.utc(2026, 12, 12),
      );
}

void main() {
  IntegrationTestWidgetsFlutterBinding.ensureInitialized();

  testWidgets(
    'FL-MEMORY integration: signed-in owner opens /bots/bot_atlas/memory and exercises save, undo, toggle, layer tabs, and journal panel inside HugoAppShell',
    (WidgetTester tester) async {
      tester.view.physicalSize = const Size(1280, 900);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(() {
        tester.view.resetPhysicalSize();
        tester.view.resetDevicePixelRatio();
      });

      final baseUrl = Platform.environment['HUGO_BASE_URL'] ??
          const String.fromEnvironment(
            'HUGO_BASE_URL',
            defaultValue: 'https://hugo.localtest.me',
          );
      final botId = Platform.environment['HUGO_BOT_ID'] ?? 'bot_atlas';
      final tokenStore = InMemoryAuthTokenStore(
        AuthSessionTokens(
          accessToken: Platform.environment['HUGO_ACCESS_TOKEN'] ?? 'tok_owner',
          accountId: Platform.environment['HUGO_ACCOUNT_ID'] ?? 'acct_acme',
        ),
      );
      addTearDown(tokenStore.dispose);

      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            buildInfoProvider.overrideWithValue(_buildInfo),
            authTokenStoreProvider.overrideWithValue(tokenStore),
            initialRouteLocationProvider.overrideWithValue(
              HugoRoutes.botMemoryPath(botId),
            ),
            if (_isLiveStack)
              hugoEndpointProvider.overrideWith(
                () => _LiveEndpointController(Uri.parse(baseUrl)),
              )
            else ...[
              memoryDataSourceProvider.overrideWithValue(
                _FakeIntegrationMemoryDataSource(),
              ),
              allEventsProvider.overrideWith(
                (ref) => const Stream<HugoEvent>.empty(),
              ),
              fleetVersionFetcherProvider.overrideWithValue(
                () async => FleetReport(
                  status: 'ok',
                  service: 'hugo-cloud-api',
                  mode: 'live',
                  checkedAt: '2026-12-12T12:00:00Z',
                  version: _buildInfo.version,
                  allUp: true,
                  allVersionMatch: true,
                  totalServices: 1,
                  upServices: 1,
                  matchedServices: 1,
                  services: const <FleetServiceRow>[],
                  runnerd: const <FleetServiceRow>[],
                ),
              ),
              shellPermissionsProvider.overrideWith(
                (ref) async => ShellPermissions.fromPayload(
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
                ),
              ),
            ],
          ],
          child: const HugoApp(),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('bot-memory-page')), findsOneWidget);
      expect(find.byKey(const Key('memory-layer-tab')), findsOneWidget);

      if (!_isLiveStack) {
        await tester.enterText(
          find.byKey(const Key('memory-editor')),
          '# Atlas\nUpdated via integration.',
        );
        await tester.pump();
        await tester.tap(find.byKey(const Key('memory-save')));
        await tester.pumpAndSettle();

        await tester.tap(find.byKey(const Key('memory-undo')));
        await tester.pumpAndSettle();
        expect(find.textContaining('Restored note.'), findsOneWidget);

        await tester.tap(find.byKey(const Key('memory-journal-open')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('memory-journal-panel')), findsOneWidget);
        expect(find.textContaining('run_int_1'), findsOneWidget);

        await tester.tap(find.byKey(const Key('memory-toggle')));
        await tester.pumpAndSettle();
        expect(find.text('Memory Off'), findsOneWidget);

        await tester.tap(find.byKey(const Key('memory-layer-task_knowledge')));
        await tester.pumpAndSettle();
        expect(find.textContaining('Run integration tests.'), findsOneWidget);

        await tester.tap(find.byKey(const Key('memory-layer-global_knowledge')));
        await tester.pumpAndSettle();
        expect(find.textContaining('No secret leaks.'), findsOneWidget);
      }
    },
  );
}
