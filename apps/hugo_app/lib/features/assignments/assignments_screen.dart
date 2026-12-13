import 'dart:convert';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import 'controller.dart';

const double _kAssignmentsWideBreakpoint = 840.0;

const List<String> _kAssignmentStatuses = <String>[
  '',
  'open',
  'working',
  'waiting',
  'done',
  'failed',
  'cancelled',
];

HugoStatusKind _assignmentStatusKind(AssignmentStatusEnum status) {
  switch (status) {
    case AssignmentStatusEnum.open:
      return HugoStatusKind.info;
    case AssignmentStatusEnum.working:
      return HugoStatusKind.ok;
    case AssignmentStatusEnum.waiting:
      return HugoStatusKind.warn;
    case AssignmentStatusEnum.done:
      return HugoStatusKind.ok;
    case AssignmentStatusEnum.failed:
      return HugoStatusKind.error;
    case AssignmentStatusEnum.cancelled:
      return HugoStatusKind.idle;
  }
}

String _assignmentStatusLabel(String raw) {
  switch (raw.trim().toLowerCase()) {
    case '':
      return 'All statuses';
    case 'open':
      return 'Open';
    case 'working':
      return 'Working';
    case 'waiting':
      return 'Waiting';
    case 'done':
      return 'Done';
    case 'failed':
      return 'Failed';
    case 'cancelled':
      return 'Cancelled';
    default:
      return raw;
  }
}

bool _isActiveAssignment(AssignmentStatusEnum status) {
  return status == AssignmentStatusEnum.open ||
      status == AssignmentStatusEnum.working ||
      status == AssignmentStatusEnum.waiting;
}

/// S31 — A2A Delegation Board (`/assignments`, `CAP-A2A-FL`).
///
/// Renders tenant-scoped Agent-to-Agent delegation board grouped across all
/// six lifecycle columns (`open`, `working`, `waiting`, `done`, `failed`,
/// `cancelled`), status filtering (`assignment-filter-status`), clickable
/// delegation rows (`assignment-row`) revealing the delegation tree,
/// structured JSON payload, artifact references, and audit/authorization trail,
/// and Casbin `assignment:write`-gated cancellation (`assignment-cancel`).
class AssignmentsScreen extends ConsumerWidget {
  const AssignmentsScreen({
    super.key,
    this.forcedStatus,
  });

  /// Optional forced lifecycle status used by widget tests.
  final HugoScreenStatus? forcedStatus;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final boardState = ref.watch(assignmentsControllerProvider);
    final permissionsAsync = ref.watch(shellPermissionsProvider);
    final permissions = permissionsAsync.maybeWhen(
      data: (ShellPermissions p) => p,
      orElse: ShellPermissions.empty,
    );
    final canRead = permissions.can('assignment', 'read');
    final effectiveStatus = forcedStatus ?? boardState.status;
    final showRestricted =
        !canRead && forcedStatus == null && permissionsAsync.hasValue;

    return KeyedSubtree(
      key: const Key('assignments-page'),
      child: LayoutBuilder(
        builder: (BuildContext context, BoxConstraints constraints) {
          final isWide = constraints.maxWidth >= _kAssignmentsWideBreakpoint;
          return Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: <Widget>[
              _AssignmentsHeader(
                statusFilter: boardState.statusFilter,
                columns: boardState.resolvedColumns,
                canRead: !showRestricted,
                onFilterStatus: (String nextStatus) {
                  ref
                      .read(assignmentsControllerProvider.notifier)
                      .setStatusFilter(nextStatus);
                },
                onRefresh: () {
                  ref.read(assignmentsControllerProvider.notifier).refresh();
                },
              ),
              if (boardState.feedbackMessage != null)
                Padding(
                  padding: const EdgeInsets.fromLTRB(20, 8, 20, 0),
                  child: HugoToast(
                    key: const Key('assignment-cancel-feedback'),
                    kind: HugoStatusKind.ok,
                    statusLabel: 'Updated',
                    message: boardState.feedbackMessage!,
                  ),
                ),
              if (boardState.actionError != null)
                Padding(
                  padding: const EdgeInsets.fromLTRB(20, 8, 20, 0),
                  child: HugoToast(
                    key: const Key('assignment-action-error'),
                    kind: HugoStatusKind.error,
                    statusLabel: 'Error',
                    message: boardState.actionError!,
                  ),
                ),
              Expanded(
                child: showRestricted
                    ? _AssignmentsRestrictedView()
                    : HugoScreenStateView(
                        status: effectiveStatus,
                        title: 'A2A Delegation Board',
                        emptyMessage: boardState.statusFilter.isEmpty
                            ? 'No agent-to-agent assignments recorded yet.'
                            : 'No assignments in "${_assignmentStatusLabel(boardState.statusFilter)}" status.',
                        errorMessage: boardState.errorMessage ??
                            'Unable to load A2A delegation board.',
                        offlineMessage: boardState.errorMessage ??
                            'Offline — showing cached A2A delegation board',
                        animateSkeleton: false,
                        onRetry: () {
                          ref
                              .read(assignmentsControllerProvider.notifier)
                              .refresh();
                        },
                        emptyAction: boardState.statusFilter.isNotEmpty
                            ? HugoButton(
                                key: const Key('assignment-filter-reset'),
                                label: 'Show all statuses',
                                variant: HugoButtonVariant.secondary,
                                onPressed: () {
                                  ref
                                      .read(
                                        assignmentsControllerProvider.notifier,
                                      )
                                      .setStatusFilter('');
                                },
                              )
                            : null,
                        readyChild: _AssignmentsBody(
                          isWide: isWide,
                          state: boardState,
                          onSelect: (Assignment assignment) {
                            ref
                                .read(assignmentsControllerProvider.notifier)
                                .selectAssignment(assignment);
                          },
                          onCloseDetail: () {
                            ref
                                .read(assignmentsControllerProvider.notifier)
                                .clearSelection();
                          },
                          onRequestCancel: (Assignment assignment) =>
                              _confirmCancel(context, ref, assignment),
                        ),
                      ),
              ),
            ],
          );
        },
      ),
    );
  }

  Future<void> _confirmCancel(
    BuildContext context,
    WidgetRef ref,
    Assignment assignment,
  ) async {
    final reason = await showHugoDialog<String>(
      context: context,
      builder: (BuildContext dialogContext) =>
          _CancelAssignmentDialog(brief: assignment.brief),
    );

    if (reason != null) {
      await ref
          .read(assignmentsControllerProvider.notifier)
          .cancelAssignment(assignment.id, reason: reason);
    }
  }
}

class _CancelAssignmentDialog extends StatefulWidget {
  const _CancelAssignmentDialog({required this.brief});

  final String brief;

  @override
  State<_CancelAssignmentDialog> createState() =>
      _CancelAssignmentDialogState();
}

class _CancelAssignmentDialogState extends State<_CancelAssignmentDialog> {
  late final TextEditingController _reasonController;

  @override
  void initState() {
    super.initState();
    _reasonController = TextEditingController();
  }

  @override
  void dispose() {
    _reasonController.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return HugoDialog(
      key: const Key('assignment-cancel-dialog'),
      title: 'Cancel assignment?',
      content: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.start,
        children: <Widget>[
          Text(
            'Cancelling "${widget.brief}" cascades to active child delegations and notifies the assignee device.',
          ),
          const SizedBox(height: 12),
          HugoTextField(
            key: const Key('assignment-cancel-reason'),
            controller: _reasonController,
            label: 'Cancellation reason (optional)',
            hintText: 'e.g. superseded by operator',
          ),
        ],
      ),
      actions: <Widget>[
        HugoButton(
          key: const Key('assignment-cancel-dismiss'),
          label: 'Keep active',
          variant: HugoButtonVariant.ghost,
          size: HugoButtonSize.sm,
          onPressed: () => Navigator.of(context).pop(),
        ),
        HugoButton(
          key: const Key('assignment-cancel-confirm'),
          label: 'Confirm cancel',
          variant: HugoButtonVariant.danger,
          size: HugoButtonSize.sm,
          onPressed: () =>
              Navigator.of(context).pop(_reasonController.text.trim()),
        ),
      ],
    );
  }
}

class _AssignmentsRestrictedView extends StatelessWidget {
  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    return Center(
      key: const Key('assignments-forbidden'),
      child: Padding(
        padding: const EdgeInsets.all(24),
        child: ConstrainedBox(
          constraints: const BoxConstraints(maxWidth: 480),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: <Widget>[
              HugoStatusPill(
                kind: HugoStatusKind.error,
                label: 'Access denied (403)',
              ),
              const SizedBox(height: 12),
              Text(
                'Access denied (403): assignment:read permission is required.',
                textAlign: TextAlign.center,
                style: TextStyle(
                  fontSize: tokens.typeBodySize,
                  color: tokens.inkSecondary,
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}

class _AssignmentsHeader extends StatelessWidget {
  const _AssignmentsHeader({
    required this.statusFilter,
    required this.columns,
    required this.canRead,
    required this.onFilterStatus,
    required this.onRefresh,
  });

  final String statusFilter;
  final AssignmentBoardColumns columns;
  final bool canRead;
  final ValueChanged<String> onFilterStatus;
  final VoidCallback onRefresh;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;

    return DecoratedBox(
      decoration: BoxDecoration(
        color: tokens.surfaceCard,
        border: Border(bottom: BorderSide(color: tokens.fillBorder)),
      ),
      child: Padding(
        padding: const EdgeInsets.all(20),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: <Widget>[
            Text(
              'A2A Delegation Board',
              style: Theme.of(context).textTheme.headlineSmall,
            ),
            const SizedBox(height: 4),
            Text(
              'Inspect multi-bot delegation trees, structured payloads, artifact refs, and live lifecycle status.',
              style: TextStyle(
                fontSize: tokens.typeBodySize,
                color: tokens.inkSecondary,
              ),
            ),
            const SizedBox(height: 12),
            if (canRead) ...<Widget>[
              Wrap(
                spacing: 8,
                runSpacing: 8,
                crossAxisAlignment: WrapCrossAlignment.center,
                children: <Widget>[
                  PopupMenuButton<String>(
                    key: const Key('assignment-filter-status'),
                    initialValue: statusFilter,
                    onSelected: onFilterStatus,
                    itemBuilder: (BuildContext context) => _kAssignmentStatuses
                        .map(
                          (String value) => PopupMenuItem<String>(
                            key: Key(
                              value.isEmpty
                                  ? 'assignment-filter-option-all'
                                  : 'assignment-filter-option-$value',
                            ),
                            value: value,
                            child: Text(_assignmentStatusLabel(value)),
                          ),
                        )
                        .toList(growable: false),
                    child: DecoratedBox(
                      decoration: BoxDecoration(
                        color: tokens.fillControl,
                        borderRadius: BorderRadius.circular(tokens.radiusMd),
                        border: Border.all(color: tokens.fillBorder),
                      ),
                      child: Padding(
                        padding: const EdgeInsets.symmetric(
                          horizontal: 12,
                          vertical: 8,
                        ),
                        child: Row(
                          mainAxisSize: MainAxisSize.min,
                          children: <Widget>[
                            Icon(
                              Icons.filter_list,
                              size: 16,
                              color: tokens.inkPrimary,
                            ),
                            const SizedBox(width: 6),
                            Text(
                              'Status: ${_assignmentStatusLabel(statusFilter)}',
                              style: TextStyle(
                                fontSize: tokens.typeBodySize,
                                color: tokens.inkPrimary,
                              ),
                            ),
                          ],
                        ),
                      ),
                    ),
                  ),
                  HugoButton(
                    key: const Key('assignments-refresh'),
                    label: 'Refresh',
                    leadingIcon: Icons.refresh,
                    variant: HugoButtonVariant.secondary,
                    size: HugoButtonSize.sm,
                    onPressed: onRefresh,
                  ),
                ],
              ),
              const SizedBox(height: 12),
              Wrap(
                spacing: 8,
                runSpacing: 6,
                children: <Widget>[
                  _ColumnChip(
                    status: 'open',
                    label: 'Open (${columns.open.length})',
                    selected: statusFilter == 'open',
                    onTap: () =>
                        onFilterStatus(statusFilter == 'open' ? '' : 'open'),
                  ),
                  _ColumnChip(
                    status: 'working',
                    label: 'Working (${columns.working.length})',
                    selected: statusFilter == 'working',
                    onTap: () => onFilterStatus(
                      statusFilter == 'working' ? '' : 'working',
                    ),
                  ),
                  _ColumnChip(
                    status: 'waiting',
                    label: 'Waiting (${columns.waiting.length})',
                    selected: statusFilter == 'waiting',
                    onTap: () => onFilterStatus(
                      statusFilter == 'waiting' ? '' : 'waiting',
                    ),
                  ),
                  _ColumnChip(
                    status: 'done',
                    label: 'Done (${columns.done.length})',
                    selected: statusFilter == 'done',
                    onTap: () =>
                        onFilterStatus(statusFilter == 'done' ? '' : 'done'),
                  ),
                  _ColumnChip(
                    status: 'failed',
                    label: 'Failed (${columns.failed.length})',
                    selected: statusFilter == 'failed',
                    onTap: () => onFilterStatus(
                      statusFilter == 'failed' ? '' : 'failed',
                    ),
                  ),
                  _ColumnChip(
                    status: 'cancelled',
                    label: 'Cancelled (${columns.cancelled.length})',
                    selected: statusFilter == 'cancelled',
                    onTap: () => onFilterStatus(
                      statusFilter == 'cancelled' ? '' : 'cancelled',
                    ),
                  ),
                ],
              ),
            ],
          ],
        ),
      ),
    );
  }
}

class _ColumnChip extends StatelessWidget {
  const _ColumnChip({
    required this.status,
    required this.label,
    required this.selected,
    required this.onTap,
  });

  final String status;
  final String label;
  final bool selected;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    return HugoChip(
      key: Key('assignment-column-$status'),
      label: label,
      selected: selected,
      onTap: onTap,
    );
  }
}

class _AssignmentsBody extends StatelessWidget {
  const _AssignmentsBody({
    required this.isWide,
    required this.state,
    required this.onSelect,
    required this.onCloseDetail,
    required this.onRequestCancel,
  });

  final bool isWide;
  final AssignmentsState state;
  final ValueChanged<Assignment> onSelect;
  final VoidCallback onCloseDetail;
  final ValueChanged<Assignment> onRequestCancel;

  @override
  Widget build(BuildContext context) {
    final listView = ListView.separated(
      key: const Key('assignments-list'),
      padding: const EdgeInsets.all(20),
      itemCount: state.items.length,
      separatorBuilder: (_, _) => const SizedBox(height: 8),
      itemBuilder: (BuildContext context, int index) {
        final item = state.items[index];
        final isSelected = state.selectedAssignment?.id == item.id;
        return KeyedSubtree(
          key: Key('assignment-item-${item.id}'),
          child: HugoListRow(
            key: const Key('assignment-row'),
            title: item.brief,
            subtitle:
                '${item.requester.kind.value}:${item.requester.id} → ${item.assignee.kind.value}:${item.assignee.id} · '
                'Depth ${item.depth} · ${item.mode.value} · Origin ${item.origin.value}',
            selected: isSelected,
            onTap: () => onSelect(item),
            trailing: Wrap(
              spacing: 8,
              crossAxisAlignment: WrapCrossAlignment.center,
              children: <Widget>[
                if (item.tainted == true)
                  HugoStatusPill(
                    kind: HugoStatusKind.warn,
                    label: 'Tainted',
                  ),
                HugoStatusPill(
                  kind: _assignmentStatusKind(item.status),
                  label: _assignmentStatusLabel(item.status.value),
                ),
              ],
            ),
          ),
        );
      },
    );

    final selected = state.selectedAssignment;
    if (selected == null) {
      return listView;
    }

    final detailPane = _AssignmentDetailPane(
      assignment: selected,
      tree: state.selectedTree,
      isLoadingDetail: state.isLoadingDetail,
      isCancelling: state.isCancelling,
      onClose: onCloseDetail,
      onCancel: () => onRequestCancel(selected),
    );

    if (isWide) {
      return Row(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: <Widget>[
          Expanded(flex: 5, child: listView),
          VerticalDivider(
            width: 1,
            thickness: 1,
            color: context.hugoTokens.fillBorder,
          ),
          Expanded(flex: 5, child: detailPane),
        ],
      );
    }

    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: <Widget>[
        Expanded(flex: 4, child: listView),
        Divider(
          height: 1,
          thickness: 1,
          color: context.hugoTokens.fillBorder,
        ),
        Expanded(flex: 6, child: detailPane),
      ],
    );
  }
}

class _AssignmentDetailPane extends StatelessWidget {
  const _AssignmentDetailPane({
    required this.assignment,
    required this.tree,
    required this.isLoadingDetail,
    required this.isCancelling,
    required this.onClose,
    required this.onCancel,
  });

  final Assignment assignment;
  final List<Assignment> tree;
  final bool isLoadingDetail;
  final bool isCancelling;
  final VoidCallback onClose;
  final VoidCallback onCancel;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final monoFamily = tokens.typeFontMono.split(',').first.trim();
    final canCancelState = _isActiveAssignment(assignment.status);

    return SingleChildScrollView(
      key: const Key('assignment-detail-pane'),
      padding: const EdgeInsets.all(20),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: <Widget>[
          Row(
            children: <Widget>[
              Expanded(
                child: Text(
                  assignment.brief,
                  style: Theme.of(context).textTheme.titleMedium,
                ),
              ),
              HugoStatusPill(
                kind: _assignmentStatusKind(assignment.status),
                label: _assignmentStatusLabel(assignment.status.value),
              ),
              const SizedBox(width: 8),
              HugoButton(
                key: const Key('assignment-detail-close'),
                label: 'Close',
                variant: HugoButtonVariant.ghost,
                size: HugoButtonSize.sm,
                onPressed: onClose,
              ),
            ],
          ),
          const SizedBox(height: 8),
          if (isLoadingDetail)
            const Padding(
              padding: EdgeInsets.only(bottom: 10),
              child: HugoSkeleton(
                width: double.infinity,
                height: 20,
                animate: false,
              ),
            ),
          if (canCancelState)
            Padding(
              padding: const EdgeInsets.only(bottom: 14),
              child: PermissionGate(
                obj: 'assignment',
                act: 'write',
                child: HugoButton(
                  key: const Key('assignment-cancel'),
                  label: isCancelling ? 'Cancelling…' : 'Cancel assignment',
                  leadingIcon: Icons.cancel_outlined,
                  variant: HugoButtonVariant.danger,
                  size: HugoButtonSize.sm,
                  loading: isCancelling,
                  onPressed: onCancel,
                ),
              ),
            ),
          _DetailSection(
            title: 'Delegation Tree',
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: <Widget>[
                for (final node in tree)
                  Padding(
                    padding: EdgeInsets.only(
                      left: ((node.depth - 1).clamp(0, 3)) * 14.0,
                      bottom: 6,
                    ),
                    child: Row(
                      children: <Widget>[
                        Expanded(
                          child: Text(
                            'L${node.depth} · ${node.requester.id} → ${node.assignee.id} (${node.brief})',
                            style: TextStyle(
                              fontSize: tokens.typeCaptionSize,
                              fontWeight: node.id == assignment.id
                                  ? hugoFontWeight(tokens.typeTitleWeight)
                                  : FontWeight.normal,
                              color: tokens.inkPrimary,
                            ),
                          ),
                        ),
                        const SizedBox(width: 8),
                        HugoStatusPill(
                          kind: _assignmentStatusKind(node.status),
                          label: _assignmentStatusLabel(node.status.value),
                        ),
                      ],
                    ),
                  ),
              ],
            ),
          ),
          const SizedBox(height: 12),
          _DetailSection(
            title: 'Structured Payload',
            child: Text(
              assignment.payload == null || assignment.payload!.isEmpty
                  ? 'No structured payload attached.'
                  : const JsonEncoder.withIndent('  ')
                      .convert(assignment.payload),
              key: const Key('assignment-detail-payload'),
              style: TextStyle(
                fontFamily: monoFamily,
                fontSize: tokens.typeCaptionSize,
                color: tokens.inkPrimary,
              ),
            ),
          ),
          const SizedBox(height: 12),
          _DetailSection(
            title: 'Artifact References',
            child: (assignment.artifactRefs == null ||
                    assignment.artifactRefs!.isEmpty)
                ? Text(
                    'No artifacts attached.',
                    style: TextStyle(
                      fontSize: tokens.typeCaptionSize,
                      color: tokens.inkMuted,
                    ),
                  )
                : Column(
                    key: const Key('assignment-detail-artifacts'),
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: <Widget>[
                      for (final ref in assignment.artifactRefs!)
                        Padding(
                          padding: const EdgeInsets.only(bottom: 4),
                          child: Text(
                            '${ref.filename ?? ref.blobId} · ${ref.mimeType ?? 'application/octet-stream'} · sha256:${ref.sha256.length > 12 ? ref.sha256.substring(0, 12) : ref.sha256}',
                            style: TextStyle(
                              fontFamily: monoFamily,
                              fontSize: tokens.typeCaptionSize,
                              color: tokens.inkPrimary,
                            ),
                          ),
                        ),
                    ],
                  ),
          ),
          if ((assignment.result ?? '').isNotEmpty ||
              (assignment.resultData != null &&
                  assignment.resultData!.isNotEmpty)) ...<Widget>[
            const SizedBox(height: 12),
            _DetailSection(
              title: 'Result',
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: <Widget>[
                  if ((assignment.result ?? '').isNotEmpty)
                    Text(
                      assignment.result!,
                      style: TextStyle(
                        fontSize: tokens.typeBodySize,
                        color: tokens.inkPrimary,
                      ),
                    ),
                  if (assignment.resultData != null &&
                      assignment.resultData!.isNotEmpty) ...<Widget>[
                    const SizedBox(height: 6),
                    Text(
                      const JsonEncoder.withIndent('  ')
                          .convert(assignment.resultData),
                      style: TextStyle(
                        fontFamily: monoFamily,
                        fontSize: tokens.typeCaptionSize,
                        color: tokens.inkSecondary,
                      ),
                    ),
                  ],
                ],
              ),
            ),
          ],
          const SizedBox(height: 12),
          _DetailSection(
            title: 'Authorization & Audit Trail',
            child: Column(
              key: const Key('assignment-detail-audit'),
              crossAxisAlignment: CrossAxisAlignment.start,
              children: <Widget>[
                Text(
                  'Root: ${assignment.rootId} · Parent: ${assignment.parentId ?? 'none'} · Run: ${assignment.rootRunId ?? '—'}',
                  style: TextStyle(
                    fontFamily: monoFamily,
                    fontSize: tokens.typeCaptionSize,
                    color: tokens.inkSecondary,
                  ),
                ),
                const SizedBox(height: 4),
                Text(
                  'Delegated by: ${assignment.delegatedByUserId ?? assignment.requester.delegatedByUser ?? '—'} · '
                  'Policy mode: ${assignment.policyMode?.value ?? 'default'} · '
                  'Device: ${assignment.routedDeviceId ?? '—'} · Command: ${assignment.routedCommandId ?? '—'}',
                  style: TextStyle(
                    fontSize: tokens.typeCaptionSize,
                    color: tokens.inkSecondary,
                  ),
                ),
              ],
            ),
          ),
        ],
      ),
    );
  }
}

class _DetailSection extends StatelessWidget {
  const _DetailSection({
    required this.title,
    required this.child,
  });

  final String title;
  final Widget child;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    return DecoratedBox(
      decoration: BoxDecoration(
        color: tokens.surfaceCard,
        borderRadius: BorderRadius.circular(tokens.radiusLg),
        border: Border.all(color: tokens.fillBorder),
      ),
      child: Padding(
        padding: const EdgeInsets.all(14),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: <Widget>[
            Text(
              title,
              style: TextStyle(
                fontSize: tokens.typeCaptionSize,
                fontWeight: hugoFontWeight(tokens.typeTitleWeight),
                color: tokens.inkSecondary,
              ),
            ),
            const SizedBox(height: 8),
            child,
          ],
        ),
      ),
    );
  }
}
