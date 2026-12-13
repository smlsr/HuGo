import 'dart:async';

import 'package:dio/dio.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/events.gen.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:meta/meta.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import '../../data/data.dart';

/// Filter criteria for `GET /api/v1/audit/events` and `/api/v1/audit/export`.
@immutable
class AuditFilter {
  const AuditFilter({
    this.actor = '',
    this.action = '',
    this.outcome = '',
    this.botId = '',
    this.target = '',
  });

  final String actor;
  final String action;
  final String outcome;
  final String botId;
  final String target;

  bool get isEmpty =>
      actor.trim().isEmpty &&
      action.trim().isEmpty &&
      outcome.trim().isEmpty &&
      botId.trim().isEmpty &&
      target.trim().isEmpty;

  String? _orNull(String raw) {
    final trimmed = raw.trim();
    return trimmed.isEmpty ? null : trimmed;
  }

  String? get actorParam => _orNull(actor);
  String? get actionParam => _orNull(action);
  String? get outcomeParam => _orNull(outcome);
  String? get botIdParam => _orNull(botId);
  String? get targetParam => _orNull(target);

  AuditFilter copyWith({
    String? actor,
    String? action,
    String? outcome,
    String? botId,
    String? target,
  }) {
    return AuditFilter(
      actor: actor ?? this.actor,
      action: action ?? this.action,
      outcome: outcome ?? this.outcome,
      botId: botId ?? this.botId,
      target: target ?? this.target,
    );
  }

  @override
  bool operator ==(Object other) =>
      identical(this, other) ||
      other is AuditFilter &&
          other.actor == actor &&
          other.action == action &&
          other.outcome == outcome &&
          other.botId == botId &&
          other.target == target;

  @override
  int get hashCode => Object.hash(actor, action, outcome, botId, target);
}

/// Result summary emitted after `exportAuditEvents` completes.
@immutable
class AuditExportResult {
  const AuditExportResult({
    required this.filename,
    required this.csv,
    required this.rowCount,
    required this.exportedAt,
  });

  final String filename;
  final String csv;
  final int rowCount;
  final DateTime exportedAt;

  int get byteLength => csv.length;
}

/// Data source abstraction for S20 Activity and audit backed by generated
/// [AuditApi] in production and deterministic fakes in widget tests.
abstract interface class AuditDataSource {
  Future<NetworkPage<List<AuditEvent>>> listEvents({
    AuditFilter filter = const AuditFilter(),
    String? cursor,
    int limit = 50,
  });

  Future<String> exportCsv({
    AuditFilter filter = const AuditFilter(),
    int limit = 200,
  });
}

/// Production [AuditDataSource] wrapping generated [AuditApi] strictly.
class ApiAuditDataSource implements AuditDataSource {
  ApiAuditDataSource({required HugoApi api}) : _api = api.getAuditApi();

  final AuditApi _api;

  @override
  Future<NetworkPage<List<AuditEvent>>> listEvents({
    AuditFilter filter = const AuditFilter(),
    String? cursor,
    int limit = 50,
  }) async {
    try {
      final resp = await _api.listAuditEvents(
        cursor: cursor,
        limit: limit,
        actor: filter.actorParam,
        botId: filter.botIdParam,
        action: filter.actionParam,
        target: filter.targetParam,
        outcome: filter.outcomeParam,
      );
      final data = resp.data;
      return NetworkPage<List<AuditEvent>>(
        List<AuditEvent>.unmodifiable(data?.items ?? const <AuditEvent>[]),
        nextCursor: data?.nextCursor,
      );
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<String> exportCsv({
    AuditFilter filter = const AuditFilter(),
    int limit = 200,
  }) async {
    try {
      final resp = await _api.exportAuditEvents(
        format: 'csv',
        limit: limit,
        actor: filter.actorParam,
        botId: filter.botIdParam,
        action: filter.actionParam,
        target: filter.targetParam,
        outcome: filter.outcomeParam,
      );
      return resp.data ?? '';
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }
}

/// Callback invoked when CSV bytes are downloaded/saved from S20.
typedef AuditExportSaver = Future<String> Function(
  String filename,
  String csvContent,
);

Future<String> defaultAuditExportSaver(
  String filename,
  String csvContent,
) async {
  try {
    await Clipboard.setData(ClipboardData(text: csvContent));
  } catch (_) {
    // Clipboard may be unavailable in headless environments.
  }
  return filename;
}

final auditDataSourceProvider = Provider<AuditDataSource>((ref) {
  return ApiAuditDataSource(api: ref.watch(hugoApiProvider));
});

final auditExportSaverProvider = Provider<AuditExportSaver>(
  (ref) => defaultAuditExportSaver,
);

/// Immutable view state for S20 Activity and audit (`/audit`).
@immutable
class AuditState {
  const AuditState({
    this.status = HugoScreenStatus.loading,
    this.events = const <AuditEvent>[],
    this.filter = const AuditFilter(),
    this.nextCursor,
    this.errorMessage,
    this.isExporting = false,
    this.isFiltering = false,
    this.lastExport,
    this.exportError,
    this.selectedEventId,
  });

  final HugoScreenStatus status;
  final List<AuditEvent> events;
  final AuditFilter filter;
  final String? nextCursor;
  final String? errorMessage;
  final bool isExporting;
  final bool isFiltering;
  final AuditExportResult? lastExport;
  final String? exportError;
  final String? selectedEventId;

  AuditEvent? get selectedEvent {
    final targetId = selectedEventId;
    if (targetId == null || targetId.isEmpty) return null;
    for (final event in events) {
      if (event.id == targetId) return event;
    }
    return null;
  }

  AuditState copyWith({
    HugoScreenStatus? status,
    List<AuditEvent>? events,
    AuditFilter? filter,
    String? nextCursor,
    bool clearNextCursor = false,
    String? errorMessage,
    bool clearErrorMessage = false,
    bool? isExporting,
    bool? isFiltering,
    AuditExportResult? lastExport,
    bool clearLastExport = false,
    String? exportError,
    bool clearExportError = false,
    String? selectedEventId,
    bool clearSelectedEvent = false,
  }) {
    return AuditState(
      status: status ?? this.status,
      events: events ?? this.events,
      filter: filter ?? this.filter,
      nextCursor: clearNextCursor ? null : (nextCursor ?? this.nextCursor),
      errorMessage:
          clearErrorMessage ? null : (errorMessage ?? this.errorMessage),
      isExporting: isExporting ?? this.isExporting,
      isFiltering: isFiltering ?? this.isFiltering,
      lastExport: clearLastExport ? null : (lastExport ?? this.lastExport),
      exportError: clearExportError ? null : (exportError ?? this.exportError),
      selectedEventId: clearSelectedEvent
          ? null
          : (selectedEventId ?? this.selectedEventId),
    );
  }
}

/// Riverpod controller binding `listAuditEvents`, `exportAuditEvents`, and live
/// `audit.appended` events for S20 Activity and audit (`FL-AUDIT`).
class AuditController extends Notifier<AuditState> {
  int _requestGeneration = 0;

  @override
  AuditState build() {
    // Watch auth & active tenant so signing out or switching accounts wipes
    // cached audit events, filters, and CSV export results immediately.
    final authState = ref.watch(authStateProvider);
    ref.watch(activeAccountIdProvider);
    _requestGeneration++;

    if (!authState.isSignedIn) {
      return const AuditState(status: HugoScreenStatus.empty);
    }

    ref.listen<AsyncValue<HugoEvent>>(allEventsProvider, (_, next) {
      next.whenData((event) {
        if (event is AuditAppendedEvent) {
          unawaited(refresh(silent: true));
        }
      });
    });

    ref.listen<ConnectivityStatus>(connectivityStatusProvider, (_, next) {
      if (next == ConnectivityStatus.offline &&
          state.status == HugoScreenStatus.ready) {
        state = state.copyWith(status: HugoScreenStatus.offline);
      } else if (next == ConnectivityStatus.online &&
          state.status == HugoScreenStatus.offline) {
        unawaited(refresh());
      }
    });

    unawaited(Future<void>.microtask(() => load()));
    return const AuditState(status: HugoScreenStatus.loading);
  }

  Future<void> load({AuditFilter? filter}) async {
    if (!ref.mounted) return;
    final activeFilter = filter ?? state.filter;
    final gen = ++_requestGeneration;

    state = state.copyWith(
      status: HugoScreenStatus.loading,
      filter: activeFilter,
      clearErrorMessage: true,
      isFiltering: true,
    );

    await _fetchEvents(activeFilter, generation: gen);
  }

  Future<void> applyFilter(AuditFilter nextFilter) async {
    final gen = ++_requestGeneration;
    state = state.copyWith(
      filter: nextFilter,
      isFiltering: true,
      clearErrorMessage: true,
    );
    await _fetchEvents(nextFilter, generation: gen);
  }

  Future<void> clearFilters() => applyFilter(const AuditFilter());

  Future<void> refresh({bool silent = false}) async {
    if (!ref.mounted) return;
    final gen = ++_requestGeneration;
    if (!silent) {
      state = state.copyWith(isFiltering: true, clearErrorMessage: true);
    }
    await _fetchEvents(state.filter, generation: gen);
  }

  void selectEvent(String? eventId) {
    state = state.copyWith(
      selectedEventId: eventId,
      clearSelectedEvent: eventId == null,
    );
  }

  Future<void> exportCsv() async {
    if (state.isExporting) return;

    state = state.copyWith(
      isExporting: true,
      clearExportError: true,
    );

    try {
      final dataSource = ref.read(auditDataSourceProvider);
      final csv = await dataSource.exportCsv(filter: state.filter);
      if (!ref.mounted) return;

      final saver = ref.read(auditExportSaverProvider);
      final now = DateTime.now().toUtc();
      final filename = 'hugo-audit-${now.millisecondsSinceEpoch}.csv';
      final savedName = await saver(filename, csv);
      if (!ref.mounted) return;

      final lines = csv
          .split('\n')
          .where((line) => line.trim().isNotEmpty)
          .toList(growable: false);
      final rowCount = lines.length > 1 ? lines.length - 1 : 0;

      ref.read(hugoDataEventEmitterProvider).info(
            msg: 'audit csv exported',
            outcome: 'fl_audit_exported',
            accountId: ref.read(activeAccountIdProvider),
          );

      state = state.copyWith(
        isExporting: false,
        lastExport: AuditExportResult(
          filename: savedName,
          csv: csv,
          rowCount: rowCount,
          exportedAt: now,
        ),
      );
    } catch (err) {
      if (!ref.mounted) return;
      final offline = isNetworkOfflineError(err);
      final message = _describeError(err, offline: offline);
      ref.read(hugoDataEventEmitterProvider).warn(
            msg: 'audit csv export failed',
            outcome: offline ? 'fl_audit_export_offline' : 'fl_audit_export_error',
            accountId: ref.read(activeAccountIdProvider),
          );
      state = state.copyWith(
        isExporting: false,
        status: offline ? HugoScreenStatus.offline : state.status,
        exportError: message,
      );
    }
  }

  Future<void> _fetchEvents(
    AuditFilter activeFilter, {
    required int generation,
  }) async {
    try {
      final dataSource = ref.read(auditDataSourceProvider);
      final page = await dataSource.listEvents(filter: activeFilter);
      if (!ref.mounted || generation != _requestGeneration) return;

      final items = page.data;
      ref
          .read(connectivityStatusProvider.notifier)
          .setStatus(ConnectivityStatus.online);
      final nextStatus =
          items.isEmpty ? HugoScreenStatus.empty : HugoScreenStatus.ready;

      ref.read(hugoDataEventEmitterProvider).info(
            msg: 'audit events loaded',
            outcome: 'fl_audit_loaded',
            accountId: ref.read(activeAccountIdProvider),
          );

      state = state.copyWith(
        status: nextStatus,
        events: items,
        filter: activeFilter,
        nextCursor: page.nextCursor,
        clearNextCursor: page.nextCursor == null,
        isFiltering: false,
        clearErrorMessage: true,
      );
    } catch (err) {
      if (!ref.mounted || generation != _requestGeneration) return;

      final offline = isNetworkOfflineError(err);
      final message = _describeError(err, offline: offline);

      ref.read(hugoDataEventEmitterProvider).warn(
            msg: 'audit events load failed',
            outcome: offline ? 'fl_audit_offline' : 'fl_audit_error',
            accountId: ref.read(activeAccountIdProvider),
          );

      if (offline) {
        ref
            .read(connectivityStatusProvider.notifier)
            .setStatus(ConnectivityStatus.offline);
        state = state.copyWith(
          status: HugoScreenStatus.offline,
          isFiltering: false,
          errorMessage: message,
        );
        return;
      }

      state = state.copyWith(
        status: HugoScreenStatus.error,
        isFiltering: false,
        errorMessage: message,
      );
    }
  }

  String _describeError(Object err, {required bool offline}) {
    if (offline) {
      return 'Offline — unable to reach audit service. Showing cached events.';
    }
    if (err is HugoApiException) {
      if (err.statusCode == 403) {
        return 'Access denied (403): audit:read permission is required.';
      }
      if (err.statusCode == 404) {
        return 'Audit events not found (404).';
      }
      return err.message;
    }
    return 'Unable to load audit events.';
  }
}

final auditControllerProvider =
    NotifierProvider<AuditController, AuditState>(AuditController.new);
