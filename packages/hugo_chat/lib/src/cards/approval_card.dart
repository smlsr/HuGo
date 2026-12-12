import 'dart:async';

import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import 'card_shell.dart';

/// Normative approval choices from DESIGN.md §15 & SCREENS.md S04.
enum HugoApprovalAnswer {
  allowOnce,
  allowConversation,
  allowAlways,
  deny;

  String get displayLabel {
    switch (this) {
      case HugoApprovalAnswer.allowOnce:
        return 'Allowed once';
      case HugoApprovalAnswer.allowConversation:
        return 'Allowed for this conversation';
      case HugoApprovalAnswer.allowAlways:
        return 'Always allowed (rule saved)';
      case HugoApprovalAnswer.deny:
        return 'Denied';
    }
  }
}

/// Inline approval card displaying plain-language side-effect details and four
/// SCREENS.md S04 actions (`approval-allow-once`, `approval-allow-conversation`,
/// `approval-allow-always`, `approval-deny`).
///
/// When [recordedAnswer] is supplied initially or arrives on re-render (because
/// the card was answered elsewhere), all buttons are disabled and the recorded
/// answer is displayed prominently (UIF-FL-CHAT AC-2).
class HugoApprovalCard extends StatefulWidget {
  const HugoApprovalCard({
    super.key,
    required this.id,
    required this.actionKind,
    required this.summary,
    required this.onAnswer,
    this.details = const <String, String>{},
    this.recordedAnswer,
    this.recordedBy,
    this.canAnswer = true,
    this.canAllowAlways = true,
  });

  final String id;
  final String actionKind;
  final String summary;
  final Map<String, String> details;
  final HugoApprovalAnswer? recordedAnswer;
  final String? recordedBy;
  final FutureOr<void> Function(HugoApprovalAnswer answer) onAnswer;
  final bool canAnswer;
  final bool canAllowAlways;

  @override
  State<HugoApprovalCard> createState() => _HugoApprovalCardState();
}

class _HugoApprovalCardState extends State<HugoApprovalCard> {
  HugoApprovalAnswer? _localAnswer;
  bool _submitting = false;
  String? _errorMessage;

  HugoApprovalAnswer? get _effectiveAnswer =>
      widget.recordedAnswer ?? _localAnswer;

  @override
  void didUpdateWidget(HugoApprovalCard oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (widget.recordedAnswer != null && _submitting) {
      _submitting = false;
      _errorMessage = null;
    }
  }

  Future<void> _submit(HugoApprovalAnswer answer) async {
    if (_submitting || _effectiveAnswer != null || !widget.canAnswer) {
      return;
    }
    setState(() {
      _submitting = true;
      _errorMessage = null;
    });
    try {
      await widget.onAnswer(answer);
      if (!mounted) return;
      setState(() {
        _submitting = false;
        _localAnswer = answer;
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
    final answer = _effectiveAnswer;
    final buttonsEnabled =
        answer == null && !_submitting && widget.canAnswer;

    final HugoStatusKind statusKind;
    final String statusLabel;
    if (answer == null) {
      statusKind = HugoStatusKind.warn;
      statusLabel = 'Action: ${widget.actionKind}';
    } else if (answer == HugoApprovalAnswer.deny) {
      statusKind = HugoStatusKind.error;
      statusLabel = answer.displayLabel;
    } else {
      statusKind = HugoStatusKind.ok;
      statusLabel = answer.displayLabel;
    }

    return HugoChatCardShell(
      key: const Key('approval-card'),
      title: 'Approval required',
      subtitle: widget.summary,
      statusKind: statusKind,
      statusLabel: statusLabel,
      errorMessage: _errorMessage,
      body: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        mainAxisSize: MainAxisSize.min,
        children: <Widget>[
          if (widget.details.isNotEmpty)
            DecoratedBox(
              decoration: BoxDecoration(
                color: tokens.fillSubtle,
                borderRadius: BorderRadius.circular(tokens.radiusSm),
                border: Border.all(color: tokens.fillBorder),
              ),
              child: Padding(
                padding: const EdgeInsets.all(10),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  mainAxisSize: MainAxisSize.min,
                  children: <Widget>[
                    for (final entry in widget.details.entries)
                      Padding(
                        padding: const EdgeInsets.symmetric(vertical: 2),
                        child: Row(
                          crossAxisAlignment: CrossAxisAlignment.start,
                          children: <Widget>[
                            SizedBox(
                              width: 110,
                              child: Text(
                                entry.key,
                                style: TextStyle(
                                  fontSize: tokens.typeCaptionSize,
                                  fontWeight: hugoFontWeight(
                                    tokens.typeTitleWeight,
                                  ),
                                  color: tokens.inkSecondary,
                                ),
                              ),
                            ),
                            Expanded(
                              child: Text(
                                entry.value,
                                style: TextStyle(
                                  fontSize: tokens.typeCaptionSize,
                                  color: tokens.inkPrimary,
                                ),
                              ),
                            ),
                          ],
                        ),
                      ),
                  ],
                ),
              ),
            ),
          if (answer != null) ...<Widget>[
            const SizedBox(height: 8),
            DecoratedBox(
              key: const Key('approval-recorded-answer'),
              decoration: BoxDecoration(
                color: answer == HugoApprovalAnswer.deny
                    ? tokens.statusErrorSurface
                    : tokens.statusOkSurface,
                borderRadius: BorderRadius.circular(tokens.radiusSm),
                border: Border.all(
                  color: answer == HugoApprovalAnswer.deny
                      ? tokens.statusError
                      : tokens.statusOk,
                ),
              ),
              child: Padding(
                padding: const EdgeInsets.symmetric(
                  horizontal: 10,
                  vertical: 6,
                ),
                child: Text(
                  widget.recordedBy != null && widget.recordedBy!.isNotEmpty
                      ? '${answer.displayLabel} by ${widget.recordedBy}'
                      : answer.displayLabel,
                  style: TextStyle(
                    fontSize: tokens.typeCaptionSize,
                    fontWeight: hugoFontWeight(tokens.typeTitleWeight),
                    color: answer == HugoApprovalAnswer.deny
                        ? tokens.statusError
                        : tokens.statusOk,
                  ),
                ),
              ),
            ),
          ],
          if (answer == HugoApprovalAnswer.allowConversation) ...<Widget>[
            const SizedBox(height: 6),
            Text(
              'Conversation grant active for ${widget.actionKind}.',
              key: const Key('approval-grant-banner'),
              style: TextStyle(
                fontSize: tokens.typeCaptionSize,
                color: tokens.statusOk,
              ),
            ),
          ],
        ],
      ),
      actions: <Widget>[
        HugoButton(
          key: const Key('approval-allow-once'),
          label: _submitting ? 'Submitting...' : 'Allow once',
          variant: HugoButtonVariant.primary,
          size: HugoButtonSize.sm,
          onPressed: buttonsEnabled
              ? () => _submit(HugoApprovalAnswer.allowOnce)
              : null,
        ),
        HugoButton(
          key: const Key('approval-allow-conversation'),
          label: 'Allow for this conversation',
          variant: HugoButtonVariant.secondary,
          size: HugoButtonSize.sm,
          onPressed: buttonsEnabled
              ? () => _submit(HugoApprovalAnswer.allowConversation)
              : null,
        ),
        if (widget.canAllowAlways)
          HugoButton(
            key: const Key('approval-allow-always'),
            label: 'Always allow here',
            variant: HugoButtonVariant.secondary,
            size: HugoButtonSize.sm,
            onPressed: buttonsEnabled
                ? () => _submit(HugoApprovalAnswer.allowAlways)
                : null,
          ),
        HugoButton(
          key: const Key('approval-deny'),
          label: 'Deny',
          variant: HugoButtonVariant.danger,
          size: HugoButtonSize.sm,
          onPressed: buttonsEnabled
              ? () => _submit(HugoApprovalAnswer.deny)
              : null,
        ),
      ],
    );
  }
}
