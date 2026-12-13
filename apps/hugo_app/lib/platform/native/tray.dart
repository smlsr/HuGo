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

enum _TraySignalCategory {
  activeRun,
  failedRun,
  approval,
  mfa,
  signIn,
  question,
  discovery,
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

  final Map<_TraySignalCategory, Set<String>> _realIds =
      <_TraySignalCategory, Set<String>>{
    for (final cat in _TraySignalCategory.values) cat: <String>{},
  };
  final Map<_TraySignalCategory, List<String>> _placeholders =
      <_TraySignalCategory, List<String>>{
    for (final cat in _TraySignalCategory.values) cat: <String>[],
  };

  HugoTrayRenderState? get current => _current;
  AttentionSnapshot get snapshot =>
      _tracker.toSnapshot(maxBadgeCount: _maxBadgeCount);

  /// Computes and applies a fresh tray state from [signals] and synchronizes
  /// the internal event tracker so subsequent `setOnline` or `applyStreamEvent`
  /// calls reconcile real IDs and placeholders without clobbering or double-counting.
  Future<HugoTrayRenderState> updateFromSignals(AttentionSignals signals) async {
    _maxBadgeCount = signals.maxBadgeCount;
    _tracker = _seedTrackerFromSignals(signals);
    return _publishSnapshot(
      _tracker.toSnapshot(maxBadgeCount: _maxBadgeCount),
    );
  }

  /// Applies an AsyncAPI [AttentionStreamEvent] and refreshes the tray icon,
  /// badge, and status menu item deterministically.
  Future<HugoTrayRenderState> applyStreamEvent(AttentionStreamEvent event) async {
    _reconcileBeforeEvent(event);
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

  static String? _trackerKey(AttentionTargetKind kind, String id) =>
      switch (kind) {
        AttentionTargetKind.failedRun => 'failed_run:$id',
        AttentionTargetKind.approval => 'approval:$id',
        AttentionTargetKind.mfa => 'mfa:$id',
        AttentionTargetKind.signIn => 'sign_in:$id',
        AttentionTargetKind.question => 'question:$id',
        AttentionTargetKind.discoveryConsent => 'discovery:$id',
        AttentionTargetKind.urgentAlert => 'urgent_alert:$id',
        AttentionTargetKind.run => null,
      };

  static String? _readEventString(Map<String, Object?> data, String key) {
    final val = data[key];
    if (val is String && val.trim().isNotEmpty) {
      return val.trim();
    }
    return null;
  }

  static int _nonNegative(int value) => value <= 0 ? 0 : value;

  Set<String> _buildCategoryIdSet(
    _TraySignalCategory category,
    String prefix,
    int totalCount,
  ) {
    final real = _realIds[category]!;
    final placeholders = _placeholders[category]!;
    final remainder = _nonNegative(totalCount) - real.length;
    for (var i = 0; i < remainder; i++) {
      placeholders.add('~$prefix#$i');
    }
    return <String>{...real, ...placeholders};
  }

  AttentionEventTracker _seedTrackerFromSignals(AttentionSignals signals) {
    for (final cat in _TraySignalCategory.values) {
      _realIds[cat]!.clear();
      _placeholders[cat]!.clear();
    }

    final targetsByKey = <String, AttentionTarget>{};
    for (final target in signals.targets) {
      final id = target.id.trim();
      if (id.isEmpty) continue;
      final key = _trackerKey(target.kind, id);
      switch (target.kind) {
        case AttentionTargetKind.failedRun:
          _realIds[_TraySignalCategory.failedRun]!.add(id);
          targetsByKey[key!] = target;
        case AttentionTargetKind.urgentAlert:
          _realIds[_TraySignalCategory.failedRun]!.add(id);
          targetsByKey[key!] = target;
        case AttentionTargetKind.approval:
          _realIds[_TraySignalCategory.approval]!.add(id);
          targetsByKey[key!] = target;
        case AttentionTargetKind.mfa:
          _realIds[_TraySignalCategory.mfa]!.add(id);
          targetsByKey[key!] = target;
        case AttentionTargetKind.signIn:
          _realIds[_TraySignalCategory.signIn]!.add(id);
          targetsByKey[key!] = target;
        case AttentionTargetKind.question:
          _realIds[_TraySignalCategory.question]!.add(id);
          targetsByKey[key!] = target;
        case AttentionTargetKind.discoveryConsent:
          _realIds[_TraySignalCategory.discovery]!.add(id);
          targetsByKey[key!] = target;
        case AttentionTargetKind.run:
          // Run targets belong in activeRunIds only — never targetsByKey — because
          // run.finished does not evict targetsByKey entries.
          _realIds[_TraySignalCategory.activeRun]!.add(id);
      }
    }

    final urgentTotal =
        _nonNegative(signals.failedRuns) + _nonNegative(signals.urgentAlerts);

    return AttentionEventTracker(
      activeRunIds: _buildCategoryIdSet(
        _TraySignalCategory.activeRun,
        'run',
        signals.activeRuns,
      ),
      failedRunIds: _buildCategoryIdSet(
        _TraySignalCategory.failedRun,
        'failed_run',
        urgentTotal,
      ),
      approvalIds: _buildCategoryIdSet(
        _TraySignalCategory.approval,
        'approval',
        signals.pendingApprovals,
      ),
      mfaIds: _buildCategoryIdSet(
        _TraySignalCategory.mfa,
        'mfa',
        signals.pendingMfaPrompts,
      ),
      signInIds: _buildCategoryIdSet(
        _TraySignalCategory.signIn,
        'sign_in',
        signals.pendingSignInRequests,
      ),
      questionIds: _buildCategoryIdSet(
        _TraySignalCategory.question,
        'question',
        signals.pendingQuestions,
      ),
      discoveryIds: _buildCategoryIdSet(
        _TraySignalCategory.discovery,
        'discovery',
        signals.pendingDiscoveryConsents,
      ),
      targetsByKey: targetsByKey,
      online: signals.online,
    );
  }

  bool _popAndClearPlaceholder(_TraySignalCategory category) {
    final list = _placeholders[category]!;
    if (list.isEmpty) return false;
    final ph = list.removeLast();
    switch (category) {
      case _TraySignalCategory.approval:
        _tracker = _tracker.applyEvent(
          AttentionStreamEvent(
            type: 'approval.answered',
            data: <String, Object?>{'approval_id': ph},
          ),
        );
      case _TraySignalCategory.question:
        _tracker = _tracker.applyEvent(
          AttentionStreamEvent(
            type: 'question.answered',
            data: <String, Object?>{'question_id': ph},
          ),
        );
      case _TraySignalCategory.mfa:
      case _TraySignalCategory.signIn:
        _tracker = _tracker.applyEvent(
          AttentionStreamEvent(
            type: 'signin.finished',
            data: <String, Object?>{'request_id': ph},
          ),
        );
      case _TraySignalCategory.activeRun:
        _tracker = _tracker.applyEvent(
          AttentionStreamEvent(
            type: 'run.finished',
            data: <String, Object?>{'run_id': ph},
          ),
        );
      case _TraySignalCategory.failedRun:
        _tracker = _tracker.acknowledgeFailedRun(ph);
      case _TraySignalCategory.discovery:
        // Discovery has no clearing event in AttentionEventTracker; discovery
        // placeholders are reconciled on the next updateFromSignals call.
        break;
    }
    return true;
  }

  void _reconcileBeforeEvent(AttentionStreamEvent event) {
    switch (event.type) {
      case 'approval.requested':
        final id = _readEventString(event.data, 'approval_id') ??
            _readEventString(event.data, 'id') ??
            'approval';
        if (_realIds[_TraySignalCategory.approval]!.add(id)) {
          _popAndClearPlaceholder(_TraySignalCategory.approval);
        }
      case 'approval.answered':
        final id = _readEventString(event.data, 'approval_id') ??
            _readEventString(event.data, 'id') ??
            'approval';
        if (!_realIds[_TraySignalCategory.approval]!.remove(id)) {
          _popAndClearPlaceholder(_TraySignalCategory.approval);
        }
      case 'question.asked':
        final id = _readEventString(event.data, 'question_id') ??
            _readEventString(event.data, 'id') ??
            'question';
        if (_realIds[_TraySignalCategory.question]!.add(id)) {
          _popAndClearPlaceholder(_TraySignalCategory.question);
        }
      case 'question.answered':
        final id = _readEventString(event.data, 'question_id') ??
            _readEventString(event.data, 'id') ??
            'question';
        if (!_realIds[_TraySignalCategory.question]!.remove(id)) {
          _popAndClearPlaceholder(_TraySignalCategory.question);
        }
      case 'signin.requested':
        final id = _readEventString(event.data, 'request_id') ??
            _readEventString(event.data, 'id') ??
            'signin';
        final cat = _readEventString(event.data, 'kind') == 'mfa'
            ? _TraySignalCategory.mfa
            : _TraySignalCategory.signIn;
        if (_realIds[cat]!.add(id)) {
          _popAndClearPlaceholder(cat);
        }
      case 'signin.finished':
        final id = _readEventString(event.data, 'request_id') ??
            _readEventString(event.data, 'id') ??
            'signin';
        final removedMfa = _realIds[_TraySignalCategory.mfa]!.remove(id);
        final removedSignIn = _realIds[_TraySignalCategory.signIn]!.remove(id);
        if (!removedMfa && !removedSignIn) {
          if (_placeholders[_TraySignalCategory.mfa]!.isNotEmpty) {
            _popAndClearPlaceholder(_TraySignalCategory.mfa);
          } else {
            _popAndClearPlaceholder(_TraySignalCategory.signIn);
          }
        }
      case 'run.started':
        final id =
            _readEventString(event.data, 'run_id') ?? event.runId ?? 'run';
        _realIds[_TraySignalCategory.failedRun]!.remove(id);
        if (_realIds[_TraySignalCategory.activeRun]!.add(id)) {
          _popAndClearPlaceholder(_TraySignalCategory.activeRun);
        }
      case 'run.finished':
      case 'run.cancelled':
      case 'run.interrupted':
        final id =
            _readEventString(event.data, 'run_id') ?? event.runId ?? 'run';
        if (!_realIds[_TraySignalCategory.activeRun]!.remove(id)) {
          _popAndClearPlaceholder(_TraySignalCategory.activeRun);
        }
      case 'run.failed':
        final id =
            _readEventString(event.data, 'run_id') ?? event.runId ?? 'run';
        final transitionedFromActive =
            _realIds[_TraySignalCategory.activeRun]!.remove(id) ||
                _popAndClearPlaceholder(_TraySignalCategory.activeRun);
        if (_realIds[_TraySignalCategory.failedRun]!.add(id) &&
            !transitionedFromActive) {
          _popAndClearPlaceholder(_TraySignalCategory.failedRun);
        }
      case 'mcp.reconnect.needed':
        final id = _readEventString(event.data, 'server_id') ??
            _readEventString(event.data, 'id') ??
            'mcp';
        // Discovery has no clearing event in AttentionEventTracker; discovery
        // placeholders are reconciled on the next updateFromSignals call.
        _realIds[_TraySignalCategory.discovery]!.add(id);
      default:
        break;
    }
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
