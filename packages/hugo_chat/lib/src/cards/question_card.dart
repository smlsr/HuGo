import 'dart:async';

import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import 'card_shell.dart';

/// Selectable answer option for [HugoQuestionCard].
@immutable
class HugoQuestionOption {
  const HugoQuestionOption({
    required this.id,
    required this.label,
    this.description,
  });

  final String id;
  final String label;
  final String? description;
}

/// Inline multiple-choice / free-text question card (`ask_user` & onboarding).
class HugoQuestionCard extends StatefulWidget {
  const HugoQuestionCard({
    super.key,
    required this.id,
    required this.question,
    required this.onAnswer,
    this.options = const <HugoQuestionOption>[],
    this.allowCustomAnswer = true,
    this.recordedAnswer,
    this.canAnswer = true,
  });

  final String id;
  final String question;
  final List<HugoQuestionOption> options;
  final bool allowCustomAnswer;
  final String? recordedAnswer;
  final FutureOr<void> Function(String answer) onAnswer;
  final bool canAnswer;

  @override
  State<HugoQuestionCard> createState() => _HugoQuestionCardState();
}

class _HugoQuestionCardState extends State<HugoQuestionCard> {
  final TextEditingController _customController = TextEditingController();
  String? _selectedOption;
  String? _localAnswer;
  bool _submitting = false;
  String? _errorMessage;

  String? get _effectiveAnswer => widget.recordedAnswer ?? _localAnswer;

  @override
  void dispose() {
    _customController.dispose();
    super.dispose();
  }

  Future<void> _submit(String value) async {
    final trimmed = value.trim();
    if (trimmed.isEmpty ||
        _submitting ||
        _effectiveAnswer != null ||
        !widget.canAnswer) {
      return;
    }
    setState(() {
      _submitting = true;
      _errorMessage = null;
    });
    try {
      await widget.onAnswer(trimmed);
      if (!mounted) return;
      setState(() {
        _submitting = false;
        _localAnswer = trimmed;
      });
    } catch (err) {
      if (!mounted) return;
      setState(() {
        _submitting = false;
        _errorMessage = err.toString();
      });
    }
  }

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final answered = _effectiveAnswer != null;
    final enabled = !answered && !_submitting && widget.canAnswer;

    return HugoChatCardShell(
      key: const Key('question-card'),
      title: 'Question from bot',
      subtitle: widget.question,
      statusKind: answered ? HugoStatusKind.ok : HugoStatusKind.info,
      statusLabel: answered ? 'Answered' : 'Awaiting reply',
      errorMessage: _errorMessage,
      body: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        mainAxisSize: MainAxisSize.min,
        children: <Widget>[
          if (widget.options.isNotEmpty)
            Wrap(
              spacing: 8,
              runSpacing: 8,
              children: <Widget>[
                for (final opt in widget.options)
                  HugoChip(
                    key: Key('question-option-${opt.id}'),
                    label: opt.label,
                    selected:
                        _selectedOption == opt.label ||
                        _effectiveAnswer == opt.label,
                    enabled: enabled,
                    onTap: enabled
                        ? () {
                            setState(() {
                              _selectedOption = opt.label;
                              _customController.clear();
                            });
                          }
                        : null,
                  ),
              ],
            ),
          if (widget.allowCustomAnswer && !answered) ...<Widget>[
            const SizedBox(height: 10),
            HugoTextField(
              key: const Key('question-custom-input'),
              controller: _customController,
              hintText: 'Or type a custom answer...',
              enabled: enabled,
              onChanged: (String v) {
                if (v.isNotEmpty && _selectedOption != null) {
                  setState(() => _selectedOption = null);
                } else {
                  setState(() {});
                }
              },
              onSubmitted: _submit,
            ),
          ],
          if (answered) ...<Widget>[
            const SizedBox(height: 8),
            Text(
              'Recorded answer: $_effectiveAnswer',
              key: const Key('question-recorded-answer'),
              style: TextStyle(
                fontSize: tokens.typeCaptionSize,
                fontWeight: hugoFontWeight(tokens.typeTitleWeight),
                color: tokens.statusOk,
              ),
            ),
          ],
        ],
      ),
      actions: <Widget>[
        HugoButton(
          key: const Key('question-submit'),
          label: answered ? 'Answered' : 'Submit answer',
          size: HugoButtonSize.sm,
          variant: HugoButtonVariant.primary,
          onPressed: enabled &&
                  ((_selectedOption != null && _selectedOption!.isNotEmpty) ||
                      _customController.text.trim().isNotEmpty)
              ? () => _submit(
                  _customController.text.trim().isNotEmpty
                      ? _customController.text.trim()
                      : _selectedOption!,
                )
              : null,
        ),
      ],
    );
  }
}
