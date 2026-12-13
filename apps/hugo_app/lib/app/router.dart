import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../features/account_settings/account_settings.dart';
import '../features/agent_dms/agent_dms.dart';
import '../features/approval_cards/screen.dart';
import '../features/approvals_inbox/screen.dart';
import '../features/assignments/assignments.dart';
import '../features/audit/audit.dart';
import '../features/boards/boards.dart';
import '../features/bot_panel/screen.dart';
import '../features/browser_backends/browser_backends.dart';
import '../features/channels/screen.dart';
import '../features/chat/screen.dart';
import '../features/companions/screen.dart';
import '../features/create_bot/screen.dart';
import '../features/credentials/credentials.dart';
import '../features/device_link/screen.dart';
import '../features/devices/screen.dart';
import '../features/health/health.dart';
import '../features/integrations/integrations.dart';
import '../features/knowledge/knowledge.dart';
import '../features/kv_calendar/kv_calendar.dart';
import '../features/live_computer/screen.dart';
import '../features/login/screen.dart';
import '../features/mcp_servers/screen.dart';
import '../features/memory/screen.dart';
import '../features/model_profiles/model_profiles.dart';
import '../features/models/screen.dart';
import '../features/plugins/screen.dart';
import '../features/profile/profile.dart';
import '../features/prompts/prompts.dart';
import '../features/research/research.dart';
import '../features/roster/screen.dart';
import '../features/routines/screen.dart';
import '../features/skills/screen.dart';
import '../features/storage/storage.dart';
import '../features/teach/screen.dart';
import '../features/terminal_files/screen.dart';
import 'auth_state.dart';
import 'logging.dart';
import 'shell.dart';
import 'version_footer.dart';

/// Canonical route paths for every Flutter (`F`/`FW`) screen in `SCREENS.md`.
abstract final class HugoRoutes {
  static const String login = '/login'; // S01
  static const String roster = '/'; // S02
  static const String chat = '/bots/:botId/c/:conversationId'; // S03 + S04
  static const String botPanel = '/bots/:botId/panel'; // S05
  static const String newBot = '/bots/new'; // S06
  static const String liveComputer = '/computers/:computerId/live'; // S07
  static const String computerTools = '/computers/:computerId/tools'; // S08
  static const String teach = '/bots/:botId/teach'; // S09
  static const String approvals = '/approvals'; // S10
  static const String routines = '/routines'; // S11
  static const String skills = '/skills'; // S12
  static const String plugins = '/plugins'; // S13
  static const String mcp = '/mcp'; // S14
  static const String companions = '/companions'; // S15
  static const String devices = '/devices'; // S16
  static const String models = '/models'; // S17
  static const String botMemory = '/bots/:botId/memory'; // S18
  static const String channel = '/channels/:channelId'; // S19
  static const String audit = '/audit'; // S20
  static const String health = '/health'; // S21
  static const String settings = '/settings'; // S22
  static const String settingsProfile = '/settings/profile'; // S44
  static const String link = '/link'; // S30
  static const String assignments = '/assignments'; // S31
  static const String credentials = '/credentials'; // S32
  static const String knowledge = '/knowledge'; // S33
  static const String portalKnowledge = '/portal/knowledge'; // S33 (portal)
  static const String browserBackends = '/browser-backends'; // S34
  static const String portalBrowserBackends =
      '/portal/browser-backends'; // S34 (portal)
  static const String research = '/research'; // S35
  static const String storage = '/storage'; // S36
  static const String integrations = '/integrations'; // S37
  static const String modelProfiles = '/models/profiles'; // S38
  static const String portalModelGovernance =
      '/portal/model-governance'; // S38 (portal)
  static const String boards = '/boards'; // S47
  static const String boardDetail = '/boards/:boardId'; // S47
  static const String boardTopic = '/boards/:boardId/topics/:topicId'; // S48
  static const String botDms = '/bots/:botId/dms'; // S49
  static const String botDmDetail = '/bots/:botId/dms/:dmId'; // S49
  static const String botPeer = '/bots/:botId/peer'; // S49
  static const String botKv = '/bots/:botId/memory/kv'; // S50
  static const String accountKv = '/settings/kv'; // S50
  static const String botCalendar = '/bots/:botId/calendar'; // S50
  static const String calendar = '/calendar'; // S50
  static const String runDetail = '/runs/:runId'; // S51
  static const String routineRunOutput = '/routines/:routineId/runs/:fireId'; // S51
  static const String runPromptPack = '/runs/:runId/prompt-pack'; // S46 inspector

  static String chatPath(
    String botId,
    String conversationId, {
    String? fragment,
  }) {
    final base = '/bots/${Uri.encodeComponent(botId)}'
        '/c/${Uri.encodeComponent(conversationId)}';
    if (fragment != null && fragment.isNotEmpty) {
      return '$base#$fragment';
    }
    return base;
  }

  static String botPanelPath(String botId) =>
      '/bots/${Uri.encodeComponent(botId)}/panel';

  static String liveComputerPath(String computerId) =>
      '/computers/${Uri.encodeComponent(computerId)}/live';

  static String computerToolsPath(String computerId) =>
      '/computers/${Uri.encodeComponent(computerId)}/tools';

  static String teachPath(String botId) =>
      '/bots/${Uri.encodeComponent(botId)}/teach';

  static String botMemoryPath(String botId) =>
      '/bots/${Uri.encodeComponent(botId)}/memory';

  static String channelPath(String channelId) =>
      '/channels/${Uri.encodeComponent(channelId)}';

  static String browserBackendsPath({String? botId}) {
    if (botId == null || botId.isEmpty) return browserBackends;
    return '$browserBackends?bot=${Uri.encodeQueryComponent(botId)}';
  }

  static String boardDetailPath(String boardId) =>
      '/boards/${Uri.encodeComponent(boardId)}';

  static String boardTopicPath(String boardId, String topicId) =>
      '/boards/${Uri.encodeComponent(boardId)}/topics/${Uri.encodeComponent(topicId)}';

  static String botDmsPath(String botId) =>
      '/bots/${Uri.encodeComponent(botId)}/dms';

  static String botDmDetailPath(String botId, String dmId) =>
      '/bots/${Uri.encodeComponent(botId)}/dms/${Uri.encodeComponent(dmId)}';

  static String botPeerPath(String botId) =>
      '/bots/${Uri.encodeComponent(botId)}/peer';

  static String botKvPath(String botId) =>
      '/bots/${Uri.encodeComponent(botId)}/memory/kv';

  static String botCalendarPath(String botId) =>
      '/bots/${Uri.encodeComponent(botId)}/calendar';

  static String runDetailPath(String runId) =>
      '/runs/${Uri.encodeComponent(runId)}';

  static String routineRunOutputPath(String routineId, String fireId) =>
      '/routines/${Uri.encodeComponent(routineId)}/runs/${Uri.encodeComponent(fireId)}';

  static String runPromptPackPath(String runId) =>
      '/runs/${Uri.encodeComponent(runId)}/prompt-pack';
}

/// Returns `true` strictly for public routes accessible without a session:
/// `/login` (`S01`) and `/health` (`S21`, `VERSIONING.md` VER-024).
bool isPublicRoute(String path) {
  final normalized = path.trim();
  return normalized == HugoRoutes.login || normalized == HugoRoutes.health;
}

/// Validates a `return_to` query parameter so post-login redirects stay inside
/// the application and never trigger open redirects or login loops.
String? sanitizeReturnTo(String? raw) {
  if (raw == null) return null;
  final trimmed = raw.trim();
  if (trimmed.isEmpty ||
      !trimmed.startsWith('/') ||
      trimmed.startsWith('//') ||
      trimmed.contains('\r') ||
      trimmed.contains('\n')) {
    return null;
  }
  final parsed = Uri.tryParse(trimmed);
  if (parsed == null || parsed.hasScheme || parsed.hasAuthority) {
    return null;
  }
  if (parsed.path == HugoRoutes.login) {
    return null;
  }
  return trimmed;
}

/// Computes the `go_router` redirect destination for [uri] given [authState].
String? resolveAuthRedirect(Uri uri, AuthState authState) {
  final path = uri.path.isEmpty ? HugoRoutes.roster : uri.path;

  if (!authState.isSignedIn) {
    if (isPublicRoute(path)) return null;
    if (path == HugoRoutes.roster && !uri.hasQuery && uri.fragment.isEmpty) {
      return HugoRoutes.login;
    }
    final target = sanitizeReturnTo(uri.toString());
    if (target == null) return HugoRoutes.login;
    return Uri(
      path: HugoRoutes.login,
      queryParameters: <String, String>{'return_to': target},
    ).toString();
  }

  if (path == HugoRoutes.login) {
    return sanitizeReturnTo(uri.queryParameters['return_to']) ??
        HugoRoutes.roster;
  }

  return null;
}

typedef ScreenBuilder = Widget Function(
  BuildContext context,
  GoRouterState state,
);

/// Extension point letting downstream `FL-*` feature tickets register real
/// screen widgets for any `SCREENS.md` route without modifying `router.dart`.
@immutable
class HugoScreenRegistry {
  const HugoScreenRegistry({
    this.loginBuilder,
    this.rosterBuilder,
    this.chatBuilder,
    this.approvalCardsBuilder,
    this.botPanelBuilder,
    this.newBotBuilder,
    this.liveComputerBuilder,
    this.computerToolsBuilder,
    this.teachBuilder,
    this.approvalsBuilder,
    this.routinesBuilder,
    this.skillsBuilder,
    this.pluginsBuilder,
    this.mcpBuilder,
    this.companionsBuilder,
    this.devicesBuilder,
    this.modelsBuilder,
    this.botMemoryBuilder,
    this.channelBuilder,
    this.auditBuilder,
    this.healthBuilder,
    this.settingsBuilder,
    this.settingsProfileBuilder,
    this.linkBuilder,
    this.assignmentsBuilder,
    this.credentialsBuilder,
    this.knowledgeBuilder,
    this.browserBackendsBuilder,
    this.researchBuilder,
    this.storageBuilder,
    this.integrationsBuilder,
    this.modelProfilesBuilder,
    this.boardsBuilder,
    this.boardTopicBuilder,
    this.agentDmsBuilder,
    this.kvCalendarBuilder,
    this.runTransferBuilder,
    this.promptPackBuilder,
  });

  final ScreenBuilder? loginBuilder;
  final ScreenBuilder? rosterBuilder;
  final ScreenBuilder? chatBuilder;
  final ScreenBuilder? approvalCardsBuilder;
  final ScreenBuilder? botPanelBuilder;
  final ScreenBuilder? newBotBuilder;
  final ScreenBuilder? liveComputerBuilder;
  final ScreenBuilder? computerToolsBuilder;
  final ScreenBuilder? teachBuilder;
  final ScreenBuilder? approvalsBuilder;
  final ScreenBuilder? routinesBuilder;
  final ScreenBuilder? skillsBuilder;
  final ScreenBuilder? pluginsBuilder;
  final ScreenBuilder? mcpBuilder;
  final ScreenBuilder? companionsBuilder;
  final ScreenBuilder? devicesBuilder;
  final ScreenBuilder? modelsBuilder;
  final ScreenBuilder? botMemoryBuilder;
  final ScreenBuilder? channelBuilder;
  final ScreenBuilder? auditBuilder;
  final ScreenBuilder? healthBuilder;
  final ScreenBuilder? settingsBuilder;
  final ScreenBuilder? settingsProfileBuilder;
  final ScreenBuilder? linkBuilder;
  final ScreenBuilder? assignmentsBuilder;
  final ScreenBuilder? credentialsBuilder;
  final ScreenBuilder? knowledgeBuilder;
  final ScreenBuilder? browserBackendsBuilder;
  final ScreenBuilder? researchBuilder;
  final ScreenBuilder? storageBuilder;
  final ScreenBuilder? integrationsBuilder;
  final ScreenBuilder? modelProfilesBuilder;
  final ScreenBuilder? boardsBuilder;
  final ScreenBuilder? boardTopicBuilder;
  final ScreenBuilder? agentDmsBuilder;
  final ScreenBuilder? kvCalendarBuilder;
  final ScreenBuilder? runTransferBuilder;
  final ScreenBuilder? promptPackBuilder;
}

final hugoScreenRegistryProvider = Provider<HugoScreenRegistry>(
  (ref) => const HugoScreenRegistry(),
);

/// Initial route opened when the app starts (overridable in tests to verify
/// deep-link auth redirects).
final initialRouteLocationProvider = Provider<String>(
  (ref) => HugoRoutes.roster,
);

class _AuthRouterRefreshListenable extends ChangeNotifier {
  void refresh() => notifyListeners();
}

/// Builds the application [GoRouter] wired with every Flutter screen in
/// `SCREENS.md`, reactive auth redirects, and [HugoAppShell].
final hugoRouterProvider = Provider<GoRouter>((ref) {
  ref.watch(shellReloadCounterProvider);
  final registry = ref.watch(hugoScreenRegistryProvider);
  final initialLocation = ref.watch(initialRouteLocationProvider);
  final refreshListenable = _AuthRouterRefreshListenable();

  ref.listen<AuthState>(authStateProvider, (AuthState? prev, AuthState next) {
    if (prev != next) {
      refreshListenable.refresh();
    }
  });

  final router = GoRouter(
    initialLocation: initialLocation,
    refreshListenable: refreshListenable,
    redirect: (BuildContext context, GoRouterState state) {
      final authState = ref.read(authStateProvider);
      final target = resolveAuthRedirect(state.uri, authState);
      if (target != null && !authState.isSignedIn) {
        ref.read(hugoShellEventEmitterProvider).info(
              msg: 'signed-out route redirected to login',
              outcome: 'route_guard_redirect_login',
            );
      }
      return target;
    },
    routes: <RouteBase>[
      GoRoute(
        path: HugoRoutes.login,
        builder: (BuildContext context, GoRouterState state) {
          final custom = registry.loginBuilder?.call(context, state);
          return Scaffold(
            body: SafeArea(
              child: custom ??
                  LoginScreen(
                    returnTo: state.uri.queryParameters['return_to'],
                  ),
            ),
            bottomNavigationBar: const VersionFooter(),
          );
        },
      ),
      GoRoute(
        path: HugoRoutes.health,
        builder: (BuildContext context, GoRouterState state) {
          final healthView = registry.healthBuilder?.call(context, state) ??
              const HealthScreen();
          return _PublicOrShellHealthHost(child: healthView);
        },
      ),
      ShellRoute(
        builder: (BuildContext context, GoRouterState state, Widget child) {
          return HugoAppShell(
            location: state.uri.path,
            child: child,
          );
        },
        routes: <RouteBase>[
          GoRoute(
            path: HugoRoutes.roster,
            builder: (BuildContext context, GoRouterState state) =>
                registry.rosterBuilder?.call(context, state) ??
                const RosterScreen(),
          ),
          GoRoute(
            path: HugoRoutes.newBot,
            builder: (BuildContext context, GoRouterState state) =>
                registry.newBotBuilder?.call(context, state) ??
                const CreateBotScreen(),
          ),
          GoRoute(
            path: HugoRoutes.chat,
            builder: (BuildContext context, GoRouterState state) {
              final botId = state.pathParameters['botId'] ?? '';
              final conversationId =
                  state.pathParameters['conversationId'] ?? '';
              final fragment = state.uri.fragment;
              final queryApprovalId = state.uri.queryParameters['approvalId'];
              final isCardRoute = fragment == 'card' ||
                  fragment.startsWith('card:') ||
                  fragment.startsWith('card=') ||
                  (queryApprovalId != null && queryApprovalId.isNotEmpty);
              if (isCardRoute) {
                final rawFragmentId = fragment.startsWith('card:')
                    ? fragment.substring('card:'.length)
                    : (fragment.startsWith('card=')
                        ? fragment.substring('card='.length)
                        : null);
                final fragmentId = rawFragmentId == null
                    ? null
                    : Uri.decodeComponent(rawFragmentId).trim();
                final focusApprovalId =
                    (queryApprovalId != null && queryApprovalId.isNotEmpty)
                        ? queryApprovalId
                        : (fragmentId != null && fragmentId.isNotEmpty
                            ? fragmentId
                            : null);
                return registry.approvalCardsBuilder?.call(context, state) ??
                    ApprovalCardsScreen(
                      botId: botId,
                      conversationId: conversationId,
                      focusApprovalId: focusApprovalId,
                    );
              }
              return registry.chatBuilder?.call(context, state) ??
                  ChatScreen(
                    botId: botId,
                    conversationId: conversationId,
                  );
            },
          ),
          GoRoute(
            path: HugoRoutes.botPanel,
            builder: (BuildContext context, GoRouterState state) {
              final botId = state.pathParameters['botId'] ?? '';
              return registry.botPanelBuilder?.call(context, state) ??
                  BotPanelScreen(botId: botId);
            },
          ),
          GoRoute(
            path: HugoRoutes.teach,
            builder: (BuildContext context, GoRouterState state) {
              final botId = state.pathParameters['botId'] ?? '';
              return registry.teachBuilder?.call(context, state) ??
                  TeachScreen(botId: botId);
            },
          ),
          GoRoute(
            path: HugoRoutes.botMemory,
            builder: (BuildContext context, GoRouterState state) {
              final botId = state.pathParameters['botId'] ?? '';
              return registry.botMemoryBuilder?.call(context, state) ??
                  MemoryScreen(botId: botId);
            },
          ),
          GoRoute(
            path: HugoRoutes.liveComputer,
            builder: (BuildContext context, GoRouterState state) {
              final computerId = state.pathParameters['computerId'] ?? '';
              return registry.liveComputerBuilder?.call(context, state) ??
                  LiveComputerScreen(computerId: computerId);
            },
          ),
          GoRoute(
            path: HugoRoutes.computerTools,
            builder: (BuildContext context, GoRouterState state) {
              final computerId = state.pathParameters['computerId'] ?? '';
              return registry.computerToolsBuilder?.call(context, state) ??
                  TerminalFilesScreen(computerId: computerId);
            },
          ),
          GoRoute(
            path: HugoRoutes.approvals,
            builder: (BuildContext context, GoRouterState state) =>
                registry.approvalsBuilder?.call(context, state) ??
                const ApprovalsInboxScreen(),
          ),
          GoRoute(
            path: HugoRoutes.routines,
            builder: (BuildContext context, GoRouterState state) =>
                registry.routinesBuilder?.call(context, state) ??
                const RoutinesScreen(),
          ),
          GoRoute(
            path: HugoRoutes.skills,
            builder: (BuildContext context, GoRouterState state) =>
                registry.skillsBuilder?.call(context, state) ??
                const SkillsScreen(),
          ),
          GoRoute(
            path: HugoRoutes.plugins,
            builder: (BuildContext context, GoRouterState state) =>
                registry.pluginsBuilder?.call(context, state) ??
                const PluginsScreen(),
          ),
          GoRoute(
            path: HugoRoutes.mcp,
            builder: (BuildContext context, GoRouterState state) =>
                registry.mcpBuilder?.call(context, state) ??
                const McpServersScreen(),
          ),
          GoRoute(
            path: HugoRoutes.companions,
            builder: (BuildContext context, GoRouterState state) =>
                registry.companionsBuilder?.call(context, state) ??
                const CompanionsScreen(),
          ),
          GoRoute(
            path: HugoRoutes.devices,
            builder: (BuildContext context, GoRouterState state) =>
                registry.devicesBuilder?.call(context, state) ??
                const DevicesScreen(),
          ),
          GoRoute(
            path: HugoRoutes.models,
            builder: (BuildContext context, GoRouterState state) =>
                registry.modelsBuilder?.call(context, state) ??
                const ModelsScreen(),
          ),
          GoRoute(
            path: HugoRoutes.channel,
            builder: (BuildContext context, GoRouterState state) {
              final channelId = state.pathParameters['channelId'] ?? '';
              return registry.channelBuilder?.call(context, state) ??
                  ChannelScreen(channelId: channelId);
            },
          ),
          GoRoute(
            path: HugoRoutes.audit,
            builder: (BuildContext context, GoRouterState state) =>
                registry.auditBuilder?.call(context, state) ??
                const AuditScreen(),
          ),
          GoRoute(
            path: HugoRoutes.settings,
            builder: (BuildContext context, GoRouterState state) =>
                registry.settingsBuilder?.call(context, state) ??
                const AccountSettingsScreen(),
          ),
          GoRoute(
            path: HugoRoutes.settingsProfile,
            builder: (BuildContext context, GoRouterState state) =>
                registry.settingsProfileBuilder?.call(context, state) ??
                const ProfileScreen(),
          ),
          GoRoute(
            path: HugoRoutes.link,
            builder: (BuildContext context, GoRouterState state) =>
                registry.linkBuilder?.call(context, state) ??
                DeviceLinkScreen(
                  initialCode: state.uri.queryParameters['code'],
                ),
          ),
          GoRoute(
            path: HugoRoutes.assignments,
            builder: (BuildContext context, GoRouterState state) =>
                registry.assignmentsBuilder?.call(context, state) ??
                const AssignmentsScreen(),
          ),
          GoRoute(
            path: HugoRoutes.credentials,
            builder: (BuildContext context, GoRouterState state) =>
                registry.credentialsBuilder?.call(context, state) ??
                const CredentialsScreen(),
          ),
          GoRoute(
            path: HugoRoutes.knowledge,
            builder: (BuildContext context, GoRouterState state) =>
                registry.knowledgeBuilder?.call(context, state) ??
                const KnowledgeScreen(),
          ),
          GoRoute(
            path: HugoRoutes.portalKnowledge,
            builder: (BuildContext context, GoRouterState state) =>
                registry.knowledgeBuilder?.call(context, state) ??
                const KnowledgeScreen(governanceMode: true),
          ),
          GoRoute(
            path: HugoRoutes.browserBackends,
            builder: (BuildContext context, GoRouterState state) =>
                registry.browserBackendsBuilder?.call(context, state) ??
                BrowserBackendsScreen(
                  initialBotId: state.uri.queryParameters['bot'],
                ),
          ),
          GoRoute(
            path: HugoRoutes.portalBrowserBackends,
            builder: (BuildContext context, GoRouterState state) =>
                registry.browserBackendsBuilder?.call(context, state) ??
                BrowserBackendsScreen(
                  initialBotId: state.uri.queryParameters['bot'],
                  portalMode: true,
                ),
          ),
          GoRoute(
            path: HugoRoutes.research,
            builder: (BuildContext context, GoRouterState state) =>
                registry.researchBuilder?.call(context, state) ??
                const ResearchScreen(),
          ),
          GoRoute(
            path: HugoRoutes.storage,
            builder: (BuildContext context, GoRouterState state) =>
                registry.storageBuilder?.call(context, state) ??
                const StorageScreen(),
          ),
          GoRoute(
            path: HugoRoutes.integrations,
            builder: (BuildContext context, GoRouterState state) =>
                registry.integrationsBuilder?.call(context, state) ??
                const IntegrationsScreen(),
          ),
          GoRoute(
            path: HugoRoutes.modelProfiles,
            builder: (BuildContext context, GoRouterState state) =>
                registry.modelProfilesBuilder?.call(context, state) ??
                const ModelProfilesScreen(),
          ),
          GoRoute(
            path: HugoRoutes.portalModelGovernance,
            builder: (BuildContext context, GoRouterState state) =>
                registry.modelProfilesBuilder?.call(context, state) ??
                const ModelProfilesScreen(governanceMode: true),
          ),
          GoRoute(
            path: HugoRoutes.boards,
            builder: (BuildContext context, GoRouterState state) =>
                registry.boardsBuilder?.call(context, state) ??
                const BoardsScreen(),
          ),
          GoRoute(
            path: HugoRoutes.boardDetail,
            builder: (BuildContext context, GoRouterState state) {
              final boardId = state.pathParameters['boardId']!;
              return registry.boardsBuilder?.call(context, state) ??
                  BoardsScreen(initialBoardId: boardId);
            },
          ),
          GoRoute(
            path: HugoRoutes.boardTopic,
            builder: (BuildContext context, GoRouterState state) {
              final boardId = state.pathParameters['boardId']!;
              final topicId = state.pathParameters['topicId']!;
              return registry.boardTopicBuilder?.call(context, state) ??
                  BoardTopicScreen(boardId: boardId, topicId: topicId);
            },
          ),
          GoRoute(
            path: HugoRoutes.botDms,
            builder: (BuildContext context, GoRouterState state) {
              final botId = state.pathParameters['botId']!;
              return registry.agentDmsBuilder?.call(context, state) ??
                  AgentDmsScreen(botId: botId);
            },
          ),
          GoRoute(
            path: HugoRoutes.botDmDetail,
            builder: (BuildContext context, GoRouterState state) {
              final botId = state.pathParameters['botId']!;
              final dmId = state.pathParameters['dmId']!;
              return registry.agentDmsBuilder?.call(context, state) ??
                  AgentDmsScreen(botId: botId, initialDmId: dmId);
            },
          ),
          GoRoute(
            path: HugoRoutes.botPeer,
            builder: (BuildContext context, GoRouterState state) {
              final botId = state.pathParameters['botId']!;
              return registry.agentDmsBuilder?.call(context, state) ??
                  AgentDmsScreen(botId: botId);
            },
          ),
          GoRoute(
            path: HugoRoutes.botKv,
            builder: (BuildContext context, GoRouterState state) {
              final botId = state.pathParameters['botId']!;
              return registry.kvCalendarBuilder?.call(context, state) ??
                  KvCalendarScreen(botId: botId);
            },
          ),
          GoRoute(
            path: HugoRoutes.accountKv,
            builder: (BuildContext context, GoRouterState state) =>
                registry.kvCalendarBuilder?.call(context, state) ??
                const KvCalendarScreen(
                  initialNamespace: KVNamespace.account,
                ),
          ),
          GoRoute(
            path: HugoRoutes.botCalendar,
            builder: (BuildContext context, GoRouterState state) {
              final botId = state.pathParameters['botId']!;
              return registry.kvCalendarBuilder?.call(context, state) ??
                  KvCalendarScreen(botId: botId);
            },
          ),
          GoRoute(
            path: HugoRoutes.calendar,
            builder: (BuildContext context, GoRouterState state) =>
                registry.kvCalendarBuilder?.call(context, state) ??
                const KvCalendarScreen(),
          ),
          GoRoute(
            path: HugoRoutes.runDetail,
            builder: (BuildContext context, GoRouterState state) {
              final runId = state.pathParameters['runId']!;
              return registry.runTransferBuilder?.call(context, state) ??
                  RunTransferAttachmentsScreen(runId: runId);
            },
          ),
          GoRoute(
            path: HugoRoutes.routineRunOutput,
            builder: (BuildContext context, GoRouterState state) {
              final routineId = state.pathParameters['routineId']!;
              final fireId = state.pathParameters['fireId']!;
              return registry.runTransferBuilder?.call(context, state) ??
                  RunTransferAttachmentsScreen(
                    routineId: routineId,
                    fireId: fireId,
                  );
            },
          ),
          GoRoute(
            path: HugoRoutes.runPromptPack,
            builder: (BuildContext context, GoRouterState state) {
              final runId = state.pathParameters['runId']!;
              return registry.promptPackBuilder?.call(context, state) ??
                  PromptPackViewerScreen(runId: runId);
            },
          ),
        ],
      ),
    ],
    errorBuilder: (BuildContext context, GoRouterState state) {
      return _RouteNotFoundView(path: state.uri.path);
    },
  );

  ref.onDispose(() {
    router.dispose();
    refreshListenable.dispose();
  });

  return router;
});

class _PublicOrShellHealthHost extends ConsumerWidget {
  const _PublicOrShellHealthHost({required this.child});

  final Widget child;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final auth = ref.watch(authStateProvider);
    if (auth.isSignedIn) {
      return HugoAppShell(
        location: HugoRoutes.health,
        child: child,
      );
    }
    return Scaffold(
      body: SafeArea(child: child),
      bottomNavigationBar: const VersionFooter(),
    );
  }
}

class _RouteNotFoundView extends ConsumerWidget {
  const _RouteNotFoundView({required this.path});

  final String path;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final auth = ref.watch(authStateProvider);
    final body = Center(
      key: const Key('route-not-found-page'),
      child: Padding(
        padding: const EdgeInsets.all(24),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: <Widget>[
            HugoStatusPill(kind: HugoStatusKind.warn, label: 'Not found'),
            const SizedBox(height: 12),
            Text('No screen registered for $path'),
            const SizedBox(height: 16),
            HugoButton(
              key: const Key('route-not-found-home'),
              label: auth.isSignedIn ? 'Back to Roster' : 'Go to Sign in',
              onPressed: () => GoRouter.maybeOf(context)?.go(
                auth.isSignedIn ? HugoRoutes.roster : HugoRoutes.login,
              ),
            ),
          ],
        ),
      ),
    );

    if (auth.isSignedIn) {
      return HugoAppShell(location: path, child: body);
    }
    return Scaffold(
      body: SafeArea(child: body),
      bottomNavigationBar: const VersionFooter(),
    );
  }
}
