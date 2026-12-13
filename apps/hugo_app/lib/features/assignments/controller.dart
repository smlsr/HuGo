import 'dart:async';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/events.gen.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:meta/meta.dart';

import '../../app/screen_state.dart';
import '../../data/data.dart';

/// Data source abstraction for S31 A2A Delegation Board (`/assignments`,
/// `CAP-A2A-FL`), strictly backed by generated [AssignmentsApi] in production.
abstract interface class AssignmentsDataSource {
  Future<AssignmentListResponse> listAssignments({
    String? status,
    int limit = 50,
  });

  Future<Assignment> getAssignment(String id);

  Future<Assignment> createAssignment({
    required CreateAssignmentRequest request,
    String? idempotencyKey,
  });

  Future<Assignment> cancelAssignment({
    required String id,
    CancelAssignmentRequest? request,
    String? idempotencyKey,
  });
}

/// Production [AssignmentsDataSource] wrapping generated [AssignmentsApi].
class ApiAssignmentsDataSource implements AssignmentsDataSource {
  ApiAssignmentsDataSource({required HugoApi api})
      : _api = api.getAssignmentsApi();

  final AssignmentsApi _api;

  @override
  Future<AssignmentListResponse> listAssignments({
    String? status,
    int limit = 50,
  }) async {
    try {
      final resp = await _api.listAssignments(
        status: status,
        limit: limit,
        includeClosed: true,
      );
      return resp.data ??
          AssignmentListResponse(
            items: const <Assignment>[],
            columns: AssignmentBoardColumns(
              open: const <Assignment>[],
              working: const <Assignment>[],
              waiting: const <Assignment>[],
              done: const <Assignment>[],
              failed: const <Assignment>[],
              cancelled: const <Assignment>[],
            ),
          );
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<Assignment> getAssignment(String id) async {
    try {
      final resp = await _api.getAssignment(id: id);
      final data = resp.data;
      if (data == null) {
        throw const HugoApiException(
          statusCode: 404,
          message: 'Assignment not found.',
        );
      }
      return data;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<Assignment> createAssignment({
    required CreateAssignmentRequest request,
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _api.createAssignment(
        createAssignmentRequest: request,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      final data = resp.data;
      if (data == null) {
        throw const HugoApiException(
          statusCode: 500,
          message: 'Empty response creating assignment.',
        );
      }
      return data;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<Assignment> cancelAssignment({
    required String id,
    CancelAssignmentRequest? request,
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _api.cancelAssignment(
        id: id,
        cancelAssignmentRequest: request ?? CancelAssignmentRequest(),
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      final data = resp.data;
      if (data == null) {
        throw const HugoApiException(
          statusCode: 500,
          message: 'Empty response cancelling assignment.',
        );
      }
      return data;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }
}

final assignmentsDataSourceProvider = Provider<AssignmentsDataSource>(
  (ref) => ApiAssignmentsDataSource(api: ref.watch(hugoApiProvider)),
);

/// Builds [AssignmentBoardColumns] grouped by lifecycle status.
AssignmentBoardColumns groupAssignmentsByColumn(List<Assignment> items) {
  final open = <Assignment>[];
  final working = <Assignment>[];
  final waiting = <Assignment>[];
  final done = <Assignment>[];
  final failed = <Assignment>[];
  final cancelled = <Assignment>[];
  for (final item in items) {
    switch (item.status) {
      case AssignmentStatusEnum.open:
        open.add(item);
      case AssignmentStatusEnum.working:
        working.add(item);
      case AssignmentStatusEnum.waiting:
        waiting.add(item);
      case AssignmentStatusEnum.done:
        done.add(item);
      case AssignmentStatusEnum.failed:
        failed.add(item);
      case AssignmentStatusEnum.cancelled:
        cancelled.add(item);
    }
  }
  return AssignmentBoardColumns(
    open: List<Assignment>.unmodifiable(open),
    working: List<Assignment>.unmodifiable(working),
    waiting: List<Assignment>.unmodifiable(waiting),
    done: List<Assignment>.unmodifiable(done),
    failed: List<Assignment>.unmodifiable(failed),
    cancelled: List<Assignment>.unmodifiable(cancelled),
  );
}

/// Immutable view state for S31 A2A Delegation Board (`/assignments`).
@immutable
class AssignmentsState {
  const AssignmentsState({
    this.status = HugoScreenStatus.loading,
    this.items = const <Assignment>[],
    this.columns,
    this.statusFilter = '',
    this.selectedAssignment,
    this.isLoadingDetail = false,
    this.isCancelling = false,
    this.isCreating = false,
    this.feedbackMessage,
    this.actionError,
    this.errorMessage,
  });

  final HugoScreenStatus status;
  final List<Assignment> items;
  final AssignmentBoardColumns? columns;
  final String statusFilter;
  final Assignment? selectedAssignment;
  final bool isLoadingDetail;
  final bool isCancelling;
  final bool isCreating;
  final String? feedbackMessage;
  final String? actionError;
  final String? errorMessage;

  AssignmentBoardColumns get resolvedColumns =>
      columns ?? groupAssignmentsByColumn(items);

  /// Delegation tree nodes sharing the same `rootId` as [selectedAssignment],
  /// sorted by depth ascending.
  List<Assignment> get selectedTree {
    final current = selectedAssignment;
    if (current == null) return const <Assignment>[];
    final matches = items
        .where((item) => item.rootId == current.rootId)
        .toList(growable: false)
      ..sort((a, b) => a.depth.compareTo(b.depth));
    if (matches.isEmpty) return <Assignment>[current];
    return matches;
  }

  AssignmentsState copyWith({
    HugoScreenStatus? status,
    List<Assignment>? items,
    AssignmentBoardColumns? columns,
    String? statusFilter,
    Assignment? selectedAssignment,
    bool clearSelectedAssignment = false,
    bool? isLoadingDetail,
    bool? isCancelling,
    bool? isCreating,
    String? feedbackMessage,
    bool clearFeedbackMessage = false,
    String? actionError,
    bool clearActionError = false,
    String? errorMessage,
    bool clearErrorMessage = false,
  }) {
    return AssignmentsState(
      status: status ?? this.status,
      items: items ?? this.items,
      columns: columns ?? this.columns,
      statusFilter: statusFilter ?? this.statusFilter,
      selectedAssignment: clearSelectedAssignment
          ? null
          : (selectedAssignment ?? this.selectedAssignment),
      isLoadingDetail: isLoadingDetail ?? this.isLoadingDetail,
      isCancelling: isCancelling ?? this.isCancelling,
      isCreating: isCreating ?? this.isCreating,
      feedbackMessage: clearFeedbackMessage
          ? null
          : (feedbackMessage ?? this.feedbackMessage),
      actionError:
          clearActionError ? null : (actionError ?? this.actionError),
      errorMessage:
          clearErrorMessage ? null : (errorMessage ?? this.errorMessage),
    );
  }
}

/// Riverpod controller for S31 A2A Delegation Board (`CAP-A2A-FL`).
class AssignmentsController extends Notifier<AssignmentsState> {
  int _generation = 0;

  @override
  AssignmentsState build() {
    ref.listen<AsyncValue<HugoEvent>>(allEventsProvider, (_, next) {
      next.whenData((event) {
        if (event is AssignmentCreatedEvent ||
            event is AssignmentUpdatedEvent ||
            event is AssignmentCompletedEvent) {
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
    return const AssignmentsState(status: HugoScreenStatus.loading);
  }

  Future<void> load({String? statusFilter}) async {
    final activeFilter = statusFilter ?? state.statusFilter;
    final gen = ++_generation;

    state = state.copyWith(
      status: HugoScreenStatus.loading,
      statusFilter: activeFilter,
      clearErrorMessage: true,
      clearActionError: true,
    );

    await _fetchList(activeFilter, generation: gen);
  }

  Future<void> setStatusFilter(String nextStatus) async {
    final normalized = nextStatus.trim().toLowerCase();
    final gen = ++_generation;
    state = state.copyWith(
      statusFilter: normalized,
      clearErrorMessage: true,
      clearActionError: true,
    );
    await _fetchList(normalized, generation: gen);
  }

  Future<void> refresh({bool silent = false}) async {
    final gen = ++_generation;
    if (!silent) {
      state = state.copyWith(clearErrorMessage: true, clearActionError: true);
    }
    await _fetchList(state.statusFilter, generation: gen);
  }

  Future<void> selectAssignment(Assignment assignment) async {
    state = state.copyWith(
      selectedAssignment: assignment,
      isLoadingDetail: true,
      clearActionError: true,
    );

    try {
      final detailed =
          await ref.read(assignmentsDataSourceProvider).getAssignment(assignment.id);
      if (!ref.mounted) return;
      state = state.copyWith(
        selectedAssignment: detailed,
        isLoadingDetail: false,
      );
    } catch (err) {
      if (!ref.mounted) return;
      // Preserve summary view while surfacing non-fatal detail error.
      state = state.copyWith(
        isLoadingDetail: false,
        actionError: _describeError(err, offline: isNetworkOfflineError(err)),
      );
    }
  }

  void clearSelection() {
    state = state.copyWith(clearSelectedAssignment: true);
  }

  Future<bool> cancelAssignment(String id, {String? reason}) async {
    if (state.isCancelling) return false;
    state = state.copyWith(
      isCancelling: true,
      clearActionError: true,
      clearFeedbackMessage: true,
    );

    try {
      final updated = await ref
          .read(assignmentsDataSourceProvider)
          .cancelAssignment(
            id: id,
            request: CancelAssignmentRequest(
              reason: (reason ?? '').trim().isEmpty ? null : reason!.trim(),
            ),
            idempotencyKey: resolveIdempotencyKey(null),
          );
      if (!ref.mounted) return false;

      final nextItems = state.items
          .map((item) => item.id == updated.id ? updated : item)
          .toList(growable: false);
      final filteredItems = state.statusFilter.isEmpty
          ? nextItems
          : nextItems
              .where((item) => item.status.value == state.statusFilter)
              .toList(growable: false);

      ref.read(hugoDataEventEmitterProvider).info(
            msg: 'assignment cancelled',
            outcome: 'cap_a2a_fl_cancelled',
            accountId: ref.read(activeAccountIdProvider),
            runId: updated.rootRunId ?? '',
          );

      state = state.copyWith(
        status: filteredItems.isEmpty
            ? HugoScreenStatus.empty
            : HugoScreenStatus.ready,
        items: filteredItems,
        columns: groupAssignmentsByColumn(nextItems),
        selectedAssignment: state.selectedAssignment?.id == updated.id
            ? updated
            : state.selectedAssignment,
        isCancelling: false,
        feedbackMessage: 'Assignment ${updated.id} cancelled.',
      );
      return true;
    } catch (err) {
      if (!ref.mounted) return false;
      final offline = isNetworkOfflineError(err);
      ref.read(hugoDataEventEmitterProvider).warn(
            msg: 'assignment cancel failed',
            outcome: offline ? 'cap_a2a_fl_offline' : 'cap_a2a_fl_cancel_error',
            accountId: ref.read(activeAccountIdProvider),
          );
      state = state.copyWith(
        isCancelling: false,
        status: offline ? HugoScreenStatus.offline : state.status,
        actionError: _describeError(err, offline: offline),
      );
      return false;
    }
  }

  Future<void> _fetchList(
    String activeFilter, {
    required int generation,
  }) async {
    try {
      final response = await ref
          .read(assignmentsDataSourceProvider)
          .listAssignments(
            status: activeFilter.isEmpty ? null : activeFilter,
          );
      if (!ref.mounted || generation != _generation) return;

      ref
          .read(connectivityStatusProvider.notifier)
          .setStatus(ConnectivityStatus.online);
      final items = List<Assignment>.unmodifiable(response.items);
      final nextStatus =
          items.isEmpty ? HugoScreenStatus.empty : HugoScreenStatus.ready;

      Assignment? refreshedSelected = state.selectedAssignment;
      if (refreshedSelected != null) {
        final match = items.where((item) => item.id == refreshedSelected!.id);
        refreshedSelected = match.isNotEmpty ? match.first : null;
      }

      ref.read(hugoDataEventEmitterProvider).info(
            msg: 'assignments board loaded',
            outcome: 'cap_a2a_fl_loaded',
            accountId: ref.read(activeAccountIdProvider),
          );

      state = state.copyWith(
        status: nextStatus,
        items: items,
        columns: response.columns,
        statusFilter: activeFilter,
        selectedAssignment: refreshedSelected,
        clearSelectedAssignment: refreshedSelected == null,
        clearErrorMessage: true,
      );
    } catch (err) {
      if (!ref.mounted || generation != _generation) return;

      final offline = isNetworkOfflineError(err);
      final message = _describeError(err, offline: offline);

      ref.read(hugoDataEventEmitterProvider).warn(
            msg: 'assignments board load failed',
            outcome: offline ? 'cap_a2a_fl_offline' : 'cap_a2a_fl_error',
            accountId: ref.read(activeAccountIdProvider),
          );

      if (offline) {
        ref
            .read(connectivityStatusProvider.notifier)
            .setStatus(ConnectivityStatus.offline);
        state = state.copyWith(
          status: HugoScreenStatus.offline,
          errorMessage: message,
        );
        return;
      }

      state = state.copyWith(
        status: HugoScreenStatus.error,
        errorMessage: message,
      );
    }
  }

  String _describeError(Object err, {required bool offline}) {
    if (offline) {
      return 'Offline — unable to reach A2A delegation board.';
    }
    if (err is HugoApiException) {
      if (err.statusCode == 403) {
        return 'Access denied (403): assignment capability required.';
      }
      if (err.statusCode == 404) {
        return 'Assignment not found (404).';
      }
      return err.message;
    }
    return 'Unable to load A2A delegation board.';
  }
}

final assignmentsControllerProvider =
    NotifierProvider<AssignmentsController, AssignmentsState>(
  AssignmentsController.new,
);
