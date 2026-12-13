import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';
import 'package:uuid/uuid.dart';

import 'controller.dart';

/// Reusable `S07 Live computer` pane rendered whenever a [SignInRequest] uses
/// `handoff_mode == provider_live_view` (Browserbase / Kernel signed Live View
/// handoff, `CR-007`, `D-047`, `D-048`).
class ProviderLiveViewPane extends ConsumerStatefulWidget {
  const ProviderLiveViewPane({
    super.key,
    required this.signInRequest,
    this.onOpenLiveViewUrl,
    this.onTakeOver,
    this.onHandBack,
    this.onFinish,
  });

  final SignInRequest signInRequest;
  final ValueChanged<String>? onOpenLiveViewUrl;
  final Future<SignInRequest?> Function(SignInRequest request)? onTakeOver;
  final VoidCallback? onHandBack;
  final Future<SignInRequest?> Function(SignInRequest request)? onFinish;

  @override
  ConsumerState<ProviderLiveViewPane> createState() =>
      _ProviderLiveViewPaneState();
}

class _ProviderLiveViewPaneState extends ConsumerState<ProviderLiveViewPane> {
  static const Uuid _uuid = Uuid();

  late SignInRequest _request;
  bool _isTakenOver = false;
  bool _isFinished = false;
  bool _busy = false;
  String? _statusMessage;
  String? _errorMessage;

  @override
  void initState() {
    super.initState();
    _request = widget.signInRequest;
    _isTakenOver = (_request.status == 'taken_over') ||
        (_request.takeoverHolder != null &&
            _request.takeoverHolder!.isNotEmpty);
    _isFinished = _request.status == 'finished';
  }

  Future<void> _handleTakeOver() async {
    if (_busy || _isFinished) return;
    setState(() {
      _busy = true;
      _errorMessage = null;
    });
    try {
      SignInRequest? updated;
      if (widget.onTakeOver != null) {
        updated = await widget.onTakeOver!(_request);
      } else if (_request.id != null && _request.id!.isNotEmpty) {
        final api = ref.read(browserSigninApiProvider);
        final resp = await api.takeOverSignIn(
          requestId: _request.id!,
          idempotencyKey: _uuid.v4(),
          signInTakeOverInput: SignInTakeOverInput(
            handoffMode: SignInTakeOverInputHandoffModeEnum.providerLiveView,
          ),
        );
        updated = resp.data;
      }
      final next = updated ?? _request;
      final liveUrl = next.liveViewUrl ?? _request.liveViewUrl;
      if (liveUrl != null && liveUrl.isNotEmpty) {
        widget.onOpenLiveViewUrl?.call(liveUrl);
      }
      if (!mounted) return;
      setState(() {
        _request = next;
        _isTakenOver = true;
        _busy = false;
        _statusMessage = liveUrl != null && liveUrl.isNotEmpty
            ? 'Live View session opened: $liveUrl'
            : 'Live View takeover active';
      });
    } catch (err) {
      if (!mounted) return;
      setState(() {
        _busy = false;
        _errorMessage = 'Takeover failed: $err';
      });
    }
  }

  void _handleHandBack() {
    if (_busy || !_isTakenOver || _isFinished) return;
    widget.onHandBack?.call();
    setState(() {
      _isTakenOver = false;
      _statusMessage = 'Control handed back to agent';
    });
  }

  Future<void> _handleFinish() async {
    if (_busy || _isFinished) return;
    setState(() {
      _busy = true;
      _errorMessage = null;
    });
    try {
      SignInRequest? updated;
      if (widget.onFinish != null) {
        updated = await widget.onFinish!(_request);
      } else if (_request.id != null && _request.id!.isNotEmpty) {
        final api = ref.read(browserSigninApiProvider);
        final resp = await api.finishSignIn(
          requestId: _request.id!,
          idempotencyKey: _uuid.v4(),
          signInFinishInput: SignInFinishInput(
            note: 'Completed via ProviderLiveViewPane',
          ),
        );
        updated = resp.data;
      }
      if (!mounted) return;
      setState(() {
        _request = updated ?? _request;
        _isTakenOver = false;
        _isFinished = true;
        _busy = false;
        _statusMessage = 'Sign-in finished cleanly';
      });
    } catch (err) {
      if (!mounted) return;
      setState(() {
        _busy = false;
        _errorMessage = 'Finish sign-in failed: $err';
      });
    }
  }

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final isProviderLiveView =
        _request.handoffMode == SignInRequestHandoffModeEnum.providerLiveView;

    final HugoStatusKind pillKind;
    final String pillLabel;
    if (_isFinished) {
      pillKind = HugoStatusKind.ok;
      pillLabel = 'Completed';
    } else if (_isTakenOver) {
      pillKind = HugoStatusKind.info;
      pillLabel = 'Taken over';
    } else {
      pillKind = HugoStatusKind.warn;
      pillLabel = 'Sign-in required';
    }

    return DecoratedBox(
      key: const ValueKey<String>('provider-live-view-pane'),
      decoration: BoxDecoration(
        color: tokens.surfaceCard,
        borderRadius: BorderRadius.circular(tokens.radiusLg),
        border: Border.all(color: tokens.fillBorderStrong),
      ),
      child: Padding(
        padding: const EdgeInsets.all(16),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          mainAxisSize: MainAxisSize.min,
          children: <Widget>[
            Row(
              children: <Widget>[
                Expanded(
                  child: Text(
                    'Provider Live View · ${_request.site ?? "Cloud browser"}',
                    style: Theme.of(context).textTheme.titleMedium,
                  ),
                ),
                HugoStatusPill(kind: pillKind, label: pillLabel),
              ],
            ),
            const SizedBox(height: 6),
            Text(
              'Backend: ${_request.backendKind?.value ?? "managed-cloud"} · '
              'Handoff: ${isProviderLiveView ? "provider_live_view" : (_request.handoffMode?.value ?? "standard")}',
              style: TextStyle(
                fontSize: tokens.typeCaptionSize,
                color: tokens.inkSecondary,
              ),
            ),
            if (_request.liveViewUrl != null &&
                _request.liveViewUrl!.isNotEmpty) ...<Widget>[
              const SizedBox(height: 8),
              Text(
                'Signed Live View URL: ${_request.liveViewUrl}',
                key: const ValueKey<String>('provider-live-view-url'),
                style: TextStyle(
                  fontSize: tokens.typeCaptionSize,
                  color: tokens.inkPrimary,
                ),
              ),
            ],
            if (_statusMessage != null) ...<Widget>[
              const SizedBox(height: 8),
              Text(
                _statusMessage!,
                key: const ValueKey<String>('provider-live-view-status'),
                style: TextStyle(
                  fontSize: tokens.typeBodySize,
                  color: tokens.inkPrimary,
                ),
              ),
            ],
            if (_errorMessage != null) ...<Widget>[
              const SizedBox(height: 8),
              Text(
                _errorMessage!,
                style: TextStyle(
                  fontSize: tokens.typeBodySize,
                  color: tokens.statusError,
                ),
              ),
            ],
            const SizedBox(height: 12),
            Wrap(
              spacing: 8,
              runSpacing: 8,
              children: <Widget>[
                HugoButton(
                  key: const ValueKey<String>('screen-takeover'),
                  label: _isTakenOver ? 'Live View open' : 'Take over',
                  loading: _busy,
                  onPressed:
                      (_busy || _isFinished) ? null : _handleTakeOver,
                ),
                HugoButton(
                  key: const ValueKey<String>('screen-handback'),
                  label: 'Hand back',
                  variant: HugoButtonVariant.secondary,
                  onPressed: (_busy || !_isTakenOver || _isFinished)
                      ? null
                      : _handleHandBack,
                ),
                HugoButton(
                  key: const ValueKey<String>('signin-finish'),
                  label: 'Finish sign-in',
                  variant: HugoButtonVariant.primary,
                  onPressed: (_busy || _isFinished) ? null : _handleFinish,
                ),
              ],
            ),
          ],
        ),
      ),
    );
  }
}
