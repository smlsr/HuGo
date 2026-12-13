import 'dart:io';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/events.gen.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:meta/meta.dart';
import 'package:uuid/uuid.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import '../../data/api_provider.dart';
import '../../data/repos/repo_result.dart';
import '../../realtime/event_stream.dart';

/// Generated [ResearchApi] client sourced from [hugoApiProvider].
final researchApiProvider = Provider<ResearchApi>((ref) {
  return ref.watch(hugoApiProvider).getResearchApi();
});

@immutable
class ResearchState {
  const ResearchState({
    this.status = HugoScreenStatus.loading,
    this.bundles = const <ResearchBundle>[],
    this.selectedBotId,
    this.selectedBundleId,
    this.detail,
    this.lastExportFormat,
    this.lastExportContent,
    this.statusMessage,
    this.errorMessage,
    this.isMutating = false,
  });

  final HugoScreenStatus status;
  final List<ResearchBundle> bundles;
  final String? selectedBotId;
  final String? selectedBundleId;
  final ResearchBundleDetail? detail;
  final ResearchArtifactFormat? lastExportFormat;
  final String? lastExportContent;
  final String? statusMessage;
  final String? errorMessage;
  final bool isMutating;

  ResearchBundle? get selectedBundle {
    if (bundles.isEmpty) return null;
    if (selectedBundleId != null) {
      for (final b in bundles) {
        if (b.id == selectedBundleId) return b;
      }
    }
    return bundles.first;
  }

  ResearchState copyWith({
    HugoScreenStatus? status,
    List<ResearchBundle>? bundles,
    String? selectedBotId,
    bool clearSelectedBotId = false,
    String? selectedBundleId,
    bool clearSelection = false,
    ResearchBundleDetail? detail,
    bool clearDetail = false,
    ResearchArtifactFormat? lastExportFormat,
    String? lastExportContent,
    bool clearExport = false,
    String? statusMessage,
    bool clearStatusMessage = false,
    String? errorMessage,
    bool clearError = false,
    bool? isMutating,
  }) {
    return ResearchState(
      status: status ?? this.status,
      bundles: bundles ?? this.bundles,
      selectedBotId: clearSelectedBotId
          ? null
          : (selectedBotId ?? this.selectedBotId),
      selectedBundleId:
          clearSelection ? null : (selectedBundleId ?? this.selectedBundleId),
      detail: clearDetail ? null : (detail ?? this.detail),
      lastExportFormat:
          clearExport ? null : (lastExportFormat ?? this.lastExportFormat),
      lastExportContent:
          clearExport ? null : (lastExportContent ?? this.lastExportContent),
      statusMessage:
          clearStatusMessage ? null : (statusMessage ?? this.statusMessage),
      errorMessage: clearError ? null : (errorMessage ?? this.errorMessage),
      isMutating: isMutating ?? this.isMutating,
    );
  }
}

class ResearchController extends Notifier<ResearchState> {
  static const Uuid _uuid = Uuid();
  int _generation = 0;

  @override
  ResearchState build() {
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

    ref.listen<AsyncValue<HugoEvent>>(allEventsProvider, (_, next) {
      if (!ref.mounted || _generation != buildGen) return;
      final event = next.asData?.value;
      if (event is ResearchBundleUpdatedEvent) {
        applyBundleUpdatedEvent(event);
      }
    });

    final initialOffline =
        ref.read(connectivityStatusProvider) == ConnectivityStatus.offline;
    if (auth.isSignedIn || activeAccountId.isEmpty) {
      Future<void>.microtask(load);
    }
    return ResearchState(
      status:
          initialOffline ? HugoScreenStatus.offline : HugoScreenStatus.loading,
    );
  }

  Future<void> load() async {
    final gen = _generation;
    final api = ref.read(researchApiProvider);
    final connectivity = ref.read(connectivityStatusProvider);
    if (state.bundles.isEmpty) {
      state = state.copyWith(status: HugoScreenStatus.loading, clearError: true);
    }
    try {
      final resp = await api.listResearchBundles(limit: 50);
      if (!ref.mounted || _generation != gen) return;
      final items = resp.data?.items ?? const <ResearchBundle>[];
      final nextStatus = connectivity == ConnectivityStatus.offline
          ? HugoScreenStatus.offline
          : (items.isEmpty ? HugoScreenStatus.empty : HugoScreenStatus.ready);
      final chosenId = items.isNotEmpty
          ? (items.any((b) => b.id == state.selectedBundleId)
              ? state.selectedBundleId
              : items.first.id)
          : null;
      state = state.copyWith(
        status: nextStatus,
        bundles: items,
        selectedBundleId: chosenId,
        clearSelection: chosenId == null,
        clearError: true,
      );
      if (chosenId != null) {
        await loadDetail(chosenId);
      }
    } catch (err) {
      if (!ref.mounted || _generation != gen) return;
      if (_isOfflineError(err)) {
        state = state.copyWith(
          status: HugoScreenStatus.offline,
          errorMessage: 'Offline — showing cached research bundles.',
        );
      } else {
        state = state.copyWith(
          status: HugoScreenStatus.error,
          errorMessage: _describeError(err),
        );
      }
    }
  }

  void setSelectedBotId(String? botId) {
    state = state.copyWith(
      selectedBotId: botId,
      clearSelectedBotId: botId == null || botId.trim().isEmpty,
      clearError: true,
    );
  }

  Future<void> loadDetail(String bundleId) async {
    final gen = _generation;
    final api = ref.read(researchApiProvider);
    state = state.copyWith(
      selectedBundleId: bundleId,
      clearExport: true,
      clearStatusMessage: true,
      clearError: true,
    );
    try {
      final resp = await api.getResearchBundle(id: bundleId);
      if (!ref.mounted || _generation != gen) return;
      if (state.selectedBundleId != bundleId) return;
      if (resp.data != null) {
        state = state.copyWith(detail: resp.data);
      }
    } catch (err) {
      if (!ref.mounted || _generation != gen) return;
      state = state.copyWith(errorMessage: _describeError(err));
    }
  }

  Future<bool> createBundle({
    String? botId,
    required String title,
    required String query,
    ResearchArtifactFormat artifactFormat = ResearchArtifactFormat.md,
  }) async {
    if (title.trim().isEmpty || query.trim().isEmpty) return false;
    final resolvedBotId = (botId ?? state.selectedBotId)?.trim();
    if (resolvedBotId == null || resolvedBotId.isEmpty) {
      state = state.copyWith(
        errorMessage: 'Select a target bot before launching a research bundle.',
      );
      return false;
    }

    final gen = _generation;
    final api = ref.read(researchApiProvider);
    state = state.copyWith(
      isMutating: true,
      clearError: true,
      clearStatusMessage: true,
    );
    try {
      final resp = await api.createResearchBundle(
        idempotencyKey: _uuid.v4(),
        createResearchBundleRequest: CreateResearchBundleRequest(
          botId: resolvedBotId,
          title: title.trim(),
          query: query.trim(),
          artifactFormat: artifactFormat,
        ),
      );
      if (!ref.mounted || _generation != gen) return false;
      final created = resp.data;
      if (created != null) {
        final summary = ResearchBundle(
          id: created.id,
          botId: created.botId,
          conversationId: created.conversationId,
          runId: created.runId,
          title: created.title,
          query: created.query,
          status: created.status,
          subQuestions: created.subQuestions,
          contradictions: created.contradictions,
          artifactBlobSha: created.artifactBlobSha,
          artifactFormat: created.artifactFormat,
          storageTier: created.storageTier,
          sourceCount: created.sourceCount ?? created.sources.length,
          noteCount: created.noteCount ?? created.notes.length,
          createdAt: created.createdAt,
          updatedAt: created.updatedAt,
        );
        state = state.copyWith(
          status: HugoScreenStatus.ready,
          bundles: <ResearchBundle>[summary, ...state.bundles],
          selectedBundleId: created.id,
          detail: created,
          statusMessage: 'Launched Research Mode bundle "${created.title}"',
          isMutating: false,
        );
        return true;
      }
      state = state.copyWith(isMutating: false);
      return false;
    } catch (err) {
      if (!ref.mounted || _generation != gen) return false;
      state = state.copyWith(
        isMutating: false,
        errorMessage: _describeError(err),
      );
      return false;
    }
  }

  Future<void> cancelBundle(String bundleId) async {
    final gen = _generation;
    final api = ref.read(researchApiProvider);
    state = state.copyWith(
      isMutating: true,
      clearStatusMessage: true,
      clearError: true,
    );
    try {
      final resp = await api.cancelResearchBundle(
        id: bundleId,
        idempotencyKey: _uuid.v4(),
      );
      if (!ref.mounted || _generation != gen) return;
      final cancelled = resp.data;
      if (cancelled != null) {
        final nextBundles = state.bundles
            .map((b) => b.id == cancelled.id ? cancelled : b)
            .toList(growable: false);
        final nextDetail = state.detail?.id == cancelled.id
            ? state.detail!.copyWith(status: cancelled.status)
            : state.detail;
        state = state.copyWith(
          bundles: nextBundles,
          detail: nextDetail,
          statusMessage:
              'Cancelled research run "${cancelled.title}" (${cancelled.status.value})',
          isMutating: false,
        );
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

  Future<void> exportArtifact(
    String bundleId,
    ResearchArtifactFormat format,
  ) async {
    final gen = _generation;
    final api = ref.read(researchApiProvider);
    state = state.copyWith(
      isMutating: true,
      clearStatusMessage: true,
      clearError: true,
    );
    try {
      final resp = await api.exportResearchArtifact(
        id: bundleId,
        format: format,
        redirect: false,
      );
      if (!ref.mounted || _generation != gen) return;
      state = state.copyWith(
        lastExportFormat: format,
        lastExportContent: resp.data ?? '',
        statusMessage:
            'Exported ${format.value.toUpperCase()} deliverable (${(resp.data ?? '').length} bytes)',
        isMutating: false,
      );
    } catch (err) {
      if (!ref.mounted || _generation != gen) return;
      state = state.copyWith(
        isMutating: false,
        errorMessage: _describeError(err),
      );
    }
  }

  /// Applies a live `research.bundle.updated` event to the in-memory bundle
  /// list and selected detail view.
  void applyBundleUpdatedEvent(ResearchBundleUpdatedEvent event) {
    final data = event.data;
    final parsedStatus = ResearchStatus.values.firstWhere(
      (s) => s.value == data.status,
      orElse: () => ResearchStatus.gathering,
    );
    final updatedList = state.bundles.map((b) {
      if (b.id != data.bundleId) return b;
      return b.copyWith(
        status: parsedStatus,
        sourceCount: data.sourcesCount,
        noteCount: data.notesCount,
        updatedAt: event.at,
      );
    }).toList(growable: false);
    final updatedDetail = state.detail?.id == data.bundleId
        ? state.detail!.copyWith(
            status: parsedStatus,
            sourceCount: data.sourcesCount,
            noteCount: data.notesCount,
            updatedAt: event.at,
          )
        : state.detail;
    state = state.copyWith(
      bundles: updatedList,
      detail: updatedDetail,
      statusMessage:
          'Live update: bundle ${data.bundleId} is now ${parsedStatus.value}',
    );
  }

  static bool _isOfflineError(Object err) {
    if (err is SocketException) return true;
    if (err is DioException) {
      return err.type == DioExceptionType.connectionError ||
          err.type == DioExceptionType.connectionTimeout ||
          err.error is SocketException;
    }
    return false;
  }

  static String _describeError(Object err) {
    if (err is DioException) {
      return err.message ?? 'Research API error (${err.response?.statusCode})';
    }
    return err.toString();
  }
}

final researchControllerProvider =
    NotifierProvider.autoDispose<ResearchController, ResearchState>(
  ResearchController.new,
);
