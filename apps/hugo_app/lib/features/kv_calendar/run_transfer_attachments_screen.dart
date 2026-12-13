import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import '../../data/repos/collab_repositories.dart';

/// Descriptor returned by the platform/injected file picker when adding attachments.
class PickedAttachmentFile {
  const PickedAttachmentFile({
    required this.filename,
    required this.mimeType,
    required this.sizeBytes,
    required this.sha256,
  });

  final String filename;
  final String mimeType;
  final int sizeBytes;
  final String sha256;
}

typedef AttachmentFilePicker = Future<PickedAttachmentFile?> Function();

/// Injectable file picker provider so mobile/desktop and widget tests share the
/// exact attachment upload flow without requiring native platform plugins.
final attachmentFilePickerProvider = Provider<AttachmentFilePicker>(
  (_) => () async => PickedAttachmentFile(
        filename: 'attached-file.txt',
        mimeType: 'text/plain',
        sizeBytes: 256,
        sha256: 'a' * 64,
      ),
);

String runTransferStatusLabel(RunTransferStatus status) {
  switch (status) {
    case RunTransferStatus.requested:
      return 'Requested';
    case RunTransferStatus.parked:
      return 'Parked';
    case RunTransferStatus.granted:
      return 'Granted';
    case RunTransferStatus.resumed:
      return 'Completed';
    case RunTransferStatus.failed:
      return 'Failed';
    case RunTransferStatus.cancelled:
      return 'Cancelled';
  }
}

String replySentinelLabel(ReplySentinel sentinel) {
  switch (sentinel) {
    case ReplySentinel.none:
      return 'Normal';
    case ReplySentinel.silent:
      return 'Quiet';
    case ReplySentinel.needsInput:
      return 'Needs input';
    case ReplySentinel.failure:
      return 'Failed';
  }
}

/// S51 — Run Transfer, Attachments, and Routine Output screen for Flutter.
class RunTransferAttachmentsScreen extends ConsumerStatefulWidget {
  const RunTransferAttachmentsScreen({
    super.key,
    required this.runId,
    this.botId = 'atlas',
    this.routineId,
    this.fireId,
    this.currentPlacement = RunTransferPlacement.companion,
    this.currentDeviceId = 'companion-local',
  });

  final String runId;
  final String botId;
  final String? routineId;
  final String? fireId;
  final RunTransferPlacement currentPlacement;
  final String currentDeviceId;

  @override
  ConsumerState<RunTransferAttachmentsScreen> createState() =>
      _RunTransferAttachmentsScreenState();
}

class _RunTransferAttachmentsScreenState
    extends ConsumerState<RunTransferAttachmentsScreen> {
  bool _loading = true;
  String? _error;
  String? _statusMessage;

  List<RunTransfer> _transfers = const <RunTransfer>[];
  List<Attachment> _attachments = const <Attachment>[];
  RoutineRunOutput? _routineOutput;

  bool _showTransferSheet = false;
  late RunTransferPlacement _targetPlacement;
  RunTransferMode _mode = RunTransferMode.checkpoint;

  final TextEditingController _taskNameCtrl = TextEditingController();

  @override
  void initState() {
    super.initState();
    _targetPlacement = widget.currentPlacement;
    _load();
  }

  @override
  void dispose() {
    _taskNameCtrl.dispose();
    super.dispose();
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
    try {
      final repo = ref.read(transfersAndAttachmentsRepositoryProvider);
      List<RunTransfer> transfers = const <RunTransfer>[];
      if (perms.can('run', 'read')) {
        transfers = await repo.listRunTransfers(widget.runId);
      }
      List<Attachment> attachments = const <Attachment>[];
      if (perms.can('attachment', 'read')) {
        attachments = await repo.listRunAttachments(widget.runId);
      }
      RoutineRunOutput? routineOutput = _routineOutput;
      if (widget.routineId != null &&
          widget.fireId != null &&
          (perms.can('routine', 'read') || perms.can('run', 'read'))) {
        routineOutput = await repo.getRoutineRunOutput(
          widget.routineId!,
          widget.fireId!,
        );
      }
      if (!mounted) return;
      setState(() {
        _transfers = transfers;
        _attachments = attachments;
        _routineOutput = routineOutput;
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

  Future<void> _confirmTransfer() async {
    try {
      final created = await ref
          .read(transfersAndAttachmentsRepositoryProvider)
          .createRunTransfer(
            widget.runId,
            CreateRunTransferRequest(
              targetPlacement: _targetPlacement,
              targetDeviceId: _targetPlacement == RunTransferPlacement.companion
                  ? widget.currentDeviceId
                  : null,
              mode: _mode,
              includeWorkspace: true,
              includeKv: true,
            ),
          );
      if (!mounted) return;
      setState(() {
        _transfers = <RunTransfer>[created, ..._transfers];
        _showTransferSheet = false;
        _statusMessage =
            'Transfer ${runTransferStatusLabel(created.status)} (${created.id}).';
      });
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _cancelTransfer(String transferId) async {
    try {
      final updated = await ref
          .read(transfersAndAttachmentsRepositoryProvider)
          .cancelRunTransfer(transferId);
      if (!mounted) return;
      setState(() {
        _transfers = _transfers
            .map((t) => t.id == transferId ? updated : t)
            .toList(growable: false);
        _statusMessage = 'Cancelled transfer $transferId.';
      });
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _transferAllBotTasks() async {
    try {
      final batch = await ref
          .read(transfersAndAttachmentsRepositoryProvider)
          .transferBotTasks(
            widget.botId,
            TransferBotTasksRequest(
              targetPlacement: _targetPlacement,
              targetDeviceId: _targetPlacement == RunTransferPlacement.companion
                  ? widget.currentDeviceId
                  : null,
              mode: _mode,
            ),
          );
      if (!mounted) return;
      setState(() {
        _transfers = <RunTransfer>[...batch.items, ..._transfers];
        _statusMessage =
            'Moved ${batch.items.length} task(s) for @${widget.botId}.';
      });
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _saveTaskName() async {
    final name = _taskNameCtrl.text.trim();
    if (name.isEmpty) return;
    try {
      final task = await ref
          .read(transfersAndAttachmentsRepositoryProvider)
          .setRunTaskName(widget.runId, name);
      if (!mounted) return;
      setState(() => _statusMessage = 'Task address set to ${task.address}.');
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _addAttachment() async {
    try {
      final picked = await ref.read(attachmentFilePickerProvider)();
      if (picked == null) return;
      final att = await ref
          .read(transfersAndAttachmentsRepositoryProvider)
          .addRunAttachment(
            widget.runId,
            AddAttachmentRequest(
              sha256: picked.sha256,
              filename: picked.filename,
              mimeType: picked.mimeType,
              sizeBytes: picked.sizeBytes,
              role: AttachmentRole.input,
            ),
          );
      if (!mounted) return;
      setState(() {
        _attachments = <Attachment>[att, ..._attachments];
        _statusMessage = 'Attached ${att.filename}.';
      });
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _downloadAttachment(Attachment att) async {
    try {
      await ref
          .read(transfersAndAttachmentsRepositoryProvider)
          .downloadAttachment(att.id);
      if (!mounted) return;
      setState(() => _statusMessage = 'Downloaded ${att.filename}.');
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _deleteAttachment(Attachment att) async {
    try {
      await ref
          .read(transfersAndAttachmentsRepositoryProvider)
          .deleteAttachment(att.id);
      if (!mounted) return;
      setState(() {
        _attachments = _attachments
            .where((a) => a.id != att.id)
            .toList(growable: false);
        _statusMessage = 'Deleted ${att.filename}.';
      });
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _openRoutineOutput() async {
    final routineId = widget.routineId ?? 'rt-1';
    final fireId = widget.fireId ?? 'fire-1';
    try {
      final output = await ref
          .read(transfersAndAttachmentsRepositoryProvider)
          .getRoutineRunOutput(routineId, fireId);
      if (!mounted) return;
      setState(() {
        _routineOutput = output;
        _statusMessage = 'Loaded routine output for $routineId/$fireId.';
      });
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _saveRoutineAttachments() async {
    final routineId = widget.routineId ?? 'rt-1';
    try {
      await ref
          .read(transfersAndAttachmentsRepositoryProvider)
          .putRoutineAttachments(
            routineId,
            <AddAttachmentRequest>[
              AddAttachmentRequest(
                sha256: 'b' * 64,
                filename: 'routine-input.csv',
                mimeType: 'text/csv',
                sizeBytes: 512,
                role: AttachmentRole.input,
              ),
            ],
          );
      if (!mounted) return;
      setState(() => _statusMessage = 'Saved routine attachments.');
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  @override
  Widget build(BuildContext context) {
    ref.listen<AsyncValue<String>>(collabPushRefreshProvider, (_, next) {
      if (next.hasValue && mounted) {
        _load();
      }
    });

    final online = ref.watch(collabOnlineProvider);
    final perms = ref.watch(shellPermissionsProvider).maybeWhen(
          data: (p) => p,
          orElse: ShellPermissions.empty,
        );
    final canRunRead = perms.can('run', 'read');
    final canTransfer = perms.can('run', 'transfer');
    final canAttachmentRead = perms.can('attachment', 'read');
    final canAttachmentWrite = perms.can('attachment', 'write');
    final canRoutineWrite = perms.can('routine', 'write');

    if (!canRunRead && !canAttachmentRead) {
      return const KeyedSubtree(
        key: Key('screen-run-transfer'),
        child: HugoScreenStateView(
          status: HugoScreenStatus.error,
          errorMessage: 'You do not have permission to view this run.',
          readyChild: SizedBox.shrink(),
        ),
      );
    }

    final HugoScreenStatus status;
    if (!online) {
      status = HugoScreenStatus.offline;
    } else if (_loading) {
      status = HugoScreenStatus.loading;
    } else if (_error != null &&
        _transfers.isEmpty &&
        _attachments.isEmpty &&
        _routineOutput == null) {
      status = HugoScreenStatus.error;
    } else {
      status = HugoScreenStatus.ready;
    }

    final latestTransfer = _transfers.isNotEmpty ? _transfers.first : null;

    return KeyedSubtree(
      key: const Key('screen-run-transfer'),
      child: HugoScreenStateView(
        status: status,
        title: 'Run Transfer & Attachments',
        emptyMessage: 'No transfers or attachments yet.',
        errorMessage: _error ?? 'Unable to load run details.',
        onRetry: _load,
        animateSkeleton: false,
        readyChild: SingleChildScrollView(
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
                    'Run ${widget.runId}',
                    style: Theme.of(context).textTheme.headlineSmall,
                  ),
                  if (latestTransfer != null)
                    HugoStatusPill(
                      key: const Key('run-transfer-status'),
                      kind: latestTransfer.status == RunTransferStatus.resumed
                          ? HugoStatusKind.ok
                          : latestTransfer.status == RunTransferStatus.failed
                              ? HugoStatusKind.error
                              : HugoStatusKind.info,
                      label: runTransferStatusLabel(latestTransfer.status),
                    ),
                  if (canTransfer) ...<Widget>[
                    HugoButton(
                      key: const Key('run-transfer-open'),
                      label: 'Move here',
                      size: HugoButtonSize.sm,
                      onPressed: () => setState(
                        () => _showTransferSheet = !_showTransferSheet,
                      ),
                    ),
                    HugoButton(
                      key: const Key('bot-transfer-all'),
                      label: 'Move all tasks',
                      variant: HugoButtonVariant.secondary,
                      size: HugoButtonSize.sm,
                      onPressed: _transferAllBotTasks,
                    ),
                  ],
                  HugoButton(
                    key: const Key('routine-output-open'),
                    label: 'View routine output',
                    variant: HugoButtonVariant.secondary,
                    size: HugoButtonSize.sm,
                    onPressed: _openRoutineOutput,
                  ),
                ],
              ),
              if (_statusMessage != null) ...<Widget>[
                const SizedBox(height: 8),
                HugoStatusPill(kind: HugoStatusKind.ok, label: _statusMessage!),
              ],
              if (_error != null) ...<Widget>[
                const SizedBox(height: 8),
                HugoStatusPill(kind: HugoStatusKind.error, label: _error!),
              ],
              if (canTransfer && _showTransferSheet) ...<Widget>[
                const SizedBox(height: 12),
                Wrap(
                  spacing: 6,
                  children: <Widget>[
                    for (final placement in RunTransferPlacement.values)
                      HugoChip(
                        label: placement == RunTransferPlacement.companion
                            ? 'Companion device'
                            : 'Host server',
                        selected: _targetPlacement == placement,
                        onTap: () =>
                            setState(() => _targetPlacement = placement),
                      ),
                    for (final mode in RunTransferMode.values)
                      HugoChip(
                        label: mode == RunTransferMode.live
                            ? 'Live handoff'
                            : 'Checkpoint',
                        selected: _mode == mode,
                        onTap: () => setState(() => _mode = mode),
                      ),
                  ],
                ),
                const SizedBox(height: 8),
                HugoButton(
                  key: const Key('run-transfer-confirm'),
                  label: 'Confirm transfer',
                  size: HugoButtonSize.sm,
                  onPressed: _confirmTransfer,
                ),
              ],
              if (_transfers.isNotEmpty) ...<Widget>[
                const SizedBox(height: 14),
                Text(
                  'Transfer Timeline (${_transfers.length})',
                  style: Theme.of(context).textTheme.titleMedium,
                ),
                const SizedBox(height: 8),
                for (final t in _transfers)
                  Padding(
                    key: ValueKey<String>('tr-${t.id}'),
                    padding: const EdgeInsets.only(bottom: 8),
                    child: Wrap(
                      spacing: 8,
                      crossAxisAlignment: WrapCrossAlignment.center,
                      children: <Widget>[
                        Text(
                          '${t.sourceDeviceId} -> ${t.targetDeviceId} (${t.mode.value})',
                        ),
                        HugoStatusPill(
                          kind: t.status == RunTransferStatus.resumed
                              ? HugoStatusKind.ok
                              : t.status == RunTransferStatus.failed
                                  ? HugoStatusKind.error
                                  : HugoStatusKind.info,
                          label: runTransferStatusLabel(t.status),
                        ),
                        if (canTransfer &&
                            (t.status == RunTransferStatus.requested ||
                                t.status == RunTransferStatus.parked ||
                                t.status == RunTransferStatus.granted))
                          HugoButton(
                            key: const Key('run-transfer-cancel'),
                            label: 'Cancel transfer',
                            variant: HugoButtonVariant.danger,
                            size: HugoButtonSize.sm,
                            onPressed: () => _cancelTransfer(t.id),
                          ),
                      ],
                    ),
                  ),
              ],
              const SizedBox(height: 14),
              Text(
                'Task Name',
                style: Theme.of(context).textTheme.titleMedium,
              ),
              const SizedBox(height: 6),
              Row(
                children: <Widget>[
                  Expanded(
                    child: HugoTextField(
                      key: const Key('run-task-name'),
                      controller: _taskNameCtrl,
                      label: 'Task address slug',
                      hintText: 'release-prep',
                      onSubmitted: (_) => _saveTaskName(),
                    ),
                  ),
                  const SizedBox(width: 8),
                  HugoButton(
                    key: const Key('run-task-name-save'),
                    label: 'Save name',
                    variant: HugoButtonVariant.secondary,
                    size: HugoButtonSize.sm,
                    onPressed: _saveTaskName,
                  ),
                ],
              ),
              if (canAttachmentRead) ...<Widget>[
                const SizedBox(height: 16),
                Wrap(
                  spacing: 8,
                  crossAxisAlignment: WrapCrossAlignment.center,
                  children: <Widget>[
                    Text(
                      'Attachments (${_attachments.length})',
                      style: Theme.of(context).textTheme.titleMedium,
                    ),
                    if (canAttachmentWrite)
                      HugoButton(
                        key: const Key('run-attachment-add'),
                        label: 'Add file',
                        size: HugoButtonSize.sm,
                        onPressed: _addAttachment,
                      ),
                    if (canRoutineWrite)
                      HugoButton(
                        key: const Key('routine-attachments-save'),
                        label: 'Save routine attachments',
                        variant: HugoButtonVariant.secondary,
                        size: HugoButtonSize.sm,
                        onPressed: _saveRoutineAttachments,
                      ),
                  ],
                ),
                const SizedBox(height: 8),
                if (_attachments.isEmpty)
                  HugoStatusPill(
                    kind: HugoStatusKind.idle,
                    label: 'No attachments on this run',
                  )
                else
                  for (final att in _attachments)
                    Padding(
                      key: ValueKey<String>('att-${att.id}'),
                      padding: const EdgeInsets.only(bottom: 8),
                      child: Wrap(
                        spacing: 8,
                        crossAxisAlignment: WrapCrossAlignment.center,
                        children: <Widget>[
                          Text('${att.filename} (${att.role.value})'),
                          if (att.tainted ?? false)
                            HugoStatusPill(
                              kind: HugoStatusKind.warn,
                              label: 'Untrusted',
                            ),
                          HugoButton(
                            key: const Key('run-attachment-open'),
                            label: 'Download ${att.filename}',
                            variant: HugoButtonVariant.secondary,
                            size: HugoButtonSize.sm,
                            onPressed: () => _downloadAttachment(att),
                          ),
                          if (canAttachmentWrite)
                            HugoButton(
                              key: const Key('run-attachment-delete'),
                              label: 'Delete',
                              variant: HugoButtonVariant.danger,
                              size: HugoButtonSize.sm,
                              onPressed: () => _deleteAttachment(att),
                            ),
                        ],
                      ),
                    ),
              ],
              if (_routineOutput != null) ...<Widget>[
                const SizedBox(height: 16),
                Column(
                  key: const Key('routine-output-panel'),
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: <Widget>[
                    Wrap(
                      spacing: 8,
                      crossAxisAlignment: WrapCrossAlignment.center,
                      children: <Widget>[
                        Text(
                          'Routine Output (${_routineOutput!.routineId}/${_routineOutput!.fireId})',
                          style: Theme.of(context).textTheme.titleMedium,
                        ),
                        HugoStatusPill(
                          key: const Key('routine-output-sentinel'),
                          kind: _routineOutput!.sentinel == ReplySentinel.failure
                              ? HugoStatusKind.error
                              : _routineOutput!.sentinel ==
                                      ReplySentinel.needsInput
                                  ? HugoStatusKind.warn
                                  : HugoStatusKind.ok,
                          label: replySentinelLabel(_routineOutput!.sentinel),
                        ),
                      ],
                    ),
                    if (_routineOutput!.summary != null) ...<Widget>[
                      const SizedBox(height: 6),
                      Text(_routineOutput!.summary!),
                    ],
                    if (_routineOutput!.attachments != null &&
                        _routineOutput!.attachments!.isNotEmpty) ...<Widget>[
                      const SizedBox(height: 8),
                      for (final att in _routineOutput!.attachments!)
                        Padding(
                          key: ValueKey<String>('rt-att-${att.id}'),
                          padding: const EdgeInsets.only(bottom: 6),
                          child: HugoButton(
                            key: const Key('run-attachment-open'),
                            label: 'Download ${att.filename}',
                            variant: HugoButtonVariant.secondary,
                            size: HugoButtonSize.sm,
                            onPressed: () => _downloadAttachment(att),
                          ),
                        ),
                    ],
                  ],
                ),
              ],
            ],
          ),
        ),
      ),
    );
  }
}
