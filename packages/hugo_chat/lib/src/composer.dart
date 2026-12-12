import 'dart:async';

import 'package:flutter/services.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

/// File attachment staged in [HugoComposer].
@immutable
class HugoAttachment {
  const HugoAttachment({
    required this.id,
    required this.name,
    this.sizeLabel,
  });

  final String id;
  final String name;
  final String? sizeLabel;
}

/// Slash command entry shown in the composer's slash menu.
@immutable
class HugoSlashCommand {
  const HugoSlashCommand({
    required this.id,
    required this.trigger,
    required this.title,
    this.description,
  });

  final String id;
  final String trigger;
  final String title;
  final String? description;

  bool matches(String query) {
    final needle = query.trim().toLowerCase();
    if (needle.isEmpty || needle == '/') return true;
    final clean = needle.startsWith('/') ? needle.substring(1) : needle;
    final cleanTrigger = trigger.startsWith('/')
        ? trigger.substring(1).toLowerCase()
        : trigger.toLowerCase();
    return cleanTrigger.contains(clean) ||
        title.toLowerCase().contains(clean) ||
        (description?.toLowerCase().contains(clean) ?? false);
  }
}

/// Selectable model role option for the composer's model chip.
@immutable
class HugoModelOption {
  const HugoModelOption({
    required this.id,
    required this.label,
    this.roleLabel,
  });

  final String id;
  final String label;
  final String? roleLabel;
}

/// Approval policy mode shown on the composer's mode chip.
enum HugoApprovalMode {
  ask,
  auto,
  strict;

  String get displayLabel {
    switch (this) {
      case HugoApprovalMode.ask:
        return 'Ask';
      case HugoApprovalMode.auto:
        return 'Auto';
      case HugoApprovalMode.strict:
        return 'Strict';
    }
  }
}

/// Chat composer with attachments, slash menu, model and approval-mode chips,
/// cancel-run control, and SCREENS.md keys (`composer-send`, `attach-file`,
/// `run-cancel`, `conv-new`, `bot-model-pick`, `bot-mode-pick`).
class HugoComposer extends StatefulWidget {
  const HugoComposer({
    super.key,
    required this.onSend,
    this.onAttachFile,
    this.onRemoveAttachment,
    this.onCancelRun,
    this.onNewConversation,
    this.onSelectSlashCommand,
    this.onSelectModel,
    this.onSelectMode,
    this.attachments = const <HugoAttachment>[],
    this.slashCommands = const <HugoSlashCommand>[],
    this.modelOptions = const <HugoModelOption>[],
    this.selectedModelId,
    this.approvalMode = HugoApprovalMode.ask,
    this.isRunning = false,
    this.enabled = true,
    this.canSend = true,
    this.canChangeModel = true,
    this.canChangeMode = true,
    this.placeholder = 'Message bot or type / for commands...',
  });

  final FutureOr<void> Function(String text, List<HugoAttachment> attachments)
      onSend;
  final FutureOr<void> Function()? onAttachFile;
  final ValueChanged<HugoAttachment>? onRemoveAttachment;
  final FutureOr<void> Function()? onCancelRun;
  final FutureOr<void> Function()? onNewConversation;
  final ValueChanged<HugoSlashCommand>? onSelectSlashCommand;
  final ValueChanged<HugoModelOption>? onSelectModel;
  final ValueChanged<HugoApprovalMode>? onSelectMode;
  final List<HugoAttachment> attachments;
  final List<HugoSlashCommand> slashCommands;
  final List<HugoModelOption> modelOptions;
  final String? selectedModelId;
  final HugoApprovalMode approvalMode;
  final bool isRunning;
  final bool enabled;
  final bool canSend;
  final bool canChangeModel;
  final bool canChangeMode;
  final String placeholder;

  @override
  State<HugoComposer> createState() => _HugoComposerState();
}

class _HugoComposerState extends State<HugoComposer> {
  final TextEditingController _controller = TextEditingController();
  bool _sending = false;
  bool _slashDismissed = false;
  bool _modelMenuOpen = false;
  bool _modeMenuOpen = false;

  String get _text => _controller.text;

  bool get _canSubmit =>
      widget.enabled &&
      widget.canSend &&
      !_sending &&
      (_text.trim().isNotEmpty || widget.attachments.isNotEmpty);

  List<HugoSlashCommand> get _matchingSlashCommands {
    if (_slashDismissed || !_text.startsWith('/') || widget.slashCommands.isEmpty) {
      return const <HugoSlashCommand>[];
    }
    return widget.slashCommands
        .where((HugoSlashCommand cmd) => cmd.matches(_text))
        .toList();
  }

  HugoModelOption? get _activeModel {
    if (widget.modelOptions.isEmpty) return null;
    for (final opt in widget.modelOptions) {
      if (opt.id == widget.selectedModelId) return opt;
    }
    return widget.modelOptions.first;
  }

  @override
  void dispose() {
    _controller.dispose();
    super.dispose();
  }

  Future<void> _handleSend() async {
    if (!_canSubmit) return;
    final payload = _text.trim();
    final staged = List<HugoAttachment>.from(widget.attachments);
    setState(() {
      _sending = true;
      _modelMenuOpen = false;
      _modeMenuOpen = false;
    });
    try {
      await widget.onSend(payload, staged);
      if (!mounted) return;
      _controller.clear();
      setState(() {
        _sending = false;
        _slashDismissed = false;
      });
    } finally {
      if (mounted && _sending) {
        setState(() => _sending = false);
      }
    }
  }

  void _selectSlash(HugoSlashCommand cmd) {
    final nextText = '${cmd.trigger} ';
    _controller.value = TextEditingValue(
      text: nextText,
      selection: TextSelection.collapsed(offset: nextText.length),
    );
    setState(() {
      _slashDismissed = true;
    });
    widget.onSelectSlashCommand?.call(cmd);
  }

  @override
  Widget build(BuildContext context) {
    final hugo = context.hugoTheme;
    final tokens = hugo.tokens;
    final slashMatches = _matchingSlashCommands;
    final activeModel = _activeModel;

    return CallbackShortcuts(
      bindings: <ShortcutActivator, VoidCallback>{
        const SingleActivator(LogicalKeyboardKey.escape): () {
          setState(() {
            _slashDismissed = true;
            _modelMenuOpen = false;
            _modeMenuOpen = false;
          });
        },
      },
      child: DecoratedBox(
        key: const Key('composer'),
        decoration: BoxDecoration(
          color: tokens.surfaceCard,
          borderRadius: BorderRadius.circular(tokens.radiusLg),
          border: Border.all(
            color: tokens.fillBorderStrong,
            width: hugo.isHighContrast ? 2.0 : 1.0,
          ),
        ),
        child: Padding(
          padding: const EdgeInsets.all(12),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            mainAxisSize: MainAxisSize.min,
            children: <Widget>[
              if (slashMatches.isNotEmpty) ...<Widget>[
                DecoratedBox(
                  key: const Key('composer-slash-menu'),
                  decoration: BoxDecoration(
                    color: tokens.surfaceElevated,
                    borderRadius: BorderRadius.circular(tokens.radiusMd),
                    border: Border.all(color: tokens.fillBorderStrong),
                  ),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.stretch,
                    mainAxisSize: MainAxisSize.min,
                    children: <Widget>[
                      for (final cmd in slashMatches)
                        InkWell(
                          key: Key('slash-item-${cmd.id}'),
                          onTap: () => _selectSlash(cmd),
                          child: Padding(
                            padding: const EdgeInsets.symmetric(
                              horizontal: 10,
                              vertical: 8,
                            ),
                            child: Row(
                              children: <Widget>[
                                Text(
                                  cmd.trigger,
                                  style: TextStyle(
                                    fontFamily: tokens.typeFontMono
                                        .split(',')
                                        .first
                                        .trim(),
                                    fontSize: tokens.typeCaptionSize,
                                    fontWeight: hugoFontWeight(
                                      tokens.typeTitleWeight,
                                    ),
                                    color: hugo.accentColor,
                                  ),
                                ),
                                const SizedBox(width: 8),
                                Expanded(
                                  child: Text(
                                    cmd.description != null
                                        ? '${cmd.title} — ${cmd.description}'
                                        : cmd.title,
                                    maxLines: 1,
                                    overflow: TextOverflow.ellipsis,
                                    style: TextStyle(
                                      fontSize: tokens.typeCaptionSize,
                                      color: tokens.inkPrimary,
                                    ),
                                  ),
                                ),
                              ],
                            ),
                          ),
                        ),
                    ],
                  ),
                ),
                const SizedBox(height: 8),
              ],
              if (_modelMenuOpen && widget.modelOptions.isNotEmpty) ...<Widget>[
                DecoratedBox(
                  key: const Key('composer-model-menu'),
                  decoration: BoxDecoration(
                    color: tokens.surfaceElevated,
                    borderRadius: BorderRadius.circular(tokens.radiusMd),
                    border: Border.all(color: tokens.fillBorderStrong),
                  ),
                  child: Padding(
                    padding: const EdgeInsets.all(8),
                    child: Wrap(
                      spacing: 6,
                      runSpacing: 6,
                      children: <Widget>[
                        for (final opt in widget.modelOptions)
                          HugoChip(
                            key: Key('model-option-${opt.id}'),
                            label: opt.roleLabel != null
                                ? '${opt.label} (${opt.roleLabel})'
                                : opt.label,
                            selected: opt.id == activeModel?.id,
                            onTap: () {
                              setState(() => _modelMenuOpen = false);
                              widget.onSelectModel?.call(opt);
                            },
                          ),
                      ],
                    ),
                  ),
                ),
                const SizedBox(height: 8),
              ],
              if (_modeMenuOpen) ...<Widget>[
                DecoratedBox(
                  key: const Key('composer-mode-menu'),
                  decoration: BoxDecoration(
                    color: tokens.surfaceElevated,
                    borderRadius: BorderRadius.circular(tokens.radiusMd),
                    border: Border.all(color: tokens.fillBorderStrong),
                  ),
                  child: Padding(
                    padding: const EdgeInsets.all(8),
                    child: Wrap(
                      spacing: 6,
                      runSpacing: 6,
                      children: <Widget>[
                        for (final mode in HugoApprovalMode.values)
                          HugoChip(
                            key: Key('mode-option-${mode.name}'),
                            label: mode.displayLabel,
                            selected: mode == widget.approvalMode,
                            onTap: () {
                              setState(() => _modeMenuOpen = false);
                              widget.onSelectMode?.call(mode);
                            },
                          ),
                      ],
                    ),
                  ),
                ),
                const SizedBox(height: 8),
              ],
              if (widget.attachments.isNotEmpty) ...<Widget>[
                Wrap(
                  key: const Key('composer-attachments'),
                  spacing: 6,
                  runSpacing: 6,
                  children: <Widget>[
                    for (final file in widget.attachments)
                      HugoChip(
                        key: Key('attachment-${file.id}'),
                        label: file.sizeLabel != null
                            ? '${file.name} (${file.sizeLabel})'
                            : file.name,
                        icon: Icons.attach_file,
                        onDeleted: widget.onRemoveAttachment != null
                            ? () => widget.onRemoveAttachment!(file)
                            : null,
                      ),
                  ],
                ),
                const SizedBox(height: 8),
              ],
              ConstrainedBox(
                constraints: BoxConstraints(
                  maxHeight: tokens.controlComposerMaxHeight,
                ),
                child: TextField(
                  key: const Key('composer-input'),
                  controller: _controller,
                  enabled: widget.enabled && !_sending,
                  maxLines: 4,
                  minLines: 1,
                  onChanged: (String value) {
                    setState(() {
                      if (!value.startsWith('/')) {
                        _slashDismissed = false;
                      } else if (value == '/') {
                        _slashDismissed = false;
                      }
                    });
                  },
                  onSubmitted: (_) => _handleSend(),
                  style: TextStyle(
                    fontSize: tokens.typeBodySize,
                    height: tokens.typeBodyLineHeight / tokens.typeBodySize,
                    color: tokens.inkPrimary,
                  ),
                  cursorColor: hugo.accentColor,
                  decoration: InputDecoration(
                    isDense: true,
                    filled: true,
                    fillColor: tokens.fillSubtle,
                    hintText: widget.placeholder,
                    hintStyle: TextStyle(
                      fontSize: tokens.typeBodySize,
                      color: tokens.inkMuted,
                    ),
                    contentPadding: EdgeInsets.symmetric(
                      horizontal: tokens.controlPaddingXMd,
                      vertical: 10,
                    ),
                    border: OutlineInputBorder(
                      borderRadius: BorderRadius.circular(tokens.radiusMd),
                      borderSide: BorderSide(color: tokens.fillBorder),
                    ),
                    enabledBorder: OutlineInputBorder(
                      borderRadius: BorderRadius.circular(tokens.radiusMd),
                      borderSide: BorderSide(color: tokens.fillBorder),
                    ),
                    focusedBorder: OutlineInputBorder(
                      borderRadius: BorderRadius.circular(tokens.radiusMd),
                      borderSide: BorderSide(
                        color: tokens.inkFocusRing,
                        width: 2.0,
                      ),
                    ),
                  ),
                ),
              ),
              const SizedBox(height: 8),
              Wrap(
                spacing: 8,
                runSpacing: 8,
                alignment: WrapAlignment.spaceBetween,
                crossAxisAlignment: WrapCrossAlignment.center,
                children: <Widget>[
                  Wrap(
                    spacing: 6,
                    runSpacing: 6,
                    crossAxisAlignment: WrapCrossAlignment.center,
                    children: <Widget>[
                      if (widget.onAttachFile != null)
                        HugoButton(
                          key: const Key('attach-file'),
                          label: 'Attach',
                          leadingIcon: Icons.attach_file,
                          size: HugoButtonSize.sm,
                          variant: HugoButtonVariant.ghost,
                          onPressed: widget.enabled && !_sending
                              ? () {
                                  widget.onAttachFile!();
                                }
                              : null,
                        ),
                      if (activeModel != null)
                        HugoChip(
                          key: const Key('bot-model-pick'),
                          label: 'Model: ${activeModel.label}',
                          selected: _modelMenuOpen,
                          enabled: widget.enabled && widget.canChangeModel,
                          onTap: widget.enabled && widget.canChangeModel
                              ? () => setState(() {
                                    _modelMenuOpen = !_modelMenuOpen;
                                    _modeMenuOpen = false;
                                  })
                              : null,
                        ),
                      HugoChip(
                        key: const Key('bot-mode-pick'),
                        label: 'Mode: ${widget.approvalMode.displayLabel}',
                        selected: _modeMenuOpen,
                        enabled: widget.enabled && widget.canChangeMode,
                        onTap: widget.enabled && widget.canChangeMode
                            ? () => setState(() {
                                  _modeMenuOpen = !_modeMenuOpen;
                                  _modelMenuOpen = false;
                                })
                            : null,
                      ),
                      if (widget.onNewConversation != null)
                        HugoButton(
                          key: const Key('conv-new'),
                          label: 'New chat',
                          size: HugoButtonSize.sm,
                          variant: HugoButtonVariant.ghost,
                          onPressed: widget.enabled
                              ? () {
                                  widget.onNewConversation!();
                                }
                              : null,
                        ),
                    ],
                  ),
                  Wrap(
                    spacing: 8,
                    runSpacing: 8,
                    crossAxisAlignment: WrapCrossAlignment.center,
                    children: <Widget>[
                      if (widget.isRunning && widget.onCancelRun != null)
                        HugoButton(
                          key: const Key('run-cancel'),
                          label: 'Stop run',
                          size: HugoButtonSize.sm,
                          variant: HugoButtonVariant.danger,
                          onPressed: () {
                            widget.onCancelRun!();
                          },
                        ),
                      HugoButton(
                        key: const Key('composer-send'),
                        label: _sending ? 'Sending...' : 'Send',
                        size: HugoButtonSize.sm,
                        variant: HugoButtonVariant.primary,
                        onPressed: _canSubmit ? _handleSend : null,
                      ),
                    ],
                  ),
                ],
              ),
            ],
          ),
        ),
      ),
    );
  }
}
