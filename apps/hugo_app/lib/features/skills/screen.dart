import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import 'controller.dart';

/// `S12` Skills screen (`/skills`, ticket `FL-SKILLS`, `D-041`).
///
/// Supports browsing, authoring `SKILL.md`, multi-file bundle tree & editor
/// (`scripts/`, `references/`, `assets/`), SHA-256 digest-pinned script consent
/// (`skill:admin`), cross-bot attach/detach, revision history with rollback,
/// and preview-then-add Git import across all five UX states.
class SkillsScreen extends ConsumerStatefulWidget {
  const SkillsScreen({super.key, this.animateSkeleton = false});

  final bool animateSkeleton;

  @override
  ConsumerState<SkillsScreen> createState() => _SkillsScreenState();
}

class _SkillsScreenState extends ConsumerState<SkillsScreen> {
  final TextEditingController _skillMdController = TextEditingController();
  final TextEditingController _filePathController = TextEditingController();
  final TextEditingController _fileContentController = TextEditingController();
  final TextEditingController _importUrlController = TextEditingController();

  @override
  void initState() {
    super.initState();
    ref.listenManual<SkillsState>(
      skillsControllerProvider,
      (_, SkillsState next) => _syncControllers(next),
      fireImmediately: true,
    );
  }

  @override
  void dispose() {
    _skillMdController.dispose();
    _filePathController.dispose();
    _fileContentController.dispose();
    _importUrlController.dispose();
    super.dispose();
  }

  void _syncControllers(SkillsState state) {
    if (state.editorOpen && _skillMdController.text != state.draftSkillMd) {
      _skillMdController.text = state.draftSkillMd;
    }
    if (state.fileFormOpen && _filePathController.text != state.draftFilePath) {
      _filePathController.text = state.draftFilePath;
    }
    if (state.fileFormOpen &&
        _fileContentController.text != state.draftFileContent) {
      _fileContentController.text = state.draftFileContent;
    }
    if (state.importOpen && _importUrlController.text != state.importUrl) {
      _importUrlController.text = state.importUrl;
    }
  }

  @override
  Widget build(BuildContext context) {
    final state = ref.watch(skillsControllerProvider);
    final controller = ref.read(skillsControllerProvider.notifier);
    final perms = ref
        .watch(shellPermissionsProvider)
        .maybeWhen(data: (p) => p, orElse: ShellPermissions.empty);
    final canWrite = perms.can('skill', 'write');
    final canApproveScript = perms.can('skill', 'admin');

    final effectiveStatus = (state.editorOpen || state.importOpen) &&
            state.status == HugoScreenStatus.empty
        ? HugoScreenStatus.ready
        : state.status;

    return KeyedSubtree(
      key: const Key('skills-page'),
      child: HugoScreenStateView(
        status: effectiveStatus,
        title: 'Skills',
        emptyMessage:
            'No skills yet. Author a new skill bundle or import one from Git.',
        errorMessage: state.errorMessage ?? 'Unable to load skills.',
        animateSkeleton: widget.animateSkeleton,
        onRetry: controller.load,
        emptyAction: canWrite
            ? HugoButton(
                key: const Key('skill-new'),
                label: 'New skill',
                leadingIcon: Icons.add,
                onPressed: controller.openNewEditor,
              )
            : null,
        readyChild: _buildBody(
          context,
          state,
          controller,
          canWrite: canWrite,
          canApproveScript: canApproveScript,
        ),
      ),
    );
  }

  Widget _buildBody(
    BuildContext context,
    SkillsState state,
    SkillsController controller, {
    required bool canWrite,
    required bool canApproveScript,
  }) {
    final selected = state.selectedSkill;

    return SingleChildScrollView(
      padding: const EdgeInsets.all(20),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: <Widget>[
          _buildHeader(context, state, controller, canWrite: canWrite),
          if (state.feedbackMessage != null) ...<Widget>[
            const SizedBox(height: 12),
            HugoToast(
              key: const Key('skills-feedback-toast'),
              kind: HugoStatusKind.ok,
              statusLabel: 'Updated',
              message: state.feedbackMessage!,
            ),
          ],
          if (state.errorMessage != null) ...<Widget>[
            const SizedBox(height: 12),
            HugoToast(
              key: const Key('skills-error-toast'),
              kind: HugoStatusKind.error,
              statusLabel: 'Error',
              message: state.errorMessage!,
            ),
          ],
          if (state.editorOpen) ...<Widget>[
            const SizedBox(height: 16),
            _buildEditorCard(context, state, controller, canWrite: canWrite),
          ],
          if (state.importOpen) ...<Widget>[
            const SizedBox(height: 16),
            _buildImportCard(context, state, controller, canWrite: canWrite),
          ],
          if (state.skills.isNotEmpty) ...<Widget>[
            const SizedBox(height: 16),
            Text(
              'Workspace skills (${state.skills.length})',
              style: Theme.of(context).textTheme.titleMedium,
            ),
            const SizedBox(height: 8),
            for (final skill in state.skills) ...<Widget>[
              HugoListRow(
                key: Key('skill-row-${skill.id ?? skill.name ?? 'item'}'),
                title: skill.name ?? 'Untitled skill',
                subtitle:
                    '${skill.description ?? ''} · source: ${skill.source_ ?? 'authored'} · r${skill.revision ?? 1}',
                selected: skill.id == selected?.id,
                onTap: skill.id != null
                    ? () => controller.selectSkill(skill.id!)
                    : null,
                trailing: Wrap(
                  spacing: 6,
                  children: <Widget>[
                    HugoStatusPill(
                      kind: HugoStatusKind.info,
                      label: 'r${skill.revision ?? 1}',
                    ),
                    HugoStatusPill(
                      kind: (skill.enabled ?? true)
                          ? HugoStatusKind.ok
                          : HugoStatusKind.idle,
                      label: (skill.enabled ?? true) ? 'Enabled' : 'Disabled',
                    ),
                  ],
                ),
              ),
              const SizedBox(height: 8),
            ],
          ],
          if (selected != null) ...<Widget>[
            const SizedBox(height: 16),
            _buildSelectedSkillDetail(
              context,
              state,
              controller,
              selected,
              canWrite: canWrite,
              canApproveScript: canApproveScript,
            ),
          ],
        ],
      ),
    );
  }

  Widget _buildHeader(
    BuildContext context,
    SkillsState state,
    SkillsController controller, {
    required bool canWrite,
  }) {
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
              'Skills',
              style: Theme.of(context).textTheme.headlineSmall,
            ),
            const SizedBox(height: 4),
            Text(
              'Multi-file skill bundles, script digest approvals, revisions, and bot attachments.',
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
            if (canWrite) ...<Widget>[
              HugoButton(
                key: const Key('skill-import'),
                label: 'Import from Git',
                variant: HugoButtonVariant.secondary,
                size: HugoButtonSize.sm,
                onPressed: state.isBusy ? null : controller.openImportPanel,
              ),
              HugoButton(
                key: const Key('skill-new'),
                label: 'New skill',
                leadingIcon: Icons.add,
                size: HugoButtonSize.sm,
                onPressed: state.isBusy ? null : controller.openNewEditor,
              ),
            ],
          ],
        ),
      ],
    );
  }

  Widget _buildEditorCard(
    BuildContext context,
    SkillsState state,
    SkillsController controller, {
    required bool canWrite,
  }) {
    final tokens = context.hugoTokens;
    return DecoratedBox(
      key: const Key('skill-editor'),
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
                    state.editingSkillId == null
                        ? 'Author new skill (SKILL.md)'
                        : 'Edit skill (SKILL.md)',
                    style: Theme.of(context).textTheme.titleMedium,
                  ),
                ),
                HugoButton(
                  key: const Key('skill-editor-cancel'),
                  label: 'Cancel',
                  size: HugoButtonSize.sm,
                  variant: HugoButtonVariant.ghost,
                  onPressed: controller.closeEditor,
                ),
              ],
            ),
            const SizedBox(height: 10),
            HugoTextField(
              key: const Key('skill-md-input'),
              controller: _skillMdController,
              label: 'SKILL.md',
              hintText: '---\nname: my-skill\n---\n',
              maxLines: 8,
              onChanged: controller.setDraftSkillMd,
            ),
            const SizedBox(height: 12),
            Row(
              mainAxisAlignment: MainAxisAlignment.end,
              children: <Widget>[
                HugoButton(
                  key: const Key('skill-save'),
                  label: 'Save revision',
                  variant: HugoButtonVariant.primary,
                  loading: state.busyAction == 'save',
                  onPressed:
                      (canWrite && !state.isBusy) ? controller.saveSkill : null,
                ),
              ],
            ),
          ],
        ),
      ),
    );
  }

  Widget _buildImportCard(
    BuildContext context,
    SkillsState state,
    SkillsController controller, {
    required bool canWrite,
  }) {
    final tokens = context.hugoTokens;
    final preview = state.importPreview;

    return DecoratedBox(
      key: const Key('skill-import-panel'),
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
                    'Import skill from Git',
                    style: Theme.of(context).textTheme.titleMedium,
                  ),
                ),
                HugoButton(
                  key: const Key('skill-import-cancel'),
                  label: 'Close',
                  size: HugoButtonSize.sm,
                  variant: HugoButtonVariant.ghost,
                  onPressed: controller.closeImportPanel,
                ),
              ],
            ),
            const SizedBox(height: 10),
            HugoTextField(
              key: const Key('skill-import-url-input'),
              controller: _importUrlController,
              label: 'Repository URL',
              hintText: 'https://github.com/acme/skills',
              onChanged: controller.setImportUrl,
            ),
            if (preview != null) ...<Widget>[
              const SizedBox(height: 10),
              DecoratedBox(
                key: const Key('skill-import-preview'),
                decoration: BoxDecoration(
                  color: tokens.fillSubtle,
                  borderRadius: BorderRadius.circular(tokens.radiusMd),
                  border: Border.all(color: tokens.fillBorder),
                ),
                child: Padding(
                  padding: const EdgeInsets.all(10),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: <Widget>[
                      Wrap(
                        spacing: 8,
                        crossAxisAlignment: WrapCrossAlignment.center,
                        children: <Widget>[
                          HugoStatusPill(
                            kind: HugoStatusKind.info,
                            label: 'Preview',
                          ),
                          if (preview.scriptsUnapproved == true)
                            HugoStatusPill(
                              kind: HugoStatusKind.warn,
                              label: 'Scripts unapproved',
                            ),
                          Text(
                            '${preview.owner ?? ''}/${preview.repo ?? ''} @ ${preview.commitSha ?? 'HEAD'}',
                            style: TextStyle(
                              fontSize: tokens.typeCaptionSize,
                              color: tokens.inkSecondary,
                            ),
                          ),
                        ],
                      ),
                      const SizedBox(height: 6),
                      for (final item
                          in preview.imported ?? const <Skill>[])
                        Text(
                          '• ${item.name ?? 'skill'} — ${item.description ?? ''}',
                          style: TextStyle(
                            fontSize: tokens.typeBodySize,
                            color: tokens.inkPrimary,
                          ),
                        ),
                    ],
                  ),
                ),
              ),
            ],
            const SizedBox(height: 12),
            Row(
              mainAxisAlignment: MainAxisAlignment.end,
              children: <Widget>[
                HugoButton(
                  key: const Key('skill-import-submit'),
                  label: preview == null ? 'Preview import' : 'Confirm import',
                  variant: HugoButtonVariant.primary,
                  loading: state.busyAction == 'import-preview' ||
                      state.busyAction == 'import-commit',
                  onPressed: (canWrite && !state.isBusy)
                      ? controller.previewOrCommitImport
                      : null,
                ),
              ],
            ),
          ],
        ),
      ),
    );
  }

  Widget _buildSelectedSkillDetail(
    BuildContext context,
    SkillsState state,
    SkillsController controller,
    Skill skill, {
    required bool canWrite,
    required bool canApproveScript,
  }) {
    final tokens = context.hugoTokens;
    final files = state.selectedFiles;
    final selectedFile = state.selectedFile;
    final revisions = state.selectedRevisions;
    final attachedBots =
        skill.id != null ? state.attachedBotsFor(skill.id!) : const <String>{};
    final targetBotId = state.selectedAttachBotId;
    final isSelectedBotAttached =
        targetBotId.isNotEmpty && attachedBots.contains(targetBotId);

    final isScriptFile = selectedFile != null &&
        ((selectedFile.executable ?? false) ||
            (selectedFile.path?.startsWith('scripts/') ?? false));
    final isScriptApproved = selectedFile?.approval?.approved == true;

    return DecoratedBox(
      key: const Key('skill-detail-card'),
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
                  skill.name ?? 'Untitled skill',
                  style: Theme.of(context).textTheme.titleLarge,
                ),
                HugoStatusPill(
                  key: const Key('skill-active-revision'),
                  kind: HugoStatusKind.ok,
                  label: 'Active r${skill.revision ?? 1}',
                ),
                HugoStatusPill(
                  kind: HugoStatusKind.info,
                  label: skill.source_ ?? 'authored',
                ),
              ],
            ),
            if ((skill.description ?? '').isNotEmpty) ...<Widget>[
              const SizedBox(height: 6),
              Text(
                skill.description!,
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
                    key: const Key('skill-edit'),
                    label: 'Edit SKILL.md',
                    size: HugoButtonSize.sm,
                    variant: HugoButtonVariant.secondary,
                    onPressed: state.isBusy
                        ? null
                        : () => controller.openEditEditor(skill),
                  ),
                  HugoButton(
                    key: const Key('skill-rollback'),
                    label: 'Rollback revision',
                    size: HugoButtonSize.sm,
                    variant: HugoButtonVariant.secondary,
                    loading: state.busyAction == 'rollback:${skill.id}',
                    onPressed: state.isBusy
                        ? null
                        : () => controller.rollbackToPreviousRevision(skill),
                  ),
                  HugoButton(
                    key: const Key('skill-file-add'),
                    label: 'Add bundle file',
                    leadingIcon: Icons.upload_file,
                    size: HugoButtonSize.sm,
                    variant: HugoButtonVariant.secondary,
                    onPressed: state.isBusy ? null : controller.openAddFileForm,
                  ),
                ],
              ],
            ),
            if (state.fileFormOpen) ...<Widget>[
              const SizedBox(height: 12),
              _buildAddFileForm(context, state, controller, skill, canWrite),
            ],
            const SizedBox(height: 16),
            Text(
              'Multi-file bundle (${files.length} files)',
              style: Theme.of(context).textTheme.titleSmall,
            ),
            const SizedBox(height: 8),
            if (files.isEmpty)
              Text(
                'Single-file SKILL.md bundle.',
                style: TextStyle(
                  fontSize: tokens.typeCaptionSize,
                  color: tokens.inkMuted,
                ),
              )
            else
              Column(
                key: const Key('skill-file-tree'),
                children: <Widget>[
                  for (final file in files) ...<Widget>[
                    _buildFileTreeRow(
                      context,
                      file,
                      selected: file.path == selectedFile?.path,
                      onTap: (skill.id != null && file.path != null)
                          ? () => controller.openFile(skill.id!, file.path!)
                          : null,
                    ),
                    const SizedBox(height: 6),
                  ],
                ],
              ),
            if (selectedFile != null) ...<Widget>[
              const SizedBox(height: 12),
              DecoratedBox(
                key: const Key('skill-file-viewer'),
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
                      Wrap(
                        spacing: 8,
                        runSpacing: 6,
                        crossAxisAlignment: WrapCrossAlignment.center,
                        children: <Widget>[
                          Text(
                            selectedFile.path ?? 'file',
                            style: TextStyle(
                              fontFamily:
                                  tokens.typeFontMono.split(',').first.trim(),
                              fontSize: tokens.typeBodySize,
                              color: tokens.inkPrimary,
                            ),
                          ),
                          if (selectedFile.sha256 != null)
                            HugoStatusPill(
                              kind: HugoStatusKind.idle,
                              label:
                                  'sha256:${selectedFile.sha256!.substring(0, selectedFile.sha256!.length >= 12 ? 12 : selectedFile.sha256!.length)}',
                            ),
                          if (isScriptFile)
                            HugoStatusPill(
                              key: const Key('skill-script-approval-status'),
                              kind: isScriptApproved
                                  ? HugoStatusKind.ok
                                  : HugoStatusKind.warn,
                              label: isScriptApproved
                                  ? 'Script approved'
                                  : 'Script unapproved',
                            ),
                        ],
                      ),
                      if (state.selectedFileContentForView?.content != null) ...<Widget>[
                        const SizedBox(height: 8),
                        Text(
                          state.selectedFileContentForView!.content!,
                          style: TextStyle(
                            fontFamily:
                                tokens.typeFontMono.split(',').first.trim(),
                            fontSize: tokens.typeMonoSize,
                            color: tokens.inkCode,
                          ),
                        ),
                      ],
                      const SizedBox(height: 10),
                      Wrap(
                        spacing: 8,
                        runSpacing: 8,
                        children: <Widget>[
                          if (isScriptFile &&
                              !isScriptApproved &&
                              canApproveScript &&
                              state.selectedFileContentForView != null)
                            HugoButton(
                              key: const Key('skill-script-approve'),
                              label: 'Approve script digest',
                              size: HugoButtonSize.sm,
                              variant: HugoButtonVariant.primary,
                              loading: state.busyAction ==
                                  'script-approve:${selectedFile.path}',
                              onPressed: state.isBusy
                                  ? null
                                  : () => controller.approveScriptDigest(
                                        skill,
                                        selectedFile,
                                      ),
                            ),
                          if (canWrite && selectedFile.path != 'SKILL.md')
                            HugoButton(
                              key: const Key('skill-file-delete'),
                              label: 'Delete file',
                              size: HugoButtonSize.sm,
                              variant: HugoButtonVariant.danger,
                              loading: state.busyAction ==
                                  'file-delete:${selectedFile.path}',
                              onPressed: state.isBusy
                                  ? null
                                  : () => controller.deleteSelectedFile(
                                        skill,
                                        selectedFile,
                                      ),
                            ),
                        ],
                      ),
                    ],
                  ),
                ),
              ),
            ],
            const SizedBox(height: 16),
            Text(
              'Bot attachments (${attachedBots.length})',
              style: Theme.of(context).textTheme.titleSmall,
            ),
            const SizedBox(height: 8),
            Wrap(
              spacing: 8,
              runSpacing: 8,
              crossAxisAlignment: WrapCrossAlignment.center,
              children: <Widget>[
                for (final bot in state.bots)
                  if (bot.id != null)
                    HugoChip(
                      key: Key('skill-bot-pick-${bot.id}'),
                      label:
                          '${bot.name ?? bot.id}${skill.botId == bot.id ? ' (owner)' : (attachedBots.contains(bot.id) ? ' (attached)' : '')}',
                      selected: bot.id == targetBotId,
                      onTap: () => controller.selectAttachBot(bot.id!),
                    ),
                if (canWrite && targetBotId.isNotEmpty)
                  HugoButton(
                    key: const Key('skill-bot-attach'),
                    label: skill.botId == targetBotId
                        ? 'Owner bot'
                        : (isSelectedBotAttached
                            ? 'Detach from bot'
                            : 'Attach to bot'),
                    size: HugoButtonSize.sm,
                    variant: HugoButtonVariant.secondary,
                    loading: state.busyAction == 'bot-attach:$targetBotId',
                    onPressed: (state.isBusy || skill.botId == targetBotId)
                        ? null
                        : () => controller.toggleBotAttachment(skill),
                  ),
              ],
            ),
            const SizedBox(height: 16),
            Text(
              'Revisions (${revisions.length})',
              style: Theme.of(context).textTheme.titleSmall,
            ),
            const SizedBox(height: 8),
            Column(
              key: const Key('skill-revisions-list'),
              children: <Widget>[
                for (final rev in revisions) ...<Widget>[
                  HugoListRow(
                    key: Key('skill-rev-${rev.revision ?? 0}'),
                    title: 'Revision r${rev.revision ?? 0}',
                    subtitle:
                        'Author: ${rev.author ?? 'system'} · ${rev.digest ?? ''}',
                    trailing: HugoStatusPill(
                      kind: rev.revision == skill.revision
                          ? HugoStatusKind.ok
                          : HugoStatusKind.idle,
                      label: rev.revision == skill.revision
                          ? 'Active'
                          : 'Historical',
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

  Widget _buildAddFileForm(
    BuildContext context,
    SkillsState state,
    SkillsController controller,
    Skill skill,
    bool canWrite,
  ) {
    final tokens = context.hugoTokens;
    return DecoratedBox(
      key: const Key('skill-file-add-form'),
      decoration: BoxDecoration(
        color: tokens.surfaceElevated,
        borderRadius: BorderRadius.circular(tokens.radiusMd),
        border: Border.all(color: tokens.fillBorderStrong),
      ),
      child: Padding(
        padding: const EdgeInsets.all(12),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: <Widget>[
            Text(
              'Add file under scripts/, references/, or assets/',
              style: Theme.of(context).textTheme.titleSmall,
            ),
            const SizedBox(height: 8),
            HugoTextField(
              key: const Key('skill-file-path-input'),
              controller: _filePathController,
              label: 'Bundle-relative path',
              hintText: 'scripts/summarize.py',
              onChanged: controller.setDraftFilePath,
            ),
            const SizedBox(height: 8),
            HugoTextField(
              key: const Key('skill-file-content-input'),
              controller: _fileContentController,
              label: 'File content',
              hintText: 'print("hello")',
              maxLines: 4,
              onChanged: controller.setDraftFileContent,
            ),
            const SizedBox(height: 10),
            Row(
              mainAxisAlignment: MainAxisAlignment.end,
              children: <Widget>[
                HugoButton(
                  key: const Key('skill-file-add-cancel'),
                  label: 'Cancel',
                  size: HugoButtonSize.sm,
                  variant: HugoButtonVariant.ghost,
                  onPressed: controller.closeAddFileForm,
                ),
                const SizedBox(width: 8),
                HugoButton(
                  key: const Key('skill-file-add-submit'),
                  label: 'Save file',
                  size: HugoButtonSize.sm,
                  variant: HugoButtonVariant.primary,
                  loading: state.busyAction == 'file-add',
                  onPressed: (canWrite && !state.isBusy)
                      ? () => controller.addOrUploadFile(skill)
                      : null,
                ),
              ],
            ),
          ],
        ),
      ),
    );
  }

  Widget _buildFileTreeRow(
    BuildContext context,
    SkillFile file, {
    required bool selected,
    VoidCallback? onTap,
  }) {
    final path = file.path ?? '';
    final folder = classifySkillFileFolder(path);
    final isScript = (file.executable ?? false) || folder == 'scripts/';
    final approved = file.approval?.approved == true;

    return HugoListRow(
      key: Key('skill-file-row-$path'),
      title: path,
      subtitle:
          'folder: $folder · ${file.sizeBytes ?? 0} bytes · ${file.contentType ?? 'text/plain'}',
      selected: selected,
      onTap: onTap,
      trailing: isScript
          ? HugoStatusPill(
              kind: approved ? HugoStatusKind.ok : HugoStatusKind.warn,
              label: approved ? 'Approved' : 'Unapproved',
            )
          : HugoStatusPill(kind: HugoStatusKind.idle, label: folder),
    );
  }
}
