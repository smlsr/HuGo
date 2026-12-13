import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import 'controller.dart';

/// `S11` Routines screen (`/routines`, ticket `FL-ROUTINES`).
///
/// Supports list, create/edit, pause/resume, run-now, trigger rows, webhook
/// secret rotation (shown once), DAG workflow builder (`CR-009`), parallel
/// stage preview, per-step run status timeline, and consolidated Morning
/// Briefing view across all five UX states (`loading`, `empty`, `error`,
/// `ready`, `offline`).
class RoutinesScreen extends ConsumerStatefulWidget {
  const RoutinesScreen({super.key, this.animateSkeleton = false});

  final bool animateSkeleton;

  @override
  ConsumerState<RoutinesScreen> createState() => _RoutinesScreenState();
}

class _RoutinesScreenState extends ConsumerState<RoutinesScreen> {
  final TextEditingController _nameController = TextEditingController();
  final TextEditingController _instructionController = TextEditingController();
  final TextEditingController _briefingTemplateController =
      TextEditingController();
  final Map<String, TextEditingController> _triggerCronControllers =
      <String, TextEditingController>{};
  final List<TextEditingController> _retiredControllers =
      <TextEditingController>[];

  @override
  void initState() {
    super.initState();
    ref.listenManual<RoutinesState>(
      routinesControllerProvider,
      (_, RoutinesState next) => _syncFromState(next),
      fireImmediately: true,
    );
  }

  void _retire(TextEditingController controller) {
    _retiredControllers.add(controller);
  }

  void _disposeRetiredAfterFrame() {
    if (_retiredControllers.isEmpty) return;
    final batch = List<TextEditingController>.of(_retiredControllers);
    _retiredControllers.clear();
    WidgetsBinding.instance.addPostFrameCallback((_) {
      for (final ctrl in batch) {
        ctrl.dispose();
      }
    });
  }

  @override
  void dispose() {
    _nameController.dispose();
    _instructionController.dispose();
    _briefingTemplateController.dispose();
    for (final ctrl in _triggerCronControllers.values) {
      ctrl.dispose();
    }
    for (final ctrl in _retiredControllers) {
      ctrl.dispose();
    }
    _retiredControllers.clear();
    super.dispose();
  }

  String _triggerKeyFor(RoutineTrigger trigger, int index) {
    final id = trigger.id?.trim();
    if (id != null && id.isNotEmpty) return id;
    return 'row_$index';
  }

  void _syncFromState(RoutinesState state) {
    if (state.editorOpen) {
      _syncEditorControllers(state);
    }
  }

  void _syncEditorControllers(RoutinesState state) {
    if (_nameController.text != state.draftName) {
      _nameController.text = state.draftName;
    }
    if (_instructionController.text != state.draftInstruction) {
      _instructionController.text = state.draftInstruction;
    }
    if (_briefingTemplateController.text != state.draftBriefingTemplate) {
      _briefingTemplateController.text = state.draftBriefingTemplate;
    }
    final activeKeys = <String>{};
    for (var i = 0; i < state.draftTriggers.length; i++) {
      final trigger = state.draftTriggers[i];
      final key = _triggerKeyFor(trigger, i);
      activeKeys.add(key);
      final cron = trigger.spec?['cron']?.toString() ?? '';
      final existing = _triggerCronControllers[key];
      if (existing == null) {
        _triggerCronControllers[key] = TextEditingController(text: cron);
      } else if (existing.text != cron) {
        existing.text = cron;
      }
    }
    final staleKeys = _triggerCronControllers.keys
        .where((k) => !activeKeys.contains(k))
        .toList();
    for (final stale in staleKeys) {
      final removed = _triggerCronControllers.remove(stale);
      if (removed != null) _retire(removed);
    }
  }

  @override
  Widget build(BuildContext context) {
    _disposeRetiredAfterFrame();
    final state = ref.watch(routinesControllerProvider);
    final controller = ref.read(routinesControllerProvider.notifier);
    final perms = ref
        .watch(shellPermissionsProvider)
        .maybeWhen(data: (p) => p, orElse: ShellPermissions.empty);
    final canWrite = perms.can('routine', 'write');

    final effectiveStatus =
        state.editorOpen && state.status == HugoScreenStatus.empty
            ? HugoScreenStatus.ready
            : state.status;

    return KeyedSubtree(
      key: const Key('routines-page'),
      child: HugoScreenStateView(
        status: effectiveStatus,
        title: 'Routines',
        emptyMessage: 'No routines yet. Create a scheduled, webhook, or DAG routine.',
        errorMessage: state.errorMessage ?? 'Unable to load routines.',
        animateSkeleton: widget.animateSkeleton,
        onRetry: () => controller.load(),
        emptyAction: canWrite
            ? HugoButton(
                key: const Key('routine-new'),
                label: 'New routine',
                leadingIcon: Icons.add,
                onPressed: controller.openNewEditor,
              )
            : null,
        readyChild: _buildBody(context, state, controller, canWrite),
      ),
    );
  }

  Widget _buildBody(
    BuildContext context,
    RoutinesState state,
    RoutinesController controller,
    bool canWrite,
  ) {
    final tokens = context.hugoTokens;
    final selected = state.selectedRoutine;

    return SingleChildScrollView(
      padding: const EdgeInsets.all(20),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: <Widget>[
          _buildHeader(context, state, controller, canWrite),
          if (state.bots.length > 1) ...<Widget>[
            const SizedBox(height: 12),
            Wrap(
              spacing: 8,
              runSpacing: 8,
              children: <Widget>[
                for (final bot in state.bots)
                  if (bot.id != null)
                    HugoChip(
                      key: Key('routine-bot-${bot.id}'),
                      label: bot.name ?? bot.id!,
                      selected: bot.id == state.selectedBotId,
                      onTap: () => controller.selectBot(bot.id!),
                    ),
              ],
            ),
          ],
          if (state.feedbackMessage != null) ...<Widget>[
            const SizedBox(height: 12),
            HugoToast(
              key: const Key('routines-feedback-toast'),
              kind: HugoStatusKind.ok,
              statusLabel: 'Updated',
              message: state.feedbackMessage!,
            ),
          ],
          if (state.errorMessage != null) ...<Widget>[
            const SizedBox(height: 12),
            HugoToast(
              key: const Key('routines-error-toast'),
              kind: HugoStatusKind.error,
              statusLabel: 'Error',
              message: state.errorMessage!,
            ),
          ],
          if (state.editorOpen) ...<Widget>[
            const SizedBox(height: 16),
            _buildEditorCard(context, state, controller, canWrite),
          ],
          if (state.routines.isNotEmpty) ...<Widget>[
            const SizedBox(height: 16),
            Text(
              'Configured routines (${state.routines.length})',
              style: Theme.of(context).textTheme.titleMedium,
            ),
            const SizedBox(height: 8),
            for (final routine in state.routines) ...<Widget>[
              _buildRoutineRow(
                context,
                routine,
                selected: routine.id == selected?.id,
                onTap: routine.id != null
                    ? () => controller.selectRoutine(routine.id!)
                    : null,
              ),
              const SizedBox(height: 8),
            ],
          ],
          if (selected != null) ...<Widget>[
            const SizedBox(height: 16),
            _buildSelectedDetail(context, state, controller, selected, canWrite),
          ],
          if (selected != null && state.briefingOpen) ...<Widget>[
            const SizedBox(height: 16),
            _buildBriefingCard(context, state, controller, selected, tokens),
          ],
        ],
      ),
    );
  }

  Widget _buildHeader(
    BuildContext context,
    RoutinesState state,
    RoutinesController controller,
    bool canWrite,
  ) {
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
              'Routines',
              style: Theme.of(context).textTheme.headlineSmall,
            ),
            const SizedBox(height: 4),
            Text(
              'Schedule prompts, webhook triggers, and multi-step DAG workflows.',
              style: TextStyle(
                fontSize: tokens.typeBodySize,
                color: tokens.inkSecondary,
              ),
            ),
          ],
        ),
        Wrap(
          spacing: 8,
          runSpacing: 8,
          children: <Widget>[
            HugoButton(
              key: const Key('routines-refresh'),
              label: 'Refresh',
              variant: HugoButtonVariant.secondary,
              size: HugoButtonSize.sm,
              onPressed: state.isBusy ? null : () => controller.load(),
            ),
            if (canWrite)
              HugoButton(
                key: const Key('routine-new'),
                label: 'New routine',
                leadingIcon: Icons.add,
                size: HugoButtonSize.sm,
                onPressed: state.isBusy ? null : controller.openNewEditor,
              ),
          ],
        ),
      ],
    );
  }

  Widget _buildRoutineRow(
    BuildContext context,
    Routine routine, {
    required bool selected,
    VoidCallback? onTap,
  }) {
    final enabled = routine.enabled ?? true;
    final isDag = routine.workflowMode == RoutineWorkflowModeEnum.dag;
    final nextFires = computeNextFireTimes(routine);
    final triggerSummary = (routine.triggers ?? const <RoutineTrigger>[])
        .map((t) => t.kind?.value ?? 'manual')
        .join(', ');
    final subtitleParts = <String>[
      if (triggerSummary.isNotEmpty) 'Triggers: $triggerSummary',
      if (isDag) 'DAG (${routine.steps?.length ?? 0} steps)',
      if (nextFires.isNotEmpty)
        'Next: ${_formatUtcTimestamp(nextFires.first)}',
    ];

    return HugoListRow(
      key: Key('routine-row-${routine.id ?? routine.name ?? 'item'}'),
      title: routine.name ?? 'Untitled routine',
      subtitle: subtitleParts.isEmpty
          ? (routine.instruction ?? '')
          : subtitleParts.join(' · '),
      selected: selected,
      onTap: onTap,
      trailing: Wrap(
        spacing: 6,
        children: <Widget>[
          if (isDag)
            HugoStatusPill(kind: HugoStatusKind.info, label: 'DAG'),
          HugoStatusPill(
            kind: enabled ? HugoStatusKind.ok : HugoStatusKind.warn,
            label: enabled ? 'Active' : 'Paused',
          ),
        ],
      ),
    );
  }

  Widget _buildSelectedDetail(
    BuildContext context,
    RoutinesState state,
    RoutinesController controller,
    Routine routine,
    bool canWrite,
  ) {
    final tokens = context.hugoTokens;
    final enabled = routine.enabled ?? true;
    final isDag = routine.workflowMode == RoutineWorkflowModeEnum.dag;
    final nextFires = computeNextFireTimes(routine);
    final runs = state.selectedRuns;
    final webhook = state.selectedWebhook;
    final showSecret = state.oneTimeSecret != null &&
        state.oneTimeSecretRoutineId == routine.id;

    return DecoratedBox(
      key: const Key('routine-detail-card'),
      decoration: BoxDecoration(
        color: tokens.surfaceCard,
        borderRadius: BorderRadius.circular(tokens.radiusLg),
        border: Border.all(color: tokens.fillBorderStrong),
      ),
      child: Padding(
        padding: const EdgeInsets.all(16),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: <Widget>[
            Wrap(
              spacing: 10,
              runSpacing: 8,
              crossAxisAlignment: WrapCrossAlignment.center,
              children: <Widget>[
                Text(
                  routine.name ?? 'Untitled routine',
                  style: Theme.of(context).textTheme.titleLarge,
                ),
                HugoStatusPill(
                  key: const Key('routine-status-pill'),
                  kind: enabled ? HugoStatusKind.ok : HugoStatusKind.warn,
                  label: enabled ? 'Active' : 'Paused',
                ),
                HugoStatusPill(
                  kind: isDag ? HugoStatusKind.info : HugoStatusKind.idle,
                  label: isDag ? 'DAG workflow' : 'Single prompt',
                ),
              ],
            ),
            if ((routine.instruction ?? '').isNotEmpty) ...<Widget>[
              const SizedBox(height: 8),
              Text(
                routine.instruction!,
                style: TextStyle(
                  fontSize: tokens.typeBodySize,
                  color: tokens.inkSecondary,
                ),
              ),
            ],
            const SizedBox(height: 12),
            Wrap(
              spacing: 8,
              runSpacing: 8,
              children: <Widget>[
                if (canWrite) ...<Widget>[
                  HugoButton(
                    key: const Key('routine-pause'),
                    label: enabled ? 'Pause' : 'Resume',
                    variant: HugoButtonVariant.secondary,
                    size: HugoButtonSize.sm,
                    loading: state.busyAction == 'pause:${routine.id}',
                    onPressed: state.isBusy
                        ? null
                        : () => controller.togglePause(routine),
                  ),
                  HugoButton(
                    key: const Key('routine-run-now'),
                    label: 'Run now',
                    variant: HugoButtonVariant.primary,
                    size: HugoButtonSize.sm,
                    loading: state.busyAction == 'run:${routine.id}',
                    onPressed: state.isBusy
                        ? null
                        : () => controller.runNow(routine),
                  ),
                  HugoButton(
                    key: const Key('routine-edit'),
                    label: 'Edit',
                    variant: HugoButtonVariant.ghost,
                    size: HugoButtonSize.sm,
                    onPressed: state.isBusy
                        ? null
                        : () => controller.openEditEditor(routine),
                  ),
                  if (!state.webhooksUnavailableRoutineIds.contains(routine.id))
                    HugoButton(
                      key: const Key('webhook-rotate'),
                      label: 'Rotate webhook secret',
                      variant: HugoButtonVariant.secondary,
                      size: HugoButtonSize.sm,
                      loading: state.busyAction == 'webhook:${routine.id}',
                      onPressed: state.isBusy
                          ? null
                          : () => controller.rotateWebhook(routine),
                    ),
                ],
                if (isDag)
                  HugoButton(
                    key: const Key('routine-briefing-open'),
                    label: 'Open Morning Briefing',
                    variant: HugoButtonVariant.secondary,
                    size: HugoButtonSize.sm,
                    onPressed: controller.openConsolidatedBriefing,
                  ),
              ],
            ),
            if (nextFires.isNotEmpty) ...<Widget>[
              const SizedBox(height: 14),
              Text(
                'Next 3 fire times (UTC)',
                style: Theme.of(context).textTheme.titleSmall,
              ),
              const SizedBox(height: 6),
              Wrap(
                key: const Key('routine-next-fire-times'),
                spacing: 8,
                runSpacing: 6,
                children: <Widget>[
                  for (var i = 0; i < nextFires.length; i++)
                    HugoChip(
                      key: Key('routine-fire-time-$i'),
                      label: _formatUtcTimestamp(nextFires[i]),
                    ),
                ],
              ),
            ],
            if (state.webhooksUnavailableRoutineIds.contains(routine.id)) ...<Widget>[
              const SizedBox(height: 14),
              Text(
                'Webhooks not available yet on this server.',
                key: const Key('routine-webhooks-unavailable'),
                style: TextStyle(
                  fontSize: tokens.typeCaptionSize,
                  color: tokens.inkMuted,
                ),
              ),
            ] else if (webhook != null || showSecret) ...<Widget>[
              const SizedBox(height: 14),
              Text(
                'Webhook endpoint',
                style: Theme.of(context).textTheme.titleSmall,
              ),
              const SizedBox(height: 6),
              if (webhook != null)
                Text(
                  '${webhook.url} (header: ${webhook.signatureHeader})',
                  key: const Key('routine-webhook-url'),
                  style: TextStyle(
                    fontFamily: tokens.typeFontMono.split(',').first.trim(),
                    fontSize: tokens.typeCaptionSize,
                    color: tokens.inkCode,
                  ),
                ),
              if (showSecret) ...<Widget>[
                const SizedBox(height: 8),
                DecoratedBox(
                  key: const Key('webhook-secret-once'),
                  decoration: BoxDecoration(
                    color: tokens.statusWarnSurface,
                    borderRadius: BorderRadius.circular(tokens.radiusMd),
                    border: Border.all(color: tokens.statusWarn),
                  ),
                  child: Padding(
                    padding: const EdgeInsets.all(10),
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: <Widget>[
                        Row(
                          children: <Widget>[
                            HugoStatusPill(
                              kind: HugoStatusKind.warn,
                              label: 'Shown once',
                            ),
                            const SizedBox(width: 8),
                            Expanded(
                              child: Text(
                                'Save this signing secret now; it cannot be viewed again.',
                                style: TextStyle(
                                  fontSize: tokens.typeCaptionSize,
                                  color: tokens.inkPrimary,
                                ),
                              ),
                            ),
                            HugoButton(
                              key: const Key('webhook-secret-dismiss'),
                              label: 'Done',
                              size: HugoButtonSize.sm,
                              variant: HugoButtonVariant.ghost,
                              onPressed: controller.dismissOneTimeSecret,
                            ),
                          ],
                        ),
                        const SizedBox(height: 6),
                        SelectableText(
                          state.oneTimeSecret!,
                          key: const Key('webhook-secret-value'),
                          style: TextStyle(
                            fontFamily:
                                tokens.typeFontMono.split(',').first.trim(),
                            fontSize: tokens.typeMonoSize,
                            color: tokens.inkPrimary,
                          ),
                        ),
                      ],
                    ),
                  ),
                ),
              ],
            ],
            if (isDag && (routine.steps?.isNotEmpty ?? false)) ...<Widget>[
              const SizedBox(height: 14),
              _buildDagStagesPreview(
                context,
                routine.steps!,
                key: const Key('routine-detail-dag-stages'),
              ),
            ],
            const SizedBox(height: 16),
            Text(
              'Run history (${runs.length})',
              style: Theme.of(context).textTheme.titleSmall,
            ),
            const SizedBox(height: 8),
            if (runs.isEmpty)
              Text(
                'No runs recorded yet.',
                style: TextStyle(
                  fontSize: tokens.typeCaptionSize,
                  color: tokens.inkMuted,
                ),
              )
            else
              Column(
                key: const Key('routine-run-history'),
                children: <Widget>[
                  for (final run in runs) ...<Widget>[
                    HugoListRow(
                      key: Key('routine-run-${run.fireId ?? run.id ?? 'run'}'),
                      title: 'Fire ${run.fireId ?? run.id ?? 'manual'}',
                      subtitle: run.scheduledAt != null
                          ? 'Scheduled ${_formatUtcTimestamp(run.scheduledAt!)}'
                          : 'Triggered manually',
                      selected: run.fireId != null &&
                          run.fireId == state.selectedFireId,
                      onTap: (routine.id != null &&
                              run.fireId != null &&
                              run.fireId!.isNotEmpty)
                          ? () => controller.loadStepRuns(
                                routine.id!,
                                run.fireId!,
                              )
                          : null,
                      trailing: _statusPillForRun(run.status ?? 'pending'),
                    ),
                    const SizedBox(height: 6),
                  ],
                ],
              ),
            if (state.selectedStepRuns != null) ...<Widget>[
              const SizedBox(height: 14),
              _buildStepRunTimeline(context, state.selectedStepRuns!),
            ],
          ],
        ),
      ),
    );
  }

  Widget _buildEditorCard(
    BuildContext context,
    RoutinesState state,
    RoutinesController controller,
    bool canWrite,
  ) {
    final tokens = context.hugoTokens;
    final isDag = state.draftWorkflowMode == RoutineWorkflowModeEnum.dag;

    return DecoratedBox(
      key: const Key('routine-editor'),
      decoration: BoxDecoration(
        color: tokens.surfaceElevated,
        borderRadius: BorderRadius.circular(tokens.radiusLg),
        border: Border.all(color: tokens.fillBorderStrong),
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
                    state.editingRoutineId == null
                        ? 'New routine'
                        : 'Edit routine',
                    style: Theme.of(context).textTheme.titleMedium,
                  ),
                ),
                HugoButton(
                  key: const Key('routine-editor-cancel'),
                  label: 'Cancel',
                  variant: HugoButtonVariant.ghost,
                  size: HugoButtonSize.sm,
                  onPressed: controller.closeEditor,
                ),
              ],
            ),
            const SizedBox(height: 12),
            HugoTextField(
              key: const Key('routine-name-input'),
              controller: _nameController,
              label: 'Routine name',
              hintText: 'morning-brief',
              onChanged: controller.setDraftName,
            ),
            const SizedBox(height: 10),
            HugoTextField(
              key: const Key('routine-instruction-input'),
              controller: _instructionController,
              label: 'Instruction',
              hintText: 'Summarize overnight updates and open approvals.',
              maxLines: 3,
              onChanged: controller.setDraftInstruction,
            ),
            const SizedBox(height: 12),
            Wrap(
              spacing: 8,
              runSpacing: 8,
              crossAxisAlignment: WrapCrossAlignment.center,
              children: <Widget>[
                Text(
                  'Workflow mode:',
                  style: TextStyle(
                    fontSize: tokens.typeCaptionSize,
                    color: tokens.inkSecondary,
                  ),
                ),
                HugoChip(
                  key: const Key('routine-workflow-mode-single'),
                  label: 'Single prompt',
                  selected: !isDag,
                  onTap: () => controller.setWorkflowMode(
                    RoutineWorkflowModeEnum.single,
                  ),
                ),
                HugoChip(
                  key: const Key('routine-workflow-mode-dag'),
                  label: 'Multi-step DAG',
                  selected: isDag,
                  onTap: () => controller.setWorkflowMode(
                    RoutineWorkflowModeEnum.dag,
                  ),
                ),
              ],
            ),
            const SizedBox(height: 14),
            Row(
              children: <Widget>[
                Expanded(
                  child: Text(
                    'Triggers (${state.draftTriggers.length})',
                    style: Theme.of(context).textTheme.titleSmall,
                  ),
                ),
                HugoButton(
                  key: const Key('trigger-add'),
                  label: 'Add trigger',
                  leadingIcon: Icons.add,
                  variant: HugoButtonVariant.secondary,
                  size: HugoButtonSize.sm,
                  onPressed: () => controller.addTriggerRow(),
                ),
              ],
            ),
            const SizedBox(height: 8),
            for (var i = 0; i < state.draftTriggers.length; i++) ...<Widget>[
              _buildTriggerDraftRow(context, i, state.draftTriggers[i], controller),
              const SizedBox(height: 8),
            ],
            if (isDag) ...<Widget>[
              const SizedBox(height: 12),
              _buildDagBuilderSection(context, state, controller),
            ],
            const SizedBox(height: 16),
            Row(
              mainAxisAlignment: MainAxisAlignment.end,
              children: <Widget>[
                HugoButton(
                  key: const Key('routine-save'),
                  label: 'Save routine',
                  variant: HugoButtonVariant.primary,
                  loading: state.busyAction == 'save',
                  onPressed:
                      (canWrite && !state.isBusy) ? controller.saveDraft : null,
                ),
              ],
            ),
          ],
        ),
      ),
    );
  }

  Widget _buildTriggerDraftRow(
    BuildContext context,
    int index,
    RoutineTrigger trigger,
    RoutinesController controller,
  ) {
    final tokens = context.hugoTokens;
    final kind = trigger.kind ?? RoutineTriggerKindEnum.schedule;
    final triggerKey = _triggerKeyFor(trigger, index);
    final cronController = _triggerCronControllers.putIfAbsent(
      triggerKey,
      () => TextEditingController(
        text: trigger.spec?['cron']?.toString() ?? '',
      ),
    );

    return DecoratedBox(
      key: Key('trigger-row-$index'),
      decoration: BoxDecoration(
        color: tokens.surfaceCard,
        borderRadius: BorderRadius.circular(tokens.radiusMd),
        border: Border.all(color: tokens.fillBorder),
      ),
      child: Padding(
        padding: const EdgeInsets.all(10),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: <Widget>[
            Wrap(
              spacing: 6,
              runSpacing: 6,
              crossAxisAlignment: WrapCrossAlignment.center,
              children: <Widget>[
                Text(
                  'Trigger #${index + 1}',
                  style: TextStyle(
                    fontSize: tokens.typeCaptionSize,
                    color: tokens.inkSecondary,
                  ),
                ),
                for (final candidate in const <RoutineTriggerKindEnum>[
                  RoutineTriggerKindEnum.schedule,
                  RoutineTriggerKindEnum.webhook,
                  RoutineTriggerKindEnum.email,
                  RoutineTriggerKindEnum.manual,
                ])
                  HugoChip(
                    key: Key('trigger-$index-kind-${candidate.value}'),
                    label: candidate.value,
                    selected: kind == candidate,
                    onTap: () => controller.updateTriggerKind(index, candidate),
                  ),
                HugoButton(
                  key: Key('trigger-remove-$index'),
                  label: 'Remove',
                  size: HugoButtonSize.sm,
                  variant: HugoButtonVariant.ghost,
                  onPressed: () => controller.removeTriggerRow(index),
                ),
              ],
            ),
            if (kind == RoutineTriggerKindEnum.schedule) ...<Widget>[
              const SizedBox(height: 8),
              HugoTextField(
                key: Key('trigger-cron-$index'),
                controller: cronController,
                label: 'Cron expression',
                hintText: '0 9 * * 1-5',
                onChanged: (value) => controller.updateTriggerCron(index, value),
              ),
            ],
          ],
        ),
      ),
    );
  }

  Widget _buildDagBuilderSection(
    BuildContext context,
    RoutinesState state,
    RoutinesController controller,
  ) {
    final tokens = context.hugoTokens;
    final steps = state.draftSteps;

    return DecoratedBox(
      key: const Key('routine-dag-builder'),
      decoration: BoxDecoration(
        color: tokens.surfaceCard,
        borderRadius: BorderRadius.circular(tokens.radiusMd),
        border: Border.all(color: tokens.fillBorderStrong),
      ),
      child: Padding(
        padding: const EdgeInsets.all(12),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: <Widget>[
            Wrap(
              spacing: 8,
              runSpacing: 8,
              alignment: WrapAlignment.spaceBetween,
              crossAxisAlignment: WrapCrossAlignment.center,
              children: <Widget>[
                Text(
                  'DAG Steps (${steps.length})',
                  style: Theme.of(context).textTheme.titleSmall,
                ),
                Wrap(
                  spacing: 8,
                  children: <Widget>[
                    HugoButton(
                      key: const Key('routine-step-add'),
                      label: 'Add step',
                      leadingIcon: Icons.add,
                      size: HugoButtonSize.sm,
                      variant: HugoButtonVariant.secondary,
                      onPressed: () => controller.addDagStep(),
                    ),
                    HugoButton(
                      key: const Key('routine-dag-preview'),
                      label: state.dagPreviewOpen
                          ? 'Hide stage preview'
                          : 'Preview DAG stages',
                      size: HugoButtonSize.sm,
                      variant: HugoButtonVariant.ghost,
                      onPressed: controller.toggleDagPreview,
                    ),
                  ],
                ),
              ],
            ),
            const SizedBox(height: 8),
            for (var i = 0; i < steps.length; i++) ...<Widget>[
              _buildDagStepNode(context, steps[i], steps, i, controller),
              const SizedBox(height: 8),
            ],
            HugoTextField(
              key: const Key('routine-briefing-template-input'),
              controller: _briefingTemplateController,
              label: 'Consolidated briefing template',
              hintText: '# Morning Briefing\nSummarize completed steps...',
              maxLines: 2,
              onChanged: controller.setDraftBriefingTemplate,
            ),
            if (state.dagPreviewOpen) ...<Widget>[
              const SizedBox(height: 12),
              _buildDagStagesPreview(
                context,
                steps,
                key: const Key('routine-dag-preview-panel'),
              ),
            ],
          ],
        ),
      ),
    );
  }

  Widget _buildDagStepNode(
    BuildContext context,
    RoutineStep step,
    List<RoutineStep> allSteps,
    int index,
    RoutinesController controller,
  ) {
    final tokens = context.hugoTokens;
    final stepKey = step.stepKey ?? 'step_${index + 1}';
    final deps = step.dependsOn ?? const <String>[];
    final availableDeps = allSteps
        .sublist(0, index)
        .where((s) => s.stepKey != null && s.stepKey != stepKey)
        .map((s) => s.stepKey!)
        .toList(growable: false);

    return DecoratedBox(
      key: Key('routine-dag-step-node-$stepKey'),
      decoration: BoxDecoration(
        color: tokens.surfaceElevated,
        borderRadius: BorderRadius.circular(tokens.radiusSm),
        border: Border.all(color: tokens.fillBorder),
      ),
      child: Padding(
        padding: const EdgeInsets.all(10),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: <Widget>[
            Row(
              children: <Widget>[
                HugoStatusPill(
                  kind: HugoStatusKind.info,
                  label: stepKey,
                ),
                const SizedBox(width: 8),
                Expanded(
                  child: Text(
                    step.title ?? stepKey,
                    style: Theme.of(context).textTheme.titleSmall,
                  ),
                ),
                if (availableDeps.isNotEmpty)
                  HugoButton(
                    key: index == allSteps.length - 1
                        ? const Key('routine-step-depends')
                        : Key('routine-step-depends-$stepKey'),
                    label: deps.isEmpty
                        ? 'Link previous step'
                        : 'Depends on: ${deps.join(", ")}',
                    size: HugoButtonSize.sm,
                    variant: HugoButtonVariant.ghost,
                    onPressed: () {
                      final nextDep = availableDeps.last;
                      final nextList = deps.contains(nextDep)
                          ? deps.where((d) => d != nextDep).toList()
                          : <String>[...deps, nextDep];
                      controller.setStepDependencies(stepKey, nextList);
                    },
                  ),
              ],
            ),
            if (availableDeps.isNotEmpty) ...<Widget>[
              const SizedBox(height: 6),
              Wrap(
                spacing: 6,
                runSpacing: 4,
                children: <Widget>[
                  for (final depKey in availableDeps)
                    HugoChip(
                      key: Key('step-$stepKey-dep-$depKey'),
                      label: 'after $depKey',
                      selected: deps.contains(depKey),
                      onTap: () {
                        final nextList = deps.contains(depKey)
                            ? deps.where((d) => d != depKey).toList()
                            : <String>[...deps, depKey];
                        controller.setStepDependencies(stepKey, nextList);
                      },
                    ),
                ],
              ),
            ],
          ],
        ),
      ),
    );
  }

  Widget _buildDagStagesPreview(
    BuildContext context,
    List<RoutineStep> steps, {
    Key? key,
  }) {
    final tokens = context.hugoTokens;
    final stages = computeDagStages(steps);

    return DecoratedBox(
      key: key,
      decoration: BoxDecoration(
        color: tokens.fillSubtle,
        borderRadius: BorderRadius.circular(tokens.radiusMd),
        border: Border.all(color: tokens.fillBorderStrong),
      ),
      child: Padding(
        padding: const EdgeInsets.all(12),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: <Widget>[
            Text(
              'Parallel execution stages (${stages.length})',
              style: Theme.of(context).textTheme.titleSmall,
            ),
            const SizedBox(height: 8),
            for (final stage in stages) ...<Widget>[
              Wrap(
                key: Key('dag-stage-${stage.stageIndex}'),
                spacing: 8,
                runSpacing: 6,
                crossAxisAlignment: WrapCrossAlignment.center,
                children: <Widget>[
                  HugoStatusPill(
                    kind: HugoStatusKind.info,
                    label: 'Stage ${stage.stageIndex}',
                  ),
                  for (final step in stage.steps)
                    HugoChip(
                      label: '${step.title ?? step.stepKey ?? 'step'}'
                          '${(step.dependsOn?.isNotEmpty ?? false) ? ' ← ${step.dependsOn!.join(', ')}' : ''}',
                    ),
                ],
              ),
              const SizedBox(height: 6),
            ],
          ],
        ),
      ),
    );
  }

  Widget _buildStepRunTimeline(
    BuildContext context,
    RoutineRunStepsPage page,
  ) {
    final tokens = context.hugoTokens;
    return DecoratedBox(
      key: const Key('routine-dag-run-timeline'),
      decoration: BoxDecoration(
        color: tokens.fillSubtle,
        borderRadius: BorderRadius.circular(tokens.radiusMd),
        border: Border.all(color: tokens.fillBorder),
      ),
      child: Padding(
        padding: const EdgeInsets.all(12),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: <Widget>[
            Text(
              'Step run status (${page.items.length} steps)',
              style: Theme.of(context).textTheme.titleSmall,
            ),
            const SizedBox(height: 8),
            for (final stepRun in page.items) ...<Widget>[
              HugoListRow(
                key: Key('step-run-${stepRun.stepKey ?? stepRun.id}'),
                title: stepRun.title ?? stepRun.stepKey ?? stepRun.stepId,
                subtitle: stepRun.outputSummary ?? 'Attempt ${stepRun.attempt}',
                trailing: _statusPillForStepRun(stepRun.status),
              ),
              const SizedBox(height: 6),
            ],
          ],
        ),
      ),
    );
  }

  Widget _buildBriefingCard(
    BuildContext context,
    RoutinesState state,
    RoutinesController controller,
    Routine routine,
    HugoTokenSet tokens,
  ) {
    final stepPage = state.selectedStepRuns;
    final steps = stepPage?.items ?? const <RoutineStepRun>[];
    final briefingUrl = stepPage?.briefingUrl ?? routine.briefingUrl;

    return DecoratedBox(
      key: const Key('routine-briefing-view'),
      decoration: BoxDecoration(
        color: tokens.surfaceElevated,
        borderRadius: BorderRadius.circular(tokens.radiusLg),
        border: Border.all(color: tokens.fillBorderStrong),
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
                    'Consolidated Briefing · ${routine.name ?? ''}',
                    style: Theme.of(context).textTheme.titleMedium,
                  ),
                ),
                HugoStatusPill(
                  kind: HugoStatusKind.ok,
                  label: '${steps.length} steps',
                ),
                const SizedBox(width: 8),
                HugoButton(
                  key: const Key('routine-briefing-close'),
                  label: 'Close',
                  size: HugoButtonSize.sm,
                  variant: HugoButtonVariant.ghost,
                  onPressed: controller.closeBriefing,
                ),
              ],
            ),
            if (briefingUrl != null && briefingUrl.isNotEmpty) ...<Widget>[
              const SizedBox(height: 6),
              Text(
                briefingUrl,
                style: TextStyle(
                  fontFamily: tokens.typeFontMono.split(',').first.trim(),
                  fontSize: tokens.typeCaptionSize,
                  color: tokens.inkCode,
                ),
              ),
            ],
            if ((routine.briefingTemplate ?? '').isNotEmpty) ...<Widget>[
              const SizedBox(height: 8),
              Text(
                routine.briefingTemplate!,
                style: TextStyle(
                  fontSize: tokens.typeBodySize,
                  color: tokens.inkSecondary,
                ),
              ),
            ],
            const SizedBox(height: 10),
            for (final step in steps) ...<Widget>[
              HugoListRow(
                key: Key('briefing-step-${step.stepKey ?? step.id}'),
                title: step.title ?? step.stepKey ?? step.stepId,
                subtitle: step.outputSummary ?? 'Completed',
                trailing: _statusPillForStepRun(step.status),
              ),
              const SizedBox(height: 6),
            ],
          ],
        ),
      ),
    );
  }

  HugoStatusPill _statusPillForRun(String raw) {
    switch (raw.toLowerCase()) {
      case 'done':
        return HugoStatusPill(kind: HugoStatusKind.ok, label: 'Done');
      case 'running':
      case 'fired':
      case 'dispatched':
        return HugoStatusPill(kind: HugoStatusKind.info, label: 'Running');
      case 'failed':
        return HugoStatusPill(kind: HugoStatusKind.error, label: 'Failed');
      case 'queued':
      case 'pending':
        return HugoStatusPill(kind: HugoStatusKind.warn, label: 'Queued');
      case 'no_changes':
        return HugoStatusPill(kind: HugoStatusKind.idle, label: 'No changes');
      default:
        return HugoStatusPill(kind: HugoStatusKind.idle, label: raw);
    }
  }

  HugoStatusPill _statusPillForStepRun(RoutineStepRunStatusEnum status) {
    switch (status) {
      case RoutineStepRunStatusEnum.done:
        return HugoStatusPill(kind: HugoStatusKind.ok, label: 'Done');
      case RoutineStepRunStatusEnum.running:
        return HugoStatusPill(kind: HugoStatusKind.info, label: 'Running');
      case RoutineStepRunStatusEnum.waitingApproval:
        return HugoStatusPill(
          kind: HugoStatusKind.warn,
          label: 'Waiting approval',
        );
      case RoutineStepRunStatusEnum.failed:
        return HugoStatusPill(kind: HugoStatusKind.error, label: 'Failed');
      case RoutineStepRunStatusEnum.skipped:
        return HugoStatusPill(kind: HugoStatusKind.idle, label: 'Skipped');
      case RoutineStepRunStatusEnum.pending:
        return HugoStatusPill(kind: HugoStatusKind.idle, label: 'Pending');
    }
  }

  String _formatUtcTimestamp(DateTime dt) {
    final u = dt.toUtc();
    final y = u.year.toString().padLeft(4, '0');
    final m = u.month.toString().padLeft(2, '0');
    final d = u.day.toString().padLeft(2, '0');
    final h = u.hour.toString().padLeft(2, '0');
    final min = u.minute.toString().padLeft(2, '0');
    return '$y-$m-$d $h:$min UTC';
  }
}
