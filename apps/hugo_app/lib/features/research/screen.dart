import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import '../../data/repos/bot_repository.dart';
import '../../data/repos/repo_result.dart';
import 'controller.dart';
import 'research_mode_chip.dart';

/// `S35 Research Gatherer` (`/research`).
///
/// Launches multi-source Research Mode bundles, inspects sub-questions, source
/// snapshots with taint indicators, confidence-scored notes, contradiction
/// cross-checks, live `research.bundle.updated` transitions, and compiles
/// Markdown / HTML / PDF deliverables (`CR-009`, `D-054`).
class ResearchScreen extends ConsumerStatefulWidget {
  const ResearchScreen({super.key});

  @override
  ConsumerState<ResearchScreen> createState() => _ResearchScreenState();
}

class _ResearchScreenState extends ConsumerState<ResearchScreen> {
  final TextEditingController _titleController = TextEditingController();
  final TextEditingController _queryController = TextEditingController();
  bool _showNewForm = false;
  bool _researchModeActive = false;

  @override
  void dispose() {
    _titleController.dispose();
    _queryController.dispose();
    super.dispose();
  }

  Future<void> _submitNewBundle(String? botId) async {
    final ok = await ref.read(researchControllerProvider.notifier).createBundle(
          botId: botId,
          title: _titleController.text,
          query: _queryController.text,
        );
    if (ok && mounted) {
      _titleController.clear();
      _queryController.clear();
      setState(() => _showNewForm = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final state = ref.watch(researchControllerProvider);
    final controller = ref.read(researchControllerProvider.notifier);
    final availableBots = ref.watch(botsSnapshotProvider).maybeWhen(
          data: (CachedSnapshot<List<Bot>> snap) => snap.data
              .where(
                (b) => b.id != null && b.id!.trim().isNotEmpty && b.deletedAt == null,
              )
              .toList(growable: false),
          orElse: () => const <Bot>[],
        );
    final perms = ref.watch(shellPermissionsProvider).maybeWhen(
          data: (ShellPermissions p) => p,
          orElse: ShellPermissions.empty,
        );
    final canWrite = perms.can('research', 'write');
    final tokens = context.hugoTokens;
    final detail = state.detail;
    final selected = state.selectedBundle;

    final effectiveBotId = state.selectedBotId ??
        (availableBots.isNotEmpty
            ? availableBots.first.id
            : (selected?.botId.isNotEmpty == true ? selected!.botId : null));

    final isActiveRun = detail != null &&
        (detail.status == ResearchStatus.decomposing ||
            detail.status == ResearchStatus.gathering ||
            detail.status == ResearchStatus.synthesizing);

    final effectiveStatus =
        (state.status == HugoScreenStatus.empty && _showNewForm)
            ? HugoScreenStatus.ready
            : state.status;

    return HugoScreenStateView(
      status: effectiveStatus,
      title: 'Research Gatherer',
      emptyMessage:
          'No Research Mode bundles yet. Launch a deep multi-source investigation to inspect citations and contradictions.',
      errorMessage:
          state.errorMessage ?? 'Unable to load Research Gatherer bundles.',
      offlineMessage:
          'Offline — showing cached research bundles and snapshots.',
      onRetry: controller.load,
      animateSkeleton: false,
      emptyAction: canWrite
          ? HugoButton(
              key: const ValueKey<String>('research-new-btn'),
              label: 'New research run',
              onPressed: () => setState(() => _showNewForm = true),
            )
          : null,
      readyChild: SingleChildScrollView(
        key: const ValueKey<String>('research-page'),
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
                        'Research Gatherer',
                        style: Theme.of(context).textTheme.headlineSmall,
                      ),
                      const SizedBox(height: 4),
                      Text(
                        'Decompose complex topics, audit source snapshots and contradictions, and export Markdown, HTML, or PDF deliverables.',
                        style: TextStyle(
                          fontSize: tokens.typeBodySize,
                          color: tokens.inkSecondary,
                        ),
                      ),
                    ],
                  ),
                ),
                Wrap(
                  spacing: 8,
                  runSpacing: 8,
                  children: <Widget>[
                    ResearchModeLaunchChip(
                      active: _researchModeActive,
                      enabled: canWrite,
                      onToggle: (bool next) =>
                          setState(() => _researchModeActive = next),
                    ),
                    if (canWrite)
                      HugoButton(
                        key: const ValueKey<String>('research-new-btn'),
                        label: _showNewForm ? 'Close form' : 'New research run',
                        leadingIcon: Icons.add,
                        onPressed: () =>
                            setState(() => _showNewForm = !_showNewForm),
                      ),
                  ],
                ),
              ],
            ),
            if (state.errorMessage != null) ...<Widget>[
              const SizedBox(height: 12),
              _ResearchCallout(
                key: const ValueKey<String>('research-error-banner'),
                kind: HugoStatusKind.error,
                label: 'Error',
                message: state.errorMessage!,
              ),
            ],
            if (state.statusMessage != null) ...<Widget>[
              const SizedBox(height: 12),
              _ResearchCallout(
                key: const ValueKey<String>('research-status-banner'),
                kind: HugoStatusKind.ok,
                label: 'Status',
                message: state.statusMessage!,
              ),
            ],
            if (_showNewForm && canWrite) ...<Widget>[
              const SizedBox(height: 14),
              DecoratedBox(
                key: const ValueKey<String>('research-new-form'),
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
                      Text(
                        'Launch Research Mode Bundle',
                        style: Theme.of(context).textTheme.titleMedium,
                      ),
                      const SizedBox(height: 10),
                      if (availableBots.isNotEmpty) ...<Widget>[
                        Text(
                          'Target Bot',
                          style: TextStyle(
                            fontSize: tokens.typeCaptionSize,
                            color: tokens.inkSecondary,
                          ),
                        ),
                        const SizedBox(height: 6),
                        Wrap(
                          spacing: 6,
                          runSpacing: 6,
                          children: <Widget>[
                            for (final bot in availableBots)
                              HugoChip(
                                key: ValueKey<String>(
                                  'research-bot-pick-${bot.id}',
                                ),
                                label: bot.name ?? bot.id ?? 'Bot',
                                selected: effectiveBotId == bot.id,
                                onTap: () =>
                                    controller.setSelectedBotId(bot.id),
                              ),
                          ],
                        ),
                        const SizedBox(height: 10),
                      ] else if (effectiveBotId == null) ...<Widget>[
                        Text(
                          'No active bots available in this tenant. Create a bot before launching Research Mode.',
                          style: TextStyle(
                            fontSize: tokens.typeCaptionSize,
                            color: tokens.statusWarn,
                          ),
                        ),
                        const SizedBox(height: 10),
                      ],
                      HugoTextField(
                        key: const ValueKey<String>('research-title-input'),
                        controller: _titleController,
                        label: 'Bundle title',
                        hintText: 'Q4 Vendor Security Comparison',
                      ),
                      const SizedBox(height: 10),
                      HugoTextField(
                        key: const ValueKey<String>('research-query-input'),
                        controller: _queryController,
                        label: 'Research query',
                        hintText:
                            'Compare SOC2 controls, encryption defaults, and pricing tiers',
                        maxLines: 3,
                      ),
                      const SizedBox(height: 12),
                      HugoButton(
                        key: const ValueKey<String>('research-launch-submit'),
                        label: 'Start Gatherer',
                        loading: state.isMutating,
                        onPressed: (state.isMutating ||
                                effectiveBotId == null ||
                                effectiveBotId.isEmpty)
                            ? null
                            : () => _submitNewBundle(effectiveBotId),
                      ),
                    ],
                  ),
                ),
              ),
            ],
            const SizedBox(height: 16),
            Text(
              'Research Bundles (${state.bundles.length})',
              style: Theme.of(context).textTheme.titleMedium,
            ),
            const SizedBox(height: 8),
            for (final bundle in state.bundles) ...<Widget>[
              HugoListRow(
                key: ValueKey<String>('research-bundle-row-${bundle.id}'),
                title: bundle.title,
                subtitle:
                    '${bundle.subQuestions.length} sub-questions · '
                    '${bundle.sourceCount ?? 0} sources · '
                    '${bundle.contradictions.length} contradictions',
                selected: selected?.id == bundle.id,
                trailing: HugoStatusPill(
                  kind: _statusKind(bundle.status),
                  label: _statusLabel(bundle.status),
                ),
                onTap: () => controller.loadDetail(bundle.id),
              ),
              const SizedBox(height: 8),
            ],
            if (detail != null) ...<Widget>[
              const SizedBox(height: 16),
              DecoratedBox(
                key: const ValueKey<String>('research-detail-panel'),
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
                              detail.title,
                              style: Theme.of(context).textTheme.titleMedium,
                            ),
                          ),
                          HugoStatusPill(
                            kind: _statusKind(detail.status),
                            label: _statusLabel(detail.status),
                          ),
                        ],
                      ),
                      const SizedBox(height: 6),
                      Text(
                        detail.query,
                        style: TextStyle(
                          fontSize: tokens.typeBodySize,
                          color: tokens.inkSecondary,
                        ),
                      ),
                      const SizedBox(height: 12),
                      Wrap(
                        spacing: 8,
                        runSpacing: 8,
                        children: <Widget>[
                          HugoButton(
                            key: const ValueKey<String>('research-export-md'),
                            label: 'Export Markdown',
                            variant: HugoButtonVariant.secondary,
                            onPressed: state.isMutating
                                ? null
                                : () => controller.exportArtifact(
                                      detail.id,
                                      ResearchArtifactFormat.md,
                                    ),
                          ),
                          HugoButton(
                            key: const ValueKey<String>('research-export-html'),
                            label: 'Export HTML',
                            variant: HugoButtonVariant.secondary,
                            onPressed: state.isMutating
                                ? null
                                : () => controller.exportArtifact(
                                      detail.id,
                                      ResearchArtifactFormat.html,
                                    ),
                          ),
                          HugoButton(
                            key: const ValueKey<String>('research-export-pdf'),
                            label: 'Export PDF',
                            variant: HugoButtonVariant.secondary,
                            onPressed: state.isMutating
                                ? null
                                : () => controller.exportArtifact(
                                      detail.id,
                                      ResearchArtifactFormat.pdf,
                                    ),
                          ),
                          if (canWrite && isActiveRun)
                            HugoButton(
                              key: const ValueKey<String>(
                                'research-cancel-btn',
                              ),
                              label: 'Cancel run',
                              variant: HugoButtonVariant.danger,
                              onPressed: state.isMutating
                                  ? null
                                  : () => controller.cancelBundle(detail.id),
                            ),
                        ],
                      ),
                      if (state.lastExportFormat != null) ...<Widget>[
                        const SizedBox(height: 10),
                        _ResearchCallout(
                          key: const ValueKey<String>('research-export-preview'),
                          kind: HugoStatusKind.info,
                          label: state.lastExportFormat!.value.toUpperCase(),
                          message: state.lastExportContent?.isNotEmpty == true
                              ? state.lastExportContent!
                              : 'Compiled ${state.lastExportFormat!.value.toUpperCase()} deliverable ready.',
                        ),
                      ],
                      const SizedBox(height: 14),
                      Text(
                        'Sub-Questions (${detail.subQuestions.length})',
                        style: Theme.of(context).textTheme.titleSmall,
                      ),
                      const SizedBox(height: 6),
                      for (var i = 0; i < detail.subQuestions.length; i++)
                        Padding(
                          padding: const EdgeInsets.only(bottom: 4),
                          child: Text(
                            '${i + 1}. ${detail.subQuestions[i]}',
                            style: TextStyle(
                              fontSize: tokens.typeBodySize,
                              color: tokens.inkPrimary,
                            ),
                          ),
                        ),
                      const SizedBox(height: 14),
                      Text(
                        'Sources & Snapshots (${detail.sources.length})',
                        style: Theme.of(context).textTheme.titleSmall,
                      ),
                      const SizedBox(height: 6),
                      for (final src in detail.sources) ...<Widget>[
                        HugoListRow(
                          key: ValueKey<String>('research-source-${src.id}'),
                          title: src.title ?? src.uri,
                          subtitle:
                              '${src.sourceKind.value} · ${src.uri} · '
                              'snapshot: ${src.snapshotBlobSha ?? "pending"}',
                          trailing: HugoStatusPill(
                            kind: src.tainted
                                ? HugoStatusKind.warn
                                : HugoStatusKind.ok,
                            label: src.tainted ? 'Untrusted' : 'Verified',
                          ),
                        ),
                        const SizedBox(height: 6),
                      ],
                      const SizedBox(height: 14),
                      Text(
                        'Citations & Notes (${detail.notes.length})',
                        style: Theme.of(context).textTheme.titleSmall,
                      ),
                      const SizedBox(height: 6),
                      for (final note in detail.notes) ...<Widget>[
                        HugoListRow(
                          key: ValueKey<String>('research-note-${note.id}'),
                          title: note.claim,
                          subtitle: note.excerpt,
                          trailing: HugoStatusPill(
                            kind: _confidenceKind(note.confidence),
                            label: 'Confidence: ${note.confidence.value}',
                          ),
                        ),
                        const SizedBox(height: 6),
                      ],
                      const SizedBox(height: 14),
                      Text(
                        'Contradiction Cross-Checks (${detail.contradictions.length})',
                        style: Theme.of(context).textTheme.titleSmall,
                      ),
                      const SizedBox(height: 6),
                      if (detail.contradictions.isEmpty)
                        Text(
                          'No contradictions detected across verified sources.',
                          style: TextStyle(
                            fontSize: tokens.typeCaptionSize,
                            color: tokens.inkSecondary,
                          ),
                        )
                      else
                        for (final c in detail.contradictions) ...<Widget>[
                          _ResearchCallout(
                            kind: HugoStatusKind.warn,
                            label: 'Contradiction',
                            message:
                                '${c.topic}: "${c.claimA}" (${c.sourceA}) vs "${c.claimB}" (${c.sourceB})'
                                '${c.resolution != null ? " — Resolution: ${c.resolution}" : ""}',
                          ),
                          const SizedBox(height: 6),
                        ],
                    ],
                  ),
                ),
              ),
            ],
          ],
        ),
      ),
    );
  }

  static HugoStatusKind _statusKind(ResearchStatus status) => switch (status) {
        ResearchStatus.done => HugoStatusKind.ok,
        ResearchStatus.decomposing ||
        ResearchStatus.gathering ||
        ResearchStatus.synthesizing =>
          HugoStatusKind.info,
        ResearchStatus.failed => HugoStatusKind.error,
      };

  static String _statusLabel(ResearchStatus status) => switch (status) {
        ResearchStatus.decomposing => 'Decomposing',
        ResearchStatus.gathering => 'Gathering',
        ResearchStatus.synthesizing => 'Synthesizing',
        ResearchStatus.done => 'Done',
        ResearchStatus.failed => 'Failed',
      };

  static HugoStatusKind _confidenceKind(ResearchNoteConfidence c) =>
      switch (c) {
        ResearchNoteConfidence.high => HugoStatusKind.ok,
        ResearchNoteConfidence.medium => HugoStatusKind.info,
        ResearchNoteConfidence.low => HugoStatusKind.warn,
      };
}

class _ResearchCallout extends StatelessWidget {
  const _ResearchCallout({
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
            HugoStatusPill(kind: kind, label: label),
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
