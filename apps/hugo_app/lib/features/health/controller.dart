import 'dart:async';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:meta/meta.dart';

import '../../app/screen_state.dart';
import '../../app/version_footer.dart';
import '../../data/data.dart';

/// Normative 30-second auto-refresh interval for `/health` (`VERSIONING.md` V5).
const Duration kHealthAutoRefreshInterval = Duration(seconds: 30);

/// Overridable auto-refresh interval for `/health` (set to `Duration.zero` in
/// tests that manage refreshes explicitly).
final healthAutoRefreshIntervalProvider = Provider<Duration>(
  (ref) => kHealthAutoRefreshInterval,
);

/// Fleet target metadata used to synthesize an unreachable fallback report so
/// `/health` never goes blank during an API outage (`VERSIONING.md` V10 #4).
@immutable
class FleetTargetMeta {
  const FleetTargetMeta({
    required this.service,
    required this.program,
    required this.module,
    required this.kind,
  });

  final String service;
  final String program;
  final String module;
  final String kind;
}

const List<FleetTargetMeta> kRequiredFleetTargets = <FleetTargetMeta>[
  FleetTargetMeta(
    service: 'hugo-cloud-api',
    program: 'Platform',
    module: 'API',
    kind: 'gateway',
  ),
  FleetTargetMeta(
    service: 'hugo-cloud-hub',
    program: 'Platform',
    module: 'TUNNEL',
    kind: 'worker',
  ),
  FleetTargetMeta(
    service: 'hugo-cloud-scheduler',
    program: 'Platform',
    module: 'SCHEDULER',
    kind: 'worker',
  ),
  FleetTargetMeta(
    service: 'hugo-cloud-worker',
    program: 'Platform',
    module: 'WORKER',
    kind: 'worker',
  ),
  FleetTargetMeta(
    service: 'hugo-web',
    program: 'Clients',
    module: 'WEB',
    kind: 'gateway',
  ),
  FleetTargetMeta(
    service: 'hugo-bifrost',
    program: 'AI',
    module: 'GATEWAY',
    kind: 'engine',
  ),
  FleetTargetMeta(
    service: 'computer-image',
    program: 'Content',
    module: 'COMPUTER',
    kind: 'corpus',
  ),
];

/// Formats uptime seconds into `2d 4h 12m 5s` (`VERSIONING.md` V8.7).
String formatUptime(String? rawSeconds) {
  if (rawSeconds == null || rawSeconds.trim().isEmpty) return '—';
  final parsed = num.tryParse(rawSeconds.trim());
  if (parsed == null || !parsed.isFinite || parsed < 0) return '—';
  var rest = parsed.floor();
  final parts = <String>[];
  const units = <(String, int)>[
    ('d', 86400),
    ('h', 3600),
    ('m', 60),
  ];
  for (final (unit, size) in units) {
    final n = rest ~/ size;
    rest -= n * size;
    if (n > 0 || parts.isNotEmpty) {
      parts.add('$n$unit');
    }
  }
  parts.add('${rest}s');
  return parts.join(' ');
}

/// Synthesizes a deterministic `down`/`unreachable` [FleetReport] listing all
/// known required fleet targets (`VERSIONING.md` V5, V8.7, V10 #4).
FleetReport buildUnreachableFleetReport({
  required String message,
  DateTime? now,
}) {
  final checkedAt = (now ?? DateTime.now().toUtc())
      .toUtc()
      .toIso8601String()
      .replaceFirst(RegExp(r'\.\d+Z$'), 'Z');
  return FleetReport(
    status: 'down',
    service: 'hugo-cloud-api',
    mode: 'live',
    checkedAt: checkedAt,
    version: kUnreachableFleetVersion,
    allUp: false,
    allVersionMatch: false,
    totalServices: kRequiredFleetTargets.length,
    upServices: 0,
    matchedServices: 0,
    services: kRequiredFleetTargets
        .map(
          (target) => FleetServiceRow(
            service: target.service,
            program: target.program,
            module: target.module,
            kind: target.kind,
            status: 'down',
            version: kUnreachableFleetVersion,
            versionMatch: false,
            message: message,
          ),
        )
        .toList(growable: false),
    runnerd: const <FleetServiceRow>[],
  );
}

/// Immutable state for S21 System Health & Build Versions (`/health`).
@immutable
class HealthScreenState {
  const HealthScreenState({
    this.status = HugoScreenStatus.loading,
    this.report,
    this.isRefreshing = false,
    this.isUnreachable = false,
    this.errorMessage,
    this.refreshCount = 0,
  });

  final HugoScreenStatus status;
  final FleetReport? report;
  final bool isRefreshing;
  final bool isUnreachable;
  final String? errorMessage;
  final int refreshCount;

  /// Up services whose version does not match the fleet reference.
  List<FleetServiceRow> get driftedServices {
    final current = report;
    if (current == null || isUnreachable) return const <FleetServiceRow>[];
    return current.services
        .where(
          (row) =>
              !row.versionMatch &&
              _isRowUp(row.status) &&
              row.version != kUnreachableFleetVersion,
        )
        .toList(growable: false);
  }

  static bool _isRowUp(String status) {
    final lower = status.trim().toLowerCase();
    return lower == 'ok' || lower == 'up' || lower == 'ready';
  }

  HealthScreenState copyWith({
    HugoScreenStatus? status,
    FleetReport? report,
    bool? isRefreshing,
    bool? isUnreachable,
    String? errorMessage,
    bool clearErrorMessage = false,
    int? refreshCount,
  }) {
    return HealthScreenState(
      status: status ?? this.status,
      report: report ?? this.report,
      isRefreshing: isRefreshing ?? this.isRefreshing,
      isUnreachable: isUnreachable ?? this.isUnreachable,
      errorMessage:
          clearErrorMessage ? null : (errorMessage ?? this.errorMessage),
      refreshCount: refreshCount ?? this.refreshCount,
    );
  }
}

/// Riverpod controller binding `getFleetHealth(all: true)` for S21 (`/health`)
/// with 30-second auto-refresh and fleet-footer parity sync (`FL-HEALTH`).
class HealthController extends Notifier<HealthScreenState> {
  Timer? _autoRefreshTimer;
  int _generation = 0;

  @override
  HealthScreenState build() {
    final interval = ref.watch(healthAutoRefreshIntervalProvider);
    _autoRefreshTimer?.cancel();
    if (interval > Duration.zero) {
      _autoRefreshTimer = Timer.periodic(interval, (_) {
        unawaited(refresh(background: true));
      });
    }

    ref.onDispose(() {
      _autoRefreshTimer?.cancel();
      _autoRefreshTimer = null;
    });

    unawaited(Future<void>.microtask(() => refresh()));
    return const HealthScreenState(status: HugoScreenStatus.loading);
  }

  Future<void> refresh({bool background = false}) async {
    final gen = ++_generation;
    if (!background) {
      state = state.copyWith(
        isRefreshing: true,
        clearErrorMessage: true,
      );
    }

    try {
      final fetcher = ref.read(fleetVersionFetcherProvider);
      final report = await fetcher();
      if (!ref.mounted || gen != _generation) return;

      final unreachable = report.version.trim().isEmpty ||
          report.version.trim() == kUnreachableFleetVersion;

      if (!unreachable) {
        ref
            .read(connectivityStatusProvider.notifier)
            .setStatus(ConnectivityStatus.online);
      }

      final nextStatus = unreachable
          ? HugoScreenStatus.offline
          : (report.services.isEmpty && report.runnerd.isEmpty
              ? HugoScreenStatus.empty
              : HugoScreenStatus.ready);

      ref.read(hugoDataEventEmitterProvider).info(
            msg: 'fleet health report fetched',
            outcome: unreachable ? 'fl_health_unreachable' : 'fl_health_ok',
            accountId: ref.read(activeAccountIdProvider),
          );

      state = state.copyWith(
        status: nextStatus,
        report: report,
        isRefreshing: false,
        isUnreachable: unreachable,
        clearErrorMessage: true,
        refreshCount: state.refreshCount + 1,
      );
    } catch (err) {
      if (!ref.mounted || gen != _generation) return;

      final offline = isNetworkOfflineError(err);
      if (offline) {
        final synthesized = buildUnreachableFleetReport(
          message: 'FLEET_UNREACHABLE',
        );
        ref
            .read(connectivityStatusProvider.notifier)
            .setStatus(ConnectivityStatus.offline);
        ref.read(hugoDataEventEmitterProvider).warn(
              msg: 'fleet health unreachable',
              outcome: 'fl_health_unreachable',
              accountId: ref.read(activeAccountIdProvider),
            );
        state = state.copyWith(
          status: HugoScreenStatus.offline,
          report: synthesized,
          isRefreshing: false,
          isUnreachable: true,
          errorMessage:
              'Backend unreachable — every service is shown as down until the API answers again.',
          refreshCount: state.refreshCount + 1,
        );
        return;
      }

      final statusCode = err is HugoApiException ? err.statusCode : null;
      final message = statusCode == 403
          ? 'Access denied (403) while fetching fleet health.'
          : (err is HugoApiException
              ? err.message
              : 'Unable to fetch fleet health report.');

      ref.read(hugoDataEventEmitterProvider).warn(
            msg: 'fleet health request failed',
            outcome: 'fl_health_error',
            accountId: ref.read(activeAccountIdProvider),
          );

      state = state.copyWith(
        status: HugoScreenStatus.error,
        isRefreshing: false,
        isUnreachable: false,
        errorMessage: message,
        refreshCount: state.refreshCount + 1,
      );
    }
  }
}

final healthControllerProvider =
    NotifierProvider<HealthController, HealthScreenState>(HealthController.new);
