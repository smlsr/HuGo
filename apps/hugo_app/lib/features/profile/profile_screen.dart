import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import '../../data/repos/repo_result.dart';
import 'profile_repository.dart';

String _tokenClassLabel(TokenClass tokenClass) {
  switch (tokenClass) {
    case TokenClass.TokenClassWebSession:
      return 'Web session';
    case TokenClass.TokenClassInteractiveApp:
      return 'Interactive app';
    case TokenClass.TokenClassCompanionDaemon:
      return 'Companion daemon';
    case TokenClass.TokenClassSubagentWorker:
      return 'Subagent worker';
    case TokenClass.TokenClassApiKey:
      return 'API key';
  }
}

String _presetLabel(OidcProviderPreset preset) {
  switch (preset) {
    case OidcProviderPreset.OidcProviderPresetGoogle:
      return 'Google';
    case OidcProviderPreset.OidcProviderPresetEntra:
      return 'Microsoft Entra';
    case OidcProviderPreset.OidcProviderPresetOkta:
      return 'Okta';
    case OidcProviderPreset.OidcProviderPresetFake:
      return 'Local Fake OIDC';
    case OidcProviderPreset.OidcProviderPresetGeneric:
      return 'OIDC';
  }
}

/// S44 — User Profile, Linked Auth & Active Tokens (`/settings/profile`).
///
/// Enforces:
/// - Canonical login `email` is strictly read-only (`Key('profile-email-readonly')`).
/// - Write actions are gated by Casbin `self:write` from `shellPermissionsProvider`.
/// - All five screen states (`loading`, `empty`, `error`, `ready`, `offline`)
///   with explicit text status pills.
class ProfileScreen extends ConsumerStatefulWidget {
  const ProfileScreen({
    super.key,
    this.forcedStatus,
    this.isOffline,
  });

  /// Optional forced lifecycle status used by widget tests.
  final HugoScreenStatus? forcedStatus;

  /// Optional override for offline state. When null, offline status is derived
  /// live from [connectivityStatusProvider].
  final bool? isOffline;

  @override
  ConsumerState<ProfileScreen> createState() => _ProfileScreenState();
}

class _ProfileScreenState extends ConsumerState<ProfileScreen> {
  final TextEditingController _emailController = TextEditingController();
  final TextEditingController _displayNameController = TextEditingController();
  final TextEditingController _avatarUrlController = TextEditingController();
  final TextEditingController _localeController = TextEditingController();
  final TextEditingController _timezoneController = TextEditingController();
  final TextEditingController _bioController = TextEditingController();
  final TextEditingController _jobTitleController = TextEditingController();

  HugoScreenStatus _status = HugoScreenStatus.loading;
  ProfileSnapshot? _snapshot;
  String? _errorMessage;
  String? _feedbackMessage;
  bool _feedbackIsError = false;
  bool _busy = false;
  bool _reauthAlerts = true;
  bool _approvalAlerts = true;
  bool _systemAlerts = true;

  @override
  void initState() {
    super.initState();
    if (widget.forcedStatus != null) {
      _status = widget.forcedStatus!;
      if (_status == HugoScreenStatus.error) {
        _errorMessage = 'Unable to load profile information.';
      }
    } else {
      Future<void>.microtask(_load);
    }
  }

  @override
  void dispose() {
    _emailController.dispose();
    _displayNameController.dispose();
    _avatarUrlController.dispose();
    _localeController.dispose();
    _timezoneController.dispose();
    _bioController.dispose();
    _jobTitleController.dispose();
    super.dispose();
  }

  void _syncControllers(UserProfile profile) {
    _emailController.text = profile.email;
    _displayNameController.text = profile.displayName ?? '';
    _avatarUrlController.text = profile.avatarUrl ?? '';
    _localeController.text = profile.locale ?? '';
    _timezoneController.text = profile.timezone ?? '';
    _bioController.text = profile.bio ?? '';
    _jobTitleController.text = profile.jobTitle ?? '';
    _reauthAlerts = profile.notificationPreferences?.reauthAlerts ?? true;
    _approvalAlerts = profile.notificationPreferences?.approvalAlerts ?? true;
    _systemAlerts = profile.notificationPreferences?.systemAlerts ?? true;
  }

  bool _readIsOffline() =>
      widget.isOffline ??
      (ref.read(connectivityStatusProvider) == ConnectivityStatus.offline);

  Future<void> _load() async {
    if (!mounted) return;
    setState(() {
      _status = HugoScreenStatus.loading;
      _errorMessage = null;
    });
    try {
      final data = await ref.read(profileDataSourceProvider).load();
      if (!mounted) return;
      if (data.profile == null) {
        setState(() {
          _snapshot = data;
          _status = HugoScreenStatus.empty;
        });
        return;
      }
      _syncControllers(data.profile!);
      setState(() {
        _snapshot = data;
        _status = HugoScreenStatus.ready;
      });
    } catch (err) {
      if (!mounted) return;
      setState(() {
        _status = HugoScreenStatus.error;
        _errorMessage = 'Unable to load profile information.';
      });
    }
  }

  Future<void> _handleSave() async {
    if (_busy || _readIsOffline()) return;
    setState(() {
      _busy = true;
      _feedbackMessage = null;
    });
    try {
      final req = UserProfileUpdateRequest(
        displayName: _displayNameController.text.trim(),
        avatarUrl: _avatarUrlController.text.trim(),
        locale: _localeController.text.trim(),
        timezone: _timezoneController.text.trim(),
        bio: _bioController.text.trim(),
        jobTitle: _jobTitleController.text.trim(),
        notificationPreferences: NotificationPreferences(
          reauthAlerts: _reauthAlerts,
          approvalAlerts: _approvalAlerts,
          systemAlerts: _systemAlerts,
        ),
      );
      final updated = await ref.read(profileDataSourceProvider).updateProfile(req);
      if (!mounted) return;
      _syncControllers(updated);
      setState(() {
        _snapshot = _snapshot?.copyWith(profile: updated);
        _feedbackMessage = 'Profile changes saved.';
        _feedbackIsError = false;
      });
    } catch (_) {
      if (!mounted) return;
      setState(() {
        _feedbackMessage = 'Unable to save profile changes.';
        _feedbackIsError = true;
      });
    } finally {
      if (mounted) {
        setState(() => _busy = false);
      }
    }
  }

  Future<void> _handleRevokeToken(String tokenId) async {
    if (_busy || _readIsOffline()) return;
    setState(() {
      _busy = true;
      _feedbackMessage = null;
    });
    try {
      await ref.read(profileDataSourceProvider).revokeToken(tokenId);
      if (!mounted) return;
      final remaining = (_snapshot?.tokens ?? const <UserTokenSummary>[])
          .where((UserTokenSummary t) => t.id != tokenId)
          .toList(growable: false);
      setState(() {
        _snapshot = _snapshot?.copyWith(tokens: remaining);
        _feedbackMessage = 'Session token revoked.';
        _feedbackIsError = false;
      });
    } catch (_) {
      if (!mounted) return;
      setState(() {
        _feedbackMessage = 'Unable to revoke session token.';
        _feedbackIsError = true;
      });
    } finally {
      if (mounted) {
        setState(() => _busy = false);
      }
    }
  }

  Future<void> _handleReauthDecision(
    String requestId,
    ReauthDecision decision,
  ) async {
    if (_busy || _readIsOffline()) return;
    setState(() {
      _busy = true;
      _feedbackMessage = null;
    });
    try {
      await ref
          .read(profileDataSourceProvider)
          .decideReauth(requestId, decision);
      if (!mounted) return;
      final remaining = (_snapshot?.reauthRequests ?? const <ReauthRequest>[])
          .where((ReauthRequest r) => r.id != requestId)
          .toList(growable: false);
      setState(() {
        _snapshot = _snapshot?.copyWith(reauthRequests: remaining);
        _feedbackMessage = decision == ReauthDecision.ReauthDecisionApprove
            ? 'Re-authorization request approved.'
            : 'Re-authorization request denied.';
        _feedbackIsError = false;
      });
    } catch (_) {
      if (!mounted) return;
      setState(() {
        _feedbackMessage = 'Unable to update re-authorization request.';
        _feedbackIsError = true;
      });
    } finally {
      if (mounted) {
        setState(() => _busy = false);
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    final permissionsAsync = ref.watch(shellPermissionsProvider);
    final perms = permissionsAsync.maybeWhen(
      data: (ShellPermissions p) => p,
      orElse: ShellPermissions.empty,
    );
    final canWrite = perms.can('self', 'write');
    final liveOffline =
        ref.watch(connectivityStatusProvider) == ConnectivityStatus.offline;
    final isOffline = widget.isOffline ?? liveOffline;
    final HugoScreenStatus effectiveStatus;
    if (widget.forcedStatus != null) {
      effectiveStatus = widget.forcedStatus!;
    } else if (isOffline &&
        (_status == HugoScreenStatus.ready ||
            _status == HugoScreenStatus.offline)) {
      effectiveStatus = HugoScreenStatus.offline;
    } else if (!isOffline && _status == HugoScreenStatus.offline) {
      effectiveStatus = HugoScreenStatus.ready;
    } else {
      effectiveStatus = _status;
    }
    final effectiveOffline =
        isOffline || effectiveStatus == HugoScreenStatus.offline;

    return KeyedSubtree(
      key: const Key('screen-settings-profile'),
      child: HugoScreenStateView(
        status: effectiveStatus,
        title: 'User Profile & Active Tokens',
        emptyMessage: 'No profile found for this user.',
        errorMessage: _errorMessage ?? 'Unable to load profile information.',
        onRetry: _load,
        animateSkeleton: false,
        readyChild: _buildReadyBody(
          context,
          canWrite: canWrite,
          isOffline: effectiveOffline,
        ),
      ),
    );
  }

  Widget _buildReadyBody(
    BuildContext context, {
    required bool canWrite,
    required bool isOffline,
  }) {
    final tokens = context.hugoTokens;
    final snap = _snapshot;
    final authMethods = snap?.authMethods ?? const <LinkedAuthMethod>[];
    final activeTokens = snap?.tokens ?? const <UserTokenSummary>[];
    final pendingReauth = (snap?.reauthRequests ?? const <ReauthRequest>[])
        .where((ReauthRequest r) => r.status == ReauthStatus.ReauthStatusPending)
        .toList(growable: false);

    return SingleChildScrollView(
      padding: const EdgeInsets.all(24),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: <Widget>[
          Row(
            children: <Widget>[
              Expanded(
                child: Text(
                  'User Profile & Active Tokens',
                  style: Theme.of(context).textTheme.headlineSmall,
                ),
              ),
              HugoStatusPill(
                kind: isOffline ? HugoStatusKind.warn : HugoStatusKind.ok,
                label: isOffline ? 'Offline' : 'Ready',
              ),
            ],
          ),
          const SizedBox(height: 12),
          if (_feedbackMessage != null) ...<Widget>[
            Container(
              key: const Key('profile-feedback'),
              padding: const EdgeInsets.all(12),
              decoration: BoxDecoration(
                color: tokens.surfaceCard,
                border: Border.all(color: tokens.fillBorder),
                borderRadius: BorderRadius.circular(tokens.radiusMd),
              ),
              child: Row(
                children: <Widget>[
                  HugoStatusPill(
                    kind: _feedbackIsError
                        ? HugoStatusKind.error
                        : HugoStatusKind.ok,
                    label: _feedbackIsError ? 'Error' : 'Saved',
                  ),
                  const SizedBox(width: 10),
                  Expanded(child: Text(_feedbackMessage!)),
                ],
              ),
            ),
            const SizedBox(height: 16),
          ],
          HugoTextField(
            key: const Key('profile-email-readonly'),
            controller: _emailController,
            label: 'Login e-mail (read-only)',
            enabled: false,
          ),
          const SizedBox(height: 12),
          HugoTextField(
            key: const Key('profile-display-name'),
            controller: _displayNameController,
            label: 'Display name',
            enabled: canWrite && !isOffline,
          ),
          const SizedBox(height: 12),
          HugoTextField(
            key: const Key('profile-avatar-url'),
            controller: _avatarUrlController,
            label: 'Avatar URL',
            enabled: canWrite && !isOffline,
          ),
          const SizedBox(height: 12),
          HugoTextField(
            key: const Key('profile-locale'),
            controller: _localeController,
            label: 'Locale',
            enabled: canWrite && !isOffline,
          ),
          const SizedBox(height: 12),
          HugoTextField(
            key: const Key('profile-timezone'),
            controller: _timezoneController,
            label: 'Timezone',
            enabled: canWrite && !isOffline,
          ),
          const SizedBox(height: 12),
          HugoTextField(
            key: const Key('profile-job-title'),
            controller: _jobTitleController,
            label: 'Job title',
            enabled: canWrite && !isOffline,
          ),
          const SizedBox(height: 12),
          HugoTextField(
            key: const Key('profile-bio'),
            controller: _bioController,
            label: 'Bio',
            maxLines: 3,
            enabled: canWrite && !isOffline,
          ),
          const SizedBox(height: 16),
          if (canWrite)
            HugoButton(
              key: const Key('profile-save'),
              label: _busy ? 'Saving…' : 'Save profile',
              loading: _busy,
              onPressed: isOffline ? null : _handleSave,
            ),
          const SizedBox(height: 24),
          Text(
            'Linked Auth Methods',
            style: Theme.of(context).textTheme.titleMedium,
          ),
          const SizedBox(height: 8),
          Column(
            key: const Key('profile-auth-methods'),
            crossAxisAlignment: CrossAxisAlignment.start,
            children: authMethods.isEmpty
                ? <Widget>[
                    Text(
                      'No linked auth methods.',
                      style: TextStyle(color: tokens.inkSecondary),
                    ),
                  ]
                : authMethods
                    .map(
                      (LinkedAuthMethod m) => Padding(
                        padding: const EdgeInsets.only(bottom: 8),
                        child: Row(
                          children: <Widget>[
                            Expanded(
                              child: Text(
                                '${_presetLabel(m.providerPreset)} (${m.idp}) · ${m.email}',
                              ),
                            ),
                            HugoStatusPill(
                              kind: m.verified
                                  ? HugoStatusKind.ok
                                  : HugoStatusKind.warn,
                              label: m.verified ? 'Verified' : 'Unverified',
                            ),
                          ],
                        ),
                      ),
                    )
                    .toList(growable: false),
          ),
          const SizedBox(height: 24),
          Text(
            'Active Sessions & Tokens',
            style: Theme.of(context).textTheme.titleMedium,
          ),
          const SizedBox(height: 8),
          Column(
            key: const Key('profile-tokens-list'),
            crossAxisAlignment: CrossAxisAlignment.start,
            children: activeTokens.isEmpty
                ? <Widget>[
                    Text(
                      'No active tokens.',
                      style: TextStyle(color: tokens.inkSecondary),
                    ),
                  ]
                : activeTokens
                    .map(
                      (UserTokenSummary t) => Padding(
                        padding: const EdgeInsets.only(bottom: 10),
                        child: Row(
                          children: <Widget>[
                            Expanded(
                              child: Column(
                                crossAxisAlignment: CrossAxisAlignment.start,
                                children: <Widget>[
                                  Text(t.label),
                                  Text(
                                    '${_tokenClassLabel(t.tokenClass)} · Expires ${t.expiresAt.toUtc().toIso8601String()}',
                                    style: TextStyle(
                                      fontSize: tokens.typeCaptionSize,
                                      color: tokens.inkSecondary,
                                    ),
                                  ),
                                ],
                              ),
                            ),
                            HugoStatusPill(
                              kind: t.reauthRequired
                                  ? HugoStatusKind.warn
                                  : t.current
                                      ? HugoStatusKind.ok
                                      : HugoStatusKind.info,
                              label: t.reauthRequired
                                  ? 'Re-auth required'
                                  : t.current
                                      ? 'Current session'
                                      : 'Active',
                            ),
                            if (canWrite) ...<Widget>[
                              const SizedBox(width: 8),
                              HugoButton(
                                key: Key('profile-token-revoke-${t.id}'),
                                label: 'Revoke',
                                size: HugoButtonSize.sm,
                                variant: HugoButtonVariant.secondary,
                                onPressed: isOffline || _busy
                                    ? null
                                    : () => _handleRevokeToken(t.id),
                              ),
                            ],
                          ],
                        ),
                      ),
                    )
                    .toList(growable: false),
          ),
          const SizedBox(height: 24),
          Text(
            'Pending Re-Authorization Prompts',
            style: Theme.of(context).textTheme.titleMedium,
          ),
          const SizedBox(height: 8),
          Column(
            key: const Key('profile-reauth-list'),
            crossAxisAlignment: CrossAxisAlignment.start,
            children: pendingReauth.isEmpty
                ? <Widget>[
                    Text(
                      'No pending re-authorization prompts.',
                      style: TextStyle(color: tokens.inkSecondary),
                    ),
                  ]
                : pendingReauth
                    .map(
                      (ReauthRequest req) => Padding(
                        padding: const EdgeInsets.only(bottom: 10),
                        child: Row(
                          children: <Widget>[
                            Expanded(
                              child: Column(
                                crossAxisAlignment: CrossAxisAlignment.start,
                                children: <Widget>[
                                  Text(
                                    req.deviceName ??
                                        _tokenClassLabel(req.tokenClass),
                                  ),
                                  Text(
                                    req.reason,
                                    style: TextStyle(
                                      fontSize: tokens.typeCaptionSize,
                                      color: tokens.inkSecondary,
                                    ),
                                  ),
                                ],
                              ),
                            ),
                            HugoStatusPill(
                              kind: HugoStatusKind.warn,
                              label: 'Pending re-auth',
                            ),
                            if (canWrite) ...<Widget>[
                              const SizedBox(width: 8),
                              HugoButton(
                                key: Key('profile-reauth-approve-${req.id}'),
                                label: 'Approve',
                                size: HugoButtonSize.sm,
                                onPressed: isOffline || _busy
                                    ? null
                                    : () => _handleReauthDecision(
                                          req.id,
                                          ReauthDecision.ReauthDecisionApprove,
                                        ),
                              ),
                              const SizedBox(width: 6),
                              HugoButton(
                                key: Key('profile-reauth-deny-${req.id}'),
                                label: 'Deny',
                                size: HugoButtonSize.sm,
                                variant: HugoButtonVariant.secondary,
                                onPressed: isOffline || _busy
                                    ? null
                                    : () => _handleReauthDecision(
                                          req.id,
                                          ReauthDecision.ReauthDecisionDeny,
                                        ),
                              ),
                            ],
                          ],
                        ),
                      ),
                    )
                    .toList(growable: false),
          ),
        ],
      ),
    );
  }
}
