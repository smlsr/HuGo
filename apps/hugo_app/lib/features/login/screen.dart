import 'dart:async';

import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/router.dart';
import '../../app/screen_state.dart';
import '../../data/data.dart';
import 'controller.dart';

/// `S01` Sign in screen (`FL-LOGIN`, route `/login`).
///
/// Supports enterprise OIDC SSO (`login-sso`), Google / Gmail `ssokit` OIDC
/// (`login-google`), web-login PKCE loopback handoff with manual fallback
/// (`app-complete-manual-copy`, `app-complete-retry-loopback`), multi-account
/// chooser (`login-account-pick`), non-prod test-token login, and all five
/// `HugoScreenStatus` states.
class LoginScreen extends ConsumerStatefulWidget {
  const LoginScreen({
    super.key,
    this.returnTo,
    this.onSignedIn,
  });

  final String? returnTo;
  final VoidCallback? onSignedIn;

  @override
  ConsumerState<LoginScreen> createState() => _LoginScreenState();
}

class _LoginScreenState extends ConsumerState<LoginScreen> {
  final TextEditingController _tokenController = TextEditingController();
  final TextEditingController _manualCodeController = TextEditingController();
  bool _showTokenForm = false;

  @override
  void dispose() {
    _tokenController.dispose();
    _manualCodeController.dispose();
    super.dispose();
  }

  void _navigatePostLogin() {
    final cb = widget.onSignedIn;
    if (cb != null) {
      cb();
      return;
    }
    final safeReturn = sanitizeReturnTo(widget.returnTo) ?? HugoRoutes.roster;
    GoRouter.maybeOf(context)?.go(safeReturn);
  }

  Future<void> _onStartSso(PublicAuthProvider provider) async {
    final signedIn = await ref.read(loginControllerProvider.notifier).startProviderSignIn(
          idp: provider.idp,
          returnTo: sanitizeReturnTo(widget.returnTo),
        );
    if (signedIn && mounted) {
      _navigatePostLogin();
    }
  }

  Future<void> _onPickAccount(ChooserAccount account) async {
    final signedIn =
        await ref.read(loginControllerProvider.notifier).pickAccount(account);
    if (signedIn && mounted) {
      _navigatePostLogin();
    }
  }

  Future<void> _onSubmitTestToken() async {
    final signedIn = await ref
        .read(loginControllerProvider.notifier)
        .loginWithTestToken(_tokenController.text);
    if (signedIn && mounted) {
      _tokenController.clear();
      _navigatePostLogin();
    }
  }

  Future<void> _onExchangeManualCode() async {
    final signedIn = await ref
        .read(loginControllerProvider.notifier)
        .exchangeHandoffCode(_manualCodeController.text);
    if (signedIn && mounted) {
      _manualCodeController.clear();
      _navigatePostLogin();
    }
  }

  Future<void> _onCopyManualCode(String code) async {
    ref.read(loginControllerProvider.notifier).markManualCodeCopied();
    unawaited(
      Clipboard.setData(ClipboardData(text: code)).catchError((_) {}),
    );
  }

  @override
  Widget build(BuildContext context) {
    final state = ref.watch(loginControllerProvider);
    final connectivity = ref.watch(connectivityStatusProvider);
    final allowTestToken = ref.watch(loginNonProdTokenEnabledProvider);
    final effectiveStatus = connectivity == ConnectivityStatus.offline &&
            state.status == HugoScreenStatus.ready
        ? HugoScreenStatus.offline
        : state.status;

    return KeyedSubtree(
      key: const Key('login-page'),
      child: Center(
        child: ConstrainedBox(
          constraints: const BoxConstraints(maxWidth: 460),
          child: _buildStateBody(
            context,
            state: state,
            effectiveStatus: effectiveStatus,
            allowTestToken: allowTestToken,
          ),
        ),
      ),
    );
  }

  Widget _buildStateBody(
    BuildContext context, {
    required LoginState state,
    required HugoScreenStatus effectiveStatus,
    required bool allowTestToken,
  }) {
    if (effectiveStatus == HugoScreenStatus.error) {
      return _LoginErrorCard(
        message: state.errorMessage ?? 'Sign-in failed.',
        onRetry: () => ref.read(loginControllerProvider.notifier).retryFromError(),
      );
    }

    return HugoScreenStateView(
      status: effectiveStatus,
      title: 'No sign-in providers configured',
      emptyMessage:
          'Ask your workspace administrator to enable an identity provider.',
      errorMessage: state.errorMessage ?? 'Unable to load sign-in providers.',
      offlineMessage: 'Offline — sign in requires a network connection',
      animateSkeleton: false,
      onRetry: () =>
          ref.read(loginControllerProvider.notifier).loadProviders(),
      emptyAction: HugoButton(
        key: const Key('login-reload-providers'),
        label: 'Refresh providers',
        variant: HugoButtonVariant.secondary,
        onPressed: () =>
            ref.read(loginControllerProvider.notifier).loadProviders(),
      ),
      readyChild: SingleChildScrollView(
        padding: const EdgeInsets.all(16),
        child: _LoginCardContent(
          state: state,
          effectiveStatus: effectiveStatus,
          allowTestToken: allowTestToken,
          showTokenForm: _showTokenForm,
          tokenController: _tokenController,
          manualCodeController: _manualCodeController,
          onToggleTokenForm: () =>
              setState(() => _showTokenForm = !_showTokenForm),
          onStartSso: _onStartSso,
          onPickAccount: _onPickAccount,
          onSubmitToken: _onSubmitTestToken,
          onCopyManualCode: _onCopyManualCode,
          onRetryLoopback: () =>
              ref.read(loginControllerProvider.notifier).retryLoopbackDelivery(),
          onSubmitManualCode: _onExchangeManualCode,
          onRetryOffline: () =>
              ref.read(loginControllerProvider.notifier).loadProviders(),
        ),
      ),
    );
  }
}

class _LoginErrorCard extends StatelessWidget {
  const _LoginErrorCard({
    required this.message,
    required this.onRetry,
  });

  final String message;
  final VoidCallback onRetry;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    return Center(
      key: const Key('screen-state-error'),
      child: Padding(
        padding: const EdgeInsets.all(24),
        child: DecoratedBox(
          decoration: BoxDecoration(
            color: tokens.surfaceCard,
            borderRadius: BorderRadius.circular(tokens.radiusLg),
            border: Border.all(color: tokens.statusError),
          ),
          child: Padding(
            padding: const EdgeInsets.all(20),
            child: Column(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: <Widget>[
                Row(
                  children: <Widget>[
                    HugoStatusPill(
                      kind: HugoStatusKind.error,
                      label: 'Error',
                    ),
                    const SizedBox(width: 10),
                    Expanded(
                      child: Text(
                        'Sign-in unsuccessful',
                        style: Theme.of(context).textTheme.titleMedium,
                      ),
                    ),
                  ],
                ),
                const SizedBox(height: 12),
                Text(
                  message,
                  style: TextStyle(
                    fontSize: tokens.typeBodySize,
                    color: tokens.inkPrimary,
                  ),
                ),
                const SizedBox(height: 16),
                HugoButton(
                  key: const Key('login-error-retry'),
                  label: 'Try again',
                  variant: HugoButtonVariant.primary,
                  onPressed: onRetry,
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

class _LoginCardContent extends StatelessWidget {
  const _LoginCardContent({
    required this.state,
    required this.effectiveStatus,
    required this.allowTestToken,
    required this.showTokenForm,
    required this.tokenController,
    required this.manualCodeController,
    required this.onToggleTokenForm,
    required this.onStartSso,
    required this.onPickAccount,
    required this.onSubmitToken,
    required this.onCopyManualCode,
    required this.onRetryLoopback,
    required this.onSubmitManualCode,
    required this.onRetryOffline,
  });

  final LoginState state;
  final HugoScreenStatus effectiveStatus;
  final bool allowTestToken;
  final bool showTokenForm;
  final TextEditingController tokenController;
  final TextEditingController manualCodeController;
  final VoidCallback onToggleTokenForm;
  final ValueChanged<PublicAuthProvider> onStartSso;
  final ValueChanged<ChooserAccount> onPickAccount;
  final VoidCallback onSubmitToken;
  final ValueChanged<String> onCopyManualCode;
  final VoidCallback onRetryLoopback;
  final VoidCallback onSubmitManualCode;
  final VoidCallback onRetryOffline;

  @override
  Widget build(BuildContext context) {
    final hugo = context.hugoTheme;
    final tokens = hugo.tokens;
    final chooser = state.chooserChallenge;
    final handoff = state.handoff;
    final google = state.googleProvider;
    final enterprise = state.enterpriseProviders;
    final primaryEnterprise = enterprise.isNotEmpty ? enterprise.first : null;
    final isOffline = effectiveStatus == HugoScreenStatus.offline;

    final HugoStatusKind headerKind;
    final String headerLabel;
    if (isOffline) {
      headerKind = HugoStatusKind.warn;
      headerLabel = 'Offline';
    } else if (state.busy) {
      headerKind = HugoStatusKind.info;
      headerLabel = 'Signing in';
    } else if (chooser != null) {
      headerKind = HugoStatusKind.info;
      headerLabel = 'Choose account';
    } else if (handoff != null) {
      headerKind = HugoStatusKind.warn;
      headerLabel = 'Awaiting browser';
    } else {
      headerKind = HugoStatusKind.ok;
      headerLabel = 'Ready';
    }

    return DecoratedBox(
      decoration: BoxDecoration(
        color: tokens.surfaceCard,
        borderRadius: BorderRadius.circular(tokens.radiusLg),
        border: Border.all(
          color: hugo.isHighContrast
              ? tokens.fillBorderStrong
              : tokens.fillBorder,
          width: hugo.isHighContrast ? 1.5 : 1.0,
        ),
      ),
      child: Padding(
        padding: const EdgeInsets.all(16),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: <Widget>[
            Row(
              children: <Widget>[
                Expanded(
                  child: Text(
                    'Sign in to HUGO',
                    style: Theme.of(context).textTheme.headlineSmall,
                  ),
                ),
                HugoStatusPill(
                  key: const Key('login-status-pill'),
                  kind: headerKind,
                  label: headerLabel,
                ),
              ],
            ),
            const SizedBox(height: 8),
            Text(
              chooser != null
                  ? 'Your identity matches multiple active workspaces. Pick an account to continue.'
                  : 'Pick an identity provider to sign in with SSO.',
              style: TextStyle(
                fontSize: tokens.typeBodySize,
                color: tokens.inkSecondary,
              ),
            ),
            if (state.noticeMessage != null) ...<Widget>[
              const SizedBox(height: 12),
              DecoratedBox(
                key: const Key('login-notice'),
                decoration: BoxDecoration(
                  color: tokens.statusInfoSurface,
                  borderRadius: BorderRadius.circular(tokens.radiusMd),
                  border: Border.all(color: tokens.statusInfo),
                ),
                child: Padding(
                  padding: const EdgeInsets.all(10),
                  child: Text(
                    state.noticeMessage!,
                    style: TextStyle(
                      fontSize: tokens.typeCaptionSize,
                      color: tokens.inkPrimary,
                    ),
                  ),
                ),
              ),
            ],
            const SizedBox(height: 20),
            if (isOffline) ...<Widget>[
              HugoButton(
                key: const Key('login-offline-retry'),
                label: 'Retry connection',
                leadingIcon: Icons.refresh,
                variant: HugoButtonVariant.secondary,
                onPressed: state.busy ? null : onRetryOffline,
              ),
              const SizedBox(height: 12),
            ],
            if (chooser != null) ...<Widget>[
              _AccountChooserSection(
                challenge: chooser,
                busy: state.busy,
                onPickAccount: onPickAccount,
              ),
            ] else ...<Widget>[
              if (primaryEnterprise != null) ...<Widget>[
                HugoButton(
                  key: const Key('login-sso'),
                  label: primaryEnterprise.displayName,
                  leadingIcon: Icons.shield_outlined,
                  loading: state.busy,
                  onPressed: state.busy || isOffline
                      ? null
                      : () => onStartSso(primaryEnterprise),
                ),
              ],
              if (google != null) ...<Widget>[
                if (primaryEnterprise != null) const SizedBox(height: 10),
                HugoButton(
                  key: const Key('login-google'),
                  label: google.displayName,
                  leadingIcon: Icons.account_circle_outlined,
                  variant: HugoButtonVariant.secondary,
                  onPressed: state.busy || isOffline
                      ? null
                      : () => onStartSso(google),
                ),
              ],
              if (enterprise.length > 1) ...<Widget>[
                const SizedBox(height: 10),
                for (final extra in enterprise.skip(1)) ...<Widget>[
                  HugoButton(
                    key: Key('login-provider-${extra.idp}'),
                    label: extra.displayName,
                    variant: HugoButtonVariant.secondary,
                    onPressed: state.busy || isOffline
                        ? null
                        : () => onStartSso(extra),
                  ),
                  const SizedBox(height: 8),
                ],
              ],
              if (handoff != null) ...<Widget>[
                const SizedBox(height: 16),
                _LoopbackHandoffSection(
                  handoff: handoff,
                  busy: state.busy,
                  manualCodeController: manualCodeController,
                  onCopyManualCode: onCopyManualCode,
                  onRetryLoopback: onRetryLoopback,
                  onSubmitManualCode: onSubmitManualCode,
                ),
              ],
              if (allowTestToken) ...<Widget>[
                const SizedBox(height: 16),
                Align(
                  alignment: Alignment.centerLeft,
                  child: HugoButton(
                    key: const Key('login-token-toggle'),
                    label: showTokenForm ? 'Hide test token' : 'Use test token',
                    size: HugoButtonSize.sm,
                    variant: HugoButtonVariant.ghost,
                    onPressed: onToggleTokenForm,
                  ),
                ),
                if (showTokenForm) ...<Widget>[
                  const SizedBox(height: 8),
                  HugoTextField(
                    key: const Key('login-token-input'),
                    controller: tokenController,
                    label: 'Non-prod test token',
                    hintText: 'Paste test token for local or CI verification',
                    obscureText: true,
                    enabled: !state.busy,
                    onSubmitted: (_) => onSubmitToken(),
                  ),
                  const SizedBox(height: 10),
                  HugoButton(
                    key: const Key('login-token-submit'),
                    label: 'Sign in with test token',
                    variant: HugoButtonVariant.secondary,
                    loading: state.busy,
                    onPressed: state.busy ? null : onSubmitToken,
                  ),
                ],
              ],
            ],
          ],
        ),
      ),
    );
  }
}

class _AccountChooserSection extends StatelessWidget {
  const _AccountChooserSection({
    required this.challenge,
    required this.busy,
    required this.onPickAccount,
  });

  final ChooserChallenge challenge;
  final bool busy;
  final ValueChanged<ChooserAccount> onPickAccount;

  @override
  Widget build(BuildContext context) {
    return Column(
      key: const Key('login-account-chooser'),
      crossAxisAlignment: CrossAxisAlignment.stretch,
      mainAxisSize: MainAxisSize.min,
      children: <Widget>[
        for (var i = 0; i < challenge.accounts.length; i++) ...<Widget>[
          if (i > 0) const SizedBox(height: 8),
          KeyedSubtree(
            key: Key('login-account-pick-${challenge.accounts[i].accountId}'),
            child: HugoListRow(
              key: i == 0 ? const Key('login-account-pick') : null,
              title: challenge.accounts[i].accountSlug ??
                  challenge.accounts[i].accountId,
              subtitle: challenge.accounts[i].displayName ??
                  challenge.accounts[i].email,
              enabled: !busy,
              trailing: HugoStatusPill(
                kind: HugoStatusKind.info,
                label: 'Select',
              ),
              onTap: busy ? null : () => onPickAccount(challenge.accounts[i]),
            ),
          ),
        ],
      ],
    );
  }
}

class _LoopbackHandoffSection extends StatelessWidget {
  const _LoopbackHandoffSection({
    required this.handoff,
    required this.busy,
    required this.manualCodeController,
    required this.onCopyManualCode,
    required this.onRetryLoopback,
    required this.onSubmitManualCode,
  });

  final LoginHandoffSession handoff;
  final bool busy;
  final TextEditingController manualCodeController;
  final ValueChanged<String> onCopyManualCode;
  final VoidCallback onRetryLoopback;
  final VoidCallback onSubmitManualCode;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final manualCode = handoff.manualCode;

    return DecoratedBox(
      key: const Key('login-handoff-panel'),
      decoration: BoxDecoration(
        color: tokens.fillSubtle,
        borderRadius: BorderRadius.circular(tokens.radiusMd),
        border: Border.all(color: tokens.fillBorderStrong),
      ),
      child: Padding(
        padding: const EdgeInsets.all(14),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          mainAxisSize: MainAxisSize.min,
          children: <Widget>[
            Row(
              children: <Widget>[
                Expanded(
                  child: Text(
                    'Browser sign-in handoff',
                    style: TextStyle(
                      fontSize: tokens.typeBodySize,
                      fontWeight: hugoFontWeight(tokens.typeTitleWeight),
                      color: tokens.inkPrimary,
                    ),
                  ),
                ),
                HugoStatusPill(
                  kind: handoff.loopbackFailed
                      ? HugoStatusKind.warn
                      : HugoStatusKind.info,
                  label: handoff.loopbackFailed
                      ? 'Manual fallback'
                      : 'Waiting for browser',
                ),
              ],
            ),
            const SizedBox(height: 8),
            if (manualCode != null && manualCode.isNotEmpty) ...<Widget>[
              Text(
                'One-time code: $manualCode',
                key: const Key('app-complete-manual-code'),
                style: TextStyle(
                  fontFamily: tokens.typeFontMono.split(',').first.trim(),
                  fontSize: tokens.typeBodySize,
                  color: tokens.inkCode,
                ),
              ),
              const SizedBox(height: 8),
              Wrap(
                spacing: 8,
                runSpacing: 8,
                children: <Widget>[
                  HugoButton(
                    key: const Key('app-complete-manual-copy'),
                    label: 'Copy one-time code',
                    size: HugoButtonSize.sm,
                    variant: HugoButtonVariant.secondary,
                    onPressed: busy ? null : () => onCopyManualCode(manualCode),
                  ),
                  HugoButton(
                    key: const Key('app-complete-retry-loopback'),
                    label: 'Retry loopback handoff',
                    size: HugoButtonSize.sm,
                    variant: HugoButtonVariant.ghost,
                    onPressed: busy ? null : onRetryLoopback,
                  ),
                ],
              ),
              const SizedBox(height: 10),
            ] else ...<Widget>[
              HugoButton(
                key: const Key('app-complete-retry-loopback'),
                label: 'Retry loopback handoff',
                size: HugoButtonSize.sm,
                variant: HugoButtonVariant.secondary,
                onPressed: busy ? null : onRetryLoopback,
              ),
              const SizedBox(height: 10),
            ],
            HugoTextField(
              key: const Key('login-manual-code-input'),
              controller: manualCodeController,
              label: 'Paste one-time exchange code',
              hintText: 'Enter code from browser completion page',
              enabled: !busy,
              onSubmitted: (_) => onSubmitManualCode(),
            ),
            const SizedBox(height: 8),
            HugoButton(
              key: const Key('login-manual-code-submit'),
              label: 'Complete sign-in',
              size: HugoButtonSize.sm,
              variant: HugoButtonVariant.primary,
              loading: busy,
              onPressed: busy ? null : onSubmitManualCode,
            ),
          ],
        ),
      ),
    );
  }
}
