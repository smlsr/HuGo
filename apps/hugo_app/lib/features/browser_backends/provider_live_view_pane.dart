import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';
import 'package:uuid/uuid.dart';

import '../../app/auth_state.dart';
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
  bool _queued = false;
  bool _busy = false;
  String? _statusMessage;
  String? _errorMessage;

  bool get _isQueued => _queued || _request.queued == true;
  bool get _isFinished => _request.status == 'finished' && !_isQueued;
  bool get _isCancelled => _request.status == 'cancelled';
  bool get _isTerminal => _isFinished || _isCancelled || _isQueued;

  void _syncFromWidget(SignInRequest req) {
    _request = req;
    _queued = req.queued == true;
    _isTakenOver = (req.status == 'taken_over') ||
        (req.takeoverHolder != null && req.takeoverHolder!.isNotEmpty);
    if (_isTerminal) {
      _isTakenOver = false;
    }
  }

  @override
  void initState() {
    super.initState();
    _syncFromWidget(widget.signInRequest);
  }

  @override
  void didUpdateWidget(covariant ProviderLiveViewPane oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.signInRequest != widget.signInRequest) {
      setState(() {
        _syncFromWidget(widget.signInRequest);
        _errorMessage = null;
      });
    }
  }

  Future<void> _handleTakeOver() async {
    if (_busy || _isTerminal) return;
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
        _isTakenOver = !_isTerminal;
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
    if (_busy || !_isTakenOver || _isTerminal) return;
    widget.onHandBack?.call();
    setState(() {
      _isTakenOver = false;
      _statusMessage = 'Control handed back to agent';
    });
  }

  Future<void> _handleFinish() async {
    if (_busy || _isTerminal) return;
    setState(() {
      _busy = true;
      _errorMessage = null;
    });
    try {
      SignInRequest? updated;
      bool acceptedQueued = false;
      if (widget.onFinish != null) {
        updated = await widget.onFinish!(_request);
        acceptedQueued = updated?.queued == true;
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
        acceptedQueued = resp.statusCode == 202 || updated?.queued == true;
      }
      if (!mounted) return;
      setState(() {
        if (acceptedQueued) {
          _request = updated ?? _request;
          _queued = true;
          _isTakenOver = false;
          _busy = false;
          _statusMessage =
              'Sign-in finish queued (202 Accepted) — waiting for offline host to confirm';
        } else {
          _request = updated ?? _request.copyWith(status: 'finished');
          _queued = false;
          _isTakenOver = false;
          _busy = false;
          _statusMessage = 'Sign-in finished cleanly';
        }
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
    final perms = ref.watch(shellPermissionsProvider).maybeWhen(
          data: (ShellPermissions p) => p,
          orElse: ShellPermissions.empty,
        );
    final canSignInWrite = perms.can('sign_in', 'write');
    final isProviderLiveView =
        _request.handoffMode == SignInRequestHandoffModeEnum.providerLiveView;

    final HugoStatusKind pillKind;
    final String pillLabel;
    if (_isQueued) {
      pillKind = HugoStatusKind.info;
      pillLabel = 'Queued (202)';
    } else if (_isFinished) {
      pillKind = HugoStatusKind.ok;
      pillLabel = 'Completed';
    } else if (_isCancelled) {
      pillKind = HugoStatusKind.idle;
      pillLabel = 'Cancelled';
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
            if (canSignInWrite) ...<Widget>[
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
                        (_busy || _isTerminal) ? null : _handleTakeOver,
                  ),
                  HugoButton(
                    key: const ValueKey<String>('screen-handback'),
                    label: 'Hand back',
                    variant: HugoButtonVariant.secondary,
                    onPressed: (_busy || !_isTakenOver || _isTerminal)
                        ? null
                        : _handleHandBack,
                  ),
                  HugoButton(
                    key: const ValueKey<String>('signin-finish'),
                    label: 'Finish sign-in',
                    variant: HugoButtonVariant.primary,
                    onPressed: (_busy || _isTerminal) ? null : _handleFinish,
                  ),
                ],
              ),
            ],
          ],
        ),
      ),
    );
  }
}
