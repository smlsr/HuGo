import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import '../../app/shell.dart';
import 'controller.dart';

/// `S18 Memory` (`/bots/:botId/memory`) — read, edit, inspect the learning
/// changelog, and undo what a bot remembers across `agent_knowledge`,
/// `task_knowledge`, and `global_knowledge` layers (`CR-003`, `D-043`).
class MemoryScreen extends ConsumerStatefulWidget {
  const MemoryScreen({
    super.key,
    required this.botId,
    this.animateSkeleton = true,
  });

  final String botId;
  final bool animateSkeleton;

  @override
  ConsumerState<MemoryScreen> createState() => _MemoryScreenState();
}

class _MemoryScreenState extends ConsumerState<MemoryScreen> {
  final TextEditingController _editorController = TextEditingController();
  int _syncedEpoch = -1;

  @override
  void dispose() {
    _editorController.dispose();
    super.dispose();
  }

  void _syncEditorIfNeeded(MemoryState state) {
    if (_syncedEpoch != state.editorRevisionEpoch) {
      _syncedEpoch = state.editorRevisionEpoch;
      if (_editorController.text != state.draftContent) {
        _editorController.value = TextEditingValue(
          text: state.draftContent,
          selection: TextSelection.collapsed(offset: state.draftContent.length),
        );
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    final state = ref.watch(memoryControllerProvider(widget.botId));
    final controller =
        ref.read(memoryControllerProvider(widget.botId).notifier);
    _syncEditorIfNeeded(state);

    final permissions = ref.watch(shellPermissionsProvider).maybeWhen(
          data: (ShellPermissions p) => p,
          orElse: ShellPermissions.empty,
        );

    final canWriteMemory = permissions.can('memory', 'write');
    final canWriteKnowledge = permissions.can('knowledge', 'write');
    final canAdminKnowledge = permissions.can('knowledge', 'admin');
    final canToggleMemory = permissions.can('bot', 'write');

    // Enforce D-043: members (knowledge:write without knowledge:admin) cannot
    // edit global_knowledge directly.
    final bool canEditActiveLayer;
    if (state.isGlobalLayer) {
      canEditActiveLayer = canAdminKnowledge;
    } else if (state.isEditingKnowledgeEntry) {
      canEditActiveLayer = canWriteKnowledge;
    } else {
      canEditActiveLayer = canWriteMemory;
    }

    final isOffline = state.status == HugoScreenStatus.offline;
    final tokens = context.hugoTokens;

    return SizedBox.expand(
      key: const ValueKey<String>('bot-memory-page'),
      child: HugoScreenStateView(
        status: state.status,
        title: 'No memory entries yet',
        emptyMessage:
            'This bot has not recorded any memory files or knowledge entries in ${state.activeLayer.value} yet.',
        errorMessage: state.errorMessage ?? 'Unable to load bot memory.',
        animateSkeleton: widget.animateSkeleton,
        onRetry: () => controller.load(force: true),
        emptyAction: Wrap(
          spacing: 8,
          runSpacing: 8,
          children: <Widget>[
            if (state.activeLayer != KnowledgeLayer.agentKnowledge)
              HugoButton(
                label: 'Back to Agent knowledge',
                variant: HugoButtonVariant.secondary,
                onPressed: () =>
                    controller.selectLayer(KnowledgeLayer.agentKnowledge),
              ),
            HugoButton(
              label: 'Refresh',
              variant: HugoButtonVariant.secondary,
              onPressed: () => controller.load(force: true),
            ),
          ],
        ),
        readyChild: LayoutBuilder(
          builder: (BuildContext context, BoxConstraints constraints) {
            final isWide = constraints.maxWidth >= kShellWideBreakpoint;
            return SingleChildScrollView(
              padding: const EdgeInsets.all(20),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: <Widget>[
                  _MemoryHeader(
                    state: state,
                    canToggleMemory: canToggleMemory,
                    isOffline: isOffline,
                    onRefresh: () => controller.load(force: true),
                    onToggleMemory: controller.toggleMemoryEnabled,
                    onToggleJournal: controller.toggleJournal,
                  ),
                  const SizedBox(height: 14),
                  HugoTabs(
                    key: const ValueKey<String>('memory-layer-tab'),
                    selectedIndex: _layerIndex(state.activeLayer),
                    onSelected: (int index) =>
                        controller.selectLayer(_layerForIndex(index)),
                    items: const <HugoTabItem>[
                      HugoTabItem(
                        id: 'agent_knowledge',
                        label: 'Agent knowledge',
                        itemKey: ValueKey<String>(
                          'memory-layer-agent_knowledge',
                        ),
                      ),
                      HugoTabItem(
                        id: 'task_knowledge',
                        label: 'Task knowledge',
                        itemKey: ValueKey<String>(
                          'memory-layer-task_knowledge',
                        ),
                      ),
                      HugoTabItem(
                        id: 'global_knowledge',
                        label: 'Global knowledge',
                        itemKey: ValueKey<String>(
                          'memory-layer-global_knowledge',
                        ),
                      ),
                    ],
                  ),
                  if (state.isGlobalLayer && !canAdminKnowledge) ...<Widget>[
                    const SizedBox(height: 12),
                    Container(
                      key: const ValueKey<String>('memory-global-readonly-banner'),
                      padding: const EdgeInsets.all(12),
                      decoration: BoxDecoration(
                        color: tokens.statusWarnSurface,
                        borderRadius: BorderRadius.circular(tokens.radiusMd),
                        border: Border.all(color: tokens.statusWarn),
                      ),
                      child: Row(
                        children: <Widget>[
                          HugoStatusPill(
                            kind: HugoStatusKind.warn,
                            label: 'Read only',
                          ),
                          const SizedBox(width: 10),
                          Expanded(
                            child: Text(
                              'Direct edits to Global knowledge require knowledge:admin permission. Submit a proposal for org admin approval.',
                              style: TextStyle(
                                fontSize: tokens.typeBodySize,
                                color: tokens.inkPrimary,
                              ),
                            ),
                          ),
                        ],
                      ),
                    ),
                  ],
                  if (state.hasConflict) ...<Widget>[
                    const SizedBox(height: 12),
                    Container(
                      key: const ValueKey<String>('memory-conflict-banner'),
                      padding: const EdgeInsets.all(12),
                      decoration: BoxDecoration(
                        color: tokens.statusErrorSurface,
                        borderRadius: BorderRadius.circular(tokens.radiusMd),
                        border: Border.all(color: tokens.statusError),
                      ),
                      child: Wrap(
                        alignment: WrapAlignment.spaceBetween,
                        crossAxisAlignment: WrapCrossAlignment.center,
                        spacing: 10,
                        runSpacing: 8,
                        children: <Widget>[
                          Row(
                            mainAxisSize: MainAxisSize.min,
                            children: <Widget>[
                              HugoStatusPill(
                                kind: HugoStatusKind.error,
                                label: 'Conflict',
                              ),
                              const SizedBox(width: 10),
                              ConstrainedBox(
                                constraints:
                                    const BoxConstraints(maxWidth: 460),
                                child: Text(
                                  state.conflictMessage ??
                                      'The bot wrote a newer revision while you were editing.',
                                  style: TextStyle(
                                    fontSize: tokens.typeBodySize,
                                    color: tokens.inkPrimary,
                                  ),
                                ),
                              ),
                            ],
                          ),
                          HugoButton(
                            key: const ValueKey<String>('memory-conflict-reload'),
                            label: 'Reload latest',
                            variant: HugoButtonVariant.secondary,
                            size: HugoButtonSize.sm,
                            onPressed: () => controller.load(force: true),
                          ),
                        ],
                      ),
                    ),
                  ],
                  if (state.bannerMessage != null &&
                      state.bannerMessage!.isNotEmpty) ...<Widget>[
                    const SizedBox(height: 12),
                    Container(
                      key: const ValueKey<String>('memory-feedback-banner'),
                      padding: const EdgeInsets.symmetric(
                        horizontal: 14,
                        vertical: 10,
                      ),
                      decoration: BoxDecoration(
                        color: tokens.statusInfoSurface,
                        borderRadius: BorderRadius.circular(tokens.radiusMd),
                        border: Border.all(color: tokens.statusInfo),
                      ),
                      child: Text(
                        state.bannerMessage!,
                        style: TextStyle(
                          fontSize: tokens.typeBodySize,
                          color: tokens.inkPrimary,
                        ),
                      ),
                    ),
                  ],
                  const SizedBox(height: 16),
                  if (isWide)
                    Row(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: <Widget>[
                        Expanded(
                          flex: 4,
                          child: _MemorySidebarList(
                            state: state,
                            onSelectFile: controller.selectFile,
                            onSelectEntry: controller.selectKnowledgeEntry,
                          ),
                        ),
                        const SizedBox(width: 16),
                        Expanded(
                          flex: 7,
                          child: _MemoryEditorCard(
                            state: state,
                            editorController: _editorController,
                            canEdit: canEditActiveLayer,
                            isOffline: isOffline,
                            onChanged: controller.updateDraft,
                            onSave: () => controller.saveDraft(
                              hasGlobalAdmin: canAdminKnowledge,
                            ),
                            onUndo: () => controller.undoLatest(
                              hasGlobalAdmin: canAdminKnowledge,
                            ),
                          ),
                        ),
                      ],
                    )
                  else
                    Column(
                      crossAxisAlignment: CrossAxisAlignment.stretch,
                      children: <Widget>[
                        _MemorySidebarList(
                          state: state,
                          onSelectFile: controller.selectFile,
                          onSelectEntry: controller.selectKnowledgeEntry,
                        ),
                        const SizedBox(height: 16),
                        _MemoryEditorCard(
                          state: state,
                          editorController: _editorController,
                          canEdit: canEditActiveLayer,
                          isOffline: isOffline,
                          onChanged: controller.updateDraft,
                          onSave: () => controller.saveDraft(
                            hasGlobalAdmin: canAdminKnowledge,
                          ),
                          onUndo: () => controller.undoLatest(
                            hasGlobalAdmin: canAdminKnowledge,
                          ),
                        ),
                      ],
                    ),
                  if (state.journalOpen) ...<Widget>[
                    const SizedBox(height: 16),
                    _LearningChangelogPanel(
                      state: state,
                      canUndo: canEditActiveLayer && !isOffline,
                      isUndoing: state.isUndoing,
                      onUndoRevision: (String id) => controller.undoLatest(
                        journalId: id,
                        hasGlobalAdmin: canAdminKnowledge,
                      ),
                    ),
                  ],
                ],
              ),
            );
          },
        ),
      ),
    );
  }
}

class _MemoryHeader extends StatelessWidget {
  const _MemoryHeader({
    required this.state,
    required this.canToggleMemory,
    required this.isOffline,
    required this.onRefresh,
    required this.onToggleMemory,
    required this.onToggleJournal,
  });

  final MemoryState state;
  final bool canToggleMemory;
  final bool isOffline;
  final VoidCallback onRefresh;
  final ValueChanged<bool> onToggleMemory;
  final VoidCallback onToggleJournal;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    return Wrap(
      alignment: WrapAlignment.spaceBetween,
      crossAxisAlignment: WrapCrossAlignment.center,
      spacing: 12,
      runSpacing: 10,
      children: <Widget>[
        Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: <Widget>[
            Row(
              mainAxisSize: MainAxisSize.min,
              children: <Widget>[
                Text(
                  'Memory · ${state.botName ?? state.botId}',
                  style: Theme.of(context).textTheme.headlineSmall,
                ),
                const SizedBox(width: 10),
                HugoStatusPill(
                  kind:
                      state.memoryOn ? HugoStatusKind.ok : HugoStatusKind.idle,
                  label: state.memoryOn ? 'Memory On' : 'Memory Off',
                ),
              ],
            ),
            const SizedBox(height: 4),
            Text(
              'Inspect, edit, review learning diffs, and undo bot memory across knowledge layers.',
              style: TextStyle(
                fontSize: tokens.typeBodySize,
                color: tokens.inkSecondary,
              ),
            ),
          ],
        ),
        Wrap(
          spacing: 10,
          runSpacing: 8,
          crossAxisAlignment: WrapCrossAlignment.center,
          children: <Widget>[
            if (canToggleMemory)
              Row(
                mainAxisSize: MainAxisSize.min,
                children: <Widget>[
                  Text(
                    'Memory',
                    style: TextStyle(
                      fontSize: tokens.typeBodySize,
                      color: tokens.inkPrimary,
                    ),
                  ),
                  const SizedBox(width: 6),
                  Switch(
                    key: const ValueKey<String>('memory-toggle'),
                    value: state.memoryOn,
                    onChanged: state.isToggling || isOffline
                        ? null
                        : onToggleMemory,
                  ),
                ],
              ),
            HugoButton(
              label: 'Refresh',
              leadingIcon: Icons.refresh,
              variant: HugoButtonVariant.secondary,
              size: HugoButtonSize.sm,
              onPressed: onRefresh,
            ),
            HugoButton(
              key: const ValueKey<String>('memory-journal-open'),
              label: state.journalOpen
                  ? 'Hide changelog'
                  : 'Learning changelog',
              leadingIcon: Icons.history,
              variant: HugoButtonVariant.secondary,
              size: HugoButtonSize.sm,
              onPressed: state.isSelectedFileShared ? null : onToggleJournal,
            ),
          ],
        ),
      ],
    );
  }
}

class _MemorySidebarList extends StatelessWidget {
  const _MemorySidebarList({
    required this.state,
    required this.onSelectFile,
    required this.onSelectEntry,
  });

  final MemoryState state;
  final ValueChanged<String> onSelectFile;
  final ValueChanged<String> onSelectEntry;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    if (state.isAgentLayer) {
      return Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: <Widget>[
          for (var i = 0; i < state.files.length; i++) ...<Widget>[
            if (i > 0) const SizedBox(height: 8),
            HugoListRow(
              key: ValueKey<String>('memory-file-${state.files[i].path}'),
              title: state.files[i].path,
              subtitle: 'rev ${state.files[i].rev}',
              selected: !state.isEditingKnowledgeEntry &&
                  state.files[i].path == state.selectedFile?.path,
              trailing: HugoStatusPill(
                kind: state.files[i].path.startsWith('shared/')
                    ? HugoStatusKind.info
                    : HugoStatusKind.ok,
                label: state.files[i].path.startsWith('shared/')
                    ? 'Shared'
                    : 'Agent',
              ),
              onTap: () => onSelectFile(state.files[i].path),
            ),
          ],
          if (state.knowledgeEntries.isNotEmpty) ...<Widget>[
            if (state.files.isNotEmpty) const SizedBox(height: 14),
            Text(
              'Structured agent knowledge',
              style: TextStyle(
                fontSize: tokens.typeCaptionSize,
                color: tokens.inkSecondary,
              ),
            ),
            const SizedBox(height: 8),
            for (var i = 0; i < state.knowledgeEntries.length; i++) ...<Widget>[
              if (i > 0) const SizedBox(height: 8),
              HugoListRow(
                key: ValueKey<String>(
                  'knowledge-entry-${state.knowledgeEntries[i].id}',
                ),
                title: state.knowledgeEntries[i].title,
                subtitle:
                    '${state.knowledgeEntries[i].key} · rev ${state.knowledgeEntries[i].rev}',
                selected: state.isEditingKnowledgeEntry &&
                    state.knowledgeEntries[i].id ==
                        state.selectedKnowledgeEntry?.id,
                trailing:
                    _knowledgeStatusPill(state.knowledgeEntries[i].status),
                onTap: () => onSelectEntry(state.knowledgeEntries[i].id),
              ),
            ],
          ],
        ],
      );
    }

    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: <Widget>[
        for (var i = 0; i < state.knowledgeEntries.length; i++) ...<Widget>[
          if (i > 0) const SizedBox(height: 8),
          HugoListRow(
            key: ValueKey<String>(
              'knowledge-entry-${state.knowledgeEntries[i].id}',
            ),
            title: state.knowledgeEntries[i].title,
            subtitle:
                '${state.knowledgeEntries[i].key} · rev ${state.knowledgeEntries[i].rev}',
            selected: state.knowledgeEntries[i].id ==
                state.selectedKnowledgeEntry?.id,
            trailing: _knowledgeStatusPill(state.knowledgeEntries[i].status),
            onTap: () => onSelectEntry(state.knowledgeEntries[i].id),
          ),
        ],
      ],
    );
  }
}

class _MemoryEditorCard extends StatelessWidget {
  const _MemoryEditorCard({
    required this.state,
    required this.editorController,
    required this.canEdit,
    required this.isOffline,
    required this.onChanged,
    required this.onSave,
    required this.onUndo,
  });

  final MemoryState state;
  final TextEditingController editorController;
  final bool canEdit;
  final bool isOffline;
  final ValueChanged<String> onChanged;
  final VoidCallback onSave;
  final VoidCallback onUndo;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final title = state.isEditingKnowledgeEntry
        ? (state.selectedKnowledgeEntry?.title ?? state.activeLayer.value)
        : (state.selectedFile?.path ?? 'MEMORY.md');

    return Container(
      padding: const EdgeInsets.all(16),
      decoration: BoxDecoration(
        color: tokens.surfaceCard,
        borderRadius: BorderRadius.circular(tokens.radiusLg),
        border: Border.all(color: tokens.fillBorder),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: <Widget>[
          Wrap(
            alignment: WrapAlignment.spaceBetween,
            crossAxisAlignment: WrapCrossAlignment.center,
            spacing: 8,
            runSpacing: 8,
            children: <Widget>[
              Row(
                mainAxisSize: MainAxisSize.min,
                children: <Widget>[
                  Text(
                    title,
                    style: Theme.of(context).textTheme.titleMedium,
                  ),
                  const SizedBox(width: 8),
                  HugoStatusPill(
                    kind: HugoStatusKind.info,
                    label: 'rev ${state.currentRev}',
                  ),
                ],
              ),
              if (canEdit)
                Wrap(
                  spacing: 8,
                  runSpacing: 8,
                  children: <Widget>[
                    HugoButton(
                      key: const ValueKey<String>('memory-undo'),
                      label: 'Undo',
                      leadingIcon: Icons.undo,
                      variant: HugoButtonVariant.secondary,
                      size: HugoButtonSize.sm,
                      loading: state.isUndoing,
                      onPressed: state.isUndoing ||
                              state.isSaving ||
                              isOffline ||
                              !state.canUndoCurrent
                          ? null
                          : onUndo,
                    ),
                    HugoButton(
                      key: const ValueKey<String>('memory-save'),
                      label: 'Save',
                      leadingIcon: Icons.save_outlined,
                      size: HugoButtonSize.sm,
                      loading: state.isSaving,
                      onPressed:
                          state.isSaving || state.isUndoing || isOffline
                              ? null
                              : onSave,
                    ),
                  ],
                ),
            ],
          ),
          const SizedBox(height: 12),
          HugoTextField(
            key: const ValueKey<String>('memory-editor'),
            controller: editorController,
            label: 'Markdown content (${state.activeLayer.value})',
            maxLines: 10,
            enabled: canEdit && !state.isSaving && !isOffline,
            onChanged: onChanged,
          ),
        ],
      ),
    );
  }
}

class _LearningChangelogPanel extends StatelessWidget {
  const _LearningChangelogPanel({
    required this.state,
    required this.canUndo,
    required this.isUndoing,
    required this.onUndoRevision,
  });

  final MemoryState state;
  final bool canUndo;
  final bool isUndoing;
  final ValueChanged<String> onUndoRevision;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    return Container(
      key: const ValueKey<String>('memory-journal-panel'),
      padding: const EdgeInsets.all(16),
      decoration: BoxDecoration(
        color: tokens.surfaceElevated,
        borderRadius: BorderRadius.circular(tokens.radiusLg),
        border: Border.all(color: tokens.fillBorderStrong),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: <Widget>[
          Row(
            children: <Widget>[
              Text(
                'Learning changelog',
                style: Theme.of(context).textTheme.titleMedium,
              ),
              const SizedBox(width: 8),
              HugoStatusPill(
                kind: HugoStatusKind.info,
                label: state.activeLayer.value,
              ),
            ],
          ),
          const SizedBox(height: 10),
          if (!state.isEditingKnowledgeEntry) ...<Widget>[
            if (state.memoryJournal.isEmpty)
              Text(
                'No learning revisions recorded for this bot yet.',
                style: TextStyle(
                  fontSize: tokens.typeBodySize,
                  color: tokens.inkSecondary,
                ),
              )
            else
              for (final entry in state.memoryJournal)
                _RevisionDiffCard(
                  revisionId: entry.id,
                  title: '${entry.path} · ${entry.actor}',
                  runId: entry.runId,
                  before: entry.before,
                  after: entry.after,
                  canUndo: canUndo &&
                      !entry.actor.startsWith('undo:') &&
                      !state.undoneJournalIds.contains(entry.id),
                  isUndoing: isUndoing,
                  onUndo: () => onUndoRevision(entry.id),
                ),
          ] else ...<Widget>[
            if (state.knowledgeRevisions.isEmpty)
              Text(
                'No revisions recorded for this knowledge entry yet.',
                style: TextStyle(
                  fontSize: tokens.typeBodySize,
                  color: tokens.inkSecondary,
                ),
              )
            else
              for (final rev in state.knowledgeRevisions)
                _RevisionDiffCard(
                  revisionId: rev.id,
                  title: 'rev ${rev.rev} · ${rev.summary} · ${rev.actor}',
                  runId: rev.runId,
                  before: rev.before,
                  after: rev.after,
                  canUndo: canUndo,
                  isUndoing: isUndoing,
                  onUndo: () => onUndoRevision(rev.id),
                ),
          ],
        ],
      ),
    );
  }
}

class _RevisionDiffCard extends StatelessWidget {
  const _RevisionDiffCard({
    required this.revisionId,
    required this.title,
    required this.runId,
    required this.before,
    required this.after,
    required this.canUndo,
    required this.isUndoing,
    required this.onUndo,
  });

  final String revisionId;
  final String title;
  final String? runId;
  final String? before;
  final String? after;
  final bool canUndo;
  final bool isUndoing;
  final VoidCallback onUndo;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    return Container(
      margin: const EdgeInsets.only(top: 10),
      padding: const EdgeInsets.all(12),
      decoration: BoxDecoration(
        color: tokens.surfaceCard,
        borderRadius: BorderRadius.circular(tokens.radiusMd),
        border: Border.all(color: tokens.fillBorder),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: <Widget>[
          Wrap(
            alignment: WrapAlignment.spaceBetween,
            crossAxisAlignment: WrapCrossAlignment.center,
            spacing: 8,
            runSpacing: 6,
            children: <Widget>[
              Text(
                title,
                style: TextStyle(
                  fontSize: tokens.typeBodySize,
                  fontWeight: hugoFontWeight(tokens.typeTitleWeight),
                  color: tokens.inkPrimary,
                ),
              ),
              if (runId != null && runId!.isNotEmpty)
                HugoChip(label: 'Run: $runId'),
              if (canUndo)
                HugoButton(
                  key: ValueKey<String>('memory-journal-undo-$revisionId'),
                  label: 'Undo this change',
                  variant: HugoButtonVariant.secondary,
                  size: HugoButtonSize.sm,
                  onPressed: isUndoing ? null : onUndo,
                ),
            ],
          ),
          if (before != null) ...<Widget>[
            const SizedBox(height: 8),
            Text(
              '- Before: ${before!.trim()}',
              style: TextStyle(
                fontSize: tokens.typeCaptionSize,
                color: tokens.statusError,
              ),
            ),
          ],
          if (after != null) ...<Widget>[
            const SizedBox(height: 4),
            Text(
              '+ After: ${after!.trim()}',
              style: TextStyle(
                fontSize: tokens.typeCaptionSize,
                color: tokens.statusOk,
              ),
            ),
          ],
        ],
      ),
    );
  }
}

int _layerIndex(KnowledgeLayer layer) {
  switch (layer) {
    case KnowledgeLayer.agentKnowledge:
      return 0;
    case KnowledgeLayer.taskKnowledge:
      return 1;
    case KnowledgeLayer.globalKnowledge:
      return 2;
  }
}

KnowledgeLayer _layerForIndex(int index) {
  switch (index) {
    case 1:
      return KnowledgeLayer.taskKnowledge;
    case 2:
      return KnowledgeLayer.globalKnowledge;
    case 0:
    default:
      return KnowledgeLayer.agentKnowledge;
  }
}

HugoStatusPill _knowledgeStatusPill(KnowledgeStatus status) {
  switch (status) {
    case KnowledgeStatus.active:
      return HugoStatusPill(kind: HugoStatusKind.ok, label: 'Active');
    case KnowledgeStatus.proposed:
      return HugoStatusPill(kind: HugoStatusKind.warn, label: 'Proposed');
    case KnowledgeStatus.rejected:
      return HugoStatusPill(kind: HugoStatusKind.error, label: 'Rejected');
    case KnowledgeStatus.archived:
      return HugoStatusPill(kind: HugoStatusKind.idle, label: 'Archived');
  }
}
