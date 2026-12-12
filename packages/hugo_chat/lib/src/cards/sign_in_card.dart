import 'dart:async';

import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import 'card_shell.dart';

/// Browser sign-in handoff card (`request_sign_in`) carrying `Key('screen-takeover')`
/// and `Key('signin-finish')` matching SCREENS.md S07.
class HugoSignInCard extends StatefulWidget {
  const HugoSignInCard({
    super.key,
    required this.site,
    required this.reason,
    required this.onTakeOver,
    required this.onFinish,
    this.onCancel,
    this.takenOver = false,
    this.completed = false,
    this.canControl = true,
  });

  final String site;
  final String reason;
  final FutureOr<void> Function() onTakeOver;
  final FutureOr<void> Function() onFinish;
  final FutureOr<void> Function()? onCancel;
  final bool takenOver;
  final bool completed;
  final bool canControl;

  @override
  State<HugoSignInCard> createState() => _HugoSignInCardState();
}

class _HugoSignInCardState extends State<HugoSignInCard> {
  bool _busy = false;
  bool _localTakenOver = false;
  bool _localCompleted = false;
  bool _cancelled = false;
  String? _errorMessage;

  bool get _isTakenOver => widget.takenOver || _localTakenOver;
  bool get _isCompleted => widget.completed || _localCompleted;

  Future<void> _run(
    FutureOr<void> Function() fn, {
    bool setTakenOver = false,
    bool setCompleted = false,
    bool setCancelled = false,
  }) async {
    if (_busy || _isCompleted || _cancelled || !widget.canControl) return;
    setState(() {
      _busy = true;
      _errorMessage = null;
    });
    try {
      await fn();
      if (!mounted) return;
      setState(() {
        _busy = false;
        if (setTakenOver) _localTakenOver = true;
        if (setCompleted) _localCompleted = true;
        if (setCancelled) _cancelled = true;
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
    final active = !_isCompleted && !_cancelled && !_busy && widget.canControl;

    final HugoStatusKind statusKind;
    final String statusLabel;
    if (_isCompleted) {
      statusKind = HugoStatusKind.ok;
      statusLabel = 'Signed in';
    } else if (_cancelled) {
      statusKind = HugoStatusKind.idle;
      statusLabel = 'Cancelled';
    } else if (_isTakenOver) {
      statusKind = HugoStatusKind.info;
      statusLabel = 'You are signing in';
    } else {
      statusKind = HugoStatusKind.warn;
      statusLabel = 'Sign-in needed';
    }

    return HugoChatCardShell(
      key: const Key('sign-in-card'),
      title: 'Sign in to ${widget.site}',
      subtitle: widget.reason,
      statusKind: statusKind,
      statusLabel: statusLabel,
      errorMessage: _errorMessage,
      actions: <Widget>[
        HugoButton(
          key: const Key('screen-takeover'),
          label: _isTakenOver ? 'Taking over' : 'Take over to sign in',
          size: HugoButtonSize.sm,
          variant: HugoButtonVariant.primary,
          onPressed: active && !_isTakenOver
              ? () => _run(widget.onTakeOver, setTakenOver: true)
              : null,
        ),
        HugoButton(
          key: const Key('signin-finish'),
          label: _isCompleted ? 'Signed in' : "I'm signed in",
          size: HugoButtonSize.sm,
          variant: HugoButtonVariant.secondary,
          onPressed: active
              ? () => _run(widget.onFinish, setCompleted: true)
              : null,
        ),
        if (widget.onCancel != null)
          HugoButton(
            key: const Key('signin-cancel'),
            label: 'Cancel',
            size: HugoButtonSize.sm,
            variant: HugoButtonVariant.ghost,
            onPressed: active
                ? () => _run(widget.onCancel!, setCancelled: true)
                : null,
          ),
      ],
    );
  }
}
