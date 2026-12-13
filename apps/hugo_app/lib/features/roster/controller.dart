import 'dart:async';
import 'dart:io';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/events.gen.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:meta/meta.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import '../../data/data.dart';

/// Priority-ordered attention state for a bot on `S02` Roster (`CR-009`,
/// `docs/spec/FRONTEND.md`).
enum RosterAttentionState {
  urgent,
  attentionNeeded,
  working,
  idle,
  offline;

  String label({int pendingCount = 0, int activeRuns = 0}) {
    switch (this) {
      case RosterAttentionState.urgent:
        return 'Urgent attention required';
      case RosterAttentionState.attentionNeeded:
        return pendingCount > 0
            ? 'Needs your input ($pendingCount)'
            : 'Needs your input';
      case RosterAttentionState.working:
        return activeRuns > 0 ? 'Working ($activeRuns active)' : 'Working';
      case RosterAttentionState.idle:
        return 'Ready';
      case RosterAttentionState.offline:
        return 'Offline';
    }
  }
}

/// Filter options exposed by `Key('roster-filter')` on `S02` Roster.
enum RosterStatusFilter {
  all,
  online,
  working,
  attention,
  offline;

  String get label {
    switch (this) {
      case RosterStatusFilter.all:
        return 'All';
      case RosterStatusFilter.online:
        return 'Online';
      case RosterStatusFilter.working:
        return 'Working';
      case RosterStatusFilter.attention:
        return 'Attention';
      case RosterStatusFilter.offline:
        return 'Disconnected';
    }
  }

  RosterStatusFilter get next {
    const values = RosterStatusFilter.values;
    return values[(index + 1) % values.length];
  }
}

/// Live presence, attention, and unread metadata merged with a generated [Bot].
@immutable
class RosterBotPresence {
  const RosterBotPresence({
    this.online = true,
    this.stateLabel,
    this.activeRuns = 0,
    this.pendingApprovals = 0,
    this.pendingSignIns = 0,
    this.failedRuns = 0,
    this.unreadCount = 0,
    this.lastConversationId,
  });

  final bool online;
  final String? stateLabel;
  final int activeRuns;
  final int pendingApprovals;
  final int pendingSignIns;
  final int failedRuns;
  final int unreadCount;
  final String? lastConversationId;

  RosterAttentionState get attentionState {
    if (!online) return RosterAttentionState.offline;
    if (failedRuns > 0) return RosterAttentionState.urgent;
    if (pendingApprovals > 0 || pendingSignIns > 0) {
      return RosterAttentionState.attentionNeeded;
    }
    if (activeRuns > 0 || stateLabel == 'working' || stateLabel == 'running') {
      return RosterAttentionState.working;
    }
    return RosterAttentionState.idle;
  }

  int get totalPendingAttention => pendingApprovals + pendingSignIns;

  RosterBotPresence copyWith({
    bool? online,
    String? stateLabel,
    int? activeRuns,
    int? pendingApprovals,
    int? pendingSignIns,
    int? failedRuns,
    int? unreadCount,
    String? lastConversationId,
  }) {
    return RosterBotPresence(
      online: online ?? this.online,
      stateLabel: stateLabel ?? this.stateLabel,
      activeRuns: activeRuns ?? this.activeRuns,
      pendingApprovals: pendingApprovals ?? this.pendingApprovals,
      pendingSignIns: pendingSignIns ?? this.pendingSignIns,
      failedRuns: failedRuns ?? this.failedRuns,
      unreadCount: unreadCount ?? this.unreadCount,
      lastConversationId: lastConversationId ?? this.lastConversationId,
    );
  }
}

/// Immutable view state for `S02` Roster (`FL-ROSTER`).
@immutable
class RosterState {
  const RosterState({
    required this.status,
    this.bots = const <Bot>[],
    this.channels = const <Channel>[],
    this.presenceByBot = const <String, RosterBotPresence>{},
    this.filter = RosterStatusFilter.all,
    this.errorMessage,
    this.actionError,
    this.isOffline = false,
    this.lastSyncedAt,
  });

  const RosterState.loading()
      : status = HugoScreenStatus.loading,
        bots = const <Bot>[],
        channels = const <Channel>[],
        presenceByBot = const <String, RosterBotPresence>{},
        filter = RosterStatusFilter.all,
        errorMessage = null,
        actionError = null,
        isOffline = false,
        lastSyncedAt = null;

  final HugoScreenStatus status;
  final List<Bot> bots;
  final List<Channel> channels;
  final Map<String, RosterBotPresence> presenceByBot;
  final RosterStatusFilter filter;
  final String? errorMessage;
  final String? actionError;
  final bool isOffline;
  final DateTime? lastSyncedAt;

  RosterBotPresence presenceFor(Bot bot) {
    final id = bot.id ?? '';
    return presenceByBot[id] ?? const RosterBotPresence(online: true);
  }

  List<Bot> get filteredBots {
    return bots.where((Bot bot) {
      final presence = presenceFor(bot);
      final attention = presence.attentionState;
      switch (filter) {
        case RosterStatusFilter.all:
          return true;
        case RosterStatusFilter.online:
          return presence.online;
        case RosterStatusFilter.working:
          return attention == RosterAttentionState.working;
        case RosterStatusFilter.attention:
          return attention == RosterAttentionState.urgent ||
              attention == RosterAttentionState.attentionNeeded;
        case RosterStatusFilter.offline:
          return !presence.online;
      }
    }).toList(growable: false);
  }

  RosterState copyWith({
    HugoScreenStatus? status,
    List<Bot>? bots,
    List<Channel>? channels,
    Map<String, RosterBotPresence>? presenceByBot,
    RosterStatusFilter? filter,
    String? errorMessage,
    bool clearError = false,
    String? actionError,
    bool clearActionError = false,
    bool? isOffline,
    DateTime? lastSyncedAt,
  }) {
    return RosterState(
      status: status ?? this.status,
      bots: bots ?? this.bots,
      channels: channels ?? this.channels,
      presenceByBot: presenceByBot ?? this.presenceByBot,
      filter: filter ?? this.filter,
      errorMessage: clearError ? null : (errorMessage ?? this.errorMessage),
      actionError:
          clearActionError ? null : (actionError ?? this.actionError),
      isOffline: isOffline ?? this.isOffline,
      lastSyncedAt: lastSyncedAt ?? this.lastSyncedAt,
    );
  }
}

/// Controls whether `FL-ROSTER` subscribes to the app-wide WebSocket stream.
///
/// Defaults to `true` in production (`HttpOverrides.current == null`) and
/// disables raw socket opens inside bare `flutter_test` harnesses unless a
/// test explicitly overrides this provider alongside `allEventsProvider` or
/// `eventStreamClientProvider`.
final rosterRealtimeEnabledProvider = Provider<bool>(
  (ref) => HttpOverrides.current == null,
);

/// Controls whether `FL-ROSTER` starts loading bots/channels immediately on build.
final rosterAutoLoadProvider = Provider<bool>((ref) => true);

/// Riverpod controller powering `S02` Roster (`FL-ROSTER`).
class RosterController extends Notifier<RosterState> {
  StreamSubscription<CachedSnapshot<List<Bot>>>? _botsSub;
  StreamSubscription<HugoEvent>? _accountEventsSub;
  bool _botsSettled = false;
  bool _channelsSettled = false;
  int _refreshEpoch = 0;

  @override
  RosterState build() {
    // Watch tenant/auth identity and repositories so sign-out or tenant switch
    // immediately clears stale bots, channels, and presence maps (`#18`).
    final auth = ref.watch(authStateProvider);
    final activeAccountId = ref.watch(activeAccountIdProvider);
    ref.watch(botRepositoryProvider);
    ref.watch(channelRepositoryProvider);
    final permissionsAsync = ref.watch(shellPermissionsProvider);

    final effectiveAccountId =
        activeAccountId.isNotEmpty ? activeAccountId : auth.accountId;

    _botsSettled = false;
    _channelsSettled = false;
    _refreshEpoch++;

    ref.onDispose(() {
      unawaited(_botsSub?.cancel());
      _botsSub = null;
      unawaited(_accountEventsSub?.cancel());
      _accountEventsSub = null;
    });

    if (ref.watch(rosterRealtimeEnabledProvider)) {
      ref.listen<AsyncValue<HugoEvent>>(allEventsProvider, (prev, next) {
        next.whenData(applyEvent);
      });
      final canReadEvents = permissionsAsync.maybeWhen(
        data: (ShellPermissions p) => p.can('event', 'read'),
        orElse: () => true,
      );
      if (auth.isSignedIn &&
          effectiveAccountId.isNotEmpty &&
          canReadEvents) {
        final client = ref.read(eventStreamClientProvider);
        unawaited(_accountEventsSub?.cancel());
        _accountEventsSub = client
            .subscribe(EventSubscriptionScope.account(effectiveAccountId))
            .listen(
          applyEvent,
          // Main currently returns 501 for `/api/v1/events`; never push roster
          // into error/offline solely because the real-time socket failed.
          onError: (Object _, StackTrace _) {},
        );
      }
    }

    if (ref.watch(rosterAutoLoadProvider)) {
      Future<void>.microtask(() {
        if (!ref.mounted) return;
        unawaited(refresh());
      });
    }

    return const RosterState.loading();
  }

  ShellPermissions? _resolvedPermissions() {
    return ref.read(shellPermissionsProvider).maybeWhen(
          data: (ShellPermissions p) => p,
          orElse: () => null,
        );
  }

  Future<void> refresh() async {
    final epoch = ++_refreshEpoch;
    final prevSub = _botsSub;
    _botsSub = null;
    _botsSettled = false;
    _channelsSettled = false;

    state = state.copyWith(
      status: state.bots.isEmpty && state.channels.isEmpty
          ? HugoScreenStatus.loading
          : state.status,
      clearError: true,
      clearActionError: true,
    );
    await prevSub?.cancel();
    if (!ref.mounted || epoch != _refreshEpoch) return;

    final perms = _resolvedPermissions();
    final canReadBots = perms == null || perms.can('bot', 'read');
    final canReadChannels = perms == null || perms.can('channel', 'read');

    final botRepo = ref.read(botRepositoryProvider);
    final channelRepo = ref.read(channelRepositoryProvider);

    if (canReadChannels) {
      unawaited(_loadChannels(channelRepo, epoch));
    } else {
      _channelsSettled = true;
      state = state.copyWith(channels: const <Channel>[]);
    }

    if (!canReadBots) {
      _botsSettled = true;
      state = state.copyWith(
        bots: const <Bot>[],
        status: _resolveStatus(
          bots: const <Bot>[],
          channels: state.channels,
          isOffline: state.isOffline,
          source: DataSource.network,
        ),
      );
      return;
    }

    _botsSub = botRepo.watchBots().listen(
      (CachedSnapshot<List<Bot>> snapshot) {
        if (!ref.mounted || epoch != _refreshEpoch) return;
        final nextBots = snapshot.data;
        final nextOffline = snapshot.isOffline;
        if (snapshot.source == DataSource.network ||
            nextOffline ||
            nextBots.isNotEmpty) {
          _botsSettled = true;
        }
        final nextStatus = _resolveStatus(
          bots: nextBots,
          channels: state.channels,
          isOffline: nextOffline,
          source: snapshot.source,
        );
        state = state.copyWith(
          status: nextStatus,
          bots: nextBots,
          isOffline: nextOffline,
          lastSyncedAt: snapshot.lastSyncedAt,
          clearError: true,
        );
      },
      onError: (Object error, StackTrace _) {
        if (!ref.mounted || epoch != _refreshEpoch) return;
        _botsSettled = true;
        final apiErr = error is HugoApiException ? error : null;
        if (apiErr != null && apiErr.isOffline) {
          state = state.copyWith(
            status: HugoScreenStatus.offline,
            isOffline: true,
            errorMessage: apiErr.message,
          );
          return;
        }
        state = state.copyWith(
          status: HugoScreenStatus.error,
          errorMessage: _formatError(error),
        );
      },
    );
  }

  Future<void> _loadChannels(ChannelRepository channelRepo, int epoch) async {
    try {
      final page = await channelRepo.listChannels();
      if (!ref.mounted || epoch != _refreshEpoch) return;
      _channelsSettled = true;
      final nextChannels = page.data;
      final nextStatus = state.status == HugoScreenStatus.error
          ? state.status
          : _resolveStatus(
              bots: state.bots,
              channels: nextChannels,
              isOffline: state.isOffline,
              source: DataSource.network,
            );
      state = state.copyWith(
        status: nextStatus,
        channels: nextChannels,
      );
    } on HugoApiException catch (err) {
      if (!ref.mounted || epoch != _refreshEpoch) return;
      _channelsSettled = true;
      if (err.isOffline) {
        state = state.copyWith(
          isOffline: true,
          status: HugoScreenStatus.offline,
        );
        return;
      }
      if (state.status == HugoScreenStatus.loading && _botsSettled) {
        state = state.copyWith(
          status: _resolveStatus(
            bots: state.bots,
            channels: state.channels,
            isOffline: state.isOffline,
            source: DataSource.network,
          ),
        );
      }
    } catch (_) {
      if (!ref.mounted || epoch != _refreshEpoch) return;
      _channelsSettled = true;
      if (state.status == HugoScreenStatus.loading && _botsSettled) {
        state = state.copyWith(
          status: _resolveStatus(
            bots: state.bots,
            channels: state.channels,
            isOffline: state.isOffline,
            source: DataSource.network,
          ),
        );
      }
    }
  }

  /// Resolves a real ULID conversation for [botId] via `listConversations`
  /// (and `createConversation` when none exists and the caller has
  /// `conversation:write`), avoiding hardcoded `/c/default` routes (`#19`).
  Future<String?> resolveConversationIdForBot(
    String botId, {
    required bool canRead,
    required bool canWrite,
  }) async {
    if (botId.isEmpty || !canRead) return null;
    final cachedId = state.presenceByBot[botId]?.lastConversationId;
    if (cachedId != null && cachedId.isNotEmpty && cachedId != 'default') {
      return cachedId;
    }

    final convRepo = ref.read(conversationRepositoryProvider);
    String? foundId;
    try {
      await for (final snap in convRepo.watchConversations(botId)) {
        for (final conv in snap.data) {
          final cid = conv.id?.trim();
          if (cid != null && cid.isNotEmpty) {
            foundId = cid;
            break;
          }
        }
        if (foundId != null || snap.source == DataSource.network || snap.isOffline) {
          break;
        }
      }
    } on HugoApiException catch (err) {
      if (!ref.mounted) return null;
      state = state.copyWith(actionError: _formatError(err));
      return null;
    }

    if (foundId != null) {
      _rememberLastConversation(botId, foundId);
      return foundId;
    }

    if (!canWrite) {
      if (ref.mounted) {
        state = state.copyWith(
          actionError:
              'No existing conversation for this bot and your role lacks conversation:write.',
        );
      }
      return null;
    }

    try {
      final created = await convRepo.createConversation(
        botId,
        const <String, Object?>{'title': 'New conversation'},
      );
      if (!ref.mounted) return null;
      final createdId = created.id?.trim();
      if (createdId != null && createdId.isNotEmpty) {
        _rememberLastConversation(botId, createdId);
        return createdId;
      }
      return null;
    } on HugoApiException catch (err) {
      if (!ref.mounted) return null;
      state = state.copyWith(actionError: _formatError(err));
      return null;
    }
  }

  void _rememberLastConversation(String botId, String conversationId) {
    if (!ref.mounted) return;
    final current = state.presenceByBot[botId] ?? const RosterBotPresence();
    state = state.copyWith(
      presenceByBot: Map<String, RosterBotPresence>.unmodifiable(
        <String, RosterBotPresence>{
          ...state.presenceByBot,
          botId: current.copyWith(lastConversationId: conversationId),
        },
      ),
      clearActionError: true,
    );
  }

  void setFilter(RosterStatusFilter filter) {
    state = state.copyWith(filter: filter);
  }

  void cycleFilter() {
    state = state.copyWith(filter: state.filter.next);
  }

  /// Applies a live AsyncAPI [HugoEvent] to update presence, attention rings,
  /// and unread badges in real time (`FL-ROSTER`, `CR-009`).
  void applyEvent(HugoEvent event) {
    final botId = switch (event) {
      BotPresenceEvent() => event.data.botId,
      _ => event.botId ?? '',
    };
    if (botId.isEmpty) return;

    final current = state.presenceByBot[botId] ?? const RosterBotPresence();
    RosterBotPresence updated = current;

    switch (event) {
      case BotPresenceEvent():
        updated = current.copyWith(
          online: event.data.online,
          stateLabel: event.data.state,
        );
        unawaited(ref.read(botRepositoryProvider).applyPresenceEvent(event));
      case RunStartedEvent():
        updated = current.copyWith(
          online: true,
          stateLabel: 'working',
          activeRuns: current.activeRuns + 1,
          lastConversationId:
              event.conversationId ?? current.lastConversationId,
        );
      case RunFinishedEvent():
        updated = current.copyWith(
          activeRuns: current.activeRuns > 0 ? current.activeRuns - 1 : 0,
          stateLabel: current.activeRuns <= 1 ? 'idle' : 'working',
        );
      case RunCancelledEvent():
      case RunInterruptedEvent():
        updated = current.copyWith(
          activeRuns: current.activeRuns > 0 ? current.activeRuns - 1 : 0,
          stateLabel: 'idle',
        );
      case RunFailedEvent():
        updated = current.copyWith(
          activeRuns: current.activeRuns > 0 ? current.activeRuns - 1 : 0,
          failedRuns: current.failedRuns + 1,
          stateLabel: 'error',
        );
      case ApprovalRequestedEvent():
        updated = current.copyWith(
          pendingApprovals: current.pendingApprovals + 1,
        );
      case ApprovalAnsweredEvent():
        updated = current.copyWith(
          pendingApprovals:
              current.pendingApprovals > 0 ? current.pendingApprovals - 1 : 0,
        );
      case SigninRequestedEvent():
        updated = current.copyWith(
          pendingSignIns: current.pendingSignIns + 1,
        );
      case SigninFinishedEvent():
        updated = current.copyWith(
          pendingSignIns:
              current.pendingSignIns > 0 ? current.pendingSignIns - 1 : 0,
        );
      case MessageCreatedEvent():
        if (event.data.role != 'user') {
          updated = current.copyWith(
            unreadCount: current.unreadCount + 1,
            lastConversationId: event.conversationId ??
                event.data.conversationId ??
                current.lastConversationId,
          );
        }
      default:
        return;
    }

    state = state.copyWith(
      presenceByBot: Map<String, RosterBotPresence>.unmodifiable(
        <String, RosterBotPresence>{
          ...state.presenceByBot,
          botId: updated,
        },
      ),
    );
  }

  /// Directly sets state for deterministic state verification in tests.
  void setStateForTesting(RosterState next) {
    state = next;
  }

  HugoScreenStatus _resolveStatus({
    required List<Bot> bots,
    required List<Channel> channels,
    required bool isOffline,
    required DataSource source,
  }) {
    if (isOffline) return HugoScreenStatus.offline;
    if (bots.isEmpty && channels.isEmpty) {
      if (!_botsSettled || !_channelsSettled || source == DataSource.cache) {
        return HugoScreenStatus.loading;
      }
      return HugoScreenStatus.empty;
    }
    return HugoScreenStatus.ready;
  }

  String _formatError(Object error) {
    if (error is HugoApiException) {
      if (error.statusCode == 403) {
        return 'Permission denied (403) while loading your roster.';
      }
      return error.message;
    }
    return 'Unable to load roster.';
  }
}

final rosterControllerProvider =
    NotifierProvider<RosterController, RosterState>(RosterController.new);
