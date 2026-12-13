import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_chat/hugo_chat.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import '../../app/shell.dart';
import '../../data/data.dart';
import 'controller.dart';

/// `S06` Create a bot screen (`FL-CREATE-BOT`, route `/bots/new`).
///
/// Supports three creation paths:
/// 1. Describe a job (`newbot-describe-input`, `newbot-describe-send`) with
///    inline `HugoQuestionCard` clarifications and `newbot-accept`.
/// 2. Pick a template from the registry (`newbot-template`).
/// 3. Import an exported bot JSON document (`newbot-import-input`,
///    `newbot-import`).
class CreateBotScreen extends ConsumerStatefulWidget {
  const CreateBotScreen({
    super.key,
    this.onBotCreated,
  });

  final ValueChanged<CreatedBotNavigation>? onBotCreated;

  @override
  ConsumerState<CreateBotScreen> createState() => _CreateBotScreenState();
}

class _CreateBotScreenState extends ConsumerState<CreateBotScreen> {
  final TextEditingController _describeController = TextEditingController();
  final TextEditingController _nameController = TextEditingController();
  final TextEditingController _importController = TextEditingController();
  String? _syncedDraftKey;

  @override
  void dispose() {
    _describeController.dispose();
    _nameController.dispose();
    _importController.dispose();
    super.dispose();
  }

  void _syncDraftName(BotDraft? draft) {
    if (draft == null) return;
    if (_syncedDraftKey != draft.idempotencyKey) {
      _syncedDraftKey = draft.idempotencyKey;
      _nameController.text = draft.name;
    }
  }

  void _handleCreated(CreatedBotNavigation? nav) {
    if (nav == null || !mounted) return;
    final cb = widget.onBotCreated;
    if (cb != null) {
      cb(nav);
      return;
    }
    GoRouter.maybeOf(context)?.go(nav.chatRoute);
  }

  @override
  Widget build(BuildContext context) {
    final state = ref.watch(createBotControllerProvider);
    final controller = ref.read(createBotControllerProvider.notifier);
    final connectivity = ref.watch(connectivityStatusProvider);
    final permissions = ref.watch(shellPermissionsProvider).maybeWhen(
          data: (ShellPermissions p) => p,
          orElse: ShellPermissions.empty,
        );
    final canWriteBot = permissions.can('bot', 'write');
    final insideShell =
        context.findAncestorWidgetOfExactType<HugoAppShell>() != null;
    final shellHandlesOfflineBanner =
        insideShell && connectivity == ConnectivityStatus.offline;

    _syncDraftName(state.draft);

    final effectiveStatus = connectivity == ConnectivityStatus.offline &&
            state.status == HugoScreenStatus.ready
        ? HugoScreenStatus.offline
        : state.status;

    return Column(
      key: const Key('new-bot-page'),
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: <Widget>[
        _CreateBotHeader(
          state: state,
          canWriteBot: canWriteBot,
          onSelectMode: controller.setMode,
        ),
        if (!canWriteBot)
          const _CreateBotBanner(
            key: Key('newbot-readonly-banner'),
            kind: HugoStatusKind.warn,
            label: 'Read only',
            message:
                'You do not have bot:write permission. Ask an admin to create or import a bot.',
          )
        else if (state.actionError != null)
          _CreateBotBanner(
            key: const Key('newbot-action-error'),
            kind: HugoStatusKind.error,
            label: 'Error',
            message: state.actionError!,
          )
        else if (state.actionNotice != null)
          _CreateBotBanner(
            key: const Key('newbot-action-notice'),
            kind: HugoStatusKind.ok,
            label: 'Ready',
            message: state.actionNotice!,
          ),
        Expanded(
          child: _buildBody(
            context,
            state: state,
            controller: controller,
            effectiveStatus: effectiveStatus,
            shellHandlesOfflineBanner: shellHandlesOfflineBanner,
            canWriteBot: canWriteBot,
          ),
        ),
      ],
    );
  }

  Widget _buildBody(
    BuildContext context, {
    required CreateBotState state,
    required CreateBotController controller,
    required HugoScreenStatus effectiveStatus,
    required bool shellHandlesOfflineBanner,
    required bool canWriteBot,
  }) {
    final describeSection = _DescribeJobCard(
      state: state,
      canWriteBot: canWriteBot,
      describeController: _describeController,
      onSubmitDescription: () =>
          controller.submitDescription(_describeController.text),
      onAnswerClarification: controller.answerClarification,
    );
    final draftSection = state.draft != null
        ? _DraftReviewCard(
            state: state,
            draft: state.draft!,
            canWriteBot: canWriteBot,
            nameController: _nameController,
            onNameChanged: controller.updateDraftName,
            onAccept: () async {
              final created = await controller.acceptAndCreate();
              _handleCreated(created);
            },
          )
        : null;
    final templatesSection = _TemplatesCard(
      templates: state.templates,
      canWriteBot: canWriteBot,
      selectedTemplate: state.draft?.sourceTemplate,
      errorMessage: state.templatesError,
      onSelectTemplate: controller.selectTemplate,
      onRetry: controller.loadTemplates,
    );
    final importSection = _ImportBotCard(
      submitting: state.submitting,
      canWriteBot: canWriteBot,
      importController: _importController,
      onImport: () async {
        final created =
            await controller.importBotJson(_importController.text);
        _handleCreated(created);
      },
    );

    final orderedSections = switch (state.mode) {
      CreateBotMode.describe => <Widget>[
          describeSection,
          ?draftSection,
          templatesSection,
          importSection,
        ],
      CreateBotMode.templates => <Widget>[
          templatesSection,
          ?draftSection,
          describeSection,
          importSection,
        ],
      CreateBotMode.importJson => <Widget>[
          importSection,
          ?draftSection,
          describeSection,
          templatesSection,
        ],
    };

    final readyContent = SingleChildScrollView(
      padding: const EdgeInsets.all(20),
      child: Center(
        child: ConstrainedBox(
          constraints: const BoxConstraints(maxWidth: 820),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: <Widget>[
              for (var i = 0; i < orderedSections.length; i++) ...<Widget>[
                if (i > 0) const SizedBox(height: 16),
                orderedSections[i],
              ],
            ],
          ),
        ),
      ),
    );

    if (effectiveStatus == HugoScreenStatus.offline &&
        shellHandlesOfflineBanner) {
      return KeyedSubtree(
        key: const Key('screen-state-offline'),
        child: readyContent,
      );
    }

    return HugoScreenStateView(
      status: effectiveStatus,
      title: 'No templates yet',
      emptyMessage:
          'Describe a job or paste an exported bot JSON to create a new bot.',
      errorMessage:
          state.errorMessage ?? 'Unable to load bot creation templates.',
      offlineMessage: 'Offline — reconnect to create or import a bot',
      animateSkeleton: false,
      onRetry: controller.loadTemplates,
      readyChild: readyContent,
    );
  }
}

class _CreateBotHeader extends StatelessWidget {
  const _CreateBotHeader({
    required this.state,
    required this.canWriteBot,
    required this.onSelectMode,
  });

  final CreateBotState state;
  final bool canWriteBot;
  final ValueChanged<CreateBotMode> onSelectMode;

  @override
  Widget build(BuildContext context) {
    final hugo = context.hugoTheme;
    final tokens = hugo.tokens;

    return DecoratedBox(
      decoration: BoxDecoration(
        color: tokens.surfaceCanvas,
        border: Border(
          bottom: BorderSide(
            color: hugo.isHighContrast
                ? tokens.fillBorderStrong
                : tokens.fillBorder,
          ),
        ),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        mainAxisSize: MainAxisSize.min,
        children: <Widget>[
          Padding(
            padding: const EdgeInsets.fromLTRB(20, 14, 20, 8),
            child: Row(
              children: <Widget>[
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: <Widget>[
                      Text(
                        'Create a bot',
                        style: Theme.of(context).textTheme.headlineSmall,
                      ),
                      const SizedBox(height: 2),
                      Text(
                        'Describe a job, start from a registry template, or import an exported JSON file.',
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
                  key: const Key('newbot-access-pill'),
                  kind: canWriteBot ? HugoStatusKind.ok : HugoStatusKind.idle,
                  label: canWriteBot ? 'Can create' : 'Read only',
                ),
              ],
            ),
          ),
          Padding(
            padding: const EdgeInsets.symmetric(horizontal: 12),
            child: HugoTabs(
              selectedIndex: state.mode.index,
              onSelected: (int index) =>
                  onSelectMode(CreateBotMode.values[index]),
              items: <HugoTabItem>[
                const HugoTabItem(
                  id: 'describe',
                  label: 'Describe',
                  itemKey: Key('newbot-mode-describe'),
                ),
                HugoTabItem(
                  id: 'templates',
                  label: 'Templates',
                  badgeCount: state.templates.length,
                  itemKey: const Key('newbot-mode-templates'),
                ),
                const HugoTabItem(
                  id: 'import',
                  label: 'Import',
                  itemKey: Key('newbot-mode-import'),
                ),
              ],
            ),
          ),
        ],
      ),
    );
  }
}

class _DescribeJobCard extends StatelessWidget {
  const _DescribeJobCard({
    required this.state,
    required this.canWriteBot,
    required this.describeController,
    required this.onSubmitDescription,
    required this.onAnswerClarification,
  });

  final CreateBotState state;
  final bool canWriteBot;
  final TextEditingController describeController;
  final VoidCallback onSubmitDescription;
  final void Function(String questionId, String answer) onAnswerClarification;

  @override
  Widget build(BuildContext context) {
    return _SectionCard(
      title: '1. Describe a job',
      subtitle:
          'Tell HUGO what the bot should do in plain language. We will draft instructions and clarifying choices.',
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: <Widget>[
          HugoTextField(
            key: const Key('newbot-describe-input'),
            controller: describeController,
            maxLines: 3,
            enabled: canWriteBot && !state.submitting,
            hintText:
                'e.g. Triage incoming support tickets each morning and draft replies for approval.',
            onSubmitted: canWriteBot && !state.submitting
                ? (_) => onSubmitDescription()
                : null,
          ),
          const SizedBox(height: 10),
          Align(
            alignment: Alignment.centerLeft,
            child: HugoButton(
              key: const Key('newbot-describe-send'),
              label: 'Draft bot from description',
              leadingIcon: Icons.auto_awesome,
              onPressed: canWriteBot && !state.submitting
                  ? onSubmitDescription
                  : null,
            ),
          ),
          if (state.clarifications.isNotEmpty) ...<Widget>[
            const SizedBox(height: 14),
            for (var i = 0; i < state.clarifications.length; i++) ...<Widget>[
              if (i > 0) const SizedBox(height: 10),
              HugoQuestionCard(
                key: Key('newbot-question-${state.clarifications[i].id}'),
                id: state.clarifications[i].id,
                question: state.clarifications[i].prompt,
                options: state.clarifications[i].options
                    .map(
                      (String opt) => HugoQuestionOption(id: opt, label: opt),
                    )
                    .toList(growable: false),
                allowCustomAnswer: false,
                recordedAnswer: state.clarifications[i].answer,
                canAnswer: canWriteBot && !state.submitting,
                onAnswer: (String option) => onAnswerClarification(
                  state.clarifications[i].id,
                  option,
                ),
              ),
            ],
          ],
        ],
      ),
    );
  }
}

class _DraftReviewCard extends StatelessWidget {
  const _DraftReviewCard({
    required this.state,
    required this.draft,
    required this.canWriteBot,
    required this.nameController,
    required this.onNameChanged,
    required this.onAccept,
  });

  final CreateBotState state;
  final BotDraft draft;
  final bool canWriteBot;
  final TextEditingController nameController;
  final ValueChanged<String> onNameChanged;
  final VoidCallback onAccept;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;

    return _SectionCard(
      key: const Key('newbot-draft-card'),
      title: 'Proposed bot',
      subtitle: draft.sourceTemplate != null
          ? 'Prefilled from template ${draft.sourceTemplate}.'
          : 'Ready to create and open in chat.',
      trailing: HugoStatusPill(
        kind: HugoStatusKind.info,
        label: 'Mode: ${draft.approvalMode.toUpperCase()}',
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: <Widget>[
          HugoTextField(
            key: const Key('newbot-name-input'),
            controller: nameController,
            label: 'Bot name',
            enabled: canWriteBot && !state.submitting,
            onChanged: onNameChanged,
          ),
          const SizedBox(height: 10),
          Wrap(
            spacing: 8,
            runSpacing: 6,
            children: <Widget>[
              HugoStatusPill(
                kind: HugoStatusKind.idle,
                label: 'Placement: ${draft.placement}',
              ),
              HugoStatusPill(
                kind: HugoStatusKind.idle,
                label: 'Main: ${draft.mainModel}',
              ),
              HugoStatusPill(
                kind: HugoStatusKind.idle,
                label: 'Computer: ${draft.computerModel}',
              ),
            ],
          ),
          const SizedBox(height: 10),
          Text(
            draft.instructions,
            style: TextStyle(
              fontSize: tokens.typeBodySize,
              color: tokens.inkSecondary,
            ),
          ),
          const SizedBox(height: 14),
          PermissionGate(
            obj: 'bot',
            act: 'write',
            child: Align(
              alignment: Alignment.centerLeft,
              child: HugoButton(
                key: const Key('newbot-accept'),
                label: state.submitting ? 'Creating bot...' : 'Create bot',
                leadingIcon: Icons.check,
                loading: state.submitting,
                onPressed: state.submitting ? null : onAccept,
              ),
            ),
          ),
        ],
      ),
    );
  }
}

class _TemplatesCard extends StatelessWidget {
  const _TemplatesCard({
    required this.templates,
    required this.canWriteBot,
    required this.selectedTemplate,
    required this.errorMessage,
    required this.onSelectTemplate,
    required this.onRetry,
  });

  final List<RegistryPlugin> templates;
  final bool canWriteBot;
  final String? selectedTemplate;
  final String? errorMessage;
  final ValueChanged<RegistryPlugin> onSelectTemplate;
  final VoidCallback onRetry;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    return _SectionCard(
      title: '2. Start from a template',
      subtitle: 'Pick a curated starter template from the HUGO registry.',
      child: errorMessage != null && templates.isEmpty
          ? Column(
              key: const Key('newbot-templates-error'),
              crossAxisAlignment: CrossAxisAlignment.start,
              mainAxisSize: MainAxisSize.min,
              children: <Widget>[
                Text(
                  errorMessage!,
                  style: TextStyle(
                    fontSize: tokens.typeBodySize,
                    color: tokens.statusError,
                  ),
                ),
                const SizedBox(height: 8),
                HugoButton(
                  key: const Key('newbot-templates-retry'),
                  label: 'Retry templates',
                  size: HugoButtonSize.sm,
                  variant: HugoButtonVariant.secondary,
                  onPressed: onRetry,
                ),
              ],
            )
          : templates.isEmpty
              ? Align(
                  alignment: Alignment.centerLeft,
                  child: HugoStatusPill(
                    key: const Key('newbot-templates-empty'),
                    kind: HugoStatusKind.idle,
                    label: 'No templates available',
                  ),
                )
              : Column(
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  children: <Widget>[
                    for (var i = 0; i < templates.length; i++) ...<Widget>[
                      if (i > 0) const SizedBox(height: 6),
                      _TemplateRow(
                        key: i == 0
                            ? const Key('newbot-template')
                            : Key('newbot-template-${templates[i].name ?? i}'),
                        template: templates[i],
                        selected: selectedTemplate != null &&
                            selectedTemplate == templates[i].name,
                        onTap: canWriteBot
                            ? () => onSelectTemplate(templates[i])
                            : null,
                      ),
                    ],
                  ],
                ),
    );
  }
}

class _TemplateRow extends StatelessWidget {
  const _TemplateRow({
    super.key,
    required this.template,
    required this.selected,
    required this.onTap,
  });

  final RegistryPlugin template;
  final bool selected;
  final VoidCallback? onTap;

  @override
  Widget build(BuildContext context) {
    final name = template.name?.trim().isNotEmpty == true
        ? template.name!.trim()
        : 'Unnamed template';
    final description = template.description?.trim().isNotEmpty == true
        ? template.description!.trim()
        : 'Registry starter template';

    return HugoListRow(
      title: name,
      subtitle: description,
      selected: selected,
      trailing: Wrap(
        spacing: 6,
        children: <Widget>[
          if (template.verified == true)
            HugoStatusPill(
              kind: HugoStatusKind.ok,
              label: 'Verified',
            ),
          if (selected)
            HugoStatusPill(
              kind: HugoStatusKind.info,
              label: 'Selected',
            ),
        ],
      ),
      onTap: onTap,
    );
  }
}

class _ImportBotCard extends StatelessWidget {
  const _ImportBotCard({
    required this.submitting,
    required this.canWriteBot,
    required this.importController,
    required this.onImport,
  });

  final bool submitting;
  final bool canWriteBot;
  final TextEditingController importController;
  final VoidCallback onImport;

  @override
  Widget build(BuildContext context) {
    return _SectionCard(
      title: '3. Import a bot',
      subtitle:
          'Paste a secret-free JSON export generated from another bot panel.',
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: <Widget>[
          HugoTextField(
            key: const Key('newbot-import-input'),
            controller: importController,
            maxLines: 4,
            enabled: canWriteBot && !submitting,
            hintText: '{"name": "Triage Bot", "approval_mode": "ask"}',
          ),
          const SizedBox(height: 10),
          PermissionGate(
            obj: 'bot',
            act: 'write',
            child: Align(
              alignment: Alignment.centerLeft,
              child: HugoButton(
                key: const Key('newbot-import'),
                label: 'Import bot JSON',
                leadingIcon: Icons.upload_file,
                variant: HugoButtonVariant.secondary,
                loading: submitting,
                onPressed: submitting ? null : onImport,
              ),
            ),
          ),
        ],
      ),
    );
  }
}

class _SectionCard extends StatelessWidget {
  const _SectionCard({
    super.key,
    required this.title,
    required this.subtitle,
    required this.child,
    this.trailing,
  });

  final String title;
  final String subtitle;
  final Widget child;
  final Widget? trailing;

  @override
  Widget build(BuildContext context) {
    final hugo = context.hugoTheme;
    final tokens = hugo.tokens;

    return DecoratedBox(
      decoration: BoxDecoration(
        color: tokens.surfaceCard,
        borderRadius: BorderRadius.circular(tokens.radiusLg),
        border: Border.all(
          color: hugo.isHighContrast
              ? tokens.fillBorderStrong
              : tokens.fillBorder,
        ),
      ),
      child: Padding(
        padding: const EdgeInsets.all(16),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          mainAxisSize: MainAxisSize.min,
          children: <Widget>[
            Row(
              children: <Widget>[
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: <Widget>[
                      Text(
                        title,
                        style: Theme.of(context).textTheme.titleMedium,
                      ),
                      const SizedBox(height: 2),
                      Text(
                        subtitle,
                        style: TextStyle(
                          fontSize: tokens.typeCaptionSize,
                          color: tokens.inkSecondary,
                        ),
                      ),
                    ],
                  ),
                ),
                if (trailing != null) ...<Widget>[
                  const SizedBox(width: 10),
                  trailing!,
                ],
              ],
            ),
            const SizedBox(height: 12),
            child,
          ],
        ),
      ),
    );
  }
}

class _CreateBotBanner extends StatelessWidget {
  const _CreateBotBanner({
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
    final bg = kind == HugoStatusKind.error
        ? tokens.statusErrorSurface
        : (kind == HugoStatusKind.warn
            ? tokens.statusWarnSurface
            : tokens.statusOkSurface);
    final border = kind == HugoStatusKind.error
        ? tokens.statusError
        : (kind == HugoStatusKind.warn ? tokens.statusWarn : tokens.statusOk);

    return DecoratedBox(
      decoration: BoxDecoration(
        color: bg,
        border: Border(bottom: BorderSide(color: border)),
      ),
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 20, vertical: 8),
        child: Row(
          children: <Widget>[
            HugoStatusPill(kind: kind, label: label),
            const SizedBox(width: 8),
            Expanded(
              child: Text(
                message,
                style: TextStyle(
                  fontSize: tokens.typeCaptionSize,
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
