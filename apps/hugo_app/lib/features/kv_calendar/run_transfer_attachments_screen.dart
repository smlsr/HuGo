import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import '../../data/repos/collab_repositories.dart';

const int _maxStandingAttachments = 20;

enum _TransferScope { run, bot }

String runTransferStatusLabel(RunTransferStatus status) {
  switch (status) {
    case RunTransferStatus.requested:
      return 'Requested';
    case RunTransferStatus.parked:
      return 'Parked';
    case RunTransferStatus.granted:
      return 'Granted';
    case RunTransferStatus.resumed:
      return 'Resumed';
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
    this.runId,
    this.botId,
    this.routineId,
    this.fireId,
    this.currentPlacement = RunTransferPlacement.companion,
    this.currentDeviceId,
  });

  final String? runId;
  final String? botId;
  final String? routineId;
  final String? fireId;
  final RunTransferPlacement currentPlacement;
  final String? currentDeviceId;

  @override
  ConsumerState<RunTransferAttachmentsScreen> createState() =>
      _RunTransferAttachmentsScreenState();
}

class _RunTransferAttachmentsScreenState
    extends ConsumerState<RunTransferAttachmentsScreen> {
  bool _loading = true;
  String? _error;
  String? _statusMessage;

  String? _resolvedBotId;
  List<RunTransfer> _transfers = const <RunTransfer>[];
  List<Attachment> _attachments = const <Attachment>[];
  List<Attachment> _standingAttachments = const <Attachment>[];
  RoutineRunOutput? _routineOutput;

  bool _showTransferSheet = false;
  _TransferScope _transferScope = _TransferScope.run;
  late RunTransferPlacement _targetPlacement;
  RunTransferMode _mode = RunTransferMode.checkpoint;
  int _loadGen = 0;

  final TextEditingController _taskNameCtrl = TextEditingController();
  final TextEditingController _targetDeviceIdCtrl = TextEditingController();

  String? get _effectiveRunId {
    final direct = widget.runId;
    if (direct != null && direct.isNotEmpty) return direct;
    final fromRoutine = _routineOutput?.runId;
    if (fromRoutine != null && fromRoutine.isNotEmpty) return fromRoutine;
    return null;
  }

  String? get _effectiveBotId {
    final direct = widget.botId;
    if (direct != null && direct.isNotEmpty) return direct;
    return _resolvedBotId;
  }

  bool get _hasRoutineTarget =>
      widget.routineId != null &&
      widget.routineId!.isNotEmpty &&
      widget.fireId != null &&
      widget.fireId!.isNotEmpty;

  @override
  void initState() {
    super.initState();
    _targetPlacement = widget.currentPlacement;
    _resolvedBotId = widget.botId;
    _targetDeviceIdCtrl.text = widget.currentDeviceId ?? '';
    _load();
  }

  @override
  void didUpdateWidget(covariant RunTransferAttachmentsScreen oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.runId == widget.runId &&
        oldWidget.botId == widget.botId &&
        oldWidget.routineId == widget.routineId &&
        oldWidget.fireId == widget.fireId) {
      return;
    }
    _loadGen++;
    _routineOutput = null;
    _resolvedBotId = widget.botId;
    _transfers = const <RunTransfer>[];
    _attachments = const <Attachment>[];
    _standingAttachments = const <Attachment>[];
    _showTransferSheet = false;
    _statusMessage = null;
    _error = null;
    _load();
  }

  @override
  void dispose() {
    _taskNameCtrl.dispose();
    _targetDeviceIdCtrl.dispose();
    super.dispose();
  }

  Future<void> _load({bool background = false}) async {
    final gen = _loadGen;
    if (!background) {
      setState(() {
        _loading = true;
        _error = null;
      });
    }
    ShellPermissions perms;
    try {
      perms = await ref.read(shellPermissionsProvider.future);
    } catch (_) {
      perms = ShellPermissions.empty();
    }
    if (!mounted || gen != _loadGen) return;
    final canRunRead = perms.can('run', 'read');
    final canAttachmentRead = perms.can('attachment', 'read');
    if (!canRunRead && !canAttachmentRead) {
      if (!background) {
        setState(() => _loading = false);
      }
      return;
    }

    try {
      final repo = ref.read(transfersAndAttachmentsRepositoryProvider);

      RoutineRunOutput? routineOutput = _routineOutput;
      if (_hasRoutineTarget && canAttachmentRead) {
        routineOutput = await repo.getRoutineRunOutput(
          widget.routineId!,
          widget.fireId!,
        );
        if (!mounted || gen != _loadGen) return;
      }

      List<Attachment> standingAttachments = _standingAttachments;
      if (widget.routineId != null &&
          widget.routineId!.isNotEmpty &&
          canAttachmentRead) {
        standingAttachments =
            await repo.listRoutineAttachments(widget.routineId!);
        if (!mounted || gen != _loadGen) return;
      }

      final effectiveRunId = (widget.runId != null && widget.runId!.isNotEmpty)
          ? widget.runId
          : (routineOutput?.runId != null && routineOutput!.runId!.isNotEmpty
              ? routineOutput.runId
              : null);

      String? botId = widget.botId;
      List<RunTransfer> transfers = const <RunTransfer>[];
      List<Attachment> attachments = const <Attachment>[];

      if (effectiveRunId != null) {
        if (canRunRead) {
          if (botId == null || botId.isEmpty) {
            final run = await repo.getRun(effectiveRunId);
            if (!mounted || gen != _loadGen) return;
            if (run.botId != null && run.botId!.isNotEmpty) {
              botId = run.botId;
            }
          }
          transfers = await repo.listRunTransfers(effectiveRunId);
          if (!mounted || gen != _loadGen) return;
        }
        if (canAttachmentRead) {
          attachments = await repo.listRunAttachments(effectiveRunId);
          if (!mounted || gen != _loadGen) return;
        }
      }

      if (!mounted || gen != _loadGen) return;
      setState(() {
        _routineOutput = routineOutput;
        _standingAttachments = standingAttachments;
        _resolvedBotId = botId;
        _transfers = transfers;
        _attachments = attachments;
        _loading = false;
      });
    } catch (e) {
      if (!mounted || gen != _loadGen) return;
      setState(() {
        _error = e.toString();
        _loading = false;
      });
    }
  }

  String? _validatedTargetDeviceId() {
    if (_targetPlacement != RunTransferPlacement.companion) {
      return null;
    }
    final id = _targetDeviceIdCtrl.text.trim();
    if (!isUlid(id)) {
      return null;
    }
    return id;
  }

  bool get _canSubmitTransfer =>
      _targetPlacement == RunTransferPlacement.host ||
      isUlid(_targetDeviceIdCtrl.text.trim());

  Future<void> _confirmTransfer() async {
    final runId = _effectiveRunId;
    if (runId == null) return;
    final targetDeviceId = _validatedTargetDeviceId();
    if (_targetPlacement == RunTransferPlacement.companion &&
        targetDeviceId == null) {
      setState(() {
        _error = 'Enter a valid target device ULID for companion transfers.';
      });
      return;
    }
    try {
      final created = await ref
          .read(transfersAndAttachmentsRepositoryProvider)
          .createRunTransfer(
            runId,
            CreateRunTransferRequest(
              targetPlacement: _targetPlacement,
              targetDeviceId: targetDeviceId,
              mode: _mode,
              includeWorkspace: true,
              includeKv: true,
            ),
          );
      if (!mounted) return;
      setState(() {
        _transfers = <RunTransfer>[created, ..._transfers];
        _showTransferSheet = false;
        _error = null;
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
        _error = null;
        _statusMessage = 'Cancelled transfer $transferId.';
      });
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _transferAllBotTasks() async {
    final botId = _effectiveBotId;
    if (botId == null || botId.isEmpty) return;
    final targetDeviceId = _validatedTargetDeviceId();
    if (_targetPlacement == RunTransferPlacement.companion &&
        targetDeviceId == null) {
      setState(() {
        _error = 'Enter a valid target device ULID for companion transfers.';
      });
      return;
    }
    try {
      final batch = await ref
          .read(transfersAndAttachmentsRepositoryProvider)
          .transferBotTasks(
            botId,
            TransferBotTasksRequest(
              targetPlacement: _targetPlacement,
              targetDeviceId: targetDeviceId,
              mode: _mode,
            ),
          );
      if (!mounted) return;
      setState(() {
        _transfers = <RunTransfer>[...batch.items, ..._transfers];
        _showTransferSheet = false;
        _error = null;
        _statusMessage = 'Moved ${batch.items.length} task(s).';
      });
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _saveTaskName() async {
    final runId = _effectiveRunId;
    final name = _taskNameCtrl.text.trim();
    if (runId == null || name.isEmpty) return;
    try {
      final task = await ref
          .read(transfersAndAttachmentsRepositoryProvider)
          .setRunTaskName(runId, name);
      if (!mounted) return;
      setState(() {
        _error = null;
        _statusMessage = 'Task address set to ${task.address}.';
      });
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _addAttachment() async {
    final runId = _effectiveRunId;
    if (runId == null) return;
    try {
      final picked = await ref.read(collabFilePickerProvider)(context);
      if (picked == null || !mounted) return;
      final uploaded = await ref
          .read(collabBlobsRepositoryProvider)
          .uploadPickedFile(picked);
      final att = await ref
          .read(transfersAndAttachmentsRepositoryProvider)
          .addRunAttachment(
            runId,
            AddAttachmentRequest(
              sha256: uploaded.sha256,
              filename: uploaded.filename,
              mimeType: uploaded.mimeType,
              sizeBytes: uploaded.sizeBytes,
              role: AttachmentRole.input,
            ),
          );
      if (!mounted) return;
      setState(() {
        _attachments = <Attachment>[att, ..._attachments];
        _error = null;
        _statusMessage = 'Attached ${att.filename}.';
      });
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _downloadAttachment(Attachment att) async {
    try {
      final bytes = await ref
          .read(transfersAndAttachmentsRepositoryProvider)
          .downloadAttachment(att.id);
      if (!mounted) return;
      await ref.read(collabFileSaverProvider)(context, att.filename, bytes);
      if (!mounted) return;
      setState(() {
        _error = null;
        _statusMessage = 'Downloaded ${att.filename}.';
      });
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
        _error = null;
        _statusMessage = 'Deleted ${att.filename}.';
      });
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _openRoutineOutput() async {
    if (!_hasRoutineTarget) return;
    try {
      final output = await ref
          .read(transfersAndAttachmentsRepositoryProvider)
          .getRoutineRunOutput(widget.routineId!, widget.fireId!);
      if (!mounted) return;
      setState(() {
        _routineOutput = output;
        _error = null;
        _statusMessage =
            'Loaded routine output for ${widget.routineId}/${widget.fireId}.';
      });
      await _load(background: true);
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  List<AddAttachmentRequest> _standingToRequests(List<Attachment> items) =>
      items
          .map(
            (a) => AddAttachmentRequest(
              sha256: a.sha256,
              filename: a.filename,
              mimeType: a.mimeType,
              sizeBytes: a.sizeBytes,
              role: a.role,
              label: a.label,
            ),
          )
          .toList(growable: false);

  Future<void> _addRoutineStandingAttachment() async {
    final routineId = widget.routineId;
    if (routineId == null || routineId.isEmpty) return;
    try {
      final picked = await ref.read(collabFilePickerProvider)(context);
      if (picked == null || !mounted) return;
      final repo = ref.read(transfersAndAttachmentsRepositoryProvider);
      final existing = await repo.listRoutineAttachments(routineId);
      if (existing.length >= _maxStandingAttachments) {
        if (!mounted) return;
        setState(() {
          _error =
              'Maximum of $_maxStandingAttachments standing files reached.';
        });
        return;
      }
      final uploaded = await ref
          .read(collabBlobsRepositoryProvider)
          .uploadPickedFile(picked);
      final merged = <AddAttachmentRequest>[
        ..._standingToRequests(existing),
        AddAttachmentRequest(
          sha256: uploaded.sha256,
          filename: uploaded.filename,
          mimeType: uploaded.mimeType,
          sizeBytes: uploaded.sizeBytes,
          role: AttachmentRole.input,
        ),
      ];
      final updated = await repo.putRoutineAttachments(routineId, merged);
      if (!mounted) return;
      setState(() {
        _standingAttachments = updated;
        _error = null;
        _statusMessage = 'Saved routine attachments (${updated.length}).';
      });
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _removeRoutineStandingAttachment(Attachment att) async {
    final routineId = widget.routineId;
    if (routineId == null || routineId.isEmpty) return;
    try {
      final repo = ref.read(transfersAndAttachmentsRepositoryProvider);
      final remaining = _standingAttachments
          .where((a) => a.id != att.id)
          .toList(growable: false);
      final updated = await repo.putRoutineAttachments(
        routineId,
        _standingToRequests(remaining),
      );
      if (!mounted) return;
      setState(() {
        _standingAttachments = updated;
        _error = null;
        _statusMessage = 'Removed standing attachment ${att.filename}.';
      });
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  @override
  Widget build(BuildContext context) {
    ref.listen<AsyncValue<CollabPushEvent>>(collabPushRefreshProvider, (_, next) {
      if (next.hasValue && mounted) {
        _load(background: true);
      }
    });

    final online = ref.watch(collabOnlineProvider);
    final permsAsync = ref.watch(shellPermissionsProvider);
    if (permsAsync.isLoading) {
      return const KeyedSubtree(
        key: Key('screen-run-transfer'),
        child: HugoScreenStateView(
          status: HugoScreenStatus.loading,
          title: 'Run Transfer & Attachments',
          animateSkeleton: false,
          readyChild: SizedBox.shrink(),
        ),
      );
    }
    final perms = permsAsync.maybeWhen(
      data: (p) => p,
      orElse: ShellPermissions.empty,
    );
    final canRunRead = perms.can('run', 'read');
    final canRunWrite = perms.can('run', 'write');
    final canTransfer = perms.can('run', 'transfer');
    final canAttachmentRead = perms.can('attachment', 'read');
    final canAttachmentWrite =
        perms.can('attachment', 'write') && perms.can('blob', 'write');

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
        _routineOutput == null &&
        _standingAttachments.isEmpty) {
      status = HugoScreenStatus.error;
    } else {
      status = HugoScreenStatus.ready;
    }

    final effectiveRunId = _effectiveRunId;
    final effectiveBotId = _effectiveBotId;
    final latestTransfer = _transfers.isNotEmpty ? _transfers.first : null;
    final headerTitle = effectiveRunId != null
        ? 'Run $effectiveRunId'
        : _hasRoutineTarget
            ? 'Routine Output · ${widget.routineId}/${widget.fireId}'
            : 'Run Transfer & Attachments';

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
                    headerTitle,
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
                  if (canTransfer && effectiveRunId != null)
                    HugoButton(
                      key: const Key('run-transfer-open'),
                      label: 'Move here',
                      size: HugoButtonSize.sm,
                      onPressed: () => setState(() {
                        final open = !(_showTransferSheet &&
                            _transferScope == _TransferScope.run);
                        _transferScope = _TransferScope.run;
                        _showTransferSheet = open;
                      }),
                    ),
                  if (canTransfer &&
                      effectiveBotId != null &&
                      effectiveBotId.isNotEmpty)
                    HugoButton(
                      key: const Key('bot-transfer-all'),
                      label: 'Move all tasks',
                      variant: HugoButtonVariant.secondary,
                      size: HugoButtonSize.sm,
                      onPressed: () => setState(() {
                        final open = !(_showTransferSheet &&
                            _transferScope == _TransferScope.bot);
                        _transferScope = _TransferScope.bot;
                        _showTransferSheet = open;
                      }),
                    ),
                  if (_hasRoutineTarget && canAttachmentRead)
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
              if (_hasRoutineTarget &&
                  _routineOutput != null &&
                  effectiveRunId == null) ...<Widget>[
                const SizedBox(height: 10),
                HugoStatusPill(
                  key: const Key('routine-output-no-run'),
                  kind: HugoStatusKind.idle,
                  label: 'No run for this fire',
                ),
              ],
              if (canTransfer &&
                  _showTransferSheet &&
                  (_transferScope == _TransferScope.run
                      ? effectiveRunId != null
                      : (effectiveBotId?.isNotEmpty ?? false))) ...<Widget>[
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
                if (_targetPlacement == RunTransferPlacement.companion) ...<Widget>[
                  const SizedBox(height: 8),
                  HugoTextField(
                    key: const Key('run-transfer-device-id'),
                    controller: _targetDeviceIdCtrl,
                    label: 'Target device ULID',
                    hintText: '01J0SEED000000000000DEV001',
                    onChanged: (_) => setState(() {}),
                  ),
                ],
                const SizedBox(height: 8),
                Wrap(
                  spacing: 8,
                  runSpacing: 8,
                  crossAxisAlignment: WrapCrossAlignment.center,
                  children: <Widget>[
                    HugoButton(
                      key: const Key('run-transfer-confirm'),
                      label: _transferScope == _TransferScope.bot
                          ? 'Confirm move all tasks'
                          : 'Confirm transfer',
                      size: HugoButtonSize.sm,
                      onPressed: _canSubmitTransfer
                          ? (_transferScope == _TransferScope.bot
                              ? _transferAllBotTasks
                              : _confirmTransfer)
                          : null,
                    ),
                    TextButton(
                      onPressed: () => setState(() => _showTransferSheet = false),
                      child: const Text('Cancel'),
                    ),
                  ],
                ),
              ],
              if (effectiveRunId != null && _transfers.isNotEmpty) ...<Widget>[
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
                                t.status == RunTransferStatus.parked))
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
              if (effectiveRunId != null && canRunWrite) ...<Widget>[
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
              ],
              if (effectiveRunId != null && canAttachmentRead) ...<Widget>[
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
                          if (perms.can('attachment', 'write'))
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
              if (widget.routineId != null &&
                  widget.routineId!.isNotEmpty &&
                  canAttachmentRead) ...<Widget>[
                const SizedBox(height: 16),
                Wrap(
                  spacing: 8,
                  crossAxisAlignment: WrapCrossAlignment.center,
                  children: <Widget>[
                    Text(
                      'Standing Routine Files (${_standingAttachments.length}/$_maxStandingAttachments)',
                      style: Theme.of(context).textTheme.titleMedium,
                    ),
                    if (canAttachmentWrite)
                      HugoButton(
                        key: const Key('routine-attachments-save'),
                        label: 'Add standing file',
                        variant: HugoButtonVariant.secondary,
                        size: HugoButtonSize.sm,
                        onPressed: _standingAttachments.length <
                                _maxStandingAttachments
                            ? _addRoutineStandingAttachment
                            : null,
                      ),
                  ],
                ),
                const SizedBox(height: 8),
                if (_standingAttachments.isEmpty)
                  HugoStatusPill(
                    kind: HugoStatusKind.idle,
                    label: 'No standing files on this routine',
                  )
                else
                  for (final att in _standingAttachments)
                    Padding(
                      key: ValueKey<String>('standing-${att.id}'),
                      padding: const EdgeInsets.only(bottom: 6),
                      child: Wrap(
                        spacing: 8,
                        crossAxisAlignment: WrapCrossAlignment.center,
                        children: <Widget>[
                          Text('${att.filename} (${att.role.value})'),
                          HugoButton(
                            key: Key('standing-attachment-open-${att.id}'),
                            label: 'Download ${att.filename}',
                            variant: HugoButtonVariant.secondary,
                            size: HugoButtonSize.sm,
                            onPressed: () => _downloadAttachment(att),
                          ),
                          if (perms.can('attachment', 'write'))
                            HugoButton(
                              key: Key('routine-attachment-remove-${att.id}'),
                              label: 'Remove',
                              variant: HugoButtonVariant.danger,
                              size: HugoButtonSize.sm,
                              onPressed: () =>
                                  _removeRoutineStandingAttachment(att),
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
                            key: Key('routine-output-attachment-${att.id}'),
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
