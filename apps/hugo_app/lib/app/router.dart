import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../features/agent_dms/agent_dms.dart';
import '../features/boards/boards.dart';
import '../features/kv_calendar/kv_calendar.dart';
import '../features/prompts/prompts.dart';
import '../platform/build_info.dart';
import 'auth_state.dart';
import 'logging.dart';
import 'screen_state.dart';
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
  static const String link = '/link'; // S30
  static const String boards = '/boards'; // S47
  static const String boardDetail = '/boards/:boardId'; // S47
  static const String boardTopic = '/boards/:boardId/topics/:topicId'; // S48
  static const String botDms = '/bots/:botId/dms'; // S49
  static const String botDmDetail = '/bots/:botId/dms/:dmId'; // S49
  static const String botPeer = '/bots/:botId/peer'; // S49
  static const String botKv = '/bots/:botId/kv'; // S50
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
      '/bots/${Uri.encodeComponent(botId)}/kv';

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
    this.linkBuilder,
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
  final ScreenBuilder? linkBuilder;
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
              child: custom ?? const _LoginPlaceholderView(),
            ),
            bottomNavigationBar: const VersionFooter(),
          );
        },
      ),
      GoRoute(
        path: HugoRoutes.health,
        builder: (BuildContext context, GoRouterState state) {
          final healthView = registry.healthBuilder?.call(context, state) ??
              const _HealthPlaceholderView();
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
                const _RosterPlaceholderView(),
          ),
          GoRoute(
            path: HugoRoutes.newBot,
            builder: (BuildContext context, GoRouterState state) =>
                registry.newBotBuilder?.call(context, state) ??
                const HugoShellPlaceholderScreen(
                  screenKey: Key('new-bot-page'),
                  screenId: 'S06',
                  title: 'Create a bot',
                  subtitle:
                      'Describe a job, start from a template, or import a bot.',
                ),
          ),
          GoRoute(
            path: HugoRoutes.chat,
            builder: (BuildContext context, GoRouterState state) {
              final botId = state.pathParameters['botId'] ?? '';
              final conversationId =
                  state.pathParameters['conversationId'] ?? '';
              return registry.chatBuilder?.call(context, state) ??
                  HugoShellPlaceholderScreen(
                    screenKey: const Key('chat-page'),
                    screenId: 'S03',
                    title: 'Chat · $botId',
                    subtitle: 'Conversation $conversationId',
                  );
            },
          ),
          GoRoute(
            path: HugoRoutes.botPanel,
            builder: (BuildContext context, GoRouterState state) {
              final botId = state.pathParameters['botId'] ?? '';
              return registry.botPanelBuilder?.call(context, state) ??
                  HugoShellPlaceholderScreen(
                    screenKey: const Key('bot-panel-page'),
                    screenId: 'S05',
                    title: 'Bot panel · $botId',
                    subtitle:
                        'Configure computer, routines, skills, memory, tools, model, and approval mode.',
                  );
            },
          ),
          GoRoute(
            path: HugoRoutes.teach,
            builder: (BuildContext context, GoRouterState state) {
              final botId = state.pathParameters['botId'] ?? '';
              return registry.teachBuilder?.call(context, state) ??
                  HugoShellPlaceholderScreen(
                    screenKey: const Key('teach-page'),
                    screenId: 'S09',
                    title: 'Teach a task · $botId',
                    subtitle: 'Record a demonstration and save it as a skill.',
                  );
            },
          ),
          GoRoute(
            path: HugoRoutes.botMemory,
            builder: (BuildContext context, GoRouterState state) {
              final botId = state.pathParameters['botId'] ?? '';
              return registry.botMemoryBuilder?.call(context, state) ??
                  HugoShellPlaceholderScreen(
                    screenKey: const Key('bot-memory-page'),
                    screenId: 'S18',
                    title: 'Memory · $botId',
                    subtitle: 'Read, edit, and undo what this bot remembers.',
                  );
            },
          ),
          GoRoute(
            path: HugoRoutes.liveComputer,
            builder: (BuildContext context, GoRouterState state) {
              final computerId = state.pathParameters['computerId'] ?? '';
              return registry.liveComputerBuilder?.call(context, state) ??
                  HugoShellPlaceholderScreen(
                    screenKey: const Key('live-computer-page'),
                    screenId: 'S07',
                    title: 'Live computer · $computerId',
                    subtitle:
                        'Watch the companion browser or desktop, take over, and hand back.',
                  );
            },
          ),
          GoRoute(
            path: HugoRoutes.computerTools,
            builder: (BuildContext context, GoRouterState state) {
              final computerId = state.pathParameters['computerId'] ?? '';
              return registry.computerToolsBuilder?.call(context, state) ??
                  HugoShellPlaceholderScreen(
                    screenKey: const Key('computer-tools-page'),
                    screenId: 'S08',
                    title: 'Terminal and files · $computerId',
                    subtitle:
                        'Run commands, browse files, and inspect processes on this companion.',
                  );
            },
          ),
          GoRoute(
            path: HugoRoutes.approvals,
            builder: (BuildContext context, GoRouterState state) =>
                registry.approvalsBuilder?.call(context, state) ??
                const HugoShellPlaceholderScreen(
                  screenKey: Key('approvals-page'),
                  screenId: 'S10',
                  title: 'Approvals inbox',
                  subtitle: 'Review and answer open approval cards across bots.',
                ),
          ),
          GoRoute(
            path: HugoRoutes.routines,
            builder: (BuildContext context, GoRouterState state) =>
                registry.routinesBuilder?.call(context, state) ??
                const HugoShellPlaceholderScreen(
                  screenKey: Key('routines-page'),
                  screenId: 'S11',
                  title: 'Routines',
                  subtitle:
                      'List, create, pause, and inspect scheduled or event routines.',
                ),
          ),
          GoRoute(
            path: HugoRoutes.skills,
            builder: (BuildContext context, GoRouterState state) =>
                registry.skillsBuilder?.call(context, state) ??
                const HugoShellPlaceholderScreen(
                  screenKey: Key('skills-page'),
                  screenId: 'S12',
                  title: 'Skills',
                  subtitle: 'Browse, author, import, and roll back skills.',
                ),
          ),
          GoRoute(
            path: HugoRoutes.plugins,
            builder: (BuildContext context, GoRouterState state) =>
                registry.pluginsBuilder?.call(context, state) ??
                const HugoShellPlaceholderScreen(
                  screenKey: Key('plugins-page'),
                  screenId: 'S13',
                  title: 'Plugins and registry',
                  subtitle:
                      'Install, update, and remove plugins or browse the registry.',
                ),
          ),
          GoRoute(
            path: HugoRoutes.mcp,
            builder: (BuildContext context, GoRouterState state) =>
                registry.mcpBuilder?.call(context, state) ??
                const HugoShellPlaceholderScreen(
                  screenKey: Key('mcp-page'),
                  screenId: 'S14',
                  title: 'MCP servers',
                  subtitle:
                      'Paste server configs, test tools, sign in, and set tool policies.',
                ),
          ),
          GoRoute(
            path: HugoRoutes.companions,
            builder: (BuildContext context, GoRouterState state) =>
                registry.companionsBuilder?.call(context, state) ??
                const HugoShellPlaceholderScreen(
                  screenKey: Key('companions-page'),
                  screenId: 'S15',
                  title: 'Companions',
                  subtitle:
                      'Create, wake, sleep, resize, and manage companion computers.',
                ),
          ),
          GoRoute(
            path: HugoRoutes.devices,
            builder: (BuildContext context, GoRouterState state) =>
                registry.devicesBuilder?.call(context, state) ??
                const HugoShellPlaceholderScreen(
                  screenKey: Key('devices-page'),
                  screenId: 'S16',
                  title: 'Devices',
                  subtitle:
                      'Inspect linked hosts, companions, phones, and browsers.',
                ),
          ),
          GoRoute(
            path: HugoRoutes.models,
            builder: (BuildContext context, GoRouterState state) =>
                registry.modelsBuilder?.call(context, state) ??
                const HugoShellPlaceholderScreen(
                  screenKey: Key('models-page'),
                  screenId: 'S17',
                  title: 'Models and inference',
                  subtitle:
                      'Configure engines, provider keys, model roles, and HUGO Inference.',
                ),
          ),
          GoRoute(
            path: HugoRoutes.channel,
            builder: (BuildContext context, GoRouterState state) {
              final channelId = state.pathParameters['channelId'] ?? '';
              return registry.channelBuilder?.call(context, state) ??
                  HugoShellPlaceholderScreen(
                    screenKey: const Key('channel-page'),
                    screenId: 'S19',
                    title: 'Channel · $channelId',
                    subtitle:
                        'Collaborate with multiple bots in one channel conversation.',
                  );
            },
          ),
          GoRoute(
            path: HugoRoutes.audit,
            builder: (BuildContext context, GoRouterState state) =>
                registry.auditBuilder?.call(context, state) ??
                const HugoShellPlaceholderScreen(
                  screenKey: Key('audit-page'),
                  screenId: 'S20',
                  title: 'Activity and audit',
                  subtitle: 'Filter and export every policy decision and action.',
                ),
          ),
          GoRoute(
            path: HugoRoutes.settings,
            builder: (BuildContext context, GoRouterState state) =>
                registry.settingsBuilder?.call(context, state) ??
                const HugoShellPlaceholderScreen(
                  screenKey: Key('settings-page'),
                  screenId: 'S22',
                  title: 'Account and settings',
                  subtitle:
                      'Profile, theme, notifications, push tokens, and sign out.',
                ),
          ),
          GoRoute(
            path: HugoRoutes.link,
            builder: (BuildContext context, GoRouterState state) =>
                registry.linkBuilder?.call(context, state) ??
                const HugoShellPlaceholderScreen(
                  screenKey: Key('link-device-page'),
                  screenId: 'S30',
                  title: 'Link a device',
                  subtitle:
                      'Approve a device or extension by entering its code or scanning a QR.',
                ),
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
              final boardId = state.pathParameters['boardId'];
              return registry.boardsBuilder?.call(context, state) ??
                  BoardsScreen(initialBoardId: boardId);
            },
          ),
          GoRoute(
            path: HugoRoutes.boardTopic,
            builder: (BuildContext context, GoRouterState state) {
              final boardId = state.pathParameters['boardId'] ?? '';
              final topicId = state.pathParameters['topicId'] ?? '';
              return registry.boardTopicBuilder?.call(context, state) ??
                  BoardTopicScreen(boardId: boardId, topicId: topicId);
            },
          ),
          GoRoute(
            path: HugoRoutes.botDms,
            builder: (BuildContext context, GoRouterState state) {
              final botId = state.pathParameters['botId'] ?? 'atlas';
              return registry.agentDmsBuilder?.call(context, state) ??
                  AgentDmsScreen(botId: botId);
            },
          ),
          GoRoute(
            path: HugoRoutes.botDmDetail,
            builder: (BuildContext context, GoRouterState state) {
              final botId = state.pathParameters['botId'] ?? 'atlas';
              final dmId = state.pathParameters['dmId'];
              return registry.agentDmsBuilder?.call(context, state) ??
                  AgentDmsScreen(botId: botId, initialDmId: dmId);
            },
          ),
          GoRoute(
            path: HugoRoutes.botPeer,
            builder: (BuildContext context, GoRouterState state) {
              final botId = state.pathParameters['botId'] ?? 'atlas';
              return registry.agentDmsBuilder?.call(context, state) ??
                  AgentDmsScreen(botId: botId);
            },
          ),
          GoRoute(
            path: HugoRoutes.botKv,
            builder: (BuildContext context, GoRouterState state) {
              final botId = state.pathParameters['botId'] ?? 'atlas';
              return registry.kvCalendarBuilder?.call(context, state) ??
                  KvCalendarScreen(botId: botId);
            },
          ),
          GoRoute(
            path: HugoRoutes.accountKv,
            builder: (BuildContext context, GoRouterState state) =>
                registry.kvCalendarBuilder?.call(context, state) ??
                const KvCalendarScreen(
                  botId: 'atlas',
                  initialNamespace: KVNamespace.account,
                ),
          ),
          GoRoute(
            path: HugoRoutes.botCalendar,
            builder: (BuildContext context, GoRouterState state) {
              final botId = state.pathParameters['botId'] ?? 'atlas';
              return registry.kvCalendarBuilder?.call(context, state) ??
                  KvCalendarScreen(botId: botId);
            },
          ),
          GoRoute(
            path: HugoRoutes.calendar,
            builder: (BuildContext context, GoRouterState state) =>
                registry.kvCalendarBuilder?.call(context, state) ??
                const KvCalendarScreen(botId: 'atlas'),
          ),
          GoRoute(
            path: HugoRoutes.runDetail,
            builder: (BuildContext context, GoRouterState state) {
              final runId = state.pathParameters['runId'] ?? '';
              return registry.runTransferBuilder?.call(context, state) ??
                  RunTransferAttachmentsScreen(runId: runId);
            },
          ),
          GoRoute(
            path: HugoRoutes.routineRunOutput,
            builder: (BuildContext context, GoRouterState state) {
              final routineId = state.pathParameters['routineId'] ?? '';
              final fireId = state.pathParameters['fireId'] ?? '';
              return registry.runTransferBuilder?.call(context, state) ??
                  RunTransferAttachmentsScreen(
                    runId: fireId,
                    routineId: routineId,
                    fireId: fireId,
                  );
            },
          ),
          GoRoute(
            path: HugoRoutes.runPromptPack,
            builder: (BuildContext context, GoRouterState state) {
              final runId = state.pathParameters['runId'] ?? '';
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

class _LoginPlaceholderView extends StatelessWidget {
  const _LoginPlaceholderView();

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    return Center(
      key: const Key('login-page'),
      child: ConstrainedBox(
        constraints: const BoxConstraints(maxWidth: 400),
        child: Padding(
          padding: const EdgeInsets.all(24),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: <Widget>[
              Text(
                'Sign in to HUGO',
                style: Theme.of(context).textTheme.headlineSmall,
              ),
              const SizedBox(height: 8),
              Text(
                'Pick an identity provider to sign in with SSO.',
                style: TextStyle(
                  fontSize: tokens.typeBodySize,
                  color: tokens.inkSecondary,
                ),
              ),
              const SizedBox(height: 20),
              HugoButton(
                key: const Key('login-sso'),
                label: 'Continue with SSO',
                onPressed: () {},
              ),
            ],
          ),
        ),
      ),
    );
  }
}

class _RosterPlaceholderView extends StatelessWidget {
  const _RosterPlaceholderView();

  @override
  Widget build(BuildContext context) {
    return HugoShellPlaceholderScreen(
      screenKey: const Key('roster-page'),
      screenId: 'S02',
      title: 'Roster',
      subtitle: 'Your bots and channels with live presence and status.',
      actions: <Widget>[
        PermissionGate(
          obj: 'bot',
          act: 'write',
          child: HugoButton(
            key: const Key('roster-new-bot'),
            label: 'New bot',
            leadingIcon: Icons.add,
            onPressed: () => GoRouter.maybeOf(context)?.go(HugoRoutes.newBot),
          ),
        ),
      ],
    );
  }
}

class _HealthPlaceholderView extends ConsumerWidget {
  const _HealthPlaceholderView();

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final info = ref.watch(buildInfoProvider);
    final fleetState = ref.watch(fleetVersionStateProvider);
    final tokens = context.hugoTokens;

    final HugoStatusKind statusKind;
    final String statusLabel;
    if (fleetState.isUnreachable) {
      statusKind = HugoStatusKind.error;
      statusLabel = 'DOWN';
    } else if (fleetState.lastReport != null) {
      statusKind = fleetState.lastReport!.allUp
          ? HugoStatusKind.ok
          : HugoStatusKind.warn;
      statusLabel = fleetState.lastReport!.allUp ? 'UP' : 'DEGRADED';
    } else {
      statusKind = HugoStatusKind.ok;
      statusLabel = 'UP';
    }

    return Center(
      key: const Key('system-health-page'),
      child: Padding(
        padding: const EdgeInsets.all(24),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: <Widget>[
            Row(
              mainAxisSize: MainAxisSize.min,
              children: <Widget>[
                Text(
                  'System Health & Build Versions',
                  style: Theme.of(context).textTheme.headlineSmall,
                ),
                const SizedBox(width: 12),
                HugoStatusPill(kind: statusKind, label: statusLabel),
              ],
            ),
            const SizedBox(height: 8),
            Text(
              'Build #${info.build} · Commit ${info.shortHash}',
              style: TextStyle(
                fontSize: tokens.typeBodySize,
                color: tokens.inkSecondary,
              ),
            ),
            const SizedBox(height: 16),
            HugoButton(
              key: const Key('system-health-refresh'),
              label: 'Refresh health',
              variant: HugoButtonVariant.secondary,
              onPressed: () {
                ref.read(fleetVersionStateProvider.notifier).checkNow();
              },
            ),
          ],
        ),
      ),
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
