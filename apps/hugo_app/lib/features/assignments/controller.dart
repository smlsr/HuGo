import 'dart:async';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/events.gen.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:meta/meta.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import '../../data/data.dart';

/// Data source abstraction for S31 A2A Delegation Board (`/assignments`,
/// `CAP-A2A-FL`), strictly backed by generated [AssignmentsApi] in production.
abstract interface class AssignmentsDataSource {
  Future<AssignmentListResponse> listAssignments({
    String? status,
    String? rootId,
    bool includeClosed = true,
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
    String? rootId,
    bool includeClosed = true,
    int limit = 50,
  }) async {
    try {
      final resp = await _api.listAssignments(
        status: status,
        rootId: rootId,
        limit: limit,
        includeClosed: includeClosed,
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
    this.selectedTreeNodes,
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
  final List<Assignment>? selectedTreeNodes;
  final bool isLoadingDetail;
  final bool isCancelling;
  final bool isCreating;
  final String? feedbackMessage;
  final String? actionError;
  final String? errorMessage;

  AssignmentBoardColumns get resolvedColumns =>
      columns ?? groupAssignmentsByColumn(items);

  /// Delegation tree nodes sharing the same `rootId` as [selectedAssignment],
  /// sorted by depth ascending. Uses [selectedTreeNodes] fetched via `root_id`
  /// when available so status filters never hide sibling or parent nodes.
  List<Assignment> get selectedTree {
    final current = selectedAssignment;
    if (current == null) return const <Assignment>[];
    final source =
        (selectedTreeNodes != null && selectedTreeNodes!.isNotEmpty)
            ? selectedTreeNodes!
            : items;
    final byId = <String, Assignment>{};
    for (final item in source) {
      if (item.rootId == current.rootId) {
        byId[item.id] = item;
      }
    }
    byId[current.id] = current;
    final matches = byId.values.toList(growable: false)
      ..sort((a, b) {
        final depthCmp = a.depth.compareTo(b.depth);
        if (depthCmp != 0) return depthCmp;
        return a.id.compareTo(b.id);
      });
    return matches;
  }

  AssignmentsState copyWith({
    HugoScreenStatus? status,
    List<Assignment>? items,
    AssignmentBoardColumns? columns,
    String? statusFilter,
    Assignment? selectedAssignment,
    bool clearSelectedAssignment = false,
    List<Assignment>? selectedTreeNodes,
    bool clearSelectedTreeNodes = false,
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
      selectedTreeNodes: clearSelectedTreeNodes
          ? null
          : (selectedTreeNodes ?? this.selectedTreeNodes),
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

AssignmentBoardColumns _replaceInColumns(
  AssignmentBoardColumns existing,
  Assignment updated,
) {
  final merged = <String, Assignment>{};
  for (final group in <List<Assignment>>[
    existing.open,
    existing.working,
    existing.waiting,
    existing.done,
    existing.failed,
    existing.cancelled,
  ]) {
    for (final item in group) {
      merged[item.id] = item;
    }
  }
  merged[updated.id] = updated;
  return groupAssignmentsByColumn(merged.values.toList(growable: false));
}

/// Riverpod controller for S31 A2A Delegation Board (`CAP-A2A-FL`).
class AssignmentsController extends Notifier<AssignmentsState> {
  int _generation = 0;
  int _detailGeneration = 0;
  int _session = 0;
  int _mutationSeq = 0;
  final Map<String, ({int seq, Assignment assignment})> _recentCancels =
      <String, ({int seq, Assignment assignment})>{};

  @override
  AssignmentsState build() {
    // Watch auth & active tenant so sign-out or tenant switches wipe cached
    // assignments, board columns, and selected delegation trees immediately.
    final authState = ref.watch(authStateProvider);
    ref.watch(activeAccountIdProvider);
    final permissionsAsync = ref.watch(shellPermissionsProvider);
    _generation++;
    _detailGeneration++;
    _session++;
    _mutationSeq++;
    _recentCancels.clear();

    if (!authState.isSignedIn) {
      return const AssignmentsState(status: HugoScreenStatus.empty);
    }
    if (permissionsAsync.hasValue &&
        !permissionsAsync.requireValue.can('assignment', 'read')) {
      return const AssignmentsState(status: HugoScreenStatus.empty);
    }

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
    if (!ref.mounted) return;
    final activeFilter = statusFilter ?? state.statusFilter;
    final gen = ++_generation;

    state = state.copyWith(
      status: HugoScreenStatus.loading,
      statusFilter: activeFilter,
      clearErrorMessage: true,
      clearActionError: true,
    );

    await _fetchList(
      activeFilter,
      generation: gen,
      refreshUnfilteredColumns: true,
    );
  }

  Future<void> setStatusFilter(String nextStatus) async {
    if (!ref.mounted) return;
    final normalized = nextStatus.trim().toLowerCase();
    final gen = ++_generation;
    state = state.copyWith(
      statusFilter: normalized,
      clearErrorMessage: true,
      clearActionError: true,
    );
    await _fetchList(
      normalized,
      generation: gen,
      refreshUnfilteredColumns: state.columns == null,
    );
  }

  Future<void> refresh({bool silent = false}) async {
    if (!ref.mounted) return;
    final gen = ++_generation;
    if (!silent) {
      state = state.copyWith(clearErrorMessage: true, clearActionError: true);
    }
    await _fetchList(
      state.statusFilter,
      generation: gen,
      refreshUnfilteredColumns: true,
    );
  }

  Future<void> selectAssignment(Assignment assignment) async {
    final detailGen = ++_detailGeneration;
    state = state.copyWith(
      selectedAssignment: assignment,
      clearSelectedTreeNodes: true,
      isLoadingDetail: true,
      clearActionError: true,
    );

    final dataSource = ref.read(assignmentsDataSourceProvider);
    final treeFuture = dataSource
        .listAssignments(
          rootId: assignment.rootId,
          includeClosed: true,
          limit: 200,
        )
        .then<List<Assignment>?>((resp) => resp.items)
        .catchError((Object _) => null);

    try {
      final detailed = await dataSource.getAssignment(assignment.id);
      final treeNodes = await treeFuture;
      if (!ref.mounted ||
          detailGen != _detailGeneration ||
          state.selectedAssignment?.id != assignment.id) {
        return;
      }
      state = state.copyWith(
        selectedAssignment: detailed,
        selectedTreeNodes: treeNodes != null
            ? List<Assignment>.unmodifiable(treeNodes)
            : null,
        isLoadingDetail: false,
      );
    } catch (err) {
      final treeNodes = await treeFuture;
      if (!ref.mounted ||
          detailGen != _detailGeneration ||
          state.selectedAssignment?.id != assignment.id) {
        return;
      }
      // Preserve summary view while surfacing non-fatal detail error.
      state = state.copyWith(
        selectedTreeNodes: treeNodes != null
            ? List<Assignment>.unmodifiable(treeNodes)
            : null,
        isLoadingDetail: false,
        actionError: _describeError(err, offline: isNetworkOfflineError(err)),
      );
    }
  }

  void clearSelection() {
    _detailGeneration++;
    state = state.copyWith(
      clearSelectedAssignment: true,
      clearSelectedTreeNodes: true,
      isLoadingDetail: false,
    );
  }

  Future<bool> cancelAssignment(String id, {String? reason}) async {
    if (!ref.mounted || state.isCancelling) return false;
    final session = _session;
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
      if (!ref.mounted || session != _session) return false;

      final mutableItems = List<Assignment>.from(state.items);
      final existingIdx =
          mutableItems.indexWhere((item) => item.id == updated.id);
      if (existingIdx >= 0) {
        mutableItems[existingIdx] = updated;
      } else {
        mutableItems.insert(0, updated);
      }
      final filteredItems = state.statusFilter.isEmpty
          ? List<Assignment>.unmodifiable(mutableItems)
          : List<Assignment>.unmodifiable(
              mutableItems
                  .where((item) => item.status.value == state.statusFilter),
            );
      final nextColumns = _replaceInColumns(state.resolvedColumns, updated);
      final nextTreeNodes = state.selectedTreeNodes
          ?.map((item) => item.id == updated.id ? updated : item)
          .toList(growable: false);

      ref.read(hugoDataEventEmitterProvider).info(
            msg: 'assignment cancelled',
            outcome: 'cap_a2a_fl_cancelled',
            accountId: ref.read(activeAccountIdProvider),
            runId: updated.rootRunId ?? '',
          );

      _recentCancels[updated.id] = (seq: ++_mutationSeq, assignment: updated);
      if (state.status == HugoScreenStatus.loading) {
        state = state.copyWith(
          isCancelling: false,
          selectedAssignment: state.selectedAssignment?.id == updated.id
              ? updated
              : state.selectedAssignment,
          selectedTreeNodes: nextTreeNodes != null
              ? List<Assignment>.unmodifiable(nextTreeNodes)
              : null,
          feedbackMessage: 'Assignment ${updated.id} cancelled.',
        );
        return true;
      }

      state = state.copyWith(
        status: filteredItems.isEmpty
            ? HugoScreenStatus.empty
            : HugoScreenStatus.ready,
        items: filteredItems,
        columns: nextColumns,
        selectedAssignment: state.selectedAssignment?.id == updated.id
            ? updated
            : state.selectedAssignment,
        selectedTreeNodes: nextTreeNodes != null
            ? List<Assignment>.unmodifiable(nextTreeNodes)
            : null,
        isCancelling: false,
        feedbackMessage: 'Assignment ${updated.id} cancelled.',
      );
      return true;
    } catch (err) {
      if (!ref.mounted || session != _session) return false;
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
    } finally {
      if (ref.mounted && session == _session && state.isCancelling) {
        state = state.copyWith(isCancelling: false);
      }
    }
  }

  Future<void> _fetchList(
    String activeFilter, {
    required int generation,
    required bool refreshUnfilteredColumns,
  }) async {
    final mutationSeqAtStart = _mutationSeq;
    try {
      final dataSource = ref.read(assignmentsDataSourceProvider);
      AssignmentBoardColumns? unfilteredColumns = state.columns;
      if (activeFilter.isNotEmpty && refreshUnfilteredColumns) {
        try {
          final unfiltered = await dataSource.listAssignments(
            includeClosed: true,
          );
          if (!ref.mounted || generation != _generation) return;
          unfilteredColumns = unfiltered.columns;
        } catch (_) {
          // Proceed with the filtered query and preserve cached columns if any.
        }
      }

      final response = await dataSource.listAssignments(
        status: activeFilter.isEmpty ? null : activeFilter,
        includeClosed: true,
      );
      if (!ref.mounted || generation != _generation) return;

      ref
          .read(connectivityStatusProvider.notifier)
          .setStatus(ConnectivityStatus.online);

      var mergedItems = List<Assignment>.from(response.items);
      var nextColumns = activeFilter.isEmpty
          ? response.columns
          : (unfilteredColumns ?? response.columns);

      final newerCancels = _recentCancels.values
          .where((entry) => entry.seq > mutationSeqAtStart)
          .toList()
        ..sort((a, b) => a.seq.compareTo(b.seq));
      for (final entry in newerCancels) {
        final cancelled = entry.assignment;
        final existingIdx =
            mergedItems.indexWhere((item) => item.id == cancelled.id);
        if (existingIdx >= 0) {
          mergedItems[existingIdx] = cancelled;
        } else {
          mergedItems.insert(0, cancelled);
        }
        if (activeFilter.isNotEmpty) {
          mergedItems.removeWhere((item) => item.status.value != activeFilter);
        }
        nextColumns = _replaceInColumns(nextColumns, cancelled);
      }
      _recentCancels.removeWhere((_, entry) => entry.seq <= mutationSeqAtStart);

      final items = List<Assignment>.unmodifiable(mergedItems);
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
        columns: nextColumns,
        statusFilter: activeFilter,
        selectedAssignment: refreshedSelected,
        clearSelectedAssignment: refreshedSelected == null,
        clearSelectedTreeNodes: refreshedSelected == null,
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
