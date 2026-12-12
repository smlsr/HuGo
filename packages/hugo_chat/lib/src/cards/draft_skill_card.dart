import 'dart:async';

import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import 'card_shell.dart';

/// Compiled teach-by-demo draft skill shown on [HugoDraftSkillCard].
@immutable
class HugoDraftSkillData {
  const HugoDraftSkillData({
    required this.id,
    required this.name,
    required this.whenToUse,
    required this.steps,
    this.inputs = const <String>[],
  });

  final String id;
  final String name;
  final String whenToUse;
  final List<String> inputs;
  final List<String> steps;
}

/// Inline draft-skill card with `Key('draft-save')` and `Key('draft-test')`
/// matching SCREENS.md S09, plus optional `Key('draft-add-routine')`.
class HugoDraftSkillCard extends StatefulWidget {
  const HugoDraftSkillCard({
    super.key,
    required this.draft,
    required this.onSave,
    required this.onTest,
    this.onAddToRoutine,
    this.saved = false,
    this.canSave = true,
    this.canTest = true,
  });

  final HugoDraftSkillData draft;
  final FutureOr<void> Function(String editedName) onSave;
  final FutureOr<void> Function() onTest;
  final FutureOr<void> Function()? onAddToRoutine;
  final bool saved;
  final bool canSave;
  final bool canTest;

  @override
  State<HugoDraftSkillCard> createState() => _HugoDraftSkillCardState();
}

class _HugoDraftSkillCardState extends State<HugoDraftSkillCard> {
  late final TextEditingController _nameController;
  bool _busy = false;
  bool _localSaved = false;
  bool _tested = false;
  String? _errorMessage;

  bool get _isSaved => widget.saved || _localSaved;

  @override
  void initState() {
    super.initState();
    _nameController = TextEditingController(text: widget.draft.name);
  }

  @override
  void dispose() {
    _nameController.dispose();
    super.dispose();
  }

  Future<void> _runAction(FutureOr<void> Function() fn, {bool markSaved = false, bool markTested = false}) async {
    if (_busy) return;
    setState(() {
      _busy = true;
      _errorMessage = null;
    });
    try {
      await fn();
      if (!mounted) return;
      setState(() {
        _busy = false;
        if (markSaved) _localSaved = true;
        if (markTested) _tested = true;
      });
    } catch (err) {
      if (!mounted) return;
      setState(() {
        _busy = false;
        _errorMessage = err.toString();
      });
    }
  }

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;

    final HugoStatusKind statusKind;
    final String statusLabel;
    if (_isSaved) {
      statusKind = HugoStatusKind.ok;
      statusLabel = 'Saved';
    } else if (_tested) {
      statusKind = HugoStatusKind.info;
      statusLabel = 'Test started';
    } else {
      statusKind = HugoStatusKind.warn;
      statusLabel = 'Draft skill';
    }

    return HugoChatCardShell(
      key: const Key('draft-skill-card'),
      title: 'Draft skill ready',
      subtitle: widget.draft.whenToUse,
      statusKind: statusKind,
      statusLabel: statusLabel,
      errorMessage: _errorMessage,
      body: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        mainAxisSize: MainAxisSize.min,
        children: <Widget>[
          HugoTextField(
            key: const Key('draft-skill-name-input'),
            controller: _nameController,
            label: 'Skill name',
            enabled: !_isSaved && !_busy && widget.canSave,
          ),
          if (widget.draft.inputs.isNotEmpty) ...<Widget>[
            const SizedBox(height: 8),
            Wrap(
              spacing: 6,
              runSpacing: 6,
              children: <Widget>[
                for (final input in widget.draft.inputs)
                  HugoChip(label: input, enabled: false),
              ],
            ),
          ],
          if (widget.draft.steps.isNotEmpty) ...<Widget>[
            const SizedBox(height: 8),
            for (var i = 0; i < widget.draft.steps.length; i++)
              Padding(
                padding: const EdgeInsets.symmetric(vertical: 2),
                child: Text(
                  '${i + 1}. ${widget.draft.steps[i]}',
                  style: TextStyle(
                    fontSize: tokens.typeCaptionSize,
                    color: tokens.inkPrimary,
                  ),
                ),
              ),
          ],
        ],
      ),
      actions: <Widget>[
        HugoButton(
          key: const Key('draft-save'),
          label: _isSaved ? 'Saved' : 'Save skill',
          size: HugoButtonSize.sm,
          variant: HugoButtonVariant.primary,
          onPressed: !_isSaved && !_busy && widget.canSave
              ? () => _runAction(
                  () => widget.onSave(_nameController.text.trim()),
                  markSaved: true,
                )
              : null,
        ),
        HugoButton(
          key: const Key('draft-test'),
          label: 'Test',
          size: HugoButtonSize.sm,
          variant: HugoButtonVariant.secondary,
          onPressed: !_busy && widget.canTest
              ? () => _runAction(widget.onTest, markTested: true)
              : null,
        ),
        if (widget.onAddToRoutine != null)
          HugoButton(
            key: const Key('draft-add-routine'),
            label: 'Add to routine',
            size: HugoButtonSize.sm,
            variant: HugoButtonVariant.ghost,
            onPressed: !_busy ? () => _runAction(widget.onAddToRoutine!) : null,
          ),
      ],
    );
  }
}
