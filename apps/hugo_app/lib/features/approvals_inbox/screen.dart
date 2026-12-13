import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_chat/hugo_chat.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import '../../app/shell.dart';
import 'controller.dart';

/// S10 Approvals Inbox (`/approvals`).
///
/// Lists open approvals across all bots with bot filter (`inbox-filter-bot`),
/// clickable rows (`inbox-row`) opening the inline approval card, and
/// identical-kind bulk approval (`inbox-bulk-allow`).
class ApprovalsInboxScreen extends ConsumerWidget {
  const ApprovalsInboxScreen({
    super.key,
    this.animateSkeleton = true,
  });

  final bool animateSkeleton;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final state = ref.watch(approvalsInboxControllerProvider);
    final controller = ref.read(approvalsInboxControllerProvider.notifier);
    final perms = ref.watch(shellPermissionsProvider).maybeWhen(
          data: (ShellPermissions value) => value,
          orElse: ShellPermissions.empty,
        );
    final canAnswer = perms.can('approval', 'answer');

    return KeyedSubtree(
      key: const Key('approvals-page'),
      child: SizedBox.expand(
        key: const Key('screen-approvals-inbox'),
        child: HugoScreenStateView(
          status: state.status,
          title: 'Approvals inbox',
          emptyMessage: 'No open approvals across your bots.',
          errorMessage:
              state.errorMessage ?? 'Unable to load open approvals.',
          offlineMessage:
              state.offlineBanner ?? 'Offline — showing cached approvals.',
          onRetry: controller.refresh,
          animateSkeleton: animateSkeleton,
          readyChild: _ApprovalsInboxBody(
            state: state,
            controller: controller,
            canAnswer: canAnswer,
          ),
        ),
      ),
    );
  }
}

class _ApprovalsInboxBody extends StatelessWidget {
  const _ApprovalsInboxBody({
    required this.state,
    required this.controller,
    required this.canAnswer,
  });

  final ApprovalsInboxState state;
  final ApprovalsInboxController controller;
  final bool canAnswer;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final filtered = state.filteredApprovals;
    final pendingCount = filtered.where(isApprovalPending).length;
    final bulkTargets = state.bulkIdenticalTargets;
    final selected = state.selectedApproval;

    return LayoutBuilder(
      builder: (BuildContext ctx, BoxConstraints constraints) {
        final isWide = constraints.maxWidth >= kShellWideBreakpoint;
        final listPane = Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: <Widget>[
            _InboxToolbar(
              state: state,
              controller: controller,
              pendingCount: pendingCount,
              bulkTargets: bulkTargets,
              canAnswer: canAnswer,
            ),
            if (state.bulkResultMessage != null &&
                state.bulkResultMessage!.isNotEmpty) ...<Widget>[
              const SizedBox(height: 12),
              DecoratedBox(
                key: const Key('inbox-bulk-result'),
                decoration: BoxDecoration(
                  color: tokens.statusOkSurface,
                  borderRadius: BorderRadius.circular(tokens.radiusSm),
                  border: Border.all(color: tokens.statusOk),
                ),
                child: Padding(
                  padding:
                      const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
                  child: Text(
                    state.bulkResultMessage!,
                    style: TextStyle(
                      fontSize: tokens.typeBodySize,
                      color: tokens.statusOk,
                    ),
                  ),
                ),
              ),
            ],
            if (state.actionError != null &&
                state.actionError!.isNotEmpty) ...<Widget>[
              const SizedBox(height: 12),
              DecoratedBox(
                key: const Key('inbox-action-error'),
                decoration: BoxDecoration(
                  color: tokens.statusErrorSurface,
                  borderRadius: BorderRadius.circular(tokens.radiusSm),
                  border: Border.all(color: tokens.statusError),
                ),
                child: Padding(
                  padding:
                      const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
                  child: Text(
                    state.actionError!,
                    style: TextStyle(
                      fontSize: tokens.typeBodySize,
                      color: tokens.statusError,
                    ),
                  ),
                ),
              ),
            ],
            const SizedBox(height: 12),
            if (filtered.isEmpty)
              Padding(
                padding: const EdgeInsets.symmetric(vertical: 24),
                child: Center(
                  child: Text(
                    'No approvals match the selected bot filter.',
                    key: const Key('inbox-filtered-empty'),
                    style: TextStyle(
                      fontSize: tokens.typeBodySize,
                      color: tokens.inkSecondary,
                    ),
                  ),
                ),
              )
            else
              Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: <Widget>[
                  for (final approval in filtered)
                    KeyedSubtree(
                      key: ValueKey<String>(
                        'inbox-item-${approval.id ?? approval.hashCode}',
                      ),
                      child: Padding(
                        padding: const EdgeInsets.only(bottom: 8),
                        child: _InboxApprovalRow(
                          approval: approval,
                          botLabel: _botLabel(state, approval),
                          selected: selected?.id == approval.id,
                          queued: approval.id != null &&
                              state.queuedIds.contains(approval.id),
                          onTap: approval.id != null
                              ? () => controller.openApproval(approval.id!)
                              : null,
                        ),
                      ),
                    ),
                ],
              ),
          ],
        );

        final selectedOpen = selected != null &&
            isApprovalPending(selected) &&
            !state.submittingIds.contains(selected.id) &&
            !state.queuedIds.contains(selected.id);

        final detailPane = selected != null
            ? _InboxDetailCard(
                approval: selected,
                botLabel: _botLabel(state, selected),
                ruleAdded: state.ruleAddedIds.contains(selected.id) ||
                    parseInboxApprovalAnswer(selected.answer) ==
                        HugoApprovalAnswer.allowAlways,
                queued: selected.id != null &&
                    state.queuedIds.contains(selected.id),
                canAnswer: canAnswer && selectedOpen,
                onClose: controller.closeSelectedApproval,
                onAnswer: (HugoApprovalAnswer answer) =>
                    controller.answerApproval(selected.id ?? '', answer),
              )
            : DecoratedBox(
                key: const Key('inbox-detail-empty'),
                decoration: BoxDecoration(
                  color: tokens.surfaceCard,
                  borderRadius: BorderRadius.circular(tokens.radiusLg),
                  border: Border.all(color: tokens.fillBorder),
                ),
                child: Padding(
                  padding: const EdgeInsets.all(24),
                  child: Text(
                    'Select an approval row to review details and answer.',
                    style: TextStyle(
                      fontSize: tokens.typeBodySize,
                      color: tokens.inkSecondary,
                    ),
                  ),
                ),
              );

        return SingleChildScrollView(
          padding: const EdgeInsets.all(20),
          child: isWide
              ? Row(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: <Widget>[
                    Expanded(flex: 6, child: listPane),
                    const SizedBox(width: 20),
                    Expanded(flex: 5, child: detailPane),
                  ],
                )
              : Column(
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  children: <Widget>[
                    listPane,
                    if (selected != null) ...<Widget>[
                      const SizedBox(height: 16),
                      detailPane,
                    ],
                  ],
                ),
        );
      },
    );
  }

  String _botLabel(ApprovalsInboxState state, Approval approval) {
    final botId = extractApprovalBotId(approval);
    if (botId == null || botId.isEmpty) return 'Unknown bot';
    return state.botNames[botId] ?? botId;
  }
}

class _InboxToolbar extends StatelessWidget {
  const _InboxToolbar({
    required this.state,
    required this.controller,
    required this.pendingCount,
    required this.bulkTargets,
    required this.canAnswer,
  });

  final ApprovalsInboxState state;
  final ApprovalsInboxController controller;
  final int pendingCount;
  final List<Approval> bulkTargets;
  final bool canAnswer;

  static const String _allBotsValue = '__all__';

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final botIds = state.availableBotIds;
    final currentValue = state.selectedBotId ?? _allBotsValue;
    final bulkKind =
        bulkTargets.isNotEmpty ? (bulkTargets.first.kind ?? 'change') : '';

    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      mainAxisSize: MainAxisSize.min,
      children: <Widget>[
        Wrap(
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
                  'Approvals inbox',
                  style: TextStyle(
                    fontSize: tokens.typeHeadingSize,
                    fontWeight: hugoFontWeight(tokens.typeHeadingWeight),
                    color: tokens.inkPrimary,
                  ),
                ),
                const SizedBox(height: 4),
                Text(
                  'Review and answer pending actions across all bots.',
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
                  kind: pendingCount > 0
                      ? HugoStatusKind.warn
                      : HugoStatusKind.ok,
                  label: pendingCount > 0 ? '$pendingCount open' : 'Inbox clear',
                ),
                if (!canAnswer)
                  HugoStatusPill(
                    key: const Key('inbox-read-only-pill'),
                    kind: HugoStatusKind.idle,
                    label: 'View only',
                  ),
              ],
            ),
          ],
        ),
        const SizedBox(height: 12),
        Wrap(
          spacing: 12,
          runSpacing: 8,
          crossAxisAlignment: WrapCrossAlignment.center,
          children: <Widget>[
            DecoratedBox(
              decoration: BoxDecoration(
                color: tokens.surfaceCard,
                borderRadius: BorderRadius.circular(tokens.radiusMd),
                border: Border.all(color: tokens.fillBorderStrong),
              ),
              child: Padding(
                padding: const EdgeInsets.symmetric(horizontal: 10),
                child: DropdownButtonHideUnderline(
                  child: DropdownButton<String>(
                    key: const Key('inbox-filter-bot'),
                    value: botIds.contains(currentValue) ||
                            currentValue == _allBotsValue
                        ? currentValue
                        : _allBotsValue,
                    items: <DropdownMenuItem<String>>[
                      const DropdownMenuItem<String>(
                        value: _allBotsValue,
                        child: Text('All bots'),
                      ),
                      for (final botId in botIds)
                        DropdownMenuItem<String>(
                          value: botId,
                          child: Text(state.botNames[botId] ?? botId),
                        ),
                    ],
                    onChanged: (String? value) {
                      controller.setBotFilter(
                        value == _allBotsValue ? null : value,
                      );
                    },
                  ),
                ),
              ),
            ),
            if (canAnswer)
              HugoButton(
                key: const Key('inbox-bulk-allow'),
                label: state.bulkSubmitting
                    ? 'Allowing...'
                    : bulkTargets.isNotEmpty
                        ? 'Bulk-allow identical ($bulkKind · ${bulkTargets.length})'
                        : 'Bulk-allow identical',
                variant: HugoButtonVariant.primary,
                size: HugoButtonSize.sm,
                onPressed: bulkTargets.isNotEmpty && !state.bulkSubmitting
                    ? controller.bulkAllowIdentical
                    : null,
              ),
          ],
        ),
      ],
    );
  }
}

class _InboxApprovalRow extends StatelessWidget {
  const _InboxApprovalRow({
    required this.approval,
    required this.botLabel,
    required this.selected,
    required this.queued,
    required this.onTap,
  });

  final Approval approval;
  final String botLabel;
  final bool selected;
  final bool queued;
  final VoidCallback? onTap;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final rawStatus = (approval.status ?? 'open').toLowerCase();
    final pending = isApprovalPending(approval);
    final answer = parseInboxApprovalAnswer(approval.answer);

    final HugoStatusKind statusKind;
    final String statusLabel;
    if (queued) {
      statusKind = HugoStatusKind.info;
      statusLabel =
          answer != null ? 'Queued · ${answer.displayLabel}' : 'Queued';
    } else if (rawStatus == 'expired') {
      statusKind = HugoStatusKind.error;
      statusLabel = 'Expired';
    } else if (rawStatus == 'cancelled') {
      statusKind = HugoStatusKind.idle;
      statusLabel = 'Cancelled';
    } else if (pending) {
      statusKind = HugoStatusKind.warn;
      statusLabel = 'Pending · ${approval.kind ?? "change"}';
    } else if (answer == HugoApprovalAnswer.deny) {
      statusKind = HugoStatusKind.error;
      statusLabel = 'Denied';
    } else {
      statusKind = HugoStatusKind.ok;
      statusLabel = answer?.displayLabel ?? 'Answered';
    }

    return DecoratedBox(
      decoration: BoxDecoration(
        color: selected ? tokens.surfaceElevated : tokens.surfaceCard,
        borderRadius: BorderRadius.circular(tokens.radiusMd),
        border: Border.all(
          color: selected ? context.hugoTheme.accentColor : tokens.fillBorder,
          width: selected ? 1.5 : 1.0,
        ),
      ),
      child: HugoListRow(
        key: const Key('inbox-row'),
        title: approval.summary ?? 'Approval ${approval.id ?? ""}',
        subtitle: '$botLabel · Kind: ${approval.kind ?? "change"}',
        trailing: HugoStatusPill(kind: statusKind, label: statusLabel),
        onTap: onTap,
      ),
    );
  }
}

class _InboxDetailCard extends StatelessWidget {
  const _InboxDetailCard({
    required this.approval,
    required this.botLabel,
    required this.ruleAdded,
    required this.queued,
    required this.canAnswer,
    required this.onClose,
    required this.onAnswer,
  });

  final Approval approval;
  final String botLabel;
  final bool ruleAdded;
  final bool queued;
  final bool canAnswer;
  final VoidCallback onClose;
  final Future<void> Function(HugoApprovalAnswer answer) onAnswer;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final rawStatus = (approval.status ?? 'open').toLowerCase();
    final recordedAnswer = parseInboxApprovalAnswer(approval.answer);
    final details = <String, String>{
      'Bot': botLabel,
      ...formatInboxApprovalDetails(approval.detail),
    };

    return Column(
      key: const Key('inbox-detail-card'),
      crossAxisAlignment: CrossAxisAlignment.stretch,
      mainAxisSize: MainAxisSize.min,
      children: <Widget>[
        Row(
          mainAxisAlignment: MainAxisAlignment.spaceBetween,
          children: <Widget>[
            Text(
              'Selected approval',
              style: TextStyle(
                fontSize: tokens.typeTitleSize,
                fontWeight: hugoFontWeight(tokens.typeTitleWeight),
                color: tokens.inkPrimary,
              ),
            ),
            HugoButton(
              key: const Key('inbox-detail-close'),
              label: 'Close',
              variant: HugoButtonVariant.ghost,
              size: HugoButtonSize.sm,
              onPressed: onClose,
            ),
          ],
        ),
        const SizedBox(height: 8),
        HugoApprovalCard(
          key: ValueKey<String>(
            'inbox-approval-card-${approval.id ?? 'selected'}',
          ),
          id: approval.id ?? 'inbox-approval',
          actionKind: approval.kind ?? 'change',
          summary: approval.summary ?? 'Approve requested action',
          details: details,
          recordedAnswer: recordedAnswer,
          recordedBy: approval.answeredBy,
          canAnswer: canAnswer,
          canAllowAlways: canAnswer,
          onAnswer: onAnswer,
        ),
        if (queued) ...<Widget>[
          const SizedBox(height: 8),
          DecoratedBox(
            key: const Key('inbox-queued-banner'),
            decoration: BoxDecoration(
              color: tokens.statusInfoSurface,
              borderRadius: BorderRadius.circular(tokens.radiusSm),
              border: Border.all(color: tokens.statusInfo),
            ),
            child: Padding(
              padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
              child: Text(
                recordedAnswer != null
                    ? 'Queued · ${recordedAnswer.displayLabel} — will apply when bot reconnects.'
                    : 'Queued — will apply when bot reconnects.',
                style: TextStyle(
                  fontSize: tokens.typeCaptionSize,
                  color: tokens.statusInfo,
                ),
              ),
            ),
          ),
        ] else if (recordedAnswer == null &&
            (rawStatus == 'expired' || rawStatus == 'cancelled')) ...<Widget>[
          const SizedBox(height: 8),
          DecoratedBox(
            key: const Key('inbox-terminal-banner'),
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
        if (ruleAdded) ...<Widget>[
          const SizedBox(height: 8),
          DecoratedBox(
            key: const Key('inbox-rule-added-banner'),
            decoration: BoxDecoration(
              color: tokens.statusOkSurface,
              borderRadius: BorderRadius.circular(tokens.radiusSm),
              border: Border.all(color: tokens.statusOk),
            ),
            child: Padding(
              padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
              child: Text(
                'Rule added for future matching actions.',
                style: TextStyle(
                  fontSize: tokens.typeCaptionSize,
                  color: tokens.statusOk,
                ),
              ),
            ),
          ),
        ],
      ],
    );
  }
}
