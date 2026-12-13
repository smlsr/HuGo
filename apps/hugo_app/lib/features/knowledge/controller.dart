import 'dart:io';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:meta/meta.dart';
import 'package:uuid/uuid.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import '../../data/api_provider.dart';
import '../../data/repos/repo_result.dart';

/// Generated [KnowledgeApi] client sourced from [hugoApiProvider].
final knowledgeApiProvider = Provider<KnowledgeApi>((ref) {
  return ref.watch(hugoApiProvider).getKnowledgeApi();
});

/// Layer filter options for `S33 Knowledge Hub & Learning Proposals`.
enum KnowledgeLayerFilter {
  all,
  agentKnowledge,
  taskKnowledge,
  globalKnowledge,
}

extension KnowledgeLayerFilterX on KnowledgeLayerFilter {
  String get label => switch (this) {
        KnowledgeLayerFilter.all => 'All layers',
        KnowledgeLayerFilter.agentKnowledge => 'Agent knowledge',
        KnowledgeLayerFilter.taskKnowledge => 'Task knowledge',
        KnowledgeLayerFilter.globalKnowledge => 'Global knowledge',
      };

  KnowledgeLayer? get apiLayer => switch (this) {
        KnowledgeLayerFilter.all => null,
        KnowledgeLayerFilter.agentKnowledge => KnowledgeLayer.agentKnowledge,
        KnowledgeLayerFilter.taskKnowledge => KnowledgeLayer.taskKnowledge,
        KnowledgeLayerFilter.globalKnowledge => KnowledgeLayer.globalKnowledge,
      };
}

@immutable
class KnowledgeState {
  const KnowledgeState({
    this.status = HugoScreenStatus.loading,
    this.entries = const <KnowledgeEntry>[],
    this.selectedEntryId,
    this.revisions = const <KnowledgeRevision>[],
    this.layerFilter = KnowledgeLayerFilter.all,
    this.errorMessage,
    this.conflictMessage,
    this.statusMessage,
    this.isMutating = false,
  });

  final HugoScreenStatus status;
  final List<KnowledgeEntry> entries;
  final String? selectedEntryId;
  final List<KnowledgeRevision> revisions;
  final KnowledgeLayerFilter layerFilter;
  final String? errorMessage;
  final String? conflictMessage;
  final String? statusMessage;
  final bool isMutating;

  List<KnowledgeEntry> get filteredEntries {
    final target = layerFilter.apiLayer;
    if (target == null) return entries;
    return entries.where((e) => e.layer == target).toList(growable: false);
  }

  KnowledgeEntry? get selectedEntry {
    final list = filteredEntries;
    if (list.isEmpty) return null;
    if (selectedEntryId != null) {
      for (final item in list) {
        if (item.id == selectedEntryId) return item;
      }
    }
    return list.first;
  }

  KnowledgeState copyWith({
    HugoScreenStatus? status,
    List<KnowledgeEntry>? entries,
    String? selectedEntryId,
    bool clearSelection = false,
    List<KnowledgeRevision>? revisions,
    KnowledgeLayerFilter? layerFilter,
    String? errorMessage,
    bool clearError = false,
    String? conflictMessage,
    bool clearConflict = false,
    String? statusMessage,
    bool clearStatusMessage = false,
    bool? isMutating,
  }) {
    return KnowledgeState(
      status: status ?? this.status,
      entries: entries ?? this.entries,
      selectedEntryId:
          clearSelection ? null : (selectedEntryId ?? this.selectedEntryId),
      revisions: revisions ?? this.revisions,
      layerFilter: layerFilter ?? this.layerFilter,
      errorMessage: clearError ? null : (errorMessage ?? this.errorMessage),
      conflictMessage:
          clearConflict ? null : (conflictMessage ?? this.conflictMessage),
      statusMessage:
          clearStatusMessage ? null : (statusMessage ?? this.statusMessage),
      isMutating: isMutating ?? this.isMutating,
    );
  }
}

class KnowledgeController extends Notifier<KnowledgeState> {
  static const Uuid _uuid = Uuid();
  int _generation = 0;

  @override
  KnowledgeState build() {
    final activeAccountId = ref.watch(activeAccountIdProvider);
    final auth = ref.watch(authStateProvider);
    final buildGen = ++_generation;

    ref.listen<ConnectivityStatus>(connectivityStatusProvider, (prev, next) {
      if (!ref.mounted || _generation != buildGen) return;
      if (next == ConnectivityStatus.offline) {
        state = state.copyWith(status: HugoScreenStatus.offline);
      } else if (prev == ConnectivityStatus.offline &&
          next == ConnectivityStatus.online) {
        Future<void>.microtask(load);
      }
    });

    final initialOffline =
        ref.read(connectivityStatusProvider) == ConnectivityStatus.offline;
    if (auth.isSignedIn || activeAccountId.isEmpty) {
      Future<void>.microtask(load);
    }
    return KnowledgeState(
      status:
          initialOffline ? HugoScreenStatus.offline : HugoScreenStatus.loading,
    );
  }

  Future<void> load() async {
    final gen = _generation;
    final api = ref.read(knowledgeApiProvider);
    final connectivity = ref.read(connectivityStatusProvider);
    if (state.entries.isEmpty) {
      state = state.copyWith(
        status: HugoScreenStatus.loading,
        clearError: true,
        clearConflict: true,
      );
    }

    try {
      final resp = await api.listKnowledgeEntries(limit: 100);
      if (!ref.mounted || _generation != gen) return;
      final items = resp.data?.items ?? const <KnowledgeEntry>[];
      final nextStatus = connectivity == ConnectivityStatus.offline
          ? HugoScreenStatus.offline
          : (items.isEmpty ? HugoScreenStatus.empty : HugoScreenStatus.ready);
      final targetLayer = state.layerFilter.apiLayer;
      final visible = targetLayer == null
          ? items
          : items.where((e) => e.layer == targetLayer).toList(growable: false);
      final chosenId = visible.isNotEmpty
          ? (visible.any((e) => e.id == state.selectedEntryId)
              ? state.selectedEntryId
              : visible.first.id)
          : null;
      state = state.copyWith(
        status: nextStatus,
        entries: items,
        selectedEntryId: chosenId,
        clearSelection: chosenId == null,
        revisions: chosenId == null ? const <KnowledgeRevision>[] : state.revisions,
        clearError: true,
      );
      if (chosenId != null) {
        await loadRevisions(chosenId);
      }
    } catch (err) {
      if (!ref.mounted || _generation != gen) return;
      if (_isOfflineError(err)) {
        state = state.copyWith(
          status: HugoScreenStatus.offline,
          errorMessage: 'Offline — showing cached knowledge entries.',
        );
      } else {
        state = state.copyWith(
          status: HugoScreenStatus.error,
          errorMessage: _describeError(err),
        );
      }
    }
  }

  Future<void> loadRevisions(String entryId) async {
    final gen = _generation;
    final api = ref.read(knowledgeApiProvider);
    try {
      final resp = await api.listKnowledgeRevisions(entryId: entryId, limit: 50);
      if (!ref.mounted || _generation != gen) return;
      if (state.selectedEntryId != entryId) return;
      state = state.copyWith(
        revisions: resp.data?.items ?? const <KnowledgeRevision>[],
      );
    } catch (_) {
      // Non-fatal: entry remains readable even if revision history fails.
    }
  }

  void setLayerFilter(KnowledgeLayerFilter filter) {
    final target = filter.apiLayer;
    final matching = target == null
        ? state.entries
        : state.entries.where((e) => e.layer == target).toList(growable: false);
    final nextId = matching.isNotEmpty ? matching.first.id : null;
    state = state.copyWith(
      layerFilter: filter,
      selectedEntryId: nextId,
      clearSelection: nextId == null,
      revisions: const <KnowledgeRevision>[],
      clearConflict: true,
      clearStatusMessage: true,
      clearError: true,
    );
    if (nextId != null) {
      loadRevisions(nextId);
    }
  }

  void selectEntry(String entryId) {
    if (state.selectedEntryId == entryId) return;
    state = state.copyWith(
      selectedEntryId: entryId,
      revisions: const <KnowledgeRevision>[],
      clearConflict: true,
      clearStatusMessage: true,
      clearError: true,
    );
    loadRevisions(entryId);
  }

  Future<void> saveEntry({
    required KnowledgeEntry entry,
    required String title,
    required String content,
    String? summary,
  }) async {
    final gen = _generation;
    final api = ref.read(knowledgeApiProvider);
    state = state.copyWith(
      isMutating: true,
      clearConflict: true,
      clearStatusMessage: true,
      clearError: true,
    );
    try {
      final resp = await api.putKnowledgeEntry(
        idempotencyKey: _uuid.v4(),
        putKnowledgeEntryRequest: PutKnowledgeEntryRequest(
          entryId: entry.id,
          layer: entry.layer,
          scopeId: entry.scopeId,
          key: entry.key,
          title: title.trim().isEmpty ? entry.title : title.trim(),
          content: content,
          summary: summary ?? 'Updated from Flutter Knowledge Hub',
          baseRev: entry.rev,
        ),
      );
      if (!ref.mounted || _generation != gen) return;
      final updated = resp.data;
      if (updated != null) {
        _replaceEntry(
          updated,
          statusMessage: 'Saved ${updated.key} at rev ${updated.rev}',
        );
        await loadRevisions(updated.id);
      } else {
        state = state.copyWith(isMutating: false);
      }
    } catch (err) {
      if (!ref.mounted || _generation != gen) return;
      if (_isConflictError(err)) {
        state = state.copyWith(
          isMutating: false,
          conflictMessage:
              'Revision conflict (409): ${entry.key} changed from rev ${entry.rev}. Reload and review before saving again.',
        );
      } else {
        state = state.copyWith(
          isMutating: false,
          errorMessage: _describeError(err),
        );
      }
    }
  }

  Future<void> approveProposal(KnowledgeEntry entry) async {
    final gen = _generation;
    final api = ref.read(knowledgeApiProvider);
    state = state.copyWith(
      isMutating: true,
      clearConflict: true,
      clearStatusMessage: true,
      clearError: true,
    );
    try {
      final resp = await api.approveKnowledgeProposal(
        entryId: entry.id,
        idempotencyKey: _uuid.v4(),
        approveKnowledgeProposalRequest: ApproveKnowledgeProposalRequest(
          expectedRev: entry.rev,
        ),
      );
      if (!ref.mounted || _generation != gen) return;
      final updated = resp.data;
      if (updated != null) {
        _replaceEntry(
          updated,
          statusMessage: 'Approved proposal ${updated.key} (active)',
        );
        await loadRevisions(updated.id);
      } else {
        state = state.copyWith(isMutating: false);
      }
    } catch (err) {
      if (!ref.mounted || _generation != gen) return;
      state = state.copyWith(
        isMutating: false,
        conflictMessage: _isConflictError(err)
            ? 'Revision conflict (409) approving ${entry.key}.'
            : null,
        errorMessage: _isConflictError(err) ? null : _describeError(err),
      );
    }
  }

  Future<void> rejectProposal(KnowledgeEntry entry, {String? reason}) async {
    final gen = _generation;
    final api = ref.read(knowledgeApiProvider);
    state = state.copyWith(
      isMutating: true,
      clearConflict: true,
      clearStatusMessage: true,
      clearError: true,
    );
    try {
      final resp = await api.rejectKnowledgeProposal(
        entryId: entry.id,
        idempotencyKey: _uuid.v4(),
        rejectKnowledgeProposalRequest: RejectKnowledgeProposalRequest(
          expectedRev: entry.rev,
          reason: (reason == null || reason.trim().isEmpty)
              ? 'Rejected during governance review'
              : reason.trim(),
        ),
      );
      if (!ref.mounted || _generation != gen) return;
      final updated = resp.data;
      if (updated != null) {
        _replaceEntry(
          updated,
          statusMessage: 'Rejected proposal ${updated.key}',
        );
        await loadRevisions(updated.id);
      } else {
        state = state.copyWith(isMutating: false);
      }
    } catch (err) {
      if (!ref.mounted || _generation != gen) return;
      state = state.copyWith(
        isMutating: false,
        errorMessage: _describeError(err),
      );
    }
  }

  Future<void> promoteEntry(KnowledgeEntry entry) async {
    final gen = _generation;
    final api = ref.read(knowledgeApiProvider);
    state = state.copyWith(
      isMutating: true,
      clearConflict: true,
      clearStatusMessage: true,
      clearError: true,
    );
    try {
      final resp = await api.promoteKnowledgeEntry(
        entryId: entry.id,
        idempotencyKey: _uuid.v4(),
        promoteKnowledgeEntryRequest: PromoteKnowledgeEntryRequest(
          targetLayer: KnowledgeLayer.globalKnowledge,
        ),
      );
      if (!ref.mounted || _generation != gen) return;
      final promoted = resp.data;
      if (promoted != null) {
        final exists = state.entries.any((e) => e.id == promoted.id);
        final updatedList = exists
            ? state.entries
                .map((e) => e.id == promoted.id ? promoted : e)
                .toList(growable: false)
            : <KnowledgeEntry>[promoted, ...state.entries];
        final nextFilter =
            (state.layerFilter != KnowledgeLayerFilter.all &&
                    state.layerFilter.apiLayer != promoted.layer)
                ? KnowledgeLayerFilter.globalKnowledge
                : state.layerFilter;
        state = state.copyWith(
          entries: updatedList,
          layerFilter: nextFilter,
          selectedEntryId: promoted.id,
          revisions: const <KnowledgeRevision>[],
          statusMessage:
              'Promoted ${promoted.key} to global_knowledge (${promoted.status.value})',
          isMutating: false,
        );
        await loadRevisions(promoted.id);
      } else {
        state = state.copyWith(isMutating: false);
      }
    } catch (err) {
      if (!ref.mounted || _generation != gen) return;
      state = state.copyWith(
        isMutating: false,
        errorMessage: _describeError(err),
      );
    }
  }

  Future<void> undoRevision(
    KnowledgeEntry entry, {
    int? targetRev,
    String? revisionId,
  }) async {
    final gen = _generation;
    final api = ref.read(knowledgeApiProvider);
    state = state.copyWith(
      isMutating: true,
      clearConflict: true,
      clearStatusMessage: true,
      clearError: true,
    );
    final isRev1Archive =
        entry.rev <= 1 && targetRev == null && revisionId == null;
    try {
      final resp = await api.undoKnowledgeEntry(
        entryId: entry.id,
        idempotencyKey: _uuid.v4(),
        undoKnowledgeEntryRequest: isRev1Archive
            ? UndoKnowledgeEntryRequest(
                archiveOnRev1: true,
                expectedRev: entry.rev,
              )
            : UndoKnowledgeEntryRequest(
                targetRev: targetRev ?? (entry.rev - 1),
                revisionId: revisionId,
                expectedRev: entry.rev,
              ),
      );
      if (!ref.mounted || _generation != gen) return;
      final restored = resp.data;
      if (restored != null) {
        _replaceEntry(
          restored,
          statusMessage: isRev1Archive
              ? 'Archived ${restored.key} (rev 1)'
              : 'Restored ${restored.key} to rev ${restored.rev}',
        );
        await loadRevisions(restored.id);
      } else {
        state = state.copyWith(isMutating: false);
      }
    } catch (err) {
      if (!ref.mounted || _generation != gen) return;
      state = state.copyWith(
        isMutating: false,
        errorMessage: _describeError(err),
      );
    }
  }

  void _replaceEntry(KnowledgeEntry updated, {required String statusMessage}) {
    final nextList = state.entries
        .map((e) => e.id == updated.id ? updated : e)
        .toList(growable: false);
    final connectivity = ref.read(connectivityStatusProvider);
    state = state.copyWith(
      status: connectivity == ConnectivityStatus.offline
          ? HugoScreenStatus.offline
          : HugoScreenStatus.ready,
      entries: nextList,
      selectedEntryId: updated.id,
      statusMessage: statusMessage,
      isMutating: false,
      clearError: true,
    );
  }

  static bool _isConflictError(Object err) =>
      err is DioException && err.response?.statusCode == 409;

  static bool _isOfflineError(Object err) {
    if (err is SocketException) return true;
    if (err is DioException) {
      return err.type == DioExceptionType.connectionError ||
          err.type == DioExceptionType.connectionTimeout ||
          err.type == DioExceptionType.receiveTimeout ||
          err.error is SocketException;
    }
    return false;
  }

  static String _describeError(Object err) {
    if (err is DioException) {
      final code = err.response?.statusCode;
      if (code == 403) return 'Permission denied (403).';
      if (code == 404) return 'Knowledge entry not found (404).';
      return err.message ?? 'Request failed ($code).';
    }
    return err.toString();
  }
}

final knowledgeControllerProvider =
    NotifierProvider.autoDispose<KnowledgeController, KnowledgeState>(
  KnowledgeController.new,
);
