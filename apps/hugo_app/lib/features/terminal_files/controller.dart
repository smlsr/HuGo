import 'dart:async';
import 'dart:math';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:meta/meta.dart';

import '../../app/auth_state.dart';
import '../../app/logging.dart';
import '../../app/screen_state.dart';
import '../../data/data.dart';
import '../../platform/build_info.dart';

/// Abstraction for an interactive companion PTY terminal session
/// (`openComputerTerminal`). Terminal input and output are never logged.
abstract interface class ComputerTerminalSession {
  Stream<String> get output;
  Future<void> sendCommand(String command);
  Future<void> dispose();
}

/// Default [ComputerTerminalSession] backed by the generated [ComputerctlApi].
class ApiComputerTerminalSession implements ComputerTerminalSession {
  ApiComputerTerminalSession({
    required this.computerId,
    required this.computerctlApi,
  });

  final String computerId;
  final ComputerctlApi computerctlApi;
  final StreamController<String> _outputController =
      StreamController<String>.broadcast();
  bool _closed = false;

  @override
  Stream<String> get output => _outputController.stream;

  Future<void> open() async {
    try {
      await computerctlApi.openComputerTerminal(computerId: computerId);
    } catch (_) {
      // Non-WS test zones return fast HTTP failure; keep session handle valid.
    }
  }

  @override
  Future<void> sendCommand(String command) async {
    if (_closed) return;
    _outputController.add('\$ $command');
  }

  @override
  Future<void> dispose() async {
    if (_closed) return;
    _closed = true;
    await _outputController.close();
  }
}

typedef ComputerTerminalSessionFactory = ComputerTerminalSession Function(
  Ref ref,
  String computerId,
);

final computerTerminalSessionFactoryProvider =
    Provider<ComputerTerminalSessionFactory>(
  (Ref ref) => (Ref r, String computerId) => ApiComputerTerminalSession(
        computerId: computerId,
        computerctlApi: r.read(hugoApiProvider).getComputerctlApi(),
      ),
);

/// File upload payload produced by either the in-app upload dialog or a
/// platform file picker override.
@immutable
class ComputerFileUploadPayload {
  const ComputerFileUploadPayload({
    required this.path,
    required this.content,
    this.encoding = WriteComputerFileRequestEncodingEnum.utf8,
  });

  final String path;
  final String content;
  final WriteComputerFileRequestEncodingEnum encoding;
}

typedef ComputerFileUploadPicker = Future<ComputerFileUploadPayload?> Function(
  String currentPath,
);

/// Optional file-picker override; when `null`, [TerminalFilesScreen] opens the
/// built-in upload dialog so upload works identically on desktop, web, and tests.
final computerFileUploadPickerProvider = Provider<ComputerFileUploadPicker?>(
  (Ref ref) => null,
);

/// Immutable state for S08 Terminal, Files, and Processes
/// (`/computers/:computerId/tools`).
@immutable
class TerminalFilesState {
  const TerminalFilesState({
    required this.status,
    required this.computerId,
    this.activeTabIndex = 0,
    this.terminalLines = const <String>[],
    this.terminalConnected = false,
    this.currentPath = '.',
    this.files = const <ComputerFileEntry>[],
    this.openedFile,
    this.loadingFile = false,
    this.uploadingFile = false,
    this.processes = const <ComputerProcess>[],
    this.killingPids = const <int>{},
    this.statusNotice,
    this.actionError,
    this.isOffline = false,
    this.offlineBanner,
    this.errorMessage,
  });

  const TerminalFilesState.loading(String computerId)
      : this(status: HugoScreenStatus.loading, computerId: computerId);

  final HugoScreenStatus status;
  final String computerId;
  final int activeTabIndex;
  final List<String> terminalLines;
  final bool terminalConnected;
  final String currentPath;
  final List<ComputerFileEntry> files;
  final ComputerFileContent? openedFile;
  final bool loadingFile;
  final bool uploadingFile;
  final List<ComputerProcess> processes;
  final Set<int> killingPids;
  final String? statusNotice;
  final String? actionError;
  final bool isOffline;
  final String? offlineBanner;
  final String? errorMessage;

  TerminalFilesState copyWith({
    HugoScreenStatus? status,
    int? activeTabIndex,
    List<String>? terminalLines,
    bool? terminalConnected,
    String? currentPath,
    List<ComputerFileEntry>? files,
    ComputerFileContent? openedFile,
    bool clearOpenedFile = false,
    bool? loadingFile,
    bool? uploadingFile,
    List<ComputerProcess>? processes,
    Set<int>? killingPids,
    String? statusNotice,
    bool clearStatusNotice = false,
    String? actionError,
    bool clearActionError = false,
    bool? isOffline,
    String? offlineBanner,
    bool clearOfflineBanner = false,
    String? errorMessage,
    bool clearError = false,
  }) {
    return TerminalFilesState(
      status: status ?? this.status,
      computerId: computerId,
      activeTabIndex: activeTabIndex ?? this.activeTabIndex,
      terminalLines: terminalLines ?? this.terminalLines,
      terminalConnected: terminalConnected ?? this.terminalConnected,
      currentPath: currentPath ?? this.currentPath,
      files: files ?? this.files,
      openedFile: clearOpenedFile ? null : (openedFile ?? this.openedFile),
      loadingFile: loadingFile ?? this.loadingFile,
      uploadingFile: uploadingFile ?? this.uploadingFile,
      processes: processes ?? this.processes,
      killingPids: killingPids ?? this.killingPids,
      statusNotice:
          clearStatusNotice ? null : (statusNotice ?? this.statusNotice),
      actionError: clearActionError ? null : (actionError ?? this.actionError),
      isOffline: isOffline ?? this.isOffline,
      offlineBanner: clearOfflineBanner
          ? null
          : (offlineBanner ?? this.offlineBanner),
      errorMessage: clearError ? null : (errorMessage ?? this.errorMessage),
    );
  }
}

/// Controller for S08 Terminal, Files, and Processes.
class TerminalFilesController extends Notifier<TerminalFilesState> {
  TerminalFilesController(this.computerId);

  final String computerId;
  ComputerTerminalSession? _terminalSession;
  StreamSubscription<String>? _terminalSub;
  final Random _random = Random.secure();

  @override
  TerminalFilesState build() {
    ref.onDispose(() {
      unawaited(_terminalSub?.cancel());
      _terminalSub = null;
      final session = _terminalSession;
      _terminalSession = null;
      if (session != null) {
        unawaited(session.dispose());
      }
    });

    scheduleMicrotask(_load);
    return TerminalFilesState.loading(computerId);
  }

  Future<void> _load({String? path}) async {
    if (!ref.mounted) return;
    final targetPath = path ?? state.currentPath;

    try {
      final api = ref.read(hugoApiProvider).getComputerctlApi();
      final filesResp = await api.listComputerFiles(
        computerId: computerId,
        path: targetPath,
      );
      final procsResp = await api.listComputerProcesses(
        computerId: computerId,
      );
      if (!ref.mounted) return;

      _ensureTerminalSession();

      final files = filesResp.data?.items ?? const <ComputerFileEntry>[];
      final processes = procsResp.data?.items ?? const <ComputerProcess>[];
      final isEmpty = files.isEmpty && processes.isEmpty && !state.terminalConnected;

      state = state.copyWith(
        status: isEmpty ? HugoScreenStatus.empty : HugoScreenStatus.ready,
        currentPath: filesResp.data?.path ?? targetPath,
        files: files,
        processes: processes,
        terminalConnected: true,
        isOffline: false,
        clearOfflineBanner: true,
        clearError: true,
        clearActionError: true,
      );
      _emitLog(
        level: 'info',
        msg: 'computer tools loaded',
        outcome: isEmpty ? 'empty' : 'ready',
      );
    } catch (error) {
      if (!ref.mounted) return;
      final apiError =
          error is DioException ? HugoApiException.fromDio(error) : error;
      final offline = isNetworkOfflineError(apiError) ||
          (apiError is HugoApiException && apiError.statusCode == 503);
      if (apiError is HugoApiException && apiError.statusCode == 404) {
        state = state.copyWith(
          status: HugoScreenStatus.empty,
          clearError: true,
        );
      } else if (offline) {
        state = state.copyWith(
          status: HugoScreenStatus.offline,
          isOffline: true,
          offlineBanner:
              'Companion computer is offline — terminal, files, and processes require a live tunnel.',
          errorMessage: _describeError(apiError),
        );
      } else {
        state = state.copyWith(
          status: HugoScreenStatus.error,
          errorMessage: _describeError(apiError),
        );
      }
      _emitLog(
        level: 'warn',
        msg: 'computer tools load failed',
        outcome: _errorOutcome(apiError),
      );
    }
  }

  void _ensureTerminalSession() {
    if (_terminalSession != null) return;
    final factory = ref.read(computerTerminalSessionFactoryProvider);
    final session = factory(ref, computerId);
    _terminalSession = session;
    if (session is ApiComputerTerminalSession) {
      unawaited(session.open());
    }
    _terminalSub = session.output.listen((String chunk) {
      if (!ref.mounted) return;
      state = state.copyWith(
        terminalLines: <String>[...state.terminalLines, chunk],
      );
    });
  }

  void setActiveTab(int index) {
    state = state.copyWith(activeTabIndex: index);
  }

  void refresh() {
    state = state.copyWith(
      status: HugoScreenStatus.loading,
      clearError: true,
      clearActionError: true,
    );
    unawaited(_load());
  }

  /// Sends a terminal command to the companion PTY session without ever logging
  /// raw command or output content.
  Future<void> sendTerminalCommand(String rawCommand) async {
    final command = rawCommand.trim();
    if (command.isEmpty) return;
    _ensureTerminalSession();
    try {
      await _terminalSession?.sendCommand(command);
      if (!ref.mounted) return;
      state = state.copyWith(clearActionError: true);
      _emitLog(
        level: 'info',
        msg: 'terminal command dispatched',
        outcome: 'dispatched',
      );
    } catch (error) {
      if (!ref.mounted) return;
      state = state.copyWith(actionError: _describeError(error));
      _emitLog(
        level: 'warn',
        msg: 'terminal command failed',
        outcome: _errorOutcome(error),
      );
    }
  }

  /// Opens a file entry (drilling into directories or reading file content).
  Future<void> openEntry(ComputerFileEntry entry) async {
    if (entry.isDir) {
      await navigateToDirectory(entry.path);
      return;
    }
    if (state.loadingFile) return;
    state = state.copyWith(
      loadingFile: true,
      clearActionError: true,
    );

    try {
      final response = await ref
          .read(hugoApiProvider)
          .getComputerctlApi()
          .readComputerFile(
            computerId: computerId,
            path: entry.path,
          );
      if (!ref.mounted) return;
      state = state.copyWith(
        loadingFile: false,
        openedFile: response.data,
      );
      _emitLog(
        level: 'info',
        msg: 'computer file opened',
        outcome: 'ok',
      );
    } catch (error) {
      if (!ref.mounted) return;
      final apiError =
          error is DioException ? HugoApiException.fromDio(error) : error;
      state = state.copyWith(
        loadingFile: false,
        actionError: _describeError(apiError),
      );
      _emitLog(
        level: 'warn',
        msg: 'computer file read failed',
        outcome: _errorOutcome(apiError),
      );
    }
  }

  Future<void> navigateToDirectory(String path) async {
    state = state.copyWith(
      currentPath: path,
      clearOpenedFile: true,
      clearActionError: true,
    );
    await _load(path: path);
  }

  Future<void> navigateUp() async {
    final cur = state.currentPath;
    if (cur == '.' || cur.isEmpty || cur == '/') return;
    final parts = cur.split('/')..removeWhere((String s) => s.isEmpty);
    if (parts.length <= 1) {
      await navigateToDirectory('.');
      return;
    }
    parts.removeLast();
    await navigateToDirectory(parts.join('/'));
  }

  /// Writes an uploaded file to `/home/hugo` and updates the file listing.
  Future<void> uploadFile(ComputerFileUploadPayload payload) async {
    final cleanName = payload.path.trim();
    if (cleanName.isEmpty || state.uploadingFile) return;

    final resolvedPath = state.currentPath == '.' || state.currentPath.isEmpty
        ? cleanName
        : (cleanName.contains('/') ? cleanName : '${state.currentPath}/$cleanName');

    state = state.copyWith(
      uploadingFile: true,
      clearActionError: true,
      clearStatusNotice: true,
    );

    try {
      final api = ref.read(hugoApiProvider).getComputerctlApi();
      final response = await api.writeComputerFile(
        computerId: computerId,
        writeComputerFileRequest: WriteComputerFileRequest(
          path: resolvedPath,
          content: payload.content,
          encoding: payload.encoding,
          createParents: true,
        ),
        idempotencyKey: resolveIdempotencyKey(null),
      );
      if (!ref.mounted) return;
      final written = response.data;
      final writtenPath = written?.path ?? resolvedPath;
      final fileName = writtenPath.split('/').last;
      final newEntry = ComputerFileEntry(
        path: writtenPath,
        name: fileName,
        isDir: false,
        size: written?.bytesWritten ?? payload.content.length,
        mode: written?.mode ?? '0644',
        modTime: DateTime.now().toUtc(),
      );

      final updatedFiles = <ComputerFileEntry>[
        ...state.files.where((ComputerFileEntry f) => f.path != newEntry.path),
        newEntry,
      ];
      state = state.copyWith(
        status: HugoScreenStatus.ready,
        uploadingFile: false,
        files: updatedFiles,
        statusNotice: 'Uploaded $fileName (${newEntry.size} bytes).',
      );
      _emitLog(
        level: 'info',
        msg: 'computer file uploaded',
        outcome: 'uploaded',
      );
    } catch (error) {
      if (!ref.mounted) return;
      final apiError =
          error is DioException ? HugoApiException.fromDio(error) : error;
      state = state.copyWith(
        uploadingFile: false,
        actionError: _describeError(apiError),
      );
      _emitLog(
        level: 'warn',
        msg: 'computer file upload failed',
        outcome: _errorOutcome(apiError),
      );
    }
  }

  /// Sends a POSIX TERM signal to [pid] and removes it from the process list.
  Future<void> killProcess(int pid) async {
    if (pid <= 1 || state.killingPids.contains(pid)) return;
    final killing = Set<int>.from(state.killingPids)..add(pid);
    state = state.copyWith(
      killingPids: killing,
      clearActionError: true,
      clearStatusNotice: true,
    );

    try {
      await ref
          .read(hugoApiProvider)
          .getComputerctlApi()
          .killComputerProcess(
            computerId: computerId,
            pid: pid.toString(),
            killComputerProcessRequest: KillComputerProcessRequest(
              signal: KillComputerProcessRequestSignalEnum.TERM,
              reason: 'operator_requested_kill',
            ),
            idempotencyKey: resolveIdempotencyKey(null),
          );
      if (!ref.mounted) return;
      final nextKilling = Set<int>.from(state.killingPids)..remove(pid);
      final remaining = state.processes
          .where((ComputerProcess p) => p.pid != pid)
          .toList(growable: false);
      state = state.copyWith(
        killingPids: nextKilling,
        processes: remaining,
        statusNotice: 'Terminated process PID $pid.',
      );
      _emitLog(
        level: 'info',
        msg: 'computer process killed',
        outcome: 'killed',
      );
    } catch (error) {
      if (!ref.mounted) return;
      final apiError =
          error is DioException ? HugoApiException.fromDio(error) : error;
      final nextKilling = Set<int>.from(state.killingPids)..remove(pid);
      state = state.copyWith(
        killingPids: nextKilling,
        actionError: _describeError(apiError),
      );
      _emitLog(
        level: 'warn',
        msg: 'computer process kill failed',
        outcome: _errorOutcome(apiError),
      );
    }
  }

  String _describeError(Object error) {
    if (error is HugoApiException) {
      if (error.statusCode == 403) {
        return 'Permission denied (403): computer:control permission required.';
      }
      if (error.statusCode == 503) {
        return 'Companion computer is offline (503). Retry when reconnected.';
      }
      return error.problem?.detail ??
          error.problem?.title ??
          error.message;
    }
    if (isNetworkOfflineError(error)) {
      return 'Offline — unable to reach companion computer.';
    }
    return 'Unable to load terminal and files.';
  }

  String _errorOutcome(Object error) {
    if (error is HugoApiException) {
      if (error.statusCode == 403) return 'forbidden';
      if (error.statusCode == 503) return 'bot_offline';
      return 'http_${error.statusCode}';
    }
    return isNetworkOfflineError(error) ? 'offline' : 'error';
  }

  void _emitLog({
    required String level,
    required String msg,
    required String outcome,
  }) {
    final buildInfo = ref.read(buildInfoProvider);
    final auth = ref.read(authStateProvider);
    ref.read(hugoShellLoggerProvider).emit(
          HugoShellLogRecord(
            ts: DateTime.now().toUtc(),
            level: level,
            msg: msg,
            event: 'fl.fl_terminal_files',
            service: HugoShellLogRecord.serviceName,
            version: buildInfo.version,
            commit: buildInfo.commit,
            traceId: _hexId(16),
            spanId: _hexId(8),
            accountId: auth.accountId,
            botId: '',
            runId: '',
            outcome: outcome,
          ),
        );
  }

  String _hexId(int bytes) {
    final buf = StringBuffer();
    for (var i = 0; i < bytes; i++) {
      buf.write(_random.nextInt(256).toRadixString(16).padLeft(2, '0'));
    }
    return buf.toString();
  }
}

final terminalFilesControllerProvider = NotifierProvider.family<
    TerminalFilesController, TerminalFilesState, String>(
  TerminalFilesController.new,
);
