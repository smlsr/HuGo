import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import '../../app/shell.dart';
import 'controller.dart';

/// S08 Terminal, Files, and Processes (`/computers/:computerId/tools`).
///
/// Provides interactive PTY terminal (`term-input`), file browser/viewer/upload
/// (`file-open`, `file-upload`), and process list/kill (`proc-kill`) with
/// adaptive layout (side-by-side on wide screens >= 840px, tabbed on narrow).
class TerminalFilesScreen extends ConsumerWidget {
  const TerminalFilesScreen({
    super.key,
    required this.computerId,
    this.animateSkeleton = true,
  });

  final String computerId;
  final bool animateSkeleton;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final state = ref.watch(terminalFilesControllerProvider(computerId));
    final controller =
        ref.read(terminalFilesControllerProvider(computerId).notifier);
    final perms = ref.watch(shellPermissionsProvider).maybeWhen(
          data: (ShellPermissions value) => value,
          orElse: ShellPermissions.empty,
        );
    final canControl = perms.can('computer', 'control');

    return KeyedSubtree(
      key: const Key('computer-tools-page'),
      child: SizedBox.expand(
        key: const Key('screen-terminal-files'),
        child: HugoScreenStateView(
          status: state.status,
          title: 'Terminal & files · $computerId',
          emptyMessage:
              'No files or running processes found on this companion computer.',
          errorMessage:
              state.errorMessage ?? 'Unable to load companion tools.',
          offlineMessage: state.offlineBanner ??
              'Offline — companion tools require a live connection.',
          onRetry: controller.refresh,
          animateSkeleton: animateSkeleton,
          readyChild: _TerminalFilesBody(
            computerId: computerId,
            state: state,
            controller: controller,
            canControl: canControl,
          ),
        ),
      ),
    );
  }
}

class _TerminalFilesBody extends ConsumerWidget {
  const _TerminalFilesBody({
    required this.computerId,
    required this.state,
    required this.controller,
    required this.canControl,
  });

  final String computerId;
  final TerminalFilesState state;
  final TerminalFilesController controller;
  final bool canControl;

  Future<void> _handleUpload(BuildContext context, WidgetRef ref) async {
    final picker = ref.read(computerFileUploadPickerProvider);
    if (picker != null) {
      final payload = await picker(state.currentPath);
      if (payload != null) {
        await controller.uploadFile(payload);
      }
      return;
    }

    final result = await showHugoDialog<ComputerFileUploadPayload>(
      context: context,
      builder: (BuildContext dialogContext) {
        return _FileUploadDialog(currentPath: state.currentPath);
      },
    );
    if (result != null) {
      await controller.uploadFile(result);
    }
  }

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final tokens = context.hugoTokens;

    return LayoutBuilder(
      builder: (BuildContext ctx, BoxConstraints constraints) {
        final isWide = constraints.maxWidth >= kShellWideBreakpoint;

        final header = Column(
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
                      'Terminal, files & processes',
                      style: TextStyle(
                        fontSize: tokens.typeHeadingSize,
                        fontWeight: hugoFontWeight(tokens.typeHeadingWeight),
                        color: tokens.inkPrimary,
                      ),
                    ),
                    const SizedBox(height: 4),
                    Text(
                      'Companion $computerId · /home/hugo',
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
                      kind: state.terminalConnected
                          ? HugoStatusKind.ok
                          : HugoStatusKind.idle,
                      label: state.terminalConnected
                          ? 'Connected'
                          : 'Disconnected',
                    ),
                    if (!canControl)
                      HugoStatusPill(
                        key: const Key('tools-read-only-pill'),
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
                key: const Key('proc-kill-banner'),
                decoration: BoxDecoration(
                  color: tokens.statusOkSurface,
                  borderRadius: BorderRadius.circular(tokens.radiusSm),
                  border: Border.all(color: tokens.statusOk),
                ),
                child: Padding(
                  padding:
                      const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
                  child: Text(
                    state.statusNotice!,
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
                key: const Key('tools-action-error'),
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
          ],
        );

        final terminalPane = _TerminalPane(
          lines: state.terminalLines,
          canControl: canControl,
          onSendCommand: controller.sendTerminalCommand,
        );
        final filesPane = _FilesPane(
          currentPath: state.currentPath,
          files: state.files,
          openedFile: state.openedFile,
          loadingFile: state.loadingFile,
          uploadingFile: state.uploadingFile,
          canControl: canControl,
          onNavigateUp: controller.navigateUp,
          onOpenEntry: controller.openEntry,
          onUpload: () => _handleUpload(ctx, ref),
        );
        final processesPane = _ProcessesPane(
          processes: state.processes,
          killingPids: state.killingPids,
          canControl: canControl,
          onKill: controller.killProcess,
        );

        return SingleChildScrollView(
          padding: const EdgeInsets.all(20),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: <Widget>[
              header,
              const SizedBox(height: 16),
              if (isWide)
                Row(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: <Widget>[
                    Expanded(flex: 6, child: terminalPane),
                    const SizedBox(width: 16),
                    Expanded(
                      flex: 5,
                      child: Column(
                        crossAxisAlignment: CrossAxisAlignment.stretch,
                        children: <Widget>[
                          filesPane,
                          const SizedBox(height: 16),
                          processesPane,
                        ],
                      ),
                    ),
                  ],
                )
              else
                Column(
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  children: <Widget>[
                    HugoTabs(
                      key: const Key('tools-tabs'),
                      selectedIndex: state.activeTabIndex,
                      onSelected: controller.setActiveTab,
                      items: <HugoTabItem>[
                        const HugoTabItem(
                          id: 'terminal',
                          label: 'Terminal',
                          itemKey: Key('tools-tab-terminal'),
                        ),
                        HugoTabItem(
                          id: 'files',
                          label: 'Files (${state.files.length})',
                          itemKey: const Key('tools-tab-files'),
                        ),
                        HugoTabItem(
                          id: 'processes',
                          label: 'Processes (${state.processes.length})',
                          itemKey: const Key('tools-tab-processes'),
                        ),
                      ],
                    ),
                    const SizedBox(height: 12),
                    if (state.activeTabIndex == 0) terminalPane,
                    if (state.activeTabIndex == 1) filesPane,
                    if (state.activeTabIndex == 2) processesPane,
                  ],
                ),
            ],
          ),
        );
      },
    );
  }
}

class _TerminalPane extends StatefulWidget {
  const _TerminalPane({
    required this.lines,
    required this.canControl,
    required this.onSendCommand,
  });

  final List<String> lines;
  final bool canControl;
  final Future<void> Function(String command) onSendCommand;

  @override
  State<_TerminalPane> createState() => _TerminalPaneState();
}

class _TerminalPaneState extends State<_TerminalPane> {
  final TextEditingController _inputController = TextEditingController();

  @override
  void dispose() {
    _inputController.dispose();
    super.dispose();
  }

  Future<void> _submit([String? submitted]) async {
    final cmd = (submitted ?? _inputController.text).trim();
    if (cmd.isEmpty || !widget.canControl) return;
    _inputController.clear();
    await widget.onSendCommand(cmd);
  }

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;

    return DecoratedBox(
      key: const Key('tools-terminal-pane'),
      decoration: BoxDecoration(
        color: tokens.surfaceCard,
        borderRadius: BorderRadius.circular(tokens.radiusLg),
        border: Border.all(color: tokens.fillBorderStrong),
      ),
      child: Padding(
        padding: const EdgeInsets.all(14),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          mainAxisSize: MainAxisSize.min,
          children: <Widget>[
            Row(
              mainAxisAlignment: MainAxisAlignment.spaceBetween,
              children: <Widget>[
                Text(
                  'Terminal',
                  style: TextStyle(
                    fontSize: tokens.typeTitleSize,
                    fontWeight: hugoFontWeight(tokens.typeTitleWeight),
                    color: tokens.inkPrimary,
                  ),
                ),
                HugoStatusPill(
                  kind: widget.canControl
                      ? HugoStatusKind.ok
                      : HugoStatusKind.idle,
                  label: widget.canControl ? 'Interactive PTY' : 'Read only',
                ),
              ],
            ),
            const SizedBox(height: 10),
            Container(
              key: const Key('term-output'),
              constraints: const BoxConstraints(minHeight: 160, maxHeight: 280),
              padding: const EdgeInsets.all(12),
              decoration: BoxDecoration(
                color: tokens.surfaceCanvas,
                borderRadius: BorderRadius.circular(tokens.radiusMd),
                border: Border.all(color: tokens.fillBorder),
              ),
              child: SingleChildScrollView(
                child: SelectableText(
                  widget.lines.isEmpty
                      ? 'Terminal ready. Enter a command below.'
                      : widget.lines.join('\n'),
                  style: TextStyle(
                    fontFamily: tokens.typeFontMono,
                    fontSize: tokens.typeMonoSize,
                    color: tokens.inkPrimary,
                  ),
                ),
              ),
            ),
            const SizedBox(height: 10),
            Row(
              children: <Widget>[
                Expanded(
                  child: HugoTextField(
                    key: const Key('term-input'),
                    controller: _inputController,
                    hintText: widget.canControl
                        ? 'Enter shell command...'
                        : 'Requires computer:control permission',
                    enabled: widget.canControl,
                    onSubmitted: _submit,
                  ),
                ),
                const SizedBox(width: 8),
                HugoButton(
                  key: const Key('term-send'),
                  label: 'Run',
                  variant: HugoButtonVariant.primary,
                  size: HugoButtonSize.sm,
                  onPressed: widget.canControl ? () => _submit() : null,
                ),
              ],
            ),
          ],
        ),
      ),
    );
  }
}

class _FilesPane extends StatelessWidget {
  const _FilesPane({
    required this.currentPath,
    required this.files,
    required this.openedFile,
    required this.loadingFile,
    required this.uploadingFile,
    required this.canControl,
    required this.onNavigateUp,
    required this.onOpenEntry,
    required this.onUpload,
  });

  final String currentPath;
  final List<ComputerFileEntry> files;
  final ComputerFileContent? openedFile;
  final bool loadingFile;
  final bool uploadingFile;
  final bool canControl;
  final VoidCallback onNavigateUp;
  final Future<void> Function(ComputerFileEntry entry) onOpenEntry;
  final Future<void> Function() onUpload;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;

    return DecoratedBox(
      key: const Key('tools-files-pane'),
      decoration: BoxDecoration(
        color: tokens.surfaceCard,
        borderRadius: BorderRadius.circular(tokens.radiusLg),
        border: Border.all(color: tokens.fillBorderStrong),
      ),
      child: Padding(
        padding: const EdgeInsets.all(14),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          mainAxisSize: MainAxisSize.min,
          children: <Widget>[
            Wrap(
              spacing: 8,
              runSpacing: 8,
              alignment: WrapAlignment.spaceBetween,
              crossAxisAlignment: WrapCrossAlignment.center,
              children: <Widget>[
                Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  mainAxisSize: MainAxisSize.min,
                  children: <Widget>[
                    Text(
                      'Files',
                      style: TextStyle(
                        fontSize: tokens.typeTitleSize,
                        fontWeight: hugoFontWeight(tokens.typeTitleWeight),
                        color: tokens.inkPrimary,
                      ),
                    ),
                    Text(
                      currentPath.startsWith('/')
                          ? currentPath
                          : '/home/hugo/$currentPath',
                      key: const Key('files-path-bar'),
                      style: TextStyle(
                        fontFamily: tokens.typeFontMono,
                        fontSize: tokens.typeCaptionSize,
                        color: tokens.inkSecondary,
                      ),
                    ),
                  ],
                ),
                Wrap(
                  spacing: 8,
                  children: <Widget>[
                    if (canControl &&
                        currentPath != '.' &&
                        currentPath != '/' &&
                        currentPath.isNotEmpty)
                      HugoButton(
                        key: const Key('files-up'),
                        label: 'Up',
                        variant: HugoButtonVariant.ghost,
                        size: HugoButtonSize.sm,
                        onPressed: onNavigateUp,
                      ),
                    if (canControl)
                      HugoButton(
                        key: const Key('file-upload'),
                        label: uploadingFile ? 'Uploading...' : 'Upload file',
                        variant: HugoButtonVariant.primary,
                        size: HugoButtonSize.sm,
                        onPressed: uploadingFile ? null : onUpload,
                      ),
                  ],
                ),
              ],
            ),
            const SizedBox(height: 10),
            if (files.isEmpty)
              Text(
                'Directory is empty.',
                style: TextStyle(
                  fontSize: tokens.typeBodySize,
                  color: tokens.inkSecondary,
                ),
              )
            else
              Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: <Widget>[
                  for (final entry in files)
                    KeyedSubtree(
                      key: ValueKey<String>('file-item-${entry.path}'),
                      child: Padding(
                        padding: const EdgeInsets.only(bottom: 6),
                        child: HugoListRow(
                          key: const Key('file-open'),
                          title: entry.isDir ? '${entry.name}/' : entry.name,
                          subtitle:
                              '${entry.mode} · ${entry.size} bytes',
                          trailing: HugoStatusPill(
                            kind: entry.isDir
                                ? HugoStatusKind.info
                                : HugoStatusKind.idle,
                            label: entry.isDir ? 'Directory' : 'File',
                          ),
                          onTap: canControl ? () => onOpenEntry(entry) : null,
                        ),
                      ),
                    ),
                ],
              ),
            if (loadingFile) ...<Widget>[
              const SizedBox(height: 8),
              HugoStatusPill(
                kind: HugoStatusKind.info,
                label: 'Loading file...',
              ),
            ],
            if (openedFile != null) ...<Widget>[
              const SizedBox(height: 10),
              DecoratedBox(
                key: const Key('file-content-view'),
                decoration: BoxDecoration(
                  color: tokens.surfaceCanvas,
                  borderRadius: BorderRadius.circular(tokens.radiusMd),
                  border: Border.all(color: tokens.fillBorder),
                ),
                child: Padding(
                  padding: const EdgeInsets.all(12),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    mainAxisSize: MainAxisSize.min,
                    children: <Widget>[
                      Row(
                        mainAxisAlignment: MainAxisAlignment.spaceBetween,
                        children: <Widget>[
                          Text(
                            openedFile!.path,
                            style: TextStyle(
                              fontFamily: tokens.typeFontMono,
                              fontSize: tokens.typeCaptionSize,
                              fontWeight:
                                  hugoFontWeight(tokens.typeTitleWeight),
                              color: tokens.inkPrimary,
                            ),
                          ),
                          HugoStatusPill(
                            kind: HugoStatusKind.ok,
                            label:
                                '${openedFile!.encoding.value} · ${openedFile!.size} B',
                          ),
                        ],
                      ),
                      const SizedBox(height: 8),
                      SelectableText(
                        openedFile!.content,
                        style: TextStyle(
                          fontFamily: tokens.typeFontMono,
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
        ),
      ),
    );
  }
}

class _ProcessesPane extends StatelessWidget {
  const _ProcessesPane({
    required this.processes,
    required this.killingPids,
    required this.canControl,
    required this.onKill,
  });

  final List<ComputerProcess> processes;
  final Set<int> killingPids;
  final bool canControl;
  final Future<void> Function(int pid) onKill;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;

    return DecoratedBox(
      key: const Key('tools-processes-pane'),
      decoration: BoxDecoration(
        color: tokens.surfaceCard,
        borderRadius: BorderRadius.circular(tokens.radiusLg),
        border: Border.all(color: tokens.fillBorderStrong),
      ),
      child: Padding(
        padding: const EdgeInsets.all(14),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          mainAxisSize: MainAxisSize.min,
          children: <Widget>[
            Text(
              'Processes',
              style: TextStyle(
                fontSize: tokens.typeTitleSize,
                fontWeight: hugoFontWeight(tokens.typeTitleWeight),
                color: tokens.inkPrimary,
              ),
            ),
            const SizedBox(height: 10),
            if (processes.isEmpty)
              Text(
                'No active processes reported.',
                style: TextStyle(
                  fontSize: tokens.typeBodySize,
                  color: tokens.inkSecondary,
                ),
              )
            else
              Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: <Widget>[
                  for (final proc in processes)
                    KeyedSubtree(
                      key: ValueKey<String>('proc-item-${proc.pid}'),
                      child: Padding(
                        padding: const EdgeInsets.only(bottom: 8),
                        child: DecoratedBox(
                          decoration: BoxDecoration(
                            color: tokens.surfaceElevated,
                            borderRadius:
                                BorderRadius.circular(tokens.radiusSm),
                            border: Border.all(color: tokens.fillBorder),
                          ),
                          child: Padding(
                            padding: const EdgeInsets.symmetric(
                              horizontal: 10,
                              vertical: 8,
                            ),
                            child: Row(
                              children: <Widget>[
                                Expanded(
                                  child: Column(
                                    crossAxisAlignment:
                                        CrossAxisAlignment.start,
                                    mainAxisSize: MainAxisSize.min,
                                    children: <Widget>[
                                      Text(
                                        'PID ${proc.pid} · ${proc.command}',
                                        style: TextStyle(
                                          fontFamily: tokens.typeFontMono,
                                          fontSize: tokens.typeCaptionSize,
                                          fontWeight: hugoFontWeight(
                                            tokens.typeTitleWeight,
                                          ),
                                          color: tokens.inkPrimary,
                                        ),
                                      ),
                                      const SizedBox(height: 2),
                                      Text(
                                        'User: ${proc.user}'
                                        '${proc.cpuPercent != null ? " · CPU ${proc.cpuPercent!.toStringAsFixed(1)}%" : ""}',
                                        style: TextStyle(
                                          fontSize: tokens.typeCaptionSize,
                                          color: tokens.inkSecondary,
                                        ),
                                      ),
                                    ],
                                  ),
                                ),
                                const SizedBox(width: 8),
                                HugoStatusPill(
                                  kind: HugoStatusKind.info,
                                  label: proc.state ?? 'Running',
                                ),
                                if (canControl) ...<Widget>[
                                  const SizedBox(width: 8),
                                  HugoButton(
                                    key: const Key('proc-kill'),
                                    label: killingPids.contains(proc.pid)
                                        ? 'Killing...'
                                        : 'Kill',
                                    variant: HugoButtonVariant.danger,
                                    size: HugoButtonSize.sm,
                                    onPressed: proc.pid > 1 &&
                                            !killingPids.contains(proc.pid)
                                        ? () => onKill(proc.pid)
                                        : null,
                                  ),
                                ],
                              ],
                            ),
                          ),
                        ),
                      ),
                    ),
                ],
              ),
          ],
        ),
      ),
    );
  }
}

class _FileUploadDialog extends StatefulWidget {
  const _FileUploadDialog({required this.currentPath});

  final String currentPath;

  @override
  State<_FileUploadDialog> createState() => _FileUploadDialogState();
}

class _FileUploadDialogState extends State<_FileUploadDialog> {
  final TextEditingController _nameController = TextEditingController();
  final TextEditingController _contentController = TextEditingController();

  @override
  void dispose() {
    _nameController.dispose();
    _contentController.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return HugoDialog(
      key: const Key('file-upload-dialog'),
      title: 'Upload file to ${widget.currentPath}',
      content: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: <Widget>[
          HugoTextField(
            key: const Key('file-upload-name'),
            controller: _nameController,
            label: 'File name',
            hintText: 'notes.txt',
          ),
          const SizedBox(height: 10),
          HugoTextField(
            key: const Key('file-upload-content'),
            controller: _contentController,
            label: 'Content',
            hintText: 'Paste file content...',
            maxLines: 4,
          ),
        ],
      ),
      actions: <Widget>[
        HugoButton(
          label: 'Cancel',
          variant: HugoButtonVariant.ghost,
          size: HugoButtonSize.sm,
          onPressed: () => Navigator.of(context).pop(),
        ),
        HugoButton(
          key: const Key('file-upload-confirm'),
          label: 'Upload',
          variant: HugoButtonVariant.primary,
          size: HugoButtonSize.sm,
          onPressed: () {
            final name = _nameController.text.trim();
            if (name.isEmpty) return;
            Navigator.of(context).pop(
              ComputerFileUploadPayload(
                path: name,
                content: _contentController.text,
              ),
            );
          },
        ),
      ],
    );
  }
}
