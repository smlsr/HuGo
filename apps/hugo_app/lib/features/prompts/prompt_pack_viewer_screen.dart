import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import '../../data/repos/collab_repositories.dart';

/// Run Prompt Pack Viewer (`CAP-COLLAB-UI-05` / S46 inspector for Flutter).
class PromptPackViewerScreen extends ConsumerStatefulWidget {
  const PromptPackViewerScreen({
    super.key,
    required this.runId,
  });

  final String runId;

  @override
  ConsumerState<PromptPackViewerScreen> createState() =>
      _PromptPackViewerScreenState();
}

class _PromptPackViewerScreenState
    extends ConsumerState<PromptPackViewerScreen> {
  bool _loading = true;
  String? _error;
  RunPromptPack? _pack;
  bool _expanded = true;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    setState(() {
      _loading = true;
      _error = null;
    });
    ShellPermissions perms;
    try {
      perms = await ref.read(shellPermissionsProvider.future);
    } catch (_) {
      perms = ShellPermissions.empty();
    }
    if (!mounted) return;
    if (!perms.can('run', 'read')) {
      setState(() => _loading = false);
      return;
    }
    try {
      final pack = await ref
          .read(promptsRepositoryProvider)
          .getRunPromptPack(widget.runId);
      if (!mounted) return;
      setState(() {
        _pack = pack;
        _loading = false;
      });
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _error = e.toString();
        _loading = false;
      });
    }
  }

  @override
  Widget build(BuildContext context) {
    final online = ref.watch(collabOnlineProvider);
    final permsAsync = ref.watch(shellPermissionsProvider);
    if (permsAsync.isLoading) {
      return const KeyedSubtree(
        key: Key('screen-prompt-pack'),
        child: HugoScreenStateView(
          status: HugoScreenStatus.loading,
          title: 'Run Prompt Pack',
          animateSkeleton: false,
          readyChild: SizedBox.shrink(),
        ),
      );
    }
    final perms = permsAsync.maybeWhen(
      data: (p) => p,
      orElse: ShellPermissions.empty,
    );
    final canRead = perms.can('run', 'read');

    if (!canRead) {
      return const KeyedSubtree(
        key: Key('screen-prompt-pack'),
        child: HugoScreenStateView(
          status: HugoScreenStatus.error,
          errorMessage: 'You do not have permission to view this prompt pack.',
          readyChild: SizedBox.shrink(),
        ),
      );
    }

    final HugoScreenStatus status;
    if (!online && _pack == null) {
      status = HugoScreenStatus.offline;
    } else if (_loading) {
      status = HugoScreenStatus.loading;
    } else if (_error != null && _pack == null) {
      status = HugoScreenStatus.error;
    } else if (_pack == null) {
      status = HugoScreenStatus.empty;
    } else {
      status = online ? HugoScreenStatus.ready : HugoScreenStatus.offline;
    }

    final pack = _pack;

    return KeyedSubtree(
      key: const Key('screen-prompt-pack'),
      child: HugoScreenStateView(
        status: status,
        title: 'Run Prompt Pack',
        emptyMessage: 'No prompt pack recorded for this run.',
        errorMessage: _error ?? 'Unable to load prompt pack.',
        onRetry: _load,
        animateSkeleton: false,
        readyChild: pack == null
            ? const SizedBox.shrink()
            : SingleChildScrollView(
                padding: const EdgeInsets.all(16),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: <Widget>[
                    Wrap(
                      spacing: 8,
                      runSpacing: 8,
                      crossAxisAlignment: WrapCrossAlignment.center,
                      children: <Widget>[
                        Text(
                          'Prompt Pack · ${pack.runId}',
                          style: Theme.of(context).textTheme.headlineSmall,
                        ),
                        HugoStatusPill(
                          key: const Key('prompt-pack-sha'),
                          kind: HugoStatusKind.info,
                          label: pack.packSha,
                        ),
                        if (pack.timezone != null)
                          HugoStatusPill(
                            kind: HugoStatusKind.idle,
                            label: pack.timezone!,
                          ),
                        HugoButton(
                          key: const Key('prompt-pack-open'),
                          label: _expanded ? 'Hide slots' : 'Inspect slots',
                          variant: HugoButtonVariant.secondary,
                          size: HugoButtonSize.sm,
                          onPressed: () =>
                              setState(() => _expanded = !_expanded),
                        ),
                      ],
                    ),
                    if (pack.stages != null && pack.stages!.isNotEmpty) ...<Widget>[
                      const SizedBox(height: 14),
                      Text(
                        'Pipeline Stages',
                        style: Theme.of(context).textTheme.titleMedium,
                      ),
                      const SizedBox(height: 6),
                      Wrap(
                        spacing: 6,
                        runSpacing: 6,
                        children: <Widget>[
                          for (final stage in pack.stages!)
                            HugoStatusPill(
                              kind: stage.outcome == PipelineOutcome.ok
                                  ? HugoStatusKind.ok
                                  : HugoStatusKind.warn,
                              label:
                                  '${stage.stage.value}: ${stage.outcome.value}${stage.latencyMs != null ? ' (${stage.latencyMs}ms)' : ''}',
                            ),
                        ],
                      ),
                    ],
                    if (pack.sideCalls != null &&
                        pack.sideCalls!.isNotEmpty) ...<Widget>[
                      const SizedBox(height: 14),
                      Text(
                        'Side Calls',
                        style: Theme.of(context).textTheme.titleMedium,
                      ),
                      const SizedBox(height: 6),
                      for (final sc in pack.sideCalls!)
                        Padding(
                          padding: const EdgeInsets.only(bottom: 4),
                          child: Text(
                            '${sc.slotId} · ${sc.modelRef ?? 'default'} · ${sc.outcome.value}',
                          ),
                        ),
                    ],
                    if (_expanded) ...<Widget>[
                      const SizedBox(height: 14),
                      Text(
                        'Prompt Blocks (${pack.blocks.length})',
                        style: Theme.of(context).textTheme.titleMedium,
                      ),
                      const SizedBox(height: 8),
                      for (final block in pack.blocks)
                        Padding(
                          key: ValueKey<String>('block-${block.slotId}'),
                          padding: const EdgeInsets.only(bottom: 10),
                          child: Column(
                            crossAxisAlignment: CrossAxisAlignment.start,
                            children: <Widget>[
                              Wrap(
                                spacing: 6,
                                crossAxisAlignment: WrapCrossAlignment.center,
                                children: <Widget>[
                                  Text(
                                    block.slotId,
                                    style: Theme.of(context).textTheme.labelLarge,
                                  ),
                                  HugoStatusPill(
                                    kind: HugoStatusKind.info,
                                    label: block.placement.value,
                                  ),
                                  if (block.truncated ?? false)
                                    HugoStatusPill(
                                      kind: HugoStatusKind.warn,
                                      label: 'Truncated',
                                    ),
                                  if (block.checksum != null)
                                    HugoStatusPill(
                                      kind: HugoStatusKind.idle,
                                      label: block.checksum!,
                                    ),
                                ],
                              ),
                              if (block.text != null) ...<Widget>[
                                const SizedBox(height: 4),
                                Text(block.text!),
                              ],
                            ],
                          ),
                        ),
                    ],
                  ],
                ),
              ),
      ),
    );
  }
}
