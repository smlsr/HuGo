// Ticket: CAP-COLLAB-UI-05
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/app.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/router.dart';
import 'package:hugo_app/app/version_footer.dart';
import 'package:hugo_app/data/api_provider.dart';
import 'package:hugo_app/data/repos/collab_repositories.dart';
import 'package:hugo_app/features/prompts/prompts.dart';
import 'package:hugo_app/platform/build_info.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

class _FakePromptsRepository implements PromptsRepository {
  @override
  Future<RunPromptPack> getRunPromptPack(String runId) async {
    return RunPromptPack(
      runId: runId,
      botId: 'atlas',
      packSha: 'sha256:pack123456',
      timezone: 'America/New_York',
      blocks: <PromptBlock>[
        PromptBlock(
          slotId: 'agent.identity',
          placement: PromptPlacement.systemStable,
          text: 'You are @atlas.',
          checksum: 'sha256:slot1',
        ),
      ],
      stages: <PipelineStageTrace>[
        PipelineStageTrace(
          stage: PromptStage.assemble,
          outcome: PipelineOutcome.ok,
          latencyMs: 12,
        ),
      ],
      sideCalls: <PromptSideCallTrace>[
        PromptSideCallTrace(
          slotId: 'memory.recall',
          modelRef: 'fast-mini',
          outcome: PipelineOutcome.ok,
        ),
      ],
    );
  }
}

const UiBuildInfo _testBuildInfo = UiBuildInfo(
  version: '0.1.0.80.123456789',
  baseVersion: '0.1.0',
  build: '80',
  commit: '1234567890abcdef1234567890abcdef12345678',
  shortHash: '123456789',
  buildDate: '2026-12-12T12:00:00Z',
);

ShellPermissions _perms(List<String> list) => ShellPermissions.fromPayload(
      <String, Object?>{'permissions': list},
    );

void main() {
  group('CAP-COLLAB-UI-05 — Flutter Run Prompt Pack Viewer & CR-018 Router', () {
    testWidgets(
      'CAP-COLLAB-UI-05 AC4 PromptPackViewerScreen renders pack_sha, stages, side calls, blocks, states, and Casbin gating',
      (WidgetTester tester) async {
        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              promptsRepositoryProvider.overrideWithValue(
                _FakePromptsRepository(),
              ),
              shellPermissionsProvider.overrideWith(
                (ref) async => _perms(const <String>['prompt:read']),
              ),
            ],
            child: MaterialApp(
              theme: HugoTheme.build(mode: HugoThemeMode.light),
              home: const Scaffold(
                body: PromptPackViewerScreen(runId: 'run-99'),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('screen-prompt-pack')), findsOneWidget);
        expect(find.byKey(const Key('prompt-pack-sha')), findsOneWidget);
        expect(find.text('sha256:pack123456'), findsOneWidget);
        expect(find.text('agent.identity'), findsOneWidget);
        expect(find.text('You are @atlas.'), findsOneWidget);
        expect(find.textContaining('memory.recall'), findsOneWidget);

        // Toggle slot visibility via prompt-pack-open.
        await tester.tap(find.byKey(const Key('prompt-pack-open')));
        await tester.pumpAndSettle();
        expect(find.text('You are @atlas.'), findsNothing);

        // Casbin deny hides prompt pack.
        await tester.pumpWidget(
          ProviderScope(
            key: UniqueKey(),
            overrides: [
              promptsRepositoryProvider.overrideWithValue(
                _FakePromptsRepository(),
              ),
              shellPermissionsProvider.overrideWith(
                (ref) async => _perms(const <String>['self:read']),
              ),
            ],
            child: MaterialApp(
              theme: HugoTheme.build(mode: HugoThemeMode.light),
              home: const Scaffold(
                body: PromptPackViewerScreen(runId: 'run-99'),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-error')), findsOneWidget);

        // Offline state renders cleanly.
        await tester.pumpWidget(
          ProviderScope(
            key: UniqueKey(),
            overrides: [
              promptsRepositoryProvider.overrideWithValue(
                _FakePromptsRepository(),
              ),
              shellPermissionsProvider.overrideWith(
                (ref) async => _perms(const <String>['prompt:read']),
              ),
              collabOnlineProvider.overrideWithValue(false),
            ],
            child: MaterialApp(
              theme: HugoTheme.build(mode: HugoThemeMode.light),
              home: const Scaffold(
                body: PromptPackViewerScreen(runId: 'run-99'),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);
      },
    );

    testWidgets(
      'CAP-COLLAB-UI-04/05 router resolves S47..S51 and /runs/:runId/prompt-pack behind auth guard',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final tokenStore = InMemoryAuthTokenStore();
        addTearDown(tokenStore.dispose);
        await tokenStore.write(
          const AuthSessionTokens(
            accessToken: 'tok_live',
            refreshToken: 'ref_live',
            accountId: 'acct_acme',
          ),
        );

        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              buildInfoProvider.overrideWithValue(_testBuildInfo),
              authTokenStoreProvider.overrideWithValue(tokenStore),
              fleetVersionFetcherProvider.overrideWithValue(
                () async => FleetReport(
                  status: 'ok',
                  service: 'hugo-cloud-api',
                  mode: 'live',
                  checkedAt: '2026-12-12T12:00:00Z',
                  version: _testBuildInfo.version,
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
                (ref) async => _perms(const <String>[
                  'board:read',
                  'dm:read',
                  'bot:read',
                  'kv:read',
                  'calendar:read',
                  'run:read',
                  'attachment:read',
                  'prompt:read',
                  'self:read',
                ]),
              ),
              promptsRepositoryProvider.overrideWithValue(
                _FakePromptsRepository(),
              ),
              hugoScreenRegistryProvider.overrideWithValue(
                HugoScreenRegistry(
                  boardsBuilder: (_, _) =>
                      const SizedBox(key: Key('screen-boards')),
                  boardTopicBuilder: (_, _) =>
                      const SizedBox(key: Key('screen-board-topic')),
                  agentDmsBuilder: (_, _) =>
                      const SizedBox(key: Key('screen-agent-dms')),
                  kvCalendarBuilder: (_, _) =>
                      const SizedBox(key: Key('screen-kv-calendar')),
                  runTransferBuilder: (_, _) =>
                      const SizedBox(key: Key('screen-run-transfer')),
                ),
              ),
            ],
            child: const HugoApp(),
          ),
        );
        await tester.pumpAndSettle();

        final element = tester.element(find.byType(HugoApp));
        final container = ProviderScope.containerOf(element);
        final router = container.read(hugoRouterProvider);

        final routes = <String, Key>{
          HugoRoutes.boards: const Key('screen-boards'),
          HugoRoutes.boardTopicPath('brd-1', 'top-1'):
              const Key('screen-board-topic'),
          HugoRoutes.botDmsPath('atlas'): const Key('screen-agent-dms'),
          HugoRoutes.botPeerPath('atlas'): const Key('screen-agent-dms'),
          HugoRoutes.botKvPath('atlas'): const Key('screen-kv-calendar'),
          HugoRoutes.accountKv: const Key('screen-kv-calendar'),
          HugoRoutes.calendar: const Key('screen-kv-calendar'),
          HugoRoutes.runDetailPath('run-42'): const Key('screen-run-transfer'),
          HugoRoutes.routineRunOutputPath('rt-1', 'fire-1'):
              const Key('screen-run-transfer'),
          HugoRoutes.runPromptPackPath('run-99'):
              const Key('screen-prompt-pack'),
        };

        for (final entry in routes.entries) {
          router.go(entry.key);
          await tester.pumpAndSettle();
          expect(
            find.byKey(entry.value),
            findsOneWidget,
            reason: 'Route ${entry.key} should mount ${entry.value}',
          );
        }
      },
    );
  });
}
