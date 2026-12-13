import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_chat/hugo_chat.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import 'controller.dart';

/// `S19` Multi-bot Channel screen (`/channels/:channelId`, ticket `FL-CHANNELS`).
///
/// Renders a shared multi-bot channel transcript (`HugoMessageList`), composer
/// with `@bot` mention chips (`channel-send`), member management enforcing
/// 2..6 bot members (`channel-members-save`), and routing mode selection
/// (`auto` vs `lead`, `channel-routing-pick`) across all five UX states.
class ChannelScreen extends ConsumerStatefulWidget {
  const ChannelScreen({
    super.key,
    required this.channelId,
    this.animateSkeleton = false,
  });

  final String channelId;
  final bool animateSkeleton;

  @override
  ConsumerState<ChannelScreen> createState() => _ChannelScreenState();
}

class _ChannelScreenState extends ConsumerState<ChannelScreen> {
  final TextEditingController _messageController = TextEditingController();

  @override
  void dispose() {
    _messageController.dispose();
    super.dispose();
  }

  void _insertMention(String botName) {
    final current = _messageController.text;
    final prefix =
        current.isEmpty || current.endsWith(' ') ? current : '$current ';
    final updated = '$prefix@$botName ';
    _messageController.value = TextEditingValue(
      text: updated,
      selection: TextSelection.collapsed(offset: updated.length),
    );
  }

  Future<void> _submitMessage(ChannelController controller) async {
    final text = _messageController.text.trim();
    if (text.isEmpty) return;
    final sent = await controller.sendMessage(text);
    if (!mounted || !sent) return;
    _messageController.clear();
  }

  @override
  Widget build(BuildContext context) {
    final state = ref.watch(channelControllerProvider(widget.channelId));
    final controller =
        ref.read(channelControllerProvider(widget.channelId).notifier);
    final perms = ref
        .watch(shellPermissionsProvider)
        .maybeWhen(data: (p) => p, orElse: ShellPermissions.empty);
    final canWriteChannel = perms.can('channel', 'write');

    return KeyedSubtree(
      key: const Key('channel-page'),
      child: HugoScreenStateView(
        status: state.status,
        title: state.channel?.name ?? 'Channel · ${widget.channelId}',
        emptyMessage: 'This channel has no members or messages yet.',
        errorMessage: state.errorMessage ?? 'Unable to load channel.',
        animateSkeleton: widget.animateSkeleton,
        onRetry: controller.load,
        readyChild: _buildBody(
          context,
          state,
          controller,
          canWriteChannel: canWriteChannel,
        ),
      ),
    );
  }

  Widget _buildBody(
    BuildContext context,
    ChannelState state,
    ChannelController controller, {
    required bool canWriteChannel,
  }) {
    final tokens = context.hugoTokens;
    final channel = state.channel;
    final routingMode = state.draftRouting;
    final activeBotIds = state.activeBotIds;

    return SingleChildScrollView(
      padding: const EdgeInsets.all(20),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: <Widget>[
          Wrap(
            spacing: 10,
            runSpacing: 8,
            crossAxisAlignment: WrapCrossAlignment.center,
            children: <Widget>[
              Text(
                channel?.name ?? 'Channel · ${widget.channelId}',
                style: Theme.of(context).textTheme.headlineSmall,
              ),
              HugoStatusPill(
                key: const Key('channel-routing-pill'),
                kind: routingMode == 'lead'
                    ? HugoStatusKind.info
                    : HugoStatusKind.ok,
                label: routingMode == 'lead'
                    ? 'Routing: Lead (${state.botDisplayName(state.draftLeadBotId ?? '')})'
                    : 'Routing: Auto',
              ),
              HugoStatusPill(
                key: const Key('channel-members-count-pill'),
                kind: activeBotIds.length >= kMinChannelBotMembers &&
                        activeBotIds.length <= kMaxChannelBotMembers
                    ? HugoStatusKind.ok
                    : HugoStatusKind.warn,
                label: '${activeBotIds.length} bots',
              ),
              if (channel?.queued == true)
                HugoStatusPill(
                  kind: HugoStatusKind.warn,
                  label: 'Queued',
                ),
            ],
          ),
          if (channel?.instructions != null &&
              channel!.instructions!.isNotEmpty) ...<Widget>[
            const SizedBox(height: 4),
            Text(
              channel.instructions!,
              style: TextStyle(
                fontSize: tokens.typeBodySize,
                color: tokens.inkSecondary,
              ),
            ),
          ],
          if (state.feedbackMessage != null) ...<Widget>[
            const SizedBox(height: 12),
            HugoToast(
              key: const Key('channel-feedback-toast'),
              kind: HugoStatusKind.ok,
              statusLabel: 'Updated',
              message: state.feedbackMessage!,
            ),
          ],
          if (state.errorMessage != null) ...<Widget>[
            const SizedBox(height: 12),
            HugoToast(
              key: const Key('channel-error-toast'),
              kind: HugoStatusKind.error,
              statusLabel: 'Error',
              message: state.errorMessage!,
            ),
          ],
          const SizedBox(height: 16),
          LayoutBuilder(
            builder: (BuildContext context, BoxConstraints constraints) {
              final wide = constraints.maxWidth >= 860;
              final chatPane = _buildChatPane(
                context,
                state,
                controller,
                canWriteChannel: canWriteChannel,
              );
              final settingsPane = _buildSettingsPane(
                context,
                state,
                controller,
                canWriteChannel: canWriteChannel,
              );
              if (wide) {
                return Row(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: <Widget>[
                    Expanded(flex: 3, child: chatPane),
                    const SizedBox(width: 16),
                    SizedBox(width: 340, child: settingsPane),
                  ],
                );
              }
              return Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: <Widget>[
                  chatPane,
                  const SizedBox(height: 16),
                  settingsPane,
                ],
              );
            },
          ),
        ],
      ),
    );
  }

  Widget _panelCard(
    BuildContext context, {
    Key? key,
    required Widget child,
  }) {
    final tokens = context.hugoTokens;
    return DecoratedBox(
      key: key,
      decoration: BoxDecoration(
        color: tokens.surfaceCard,
        borderRadius: BorderRadius.circular(tokens.radiusLg),
        border: Border.all(color: tokens.fillBorder),
      ),
      child: Padding(
        padding: const EdgeInsets.all(14),
        child: child,
      ),
    );
  }

  Widget _buildChatPane(
    BuildContext context,
    ChannelState state,
    ChannelController controller, {
    required bool canWriteChannel,
  }) {
    final tokens = context.hugoTokens;
    final memberBots = state.bots
        .where((b) => b.id != null && state.activeBotIds.contains(b.id))
        .toList(growable: false);

    return _panelCard(
      context,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: <Widget>[
          Text(
            'Channel conversation',
            style: Theme.of(context).textTheme.titleMedium,
          ),
          const SizedBox(height: 8),
          SizedBox(
            height: 320,
            child: HugoMessageList(
              messages: state.messages,
              emptyState: Text(
                'No messages yet. Mention a bot with @name to start.',
                style: TextStyle(
                  fontSize: tokens.typeBodySize,
                  color: tokens.inkMuted,
                ),
              ),
            ),
          ),
          if (memberBots.isNotEmpty && canWriteChannel) ...<Widget>[
            const SizedBox(height: 8),
            Wrap(
              spacing: 6,
              runSpacing: 6,
              children: <Widget>[
                for (final bot in memberBots)
                  HugoChip(
                    key: Key('channel-mention-${bot.id}'),
                    label: '@${bot.name ?? bot.id}',
                    onTap: () => _insertMention(bot.name ?? bot.id!),
                  ),
              ],
            ),
          ],
          if (canWriteChannel) ...<Widget>[
            const SizedBox(height: 10),
            Row(
              crossAxisAlignment: CrossAxisAlignment.end,
              children: <Widget>[
                Expanded(
                  child: HugoTextField(
                    key: const Key('channel-message-input'),
                    controller: _messageController,
                    label: 'Message channel',
                    hintText: 'Message bots or @mention...',
                    onSubmitted: (_) => _submitMessage(controller),
                  ),
                ),
                const SizedBox(width: 10),
                HugoButton(
                  key: const Key('channel-send'),
                  label: 'Send',
                  loading: state.busyAction == 'send',
                  onPressed:
                      state.isBusy ? null : () => _submitMessage(controller),
                ),
              ],
            ),
          ],
        ],
      ),
    );
  }

  Widget _buildSettingsPane(
    BuildContext context,
    ChannelState state,
    ChannelController controller, {
    required bool canWriteChannel,
  }) {
    final tokens = context.hugoTokens;
    final isLead = state.draftRouting == 'lead';
    final nextMode = isLead ? 'auto' : 'lead';

    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: <Widget>[
        _panelCard(
          context,
          key: const Key('channel-routing-card'),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: <Widget>[
              Text(
                'Routing mode',
                style: Theme.of(context).textTheme.titleMedium,
              ),
              const SizedBox(height: 4),
              Text(
                isLead
                    ? 'Lead bot coordinates replies unless another bot is explicitly @mentioned.'
                    : 'Auto mode routes messages to every mentioned or relevant member bot.',
                style: TextStyle(
                  fontSize: tokens.typeCaptionSize,
                  color: tokens.inkSecondary,
                ),
              ),
              const SizedBox(height: 10),
              if (canWriteChannel)
                HugoButton(
                  key: const Key('channel-routing-pick'),
                  label: isLead ? 'Use Auto' : 'Use Lead',
                  variant: HugoButtonVariant.secondary,
                  loading: state.busyAction == 'routing',
                  onPressed: state.isBusy
                      ? null
                      : () => controller.setRoutingMode(nextMode),
                ),
              if (isLead && state.activeBotIds.isNotEmpty) ...<Widget>[
                const SizedBox(height: 10),
                Text(
                  'Lead bot',
                  style: TextStyle(
                    fontSize: tokens.typeCaptionSize,
                    color: tokens.inkMuted,
                  ),
                ),
                const SizedBox(height: 6),
                Wrap(
                  spacing: 6,
                  runSpacing: 6,
                  children: <Widget>[
                    for (final botId in state.activeBotIds)
                      HugoChip(
                        key: Key('channel-lead-bot-$botId'),
                        label: state.botDisplayName(botId),
                        selected: state.draftLeadBotId == botId,
                        enabled: canWriteChannel && !state.isBusy,
                        onTap: canWriteChannel && !state.isBusy
                            ? () => controller.setRoutingMode(
                                  'lead',
                                  leadBotId: botId,
                                )
                            : null,
                      ),
                  ],
                ),
              ],
            ],
          ),
        ),
        const SizedBox(height: 14),
        _panelCard(
          context,
          key: const Key('channel-members-card'),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: <Widget>[
              Text(
                'Bot members ($kMinChannelBotMembers..$kMaxChannelBotMembers)',
                style: Theme.of(context).textTheme.titleMedium,
              ),
              const SizedBox(height: 4),
              Text(
                'Selected: ${state.draftBotIds.length} of $kMaxChannelBotMembers max',
                style: TextStyle(
                  fontSize: tokens.typeCaptionSize,
                  color: state.hasValidBotCount
                      ? tokens.inkSecondary
                      : tokens.statusWarn,
                ),
              ),
              const SizedBox(height: 8),
              Wrap(
                spacing: 6,
                runSpacing: 6,
                children: <Widget>[
                  for (final bot in state.bots)
                    if (bot.id != null)
                      HugoChip(
                        key: Key('channel-member-bot-${bot.id}'),
                        label: bot.name ?? bot.id!,
                        selected: state.draftBotIds.contains(bot.id),
                        enabled: canWriteChannel && !state.isBusy,
                        onTap: canWriteChannel && !state.isBusy
                            ? () => controller.toggleDraftBot(bot.id!)
                            : null,
                      ),
                ],
              ),
              if (canWriteChannel) ...<Widget>[
                const SizedBox(height: 12),
                HugoButton(
                  key: const Key('channel-members-save'),
                  label: 'Save members',
                  loading: state.busyAction == 'members',
                  onPressed: state.isBusy ? null : controller.saveMembers,
                ),
              ],
            ],
          ),
        ),
      ],
    );
  }
}
