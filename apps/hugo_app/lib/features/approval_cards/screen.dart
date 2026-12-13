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
import 'controller.dart';

/// S04 Approval and Question Cards (`/bots/:botId/c/:conversationId#card`).
///
/// Renders approval cards (`approval-allow-once`, `approval-allow-conversation`,
/// `approval-allow-always`, `approval-deny`), bot question cards, and CR-009
/// interactive cards (masked 6-digit MFA Quick-Entry, Batched Routine Approval
/// Bundle, and Discovered Digital MCP Consent).
class ApprovalCardsScreen extends ConsumerWidget {
  const ApprovalCardsScreen({
    super.key,
    required this.botId,
    required this.conversationId,
    this.focusApprovalId,
    this.animateSkeleton = true,
  });

  final String botId;
  final String conversationId;
  final String? focusApprovalId;
  final bool animateSkeleton;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final args = ApprovalCardsArgs(
      botId: botId,
      conversationId: conversationId,
      focusApprovalId: focusApprovalId,
    );
    final state = ref.watch(approvalCardsControllerProvider(args));
    final controller = ref.read(approvalCardsControllerProvider(args).notifier);
    final perms = ref.watch(shellPermissionsProvider).maybeWhen(
          data: (ShellPermissions value) => value,
          orElse: ShellPermissions.empty,
        );

    final canAnswerApproval = perms.can('approval', 'answer');
    final canSubmitMfa = perms.can('signin', 'write');
    final canTakeOverSignIn = perms.can('sign_in', 'write');
    final canDecideDiscovery = perms.can('integration_policy', 'write');

    return KeyedSubtree(
      key: const Key('chat-page'),
      child: SizedBox.expand(
        key: const Key('screen-approval-cards'),
        child: HugoScreenStateView(
          status: state.status,
          title: 'Approval & question cards',
          emptyMessage:
              'No pending approvals or questions in this conversation.',
          errorMessage:
              state.errorMessage ?? 'Unable to load approval cards right now.',
          offlineMessage:
              state.offlineBanner ?? 'Offline — showing cached approval cards.',
          onRetry: controller.refresh,
          animateSkeleton: animateSkeleton,
          readyChild: _ApprovalCardsReadyBody(
            args: args,
            state: state,
            controller: controller,
            canAnswerApproval: canAnswerApproval,
            canSubmitMfa: canSubmitMfa,
            canTakeOverSignIn: canTakeOverSignIn,
            canDecideDiscovery: canDecideDiscovery,
          ),
        ),
      ),
    );
  }
}

class _ApprovalCardsReadyBody extends StatelessWidget {
  const _ApprovalCardsReadyBody({
    required this.args,
    required this.state,
    required this.controller,
    required this.canAnswerApproval,
    required this.canSubmitMfa,
    required this.canTakeOverSignIn,
    required this.canDecideDiscovery,
  });

  final ApprovalCardsArgs args;
  final ApprovalCardsState state;
  final ApprovalCardsController controller;
  final bool canAnswerApproval;
  final bool canSubmitMfa;
  final bool canTakeOverSignIn;
  final bool canDecideDiscovery;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final focused = state.focusedApproval;
    final pendingCount = state.approvals.where(isApprovalOpen).length;

    return LayoutBuilder(
      builder: (BuildContext ctx, BoxConstraints constraints) {
        final isWide = constraints.maxWidth >= kShellWideBreakpoint;
        final primaryColumn = Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          mainAxisSize: MainAxisSize.min,
          children: <Widget>[
            _ScreenHeader(
              botId: args.botId,
              conversationId: args.conversationId,
              pendingCount: pendingCount,
              canAnswerApproval: canAnswerApproval,
            ),
            if (state.actionNotice != null &&
                state.actionNotice!.isNotEmpty) ...<Widget>[
              const SizedBox(height: 12),
              DecoratedBox(
                key: const Key('approval-action-notice'),
                decoration: BoxDecoration(
                  color: tokens.statusInfoSurface,
                  borderRadius: BorderRadius.circular(tokens.radiusSm),
                  border: Border.all(color: tokens.statusInfo),
                ),
                child: Padding(
                  padding: const EdgeInsets.symmetric(
                    horizontal: 12,
                    vertical: 8,
                  ),
                  child: Text(
                    state.actionNotice!,
                    style: TextStyle(
                      fontSize: tokens.typeBodySize,
                      color: tokens.inkPrimary,
                    ),
                  ),
                ),
              ),
            ],
            if (focused != null) ...<Widget>[
              const SizedBox(height: 16),
              _FocusedApprovalSection(
                approval: focused,
                ruleAdded: state.ruleAddedApprovalIds.contains(focused.id) ||
                    parseApprovalAnswer(focused.answer) ==
                        HugoApprovalAnswer.allowAlways,
                queued: focused.id != null &&
                    state.queuedApprovalIds.contains(focused.id),
                canAnswer: canAnswerApproval &&
                    isApprovalOpen(focused) &&
                    !state.submittingApprovalIds.contains(focused.id) &&
                    !state.queuedApprovalIds.contains(focused.id),
                onAnswer: (HugoApprovalAnswer answer) =>
                    controller.answerApproval(focused.id ?? '', answer),
              ),
            ],
            if (state.approvals.length > 1) ...<Widget>[
              const SizedBox(height: 12),
              Wrap(
                spacing: 8,
                runSpacing: 8,
                children: <Widget>[
                  for (final item in state.approvals)
                    HugoChip(
                      key: ValueKey<String>('approval-queue-${item.id}'),
                      label: item.summary ?? item.kind ?? item.id ?? 'Approval',
                      selected: item.id == focused?.id,
                      onTap: item.id != null
                          ? () => controller.selectApproval(item.id!)
                          : null,
                    ),
                ],
              ),
            ],
            for (final question in state.questions) ...<Widget>[
              const SizedBox(height: 16),
              _buildQuestionCard(question),
            ],
          ],
        );

        final supplementalColumn = Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          mainAxisSize: MainAxisSize.min,
          children: <Widget>[
            for (final mfa in state.mfaChallenges) ...<Widget>[
              _MfaQuickEntryCard(
                key: ValueKey<String>('mfa-card-${mfa.requestId}'),
                item: mfa,
                canSubmitCode: canSubmitMfa,
                canTakeOver: canTakeOverSignIn,
                onSubmitCode: (String code) =>
                    controller.submitMfaCode(mfa.requestId, code),
                onTakeOver: () async {
                  final computerId =
                      await controller.takeOverMfaFallback(mfa.requestId);
                  if (computerId != null &&
                      computerId.isNotEmpty &&
                      ctx.mounted) {
                    final router = GoRouter.maybeOf(ctx);
                    router?.go(HugoRoutes.liveComputerPath(computerId));
                  }
                },
              ),
              const SizedBox(height: 16),
            ],
            for (final batch in state.routineBatches) ...<Widget>[
              _RoutineBatchCard(
                item: batch,
                canApprove: canAnswerApproval,
                onApproveAll: () =>
                    controller.approveRoutineBatch(batch.batchId),
              ),
              const SizedBox(height: 16),
            ],
            for (final discovery in state.discoveryCards) ...<Widget>[
              _DiscoveryConsentCard(
                item: discovery,
                canDecide: canDecideDiscovery,
                onDecide: (IntegrationDecisionRequestDecisionEnum decision) =>
                    controller.decideDiscovery(
                  discovery.integrationId,
                  decision,
                ),
              ),
              const SizedBox(height: 16),
            ],
          ],
        );

        final hasSupplemental = state.mfaChallenges.isNotEmpty ||
            state.routineBatches.isNotEmpty ||
            state.discoveryCards.isNotEmpty;

        return SingleChildScrollView(
          padding: const EdgeInsets.all(20),
          child: isWide && hasSupplemental
              ? Row(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: <Widget>[
                    Expanded(flex: 6, child: primaryColumn),
                    const SizedBox(width: 20),
                    Expanded(flex: 5, child: supplementalColumn),
                  ],
                )
              : Column(
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  children: <Widget>[
                    primaryColumn,
                    if (hasSupplemental) ...<Widget>[
                      const SizedBox(height: 16),
                      supplementalColumn,
                    ],
                  ],
                ),
        );
      },
    );
  }
  Widget _buildQuestionCard(ApprovalQuestionItem question) {
    Approval? backingApproval;
    for (final a in state.approvals) {
      if (a.id == question.id) {
        backingApproval = a;
        break;
      }
    }
    final isInteractiveApprovalQuestion = !question.isSecret &&
        backingApproval != null &&
        question.options.isNotEmpty &&
        question.options.every(
          (HugoQuestionOption o) => parseApprovalAnswer(o.label) != null,
        );
    if (!isInteractiveApprovalQuestion) {
      return _ReadOnlyQuestionCard(
        key: ValueKey<String>('question-readonly-${question.id}'),
        item: question,
      );
    }
    final open = isApprovalOpen(backingApproval) &&
        !state.submittingApprovalIds.contains(backingApproval.id) &&
        !state.queuedApprovalIds.contains(backingApproval.id);
    return HugoQuestionCard(
      key: ValueKey<String>('question-${question.id}'),
      id: question.id,
      question: question.question,
      options: question.options,
      allowCustomAnswer: false,
      recordedAnswer: question.recordedAnswer,
      canAnswer: canAnswerApproval && open,
      onAnswer: (String answer) =>
          controller.answerQuestion(question.id, answer),
    );
  }
}

class _ScreenHeader extends StatelessWidget {
  const _ScreenHeader({
    required this.botId,
    required this.conversationId,
    required this.pendingCount,
    required this.canAnswerApproval,
  });

  final String botId;
  final String conversationId;
  final int pendingCount;
  final bool canAnswerApproval;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    return Wrap(
      spacing: 12,
      runSpacing: 8,
      alignment: WrapAlignment.spaceBetween,
      crossAxisAlignment: WrapCrossAlignment.center,
      children: <Widget>[
        Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          mainAxisSize: MainAxisSize.min,
          children: <Widget>[
            Text(
              'Action approvals & cards',
              style: TextStyle(
                fontSize: tokens.typeHeadingSize,
                fontWeight: hugoFontWeight(tokens.typeHeadingWeight),
                color: tokens.inkPrimary,
              ),
            ),
            const SizedBox(height: 4),
            Text(
              'Bot $botId · Conversation $conversationId',
              style: TextStyle(
                fontSize: tokens.typeCaptionSize,
                color: tokens.inkSecondary,
              ),
            ),
          ],
        ),
        Wrap(
          spacing: 8,
          runSpacing: 6,
          children: <Widget>[
            HugoStatusPill(
              kind: pendingCount > 0 ? HugoStatusKind.warn : HugoStatusKind.ok,
              label: pendingCount > 0 ? '$pendingCount pending' : 'All clear',
            ),
            if (!canAnswerApproval)
              HugoStatusPill(
                key: const Key('approval-read-only-pill'),
                kind: HugoStatusKind.idle,
                label: 'View only',
              ),
          ],
        ),
      ],
    );
  }
}

class _FocusedApprovalSection extends StatelessWidget {
  const _FocusedApprovalSection({
    required this.approval,
    required this.ruleAdded,
    required this.queued,
    required this.canAnswer,
    required this.onAnswer,
  });

  final Approval approval;
  final bool ruleAdded;
  final bool queued;
  final bool canAnswer;
  final Future<void> Function(HugoApprovalAnswer answer) onAnswer;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final rawStatus = (approval.status ?? 'open').toLowerCase();
    final recorded = parseApprovalAnswer(approval.answer);
    final details = formatApprovalDetails(approval.detail);

    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      mainAxisSize: MainAxisSize.min,
      children: <Widget>[
        HugoApprovalCard(
          key: ValueKey<String>('approval-card-${approval.id ?? 'focused'}'),
          id: approval.id ?? 'approval',
          actionKind: approval.kind ?? 'change',
          summary: approval.summary ?? 'Approve requested action',
          details: details,
          recordedAnswer: recorded,
          recordedBy: approval.answeredBy,
          canAnswer: canAnswer,
          canAllowAlways: canAnswer,
          onAnswer: onAnswer,
        ),
        if (ruleAdded) ...<Widget>[
          const SizedBox(height: 8),
          DecoratedBox(
            key: const Key('approval-rule-added-banner'),
            decoration: BoxDecoration(
              color: tokens.statusOkSurface,
              borderRadius: BorderRadius.circular(tokens.radiusSm),
              border: Border.all(color: tokens.statusOk),
            ),
            child: Padding(
              padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
              child: Text(
                'Rule added — matching ${approval.kind ?? "actions"} are now always allowed here.',
                style: TextStyle(
                  fontSize: tokens.typeCaptionSize,
                  fontWeight: hugoFontWeight(tokens.typeTitleWeight),
                  color: tokens.statusOk,
                ),
              ),
            ),
          ),
        ],
        if (queued) ...<Widget>[
          const SizedBox(height: 8),
          DecoratedBox(
            key: const Key('approval-queued-banner'),
            decoration: BoxDecoration(
              color: tokens.statusInfoSurface,
              borderRadius: BorderRadius.circular(tokens.radiusSm),
              border: Border.all(color: tokens.statusInfo),
            ),
            child: Padding(
              padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
              child: Text(
                recorded != null
                    ? 'Queued · ${recorded.displayLabel} — will deliver when the bot reconnects.'
                    : 'Queued for delivery when the bot reconnects.',
                style: TextStyle(
                  fontSize: tokens.typeCaptionSize,
                  color: tokens.statusInfo,
                ),
              ),
            ),
          ),
        ] else if (recorded == null &&
            (rawStatus == 'expired' || rawStatus == 'cancelled')) ...<Widget>[
          const SizedBox(height: 8),
          DecoratedBox(
            key: const Key('approval-terminal-banner'),
            decoration: BoxDecoration(
              color: rawStatus == 'expired'
                  ? tokens.statusErrorSurface
                  : tokens.fillSubtle,
              borderRadius: BorderRadius.circular(tokens.radiusSm),
              border: Border.all(
                color: rawStatus == 'expired'
                    ? tokens.statusError
                    : tokens.fillBorder,
              ),
            ),
            child: Padding(
              padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
              child: Text(
                rawStatus == 'expired'
                    ? 'Expired — this approval is no longer open.'
                    : 'Cancelled — this approval was cancelled.',
                style: TextStyle(
                  fontSize: tokens.typeCaptionSize,
                  color: rawStatus == 'expired'
                      ? tokens.statusError
                      : tokens.inkSecondary,
                ),
              ),
            ),
          ),
        ],
      ],
    );
  }
}

class _ReadOnlyQuestionCard extends StatelessWidget {
  const _ReadOnlyQuestionCard({
    super.key,
    required this.item,
  });

  final ApprovalQuestionItem item;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final answered = item.recordedAnswer != null;
    final title = item.isSecret
        ? 'Secret requested (${item.secretName ?? 'credential'})'
        : 'Question from bot';

    return HugoChatCardShell(
      key: const Key('question-card'),
      title: title,
      subtitle: item.question,
      statusKind: answered ? HugoStatusKind.ok : HugoStatusKind.idle,
      statusLabel: answered ? 'Answered' : 'Read only',
      body: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        mainAxisSize: MainAxisSize.min,
        children: <Widget>[
          if (item.options.isNotEmpty) ...<Widget>[
            Wrap(
              spacing: 8,
              runSpacing: 8,
              children: <Widget>[
                for (final opt in item.options)
                  HugoChip(
                    key: Key('question-option-${opt.id}'),
                    label: opt.label,
                    selected: item.recordedAnswer == opt.label,
                    enabled: false,
                  ),
              ],
            ),
            const SizedBox(height: 8),
          ],
          if (answered)
            Text(
              'Recorded answer: ${item.recordedAnswer}',
              key: const Key('question-recorded-answer'),
              style: TextStyle(
                fontSize: tokens.typeCaptionSize,
                fontWeight: hugoFontWeight(tokens.typeTitleWeight),
                color: tokens.statusOk,
              ),
            )
          else
            Text(
              item.isSecret
                  ? 'Inline secret submission is unavailable until the Question Answer API ships (GAP-REPORT G-056). Do not enter secrets into chat messages.'
                  : 'Inline question replies are read-only until the Question Answer API ships (GAP-REPORT G-056).',
              key: const Key('question-readonly-notice'),
              style: TextStyle(
                fontSize: tokens.typeCaptionSize,
                color: tokens.inkSecondary,
              ),
            ),
        ],
      ),
      actions: const <Widget>[],
    );
  }
}

class _MfaQuickEntryCard extends StatefulWidget {
  const _MfaQuickEntryCard({
    super.key,
    required this.item,
    required this.canSubmitCode,
    required this.canTakeOver,
    required this.onSubmitCode,
    required this.onTakeOver,
  });

  final MfaQuickEntryItem item;
  final bool canSubmitCode;
  final bool canTakeOver;
  final Future<void> Function(String code) onSubmitCode;
  final Future<void> Function() onTakeOver;

  @override
  State<_MfaQuickEntryCard> createState() => _MfaQuickEntryCardState();
}

class _MfaQuickEntryCardState extends State<_MfaQuickEntryCard> {
  final TextEditingController _codeController = TextEditingController();

  @override
  void dispose() {
    _codeController.clear();
    _codeController.dispose();
    super.dispose();
  }

  Future<void> _submit() async {
    final code = _codeController.text.trim();
    if (code.isEmpty || !widget.canSubmitCode || widget.item.submitting) return;
    _codeController.clear();
    await widget.onSubmitCode(code);
  }

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final item = widget.item;
    final enabled = widget.canSubmitCode &&
        !item.submitting &&
        !item.accepted &&
        !item.escalatedToTakeover;

    final HugoStatusKind statusKind;
    final String statusLabel;
    if (item.accepted) {
      statusKind = HugoStatusKind.ok;
      statusLabel = 'Verified';
    } else if (item.escalatedToTakeover) {
      statusKind = HugoStatusKind.warn;
      statusLabel = 'Takeover required';
    } else if (item.submitting) {
      statusKind = HugoStatusKind.info;
      statusLabel = 'Submitting';
    } else {
      statusKind = HugoStatusKind.warn;
      statusLabel = 'MFA code needed';
    }

    return HugoChatCardShell(
      key: const Key('mfa-quick-entry-card'),
      title: 'Verification code for ${item.site}',
      subtitle:
          'Enter the 6-digit code. Codes are masked, sent directly to the browser, and never stored or logged.',
      statusKind: statusKind,
      statusLabel: statusLabel,
      errorMessage: item.errorMessage,
      body: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        mainAxisSize: MainAxisSize.min,
        children: <Widget>[
          HugoTextField(
            key: const Key('mfa-code-input'),
            controller: _codeController,
            label: '6-digit verification code',
            hintText: '••••••',
            obscureText: true,
            enabled: enabled,
            onChanged: (_) => setState(() {}),
            onSubmitted: (_) => _submit(),
          ),
          const SizedBox(height: 6),
          Text(
            'Attempts remaining: ${item.attemptsRemaining}',
            style: TextStyle(
              fontSize: tokens.typeCaptionSize,
              color: tokens.inkSecondary,
            ),
          ),
        ],
      ),
      actions: <Widget>[
        HugoButton(
          key: const Key('mfa-code-submit'),
          label: item.submitting ? 'Submitting...' : 'Submit code',
          variant: HugoButtonVariant.primary,
          size: HugoButtonSize.sm,
          onPressed: enabled && _codeController.text.trim().isNotEmpty
              ? _submit
              : null,
        ),
        HugoButton(
          key: const Key('mfa-takeover-fallback'),
          label: 'Take over browser instead',
          variant: HugoButtonVariant.secondary,
          size: HugoButtonSize.sm,
          onPressed: widget.canTakeOver && !item.submitting && !item.accepted
              ? widget.onTakeOver
              : null,
        ),
      ],
    );
  }
}

class _RoutineBatchCard extends StatelessWidget {
  const _RoutineBatchCard({
    required this.item,
    required this.canApprove,
    required this.onApproveAll,
  });

  final RoutineBatchItem item;
  final bool canApprove;
  final Future<void> Function() onApproveAll;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final statusKind = item.approved
        ? HugoStatusKind.ok
        : item.submitting
            ? HugoStatusKind.info
            : HugoStatusKind.warn;
    final statusLabel = item.approved
        ? 'Batch approved'
        : item.submitting
            ? 'Approving...'
            : '${item.approvalIds.length} steps pending';

    return HugoChatCardShell(
      key: const Key('routine-batch-card'),
      title: 'Routine batch · ${item.routineName}',
      subtitle:
          'Review and approve all ${item.approvalIds.length} grouped steps together. Each step is audited individually.',
      statusKind: statusKind,
      statusLabel: statusLabel,
      errorMessage: item.errorMessage,
      body: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        mainAxisSize: MainAxisSize.min,
        children: <Widget>[
          for (var i = 0; i < item.stepSummaries.length; i++)
            Padding(
              padding: const EdgeInsets.symmetric(vertical: 2),
              child: Text(
                '${i + 1}. ${item.stepSummaries[i]}',
                style: TextStyle(
                  fontSize: tokens.typeCaptionSize,
                  color: tokens.inkPrimary,
                ),
              ),
            ),
        ],
      ),
      actions: <Widget>[
        HugoButton(
          key: const Key('routine-batch-approve'),
          label: item.approved
              ? 'All ${item.approvalIds.length} approved'
              : 'Approve all (${item.approvalIds.length})',
          variant: HugoButtonVariant.primary,
          size: HugoButtonSize.sm,
          onPressed: canApprove && !item.approved && !item.submitting
              ? onApproveAll
              : null,
        ),
      ],
    );
  }
}

class _DiscoveryConsentCard extends StatelessWidget {
  const _DiscoveryConsentCard({
    required this.item,
    required this.canDecide,
    required this.onDecide,
  });

  final DiscoveryConsentItem item;
  final bool canDecide;
  final Future<void> Function(IntegrationDecisionRequestDecisionEnum decision)
      onDecide;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final enabled = canDecide && !item.isDecided && !item.submitting;

    final HugoStatusKind statusKind;
    final String statusLabel;
    if (item.decision == IntegrationDecisionRequestDecisionEnum.approve) {
      statusKind = HugoStatusKind.ok;
      statusLabel = 'Digital MCP approved';
    } else if (item.decision ==
        IntegrationDecisionRequestDecisionEnum.denyAndForceBrowser) {
      statusKind = HugoStatusKind.info;
      statusLabel = 'Force browser policy saved';
    } else if (item.decision == IntegrationDecisionRequestDecisionEnum.deny) {
      statusKind = HugoStatusKind.idle;
      statusLabel = 'Browser once';
    } else {
      statusKind = HugoStatusKind.warn;
      statusLabel = 'Consent required';
    }

    return HugoChatCardShell(
      key: const Key('discovery-consent-card'),
      title: 'Discovered Digital MCP · ${item.connectorName}',
      subtitle:
          'Candidate integration discovered for ${item.domain} (${item.origin}, ${item.transport}). Untrusted until approved.',
      statusKind: statusKind,
      statusLabel: statusLabel,
      errorMessage: item.errorMessage,
      body: item.policyRoutingMode != null
          ? Text(
              'Routing mode: ${item.policyRoutingMode!.value}',
              key: const Key('discovery-policy-status'),
              style: TextStyle(
                fontSize: tokens.typeCaptionSize,
                fontWeight: hugoFontWeight(tokens.typeTitleWeight),
                color: tokens.statusInfo,
              ),
            )
          : null,
      actions: <Widget>[
        HugoButton(
          key: const Key('discovery-use-mcp'),
          label: 'Use Digital MCP',
          variant: HugoButtonVariant.primary,
          size: HugoButtonSize.sm,
          onPressed: enabled
              ? () => onDecide(IntegrationDecisionRequestDecisionEnum.approve)
              : null,
        ),
        HugoButton(
          key: const Key('discovery-deny-browser'),
          label: 'Deny & Always Use Browser',
          variant: HugoButtonVariant.danger,
          size: HugoButtonSize.sm,
          onPressed: enabled
              ? () => onDecide(
                    IntegrationDecisionRequestDecisionEnum.denyAndForceBrowser,
                  )
              : null,
        ),
        HugoButton(
          key: const Key('discovery-browser-once'),
          label: 'Use Browser Once',
          variant: HugoButtonVariant.secondary,
          size: HugoButtonSize.sm,
          onPressed: enabled
              ? () => onDecide(IntegrationDecisionRequestDecisionEnum.deny)
              : null,
        ),
      ],
    );
  }
}
