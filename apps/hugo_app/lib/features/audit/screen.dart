import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import 'controller.dart';

const double _kAuditWideBreakpoint = 840.0;

const List<String> _kAuditOutcomes = <String>[
  '',
  'allow',
  'deny',
  'ask',
  'ok',
  'error',
];

HugoStatusKind _outcomeStatusKind(String? outcome) {
  switch ((outcome ?? '').trim().toLowerCase()) {
    case 'allow':
    case 'ok':
      return HugoStatusKind.ok;
    case 'ask':
      return HugoStatusKind.warn;
    case 'deny':
    case 'error':
      return HugoStatusKind.error;
    default:
      return HugoStatusKind.info;
  }
}

String _outcomeStatusLabel(String? outcome) {
  final normalized = (outcome ?? '').trim();
  if (normalized.isEmpty) return 'Recorded';
  return normalized[0].toUpperCase() + normalized.substring(1).toLowerCase();
}

String _formatAuditTimestamp(DateTime? timestamp) {
  if (timestamp == null) return '—';
  final utc = timestamp.toUtc();
  final y = utc.year.toString().padLeft(4, '0');
  final m = utc.month.toString().padLeft(2, '0');
  final d = utc.day.toString().padLeft(2, '0');
  final hh = utc.hour.toString().padLeft(2, '0');
  final mm = utc.minute.toString().padLeft(2, '0');
  final ss = utc.second.toString().padLeft(2, '0');
  return '$y-$m-$d $hh:$mm:$ss UTC';
}

/// S20 — Activity and audit (`/audit`, `FL-AUDIT`).
///
/// Renders hash-chained tenant audit events with filtering (`audit-filter`),
/// RFC 4180 CSV export (`audit-export`), all five screen states
/// (`loading`, `empty`, `error`, `ready`, `offline`), and strict Casbin
/// `audit:read` capability gating from `getMyPermissions`.
class AuditScreen extends ConsumerStatefulWidget {
  const AuditScreen({
    super.key,
    this.forcedStatus,
  });

  /// Optional forced lifecycle status used by widget tests.
  final HugoScreenStatus? forcedStatus;

  @override
  ConsumerState<AuditScreen> createState() => _AuditScreenState();
}

class _AuditScreenState extends ConsumerState<AuditScreen> {
  late final TextEditingController _actorController;
  late final TextEditingController _actionController;
  late final TextEditingController _targetController;
  String _selectedOutcome = '';

  @override
  void initState() {
    super.initState();
    final activeFilter = ref.read(auditControllerProvider).filter;
    _actorController = TextEditingController(text: activeFilter.actor);
    _actionController = TextEditingController(text: activeFilter.action);
    _targetController = TextEditingController(text: activeFilter.target);
    _selectedOutcome = activeFilter.outcome;
  }

  @override
  void dispose() {
    _actorController.dispose();
    _actionController.dispose();
    _targetController.dispose();
    super.dispose();
  }

  AuditFilter _draftFilter() => AuditFilter(
        actor: _actorController.text.trim(),
        action: _actionController.text.trim(),
        target: _targetController.text.trim(),
        outcome: _selectedOutcome,
      );

  Future<void> _applyFilter() async {
    await ref.read(auditControllerProvider.notifier).applyFilter(_draftFilter());
  }

  Future<void> _clearFilters() async {
    _actorController.clear();
    _actionController.clear();
    _targetController.clear();
    setState(() {
      _selectedOutcome = '';
    });
    await ref.read(auditControllerProvider.notifier).clearFilters();
  }

  @override
  Widget build(BuildContext context) {
    final auditState = ref.watch(auditControllerProvider);
    final permissionsAsync = ref.watch(shellPermissionsProvider);
    final permissions = permissionsAsync.maybeWhen(
      data: (ShellPermissions p) => p,
      orElse: ShellPermissions.empty,
    );
    final canReadAudit = permissions.can('audit', 'read');
    final effectiveStatus = widget.forcedStatus ?? auditState.status;

    return KeyedSubtree(
      key: const Key('audit-page'),
      child: LayoutBuilder(
        builder: (BuildContext context, BoxConstraints constraints) {
          final isWide = constraints.maxWidth >= _kAuditWideBreakpoint;
          return Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: <Widget>[
              _AuditHeader(
                isWide: isWide,
                eventCount: auditState.events.length,
                isFiltering: auditState.isFiltering,
                isExporting: auditState.isExporting,
                canReadAudit: canReadAudit,
                actorController: _actorController,
                actionController: _actionController,
                targetController: _targetController,
                selectedOutcome: _selectedOutcome,
                onOutcomeChanged: (String outcome) {
                  setState(() {
                    _selectedOutcome = outcome;
                  });
                },
                onApplyFilter: _applyFilter,
                onClearFilter: _clearFilters,
                hasActiveFilter: !auditState.filter.isEmpty,
                onExportCsv: () {
                  ref.read(auditControllerProvider.notifier).exportCsv();
                },
              ),
              if (auditState.lastExport != null)
                Padding(
                  padding: const EdgeInsets.fromLTRB(20, 8, 20, 0),
                  child: HugoToast(
                    key: const Key('audit-export-result'),
                    kind: HugoStatusKind.ok,
                    statusLabel: 'Exported',
                    message:
                        'Downloaded ${auditState.lastExport!.filename} (${auditState.lastExport!.rowCount} rows, ${auditState.lastExport!.byteLength} bytes)',
                  ),
                ),
              if (auditState.exportError != null)
                Padding(
                  padding: const EdgeInsets.fromLTRB(20, 8, 20, 0),
                  child: HugoToast(
                    key: const Key('audit-export-error'),
                    kind: HugoStatusKind.error,
                    statusLabel: 'Export failed',
                    message: auditState.exportError!,
                  ),
                ),
              Expanded(
                child: !canReadAudit &&
                        widget.forcedStatus == null &&
                        permissionsAsync.hasValue
                    ? _AuditPermissionDeniedView()
                    : HugoScreenStateView(
                        status: effectiveStatus,
                        title: 'Activity and audit',
                        emptyMessage: auditState.filter.isEmpty
                            ? 'No audit events recorded yet for this account.'
                            : 'No audit events match the active filter.',
                        errorMessage: auditState.errorMessage ??
                            'Unable to load audit events.',
                        offlineMessage: auditState.errorMessage ??
                            'Offline — showing cached audit events',
                        animateSkeleton: false,
                        onRetry: () {
                          ref.read(auditControllerProvider.notifier).refresh();
                        },
                        emptyAction: !auditState.filter.isEmpty
                            ? HugoButton(
                                key: const Key('audit-clear-filter'),
                                label: 'Clear filters',
                                variant: HugoButtonVariant.secondary,
                                onPressed: _clearFilters,
                              )
                            : null,
                        readyChild: _AuditEventsBody(
                          events: auditState.events,
                          isWide: isWide,
                          selectedEventId: auditState.selectedEventId,
                          onSelectEvent: (String id) {
                            ref
                                .read(auditControllerProvider.notifier)
                                .selectEvent(id);
                          },
                          onRetryOffline: () {
                            ref
                                .read(auditControllerProvider.notifier)
                                .refresh();
                          },
                          isOffline: effectiveStatus == HugoScreenStatus.offline,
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

class _AuditPermissionDeniedView extends StatelessWidget {
  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    return Center(
      key: const Key('audit-permission-denied'),
      child: Padding(
        padding: const EdgeInsets.all(24),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: <Widget>[
            HugoStatusPill(
              kind: HugoStatusKind.warn,
              label: 'Restricted',
            ),
            const SizedBox(height: 12),
            Text(
              'Activity and audit requires audit:read capability.',
              textAlign: TextAlign.center,
              style: TextStyle(
                fontSize: tokens.typeBodySize,
                color: tokens.inkSecondary,
              ),
            ),
          ],
        ),
      ),
    );
  }
}

class _AuditHeader extends StatelessWidget {
  const _AuditHeader({
    required this.isWide,
    required this.eventCount,
    required this.isFiltering,
    required this.isExporting,
    required this.canReadAudit,
    required this.actorController,
    required this.actionController,
    required this.targetController,
    required this.selectedOutcome,
    required this.onOutcomeChanged,
    required this.onApplyFilter,
    required this.onClearFilter,
    required this.hasActiveFilter,
    required this.onExportCsv,
  });

  final bool isWide;
  final int eventCount;
  final bool isFiltering;
  final bool isExporting;
  final bool canReadAudit;
  final TextEditingController actorController;
  final TextEditingController actionController;
  final TextEditingController targetController;
  final String selectedOutcome;
  final ValueChanged<String> onOutcomeChanged;
  final VoidCallback onApplyFilter;
  final VoidCallback onClearFilter;
  final bool hasActiveFilter;
  final VoidCallback onExportCsv;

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
            Wrap(
              spacing: 10,
              runSpacing: 6,
              crossAxisAlignment: WrapCrossAlignment.center,
              children: <Widget>[
                Text(
                  'Activity and audit',
                  style: Theme.of(context).textTheme.headlineSmall,
                ),
                HugoStatusPill(
                  kind: HugoStatusKind.info,
                  label: '$eventCount events',
                ),
              ],
            ),
            const SizedBox(height: 4),
            Text(
              'Filter every action and policy decision and export hash-chained audit records.',
              style: TextStyle(
                fontSize: tokens.typeBodySize,
                color: tokens.inkSecondary,
              ),
            ),
            const SizedBox(height: 12),
            PermissionGate(
              obj: 'audit',
              act: 'read',
              child: Wrap(
                spacing: 8,
                runSpacing: 8,
                children: <Widget>[
                  HugoButton(
                    key: const Key('audit-filter'),
                    label: isFiltering ? 'Filtering…' : 'Filter',
                    leadingIcon: Icons.filter_list,
                    loading: isFiltering,
                    onPressed: onApplyFilter,
                  ),
                  HugoButton(
                    key: const Key('audit-export'),
                    label: isExporting ? 'Exporting…' : 'Export CSV',
                    leadingIcon: Icons.download_outlined,
                    variant: HugoButtonVariant.secondary,
                    loading: isExporting,
                    onPressed: onExportCsv,
                  ),
                ],
              ),
            ),
            if (canReadAudit) ...<Widget>[
              const SizedBox(height: 14),
              Wrap(
                spacing: 10,
                runSpacing: 10,
                crossAxisAlignment: WrapCrossAlignment.end,
                children: <Widget>[
                  SizedBox(
                    width: isWide ? 200 : 160,
                    child: HugoTextField(
                      key: const Key('audit-filter-actor'),
                      controller: actorController,
                      label: 'Actor',
                      hintText: 'user:… or bot:…',
                      onSubmitted: (_) => onApplyFilter(),
                    ),
                  ),
                  SizedBox(
                    width: isWide ? 200 : 160,
                    child: HugoTextField(
                      key: const Key('audit-filter-action'),
                      controller: actionController,
                      label: 'Action',
                      hintText: 'e.g. policy.decide',
                      onSubmitted: (_) => onApplyFilter(),
                    ),
                  ),
                  SizedBox(
                    width: isWide ? 200 : 160,
                    child: HugoTextField(
                      key: const Key('audit-filter-target'),
                      controller: targetController,
                      label: 'Target',
                      hintText: 'resource or path',
                      onSubmitted: (_) => onApplyFilter(),
                    ),
                  ),
                  if (hasActiveFilter)
                    HugoButton(
                      key: const Key('audit-filter-reset'),
                      label: 'Clear',
                      size: HugoButtonSize.sm,
                      variant: HugoButtonVariant.ghost,
                      onPressed: onClearFilter,
                    ),
                ],
              ),
              const SizedBox(height: 10),
              Wrap(
                spacing: 8,
                runSpacing: 6,
                children: <Widget>[
                  for (final outcome in _kAuditOutcomes)
                    HugoChip(
                      key: Key(
                        outcome.isEmpty
                            ? 'audit-outcome-all'
                            : 'audit-outcome-$outcome',
                      ),
                      label: outcome.isEmpty
                          ? 'All outcomes'
                          : _outcomeStatusLabel(outcome),
                      selected: selectedOutcome == outcome,
                      onTap: () => onOutcomeChanged(outcome),
                    ),
                ],
              ),
            ],
          ],
        ),
      ),
    );
  }
}

class _AuditEventsBody extends StatelessWidget {
  const _AuditEventsBody({
    required this.events,
    required this.isWide,
    required this.selectedEventId,
    required this.onSelectEvent,
    required this.onRetryOffline,
    required this.isOffline,
  });

  final List<AuditEvent> events;
  final bool isWide;
  final String? selectedEventId;
  final ValueChanged<String> onSelectEvent;
  final VoidCallback onRetryOffline;
  final bool isOffline;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;

    if (events.isEmpty && isOffline) {
      return Center(
        child: Padding(
          padding: const EdgeInsets.all(24),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: <Widget>[
              Text(
                'No cached audit events available while offline.',
                style: TextStyle(
                  fontSize: tokens.typeBodySize,
                  color: tokens.inkSecondary,
                ),
              ),
              const SizedBox(height: 12),
              HugoButton(
                key: const Key('audit-offline-retry'),
                label: 'Retry',
                variant: HugoButtonVariant.secondary,
                onPressed: onRetryOffline,
              ),
            ],
          ),
        ),
      );
    }

    return ListView.separated(
      key: const Key('audit-events-list'),
      padding: const EdgeInsets.all(20),
      itemCount: events.length,
      separatorBuilder: (_, _) => const SizedBox(height: 8),
      itemBuilder: (BuildContext context, int index) {
        final event = events[index];
        final id = event.id ?? 'row-$index';
        final selected = selectedEventId == id;
        final subtitleParts = <String>[
          if ((event.actor ?? '').isNotEmpty) 'Actor: ${event.actor}',
          if ((event.target ?? '').isNotEmpty) 'Target: ${event.target}',
          if ((event.ruleId ?? '').isNotEmpty) 'Rule: ${event.ruleId}',
          _formatAuditTimestamp(event.at),
        ];

        return KeyedSubtree(
          key: Key('audit-row-$id'),
          child: HugoListRow(
            title: event.action ?? event.kind ?? 'audit.event',
            subtitle: subtitleParts.join(' · '),
            selected: selected,
            onTap: () => onSelectEvent(id),
            trailing: Wrap(
              spacing: 8,
              crossAxisAlignment: WrapCrossAlignment.center,
              children: <Widget>[
                if (isWide && (event.kind ?? '').isNotEmpty)
                  Text(
                    event.kind!,
                    style: TextStyle(
                      fontSize: tokens.typeCaptionSize,
                      color: tokens.inkMuted,
                    ),
                  ),
                HugoStatusPill(
                  kind: _outcomeStatusKind(event.outcome),
                  label: _outcomeStatusLabel(event.outcome),
                ),
              ],
            ),
          ),
        );
      },
    );
  }
}
