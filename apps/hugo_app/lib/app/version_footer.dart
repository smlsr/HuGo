import 'dart:async';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../data/repos/health_repository.dart';
import '../features/about/about.dart';
import '../platform/build_info.dart';
import 'auth_state.dart';
import 'logging.dart';

/// Normative 5-minute fleet parity check cadence (`VERSIONING.md` V2.3 / V8.8).
const Duration kFleetVersionCheckInterval = Duration(minutes: 5);

/// Sentinel returned when the fleet prober cannot be reached.
const String kUnreachableFleetVersion = 'unreachable';

/// Callable fetching the live `FleetReport` for version parity checks.
typedef FleetVersionFetcher = Future<FleetReport> Function();

/// Immutable state tracked by [FleetVersionNotifier].
@immutable
class FleetVersionState {
  const FleetVersionState({
    this.fleetVersion,
    this.isUnreachable = false,
    this.hasChecked = false,
    this.lastCheckedAt,
    this.lastReport,
  });

  final String? fleetVersion;
  final bool isUnreachable;
  final bool hasChecked;
  final DateTime? lastCheckedAt;
  final FleetReport? lastReport;

  /// Returns `true` strictly when a reachable fleet reference version differs
  /// from [localBuildInfo.version] (`VERSIONING.md` V8.8).
  bool hasUpdateFor(UiBuildInfo localBuildInfo) {
    if (isUnreachable) return false;
    final remote = fleetVersion?.trim();
    if (remote == null ||
        remote.isEmpty ||
        remote == kUnreachableFleetVersion) {
      return false;
    }
    return remote != localBuildInfo.version;
  }

  @override
  bool operator ==(Object other) =>
      identical(this, other) ||
      other is FleetVersionState &&
          other.fleetVersion == fleetVersion &&
          other.isUnreachable == isUnreachable &&
          other.hasChecked == hasChecked &&
          other.lastCheckedAt == lastCheckedAt &&
          other.lastReport == lastReport;

  @override
  int get hashCode => Object.hash(
        fleetVersion,
        isUnreachable,
        hasChecked,
        lastCheckedAt,
        lastReport,
      );
}

/// Overridable polling cadence (defaults to [kFleetVersionCheckInterval]).
final fleetVersionCheckIntervalProvider = Provider<Duration>(
  (ref) => kFleetVersionCheckInterval,
);

/// Controls whether [FleetVersionNotifier] performs an initial check on startup
/// in addition to the periodic 5-minute poll.
final fleetVersionCheckOnInitProvider = Provider<bool>((ref) => true);

/// Overridable fleet health fetcher (defaults to [HealthRepository.getFleetHealth]).
final fleetVersionFetcherProvider = Provider<FleetVersionFetcher>((ref) {
  final repo = ref.watch(healthRepositoryProvider);
  return () => repo.getFleetHealth(all: true);
});

/// Monotonic counter incremented when the user accepts `ui-version-update` to
/// reload the Flutter app shell.
class ShellReloadCounterController extends Notifier<int> {
  @override
  int build() => 0;

  void triggerReload() {
    state = state + 1;
  }
}

final shellReloadCounterProvider =
    NotifierProvider<ShellReloadCounterController, int>(
  ShellReloadCounterController.new,
);

/// Action invoked when the user activates `ui-version-update`.
final appReloadCallbackProvider = Provider<VoidCallback>((ref) {
  return () {
    ref.read(hugoShellEventEmitterProvider).info(
          msg: 'user triggered app reload from version footer',
          outcome: 'version_update_reload',
        );
    ref.invalidate(fleetVersionStateProvider);
    ref.invalidate(shellPermissionsProvider);
    ref.read(shellReloadCounterProvider.notifier).triggerReload();
  };
});

/// App-wide single timer polling `GET /api/v1/healthz?all=true` every 5 minutes
/// to detect when the deployed fleet version differs from this client build.
class FleetVersionNotifier extends Notifier<FleetVersionState> {
  Timer? _timer;
  bool _disposed = false;
  Future<FleetVersionState>? _inFlight;

  @override
  FleetVersionState build() {
    _disposed = false;
    _inFlight = null;
    final interval = ref.watch(fleetVersionCheckIntervalProvider);
    final checkOnInit = ref.watch(fleetVersionCheckOnInitProvider);

    _timer?.cancel();
    if (interval > Duration.zero) {
      _timer = Timer.periodic(interval, (_) {
        unawaited(checkNow());
      });
    }

    ref.onDispose(() {
      _disposed = true;
      _inFlight = null;
      _timer?.cancel();
      _timer = null;
    });

    if (checkOnInit) {
      unawaited(Future<void>.microtask(checkNow));
    }

    return const FleetVersionState();
  }

  /// Synchronizes the shell parity state from an already-fetched [FleetReport]
  /// (e.g. from `/health`) without issuing a second rate-limited HTTP request.
  void syncReport(FleetReport report) {
    if (_disposed || !ref.mounted) return;
    final localInfo = ref.read(buildInfoProvider);
    final emitter = ref.read(hugoShellEventEmitterProvider);
    final remoteVersion = report.version.trim();
    final unreachable =
        remoteVersion.isEmpty || remoteVersion == kUnreachableFleetVersion;
    final next = FleetVersionState(
      fleetVersion: remoteVersion,
      isUnreachable: unreachable,
      hasChecked: true,
      lastCheckedAt: DateTime.now().toUtc(),
      lastReport: report,
    );
    state = next;
    if (next.hasUpdateFor(localInfo)) {
      emitter.info(
        msg: 'fleet reference version differs from client build',
        outcome: 'version_drift_detected',
      );
    }
  }

  /// Marks the fleet version state unreachable when a live health fetch fails
  /// (offline, HTTP 503 `fleet_unavailable`, or HTTP 429 rate limit).
  void markUnreachable() {
    if (_disposed || !ref.mounted) return;
    state = FleetVersionState(
      fleetVersion: null,
      isUnreachable: true,
      hasChecked: true,
      lastCheckedAt: DateTime.now().toUtc(),
      lastReport: null,
    );
  }

  /// Runs a single-flight fleet version parity check immediately.
  Future<FleetVersionState> checkNow() {
    if (_disposed || !ref.mounted) {
      return Future<FleetVersionState>.value(const FleetVersionState());
    }
    final active = _inFlight;
    if (active != null) return active;

    final future = _runCheck();
    _inFlight = future;
    future.whenComplete(() {
      if (identical(_inFlight, future)) {
        _inFlight = null;
      }
    });
    return future;
  }

  Future<FleetVersionState> _runCheck() async {
    if (_disposed || !ref.mounted) return const FleetVersionState();
    final fetcher = ref.read(fleetVersionFetcherProvider);
    final localInfo = ref.read(buildInfoProvider);
    final emitter = ref.read(hugoShellEventEmitterProvider);

    try {
      final report = await fetcher();
      if (_disposed || !ref.mounted) return const FleetVersionState();

      final remoteVersion = report.version.trim();
      final unreachable =
          remoteVersion.isEmpty || remoteVersion == kUnreachableFleetVersion;
      final next = FleetVersionState(
        fleetVersion: remoteVersion,
        isUnreachable: unreachable,
        hasChecked: true,
        lastCheckedAt: DateTime.now().toUtc(),
        lastReport: report,
      );
      state = next;

      if (next.hasUpdateFor(localInfo)) {
        emitter.info(
          msg: 'fleet reference version differs from client build',
          outcome: 'version_drift_detected',
        );
      }
      return next;
    } catch (_) {
      if (_disposed || !ref.mounted) return const FleetVersionState();
      final next = FleetVersionState(
        fleetVersion: null,
        isUnreachable: true,
        hasChecked: true,
        lastCheckedAt: DateTime.now().toUtc(),
        lastReport: null,
      );
      state = next;
      return next;
    }
  }
}

final fleetVersionStateProvider =
    NotifierProvider<FleetVersionNotifier, FleetVersionState>(
  FleetVersionNotifier.new,
);

/// App shell footer rendered on every screen (`SCREENS.md`, `VERSIONING.md` V8.8).
///
/// - Displays `v<version>` with `Key('ui-version')`; tapping opens `/health`.
/// - Polls the fleet reference version every 5 minutes via
///   [fleetVersionStateProvider] and displays `Key('ui-version-update')`
///   ("New version available — reload") whenever a reachable fleet version
///   differs, while keeping the `ui-version` text itself unchanged.
class VersionFooter extends ConsumerWidget {
  const VersionFooter({
    super.key,
    this.buildInfo,
    this.onOpenHealth,
    this.onReload,
  });

  final UiBuildInfo? buildInfo;
  final VoidCallback? onOpenHealth;
  final VoidCallback? onReload;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final UiBuildInfo info = buildInfo ?? ref.watch(buildInfoProvider);
    final FleetVersionState fleetState = ref.watch(fleetVersionStateProvider);
    final bool drifted = fleetState.hasUpdateFor(info);
    final hugo = context.hugoTheme;
    final tokens = hugo.tokens;

    return DecoratedBox(
      key: const Key('app-version-footer'),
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
        padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 8),
        child: Wrap(
          alignment: WrapAlignment.end,
          crossAxisAlignment: WrapCrossAlignment.center,
          spacing: 12,
          runSpacing: 6,
          children: <Widget>[
            if (drifted)
              Semantics(
                button: true,
                label: 'New version available — reload',
                child: Material(
                  color: tokens.statusWarnSurface,
                  shape: RoundedRectangleBorder(
                    borderRadius: BorderRadius.circular(tokens.radiusSm),
                    side: BorderSide(
                      color: tokens.statusWarn,
                      width: hugo.isHighContrast ? 1.5 : 1.0,
                    ),
                  ),
                  child: InkWell(
                    key: const Key('ui-version-update'),
                    onTap: onReload ?? ref.read(appReloadCallbackProvider),
                    borderRadius: BorderRadius.circular(tokens.radiusSm),
                    child: Padding(
                      padding: const EdgeInsets.symmetric(
                        horizontal: 10,
                        vertical: 4,
                      ),
                      child: Row(
                        mainAxisSize: MainAxisSize.min,
                        children: <Widget>[
                          Icon(
                            Icons.refresh,
                            size: 13,
                            color: tokens.statusWarn,
                          ),
                          const SizedBox(width: 6),
                          Flexible(
                            child: Text(
                              'New version available — reload',
                              overflow: TextOverflow.ellipsis,
                              style: TextStyle(
                                fontSize: tokens.typeCaptionSize,
                                fontWeight: hugoFontWeight(
                                  tokens.typeTitleWeight,
                                ),
                                color: tokens.statusWarn,
                              ),
                            ),
                          ),
                        ],
                      ),
                    ),
                  ),
                ),
              ),
            Semantics(
              button: true,
              label: 'About HuGo',
              child: InkWell(
                key: const Key('about-dialog-open'),
                onTap: () => showAboutHugoDialog(
                  context,
                  buildInfo: buildInfo,
                  onOpenHealth: onOpenHealth,
                ),
                borderRadius: BorderRadius.circular(tokens.radiusXs),
                child: Padding(
                  padding: const EdgeInsets.symmetric(
                    horizontal: 6,
                    vertical: 3,
                  ),
                  child: Text(
                    'About',
                    style: TextStyle(
                      fontSize: tokens.typeCaptionSize,
                      color: tokens.inkSecondary,
                    ),
                  ),
                ),
              ),
            ),
            Semantics(
              button: true,
              label: 'Version v${info.version}. Open system health.',
              child: InkWell(
                onTap: onOpenHealth ??
                    () => GoRouter.maybeOf(context)?.go('/health'),
                borderRadius: BorderRadius.circular(tokens.radiusXs),
                child: Padding(
                  padding: const EdgeInsets.symmetric(
                    horizontal: 6,
                    vertical: 3,
                  ),
                  child: Text(
                    'v${info.version}',
                    key: const Key('ui-version'),
                    style: TextStyle(
                      fontFamily: tokens.typeFontMono.split(',').first.trim(),
                      fontSize: tokens.typeCaptionSize,
                      color: tokens.inkSecondary,
                    ),
                  ),
                ),
              ),
            ),
          ],
        ),
      ),
    );
  }
}
