// Ticket: FL-MEMORY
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
import 'package:material_ui/material_ui.dart';

const UiBuildInfo _buildInfo = UiBuildInfo(
  version: '0.1.0.80.123456789',
  baseVersion: '0.1.0',
  build: '80',
  commit: '1234567890abcdef1234567890abcdef12345678',
  shortHash: '123456789',
  buildDate: '2026-12-12T12:00:00Z',
);

class _FakeIntegrationMemoryDataSource implements MemoryDataSource {
  MemoryFile _file = MemoryFile(
    botId: 'bot_atlas',
    path: 'MEMORY.md',
    content: '# Atlas\nInitial note.',
    rev: 1,
    updatedAt: DateTime.utc(2026, 12, 12),
  );

  @override
  Future<Bot?> getBot(String botId) async =>
      Bot(id: botId, name: 'Atlas', memoryOn: true);

  @override
  Future<Bot> setBotMemoryOn(
    String botId, {
    required bool memoryOn,
    String? idempotencyKey,
  }) async =>
      Bot(id: botId, name: 'Atlas', memoryOn: memoryOn);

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
    return _file;
  }

  @override
  Future<MemoryFile> undoMemoryChange(
    String botId, {
    required String journalId,
    String? idempotencyKey,
  }) async =>
      _file;

  @override
  Future<List<MemoryJournalEntry>> listMemoryJournal(
    String botId, {
    String? path,
  }) async =>
      <MemoryJournalEntry>[
        MemoryJournalEntry(
          id: 'jnl_int_1',
          botId: botId,
          path: 'MEMORY.md',
          before: 'Old',
          after: 'Initial note.',
          runId: 'run_int_1',
          actor: 'owner@acme.test',
          createdAt: DateTime.utc(2026, 12, 12),
        ),
      ];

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
      const <KnowledgeEntry>[];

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
        layer: KnowledgeLayer.agentKnowledge,
        scopeId: 'bot_atlas',
        key: 'default',
        title: 'default',
        content: '',
        status: KnowledgeStatus.active,
        rev: 2,
        updatedBy: 'owner@acme.test',
        updatedAt: DateTime.utc(2026, 12, 12),
        createdAt: DateTime.utc(2026, 12, 12),
      );
}

void main() {
  testWidgets(
    'FL-MEMORY integration: signed-in owner opens /bots/bot_atlas/memory, switches layers, and opens journal panel inside HugoAppShell',
    (WidgetTester tester) async {
      tester.view.physicalSize = const Size(1280, 900);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(() {
        tester.view.resetPhysicalSize();
        tester.view.resetDevicePixelRatio();
      });

      final tokenStore = InMemoryAuthTokenStore(
        const AuthSessionTokens(
          accessToken: 'tok_owner',
          accountId: 'acct_acme',
        ),
      );
      addTearDown(tokenStore.dispose);

      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            buildInfoProvider.overrideWithValue(_buildInfo),
            authTokenStoreProvider.overrideWithValue(tokenStore),
            initialRouteLocationProvider.overrideWithValue(
              HugoRoutes.botMemoryPath('bot_atlas'),
            ),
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
          child: const HugoApp(),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('bot-memory-page')), findsOneWidget);
      expect(find.byKey(const Key('memory-layer-tab')), findsOneWidget);

      await tester.tap(find.byKey(const Key('memory-journal-open')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('memory-journal-panel')), findsOneWidget);
      expect(find.textContaining('run_int_1'), findsOneWidget);
    },
  );
}
