import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';
import 'package:hugo_attention/hugo_attention.dart';
import 'package:hugo_ui/hugo_ui.dart';

/// Menu item displayed in the desktop system tray / menu bar dropdown.
@immutable
class HugoTrayMenuItem {
  const HugoTrayMenuItem({
    required this.id,
    required this.label,
    this.enabled = true,
    this.route,
  });

  final String id;
  final String label;
  final bool enabled;
  final String? route;

  Map<String, Object?> toJson() => <String, Object?>{
    'id': id,
    'label': label,
    'enabled': enabled,
    if (route != null) 'route': route,
  };
}

/// Complete tray render state pushed to macOS Menu Bar, Windows System Tray,
/// or Linux AppIndicator. Status ALWAYS includes visible text labels (never
/// colour alone) per `D-052` and UI Clicks accessibility rules.
@immutable
class HugoTrayRenderState {
  const HugoTrayRenderState({
    required this.snapshot,
    required this.platform,
    required this.iconSvg,
    required this.iconPngBytes,
    required this.statusLabel,
    required this.tooltip,
    required this.menuItems,
  });

  final AttentionSnapshot snapshot;
  final TrayPlatform platform;
  final String iconSvg;
  final Uint8List iconPngBytes;
  final String statusLabel;
  final String tooltip;
  final List<HugoTrayMenuItem> menuItems;
}

/// Platform adapter that applies tray icons, tooltips, and menus to the OS.
abstract interface class HugoTrayAdapter {
  Future<void> applyTrayState(HugoTrayRenderState state);
  Future<void> showMainWindow();
}

/// MethodChannel tray adapter for macOS / Windows / Linux desktop shells.
class MethodChannelHugoTrayAdapter implements HugoTrayAdapter {
  MethodChannelHugoTrayAdapter({MethodChannel? channel})
      : _channel = channel ?? const MethodChannel('ai.hugo.app/desktop_tray');

  final MethodChannel _channel;

  @override
  Future<void> applyTrayState(HugoTrayRenderState state) async {
    await _channel.invokeMethod<void>('applyTrayState', <String, Object?>{
      'state': state.snapshot.state.wireName,
      'platform': state.platform.slug,
      'status_label': state.statusLabel,
      'tooltip': state.tooltip,
      'badge_count': state.snapshot.badgeCount,
      'badge_text': state.snapshot.badgeText,
      'icon_png': state.iconPngBytes,
      'icon_svg': state.iconSvg,
      'menu_items': state.menuItems.map((m) => m.toJson()).toList(),
    });
  }

  @override
  Future<void> showMainWindow() async {
    await _channel.invokeMethod<void>('showMainWindow');
  }
}

/// Deterministic in-memory tray adapter for desktop unit & widget tests.
class FakeHugoTrayAdapter implements HugoTrayAdapter {
  final List<HugoTrayRenderState> history = <HugoTrayRenderState>[];
  int showWindowCalls = 0;

  HugoTrayRenderState? get latest => history.isEmpty ? null : history.last;

  @override
  Future<void> applyTrayState(HugoTrayRenderState state) async {
    history.add(state);
  }

  @override
  Future<void> showMainWindow() async {
    showWindowCalls += 1;
  }
}

/// Desktop system-tray / menu-bar controller wired to `packages/hugo_attention`.
///
/// Renders deterministic 5-state icons (`urgent`, `attention_needed`, `working`,
/// `idle`, `offline`), pairs every state with explicit text labels and numeric
/// badges, and jumps straight to the highest-priority pending target on click.
class HugoDesktopTrayController {
  HugoDesktopTrayController({
    required this.adapter,
    required this.onNavigate,
    this.platform = TrayPlatform.macos,
    this.themeMode = HugoThemeMode.dark,
    this.reducedMotion = false,
  });

  final HugoTrayAdapter adapter;
  final void Function(String route) onNavigate;
  final TrayPlatform platform;
  final HugoThemeMode themeMode;
  final bool reducedMotion;

  AttentionEventTracker _tracker = AttentionEventTracker();
  int _maxBadgeCount = defaultMaxBadgeCount;
  HugoTrayRenderState? _current;

  HugoTrayRenderState? get current => _current;
  AttentionSnapshot get snapshot =>
      _tracker.toSnapshot(maxBadgeCount: _maxBadgeCount);

  /// Computes and applies a fresh tray state from [signals] and synchronizes
  /// the internal event tracker so subsequent `setOnline` or `applyStreamEvent`
  /// calls preserve the latest signal state instead of clobbering it.
  Future<HugoTrayRenderState> updateFromSignals(AttentionSignals signals) async {
    _maxBadgeCount = signals.maxBadgeCount;
    _tracker = _trackerFromSignals(signals);
    final snap = computeAttentionState(signals);
    return _publishSnapshot(snap);
  }

  /// Applies an AsyncAPI [AttentionStreamEvent] and refreshes the tray icon,
  /// badge, and status menu item deterministically.
  Future<HugoTrayRenderState> applyStreamEvent(AttentionStreamEvent event) async {
    _tracker = _tracker.applyEvent(event);
    return _publishSnapshot(
      _tracker.toSnapshot(maxBadgeCount: _maxBadgeCount),
    );
  }

  /// Updates online/offline connectivity and refreshes the tray state.
  Future<HugoTrayRenderState> setOnline(bool online) async {
    _tracker = _tracker.setOnline(online);
    return _publishSnapshot(
      _tracker.toSnapshot(maxBadgeCount: _maxBadgeCount),
    );
  }

  static Set<String> _syntheticIds(String prefix, int count) {
    if (count <= 0) return const <String>{};
    return <String>{for (var i = 0; i < count; i++) '$prefix:$i'};
  }

  static AttentionEventTracker _trackerFromSignals(AttentionSignals signals) {
    final targetsByKey = <String, AttentionTarget>{};
    for (var i = 0; i < signals.targets.length; i++) {
      final t = signals.targets[i];
      targetsByKey['signal:${t.kind.name}:${t.id}:$i'] = t;
    }
    final urgentCount =
        (signals.failedRuns < 0 ? 0 : signals.failedRuns) +
        (signals.urgentAlerts < 0 ? 0 : signals.urgentAlerts);
    return AttentionEventTracker(
      activeRunIds: _syntheticIds('signal_active', signals.activeRuns),
      failedRunIds: _syntheticIds('signal_urgent', urgentCount),
      approvalIds: _syntheticIds('signal_approval', signals.pendingApprovals),
      mfaIds: _syntheticIds('signal_mfa', signals.pendingMfaPrompts),
      signInIds: _syntheticIds('signal_signin', signals.pendingSignInRequests),
      questionIds: _syntheticIds('signal_question', signals.pendingQuestions),
      discoveryIds:
          _syntheticIds('signal_discovery', signals.pendingDiscoveryConsents),
      targetsByKey: targetsByKey,
      online: signals.online,
    );
  }

  /// Handles clicking the tray icon or selecting the primary attention item:
  /// brings the app window forward and navigates straight to the highest-priority
  /// pending item (`primaryTarget.route`), falling back to `/approvals` or `/`.
  Future<String> handleTrayClick({String? menuItemId}) async {
    await adapter.showMainWindow();
    final currentSnap = _current?.snapshot ?? snapshot;

    if (menuItemId == 'open_approvals') {
      onNavigate('/approvals');
      return '/approvals';
    }
    if (menuItemId == 'open_home') {
      onNavigate('/');
      return '/';
    }

    final targetRoute = currentSnap.primaryTarget?.route ??
        (currentSnap.state == AttentionState.attentionNeeded ||
                currentSnap.state == AttentionState.urgent
            ? '/approvals'
            : '/');
    onNavigate(targetRoute);
    return targetRoute;
  }

  Future<HugoTrayRenderState> _publishSnapshot(AttentionSnapshot snap) async {
    final svg = generateTrayIconSvg(
      snap,
      mode: themeMode,
      platform: platform,
      reducedMotion: reducedMotion,
    );
    final png = generateTrayIconPng(
      snap,
      mode: themeMode,
      platform: platform,
      reducedMotion: reducedMotion,
    );
    final statusLabel = snap.badgeText != null
        ? '${snap.shortLabel} (${snap.badgeText})'
        : snap.shortLabel;
    final tooltip = 'HUGO — ${snap.accessibleLabel}';
    final primaryRoute = snap.primaryTarget?.route;

    final menuItems = <HugoTrayMenuItem>[
      HugoTrayMenuItem(
        id: 'status_header',
        label: 'Status: $statusLabel',
        enabled: false,
      ),
      if (primaryRoute != null)
        HugoTrayMenuItem(
          id: 'jump_attention',
          label: 'Jump to ${snap.shortLabel.toLowerCase()} item',
          route: primaryRoute,
        ),
      const HugoTrayMenuItem(
        id: 'open_approvals',
        label: 'Open Approvals',
        route: '/approvals',
      ),
      const HugoTrayMenuItem(
        id: 'open_home',
        label: 'Open HUGO',
        route: '/',
      ),
    ];

    final state = HugoTrayRenderState(
      snapshot: snap,
      platform: platform,
      iconSvg: svg,
      iconPngBytes: png,
      statusLabel: statusLabel,
      tooltip: tooltip,
      menuItems: List<HugoTrayMenuItem>.unmodifiable(menuItems),
    );
    _current = state;
    await adapter.applyTrayState(state);
    return state;
  }
}
