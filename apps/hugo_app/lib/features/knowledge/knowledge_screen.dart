import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import 'controller.dart';

/// `S33 Knowledge Hub & Learning Proposals` (`/knowledge`, `/portal/knowledge`).
///
/// Supports browsing and filtering across `agent_knowledge`, `task_knowledge`,
/// and `global_knowledge`, editing revisions with optimistic `baseRev` conflict
/// feedback, reviewing proposals (`knowledge:admin`), promoting validated
/// learnings, and rolling back prior revisions (`D-043`).
class KnowledgeScreen extends ConsumerStatefulWidget {
  const KnowledgeScreen({
    super.key,
    this.governanceMode = false,
  });

  final bool governanceMode;

  @override
  ConsumerState<KnowledgeScreen> createState() => _KnowledgeScreenState();
}

class _KnowledgeScreenState extends ConsumerState<KnowledgeScreen> {
  final TextEditingController _titleController = TextEditingController();
  final TextEditingController _contentController = TextEditingController();
  final TextEditingController _rejectReasonController = TextEditingController();
  String? _syncedEntryId;
  int? _syncedRev;

  @override
  void dispose() {
    _titleController.dispose();
    _contentController.dispose();
    _rejectReasonController.dispose();
    super.dispose();
  }

  void _syncEditor(KnowledgeEntry? entry) {
    if (entry == null) return;
    if (_syncedEntryId == entry.id && _syncedRev == entry.rev) return;
    _syncedEntryId = entry.id;
    _syncedRev = entry.rev;
    _titleController.text = entry.title;
    _contentController.text = entry.content;
  }

  @override
  Widget build(BuildContext context) {
    final state = ref.watch(knowledgeControllerProvider);
    final controller = ref.read(knowledgeControllerProvider.notifier);
    final perms = ref.watch(shellPermissionsProvider).maybeWhen(
          data: (ShellPermissions p) => p,
          orElse: ShellPermissions.empty,
        );
    final canWrite = perms.can('knowledge', 'write');
    final canAdmin = perms.can('knowledge', 'admin');
    final selected = state.selectedEntry;
    _syncEditor(selected);

    final tokens = context.hugoTokens;

    return HugoScreenStateView(
      status: state.status,
      title: widget.governanceMode
          ? 'Knowledge Governance'
          : 'Knowledge Hub & Learning Proposals',
      emptyMessage:
          'No knowledge entries or learning proposals recorded for this account yet.',
      errorMessage: state.errorMessage ?? 'Unable to load knowledge entries.',
      offlineMessage:
          'Offline — showing cached knowledge entries. Edits require reconnection.',
      onRetry: controller.load,
      animateSkeleton: false,
      readyChild: SingleChildScrollView(
        key: const ValueKey<String>('knowledge-page'),
        padding: const EdgeInsets.all(20),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: <Widget>[
            Row(
              children: <Widget>[
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: <Widget>[
                      Text(
                        widget.governanceMode
                            ? 'Knowledge Governance'
                            : 'Knowledge Hub & Learning Proposals',
                        style: Theme.of(context).textTheme.headlineSmall,
                      ),
                      const SizedBox(height: 4),
                      Text(
                        'Browse 3-layer memory, review self-learning proposals, promote validated entries, and roll back revisions.',
                        style: TextStyle(
                          fontSize: tokens.typeBodySize,
                          color: tokens.inkSecondary,
                        ),
                      ),
                    ],
                  ),
                ),
                HugoStatusPill(
                  kind: HugoStatusKind.info,
                  label: '${state.entries.length} entries',
                ),
              ],
            ),
            const SizedBox(height: 16),
            _LayerFilterBar(
              selected: state.layerFilter,
              onSelect: controller.setLayerFilter,
            ),
            if (state.statusMessage != null) ...<Widget>[
              const SizedBox(height: 12),
              _BannerBox(
                key: const ValueKey<String>('knowledge-status-banner'),
                kind: HugoStatusKind.ok,
                badgeLabel: 'Updated',
                message: state.statusMessage!,
              ),
            ],
            if (state.conflictMessage != null) ...<Widget>[
              const SizedBox(height: 12),
              _BannerBox(
                key: const ValueKey<String>('knowledge-conflict-banner'),
                kind: HugoStatusKind.warn,
                badgeLabel: 'Conflict 409',
                message: state.conflictMessage!,
              ),
            ],
            if (state.errorMessage != null) ...<Widget>[
              const SizedBox(height: 12),
              _BannerBox(
                key: const ValueKey<String>('knowledge-error-banner'),
                kind: HugoStatusKind.error,
                badgeLabel: 'Error',
                message: state.errorMessage!,
              ),
            ],
            const SizedBox(height: 16),
            if (state.filteredEntries.isEmpty)
              Padding(
                padding: const EdgeInsets.symmetric(vertical: 16),
                child: Text(
                  'No entries match layer "${state.layerFilter.label}".',
                  style: TextStyle(
                    fontSize: tokens.typeBodySize,
                    color: tokens.inkSecondary,
                  ),
                ),
              )
            else ...<Widget>[
              Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: <Widget>[
                  for (final entry in state.filteredEntries) ...<Widget>[
                    HugoListRow(
                      key: ValueKey<String>('knowledge-entry-${entry.id}'),
                      title: '${entry.title} (${entry.key})',
                      subtitle:
                          '${_layerLabel(entry.layer)} · rev ${entry.rev} · updated by ${entry.updatedBy}',
                      selected: selected?.id == entry.id,
                      trailing: HugoStatusPill(
                        kind: _statusKind(entry.status),
                        label: _statusLabel(entry.status),
                      ),
                      onTap: () => controller.selectEntry(entry.id),
                    ),
                    const SizedBox(height: 8),
                  ],
                ],
              ),
              if (selected != null) ...<Widget>[
                const SizedBox(height: 16),
                _EntryDetailCard(
                  entry: selected,
                  revisions: state.revisions,
                  titleController: _titleController,
                  contentController: _contentController,
                  rejectReasonController: _rejectReasonController,
                  canWrite: canWrite,
                  canAdmin: canAdmin,
                  isMutating: state.isMutating,
                  onSave: () => controller.saveEntry(
                    entry: selected,
                    title: _titleController.text,
                    content: _contentController.text,
                  ),
                  onApprove: () => controller.approveProposal(selected),
                  onReject: () => controller.rejectProposal(
                    selected,
                    reason: _rejectReasonController.text,
                  ),
                  onPromote: () => controller.promoteEntry(selected),
                  onUndo: (KnowledgeRevision? rev) => controller.undoRevision(
                    selected,
                    targetRev: rev?.rev,
                    revisionId: rev?.id,
                  ),
                ),
              ],
            ],
          ],
        ),
      ),
    );
  }

  static String _layerLabel(KnowledgeLayer layer) => switch (layer) {
        KnowledgeLayer.agentKnowledge => 'agent_knowledge',
        KnowledgeLayer.taskKnowledge => 'task_knowledge',
        KnowledgeLayer.globalKnowledge => 'global_knowledge',
      };

  static HugoStatusKind _statusKind(KnowledgeStatus status) => switch (status) {
        KnowledgeStatus.active => HugoStatusKind.ok,
        KnowledgeStatus.proposed => HugoStatusKind.warn,
        KnowledgeStatus.rejected => HugoStatusKind.error,
        KnowledgeStatus.archived => HugoStatusKind.idle,
      };

  static String _statusLabel(KnowledgeStatus status) => switch (status) {
        KnowledgeStatus.active => 'Active',
        KnowledgeStatus.proposed => 'Proposed',
        KnowledgeStatus.rejected => 'Rejected',
        KnowledgeStatus.archived => 'Archived',
      };
}

class _LayerFilterBar extends StatelessWidget {
  const _LayerFilterBar({
    required this.selected,
    required this.onSelect,
  });

  final KnowledgeLayerFilter selected;
  final ValueChanged<KnowledgeLayerFilter> onSelect;

  void _cycleFilter() {
    const order = KnowledgeLayerFilter.values;
    final nextIdx = (order.indexOf(selected) + 1) % order.length;
    onSelect(order[nextIdx]);
  }

  @override
  Widget build(BuildContext context) {
    return Wrap(
      spacing: 8,
      runSpacing: 8,
      crossAxisAlignment: WrapCrossAlignment.center,
      children: <Widget>[
        HugoChip(
          key: const ValueKey<String>('knowledge-layer-filter'),
          label: 'Layer: ${selected.label}',
          selected: selected != KnowledgeLayerFilter.all,
          icon: Icons.layers_outlined,
          onTap: _cycleFilter,
        ),
        for (final filter in KnowledgeLayerFilter.values)
          HugoChip(
            key: ValueKey<String>('knowledge-layer-${filter.name}'),
            label: filter.label,
            selected: selected == filter,
            onTap: () => onSelect(filter),
          ),
      ],
    );
  }
}

class _EntryDetailCard extends StatelessWidget {
  const _EntryDetailCard({
    required this.entry,
    required this.revisions,
    required this.titleController,
    required this.contentController,
    required this.rejectReasonController,
    required this.canWrite,
    required this.canAdmin,
    required this.isMutating,
    required this.onSave,
    required this.onApprove,
    required this.onReject,
    required this.onPromote,
    required this.onUndo,
  });

  final KnowledgeEntry entry;
  final List<KnowledgeRevision> revisions;
  final TextEditingController titleController;
  final TextEditingController contentController;
  final TextEditingController rejectReasonController;
  final bool canWrite;
  final bool canAdmin;
  final bool isMutating;
  final VoidCallback onSave;
  final VoidCallback onApprove;
  final VoidCallback onReject;
  final VoidCallback onPromote;
  final ValueChanged<KnowledgeRevision?> onUndo;

  KnowledgeRevision? _findPriorRevision() {
    KnowledgeRevision? best;
    for (final rev in revisions) {
      if (rev.rev < entry.rev && (best == null || rev.rev > best.rev)) {
        best = rev;
      }
    }
    return best;
  }

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final isProposed = entry.status == KnowledgeStatus.proposed;
    final isArchived = entry.status == KnowledgeStatus.archived;
    final canEditEntry = entry.layer == KnowledgeLayer.globalKnowledge
        ? canAdmin
        : (canWrite || canAdmin);
    final canPromoteEntry =
        canAdmin && entry.layer != KnowledgeLayer.globalKnowledge;
    final priorRevision = _findPriorRevision();
    final undoLabel = priorRevision != null
        ? 'Undo to rev ${priorRevision.rev}'
        : (entry.rev > 1 ? 'Undo to rev ${entry.rev - 1}' : 'Archive rev 1');

    return DecoratedBox(
      decoration: BoxDecoration(
        color: tokens.surfaceCard,
        borderRadius: BorderRadius.circular(tokens.radiusLg),
        border: Border.all(color: tokens.fillBorder),
      ),
      child: Padding(
        padding: const EdgeInsets.all(16),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: <Widget>[
            Row(
              children: <Widget>[
                Expanded(
                  child: Text(
                    'Entry Editor · ${entry.key} (rev ${entry.rev})',
                    style: Theme.of(context).textTheme.titleMedium,
                  ),
                ),
                HugoStatusPill(
                  kind: _KnowledgeScreenState._statusKind(entry.status),
                  label: _KnowledgeScreenState._statusLabel(entry.status),
                ),
              ],
            ),
            const SizedBox(height: 12),
            HugoTextField(
              key: const ValueKey<String>('knowledge-title-input'),
              controller: titleController,
              label: 'Title',
              enabled: canEditEntry && !isMutating,
            ),
            const SizedBox(height: 10),
            HugoTextField(
              key: const ValueKey<String>('knowledge-content-input'),
              controller: contentController,
              label: 'Content',
              maxLines: 5,
              enabled: canEditEntry && !isMutating,
            ),
            if (isProposed && canAdmin) ...<Widget>[
              const SizedBox(height: 10),
              HugoTextField(
                key: const ValueKey<String>('knowledge-reject-reason-input'),
                controller: rejectReasonController,
                label: 'Rejection reason (optional)',
                hintText:
                    'Explain why this learning proposal should not activate',
                enabled: !isMutating,
              ),
            ],
            const SizedBox(height: 14),
            Wrap(
              spacing: 8,
              runSpacing: 8,
              children: <Widget>[
                if (canEditEntry)
                  HugoButton(
                    key: const ValueKey<String>('knowledge-save'),
                    label: 'Save revision',
                    loading: isMutating,
                    onPressed: isMutating ? null : onSave,
                  ),
                if (canAdmin && isProposed) ...<Widget>[
                  HugoButton(
                    key: const ValueKey<String>('knowledge-proposal-approve'),
                    label: 'Approve proposal',
                    variant: HugoButtonVariant.primary,
                    onPressed: isMutating ? null : onApprove,
                  ),
                  HugoButton(
                    key: const ValueKey<String>('knowledge-proposal-reject'),
                    label: 'Reject proposal',
                    variant: HugoButtonVariant.danger,
                    onPressed: isMutating ? null : onReject,
                  ),
                ],
                if (canPromoteEntry)
                  HugoButton(
                    key: const ValueKey<String>('knowledge-promote'),
                    label: 'Promote to global',
                    variant: HugoButtonVariant.secondary,
                    onPressed: isMutating ? null : onPromote,
                  ),
                if (canEditEntry)
                  HugoButton(
                    key: const ValueKey<String>('knowledge-undo'),
                    label: undoLabel,
                    variant: HugoButtonVariant.ghost,
                    onPressed: (isMutating || isArchived)
                        ? null
                        : () => onUndo(priorRevision),
                  ),
              ],
            ),
            const SizedBox(height: 16),
            Text(
              'Revision History (${revisions.length})',
              style: Theme.of(context).textTheme.titleSmall,
            ),
            const SizedBox(height: 8),
            if (revisions.isEmpty)
              Text(
                'No prior revisions recorded.',
                style: TextStyle(
                  fontSize: tokens.typeCaptionSize,
                  color: tokens.inkSecondary,
                ),
              )
            else
              Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: <Widget>[
                  for (final rev in revisions) ...<Widget>[
                    HugoListRow(
                      key: ValueKey<String>('knowledge-revision-${rev.id}'),
                      title: 'rev ${rev.rev} · ${rev.summary}',
                      subtitle: 'Actor: ${rev.actor}',
                      trailing: HugoStatusPill(
                        kind: HugoStatusKind.info,
                        label: 'rev ${rev.rev}',
                      ),
                    ),
                    const SizedBox(height: 6),
                  ],
                ],
              ),
          ],
        ),
      ),
    );
  }
}

class _BannerBox extends StatelessWidget {
  const _BannerBox({
    super.key,
    required this.kind,
    required this.badgeLabel,
    required this.message,
  });

  final HugoStatusKind kind;
  final String badgeLabel;
  final String message;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    return DecoratedBox(
      decoration: BoxDecoration(
        color: tokens.surfaceElevated,
        borderRadius: BorderRadius.circular(tokens.radiusMd),
        border: Border.all(color: tokens.fillBorderStrong),
      ),
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 10),
        child: Row(
          children: <Widget>[
            HugoStatusPill(kind: kind, label: badgeLabel),
            const SizedBox(width: 10),
            Expanded(
              child: Text(
                message,
                style: TextStyle(
                  fontSize: tokens.typeBodySize,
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
