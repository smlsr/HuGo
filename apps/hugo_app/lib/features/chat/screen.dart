import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_chat/hugo_chat.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/router.dart';
import '../../app/screen_state.dart';
import '../../app/shell.dart';
import '../../data/data.dart';
import 'controller.dart';

/// `S03` Chat screen (`FL-CHAT`, route `/bots/:botId/c/:conversationId`).
///
/// Renders streaming transcript bubbles (`HugoMessageList`), collapsible tool
/// activity rows (`Key('activity-row')`), inline approval/question cards,
/// per-run usage receipts (`Key('run-usage-receipt')`), model selection pill
/// (`Key('model-selector-pill')`), composer (`composer-send`, `attach-file`,
/// `run-cancel`, `conv-new`, `bot-model-pick`, `bot-mode-pick`), Casbin
/// `getMyPermissions` gating, and all five UX states.
class ChatScreen extends ConsumerStatefulWidget {
  const ChatScreen({
    super.key,
    required this.botId,
    required this.conversationId,
    this.onNavigateConversation,
    this.onOpenBotPanel,
  });

  final String botId;
  final String conversationId;
  final ValueChanged<String>? onNavigateConversation;
  final VoidCallback? onOpenBotPanel;

  @override
  ConsumerState<ChatScreen> createState() => _ChatScreenState();
}

class _ChatScreenState extends ConsumerState<ChatScreen> {
  final ValueNotifier<String> _streamingText = ValueNotifier<String>('');
  final TextEditingController _profileTextController = TextEditingController();
  bool _receiptExpanded = false;
  bool _modelPopoverOpen = false;

  ChatRouteKey get _routeKey => ChatRouteKey(
        botId: widget.botId,
        conversationId: widget.conversationId,
      );

  @override
  void dispose() {
    _streamingText.dispose();
    _profileTextController.dispose();
    super.dispose();
  }

  void _openConversation(String nextConvId) {
    final cb = widget.onNavigateConversation;
    if (cb != null) {
      cb(nextConvId);
      return;
    }
    GoRouter.maybeOf(context)
        ?.go(HugoRoutes.chatPath(widget.botId, nextConvId));
  }

  void _openPanel() {
    final cb = widget.onOpenBotPanel;
    if (cb != null) {
      cb();
      return;
    }
    GoRouter.maybeOf(context)?.go(HugoRoutes.botPanelPath(widget.botId));
  }

  List<HugoChatMessage> _buildMessages(
    ChatScreenState state,
    ShellPermissions permissions,
    ChatController controller,
  ) {
    final messages = <HugoChatMessage>[];
    final toolActivitiesByRun = <String, List<HugoActivityEntry>>{};
    for (final tool in state.stream.toolActivities.values) {
      final detailLines = <String>[
        'Tool: ${tool.tool}',
        'Decision: ${tool.decision}',
        if (tool.summary.isNotEmpty) 'Summary: ${tool.summary}',
        if (tool.argumentsText.isNotEmpty) 'Arguments: ${tool.argumentsText}',
        if (tool.outcome != null) 'Outcome: ${tool.outcome}',
        if (tool.error != null && tool.error!.isNotEmpty)
          'Error: ${tool.error}',
      ];
      final HugoStatusKind kind;
      final String statusLabel;
      if (tool.error != null && tool.error!.isNotEmpty) {
        kind = HugoStatusKind.error;
        statusLabel = 'Failed';
      } else if (tool.isFinished) {
        kind = HugoStatusKind.ok;
        statusLabel = tool.outcome ?? 'Done';
      } else {
        kind = HugoStatusKind.info;
        statusLabel = 'Running';
      }
      final entry = HugoActivityEntry(
        id: tool.callId,
        title: tool.summary.isNotEmpty ? tool.summary : tool.tool,
        statusKind: kind,
        statusLabel: statusLabel,
        detail: detailLines.join('\n'),
        durationLabel:
            tool.durationMs != null ? '${tool.durationMs} ms' : null,
      );
      toolActivitiesByRun.putIfAbsent(tool.runId, () => <HugoActivityEntry>[]).add(entry);
    }

    final attachedRuns = <String>{};
    for (final item in state.stream.messages) {
      final role = switch (item.role.toLowerCase()) {
        'user' => HugoMessageRole.user,
        'system' => HugoMessageRole.system,
        _ => HugoMessageRole.assistant,
      };
      final runActivities = (item.runId != null &&
              !attachedRuns.contains(item.runId))
          ? (toolActivitiesByRun[item.runId!] ?? const <HugoActivityEntry>[])
          : const <HugoActivityEntry>[];
      if (item.runId != null && runActivities.isNotEmpty) {
        attachedRuns.add(item.runId!);
      }
      messages.add(
        HugoChatMessage(
          id: item.id,
          role: role,
          senderName: role == HugoMessageRole.user
              ? 'You'
              : (role == HugoMessageRole.system
                  ? 'System'
                  : state.displayBotName),
          text: item.plainText,
          activities: runActivities,
        ),
      );
    }

    // Active streaming assistant bubble (isolated via ValueNotifier).
    final activeRun = state.activeRun;
    if (activeRun != null) {
      final liveText = activeRun.streamingText;
      if (_streamingText.value != liveText) {
        _streamingText.value = liveText;
      }
      final runActivities = !attachedRuns.contains(activeRun.runId)
          ? (toolActivitiesByRun[activeRun.runId] ??
              const <HugoActivityEntry>[])
          : const <HugoActivityEntry>[];
      if (runActivities.isNotEmpty) {
        attachedRuns.add(activeRun.runId);
      }
      messages.add(
        HugoChatMessage(
          id: 'stream_${activeRun.runId}',
          role: HugoMessageRole.assistant,
          senderName: state.displayBotName,
          text: liveText.isEmpty ? 'Thinking...' : liveText,
          isStreaming: true,
          activities: runActivities,
        ),
      );
    }

    // Surface any unattached tool activities (for example from a finished run
    // whose message arrived separately).
    final leftoverActivities = <HugoActivityEntry>[];
    for (final entry in toolActivitiesByRun.entries) {
      if (!attachedRuns.contains(entry.key)) {
        leftoverActivities.addAll(entry.value);
      }
    }
    if (leftoverActivities.isNotEmpty) {
      messages.add(
        HugoChatMessage(
          id: 'activities_${state.conversationId}',
          role: HugoMessageRole.assistant,
          senderName: state.displayBotName,
          text: '',
          activities: leftoverActivities,
        ),
      );
    }

    // Inline approval cards (`S04`).
    final canAnswerApproval = permissions.can('approval', 'answer');
    for (final approval in state.stream.approvals.values) {
      messages.add(
        HugoChatMessage(
          id: 'approval_${approval.id}',
          role: HugoMessageRole.assistant,
          senderName: state.displayBotName,
          text: '',
          inlineCard: HugoApprovalCard(
            id: approval.id,
            actionKind: approval.kind,
            summary: approval.summary,
            details: approval.detail == null
                ? const <String, String>{}
                : approval.detail!.map(
                    (String k, Object? v) => MapEntry(k, '${v ?? ''}'),
                  ),
            recordedAnswer: _parseRecordedAnswer(approval.answer),
            recordedBy: approval.answeredBy,
            canAnswer: canAnswerApproval,
            onAnswer: (HugoApprovalAnswer ans) =>
                controller.answerApproval(approval.id, ans),
          ),
        ),
      );
    }

    // Inline question cards.
    final canWriteConv = permissions.can('conversation', 'write');
    for (final q in state.stream.questions.values) {
      messages.add(
        HugoChatMessage(
          id: 'question_${q.id}',
          role: HugoMessageRole.assistant,
          senderName: state.displayBotName,
          text: '',
          inlineCard: HugoQuestionCard(
            id: q.id,
            question: q.prompt ?? 'Provide input to continue',
            options: <HugoQuestionOption>[
              for (final choice in q.choices ?? const <String>[])
                HugoQuestionOption(
                  id: choice.toLowerCase().replaceAll(RegExp(r'\W+'), '_'),
                  label: choice,
                ),
            ],
            recordedAnswer: q.selected,
            canAnswer: canWriteConv,
            onAnswer: (String answer) => controller.sendMessage(
              answer,
              const <HugoAttachment>[],
            ),
          ),
        ),
      );
    }

    return messages;
  }

  HugoApprovalAnswer? _parseRecordedAnswer(String? raw) {
    switch ((raw ?? '').trim().toLowerCase()) {
      case 'allow_once':
        return HugoApprovalAnswer.allowOnce;
      case 'allow_conversation':
        return HugoApprovalAnswer.allowConversation;
      case 'allow_always':
        return HugoApprovalAnswer.allowAlways;
      case 'deny':
        return HugoApprovalAnswer.deny;
      default:
        return null;
    }
  }

  @override
  Widget build(BuildContext context) {
    final state = ref.watch(chatControllerProvider(_routeKey));
    final controller = ref.read(chatControllerProvider(_routeKey).notifier);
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
            (state.status == HugoScreenStatus.ready ||
                state.status == HugoScreenStatus.empty)
        ? HugoScreenStatus.offline
        : state.status;

    final canWriteConversation = permissions.can('conversation', 'write');
    final canCancelRun = permissions.can('run', 'write');
    final canAttachFile =
        canWriteConversation && permissions.can('blob', 'write');
    final canEditBot = permissions.can('bot', 'write');

    return Column(
      key: const Key('chat-page'),
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: <Widget>[
        _ChatHeader(
          state: state,
          canEditBot: canEditBot,
          modelPopoverOpen: _modelPopoverOpen && !state.isCloudAutoLocked,
          onOpenBotPanel: _openPanel,
          onToggleModelPopover: () {
            if (canEditBot && !state.isCloudAutoLocked) {
              setState(() => _modelPopoverOpen = !_modelPopoverOpen);
            }
          },
        ),
        if (_modelPopoverOpen && canEditBot && !state.isCloudAutoLocked)
          _ModelSelectorPopover(
            state: state,
            profileController: _profileTextController,
            onSelectCloud: () {
              controller.selectCloudMode();
              setState(() => _modelPopoverOpen = false);
            },
            onApplyProfile: () {
              controller.selectProfileMode(
                profileText: _profileTextController.text,
              );
              setState(() => _modelPopoverOpen = false);
            },
            onSelectOption: (HugoModelOption opt) {
              controller.selectModel(opt);
              setState(() => _modelPopoverOpen = false);
            },
          ),
        if (state.actionError != null)
          _ChatNoticeBar(
            key: const Key('chat-action-error'),
            kind: HugoStatusKind.error,
            label: 'Error',
            message: state.actionError!,
          )
        else if (state.actionNotice != null)
          _ChatNoticeBar(
            key: const Key('chat-action-notice'),
            kind: HugoStatusKind.info,
            label: 'Status',
            message: state.actionNotice!,
          ),
        Expanded(
          child: _buildBody(
            context,
            state: state,
            effectiveStatus: effectiveStatus,
            shellHandlesOfflineBanner: shellHandlesOfflineBanner,
            permissions: permissions,
            controller: controller,
            canWriteConversation: canWriteConversation,
            canAttachFile: canAttachFile,
            canCancelRun: canCancelRun,
            canEditBot: canEditBot,
          ),
        ),
      ],
    );
  }

  Widget _buildBody(
    BuildContext context, {
    required ChatScreenState state,
    required HugoScreenStatus effectiveStatus,
    required bool shellHandlesOfflineBanner,
    required ShellPermissions permissions,
    required ChatController controller,
    required bool canWriteConversation,
    required bool canAttachFile,
    required bool canCancelRun,
    required bool canEditBot,
  }) {
    final messages = _buildMessages(state, permissions, controller);
    final activeRun = state.activeRun;
    final finishedRun = state.latestFinishedRun;

    final composer = Padding(
      padding: const EdgeInsets.fromLTRB(16, 8, 16, 12),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        mainAxisSize: MainAxisSize.min,
        children: <Widget>[
          if (!canWriteConversation)
            Padding(
              padding: const EdgeInsets.only(bottom: 8),
              child: Row(
                children: <Widget>[
                  HugoStatusPill(
                    key: const Key('chat-readonly-pill'),
                    kind: HugoStatusKind.idle,
                    label: 'Read only',
                  ),
                  const SizedBox(width: 8),
                  Expanded(
                    child: Text(
                      'You have read-only access to this conversation.',
                      style: TextStyle(
                        fontSize: context.hugoTokens.typeCaptionSize,
                        color: context.hugoTokens.inkSecondary,
                      ),
                    ),
                  ),
                ],
              ),
            ),
          HugoComposer(
            onSend: (String text, List<HugoAttachment> attachments) =>
                controller.sendMessage(text, attachments),
            onAttachFile: canAttachFile ? controller.attachFile : null,
            onRemoveAttachment: controller.removeAttachment,
            onCancelRun:
                canCancelRun ? () => controller.cancelActiveRun() : null,
            onNewConversation: canWriteConversation
                ? () async {
                    final created = await controller.createNewConversation();
                    final newId = created?.id;
                    if (newId != null && newId.isNotEmpty && mounted) {
                      _openConversation(newId);
                    }
                  }
                : null,
            onSelectModel: (HugoModelOption opt) =>
                controller.selectModel(opt),
            onSelectMode: (HugoApprovalMode mode) =>
                controller.selectApprovalMode(mode),
            attachments: state.stagedAttachments
                .map((ChatStagedAttachment s) => s.attachment)
                .toList(growable: false),
            modelOptions: state.modelOptions,
            selectedModelId: state.selectedModelId,
            approvalMode: state.approvalMode,
            isRunning: activeRun != null,
            enabled: effectiveStatus != HugoScreenStatus.loading,
            canSend: canWriteConversation,
            canChangeModel: canEditBot && !state.isCloudAutoLocked,
            canChangeMode: canEditBot,
          ),
        ],
      ),
    );

    final mainTranscript = Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: <Widget>[
        Expanded(
          child: HugoMessageList(
            messages: messages,
            streamingMessageId:
                activeRun != null ? 'stream_${activeRun.runId}' : null,
            streamingTextListenable:
                activeRun != null ? _streamingText : null,
            emptyState: Padding(
              padding: const EdgeInsets.all(24),
              child: Column(
                mainAxisSize: MainAxisSize.min,
                children: <Widget>[
                  HugoStatusPill(
                    kind: HugoStatusKind.idle,
                    label: 'Empty',
                  ),
                  const SizedBox(height: 10),
                  Text(
                    'Start a conversation with ${state.displayBotName}.',
                    style: Theme.of(context).textTheme.bodyMedium,
                  ),
                ],
              ),
            ),
          ),
        ),
        if (finishedRun != null && finishedRun.usage != null)
          _RunUsageReceiptBar(
            run: finishedRun,
            expanded: _receiptExpanded,
            onToggle: () =>
                setState(() => _receiptExpanded = !_receiptExpanded),
          ),
        composer,
      ],
    );

    final adaptiveReady = LayoutBuilder(
      builder: (BuildContext context, BoxConstraints constraints) {
        final showSidebar =
            constraints.maxWidth >= 960 && state.conversations.isNotEmpty;
        if (!showSidebar) return mainTranscript;
        return Row(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: <Widget>[
            _ConversationSidebar(
              conversations: state.conversations,
              activeConversationId: widget.conversationId,
              onSelect: _openConversation,
            ),
            Expanded(child: mainTranscript),
          ],
        );
      },
    );

    if (effectiveStatus == HugoScreenStatus.empty) {
      return Column(
        key: const Key('screen-state-empty'),
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: <Widget>[
          Expanded(child: adaptiveReady),
        ],
      );
    }

    if (effectiveStatus == HugoScreenStatus.offline &&
        shellHandlesOfflineBanner) {
      return KeyedSubtree(
        key: const Key('screen-state-offline'),
        child: adaptiveReady,
      );
    }

    return HugoScreenStateView(
      status: effectiveStatus,
      title: 'No messages yet',
      emptyMessage: 'Send a message to start chatting with ${state.displayBotName}.',
      errorMessage: state.errorMessage ?? 'Unable to load conversation.',
      offlineMessage: 'Offline — showing cached messages',
      animateSkeleton: false,
      onRetry: controller.refresh,
      readyChild: adaptiveReady,
    );
  }
}

class _ChatHeader extends StatelessWidget {
  const _ChatHeader({
    required this.state,
    required this.canEditBot,
    required this.modelPopoverOpen,
    required this.onOpenBotPanel,
    required this.onToggleModelPopover,
  });

  final ChatScreenState state;
  final bool canEditBot;
  final bool modelPopoverOpen;
  final VoidCallback onOpenBotPanel;
  final VoidCallback onToggleModelPopover;

  @override
  Widget build(BuildContext context) {
    final hugo = context.hugoTheme;
    final tokens = hugo.tokens;
    final activeRun = state.activeRun;
    final latestRun = state.latestFinishedRun;

    final HugoStatusKind runStatusKind;
    final String runStatusLabel;
    if (activeRun != null) {
      runStatusKind = HugoStatusKind.info;
      runStatusLabel = 'Streaming';
    } else if (latestRun?.status == 'cancelled') {
      runStatusKind = HugoStatusKind.warn;
      runStatusLabel = 'Cancelled';
    } else if (latestRun?.status == 'failed') {
      runStatusKind = HugoStatusKind.error;
      runStatusLabel = 'Run failed';
    } else if (state.status == HugoScreenStatus.offline) {
      runStatusKind = HugoStatusKind.warn;
      runStatusLabel = 'Offline';
    } else {
      runStatusKind = HugoStatusKind.ok;
      runStatusLabel = 'Ready';
    }

    final pill = HugoChip(
      key: const Key('model-selector-pill'),
      label: state.resolvedModelLabel,
      icon: state.isCloudAutoLocked ? Icons.lock_outline : Icons.auto_awesome,
      selected: modelPopoverOpen,
      enabled: canEditBot && !state.isCloudAutoLocked,
      onTap: canEditBot && !state.isCloudAutoLocked
          ? onToggleModelPopover
          : null,
    );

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
        padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 10),
        child: Wrap(
          spacing: 10,
          runSpacing: 8,
          alignment: WrapAlignment.spaceBetween,
          crossAxisAlignment: WrapCrossAlignment.center,
          children: <Widget>[
            Row(
              mainAxisSize: MainAxisSize.min,
              children: <Widget>[
                Text(
                  state.displayBotName,
                  style: Theme.of(context).textTheme.titleMedium,
                ),
                const SizedBox(width: 8),
                HugoStatusPill(
                  key: const Key('chat-status-pill'),
                  kind: runStatusKind,
                  label: runStatusLabel,
                ),
              ],
            ),
            Wrap(
              spacing: 8,
              runSpacing: 6,
              crossAxisAlignment: WrapCrossAlignment.center,
              children: <Widget>[
                if (state.isCloudAutoLocked)
                  Tooltip(
                    key: const Key('model-selector-managed-tooltip'),
                    message:
                        'Managed by your organization — automatic cloud routing',
                    child: pill,
                  )
                else
                  pill,
                HugoButton(
                  key: const Key('chat-open-panel'),
                  label: 'Bot panel',
                  size: HugoButtonSize.sm,
                  variant: HugoButtonVariant.secondary,
                  onPressed: onOpenBotPanel,
                ),
              ],
            ),
          ],
        ),
      ),
    );
  }
}

class _ModelSelectorPopover extends StatelessWidget {
  const _ModelSelectorPopover({
    required this.state,
    required this.profileController,
    required this.onSelectCloud,
    required this.onApplyProfile,
    required this.onSelectOption,
  });

  final ChatScreenState state;
  final TextEditingController profileController;
  final VoidCallback onSelectCloud;
  final VoidCallback onApplyProfile;
  final ValueChanged<HugoModelOption> onSelectOption;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final manualOptions = state.modelOptions
        .where((HugoModelOption o) => o.id != kCloudAutoOptionId)
        .toList(growable: false);

    return DecoratedBox(
      key: const Key('model-selector-popover'),
      decoration: BoxDecoration(
        color: tokens.surfaceCard,
        border: Border(bottom: BorderSide(color: tokens.fillBorder)),
      ),
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 10),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          mainAxisSize: MainAxisSize.min,
          children: <Widget>[
            Wrap(
              spacing: 8,
              runSpacing: 6,
              children: <Widget>[
                HugoChip(
                  key: const Key('model-popover-cloud'),
                  label: 'CLOUD · Auto',
                  selected: state.selectionMode == ModelSelectionModeEnum.cloud,
                  onTap: onSelectCloud,
                ),
                for (final opt in manualOptions)
                  HugoChip(
                    key: Key('model-popover-option-${opt.id}'),
                    label: opt.label,
                    selected:
                        state.selectionMode == ModelSelectionModeEnum.manual &&
                            state.selectedModelId == opt.id,
                    onTap: () => onSelectOption(opt),
                  ),
              ],
            ),
            const SizedBox(height: 8),
            Row(
              children: <Widget>[
                Expanded(
                  child: TextField(
                    key: const Key('model-popover-profile-input'),
                    controller: profileController,
                    decoration: const InputDecoration(
                      labelText: 'PROFILE preference (e.g. Fast & cheap)',
                      isDense: true,
                    ),
                  ),
                ),
                const SizedBox(width: 8),
                HugoButton(
                  key: const Key('model-popover-profile-apply'),
                  label: 'Use profile',
                  size: HugoButtonSize.sm,
                  variant: HugoButtonVariant.secondary,
                  onPressed: onApplyProfile,
                ),
              ],
            ),
          ],
        ),
      ),
    );
  }
}

class _RunUsageReceiptBar extends StatelessWidget {
  const _RunUsageReceiptBar({
    required this.run,
    required this.expanded,
    required this.onToggle,
  });

  final ActiveRunItem run;
  final bool expanded;
  final VoidCallback onToggle;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final usage = run.usage!;
    final totalTokens = usage.inputTokens + usage.outputTokens;
    final costUsd = usage.costMicros != null
        ? '\$${(usage.costMicros! / 1000000).toStringAsFixed(4)}'
        : '\$0.0000';

    return Padding(
      padding: const EdgeInsets.fromLTRB(16, 4, 16, 4),
      child: DecoratedBox(
        decoration: BoxDecoration(
          color: tokens.fillSubtle,
          borderRadius: BorderRadius.circular(tokens.radiusMd),
          border: Border.all(color: tokens.fillBorder),
        ),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          mainAxisSize: MainAxisSize.min,
          children: <Widget>[
            InkWell(
              key: const Key('run-usage-receipt'),
              onTap: onToggle,
              borderRadius: BorderRadius.circular(tokens.radiusMd),
              child: Padding(
                padding: const EdgeInsets.symmetric(
                  horizontal: 12,
                  vertical: 6,
                ),
                child: Row(
                  children: <Widget>[
                    Icon(
                      expanded ? Icons.expand_more : Icons.chevron_right,
                      size: 16,
                      color: tokens.inkSecondary,
                    ),
                    const SizedBox(width: 6),
                    Text(
                      'Usage receipt · $totalTokens tokens · $costUsd',
                      style: TextStyle(
                        fontSize: tokens.typeCaptionSize,
                        color: tokens.inkSecondary,
                      ),
                    ),
                    const Spacer(),
                    if (usage.model != null && usage.model!.isNotEmpty)
                      HugoStatusPill(
                        kind: HugoStatusKind.idle,
                        label: usage.model!,
                      ),
                  ],
                ),
              ),
            ),
            if (expanded)
              Padding(
                key: const Key('run-usage-receipt-detail'),
                padding: const EdgeInsets.fromLTRB(12, 0, 12, 8),
                child: Text(
                  'Input: ${usage.inputTokens} · Output: ${usage.outputTokens} · Cost: $costUsd',
                  style: TextStyle(
                    fontFamily: tokens.typeFontMono.split(',').first.trim(),
                    fontSize: tokens.typeCaptionSize,
                    color: tokens.inkCode,
                  ),
                ),
              ),
          ],
        ),
      ),
    );
  }
}

class _ConversationSidebar extends StatelessWidget {
  const _ConversationSidebar({
    required this.conversations,
    required this.activeConversationId,
    required this.onSelect,
  });

  final List<Conversation> conversations;
  final String activeConversationId;
  final ValueChanged<String> onSelect;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    return Container(
      key: const Key('chat-conversation-sidebar'),
      width: 240,
      decoration: BoxDecoration(
        color: tokens.surfaceSidebar,
        border: Border(right: BorderSide(color: tokens.fillBorder)),
      ),
      child: ListView.separated(
        padding: const EdgeInsets.all(10),
        itemCount: conversations.length,
        separatorBuilder: (_, _) => const SizedBox(height: 6),
        itemBuilder: (BuildContext context, int index) {
          final conv = conversations[index];
          final id = conv.id ?? '';
          return HugoListRow(
            key: Key('conv-item-$id'),
            title: (conv.title != null && conv.title!.trim().isNotEmpty)
                ? conv.title!.trim()
                : 'Conversation $id',
            selected: id == activeConversationId,
            onTap: id.isEmpty ? null : () => onSelect(id),
          );
        },
      ),
    );
  }
}

class _ChatNoticeBar extends StatelessWidget {
  const _ChatNoticeBar({
    super.key,
    required this.kind,
    required this.label,
    required this.message,
  });

  final HugoStatusKind kind;
  final String label;
  final String message;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final bg = kind == HugoStatusKind.error
        ? tokens.statusErrorSurface
        : tokens.statusInfoSurface;
    final border = kind == HugoStatusKind.error
        ? tokens.statusError
        : tokens.statusInfo;
    return DecoratedBox(
      decoration: BoxDecoration(
        color: bg,
        border: Border(bottom: BorderSide(color: border)),
      ),
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 6),
        child: Row(
          children: <Widget>[
            HugoStatusPill(kind: kind, label: label),
            const SizedBox(width: 8),
            Expanded(
              child: Text(
                message,
                style: TextStyle(
                  fontSize: tokens.typeCaptionSize,
                  color: tokens.inkPrimary,
                ),
              ),
            ),
          ],
        ),
      ),
    );
  }
}
