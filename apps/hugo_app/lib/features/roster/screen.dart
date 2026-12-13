import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/router.dart';
import '../../app/screen_state.dart';
import '../../app/shell.dart';
import '../../data/data.dart';
import 'controller.dart';

/// `S02` Roster screen (`FL-ROSTER`, route `/`).
///
/// Displays named bots and channels with live `CR-009` attention-state rings,
/// explicit text status labels, unread counts, device badges, status filtering
/// (`roster-filter`), Casbin `getMyPermissions` gating (`roster-new-bot`),
/// command palette access (`cmdk-open`), and all five UX states.
class RosterScreen extends ConsumerWidget {
  const RosterScreen({
    super.key,
    this.onOpenBot,
    this.onOpenChannel,
    this.onNewBot,
  });

  final void Function(Bot bot, String conversationId)? onOpenBot;
  final ValueChanged<Channel>? onOpenChannel;
  final VoidCallback? onNewBot;

  Future<void> _openBot(
    BuildContext context,
    WidgetRef ref,
    Bot bot,
    ShellPermissions permissions,
  ) async {
    final botId = bot.id ?? '';
    if (botId.isEmpty) return;
    final canReadConv = permissions.can('conversation', 'read');
    final canWriteConv = permissions.can('conversation', 'write');
    if (!canReadConv) return;
    final convId = await ref
        .read(rosterControllerProvider.notifier)
        .resolveConversationIdForBot(
          botId,
          canRead: canReadConv,
          canWrite: canWriteConv,
        );
    if (convId == null || convId.isEmpty || !context.mounted) return;
    final cb = onOpenBot;
    if (cb != null) {
      cb(bot, convId);
      return;
    }
    GoRouter.maybeOf(context)?.go(HugoRoutes.chatPath(botId, convId));
  }

  void _openChannel(
    BuildContext context,
    Channel channel,
    ShellPermissions permissions,
  ) {
    if (!permissions.can('channel', 'read')) return;
    final channelId = channel.id ?? '';
    if (channelId.isEmpty) return;
    final cb = onOpenChannel;
    if (cb != null) {
      cb(channel);
      return;
    }
    GoRouter.maybeOf(context)?.go(HugoRoutes.channelPath(channelId));
  }

  void _openNewBot(BuildContext context) {
    final cb = onNewBot;
    if (cb != null) {
      cb();
      return;
    }
    GoRouter.maybeOf(context)?.go(HugoRoutes.newBot);
  }

  void _openStandaloneCommandPalette(
    BuildContext context,
    ShellPermissions permissions,
  ) {
    final items = buildShellCommandItems(
      permissions: permissions,
      onNavigate: (String route) {
        Navigator.of(context, rootNavigator: true).maybePop();
        GoRouter.maybeOf(context)?.go(route);
      },
    );
    showHugoCommandPalette<void>(
      context: context,
      items: items,
    );
  }

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final state = ref.watch(rosterControllerProvider);
    final connectivity = ref.watch(connectivityStatusProvider);
    final permissions = ref.watch(shellPermissionsProvider).maybeWhen(
          data: (ShellPermissions p) => p,
          orElse: ShellPermissions.empty,
        );
    final insideShell =
        context.findAncestorWidgetOfExactType<HugoAppShell>() != null;
    final shellHandlesOfflineBanner =
        insideShell && connectivity == ConnectivityStatus.offline;

    final effectiveStatus = connectivity == ConnectivityStatus.offline &&
            state.status == HugoScreenStatus.ready
        ? HugoScreenStatus.offline
        : state.status;

    final controller = ref.read(rosterControllerProvider.notifier);

    return Column(
      key: const Key('roster-page'),
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: <Widget>[
        _RosterHeader(
          state: state,
          insideShell: insideShell,
          onCycleFilter: controller.cycleFilter,
          onSelectFilter: controller.setFilter,
          onNewBot: () => _openNewBot(context),
          onOpenCommandPalette: () =>
              _openStandaloneCommandPalette(context, permissions),
        ),
        if (state.actionError != null)
          DecoratedBox(
            key: const Key('roster-action-error'),
            decoration: BoxDecoration(
              color: context.hugoTokens.statusErrorSurface,
              border: Border(
                bottom: BorderSide(color: context.hugoTokens.statusError),
              ),
            ),
            child: Padding(
              padding: const EdgeInsets.symmetric(horizontal: 20, vertical: 8),
              child: Text(
                state.actionError!,
                style: TextStyle(
                  fontSize: context.hugoTokens.typeCaptionSize,
                  color: context.hugoTokens.inkPrimary,
                ),
              ),
            ),
          ),
        Expanded(
          child: _buildBody(
            context,
            ref: ref,
            state: state,
            permissions: permissions,
            effectiveStatus: effectiveStatus,
            shellHandlesOfflineBanner: shellHandlesOfflineBanner,
            onRetry: controller.refresh,
            onResetFilter: () => controller.setFilter(RosterStatusFilter.all),
          ),
        ),
      ],
    );
  }

  Widget _buildBody(
    BuildContext context, {
    required WidgetRef ref,
    required RosterState state,
    required ShellPermissions permissions,
    required HugoScreenStatus effectiveStatus,
    required bool shellHandlesOfflineBanner,
    required VoidCallback onRetry,
    required VoidCallback onResetFilter,
  }) {
    final isOffline = effectiveStatus == HugoScreenStatus.offline;
    final canOpenBot = permissions.can('conversation', 'read');
    final canOpenChannel = permissions.can('channel', 'read');

    final readyContent = _RosterReadyBody(
      state: state,
      isOffline: isOffline,
      canOpenBot: canOpenBot,
      canOpenChannel: canOpenChannel,
      onOpenBot: (Bot bot) => _openBot(context, ref, bot, permissions),
      onOpenChannel: (Channel ch) => _openChannel(context, ch, permissions),
      onResetFilter: onResetFilter,
      onRetryOffline: onRetry,
    );

    if (isOffline && shellHandlesOfflineBanner) {
      return KeyedSubtree(
        key: const Key('screen-state-offline'),
        child: readyContent,
      );
    }

    return HugoScreenStateView(
      status: effectiveStatus,
      title: 'No bots yet',
      emptyMessage:
          'Create your first bot or join a channel to get started.',
      errorMessage: state.errorMessage ?? 'Unable to load roster.',
      offlineMessage: 'Offline — showing cached roster',
      animateSkeleton: false,
      onRetry: onRetry,
      emptyAction: PermissionGate(
        obj: 'bot',
        act: 'write',
        child: HugoButton(
          key: const Key('roster-empty-new-bot'),
          label: 'Create a bot',
          leadingIcon: Icons.add,
          onPressed: () => _openNewBot(context),
        ),
      ),
      readyChild: readyContent,
    );
  }
}

class _RosterHeader extends StatelessWidget {
  const _RosterHeader({
    required this.state,
    required this.insideShell,
    required this.onCycleFilter,
    required this.onSelectFilter,
    required this.onNewBot,
    required this.onOpenCommandPalette,
  });

  final RosterState state;
  final bool insideShell;
  final VoidCallback onCycleFilter;
  final ValueChanged<RosterStatusFilter> onSelectFilter;
  final VoidCallback onNewBot;
  final VoidCallback onOpenCommandPalette;

  @override
  Widget build(BuildContext context) {
    final hugo = context.hugoTheme;
    final tokens = hugo.tokens;

    return DecoratedBox(
      decoration: BoxDecoration(
        color: tokens.surfaceCanvas,
        border: Border(
          bottom: BorderSide(
            color: hugo.isHighContrast
                ? tokens.fillBorderStrong
                : tokens.fillBorder,
          ),
        ),
      ),
      child: Padding(
        padding: const EdgeInsets.fromLTRB(20, 16, 20, 12),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          mainAxisSize: MainAxisSize.min,
          children: <Widget>[
            LayoutBuilder(
              builder: (BuildContext context, BoxConstraints constraints) {
                final titleBlock = Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: <Widget>[
                    Text(
                      'Roster',
                      style: Theme.of(context).textTheme.headlineSmall,
                    ),
                    const SizedBox(height: 2),
                    Text(
                      'Bots and channels with live status, unread counts, and device badges.',
                      style: TextStyle(
                        fontSize: tokens.typeCaptionSize,
                        color: tokens.inkSecondary,
                      ),
                    ),
                  ],
                );
                final actionsBlock = Wrap(
                  spacing: 8,
                  runSpacing: 8,
                  crossAxisAlignment: WrapCrossAlignment.center,
                  children: <Widget>[
                    if (!insideShell)
                      HugoButton(
                        key: const Key('cmdk-open'),
                        label: 'Search · ⌘K',
                        leadingIcon: Icons.search,
                        size: HugoButtonSize.sm,
                        variant: HugoButtonVariant.secondary,
                        onPressed: onOpenCommandPalette,
                      ),
                    HugoButton(
                      key: const Key('roster-filter'),
                      label: 'Filter: ${state.filter.label}',
                      leadingIcon: Icons.filter_list,
                      size: HugoButtonSize.sm,
                      variant: HugoButtonVariant.secondary,
                      onPressed: onCycleFilter,
                    ),
                    PermissionGate(
                      obj: 'bot',
                      act: 'write',
                      child: HugoButton(
                        key: const Key('roster-new-bot'),
                        label: 'New bot',
                        leadingIcon: Icons.add,
                        size: HugoButtonSize.sm,
                        onPressed: onNewBot,
                      ),
                    ),
                  ],
                );

                if (constraints.maxWidth < 640) {
                  return Column(
                    crossAxisAlignment: CrossAxisAlignment.stretch,
                    children: <Widget>[
                      titleBlock,
                      const SizedBox(height: 10),
                      actionsBlock,
                    ],
                  );
                }

                return Row(
                  children: <Widget>[
                    Expanded(child: titleBlock),
                    const SizedBox(width: 12),
                    actionsBlock,
                  ],
                );
              },
            ),
            const SizedBox(height: 10),
            Wrap(
              spacing: 6,
              runSpacing: 6,
              children: <Widget>[
                for (final option in RosterStatusFilter.values)
                  HugoChip(
                    key: Key('roster-filter-${option.name}'),
                    label: option.label,
                    selected: state.filter == option,
                    onTap: () => onSelectFilter(option),
                  ),
              ],
            ),
          ],
        ),
      ),
    );
  }
}

class _RosterReadyBody extends StatelessWidget {
  const _RosterReadyBody({
    required this.state,
    required this.isOffline,
    required this.canOpenBot,
    required this.canOpenChannel,
    required this.onOpenBot,
    required this.onOpenChannel,
    required this.onResetFilter,
    required this.onRetryOffline,
  });

  final RosterState state;
  final bool isOffline;
  final bool canOpenBot;
  final bool canOpenChannel;
  final ValueChanged<Bot> onOpenBot;
  final ValueChanged<Channel> onOpenChannel;
  final VoidCallback onResetFilter;
  final VoidCallback onRetryOffline;

  @override
  Widget build(BuildContext context) {
    final bots = state.filteredBots;
    final channels = state.channels;

    final offlineRetryBar = isOffline
        ? Padding(
            padding: const EdgeInsets.only(bottom: 12),
            child: Row(
              children: <Widget>[
                HugoStatusPill(
                  key: const Key('roster-offline-status-pill'),
                  kind: HugoStatusKind.warn,
                  label: 'Offline (cached)',
                ),
                const SizedBox(width: 10),
                HugoButton(
                  key: const Key('roster-offline-retry'),
                  label: 'Retry',
                  leadingIcon: Icons.refresh,
                  size: HugoButtonSize.sm,
                  variant: HugoButtonVariant.secondary,
                  onPressed: onRetryOffline,
                ),
              ],
            ),
          )
        : null;

    return LayoutBuilder(
      builder: (BuildContext context, BoxConstraints constraints) {
        final isWide = constraints.maxWidth >= kShellWideBreakpoint;
        final botsSection = _BotsSection(
          bots: bots,
          totalBotCount: state.bots.length,
          filter: state.filter,
          isOffline: isOffline,
          canOpenBot: canOpenBot,
          presenceFor: state.presenceFor,
          onOpenBot: onOpenBot,
          onResetFilter: onResetFilter,
        );
        final channelsSection = _ChannelsSection(
          channels: channels,
          isOffline: isOffline,
          canOpenChannel: canOpenChannel,
          onOpenChannel: onOpenChannel,
        );

        if (isWide && channels.isNotEmpty) {
          return SingleChildScrollView(
            padding: const EdgeInsets.all(20),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: <Widget>[
                ?offlineRetryBar,
                Row(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: <Widget>[
                    Expanded(flex: 3, child: botsSection),
                    const SizedBox(width: 20),
                    Expanded(flex: 2, child: channelsSection),
                  ],
                ),
              ],
            ),
          );
        }

        return SingleChildScrollView(
          padding: const EdgeInsets.all(20),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: <Widget>[
              ?offlineRetryBar,
              botsSection,
              if (channels.isNotEmpty) ...<Widget>[
                const SizedBox(height: 20),
                channelsSection,
              ],
            ],
          ),
        );
      },
    );
  }
}

class _BotsSection extends StatelessWidget {
  const _BotsSection({
    required this.bots,
    required this.totalBotCount,
    required this.filter,
    required this.isOffline,
    required this.canOpenBot,
    required this.presenceFor,
    required this.onOpenBot,
    required this.onResetFilter,
  });

  final List<Bot> bots;
  final int totalBotCount;
  final RosterStatusFilter filter;
  final bool isOffline;
  final bool canOpenBot;
  final RosterBotPresence Function(Bot bot) presenceFor;
  final ValueChanged<Bot> onOpenBot;
  final VoidCallback onResetFilter;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;

    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      mainAxisSize: MainAxisSize.min,
      children: <Widget>[
        Row(
          children: <Widget>[
            Text(
              'Bots',
              style: Theme.of(context).textTheme.titleMedium,
            ),
            const SizedBox(width: 8),
            HugoStatusPill(
              kind: HugoStatusKind.info,
              label: '${bots.length} shown',
            ),
          ],
        ),
        const SizedBox(height: 10),
        if (bots.isEmpty && totalBotCount > 0)
          DecoratedBox(
            key: const Key('roster-filter-empty'),
            decoration: BoxDecoration(
              color: tokens.surfaceCard,
              borderRadius: BorderRadius.circular(tokens.radiusLg),
              border: Border.all(color: tokens.fillBorder),
            ),
            child: Padding(
              padding: const EdgeInsets.all(16),
              child: Row(
                children: <Widget>[
                  Expanded(
                    child: Text(
                      'No bots match the "${filter.label}" status filter.',
                      style: TextStyle(
                        fontSize: tokens.typeBodySize,
                        color: tokens.inkSecondary,
                      ),
                    ),
                  ),
                  HugoButton(
                    key: const Key('roster-filter-reset'),
                    label: 'Show all',
                    size: HugoButtonSize.sm,
                    variant: HugoButtonVariant.secondary,
                    onPressed: onResetFilter,
                  ),
                ],
              ),
            ),
          )
        else
          for (var i = 0; i < bots.length; i++) ...<Widget>[
            if (i > 0) const SizedBox(height: 8),
            _RosterBotRow(
              bot: bots[i],
              presence: presenceFor(bots[i]),
              isOffline: isOffline,
              isPrimaryRow: i == 0,
              onTap: canOpenBot ? () => onOpenBot(bots[i]) : null,
            ),
          ],
      ],
    );
  }
}

class _RosterBotRow extends StatelessWidget {
  const _RosterBotRow({
    required this.bot,
    required this.presence,
    required this.isOffline,
    required this.isPrimaryRow,
    required this.onTap,
  });

  final Bot bot;
  final RosterBotPresence presence;
  final bool isOffline;
  final bool isPrimaryRow;
  final VoidCallback? onTap;

  String _deviceBadge(String? placement) {
    switch ((placement ?? '').toLowerCase()) {
      case 'companion':
        return 'Companion';
      case 'host_with_failover':
        return 'Host + Failover';
      case 'host':
        return 'Host';
      case 'local':
        return 'Local';
      case 'hybrid':
        return 'Hybrid';
      case 'cloud':
        return 'Cloud';
      default:
        return bot.computerId != null && bot.computerId!.isNotEmpty
            ? 'Companion'
            : 'Cloud';
    }
  }

  HugoStatusKind _statusKind(RosterAttentionState attention) {
    switch (attention) {
      case RosterAttentionState.urgent:
        return HugoStatusKind.error;
      case RosterAttentionState.attentionNeeded:
        return HugoStatusKind.warn;
      case RosterAttentionState.working:
        return HugoStatusKind.info;
      case RosterAttentionState.idle:
        return HugoStatusKind.ok;
      case RosterAttentionState.offline:
        return HugoStatusKind.idle;
    }
  }

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final botId = bot.id ?? 'bot';
    final botName = (bot.name != null && bot.name!.trim().isNotEmpty)
        ? bot.name!.trim()
        : botId;
    final attention =
        isOffline ? RosterAttentionState.offline : presence.attentionState;
    final statusText = isOffline
        ? 'Offline (cached)'
        : attention.label(
            pendingCount: presence.totalPendingAttention,
            activeRuns: presence.activeRuns,
          );
    final statusKind = isOffline ? HugoStatusKind.warn : _statusKind(attention);
    final deviceLabel = _deviceBadge(bot.placement);
    final modeLabel = (bot.approvalMode ?? 'ask').toUpperCase();

    return KeyedSubtree(
      key: Key('roster-row-$botId'),
      child: HugoListRow(
        key: isPrimaryRow ? const Key('roster-row') : null,
        title: botName,
        subtitle: '$deviceLabel · Mode: $modeLabel',
        leading: _AttentionAvatarRing(
          name: botName,
          attention: attention,
          unreadCount: presence.unreadCount,
        ),
        trailing: Wrap(
          spacing: 6,
          runSpacing: 4,
          crossAxisAlignment: WrapCrossAlignment.center,
          children: <Widget>[
            if (presence.unreadCount > 0)
              DecoratedBox(
                key: Key('roster-unread-$botId'),
                decoration: BoxDecoration(
                  color: context.hugoTheme.accentColor,
                  borderRadius: BorderRadius.circular(tokens.radiusPill),
                ),
                child: Padding(
                  padding: const EdgeInsets.symmetric(
                    horizontal: 7,
                    vertical: 2,
                  ),
                  child: Text(
                    presence.unreadCount > 99
                        ? '99+'
                        : '${presence.unreadCount} unread',
                    style: TextStyle(
                      fontSize: tokens.typeCaptionSize,
                      fontWeight: hugoFontWeight(tokens.typeTitleWeight),
                      color: tokens.inkInverse,
                    ),
                  ),
                ),
              ),
            HugoStatusPill(
              key: Key('roster-status-$botId'),
              kind: statusKind,
              label: statusText,
            ),
          ],
        ),
        onTap: onTap,
      ),
    );
  }
}

/// Tokenized `CR-009` attention-state rim indicator around a bot's monogram.
/// Honors `MediaQuery.disableAnimationsOf(context)` and pairs with explicit
/// text status labels in [_RosterBotRow].
class _AttentionAvatarRing extends StatelessWidget {
  const _AttentionAvatarRing({
    required this.name,
    required this.attention,
    required this.unreadCount,
  });

  final String name;
  final RosterAttentionState attention;
  final int unreadCount;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final Color ringColor;
    switch (attention) {
      case RosterAttentionState.urgent:
        ringColor = tokens.statusError;
      case RosterAttentionState.attentionNeeded:
        ringColor = tokens.statusWarn;
      case RosterAttentionState.working:
        ringColor = tokens.statusInfo;
      case RosterAttentionState.idle:
        ringColor = tokens.identityTeal;
      case RosterAttentionState.offline:
        ringColor = tokens.statusIdle;
    }

    final initial = name.isNotEmpty ? name.substring(0, 1).toUpperCase() : 'H';

    return Semantics(
      label: '${attention.label()} avatar',
      child: Container(
        width: 38,
        height: 38,
        decoration: BoxDecoration(
          shape: BoxShape.circle,
          color: tokens.fillSubtle,
          border: Border.all(
            color: ringColor,
            width: attention == RosterAttentionState.urgent ? 3.0 : 2.0,
          ),
        ),
        alignment: Alignment.center,
        child: Text(
          initial,
          style: TextStyle(
            fontSize: tokens.typeBodySize,
            fontWeight: hugoFontWeight(tokens.typeHeadingWeight),
            color: tokens.inkPrimary,
          ),
        ),
      ),
    );
  }
}

class _ChannelsSection extends StatelessWidget {
  const _ChannelsSection({
    required this.channels,
    required this.isOffline,
    required this.canOpenChannel,
    required this.onOpenChannel,
  });

  final List<Channel> channels;
  final bool isOffline;
  final bool canOpenChannel;
  final ValueChanged<Channel> onOpenChannel;

  @override
  Widget build(BuildContext context) {
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      mainAxisSize: MainAxisSize.min,
      children: <Widget>[
        Row(
          children: <Widget>[
            Text(
              'Channels',
              style: Theme.of(context).textTheme.titleMedium,
            ),
            const SizedBox(width: 8),
            HugoStatusPill(
              kind: HugoStatusKind.idle,
              label: '${channels.length} channels',
            ),
          ],
        ),
        const SizedBox(height: 10),
        for (var i = 0; i < channels.length; i++) ...<Widget>[
          if (i > 0) const SizedBox(height: 8),
          HugoListRow(
            key: Key('roster-channel-${channels[i].id ?? i}'),
            title: '#${channels[i].name ?? channels[i].id ?? 'channel'}',
            subtitle:
                'Routing: ${(channels[i].routing ?? 'auto').toUpperCase()}',
            leading: const Icon(Icons.tag, size: 18),
            trailing: HugoStatusPill(
              kind: isOffline ? HugoStatusKind.warn : HugoStatusKind.ok,
              label: isOffline ? 'Cached' : 'Active',
            ),
            onTap: canOpenChannel ? () => onOpenChannel(channels[i]) : null,
          ),
        ],
      ],
    );
  }
}
