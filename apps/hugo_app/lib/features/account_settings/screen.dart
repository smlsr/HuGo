import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/app.dart';
import '../../app/auth_state.dart';
import '../../app/router.dart';
import '../../app/screen_state.dart';
import '../../app/version_footer.dart';
import '../../platform/build_info.dart';
import '../about/about.dart' show showAboutHugoDialog;
import 'controller.dart';

const double _kSettingsWideBreakpoint = 840.0;

String _themeLabel(HugoThemeMode mode) {
  switch (mode) {
    case HugoThemeMode.dark:
      return 'Dark';
    case HugoThemeMode.light:
      return 'Light';
    case HugoThemeMode.highContrast:
      return 'High contrast';
  }
}

HugoThemeMode _nextThemeMode(HugoThemeMode current) {
  switch (current) {
    case HugoThemeMode.dark:
      return HugoThemeMode.light;
    case HugoThemeMode.light:
      return HugoThemeMode.highContrast;
    case HugoThemeMode.highContrast:
      return HugoThemeMode.dark;
  }
}

HugoStatusKind _accountStatusKind(AccountStatusEnum? status) {
  switch (status) {
    case AccountStatusEnum.active:
      return HugoStatusKind.ok;
    case AccountStatusEnum.invited:
      return HugoStatusKind.warn;
    case AccountStatusEnum.disabled:
      return HugoStatusKind.error;
    case null:
      return HugoStatusKind.info;
  }
}

String _accountStatusLabel(AccountStatusEnum? status) {
  switch (status) {
    case AccountStatusEnum.active:
      return 'Active';
    case AccountStatusEnum.invited:
      return 'Invited';
    case AccountStatusEnum.disabled:
      return 'Disabled';
    case null:
      return 'Signed in';
  }
}

/// S22 — Account and settings (`/settings`, `FL-ACCOUNT-SETTINGS`).
///
/// Surfaces:
/// - Caller identity & active tenant account summary
/// - Navigation to User Profile & Linked Auth (`settings-open-profile` → `/settings/profile`)
/// - Theme mode selector (`settings-theme`: Dark / Light / High contrast)
/// - Human-endpoint push notifications toggle (`settings-push-toggle`, Casbin `self:write`)
/// - Sign-out (`settings-logout` → `/login`)
/// - Universal stamped version card & About HuGo dialog (`settings-version-card`,
///   `settings-about-open`, `about-dialog`, `about-version-copy`, `about-open-health`)
/// - All five states (`loading`, `empty`, `error`, `ready`, `offline`)
class AccountSettingsScreen extends ConsumerWidget {
  const AccountSettingsScreen({
    super.key,
    this.forcedStatus,
  });

  /// Optional forced lifecycle status used by widget tests.
  final HugoScreenStatus? forcedStatus;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final settingsState = ref.watch(accountSettingsControllerProvider);
    final themeMode = ref.watch(appThemeModeProvider);
    final buildInfo = ref.watch(buildInfoProvider);
    final fleetState = ref.watch(fleetVersionStateProvider);
    final permissions = ref.watch(shellPermissionsProvider).maybeWhen(
          data: (ShellPermissions p) => p,
          orElse: ShellPermissions.empty,
        );
    final effectiveStatus = forcedStatus ?? settingsState.status;

    return KeyedSubtree(
      key: const Key('settings-page'),
      child: LayoutBuilder(
        builder: (BuildContext context, BoxConstraints constraints) {
          final isWide = constraints.maxWidth >= _kSettingsWideBreakpoint;
          return Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: <Widget>[
              _SettingsHeader(
                themeMode: themeMode,
                isLoggingOut: settingsState.isLoggingOut,
                onOpenProfile: () {
                  GoRouter.maybeOf(context)?.go(HugoRoutes.settingsProfile);
                },
                onCycleTheme: () {
                  ref
                      .read(appThemeModeProvider.notifier)
                      .setMode(_nextThemeMode(themeMode));
                },
                onOpenAbout: () => showAboutHugoDialog(context),
                onLogout: () async {
                  final signedOut = await ref
                      .read(accountSettingsControllerProvider.notifier)
                      .logout();
                  if (signedOut && context.mounted) {
                    GoRouter.maybeOf(context)?.go(HugoRoutes.login);
                  }
                },
              ),
              if (settingsState.feedbackMessage != null)
                Padding(
                  padding: const EdgeInsets.fromLTRB(20, 8, 20, 0),
                  child: HugoToast(
                    key: const Key('settings-feedback'),
                    kind: HugoStatusKind.ok,
                    statusLabel: 'Updated',
                    message: settingsState.feedbackMessage!,
                  ),
                ),
              if (settingsState.actionError != null)
                Padding(
                  padding: const EdgeInsets.fromLTRB(20, 8, 20, 0),
                  child: HugoToast(
                    key: const Key('settings-action-error'),
                    kind: HugoStatusKind.error,
                    statusLabel: 'Action failed',
                    message: settingsState.actionError!,
                  ),
                ),
              if (effectiveStatus == HugoScreenStatus.offline)
                Padding(
                  padding: const EdgeInsets.fromLTRB(20, 8, 20, 0),
                  child: Align(
                    alignment: Alignment.centerRight,
                    child: HugoButton(
                      key: const Key('settings-offline-retry'),
                      label: 'Retry connection',
                      leadingIcon: Icons.refresh,
                      variant: HugoButtonVariant.secondary,
                      size: HugoButtonSize.sm,
                      onPressed: () {
                        ref
                            .read(accountSettingsControllerProvider.notifier)
                            .load();
                      },
                    ),
                  ),
                ),
              Expanded(
                child: HugoScreenStateView(
                  status: effectiveStatus,
                  title: 'Account and settings',
                  emptyMessage:
                      'No account profile details loaded yet. Retry to fetch your session.',
                  errorMessage: settingsState.errorMessage ??
                      'Unable to load account settings.',
                  offlineMessage: settingsState.errorMessage ??
                      'Offline — showing cached account settings',
                  animateSkeleton: false,
                  onRetry: () {
                    ref.read(accountSettingsControllerProvider.notifier).load();
                  },
                  readyChild: _SettingsBody(
                    isWide: isWide,
                    state: settingsState,
                    themeMode: themeMode,
                    buildInfo: buildInfo,
                    fleetState: fleetState,
                    permissionCount: permissions.grants.length,
                    onTogglePush: () {
                      ref
                          .read(accountSettingsControllerProvider.notifier)
                          .togglePushNotifications();
                    },
                    onOpenProfile: () {
                      GoRouter.maybeOf(context)?.go(HugoRoutes.settingsProfile);
                    },
                    onOpenAbout: () => showAboutHugoDialog(context),
                  ),
                ),
              ),
            ],
          );
        },
      ),
    );
  }
}

({HugoStatusKind kind, String label, String fleetVersion}) _resolveFleetParity(
  UiBuildInfo buildInfo,
  FleetVersionState fleetState,
) {
  final fleetVersion = fleetState.fleetVersion ?? kUnreachableFleetVersion;
  final unreachable = fleetState.isUnreachable ||
      fleetVersion.trim().isEmpty ||
      fleetVersion == kUnreachableFleetVersion;
  if (unreachable) {
    return (
      kind: HugoStatusKind.error,
      label: 'UNREACHABLE',
      fleetVersion: kUnreachableFleetVersion,
    );
  }
  final drifted = fleetState.hasUpdateFor(buildInfo);
  return (
    kind: drifted ? HugoStatusKind.warn : HugoStatusKind.ok,
    label: drifted ? 'DRIFT' : 'MATCH',
    fleetVersion: fleetVersion,
  );
}

class _SettingsHeader extends StatelessWidget {
  const _SettingsHeader({
    required this.themeMode,
    required this.isLoggingOut,
    required this.onOpenProfile,
    required this.onCycleTheme,
    required this.onOpenAbout,
    required this.onLogout,
  });

  final HugoThemeMode themeMode;
  final bool isLoggingOut;
  final VoidCallback onOpenProfile;
  final VoidCallback onCycleTheme;
  final VoidCallback onOpenAbout;
  final VoidCallback onLogout;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;

    return DecoratedBox(
      decoration: BoxDecoration(
        color: tokens.surfaceCard,
        border: Border(bottom: BorderSide(color: tokens.fillBorder)),
      ),
      child: Padding(
        padding: const EdgeInsets.all(20),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: <Widget>[
            Text(
              'Account and settings',
              style: Theme.of(context).textTheme.headlineSmall,
            ),
            const SizedBox(height: 4),
            Text(
              'Manage profile, theme appearance, human-endpoint push notifications, and session access.',
              style: TextStyle(
                fontSize: tokens.typeBodySize,
                color: tokens.inkSecondary,
              ),
            ),
            const SizedBox(height: 12),
            Wrap(
              spacing: 8,
              runSpacing: 8,
              children: <Widget>[
                PermissionGate(
                  obj: 'self',
                  act: 'read',
                  child: HugoButton(
                    key: const Key('settings-open-profile'),
                    label: 'Profile & Auth',
                    leadingIcon: Icons.person_outline,
                    variant: HugoButtonVariant.secondary,
                    onPressed: onOpenProfile,
                  ),
                ),
                HugoButton(
                  key: const Key('settings-theme'),
                  label: 'Theme: ${_themeLabel(themeMode)}',
                  leadingIcon: Icons.contrast,
                  variant: HugoButtonVariant.secondary,
                  onPressed: onCycleTheme,
                ),
                HugoButton(
                  key: const Key('settings-about-open'),
                  label: 'About HuGo',
                  leadingIcon: Icons.info_outline,
                  variant: HugoButtonVariant.ghost,
                  onPressed: onOpenAbout,
                ),
                HugoButton(
                  key: const Key('settings-logout'),
                  label: isLoggingOut ? 'Signing out…' : 'Sign out',
                  leadingIcon: Icons.logout,
                  variant: HugoButtonVariant.danger,
                  loading: isLoggingOut,
                  onPressed: onLogout,
                ),
              ],
            ),
          ],
        ),
      ),
    );
  }
}

class _SettingsBody extends StatelessWidget {
  const _SettingsBody({
    required this.isWide,
    required this.state,
    required this.themeMode,
    required this.buildInfo,
    required this.fleetState,
    required this.permissionCount,
    required this.onTogglePush,
    required this.onOpenProfile,
    required this.onOpenAbout,
  });

  final bool isWide;
  final AccountSettingsState state;
  final HugoThemeMode themeMode;
  final UiBuildInfo buildInfo;
  final FleetVersionState fleetState;
  final int permissionCount;
  final VoidCallback onTogglePush;
  final VoidCallback onOpenProfile;
  final VoidCallback onOpenAbout;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final me = state.me;
    final account = state.account;
    final profile = state.profile;
    final displayName =
        profile?.displayName ?? me?.displayName ?? me?.name ?? 'Signed-in user';

    final identityCard = _SettingsSectionCard(
      key: const Key('settings-identity-card'),
      title: 'Signed-in Identity & Tenant',
      statusKind: _accountStatusKind(account?.status),
      statusLabel: _accountStatusLabel(account?.status),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: <Widget>[
          Text(
            displayName,
            style: Theme.of(context).textTheme.titleMedium,
          ),
          const SizedBox(height: 4),
          Text(
            me?.email ?? '—',
            style: TextStyle(
              fontSize: tokens.typeBodySize,
              color: tokens.inkSecondary,
            ),
          ),
          const SizedBox(height: 10),
          Wrap(
            spacing: 8,
            runSpacing: 6,
            children: <Widget>[
              HugoStatusPill(
                kind: HugoStatusKind.info,
                label:
                    'Tenant: ${account?.name ?? me?.accountSlug ?? me?.accountId ?? '—'}',
              ),
              if ((account?.planId ?? '').isNotEmpty)
                HugoStatusPill(
                  kind: HugoStatusKind.idle,
                  label: 'Plan: ${account!.planId}',
                ),
              HugoStatusPill(
                kind: HugoStatusKind.info,
                label: '$permissionCount capabilities',
              ),
            ],
          ),
          if (profile != null) ...<Widget>[
            const SizedBox(height: 10),
            Text(
              'Locale: ${profile.locale ?? 'en-US'} · Timezone: ${profile.timezone ?? 'UTC'}',
              style: TextStyle(
                fontSize: tokens.typeCaptionSize,
                color: tokens.inkMuted,
              ),
            ),
          ],
        ],
      ),
    );

    final preferencesCard = _SettingsSectionCard(
      key: const Key('settings-preferences-card'),
      title: 'Appearance & Push Notifications',
      statusKind: state.pushEnabled ? HugoStatusKind.ok : HugoStatusKind.idle,
      statusLabel: state.pushEnabled ? 'Push enabled' : 'Push off',
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: <Widget>[
          Row(
            children: <Widget>[
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: <Widget>[
                    Text(
                      'Active theme',
                      style: TextStyle(
                        fontSize: tokens.typeBodySize,
                        fontWeight: hugoFontWeight(tokens.typeTitleWeight),
                        color: tokens.inkPrimary,
                      ),
                    ),
                    const SizedBox(height: 2),
                    Text(
                      'Switch between Dark, Light, and High contrast surfaces.',
                      style: TextStyle(
                        fontSize: tokens.typeCaptionSize,
                        color: tokens.inkSecondary,
                      ),
                    ),
                  ],
                ),
              ),
              HugoStatusPill(
                key: const Key('settings-theme-status'),
                kind: HugoStatusKind.info,
                label: _themeLabel(themeMode),
              ),
            ],
          ),
          const SizedBox(height: 14),
          PermissionGate(
            obj: 'self',
            act: 'write',
            child: Row(
              children: <Widget>[
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: <Widget>[
                      Text(
                        'Device push notifications',
                        style: TextStyle(
                          fontSize: tokens.typeBodySize,
                          fontWeight: hugoFontWeight(tokens.typeTitleWeight),
                          color: tokens.inkPrimary,
                        ),
                      ),
                      const SizedBox(height: 2),
                      Text(
                        'Deliver approvals and alerts to human-attended devices (headless companions are skipped).',
                        style: TextStyle(
                          fontSize: tokens.typeCaptionSize,
                          color: tokens.inkSecondary,
                        ),
                      ),
                    ],
                  ),
                ),
                const SizedBox(width: 12),
                HugoButton(
                  key: const Key('settings-push-toggle'),
                  label: state.pushEnabled ? 'Disable push' : 'Enable push',
                  variant: state.pushEnabled
                      ? HugoButtonVariant.secondary
                      : HugoButtonVariant.primary,
                  loading: state.isUpdatingPush,
                  onPressed: onTogglePush,
                ),
              ],
            ),
          ),
          if (state.endpoints.isNotEmpty) ...<Widget>[
            const SizedBox(height: 14),
            Text(
              'Registered endpoints',
              style: TextStyle(
                fontSize: tokens.typeCaptionSize,
                fontWeight: hugoFontWeight(tokens.typeTitleWeight),
                color: tokens.inkSecondary,
              ),
            ),
            const SizedBox(height: 6),
            for (final endpoint in state.endpoints)
              Padding(
                padding: const EdgeInsets.only(bottom: 6),
                child: HugoListRow(
                  title: endpoint.deviceName ?? endpoint.endpointKind.value,
                  subtitle:
                      'Kind: ${endpoint.endpointKind.value} · App ${endpoint.appVersion ?? '—'}',
                  trailing: HugoStatusPill(
                    kind: endpoint.eligibleForNotifications
                        ? HugoStatusKind.ok
                        : HugoStatusKind.idle,
                    label: endpoint.eligibleForNotifications
                        ? (endpoint.pushRegistered ? 'Eligible · Active' : 'Eligible')
                        : 'Companion · Skipped',
                  ),
                ),
              ),
          ],
        ],
      ),
    );

    final versionParity = _resolveFleetParity(buildInfo, fleetState);
    final versionCard = _SettingsSectionCard(
      key: const Key('settings-version-card'),
      title: 'Client Build & Version Info',
      statusKind: versionParity.kind,
      statusLabel: versionParity.label,
      child: Wrap(
        spacing: 12,
        runSpacing: 8,
        alignment: WrapAlignment.spaceBetween,
        crossAxisAlignment: WrapCrossAlignment.center,
        children: <Widget>[
          Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: <Widget>[
              Text(
                'v${buildInfo.version}',
                style: TextStyle(
                  fontFamily: tokens.typeFontMono.split(',').first.trim(),
                  fontSize: tokens.typeBodySize,
                  fontWeight: hugoFontWeight(tokens.typeTitleWeight),
                  color: tokens.inkPrimary,
                ),
              ),
              const SizedBox(height: 2),
              Text(
                'Build #${buildInfo.build} · Commit ${buildInfo.shortHash} · Platform ${resolveClientPlatformLabel()}',
                style: TextStyle(
                  fontSize: tokens.typeCaptionSize,
                  color: tokens.inkSecondary,
                ),
              ),
            ],
          ),
          HugoButton(
            label: 'Version details',
            variant: HugoButtonVariant.secondary,
            size: HugoButtonSize.sm,
            onPressed: onOpenAbout,
          ),
        ],
      ),
    );

    return SingleChildScrollView(
      padding: const EdgeInsets.all(20),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: <Widget>[
          if (isWide)
            Row(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: <Widget>[
                Expanded(child: identityCard),
                const SizedBox(width: 16),
                Expanded(child: preferencesCard),
              ],
            )
          else ...<Widget>[
            identityCard,
            const SizedBox(height: 16),
            preferencesCard,
          ],
          const SizedBox(height: 16),
          versionCard,
        ],
      ),
    );
  }
}

class _SettingsSectionCard extends StatelessWidget {
  const _SettingsSectionCard({
    super.key,
    required this.title,
    required this.statusKind,
    required this.statusLabel,
    required this.child,
  });

  final String title;
  final HugoStatusKind statusKind;
  final String statusLabel;
  final Widget child;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    return DecoratedBox(
      decoration: BoxDecoration(
        color: tokens.surfaceCard,
        borderRadius: BorderRadius.circular(tokens.radiusLg),
        border: Border.all(color: tokens.fillBorder),
      ),
      child: Padding(
        padding: const EdgeInsets.all(16),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: <Widget>[
            Row(
              children: <Widget>[
                Expanded(
                  child: Text(
                    title,
                    style: Theme.of(context).textTheme.titleSmall,
                  ),
                ),
                HugoStatusPill(kind: statusKind, label: statusLabel),
              ],
            ),
            const SizedBox(height: 12),
            child,
          ],
        ),
      ),
    );
  }
}
