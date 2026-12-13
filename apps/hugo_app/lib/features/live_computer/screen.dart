import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_chat/hugo_chat.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/router.dart';
import '../../app/screen_state.dart';
import '../../app/shell.dart';
import 'controller.dart';

/// S07 Live Computer (`/computers/:computerId/live`).
///
/// Renders the companion live screen stream (`HugoLiveScreen`) with pinch zoom,
/// human takeover/handback (`screen-takeover`, `screen-handback`), browser
/// restart (`browser-restart`), and interactive sign-in handoff completion
/// (`signin-finish`, `signin-cancel`) across `box_screencast`,
/// `provider_live_view`, and `local_host_window` modes.
class LiveComputerScreen extends ConsumerWidget {
  const LiveComputerScreen({
    super.key,
    required this.computerId,
    this.animateSkeleton = true,
  });

  final String computerId;
  final bool animateSkeleton;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final state = ref.watch(liveComputerControllerProvider(computerId));
    final controller =
        ref.read(liveComputerControllerProvider(computerId).notifier);
    final perms = ref.watch(shellPermissionsProvider).maybeWhen(
          data: (ShellPermissions value) => value,
          orElse: ShellPermissions.empty,
        );
    final canControlScreen = perms.can('computer', 'control');
    final canManageSignIn = perms.can('sign_in', 'write');

    return KeyedSubtree(
      key: const Key('live-computer-page'),
      child: SizedBox.expand(
        key: const Key('screen-live-computer'),
        child: HugoScreenStateView(
          status: state.status,
          title: 'Live computer · $computerId',
          emptyMessage:
              'This companion computer is stopped or unavailable. Wake it to stream the screen.',
          errorMessage:
              state.errorMessage ?? 'Unable to connect to the live computer.',
          offlineMessage: state.offlineBanner ??
              'Offline — live screen stream paused until reconnected.',
          onRetry: controller.refresh,
          animateSkeleton: animateSkeleton,
          readyChild: _LiveComputerBody(
            computerId: computerId,
            state: state,
            controller: controller,
            canControlScreen: canControlScreen,
            canManageSignIn: canManageSignIn,
          ),
        ),
      ),
    );
  }
}

class _LiveComputerBody extends StatelessWidget {
  const _LiveComputerBody({
    required this.computerId,
    required this.state,
    required this.controller,
    required this.canControlScreen,
    required this.canManageSignIn,
  });

  final String computerId;
  final LiveComputerState state;
  final LiveComputerController controller;
  final bool canControlScreen;
  final bool canManageSignIn;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final activeSignIn = state.activeSignInRequest;
    final session = controller.session;

    return LayoutBuilder(
      builder: (BuildContext ctx, BoxConstraints constraints) {
        final isWide = constraints.maxWidth >= kShellWideBreakpoint;

        final screenPanel = Column(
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
                      'Live computer',
                      style: TextStyle(
                        fontSize: tokens.typeHeadingSize,
                        fontWeight: hugoFontWeight(tokens.typeHeadingWeight),
                        color: tokens.inkPrimary,
                      ),
                    ),
                    const SizedBox(height: 4),
                    Text(
                      state.computerDisplayName,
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
                  crossAxisAlignment: WrapCrossAlignment.center,
                  children: <Widget>[
                    HugoStatusPill(
                      kind: state.takenOver
                          ? HugoStatusKind.warn
                          : HugoStatusKind.ok,
                      label: state.takenOver
                          ? 'Human takeover'
                          : (state.computer?.state ?? 'running'),
                    ),
                    if (!canControlScreen)
                      HugoStatusPill(
                        key: const Key('live-computer-read-only-pill'),
                        kind: HugoStatusKind.idle,
                        label: 'View only',
                      ),
                    HugoButton(
                      key: const Key('live-open-tools'),
                      label: 'Terminal & files',
                      variant: HugoButtonVariant.ghost,
                      size: HugoButtonSize.sm,
                      onPressed: () {
                        final router = GoRouter.maybeOf(ctx);
                        router?.go(HugoRoutes.computerToolsPath(computerId));
                      },
                    ),
                  ],
                ),
              ],
            ),
            if (state.actionError != null &&
                state.actionError!.isNotEmpty) ...<Widget>[
              const SizedBox(height: 12),
              DecoratedBox(
                key: const Key('live-computer-action-error'),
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
            if (state.browserRestartNotice != null &&
                state.browserRestartNotice!.isNotEmpty) ...<Widget>[
              const SizedBox(height: 12),
              DecoratedBox(
                key: const Key('browser-restart-banner'),
                decoration: BoxDecoration(
                  color: tokens.statusOkSurface,
                  borderRadius: BorderRadius.circular(tokens.radiusSm),
                  border: Border.all(color: tokens.statusOk),
                ),
                child: Padding(
                  padding:
                      const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
                  child: Text(
                    state.browserRestartNotice!,
                    style: TextStyle(
                      fontSize: tokens.typeBodySize,
                      color: tokens.statusOk,
                    ),
                  ),
                ),
              ),
            ],
            if (state.signInNotice != null &&
                state.signInNotice!.isNotEmpty) ...<Widget>[
              const SizedBox(height: 12),
              DecoratedBox(
                key: const Key('signin-status-banner'),
                decoration: BoxDecoration(
                  color: tokens.statusInfoSurface,
                  borderRadius: BorderRadius.circular(tokens.radiusSm),
                  border: Border.all(color: tokens.statusInfo),
                ),
                child: Padding(
                  padding:
                      const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
                  child: Text(
                    state.signInNotice!,
                    style: TextStyle(
                      fontSize: tokens.typeBodySize,
                      color: tokens.inkPrimary,
                    ),
                  ),
                ),
              ),
            ],
            const SizedBox(height: 14),
            HugoLiveScreen(
              computerName: state.computerDisplayName,
              streamState: state.streamState,
              takenOver: state.takenOver,
              frameStream: session?.frames,
              initialFrame: session?.initialFrame,
              canControl: canControlScreen && !state.restartingBrowser,
              onTakeOver: canControlScreen ? controller.takeOver : null,
              onHandBack: canControlScreen ? controller.handBack : null,
              onRestartBrowser:
                  canControlScreen ? controller.restartBrowser : null,
              onInput: canControlScreen ? controller.sendInput : null,
            ),
          ],
        );

        final signInPanel = activeSignIn != null
            ? _SignInHandoffPanel(
                request: activeSignIn,
                takenOver: state.takenOver,
                busy: state.busySignIn,
                hasLiveViewSession: state.activeLiveViewUrl != null &&
                    state.activeLiveViewUrl!.isNotEmpty,
                liveViewExpiresAt: state.activeLiveViewExpiresAt ??
                    activeSignIn.liveViewExpiresAt,
                canManageSignIn: canManageSignIn,
                onFinish: canManageSignIn && activeSignIn.id != null
                    ? () => controller.finishSignIn(activeSignIn.id!)
                    : null,
                onCancel: canManageSignIn && activeSignIn.id != null
                    ? () => controller.cancelSignIn(activeSignIn.id!)
                    : null,
              )
            : null;

        return SingleChildScrollView(
          padding: const EdgeInsets.all(20),
          child: isWide && signInPanel != null
              ? Row(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: <Widget>[
                    Expanded(flex: 7, child: screenPanel),
                    const SizedBox(width: 20),
                    Expanded(flex: 4, child: signInPanel),
                  ],
                )
              : Column(
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  children: <Widget>[
                    screenPanel,
                    if (signInPanel != null) ...<Widget>[
                      const SizedBox(height: 16),
                      signInPanel,
                    ],
                  ],
                ),
        );
      },
    );
  }
}

class _SignInHandoffPanel extends StatelessWidget {
  const _SignInHandoffPanel({
    required this.request,
    required this.takenOver,
    required this.busy,
    required this.hasLiveViewSession,
    required this.liveViewExpiresAt,
    required this.canManageSignIn,
    required this.onFinish,
    required this.onCancel,
  });

  final SignInRequest request;
  final bool takenOver;
  final bool busy;
  final bool hasLiveViewSession;
  final DateTime? liveViewExpiresAt;
  final bool canManageSignIn;
  final VoidCallback? onFinish;
  final VoidCallback? onCancel;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final st = (request.status ?? 'open').toLowerCase();
    final finished = st == 'finished';
    final cancelled = st == 'cancelled';
    final active = !finished && !cancelled && !busy && canManageSignIn;

    final HugoStatusKind statusKind;
    final String statusLabel;
    if (finished) {
      statusKind = HugoStatusKind.ok;
      statusLabel = 'Signed in';
    } else if (cancelled) {
      statusKind = HugoStatusKind.idle;
      statusLabel = 'Cancelled';
    } else if (takenOver || st == 'taken_over') {
      statusKind = HugoStatusKind.info;
      statusLabel = 'You are signing in';
    } else {
      statusKind = HugoStatusKind.warn;
      statusLabel = 'Sign-in needed';
    }

    final modeLabel = switch (request.handoffMode) {
      SignInRequestHandoffModeEnum.providerLiveView =>
        'Provider Live View (${request.backendKind?.value ?? "managed"})',
      SignInRequestHandoffModeEnum.localHostWindow =>
        'Local Host Browser Window',
      _ => 'Companion Screencast',
    };

    return HugoChatCardShell(
      key: const Key('sign-in-panel'),
      title: 'Sign in to ${request.site ?? "site"}',
      subtitle: request.reason ?? 'Complete authentication so the bot can continue.',
      statusKind: statusKind,
      statusLabel: statusLabel,
      body: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        mainAxisSize: MainAxisSize.min,
        children: <Widget>[
          Text(
            'Handoff mode: $modeLabel',
            style: TextStyle(
              fontSize: tokens.typeCaptionSize,
              color: tokens.inkSecondary,
            ),
          ),
          if (request.handoffMode ==
                  SignInRequestHandoffModeEnum.providerLiveView &&
              hasLiveViewSession) ...<Widget>[
            const SizedBox(height: 8),
            DecoratedBox(
              key: const Key('live-view-handoff-banner'),
              decoration: BoxDecoration(
                color: tokens.statusInfoSurface,
                borderRadius: BorderRadius.circular(tokens.radiusSm),
                border: Border.all(color: tokens.statusInfo),
              ),
              child: Padding(
                padding: const EdgeInsets.all(10),
                child: Text(
                  liveViewExpiresAt != null
                      ? 'Signed Live View session active (expires ${liveViewExpiresAt!.toUtc().toIso8601String()}).'
                      : 'Signed Live View session active.',
                  style: TextStyle(
                    fontSize: tokens.typeCaptionSize,
                    color: tokens.inkPrimary,
                  ),
                ),
              ),
            ),
          ],
          if (request.handoffMode ==
              SignInRequestHandoffModeEnum.localHostWindow) ...<Widget>[
            const SizedBox(height: 8),
            DecoratedBox(
              key: const Key('local-host-handoff-banner'),
              decoration: BoxDecoration(
                color: tokens.fillSubtle,
                borderRadius: BorderRadius.circular(tokens.radiusSm),
                border: Border.all(color: tokens.fillBorder),
              ),
              child: Padding(
                padding: const EdgeInsets.all(10),
                child: Text(
                  'Complete sign-in in the local host browser window, then click "I\'m signed in".',
                  style: TextStyle(
                    fontSize: tokens.typeCaptionSize,
                    color: tokens.inkSecondary,
                  ),
                ),
              ),
            ),
          ],
        ],
      ),
      actions: <Widget>[
        if (onFinish != null)
          HugoButton(
            key: const Key('signin-finish'),
            label: finished ? 'Signed in' : "I'm signed in",
            variant: HugoButtonVariant.primary,
            size: HugoButtonSize.sm,
            onPressed: active ? onFinish : null,
          ),
        if (onCancel != null)
          HugoButton(
            key: const Key('signin-cancel'),
            label: 'Cancel',
            variant: HugoButtonVariant.ghost,
            size: HugoButtonSize.sm,
            onPressed: active ? onCancel : null,
          ),
      ],
    );
  }
}
