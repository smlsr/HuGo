import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_chat/hugo_chat.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import '../../app/shell.dart';
import 'controller.dart';

/// S09 Teach a Task (`/bots/:botId/teach`).
///
/// Drives the teach-by-demo lifecycle (`idle -> recording -> compiling ->
/// drafted -> saved`): start recording (`teach-start`), protected input toggle
/// (`teach-protected-input`), stop recording (`teach-stop`), draft review,
/// save (`draft-save`), and force-ask test (`draft-test`).
class TeachScreen extends ConsumerStatefulWidget {
  const TeachScreen({
    super.key,
    required this.botId,
    this.animateSkeleton = true,
  });

  final String botId;
  final bool animateSkeleton;

  @override
  ConsumerState<TeachScreen> createState() => _TeachScreenState();
}

class _TeachScreenState extends ConsumerState<TeachScreen> {
  final TextEditingController _goalController = TextEditingController();
  final TextEditingController _captureController = TextEditingController();

  @override
  void didUpdateWidget(covariant TeachScreen oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.botId != widget.botId) {
      _captureController.clear();
      _goalController.clear();
    }
  }

  @override
  void dispose() {
    _captureController.clear();
    _goalController.dispose();
    _captureController.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    ref.listen<TeachState>(teachControllerProvider(widget.botId), (
      TeachState? previous,
      TeachState next,
    ) {
      final toggledProtected = previous != null &&
          previous.protectedInputActive != next.protectedInputActive;
      final leftRecording = previous != null &&
          previous.phase == TeachPhase.recording &&
          next.phase != TeachPhase.recording;
      final changedSession =
          previous != null && previous.session?.id != next.session?.id;
      if (toggledProtected || leftRecording || changedSession) {
        _captureController.clear();
      }
    });

    final state = ref.watch(teachControllerProvider(widget.botId));
    final controller = ref.read(teachControllerProvider(widget.botId).notifier);
    final perms = ref.watch(shellPermissionsProvider).maybeWhen(
          data: (ShellPermissions value) => value,
          orElse: ShellPermissions.empty,
        );
    final canTeach = perms.can('teach', 'write');
    final canTestSkill = perms.can('skill', 'write');

    return KeyedSubtree(
      key: const Key('teach-page'),
      child: SizedBox.expand(
        key: const Key('screen-teach'),
        child: HugoScreenStateView(
          status: state.status,
          title: 'Teach a task · ${widget.botId}',
          emptyMessage: 'Bot not found. Select an active bot to teach a task.',
          errorMessage:
              state.errorMessage ?? 'Unable to load teach session screen.',
          offlineMessage: state.offlineBanner ??
              'Offline — live teach recording requires an online bot.',
          onRetry: controller.refresh,
          animateSkeleton: widget.animateSkeleton,
          readyChild: _TeachReadyBody(
            botId: widget.botId,
            state: state,
            controller: controller,
            goalController: _goalController,
            captureController: _captureController,
            canTeach: canTeach,
            canTestSkill: canTestSkill,
          ),
        ),
      ),
    );
  }
}

class _TeachReadyBody extends StatelessWidget {
  const _TeachReadyBody({
    required this.botId,
    required this.state,
    required this.controller,
    required this.goalController,
    required this.captureController,
    required this.canTeach,
    required this.canTestSkill,
  });

  final String botId;
  final TeachState state;
  final TeachController controller;
  final TextEditingController goalController;
  final TextEditingController captureController;
  final bool canTeach;
  final bool canTestSkill;

  (HugoStatusKind, String) _phaseBadge() {
    switch (state.phase) {
      case TeachPhase.idle:
        return (HugoStatusKind.idle, 'Ready to record');
      case TeachPhase.recording:
        return (HugoStatusKind.warn, 'Recording');
      case TeachPhase.compiling:
        return (HugoStatusKind.info, 'Compiling draft');
      case TeachPhase.drafted:
        return (HugoStatusKind.ok, 'Draft ready');
      case TeachPhase.saved:
        return state.saveQueued
            ? (HugoStatusKind.info, 'Queued for sync')
            : (HugoStatusKind.ok, 'Skill saved');
      case TeachPhase.expired:
        return (HugoStatusKind.error, 'Expired');
    }
  }

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final (phaseKind, phaseLabel) = _phaseBadge();
    final draftCardData = state.toDraftSkillCardData();

    return LayoutBuilder(
      builder: (BuildContext ctx, BoxConstraints constraints) {
        final isWide = constraints.maxWidth >= kShellWideBreakpoint;

        final recorderColumn = Column(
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
                      'Teach a task',
                      style: TextStyle(
                        fontSize: tokens.typeHeadingSize,
                        fontWeight: hugoFontWeight(tokens.typeHeadingWeight),
                        color: tokens.inkPrimary,
                      ),
                    ),
                    const SizedBox(height: 4),
                    Text(
                      'Bot: ${state.botName ?? botId} · 10-minute recording cap',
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
                    HugoStatusPill(kind: phaseKind, label: phaseLabel),
                    if (!canTeach)
                      HugoStatusPill(
                        key: const Key('teach-read-only-pill'),
                        kind: HugoStatusKind.idle,
                        label: 'View only',
                      ),
                  ],
                ),
              ],
            ),
            if (state.statusNotice != null &&
                state.statusNotice!.isNotEmpty) ...<Widget>[
              const SizedBox(height: 12),
              DecoratedBox(
                key: const Key('teach-status-banner'),
                decoration: BoxDecoration(
                  color: tokens.statusInfoSurface,
                  borderRadius: BorderRadius.circular(tokens.radiusSm),
                  border: Border.all(color: tokens.statusInfo),
                ),
                child: Padding(
                  padding:
                      const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
                  child: Text(
                    state.statusNotice!,
                    style: TextStyle(
                      fontSize: tokens.typeBodySize,
                      color: tokens.inkPrimary,
                    ),
                  ),
                ),
              ),
            ],
            if (state.actionError != null &&
                state.actionError!.isNotEmpty) ...<Widget>[
              const SizedBox(height: 12),
              DecoratedBox(
                key: const Key('teach-action-error'),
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
            const SizedBox(height: 16),
            DecoratedBox(
              decoration: BoxDecoration(
                color: tokens.surfaceCard,
                borderRadius: BorderRadius.circular(tokens.radiusLg),
                border: Border.all(
                  color: state.phase == TeachPhase.recording
                      ? tokens.statusWarn
                      : tokens.fillBorderStrong,
                  width: state.phase == TeachPhase.recording ? 2.0 : 1.0,
                ),
              ),
              child: Padding(
                padding: const EdgeInsets.all(16),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  mainAxisSize: MainAxisSize.min,
                  children: <Widget>[
                    HugoTextField(
                      key: const Key('teach-goal-input'),
                      controller: goalController,
                      label: 'Task goal',
                      hintText: 'e.g. Export monthly invoices from portal',
                      enabled: canTeach &&
                          !state.busy &&
                          state.phase != TeachPhase.recording &&
                          state.phase != TeachPhase.compiling,
                    ),
                    const SizedBox(height: 12),
                    Wrap(
                      spacing: 8,
                      runSpacing: 8,
                      crossAxisAlignment: WrapCrossAlignment.center,
                      children: <Widget>[
                        if (canTeach)
                          HugoButton(
                            key: const Key('teach-start'),
                            label: state.busy &&
                                    state.phase != TeachPhase.recording
                                ? 'Starting...'
                                : 'Start recording',
                            variant: HugoButtonVariant.primary,
                            size: HugoButtonSize.sm,
                            onPressed: !state.busy &&
                                    state.phase != TeachPhase.recording &&
                                    state.phase != TeachPhase.compiling
                                ? () => controller.startRecording(
                                      goal: goalController.text,
                                    )
                                : null,
                          ),
                        if (canTeach &&
                            state.phase == TeachPhase.recording) ...<Widget>[
                          HugoButton(
                            key: const Key('teach-protected-input'),
                            label: state.protectedInputActive
                                ? 'Protected input: ON'
                                : 'Protected input',
                            variant: state.protectedInputActive
                                ? HugoButtonVariant.primary
                                : HugoButtonVariant.secondary,
                            size: HugoButtonSize.sm,
                            onPressed: () {
                              captureController.clear();
                              controller.toggleProtectedInput();
                            },
                          ),
                          HugoButton(
                            key: const Key('teach-stop'),
                            label: 'Stop recording',
                            variant: HugoButtonVariant.danger,
                            size: HugoButtonSize.sm,
                            onPressed: !state.busy
                                ? () => controller.stopRecording()
                                : null,
                          ),
                        ],
                      ],
                    ),
                    if (state.phase == TeachPhase.recording) ...<Widget>[
                      const SizedBox(height: 14),
                      DecoratedBox(
                        key: const Key('teach-recording-chrome'),
                        decoration: BoxDecoration(
                          color: tokens.statusWarnSurface,
                          borderRadius: BorderRadius.circular(tokens.radiusMd),
                          border: Border.all(color: tokens.statusWarn),
                        ),
                        child: Padding(
                          padding: const EdgeInsets.all(12),
                          child: Column(
                            crossAxisAlignment: CrossAxisAlignment.stretch,
                            mainAxisSize: MainAxisSize.min,
                            children: <Widget>[
                              Row(
                                mainAxisAlignment:
                                    MainAxisAlignment.spaceBetween,
                                children: <Widget>[
                                  HugoStatusPill(
                                    kind: HugoStatusKind.warn,
                                    label: 'Recording active',
                                  ),
                                  Text(
                                    state.formattedTimer,
                                    key: const Key('teach-timer'),
                                    style: TextStyle(
                                      fontFamily: tokens.typeFontMono,
                                      fontSize: tokens.typeBodySize,
                                      fontWeight: hugoFontWeight(
                                        tokens.typeTitleWeight,
                                      ),
                                      color: tokens.inkPrimary,
                                    ),
                                  ),
                                ],
                              ),
                              if (state.protectedInputActive) ...<Widget>[
                                const SizedBox(height: 8),
                                DecoratedBox(
                                  key: const Key('teach-protected-banner'),
                                  decoration: BoxDecoration(
                                    color: tokens.statusInfoSurface,
                                    borderRadius:
                                        BorderRadius.circular(tokens.radiusSm),
                                    border:
                                        Border.all(color: tokens.statusInfo),
                                  ),
                                  child: Padding(
                                    padding: const EdgeInsets.symmetric(
                                      horizontal: 10,
                                      vertical: 6,
                                    ),
                                    child: Text(
                                      'Protected input active — passwords and codes typed now are never recorded.',
                                      style: TextStyle(
                                        fontSize: tokens.typeCaptionSize,
                                        color: tokens.inkPrimary,
                                      ),
                                    ),
                                  ),
                                ),
                              ],
                              const SizedBox(height: 10),
                              Row(
                                children: <Widget>[
                                  Expanded(
                                    child: HugoTextField(
                                      key: const Key('teach-capture-input'),
                                      controller: captureController,
                                      obscureText: state.protectedInputActive,
                                      enabled: canTeach && !state.busy,
                                      hintText: state.protectedInputActive
                                          ? 'Protected input (not recorded)...'
                                          : 'Add step note or simulated input...',
                                      onSubmitted: (String value) {
                                        if (!canTeach || state.busy) return;
                                        if (value.trim().isEmpty) return;
                                        captureController.clear();
                                        controller.recordInteraction(
                                          kind: 'input',
                                          label: 'user_step',
                                          textHint: value.trim(),
                                        );
                                      },
                                    ),
                                  ),
                                  const SizedBox(width: 8),
                                  HugoButton(
                                    key: const Key('teach-capture-send'),
                                    label: state.protectedInputActive
                                        ? 'Send protected'
                                        : 'Record step',
                                    variant: HugoButtonVariant.secondary,
                                    size: HugoButtonSize.sm,
                                    onPressed: canTeach && !state.busy
                                        ? () {
                                            final text =
                                                captureController.text.trim();
                                            if (text.isEmpty) return;
                                            captureController.clear();
                                            controller.recordInteraction(
                                              kind: 'input',
                                              label: 'user_step',
                                              textHint: text,
                                            );
                                          }
                                        : null,
                                  ),
                                ],
                              ),
                              const SizedBox(height: 8),
                              Text(
                                'Captured steps: ${state.recordedEvents.length}'
                                '${state.protectedKeystrokesSuppressed > 0 ? " · Protected inputs scrubbed: ${state.protectedKeystrokesSuppressed}" : ""}',
                                key: const Key('teach-captured-count'),
                                style: TextStyle(
                                  fontSize: tokens.typeCaptionSize,
                                  color: tokens.inkSecondary,
                                ),
                              ),
                            ],
                          ),
                        ),
                      ),
                    ],
                  ],
                ),
              ),
            ),
          ],
        );

        final draftColumn = draftCardData != null
            ? Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                mainAxisSize: MainAxisSize.min,
                children: <Widget>[
                  HugoDraftSkillCard(
                    key: ValueKey<String>(
                      'draft-card-$botId-${state.session?.id ?? 'none'}-${draftCardData.name}',
                    ),
                    draft: draftCardData,
                    saved: state.phase == TeachPhase.saved,
                    canSave: canTeach,
                    canTest: canTestSkill && state.hasSavedSkillId,
                    onSave: controller.saveDraft,
                    onTest: controller.testDraftSkill,
                  ),
                  if (state.phase == TeachPhase.saved) ...<Widget>[
                    const SizedBox(height: 10),
                    DecoratedBox(
                      key: const Key('teach-saved-banner'),
                      decoration: BoxDecoration(
                        color: state.saveQueued
                            ? tokens.statusInfoSurface
                            : tokens.statusOkSurface,
                        borderRadius: BorderRadius.circular(tokens.radiusSm),
                        border: Border.all(
                          color: state.saveQueued
                              ? tokens.statusInfo
                              : tokens.statusOk,
                        ),
                      ),
                      child: Padding(
                        padding: const EdgeInsets.symmetric(
                          horizontal: 12,
                          vertical: 8,
                        ),
                        child: Text(
                          state.saveQueued
                              ? 'Skill queued for sync to ${state.botName ?? botId}.'
                              : 'Skill saved to ${state.botName ?? botId}.',
                          style: TextStyle(
                            fontSize: tokens.typeBodySize,
                            color: state.saveQueued
                                ? tokens.statusInfo
                                : tokens.statusOk,
                          ),
                        ),
                      ),
                    ),
                  ],
                  if (state.testRunStarted) ...<Widget>[
                    const SizedBox(height: 10),
                    DecoratedBox(
                      key: const Key('teach-test-run-banner'),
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
                          state.testResult?.output != null &&
                                  state.testResult!.output!.isNotEmpty
                              ? 'Test run started: ${state.testResult!.output}'
                              : 'Test run started in force-ask mode.',
                          style: TextStyle(
                            fontSize: tokens.typeBodySize,
                            color: tokens.inkPrimary,
                          ),
                        ),
                      ),
                    ),
                  ],
                ],
              )
            : null;

        return SingleChildScrollView(
          padding: const EdgeInsets.all(20),
          child: isWide && draftColumn != null
              ? Row(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: <Widget>[
                    Expanded(flex: 6, child: recorderColumn),
                    const SizedBox(width: 20),
                    Expanded(flex: 5, child: draftColumn),
                  ],
                )
              : Column(
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  children: <Widget>[
                    recorderColumn,
                    if (draftColumn != null) ...<Widget>[
                      const SizedBox(height: 16),
                      draftColumn,
                    ],
                  ],
                ),
        );
      },
    );
  }
}
