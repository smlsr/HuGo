import 'dart:async';

import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../data/repos/repo_result.dart';
import '../features/about/about.dart';
import 'auth_state.dart';
import 'logging.dart';
import 'router.dart';
import 'screen_state.dart';
import 'version_footer.dart';

/// Breakpoint separating wide desktop sidebar layout from narrow mobile/tablet
/// tabbed layout (`DESIGN.md` §18, `UIF-FL-SHELL`).
const double kShellWideBreakpoint = 840.0;

/// Navigation destination mounted in [HugoAppShell].
@immutable
class ShellNavItem {
  const ShellNavItem({
    required this.id,
    required this.label,
    required this.route,
    required this.icon,
    required this.requiredPermissions,
    this.primaryTab = false,
    this.keywords = const <String>[],
  });

  final String id;
  final String label;
  final String route;
  final IconData icon;
  final List<PermissionRequirement> requiredPermissions;
  final bool primaryTab;
  final List<String> keywords;

  bool isActiveFor(String location) {
    if (route == HugoRoutes.roster) {
      return location == HugoRoutes.roster ||
          location.startsWith('/bots/') ||
          location.startsWith('/channels/');
    }
    if (route == HugoRoutes.companions && location.startsWith('/computers/')) {
      return true;
    }
    return location == route || location.startsWith('$route/');
  }
}

/// All 11 Flutter shell navigation items from `docs/spec/SCREENS.md`, each
/// gated exclusively by Casbin `(obj, act)` capabilities from
/// `docs/spec/AUTH-TENANCY.md` §5 (never role checks).
const List<ShellNavItem> kShellNavItems = <ShellNavItem>[
  ShellNavItem(
    id: 'roster',
    label: 'Roster',
    route: HugoRoutes.roster,
    icon: Icons.smart_toy_outlined,
    requiredPermissions: <PermissionRequirement>[
      PermissionRequirement('bot', 'read'),
      PermissionRequirement('channel', 'read'),
    ],
    primaryTab: true,
    keywords: <String>['home', 'bots', 'channels', 'chat'],
  ),
  ShellNavItem(
    id: 'approvals',
    label: 'Approvals',
    route: HugoRoutes.approvals,
    icon: Icons.verified_user_outlined,
    requiredPermissions: <PermissionRequirement>[
      PermissionRequirement('approval', 'read'),
    ],
    primaryTab: true,
    keywords: <String>['inbox', 'cards', 'confirm'],
  ),
  ShellNavItem(
    id: 'routines',
    label: 'Routines',
    route: HugoRoutes.routines,
    icon: Icons.schedule_outlined,
    requiredPermissions: <PermissionRequirement>[
      PermissionRequirement('routine', 'read'),
    ],
    primaryTab: true,
    keywords: <String>['schedules', 'cron', 'webhooks'],
  ),
  ShellNavItem(
    id: 'skills',
    label: 'Skills',
    route: HugoRoutes.skills,
    icon: Icons.auto_fix_high_outlined,
    requiredPermissions: <PermissionRequirement>[
      PermissionRequirement('skill', 'read'),
    ],
    keywords: <String>['teach', 'prompts'],
  ),
  ShellNavItem(
    id: 'plugins',
    label: 'Plugins',
    route: HugoRoutes.plugins,
    icon: Icons.extension_outlined,
    requiredPermissions: <PermissionRequirement>[
      PermissionRequirement('plugin', 'read'),
      PermissionRequirement('registry', 'read'),
    ],
    keywords: <String>['registry', 'marketplace'],
  ),
  ShellNavItem(
    id: 'mcp',
    label: 'MCP',
    route: HugoRoutes.mcp,
    icon: Icons.hub_outlined,
    requiredPermissions: <PermissionRequirement>[
      PermissionRequirement('mcp_server', 'read'),
    ],
    keywords: <String>['servers', 'tools', 'oauth'],
  ),
  ShellNavItem(
    id: 'companions',
    label: 'Companions',
    route: HugoRoutes.companions,
    icon: Icons.desktop_windows_outlined,
    requiredPermissions: <PermissionRequirement>[
      PermissionRequirement('computer', 'read'),
    ],
    primaryTab: true,
    keywords: <String>['computers', 'sandboxes', 'live'],
  ),
  ShellNavItem(
    id: 'devices',
    label: 'Devices',
    route: HugoRoutes.devices,
    icon: Icons.devices_outlined,
    requiredPermissions: <PermissionRequirement>[
      PermissionRequirement('device', 'read'),
    ],
    keywords: <String>['hosts', 'phones', 'link'],
  ),
  ShellNavItem(
    id: 'models',
    label: 'Models',
    route: HugoRoutes.models,
    icon: Icons.memory_outlined,
    requiredPermissions: <PermissionRequirement>[
      PermissionRequirement('inference', 'use'),
      PermissionRequirement('api_key', 'admin'),
    ],
    keywords: <String>['inference', 'engines', 'api keys'],
  ),
  ShellNavItem(
    id: 'audit',
    label: 'Audit',
    route: HugoRoutes.audit,
    icon: Icons.receipt_long_outlined,
    requiredPermissions: <PermissionRequirement>[
      PermissionRequirement('audit', 'read'),
    ],
    keywords: <String>['activity', 'events', 'export'],
  ),
  ShellNavItem(
    id: 'settings',
    label: 'Settings',
    route: HugoRoutes.settings,
    icon: Icons.settings_outlined,
    requiredPermissions: <PermissionRequirement>[
      PermissionRequirement('self', 'read'),
    ],
    primaryTab: true,
    keywords: <String>['account', 'theme', 'profile', 'logout'],
  ),
];

/// Filters [items] to only destinations permitted by [permissions].
List<ShellNavItem> visibleShellNavItems(
  ShellPermissions permissions, {
  List<ShellNavItem> items = kShellNavItems,
}) {
  return items
      .where(
        (ShellNavItem item) => permissions.allowsAny(item.requiredPermissions),
      )
      .toList(growable: false);
}

/// Builds the permission-filtered command palette actions for [HugoAppShell].
List<HugoCommandItem> buildShellCommandItems({
  required ShellPermissions permissions,
  required ValueChanged<String> onNavigate,
  VoidCallback? onOpenAbout,
  List<ShellNavItem> navItems = kShellNavItems,
}) {
  final commands = <HugoCommandItem>[];

  for (final item in visibleShellNavItems(permissions, items: navItems)) {
    commands.add(
      HugoCommandItem(
        id: 'nav-${item.id}',
        title: item.label,
        category: 'Navigation',
        keywords: item.keywords,
        onSelect: () => onNavigate(item.route),
      ),
    );
  }

  if (permissions.can('bot', 'write')) {
    commands.add(
      HugoCommandItem(
        id: 'new-bot',
        title: 'Create a bot',
        category: 'Actions',
        keywords: const <String>['new', 'bot', 'template', 'import'],
        onSelect: () => onNavigate(HugoRoutes.newBot),
      ),
    );
  }

  if (permissions.can('device', 'write')) {
    commands.add(
      HugoCommandItem(
        id: 'link-device',
        title: 'Link a device',
        category: 'Actions',
        keywords: const <String>['pair', 'qr', 'code', 'companion'],
        onSelect: () => onNavigate(HugoRoutes.link),
      ),
    );
  }

  commands.add(
    HugoCommandItem(
      id: 'system-health',
      title: 'System Health & Build Versions',
      category: 'Diagnostics',
      keywords: const <String>['health', 'version', 'fleet', 'status'],
      onSelect: () => onNavigate(HugoRoutes.health),
    ),
  );

  if (onOpenAbout != null) {
    commands.add(
      HugoCommandItem(
        id: 'about-hugo',
        title: 'About HuGo',
        category: 'Diagnostics',
        keywords: const <String>['about', 'version', 'build', 'commit'],
        onSelect: onOpenAbout,
      ),
    );
  }

  return commands;
}

/// Adaptive HUGO application shell (`UIF-FL-SHELL`):
/// - Persistent left sidebar (`Key('shell-sidebar')`) on wide screens
///   (`width >= 840`)
/// - Bottom tab strip (`Key('shell-tabs')`) + overflow sheet on narrow screens
/// - Keyboard-first command palette (`Key('cmdk-open')`, Cmd/Ctrl+K)
/// - `getMyPermissions` capability filtering (hiding disallowed destinations
///   and actions with zero role checks)
/// - Offline banner when `connectivityStatusProvider` is offline
/// - [VersionFooter] on every screen
class HugoAppShell extends ConsumerWidget {
  const HugoAppShell({
    super.key,
    required this.location,
    required this.child,
    this.onNavigate,
  });

  final String location;
  final Widget child;
  final ValueChanged<String>? onNavigate;

  void _navigate(BuildContext context, String route) {
    final override = onNavigate;
    if (override != null) {
      override(route);
      return;
    }
    GoRouter.maybeOf(context)?.go(route);
  }

  Future<void> _openAboutFromPalette(BuildContext context) async {
    await Navigator.of(context, rootNavigator: true).maybePop();
    if (!context.mounted) return;
    await showAboutHugoDialog(
      context,
      onOpenHealth: () => _navigate(context, HugoRoutes.health),
    );
  }

  void _openCommandPalette(
    BuildContext context,
    WidgetRef ref,
    ShellPermissions permissions,
  ) {
    ref.read(hugoShellEventEmitterProvider).info(
          msg: 'command palette opened',
          outcome: 'cmdk_opened',
          accountId: ref.read(authStateProvider).accountId,
        );
    final items = buildShellCommandItems(
      permissions: permissions,
      onNavigate: (String route) {
        Navigator.of(context, rootNavigator: true).maybePop();
        _navigate(context, route);
      },
      onOpenAbout: () => unawaited(_openAboutFromPalette(context)),
    );
    showHugoCommandPalette<void>(
      context: context,
      items: items,
    );
  }

  void _openMoreNavSheet(
    BuildContext context,
    List<ShellNavItem> secondaryItems,
  ) {
    showHugoSheet<void>(
      context: context,
      builder: (BuildContext sheetContext) => HugoSheet(
        title: 'More destinations',
        child: SingleChildScrollView(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: <Widget>[
              for (final item in secondaryItems)
                HugoListRow(
                  key: Key('nav-sheet-${item.id}'),
                  title: item.label,
                  leading: Icon(item.icon, size: 18),
                  selected: item.isActiveFor(location),
                  onTap: () {
                    Navigator.of(sheetContext).maybePop();
                    _navigate(context, item.route);
                  },
                ),
            ],
          ),
        ),
      ),
    );
  }

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final permissionsAsync = ref.watch(shellPermissionsProvider);
    final permissions = permissionsAsync.maybeWhen(
      data: (ShellPermissions p) => p,
      orElse: ShellPermissions.empty,
    );
    final connectivity = ref.watch(connectivityStatusProvider);
    final visibleItems = visibleShellNavItems(permissions);
    final primaryTabs = visibleItems
        .where((ShellNavItem item) => item.primaryTab)
        .toList(growable: false);
    final secondaryItems = visibleItems
        .where((ShellNavItem item) => !item.primaryTab)
        .toList(growable: false);

    return CallbackShortcuts(
      bindings: <ShortcutActivator, VoidCallback>{
        const SingleActivator(LogicalKeyboardKey.keyK, meta: true): () =>
            _openCommandPalette(context, ref, permissions),
        const SingleActivator(LogicalKeyboardKey.keyK, control: true): () =>
            _openCommandPalette(context, ref, permissions),
      },
      child: Focus(
        autofocus: true,
        child: Scaffold(
          body: SafeArea(
            child: LayoutBuilder(
              builder: (BuildContext context, BoxConstraints constraints) {
                final isWide = constraints.maxWidth >= kShellWideBreakpoint;
                final contentColumn = Column(
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  children: <Widget>[
                    _ShellTopBar(
                      location: location,
                      isWide: isWide,
                      showMoreButton: !isWide && secondaryItems.isNotEmpty,
                      onOpenMore: () =>
                          _openMoreNavSheet(context, secondaryItems),
                      onOpenCommandPalette: () =>
                          _openCommandPalette(context, ref, permissions),
                    ),
                    if (connectivity == ConnectivityStatus.offline)
                      const HugoOfflineBanner(),
                    Expanded(child: child),
                    const VersionFooter(),
                    if (!isWide)
                      _ShellBottomTabs(
                        items: primaryTabs,
                        location: location,
                        onSelect: (String route) => _navigate(context, route),
                      ),
                  ],
                );

                if (isWide) {
                  return Row(
                    crossAxisAlignment: CrossAxisAlignment.stretch,
                    children: <Widget>[
                      _ShellSidebar(
                        items: visibleItems,
                        location: location,
                        onSelect: (String route) => _navigate(context, route),
                      ),
                      Expanded(child: contentColumn),
                    ],
                  );
                }

                return contentColumn;
              },
            ),
          ),
        ),
      ),
    );
  }
}

class _ShellTopBar extends StatelessWidget {
  const _ShellTopBar({
    required this.location,
    required this.isWide,
    required this.showMoreButton,
    required this.onOpenMore,
    required this.onOpenCommandPalette,
  });

  final String location;
  final bool isWide;
  final bool showMoreButton;
  final VoidCallback onOpenMore;
  final VoidCallback onOpenCommandPalette;

  @override
  Widget build(BuildContext context) {
    final hugo = context.hugoTheme;
    final tokens = hugo.tokens;

    return DecoratedBox(
      key: const Key('shell-top-bar'),
      decoration: BoxDecoration(
        color: tokens.surfaceSidebar,
        border: Border(
          bottom: BorderSide(
            color: hugo.isHighContrast
                ? tokens.fillBorderStrong
                : tokens.fillBorder,
            width: hugo.isHighContrast ? 1.5 : 1.0,
          ),
        ),
      ),
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
        child: Row(
          children: <Widget>[
            if (!isWide) ...<Widget>[
              Text(
                'HUGO',
                style: TextStyle(
                  fontSize: tokens.typeTitleSize,
                  fontWeight: hugoFontWeight(tokens.typeHeadingWeight),
                  color: tokens.inkPrimary,
                ),
              ),
              const SizedBox(width: 8),
            ],
            if (showMoreButton) ...<Widget>[
              HugoButton(
                key: const Key('shell-more-nav'),
                label: 'More',
                leadingIcon: Icons.menu,
                size: HugoButtonSize.sm,
                variant: HugoButtonVariant.ghost,
                onPressed: onOpenMore,
              ),
              const SizedBox(width: 8),
            ],
            const Spacer(),
            Semantics(
              button: true,
              label: 'Open command palette',
              child: HugoButton(
                key: const Key('cmdk-open'),
                label: isWide ? 'Search · ⌘K' : 'Search',
                leadingIcon: Icons.search,
                size: HugoButtonSize.sm,
                variant: HugoButtonVariant.secondary,
                onPressed: onOpenCommandPalette,
              ),
            ),
          ],
        ),
      ),
    );
  }
}

class _ShellSidebar extends StatelessWidget {
  const _ShellSidebar({
    required this.items,
    required this.location,
    required this.onSelect,
  });

  final List<ShellNavItem> items;
  final String location;
  final ValueChanged<String> onSelect;

  @override
  Widget build(BuildContext context) {
    final hugo = context.hugoTheme;
    final tokens = hugo.tokens;

    return Container(
      key: const Key('shell-sidebar'),
      width: 228,
      decoration: BoxDecoration(
        color: tokens.surfaceSidebar,
        border: Border(
          right: BorderSide(
            color: hugo.isHighContrast
                ? tokens.fillBorderStrong
                : tokens.fillBorder,
            width: hugo.isHighContrast ? 1.5 : 1.0,
          ),
        ),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: <Widget>[
          Padding(
            padding: const EdgeInsets.fromLTRB(16, 16, 16, 12),
            child: Row(
              children: <Widget>[
                Container(
                  width: 10,
                  height: 10,
                  decoration: BoxDecoration(
                    color: hugo.accentColor,
                    shape: BoxShape.circle,
                  ),
                ),
                const SizedBox(width: 10),
                Text(
                  'HUGO',
                  style: TextStyle(
                    fontSize: tokens.typeHeadingSize,
                    fontWeight: hugoFontWeight(tokens.typeHeadingWeight),
                    color: tokens.inkPrimary,
                  ),
                ),
              ],
            ),
          ),
          Expanded(
            child: ListView.separated(
              padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 4),
              itemCount: items.length,
              separatorBuilder: (_, _) => const SizedBox(height: 2),
              itemBuilder: (BuildContext context, int index) {
                final item = items[index];
                final selected = item.isActiveFor(location);
                return Semantics(
                  button: true,
                  selected: selected,
                  label: item.label,
                  child: Material(
                    color: selected
                        ? tokens.fillSubtle
                        : const Color(0x00000000),
                    shape: RoundedRectangleBorder(
                      borderRadius: BorderRadius.circular(tokens.radiusMd),
                      side: BorderSide(
                        color: selected && hugo.isHighContrast
                            ? hugo.accentColor
                            : const Color(0x00000000),
                        width: 1.5,
                      ),
                    ),
                    child: InkWell(
                      key: Key('nav-${item.id}'),
                      onTap: () => onSelect(item.route),
                      borderRadius: BorderRadius.circular(tokens.radiusMd),
                      child: Padding(
                        padding: const EdgeInsets.symmetric(
                          horizontal: 10,
                          vertical: 9,
                        ),
                        child: Row(
                          children: <Widget>[
                            Icon(
                              item.icon,
                              size: 18,
                              color: selected
                                  ? hugo.accentColor
                                  : tokens.inkSecondary,
                            ),
                            const SizedBox(width: 10),
                            Expanded(
                              child: Text(
                                item.label,
                                overflow: TextOverflow.ellipsis,
                                style: TextStyle(
                                  fontSize: tokens.typeBodySize,
                                  fontWeight: hugoFontWeight(
                                    selected
                                        ? tokens.typeTitleWeight
                                        : tokens.typeBodyWeight,
                                  ),
                                  color: selected
                                      ? tokens.inkPrimary
                                      : tokens.inkSecondary,
                                ),
                              ),
                            ),
                          ],
                        ),
                      ),
                    ),
                  ),
                );
              },
            ),
          ),
        ],
      ),
    );
  }
}

class _ShellBottomTabs extends StatelessWidget {
  const _ShellBottomTabs({
    required this.items,
    required this.location,
    required this.onSelect,
  });

  final List<ShellNavItem> items;
  final String location;
  final ValueChanged<String> onSelect;

  @override
  Widget build(BuildContext context) {
    final hugo = context.hugoTheme;
    final tokens = hugo.tokens;

    return DecoratedBox(
      key: const Key('shell-tabs'),
      decoration: BoxDecoration(
        color: tokens.surfaceSidebar,
        border: Border(
          top: BorderSide(
            color: hugo.isHighContrast
                ? tokens.fillBorderStrong
                : tokens.fillBorder,
            width: hugo.isHighContrast ? 1.5 : 1.0,
          ),
        ),
      ),
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 4, vertical: 6),
        child: items.isEmpty
            ? const SizedBox(height: 4)
            : Row(
                children: <Widget>[
                  for (final item in items)
                    Expanded(
                      child: _ShellTabButton(
                        item: item,
                        selected: item.isActiveFor(location),
                        onTap: () => onSelect(item.route),
                      ),
                    ),
                ],
              ),
      ),
    );
  }
}

class _ShellTabButton extends StatelessWidget {
  const _ShellTabButton({
    required this.item,
    required this.selected,
    required this.onTap,
  });

  final ShellNavItem item;
  final bool selected;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final hugo = context.hugoTheme;
    final tokens = hugo.tokens;

    return Semantics(
      button: true,
      selected: selected,
      label: item.label,
      child: InkWell(
        key: Key('tab-${item.id}'),
        onTap: onTap,
        borderRadius: BorderRadius.circular(tokens.radiusSm),
        child: Padding(
          padding: const EdgeInsets.symmetric(vertical: 6, horizontal: 2),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: <Widget>[
              Icon(
                item.icon,
                size: 18,
                color: selected ? hugo.accentColor : tokens.inkSecondary,
              ),
              const SizedBox(height: 2),
              Text(
                item.label,
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(
                  fontSize: tokens.typeCaptionSize,
                  fontWeight: hugoFontWeight(
                    selected ? tokens.typeTitleWeight : tokens.typeBodyWeight,
                  ),
                  color: selected ? tokens.inkPrimary : tokens.inkSecondary,
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}
