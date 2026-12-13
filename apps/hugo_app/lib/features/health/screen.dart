import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import '../../app/version_footer.dart';
import '../../platform/build_info.dart';
import 'controller.dart';

const double _kHealthWideBreakpoint = 840.0;

bool _isRowUp(String status) {
  switch (status.trim().toLowerCase()) {
    case 'ok':
    case 'up':
    case 'ready':
      return true;
    default:
      return false;
  }
}

HugoStatusKind _serviceStatusKind(String status) {
  switch (status.trim().toLowerCase()) {
    case 'ok':
    case 'up':
    case 'ready':
      return HugoStatusKind.ok;
    case 'down':
    case 'error':
      return HugoStatusKind.error;
    default:
      return HugoStatusKind.warn;
  }
}

String _serviceStatusLabel(String status) {
  final lower = status.trim().toLowerCase();
  if (lower == 'ok' || lower == 'up' || lower == 'ready') return 'UP';
  if (lower == 'down') return 'DOWN';
  if (lower.isEmpty) return 'UNKNOWN';
  return lower.toUpperCase();
}

/// S21 — System Health & Build Versions (`/health`, `FL-HEALTH`).
///
/// Public fleet health and version parity screen (`VERSIONING.md` V5 & V12):
/// - Header with live check note and `Key('system-health-refresh')` button
/// - Three summary cards (`health-card-ui`, `health-card-fleet`, `health-card-corpus`)
/// - Drift alert (`system-health-drift-note`) and unreachable alert (`system-health-unreachable`)
/// - Probed fleet table (`health-row-<service>`) + heartbeat agents (`health-row-runnerd-<name>`)
///   strictly honoring `D-V6` (heartbeat agents excluded from probed service rollups)
/// - All five states (`loading`, `empty`, `error`, `ready`, `offline`)
class HealthScreen extends ConsumerWidget {
  const HealthScreen({
    super.key,
    this.forcedStatus,
  });

  /// Optional forced lifecycle status used by widget tests.
  final HugoScreenStatus? forcedStatus;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final healthState = ref.watch(healthControllerProvider);
    final buildInfo = ref.watch(buildInfoProvider);
    final effectiveStatus = forcedStatus ?? healthState.status;

    return KeyedSubtree(
      key: const Key('system-health-page'),
      child: LayoutBuilder(
        builder: (BuildContext context, BoxConstraints constraints) {
          final isWide = constraints.maxWidth >= _kHealthWideBreakpoint;
          return Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: <Widget>[
              _HealthHeader(
                checkedAt: healthState.report?.checkedAt,
                isRefreshing: healthState.isRefreshing,
                onRefresh: () {
                  ref.read(healthControllerProvider.notifier).refresh();
                },
              ),
              Expanded(
                child: effectiveStatus == HugoScreenStatus.loading
                    ? _HealthLoadingView()
                    : HugoScreenStateView(
                        status: effectiveStatus,
                        title: 'System Health & Build Versions',
                        emptyMessage:
                            'No fleet services reported yet. Refresh to probe configured targets.',
                        errorMessage: healthState.errorMessage ??
                            'Unable to fetch fleet health report.',
                        offlineMessage: healthState.errorMessage ??
                            'Backend unreachable — showing synthesized down rows',
                        animateSkeleton: false,
                        onRetry: () {
                          ref.read(healthControllerProvider.notifier).refresh();
                        },
                        readyChild: _HealthReadyBody(
                          isWide: isWide,
                          buildInfo: buildInfo,
                          state: healthState,
                        ),
                      ),
              ),
              DecoratedBox(
                key: const Key('system-health-build-footer'),
                decoration: BoxDecoration(
                  color: context.hugoTokens.surfaceCard,
                  border: Border(
                    top: BorderSide(color: context.hugoTokens.fillBorder),
                  ),
                ),
                child: Padding(
                  padding: const EdgeInsets.symmetric(
                    horizontal: 20,
                    vertical: 8,
                  ),
                  child: Text(
                    'HuGo v${buildInfo.version} · build #${buildInfo.build} · ${buildInfo.shortHash}',
                    style: TextStyle(
                      fontFamily: context.hugoTokens.typeFontMono
                          .split(',')
                          .first
                          .trim(),
                      fontSize: context.hugoTokens.typeCaptionSize,
                      color: context.hugoTokens.inkMuted,
                    ),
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

class _HealthHeader extends StatelessWidget {
  const _HealthHeader({
    required this.checkedAt,
    required this.isRefreshing,
    required this.onRefresh,
  });

  final String? checkedAt;
  final bool isRefreshing;
  final VoidCallback onRefresh;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;

    return DecoratedBox(
      key: const Key('system-health-header'),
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
              'System Health & Build Versions',
              style: Theme.of(context).textTheme.headlineSmall,
            ),
            const SizedBox(height: 4),
            Text(
              'Live linker build info (Major.Minor.Rel.Build.Hash), runtime status and version alignment across services.',
              style: TextStyle(
                fontSize: tokens.typeBodySize,
                color: tokens.inkSecondary,
              ),
            ),
            const SizedBox(height: 8),
            Text(
              'Checked ${checkedAt ?? '—'} · auto refresh 30 s · server cache 5 s',
              style: TextStyle(
                fontSize: tokens.typeCaptionSize,
                color: tokens.inkMuted,
              ),
            ),
            const SizedBox(height: 10),
            HugoButton(
              key: const Key('system-health-refresh'),
              label: isRefreshing ? 'Refreshing…' : 'Refresh health',
              leadingIcon: Icons.refresh,
              variant: HugoButtonVariant.secondary,
              loading: isRefreshing,
              onPressed: onRefresh,
            ),
          ],
        ),
      ),
    );
  }
}

class _HealthLoadingView extends StatelessWidget {
  @override
  Widget build(BuildContext context) {
    return SingleChildScrollView(
      key: const Key('system-health-loading'),
      padding: const EdgeInsets.all(20),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        mainAxisSize: MainAxisSize.min,
        children: <Widget>[
          HugoStatusPill(kind: HugoStatusKind.info, label: 'Loading'),
          const SizedBox(height: 16),
          const HugoSkeleton(width: double.infinity, height: 84, animate: false),
          const SizedBox(height: 12),
          const HugoSkeleton(width: double.infinity, height: 84, animate: false),
          const SizedBox(height: 12),
          const HugoSkeleton(width: double.infinity, height: 84, animate: false),
        ],
      ),
    );
  }
}

class _HealthReadyBody extends StatelessWidget {
  const _HealthReadyBody({
    required this.isWide,
    required this.buildInfo,
    required this.state,
  });

  final bool isWide;
  final UiBuildInfo buildInfo;
  final HealthScreenState state;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final report = state.report ??
        buildUnreachableFleetReport(message: 'FLEET_UNREACHABLE');
    final drifted = state.driftedServices;

    final fleetKind = state.isUnreachable
        ? HugoStatusKind.error
        : (report.allUp && report.allVersionMatch
            ? HugoStatusKind.ok
            : HugoStatusKind.warn);
    final fleetBadge = state.isUnreachable
        ? 'UNREACHABLE'
        : (report.allUp && report.allVersionMatch ? 'UP' : 'DEGRADED');

    final corpusRows = <FleetServiceRow>[];
    FleetServiceRow? computerImageRow;
    FleetServiceRow? pluginsBundleRow;
    for (final row in report.services) {
      final svc = row.service.trim().toLowerCase();
      final mod = row.module.trim().toLowerCase();
      final isCorpus = row.kind.trim().toLowerCase() == 'corpus';
      if (isCorpus) {
        corpusRows.add(row);
      }
      if (computerImageRow == null &&
          (svc == 'computer-image' || (isCorpus && mod == 'computer'))) {
        computerImageRow = row;
      }
      if (pluginsBundleRow == null &&
          (svc == 'plugins-bundle' || (isCorpus && mod == 'plugins'))) {
        pluginsBundleRow = row;
      }
    }

    final hasSchemaVersion = (report.schemaVersion ?? '').trim().isNotEmpty;
    final hasCorpusRows = corpusRows.isNotEmpty;
    final allCorpusRowsUp = corpusRows.every(
      (row) => _isRowUp(row.status) && row.versionMatch,
    );
    final HugoStatusKind corpusKind;
    final String corpusBadge;
    if (state.isUnreachable) {
      corpusKind = HugoStatusKind.error;
      corpusBadge = 'UNREACHABLE';
    } else if (!hasCorpusRows) {
      corpusKind = hasSchemaVersion ? HugoStatusKind.idle : HugoStatusKind.warn;
      corpusBadge = hasSchemaVersion ? 'NOT REPORTED' : 'DEGRADED';
    } else if (hasSchemaVersion && allCorpusRowsUp) {
      corpusKind = HugoStatusKind.ok;
      corpusBadge = 'UP';
    } else {
      corpusKind = HugoStatusKind.warn;
      corpusBadge = 'DEGRADED';
    }

    final corpusVersion = computerImageRow?.version ??
        pluginsBundleRow?.version ??
        (hasCorpusRows ? corpusRows.first.version : null) ??
        report.skillsBundleVersion ??
        'not reported';
    final corpusBuildDate = computerImageRow?.buildDate ??
        pluginsBundleRow?.buildDate ??
        (hasCorpusRows ? corpusRows.first.buildDate : null) ??
        report.buildDate ??
        'not reported';

    String formatCorpusArtifact(
      String label,
      FleetServiceRow? row,
      String? fallback,
    ) {
      if (row == null) {
        final trimmedFallback = (fallback ?? '').trim();
        return trimmedFallback.isNotEmpty
            ? '$label $trimmedFallback'
            : '$label: not reported';
      }
      final ref = (row.shortHash ?? '').trim().isNotEmpty
          ? row.shortHash!.trim()
          : row.version;
      final stateTag = _isRowUp(row.status)
          ? (row.versionMatch ? 'MATCH' : 'DRIFT')
          : 'DOWN';
      return '$label $ref ($stateTag)';
    }

    final cards = <Widget>[
      _SummaryCard(
        key: const Key('health-card-ui'),
        title: 'Client UI Bundle',
        badgeKind: HugoStatusKind.ok,
        badgeLabel: 'UP',
        value: buildInfo.version,
        subtitle:
            'Build #${buildInfo.build} · Commit ${buildInfo.shortHash} · Built ${buildInfo.buildDate}',
      ),
      _SummaryCard(
        key: const Key('health-card-fleet'),
        title: 'Backend Fleet Reference',
        badgeKind: fleetKind,
        badgeLabel: fleetBadge,
        value: report.version,
        subtitleKey: const Key('health-card-fleet-summary'),
        subtitle:
            '${report.upServices}/${report.totalServices} services up · ${report.matchedServices}/${report.totalServices} version-aligned · Mode ${report.mode}',
      ),
      _SummaryCard(
        key: const Key('health-card-corpus'),
        title: 'Computer Image, Plugins & Schema',
        badgeKind: corpusKind,
        badgeLabel: corpusBadge,
        value: corpusVersion,
        subtitle:
            '${formatCorpusArtifact('Computer image', computerImageRow, null)} · '
            '${formatCorpusArtifact('Plugins bundle', pluginsBundleRow, report.skillsBundleVersion)} · '
            'Schema ${hasSchemaVersion ? 'v${report.schemaVersion!.trim()}' : 'not reported'} · Built $corpusBuildDate',
      ),
    ];

    return SingleChildScrollView(
      padding: const EdgeInsets.all(20),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: <Widget>[
          if (state.isUnreachable) ...<Widget>[
            DecoratedBox(
              key: const Key('system-health-unreachable'),
              decoration: BoxDecoration(
                color: tokens.statusErrorSurface,
                borderRadius: BorderRadius.circular(tokens.radiusLg),
                border: Border.all(color: tokens.statusError),
              ),
              child: Padding(
                padding: const EdgeInsets.all(14),
                child: Row(
                  children: <Widget>[
                    HugoStatusPill(
                      kind: HugoStatusKind.error,
                      label: 'Backend unreachable',
                    ),
                    const SizedBox(width: 12),
                    Expanded(
                      child: Text(
                        'The fleet report could not be fetched; every service is shown as down until the API answers again.',
                        style: TextStyle(
                          fontSize: tokens.typeBodySize,
                          color: tokens.inkPrimary,
                        ),
                      ),
                    ),
                  ],
                ),
              ),
            ),
            const SizedBox(height: 16),
          ],
          KeyedSubtree(
            key: const Key('system-health-cards'),
            child: isWide
                ? Row(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: <Widget>[
                      Expanded(child: cards[0]),
                      const SizedBox(width: 12),
                      Expanded(child: cards[1]),
                      const SizedBox(width: 12),
                      Expanded(child: cards[2]),
                    ],
                  )
                : Column(
                    crossAxisAlignment: CrossAxisAlignment.stretch,
                    children: <Widget>[
                      cards[0],
                      const SizedBox(height: 12),
                      cards[1],
                      const SizedBox(height: 12),
                      cards[2],
                    ],
                  ),
          ),
          if (drifted.isNotEmpty) ...<Widget>[
            const SizedBox(height: 16),
            DecoratedBox(
              key: const Key('system-health-drift-note'),
              decoration: BoxDecoration(
                color: tokens.statusWarnSurface,
                borderRadius: BorderRadius.circular(tokens.radiusLg),
                border: Border.all(color: tokens.statusWarn),
              ),
              child: Padding(
                padding: const EdgeInsets.all(14),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: <Widget>[
                    Row(
                      children: <Widget>[
                        HugoStatusPill(
                          kind: HugoStatusKind.warn,
                          label: 'DRIFT',
                        ),
                        const SizedBox(width: 8),
                        Expanded(
                          child: Text(
                            'Version drift detected',
                            style: TextStyle(
                              fontSize: tokens.typeBodySize,
                              fontWeight: hugoFontWeight(tokens.typeTitleWeight),
                              color: tokens.inkPrimary,
                            ),
                          ),
                        ),
                      ],
                    ),
                    const SizedBox(height: 8),
                    for (final row in drifted)
                      Padding(
                        padding: const EdgeInsets.only(bottom: 4),
                        child: Text(
                          '${row.service} runs build #${row.build ?? '—'} (${row.shortHash ?? '—'}); '
                          'fleet reference is #${report.build ?? '—'} (${report.shortHash ?? '—'}). '
                          'Alert hugo_fleet_version_match fires after 15 min outside an upgrade window.',
                          style: TextStyle(
                            fontSize: tokens.typeCaptionSize,
                            color: tokens.inkPrimary,
                          ),
                        ),
                      ),
                  ],
                ),
              ),
            ),
          ],
          const SizedBox(height: 20),
          Text(
            'Service health and versions',
            style: Theme.of(context).textTheme.titleMedium,
          ),
          const SizedBox(height: 10),
          Column(
            key: const Key('system-health-table'),
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: <Widget>[
              for (final row in report.services)
                Padding(
                  padding: const EdgeInsets.only(bottom: 8),
                  child: _FleetServiceTile(
                    key: Key('health-row-${row.service}'),
                    row: row,
                    isWide: isWide,
                  ),
                ),
            ],
          ),
          if (report.runnerd.isNotEmpty) ...<Widget>[
            const SizedBox(height: 18),
            Text(
              'Connected agents (hugod / runnerd) · from last heartbeat (ok if < 60 s)',
              style: Theme.of(context).textTheme.titleSmall,
            ),
            const SizedBox(height: 8),
            Column(
              key: const Key('system-health-runnerd'),
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: <Widget>[
                for (final row in report.runnerd)
                  Padding(
                    padding: const EdgeInsets.only(bottom: 8),
                    child: _FleetServiceTile(
                      key: Key('health-row-runnerd-${row.service}'),
                      row: row,
                      isWide: isWide,
                    ),
                  ),
              ],
            ),
          ],
          PermissionGate(
            obj: 'platform',
            act: 'read',
            child: Padding(
              key: const Key('health-operator-diagnostics'),
              padding: const EdgeInsets.only(top: 16),
              child: DecoratedBox(
                decoration: BoxDecoration(
                  color: tokens.surfaceCard,
                  borderRadius: BorderRadius.circular(tokens.radiusLg),
                  border: Border.all(color: tokens.fillBorder),
                ),
                child: Padding(
                  padding: const EdgeInsets.all(12),
                  child: Row(
                    children: <Widget>[
                      HugoStatusPill(
                        kind: HugoStatusKind.info,
                        label: 'Operator detail',
                      ),
                      const SizedBox(width: 10),
                      Expanded(
                        child: Text(
                          'Full target diagnostics and hostnames enabled for platform:read callers.',
                          style: TextStyle(
                            fontSize: tokens.typeCaptionSize,
                            color: tokens.inkSecondary,
                          ),
                        ),
                      ),
                    ],
                  ),
                ),
              ),
            ),
          ),
          const SizedBox(height: 16),
          Text(
            'Hostnames and error messages are hidden for anonymous viewers when health.public_detail=false. '
            'Response headers: X-Hugo-Version: ${report.version} · X-Hugo-Commit: ${report.shortHash ?? buildInfo.shortHash}',
            style: TextStyle(
              fontSize: tokens.typeCaptionSize,
              color: tokens.inkMuted,
            ),
          ),
        ],
      ),
    );
  }
}

class _SummaryCard extends StatelessWidget {
  const _SummaryCard({
    super.key,
    required this.title,
    required this.badgeKind,
    required this.badgeLabel,
    required this.value,
    required this.subtitle,
    this.subtitleKey,
  });

  final String title;
  final HugoStatusKind badgeKind;
  final String badgeLabel;
  final String value;
  final String subtitle;
  final Key? subtitleKey;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final monoFamily = tokens.typeFontMono.split(',').first.trim();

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
                    style: TextStyle(
                      fontSize: tokens.typeCaptionSize,
                      fontWeight: hugoFontWeight(tokens.typeTitleWeight),
                      color: tokens.inkSecondary,
                    ),
                  ),
                ),
                HugoStatusPill(kind: badgeKind, label: badgeLabel),
              ],
            ),
            const SizedBox(height: 10),
            Text(
              value,
              style: TextStyle(
                fontFamily: monoFamily,
                fontSize: tokens.typeTitleSize,
                fontWeight: hugoFontWeight(tokens.typeHeadingWeight),
                color: tokens.inkPrimary,
              ),
            ),
            const SizedBox(height: 6),
            Text(
              subtitle,
              key: subtitleKey,
              style: TextStyle(
                fontSize: tokens.typeCaptionSize,
                color: tokens.inkSecondary,
              ),
            ),
          ],
        ),
      ),
    );
  }
}

class _FleetServiceTile extends StatelessWidget {
  const _FleetServiceTile({
    super.key,
    required this.row,
    required this.isWide,
  });

  final FleetServiceRow row;
  final bool isWide;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final monoFamily = tokens.typeFontMono.split(',').first.trim();
    final isUp = _isRowUp(row.status);
    final isDrifted =
        isUp && !row.versionMatch && row.version != kUnreachableFleetVersion;
    final uptimeLabel = formatUptime(row.uptimeSec);
    final latencyLabel = row.latencyMs != null ? ' (${row.latencyMs}ms)' : '';
    final runtimeLabel = '${row.go ?? '—'} · $uptimeLabel$latencyLabel';

    return DecoratedBox(
      decoration: BoxDecoration(
        color: !isUp
            ? tokens.statusErrorSurface
            : (isDrifted ? tokens.statusWarnSurface : tokens.surfaceCard),
        borderRadius: BorderRadius.circular(tokens.radiusLg),
        border: Border.all(
          color: !isUp
              ? tokens.statusError
              : (isDrifted ? tokens.statusWarn : tokens.fillBorder),
        ),
      ),
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 12),
        child: Wrap(
          spacing: 12,
          runSpacing: 8,
          crossAxisAlignment: WrapCrossAlignment.center,
          alignment: WrapAlignment.spaceBetween,
          children: <Widget>[
            SizedBox(
              width: isWide ? 240 : double.infinity,
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: <Widget>[
                  Text(
                    row.service,
                    style: TextStyle(
                      fontSize: tokens.typeBodySize,
                      fontWeight: hugoFontWeight(tokens.typeTitleWeight),
                      color: tokens.inkPrimary,
                    ),
                  ),
                  const SizedBox(height: 2),
                  Text(
                    '${row.program} · ${row.module} (${row.kind})',
                    style: TextStyle(
                      fontSize: tokens.typeCaptionSize,
                      color: tokens.inkSecondary,
                    ),
                  ),
                ],
              ),
            ),
            Wrap(
              spacing: 10,
              runSpacing: 6,
              crossAxisAlignment: WrapCrossAlignment.center,
              children: <Widget>[
                HugoStatusPill(
                  kind: _serviceStatusKind(row.status),
                  label: _serviceStatusLabel(row.status),
                ),
                Text(
                  row.version,
                  style: TextStyle(
                    fontFamily: monoFamily,
                    fontSize: tokens.typeCaptionSize,
                    color: tokens.inkPrimary,
                  ),
                ),
                Text(
                  '#${row.build ?? '—'} · ${row.shortHash ?? '—'}',
                  style: TextStyle(
                    fontFamily: monoFamily,
                    fontSize: tokens.typeCaptionSize,
                    color: tokens.inkSecondary,
                  ),
                ),
                Text(
                  runtimeLabel,
                  style: TextStyle(
                    fontSize: tokens.typeCaptionSize,
                    color: tokens.inkMuted,
                  ),
                ),
                HugoStatusPill(
                  kind: !isUp
                      ? HugoStatusKind.error
                      : (row.versionMatch
                          ? HugoStatusKind.ok
                          : HugoStatusKind.warn),
                  label: !isUp
                      ? 'DOWN'
                      : (row.versionMatch ? 'MATCH' : 'DRIFT'),
                ),
              ],
            ),
          ],
        ),
      ),
    );
  }
}
