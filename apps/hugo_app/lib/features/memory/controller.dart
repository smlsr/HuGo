import 'dart:async';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/events.gen.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:meta/meta.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import '../../data/data.dart';
import '../../platform/build_info.dart';

/// Structured event name emitted by `FL-MEMORY`.
const String kMemoryLogEvent = 'fl.fl_memory';

/// Data-source contract backing `S18 Memory` (`/bots/:botId/memory`) across
/// Markdown memory files, shared memory, learning journal, and multi-layer
/// knowledge (`agent_knowledge`, `task_knowledge`, `global_knowledge`, CR-003).
abstract interface class MemoryDataSource {
  Future<Bot?> getBot(String botId);
  Future<Bot> setBotMemoryOn(
    String botId, {
    required bool memoryOn,
    String? idempotencyKey,
  });
  Future<List<MemoryFile>> listMemoryFiles(String botId);
  Future<MemoryFile> readMemoryFile(String botId, {String? path});
  Future<MemoryFile> writeMemoryFile(
    String botId, {
    required String path,
    required String content,
    required int baseRev,
    String? idempotencyKey,
  });
  Future<MemoryFile> undoMemoryChange(
    String botId, {
    required String journalId,
    String? idempotencyKey,
  });
  Future<List<MemoryJournalEntry>> listMemoryJournal(
    String botId, {
    String? path,
  });
  Future<MemoryFile?> getSharedMemory();
  Future<MemoryFile> putSharedMemory({
    required String content,
    required int baseRev,
    String? idempotencyKey,
  });
  Future<List<KnowledgeEntry>> listKnowledgeEntries({
    required KnowledgeLayer layer,
    String? scopeId,
  });
  Future<KnowledgeEntry> putKnowledgeEntry(
    PutKnowledgeEntryRequest request, {
    String? idempotencyKey,
  });
  Future<List<KnowledgeRevision>> listKnowledgeRevisions(String entryId);
  Future<KnowledgeEntry> undoKnowledgeEntry(
    String entryId, {
    required UndoKnowledgeEntryRequest request,
    String? idempotencyKey,
  });
}

class ApiMemoryDataSource implements MemoryDataSource {
  ApiMemoryDataSource(this._api);

  final HugoApi _api;

  @override
  Future<Bot?> getBot(String botId) async {
    try {
      final resp = await _api.getBotsApi().getBot(botId: botId);
      return resp.data;
    } on DioException catch (err) {
      final apiErr = HugoApiException.fromDio(err);
      if (apiErr.statusCode == 403 || apiErr.statusCode == 404) {
        return null;
      }
      throw apiErr;
    }
  }

  @override
  Future<Bot> setBotMemoryOn(
    String botId, {
    required bool memoryOn,
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _api.getBotsApi().updateBot(
            botId: botId,
            idempotencyKey: resolveIdempotencyKey(idempotencyKey),
            requestBody: <String, Object?>{'memory_on': memoryOn},
          );
      final bot = resp.data;
      if (bot == null) {
        throw const HugoApiException(message: 'Empty bot response');
      }
      return bot;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<List<MemoryFile>> listMemoryFiles(String botId) async {
    try {
      final resp = await _api.getMemoryApi().listMemoryFiles(botId: botId);
      return List<MemoryFile>.unmodifiable(
        resp.data?.items ?? const <MemoryFile>[],
      );
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<MemoryFile> readMemoryFile(String botId, {String? path}) async {
    try {
      final resp = await _api
          .getMemoryApi()
          .readMemoryFile(botId: botId, path: path);
      final file = resp.data;
      if (file == null) {
        throw const HugoApiException(message: 'Empty memory file response');
      }
      return file;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<MemoryFile> writeMemoryFile(
    String botId, {
    required String path,
    required String content,
    required int baseRev,
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _api.getMemoryApi().writeMemoryFile(
            botId: botId,
            idempotencyKey: resolveIdempotencyKey(idempotencyKey),
            requestBody: <String, Object?>{
              'path': path,
              'content': content,
              'base_rev': baseRev,
            },
          );
      final file = resp.data;
      if (file == null) {
        throw const HugoApiException(message: 'Empty memory write response');
      }
      return file;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<MemoryFile> undoMemoryChange(
    String botId, {
    required String journalId,
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _api.getMemoryApi().undoMemoryChange(
            botId: botId,
            idempotencyKey: resolveIdempotencyKey(idempotencyKey),
            requestBody: <String, Object?>{'journal_id': journalId},
          );
      final file = resp.data;
      if (file == null) {
        throw const HugoApiException(message: 'Empty memory undo response');
      }
      return file;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<List<MemoryJournalEntry>> listMemoryJournal(
    String botId, {
    String? path,
  }) async {
    try {
      final resp = await _api
          .getMemoryApi()
          .listMemoryJournal(botId: botId, path: path);
      return List<MemoryJournalEntry>.unmodifiable(
        resp.data?.items ?? const <MemoryJournalEntry>[],
      );
    } on DioException catch (err) {
      final apiErr = HugoApiException.fromDio(err);
      if (apiErr.statusCode == 403 || apiErr.statusCode == 404) {
        return const <MemoryJournalEntry>[];
      }
      throw apiErr;
    }
  }

  @override
  Future<MemoryFile?> getSharedMemory() async {
    try {
      final resp = await _api.getMemoryApi().getSharedMemory();
      return resp.data;
    } on DioException catch (err) {
      final apiErr = HugoApiException.fromDio(err);
      if (apiErr.statusCode == 403 || apiErr.statusCode == 404) {
        return null;
      }
      throw apiErr;
    }
  }

  @override
  Future<MemoryFile> putSharedMemory({
    required String content,
    required int baseRev,
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _api.getMemoryApi().putSharedMemory(
            idempotencyKey: resolveIdempotencyKey(idempotencyKey),
            requestBody: <String, Object?>{
              'path': 'shared/MEMORY.md',
              'content': content,
              'base_rev': baseRev,
            },
          );
      final file = resp.data;
      if (file == null) {
        throw const HugoApiException(message: 'Empty shared memory response');
      }
      return file;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<List<KnowledgeEntry>> listKnowledgeEntries({
    required KnowledgeLayer layer,
    String? scopeId,
  }) async {
    try {
      final resp = await _api.getKnowledgeApi().listKnowledgeEntries(
            layer: layer,
            scopeId: scopeId,
          );
      return List<KnowledgeEntry>.unmodifiable(
        resp.data?.items ?? const <KnowledgeEntry>[],
      );
    } on DioException catch (err) {
      final apiErr = HugoApiException.fromDio(err);
      if (apiErr.statusCode == 403 || apiErr.statusCode == 404) {
        return const <KnowledgeEntry>[];
      }
      throw apiErr;
    }
  }

  @override
  Future<KnowledgeEntry> putKnowledgeEntry(
    PutKnowledgeEntryRequest request, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _api.getKnowledgeApi().putKnowledgeEntry(
            putKnowledgeEntryRequest: request,
            idempotencyKey: resolveIdempotencyKey(idempotencyKey),
          );
      final entry = resp.data;
      if (entry == null) {
        throw const HugoApiException(message: 'Empty knowledge response');
      }
      return entry;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<List<KnowledgeRevision>> listKnowledgeRevisions(String entryId) async {
    try {
      final resp = await _api
          .getKnowledgeApi()
          .listKnowledgeRevisions(entryId: entryId);
      return List<KnowledgeRevision>.unmodifiable(
        resp.data?.items ?? const <KnowledgeRevision>[],
      );
    } on DioException catch (err) {
      final apiErr = HugoApiException.fromDio(err);
      if (apiErr.statusCode == 403 || apiErr.statusCode == 404) {
        return const <KnowledgeRevision>[];
      }
      throw apiErr;
    }
  }

  @override
  Future<KnowledgeEntry> undoKnowledgeEntry(
    String entryId, {
    required UndoKnowledgeEntryRequest request,
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _api.getKnowledgeApi().undoKnowledgeEntry(
            entryId: entryId,
            undoKnowledgeEntryRequest: request,
            idempotencyKey: resolveIdempotencyKey(idempotencyKey),
          );
      final entry = resp.data;
      if (entry == null) {
        throw const HugoApiException(message: 'Empty knowledge undo response');
      }
      return entry;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }
}

final memoryDataSourceProvider = Provider<MemoryDataSource>(
  (ref) => ApiMemoryDataSource(ref.watch(hugoApiProvider)),
);

/// Immutable view state for `S18 Memory` (`/bots/:botId/memory`).
@immutable
class MemoryState {
  const MemoryState({
    required this.botId,
    this.status = HugoScreenStatus.loading,
    this.activeLayer = KnowledgeLayer.agentKnowledge,
    this.memoryOn = true,
    this.botName,
    this.files = const <MemoryFile>[],
    this.selectedFilePath,
    this.knowledgeEntries = const <KnowledgeEntry>[],
    this.selectedKnowledgeId,
    this.memoryJournal = const <MemoryJournalEntry>[],
    this.knowledgeRevisions = const <KnowledgeRevision>[],
    this.journalOpen = false,
    this.draftContent = '',
    this.isSaving = false,
    this.isUndoing = false,
    this.isToggling = false,
    this.hasConflict = false,
    this.conflictMessage,
    this.errorMessage,
    this.errorStatusCode,
    this.bannerMessage,
    this.editorRevisionEpoch = 0,
  });

  final String botId;
  final HugoScreenStatus status;
  final KnowledgeLayer activeLayer;
  final bool memoryOn;
  final String? botName;
  final List<MemoryFile> files;
  final String? selectedFilePath;
  final List<KnowledgeEntry> knowledgeEntries;
  final String? selectedKnowledgeId;
  final List<MemoryJournalEntry> memoryJournal;
  final List<KnowledgeRevision> knowledgeRevisions;
  final bool journalOpen;
  final String draftContent;
  final bool isSaving;
  final bool isUndoing;
  final bool isToggling;
  final bool hasConflict;
  final String? conflictMessage;
  final String? errorMessage;
  final int? errorStatusCode;
  final String? bannerMessage;
  final int editorRevisionEpoch;

  bool get isAgentLayer => activeLayer == KnowledgeLayer.agentKnowledge;
  bool get isGlobalLayer => activeLayer == KnowledgeLayer.globalKnowledge;

  MemoryFile? get selectedFile {
    if (files.isEmpty) return null;
    final path = selectedFilePath;
    if (path != null) {
      for (final f in files) {
        if (f.path == path) return f;
      }
    }
    return files.first;
  }

  KnowledgeEntry? get selectedKnowledgeEntry {
    if (knowledgeEntries.isEmpty) return null;
    final id = selectedKnowledgeId;
    if (id != null) {
      for (final e in knowledgeEntries) {
        if (e.id == id) return e;
      }
    }
    return knowledgeEntries.first;
  }

  int get currentRev {
    if (isAgentLayer) {
      return selectedFile?.rev ?? 0;
    }
    return selectedKnowledgeEntry?.rev ?? 0;
  }

  bool get canUndoCurrent {
    if (isAgentLayer) {
      return memoryJournal.isNotEmpty;
    }
    return selectedKnowledgeEntry != null &&
        (selectedKnowledgeEntry!.rev > 1 || knowledgeRevisions.isNotEmpty);
  }

  MemoryState copyWith({
    HugoScreenStatus? status,
    KnowledgeLayer? activeLayer,
    bool? memoryOn,
    String? botName,
    List<MemoryFile>? files,
    String? selectedFilePath,
    bool clearSelectedFilePath = false,
    List<KnowledgeEntry>? knowledgeEntries,
    String? selectedKnowledgeId,
    bool clearSelectedKnowledgeId = false,
    List<MemoryJournalEntry>? memoryJournal,
    List<KnowledgeRevision>? knowledgeRevisions,
    bool? journalOpen,
    String? draftContent,
    bool? isSaving,
    bool? isUndoing,
    bool? isToggling,
    bool? hasConflict,
    String? conflictMessage,
    bool clearConflictMessage = false,
    String? errorMessage,
    bool clearErrorMessage = false,
    int? errorStatusCode,
    bool clearErrorStatusCode = false,
    String? bannerMessage,
    bool clearBannerMessage = false,
    int? editorRevisionEpoch,
  }) {
    return MemoryState(
      botId: botId,
      status: status ?? this.status,
      activeLayer: activeLayer ?? this.activeLayer,
      memoryOn: memoryOn ?? this.memoryOn,
      botName: botName ?? this.botName,
      files: files ?? this.files,
      selectedFilePath: clearSelectedFilePath
          ? null
          : (selectedFilePath ?? this.selectedFilePath),
      knowledgeEntries: knowledgeEntries ?? this.knowledgeEntries,
      selectedKnowledgeId: clearSelectedKnowledgeId
          ? null
          : (selectedKnowledgeId ?? this.selectedKnowledgeId),
      memoryJournal: memoryJournal ?? this.memoryJournal,
      knowledgeRevisions: knowledgeRevisions ?? this.knowledgeRevisions,
      journalOpen: journalOpen ?? this.journalOpen,
      draftContent: draftContent ?? this.draftContent,
      isSaving: isSaving ?? this.isSaving,
      isUndoing: isUndoing ?? this.isUndoing,
      isToggling: isToggling ?? this.isToggling,
      hasConflict: hasConflict ?? this.hasConflict,
      conflictMessage: clearConflictMessage
          ? null
          : (conflictMessage ?? this.conflictMessage),
      errorMessage:
          clearErrorMessage ? null : (errorMessage ?? this.errorMessage),
      errorStatusCode: clearErrorStatusCode
          ? null
          : (errorStatusCode ?? this.errorStatusCode),
      bannerMessage:
          clearBannerMessage ? null : (bannerMessage ?? this.bannerMessage),
      editorRevisionEpoch: editorRevisionEpoch ?? this.editorRevisionEpoch,
    );
  }
}

/// Riverpod controller for `FL-MEMORY` (`S18`, `/bots/:botId/memory`).
class MemoryController extends Notifier<MemoryState> {
  MemoryController(this.botId);

  final String botId;
  int _loadGeneration = 0;

  @override
  MemoryState build() {
    ref.listen<ConnectivityStatus>(
      connectivityStatusProvider,
      (ConnectivityStatus? prev, ConnectivityStatus next) {
        if (!ref.mounted) return;
        if (next == ConnectivityStatus.offline &&
            state.status == HugoScreenStatus.ready) {
          state = state.copyWith(status: HugoScreenStatus.offline);
        } else if (next == ConnectivityStatus.online &&
            state.status == HugoScreenStatus.offline) {
          state = state.copyWith(status: HugoScreenStatus.ready);
        }
      },
    );

    ref.listen<AsyncValue<HugoEvent>>(
      allEventsProvider,
      (AsyncValue<HugoEvent>? prev, AsyncValue<HugoEvent> next) {
        if (!ref.mounted) return;
        next.whenData(_handleLiveEvent);
      },
    );

    Future<void>.microtask(load);
    return MemoryState(botId: botId, status: HugoScreenStatus.loading);
  }

  void _emitLog({
    required String level,
    required String msg,
    required String outcome,
    String runId = '',
  }) {
    final buildInfo = ref.read(buildInfoProvider);
    final accountId = ref.read(authStateProvider).accountId;
    ref.read(hugoDataLoggerProvider).emit(
          HugoDataLogRecord(
            ts: DateTime.now().toUtc(),
            level: level,
            msg: msg,
            event: kMemoryLogEvent,
            service: HugoDataLogRecord.serviceName,
            version: buildInfo.version,
            commit: buildInfo.commit,
            traceId: '',
            spanId: '',
            accountId: accountId,
            botId: botId,
            runId: runId,
            outcome: outcome,
          ),
        );
  }

  void _handleLiveEvent(HugoEvent event) {
    if (event is MemoryChangedEvent &&
        (event.botId == null || event.botId == botId)) {
      final selected = state.selectedFile;
      if (selected != null &&
          selected.path == event.data.path &&
          event.data.rev > selected.rev) {
        state = state.copyWith(
          hasConflict: true,
          conflictMessage:
              'New revision (${event.data.rev}) written externally to ${event.data.path}. Reload latest to merge.',
        );
      }
      _emitLog(
        level: 'info',
        msg: 'memory changed event observed',
        outcome: 'memory_changed_event',
        runId: event.runId ?? '',
      );
    } else if (event is KnowledgeUpdatedEvent) {
      if (!state.isAgentLayer) {
        state = state.copyWith(
          bannerMessage: 'Knowledge layer updated — refresh to view latest.',
        );
      }
    }
  }

  Future<void> load() async {
    final gen = ++_loadGeneration;
    final previousFiles = state.files;
    final previousEntries = state.knowledgeEntries;

    if (previousFiles.isEmpty && previousEntries.isEmpty) {
      state = state.copyWith(
        status: HugoScreenStatus.loading,
        clearErrorMessage: true,
        clearErrorStatusCode: true,
      );
    }

    if (ref.read(connectivityStatusProvider) == ConnectivityStatus.offline) {
      state = state.copyWith(status: HugoScreenStatus.offline);
      return;
    }

    final dataSource = ref.read(memoryDataSourceProvider);
    try {
      final botFuture = dataSource.getBot(botId);
      final filesFuture = dataSource.listMemoryFiles(botId);
      final sharedFuture = dataSource.getSharedMemory();
      final journalFuture = dataSource.listMemoryJournal(botId);
      final knowledgeFuture = dataSource.listKnowledgeEntries(
        layer: state.activeLayer,
        scopeId: state.activeLayer == KnowledgeLayer.agentKnowledge
            ? botId
            : null,
      );

      final results = await Future.wait<Object?>(<Future<Object?>>[
        botFuture,
        filesFuture,
        sharedFuture,
        journalFuture,
        knowledgeFuture,
      ]);
      if (!ref.mounted || gen != _loadGeneration) return;

      final bot = results[0] as Bot?;
      final botFiles = results[1]! as List<MemoryFile>;
      final shared = results[2] as MemoryFile?;
      final journal = results[3]! as List<MemoryJournalEntry>;
      final entries = results[4]! as List<KnowledgeEntry>;

      final allFiles = <MemoryFile>[
        ...botFiles,
        if (shared != null &&
            !botFiles.any((MemoryFile f) => f.path == shared.path))
          shared,
      ];

      final selectedPath = _resolveFilePath(allFiles, state.selectedFilePath);
      final selectedFile = selectedPath == null
          ? null
          : allFiles.firstWhere((MemoryFile f) => f.path == selectedPath);
      final selectedKnowledgeId =
          _resolveKnowledgeId(entries, state.selectedKnowledgeId);
      final selectedEntry = selectedKnowledgeId == null
          ? null
          : entries.firstWhere((KnowledgeEntry e) => e.id == selectedKnowledgeId);

      List<KnowledgeRevision> revisions = const <KnowledgeRevision>[];
      if (selectedEntry != null) {
        revisions = await dataSource.listKnowledgeRevisions(selectedEntry.id);
        if (!ref.mounted || gen != _loadGeneration) return;
      }

      final isEmpty = state.isAgentLayer ? allFiles.isEmpty : entries.isEmpty;
      final draft = state.isAgentLayer
          ? (selectedFile?.content ?? '')
          : (selectedEntry?.content ?? '');

      state = state.copyWith(
        status: isEmpty ? HugoScreenStatus.empty : HugoScreenStatus.ready,
        memoryOn: bot?.memoryOn ?? state.memoryOn,
        botName: bot?.name ?? botId,
        files: allFiles,
        selectedFilePath: selectedPath,
        clearSelectedFilePath: selectedPath == null,
        knowledgeEntries: entries,
        selectedKnowledgeId: selectedKnowledgeId,
        clearSelectedKnowledgeId: selectedKnowledgeId == null,
        memoryJournal: journal,
        knowledgeRevisions: revisions,
        draftContent: draft,
        hasConflict: false,
        clearConflictMessage: true,
        clearErrorMessage: true,
        clearErrorStatusCode: true,
        editorRevisionEpoch: state.editorRevisionEpoch + 1,
      );
      _emitLog(
        level: 'info',
        msg: 'memory loaded',
        outcome: isEmpty ? 'memory_empty' : 'memory_ready',
      );
    } on HugoApiException catch (err) {
      if (!ref.mounted || gen != _loadGeneration) return;
      if (err.isOffline) {
        ref
            .read(connectivityStatusProvider.notifier)
            .setStatus(ConnectivityStatus.offline);
        state = state.copyWith(
          status: HugoScreenStatus.offline,
          errorMessage: err.message,
        );
        _emitLog(
          level: 'warn',
          msg: 'memory offline fallback',
          outcome: 'memory_offline',
        );
        return;
      }

      final message = err.statusCode == 403
          ? 'Access denied (403) — you do not have permission to read memory.'
          : err.message;
      state = state.copyWith(
        status: HugoScreenStatus.error,
        errorMessage: message,
        errorStatusCode: err.statusCode,
      );
      _emitLog(
        level: 'warn',
        msg: 'memory load failed',
        outcome: 'memory_error_${err.statusCode ?? 'unknown'}',
      );
    } catch (_) {
      if (!ref.mounted || gen != _loadGeneration) return;
      state = state.copyWith(
        status: HugoScreenStatus.error,
        errorMessage: 'Unable to load bot memory.',
      );
    }
  }

  Future<void> selectLayer(KnowledgeLayer layer) async {
    if (state.activeLayer == layer) return;
    final gen = ++_loadGeneration;
    state = state.copyWith(
      activeLayer: layer,
      hasConflict: false,
      clearConflictMessage: true,
      clearBannerMessage: true,
    );

    if (layer == KnowledgeLayer.agentKnowledge) {
      final selectedFile = state.selectedFile;
      state = state.copyWith(
        status: state.files.isEmpty
            ? HugoScreenStatus.empty
            : HugoScreenStatus.ready,
        draftContent: selectedFile?.content ?? '',
        editorRevisionEpoch: state.editorRevisionEpoch + 1,
      );
      _emitLog(
        level: 'info',
        msg: 'switched memory layer',
        outcome: 'memory_layer_${layer.value}',
      );
      return;
    }

    try {
      final dataSource = ref.read(memoryDataSourceProvider);
      final entries = await dataSource.listKnowledgeEntries(layer: layer);
      if (!ref.mounted || gen != _loadGeneration) return;
      final first = entries.isEmpty ? null : entries.first;
      final revisions = first == null
          ? const <KnowledgeRevision>[]
          : await dataSource.listKnowledgeRevisions(first.id);
      if (!ref.mounted || gen != _loadGeneration) return;

      state = state.copyWith(
        status:
            entries.isEmpty ? HugoScreenStatus.empty : HugoScreenStatus.ready,
        knowledgeEntries: entries,
        selectedKnowledgeId: first?.id,
        clearSelectedKnowledgeId: first == null,
        knowledgeRevisions: revisions,
        draftContent: first?.content ?? '',
        editorRevisionEpoch: state.editorRevisionEpoch + 1,
      );
      _emitLog(
        level: 'info',
        msg: 'switched memory layer',
        outcome: 'memory_layer_${layer.value}',
      );
    } on HugoApiException catch (err) {
      if (!ref.mounted || gen != _loadGeneration) return;
      state = state.copyWith(
        status: err.isOffline ? HugoScreenStatus.offline : HugoScreenStatus.error,
        errorMessage: err.message,
      );
    }
  }

  void selectFile(String path) {
    final file = state.files.firstWhere(
      (MemoryFile f) => f.path == path,
      orElse: () => state.files.first,
    );
    state = state.copyWith(
      selectedFilePath: file.path,
      draftContent: file.content,
      hasConflict: false,
      clearConflictMessage: true,
      clearBannerMessage: true,
      editorRevisionEpoch: state.editorRevisionEpoch + 1,
    );
  }

  Future<void> selectKnowledgeEntry(String entryId) async {
    final entry = state.knowledgeEntries.firstWhere(
      (KnowledgeEntry e) => e.id == entryId,
      orElse: () => state.knowledgeEntries.first,
    );
    state = state.copyWith(
      selectedKnowledgeId: entry.id,
      draftContent: entry.content,
      hasConflict: false,
      clearConflictMessage: true,
      clearBannerMessage: true,
      editorRevisionEpoch: state.editorRevisionEpoch + 1,
    );
    try {
      final revs = await ref
          .read(memoryDataSourceProvider)
          .listKnowledgeRevisions(entry.id);
      if (!ref.mounted) return;
      state = state.copyWith(knowledgeRevisions: revs);
    } on HugoApiException {
      // Non-fatal while switching selected knowledge entry.
    }
  }

  void updateDraft(String content) {
    state = state.copyWith(draftContent: content);
  }

  Future<void> toggleJournal() async {
    final nextOpen = !state.journalOpen;
    state = state.copyWith(journalOpen: nextOpen);
    if (!nextOpen) return;

    final dataSource = ref.read(memoryDataSourceProvider);
    try {
      if (state.isAgentLayer) {
        final journal = await dataSource.listMemoryJournal(
          botId,
          path: state.selectedFile?.path,
        );
        if (!ref.mounted) return;
        state = state.copyWith(memoryJournal: journal);
      } else if (state.selectedKnowledgeEntry != null) {
        final revisions = await dataSource
            .listKnowledgeRevisions(state.selectedKnowledgeEntry!.id);
        if (!ref.mounted) return;
        state = state.copyWith(knowledgeRevisions: revisions);
      }
      _emitLog(
        level: 'info',
        msg: 'learning changelog opened',
        outcome: 'memory_journal_opened',
      );
    } on HugoApiException catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(bannerMessage: err.message);
    }
  }

  Future<void> toggleMemoryEnabled(bool nextValue) async {
    if (state.isToggling) return;
    state = state.copyWith(
      isToggling: true,
      clearBannerMessage: true,
    );
    try {
      final updated = await ref
          .read(memoryDataSourceProvider)
          .setBotMemoryOn(botId, memoryOn: nextValue);
      if (!ref.mounted) return;
      final effective = updated.memoryOn ?? nextValue;
      state = state.copyWith(
        isToggling: false,
        memoryOn: effective,
        bannerMessage: effective ? 'Bot memory enabled.' : 'Bot memory paused.',
      );
      _emitLog(
        level: 'info',
        msg: 'bot memory toggle saved',
        outcome: effective ? 'memory_toggle_on' : 'memory_toggle_off',
      );
    } on HugoApiException catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        isToggling: false,
        status: err.isOffline ? HugoScreenStatus.offline : state.status,
        bannerMessage: err.statusCode == 403
            ? 'Permission denied (403) while updating memory toggle.'
            : err.message,
      );
    }
  }

  Future<bool> saveDraft({
    required bool hasGlobalAdmin,
  }) async {
    if (state.isSaving) return false;
    if (state.isGlobalLayer && !hasGlobalAdmin) {
      state = state.copyWith(
        bannerMessage:
            'Direct edits to Global knowledge require knowledge:admin permission.',
      );
      _emitLog(
        level: 'warn',
        msg: 'global knowledge direct edit denied by permissions',
        outcome: 'memory_global_edit_denied',
      );
      return false;
    }

    state = state.copyWith(
      isSaving: true,
      hasConflict: false,
      clearConflictMessage: true,
      clearBannerMessage: true,
    );

    final dataSource = ref.read(memoryDataSourceProvider);
    try {
      if (state.isAgentLayer) {
        final target = state.selectedFile;
        if (target == null) {
          state = state.copyWith(isSaving: false);
          return false;
        }
        final MemoryFile saved;
        if (target.path.startsWith('shared/')) {
          saved = await dataSource.putSharedMemory(
            content: state.draftContent,
            baseRev: target.rev,
          );
        } else {
          saved = await dataSource.writeMemoryFile(
            botId,
            path: target.path,
            content: state.draftContent,
            baseRev: target.rev,
          );
        }
        if (!ref.mounted) return false;

        final updatedFiles = state.files
            .map((MemoryFile f) => f.path == saved.path ? saved : f)
            .toList(growable: false);
        final refreshedJournal =
            await dataSource.listMemoryJournal(botId, path: saved.path);
        if (!ref.mounted) return false;

        state = state.copyWith(
          isSaving: false,
          files: updatedFiles,
          selectedFilePath: saved.path,
          memoryJournal: refreshedJournal.isNotEmpty
              ? refreshedJournal
              : state.memoryJournal,
          draftContent: saved.content,
          editorRevisionEpoch: state.editorRevisionEpoch + 1,
          bannerMessage: 'Saved revision ${saved.rev}.',
        );
        _emitLog(
          level: 'info',
          msg: 'memory file saved',
          outcome: 'memory_save_ok',
        );
        return true;
      } else {
        final target = state.selectedKnowledgeEntry;
        if (target == null) {
          state = state.copyWith(isSaving: false);
          return false;
        }
        final saved = await dataSource.putKnowledgeEntry(
          PutKnowledgeEntryRequest(
            entryId: target.id,
            layer: state.activeLayer,
            scopeId: target.scopeId,
            key: target.key,
            title: target.title,
            content: state.draftContent,
            summary: 'Updated from memory editor',
            baseRev: target.rev,
            botId: botId,
          ),
        );
        if (!ref.mounted) return false;
        final updatedEntries = state.knowledgeEntries
            .map((KnowledgeEntry e) => e.id == saved.id ? saved : e)
            .toList(growable: false);
        final revisions = await dataSource.listKnowledgeRevisions(saved.id);
        if (!ref.mounted) return false;

        state = state.copyWith(
          isSaving: false,
          knowledgeEntries: updatedEntries,
          selectedKnowledgeId: saved.id,
          knowledgeRevisions: revisions,
          draftContent: saved.content,
          editorRevisionEpoch: state.editorRevisionEpoch + 1,
          bannerMessage: 'Saved ${state.activeLayer.value} revision ${saved.rev}.',
        );
        _emitLog(
          level: 'info',
          msg: 'knowledge entry saved',
          outcome: 'knowledge_save_ok',
        );
        return true;
      }
    } on HugoApiException catch (err) {
      if (!ref.mounted) return false;
      if (err.statusCode == 409 || err.code == 'conflict') {
        state = state.copyWith(
          isSaving: false,
          hasConflict: true,
          conflictMessage:
              'Conflict (409) — the bot or another editor wrote a newer revision while you were editing. Reload latest before saving.',
        );
        _emitLog(
          level: 'warn',
          msg: 'memory save conflict detected',
          outcome: 'memory_save_conflict',
        );
        return false;
      }
      state = state.copyWith(
        isSaving: false,
        status: err.isOffline ? HugoScreenStatus.offline : state.status,
        bannerMessage: err.statusCode == 403
            ? 'Permission denied (403) while saving memory.'
            : err.message,
      );
      return false;
    }
  }

  Future<bool> undoLatest({String? journalId}) async {
    if (state.isUndoing) return false;
    state = state.copyWith(
      isUndoing: true,
      hasConflict: false,
      clearConflictMessage: true,
      clearBannerMessage: true,
    );

    final dataSource = ref.read(memoryDataSourceProvider);
    try {
      if (state.isAgentLayer) {
        final targetJournalId = journalId ??
            (state.memoryJournal.isNotEmpty
                ? state.memoryJournal.last.id
                : null);
        if (targetJournalId == null) {
          state = state.copyWith(
            isUndoing: false,
            bannerMessage: 'No prior revision available to undo.',
          );
          return false;
        }
        final restored = await dataSource.undoMemoryChange(
          botId,
          journalId: targetJournalId,
        );
        if (!ref.mounted) return false;
        final updatedFiles = state.files
            .map((MemoryFile f) => f.path == restored.path ? restored : f)
            .toList(growable: false);
        state = state.copyWith(
          isUndoing: false,
          files: updatedFiles,
          selectedFilePath: restored.path,
          draftContent: restored.content,
          editorRevisionEpoch: state.editorRevisionEpoch + 1,
          bannerMessage:
              'Previous content restored (revision ${restored.rev}).',
        );
        _emitLog(
          level: 'info',
          msg: 'memory revision undone',
          outcome: 'memory_undo_ok',
        );
        return true;
      } else {
        final entry = state.selectedKnowledgeEntry;
        if (entry == null) {
          state = state.copyWith(isUndoing: false);
          return false;
        }
        final restored = await dataSource.undoKnowledgeEntry(
          entry.id,
          request: UndoKnowledgeEntryRequest(
            revisionId: journalId,
            expectedRev: entry.rev,
          ),
        );
        if (!ref.mounted) return false;
        final updatedEntries = state.knowledgeEntries
            .map((KnowledgeEntry e) => e.id == restored.id ? restored : e)
            .toList(growable: false);
        state = state.copyWith(
          isUndoing: false,
          knowledgeEntries: updatedEntries,
          selectedKnowledgeId: restored.id,
          draftContent: restored.content,
          editorRevisionEpoch: state.editorRevisionEpoch + 1,
          bannerMessage:
              'Previous content restored (revision ${restored.rev}).',
        );
        _emitLog(
          level: 'info',
          msg: 'knowledge revision undone',
          outcome: 'knowledge_undo_ok',
        );
        return true;
      }
    } on HugoApiException catch (err) {
      if (!ref.mounted) return false;
      state = state.copyWith(
        isUndoing: false,
        status: err.isOffline ? HugoScreenStatus.offline : state.status,
        bannerMessage: err.statusCode == 403
            ? 'Permission denied (403) while undoing memory change.'
            : err.message,
      );
      return false;
    }
  }

  static String? _resolveFilePath(List<MemoryFile> files, String? current) {
    if (files.isEmpty) return null;
    if (current != null && files.any((MemoryFile f) => f.path == current)) {
      return current;
    }
    return files.first.path;
  }

  static String? _resolveKnowledgeId(
    List<KnowledgeEntry> entries,
    String? current,
  ) {
    if (entries.isEmpty) return null;
    if (current != null && entries.any((KnowledgeEntry e) => e.id == current)) {
      return current;
    }
    return entries.first.id;
  }
}

final memoryControllerProvider = NotifierProvider.autoDispose
    .family<MemoryController, MemoryState, String>(
  MemoryController.new,
);
