import 'dart:async';
import 'dart:math';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:meta/meta.dart';

import '../../app/auth_state.dart';
import '../../app/logging.dart';
import '../../app/screen_state.dart';
import '../../data/api_provider.dart';
import '../../data/repos/repo_result.dart';
import '../../platform/build_info.dart';

/// Structured telemetry event name for `FL-SKILLS`.
const String kSkillsLogEvent = 'fl.fl_skills';

/// Typed gateway wrapping generated [SkillsApi] and [BotsApi] (`D-041`).
abstract interface class SkillsGateway {
  Future<List<Skill>> listSkills({String? botId});
  Future<List<Bot>> listBots();
  Future<Skill> getSkill(String skillId);
  Future<Skill> createSkill(
    SkillCreateRequest request, {
    String? idempotencyKey,
  });
  Future<Skill> putSkill(
    String skillId,
    SkillPutRequest request, {
    String? idempotencyKey,
  });
  Future<void> deleteSkill(String skillId, {String? idempotencyKey});
  Future<List<SkillRevision>> listSkillRevisions(String skillId);
  Future<Skill> rollbackSkill(
    String skillId,
    SkillRollbackRequest request, {
    String? idempotencyKey,
  });
  Future<SkillImportResponse> importSkill(
    SkillImportRequest request, {
    String? idempotencyKey,
  });
  Future<List<SkillFile>> listSkillFiles(String skillId, {int? revision});
  Future<SkillFileContent> getSkillFile(
    String skillId,
    String path, {
    int? revision,
  });
  Future<SkillFilePutResponse> putSkillFile(
    String skillId,
    SkillFilePutRequest request, {
    String? idempotencyKey,
  });
  Future<SkillFileDeleteResponse> deleteSkillFile(
    String skillId,
    String path, {
    int? baseRevision,
    String? idempotencyKey,
  });
  Future<SkillScriptApproval> approveSkillScript(
    String skillId,
    SkillScriptApprovalRequest request, {
    String? idempotencyKey,
  });
  Future<void> revokeSkillScriptApproval(
    String skillId,
    String approvalId, {
    String? idempotencyKey,
  });
  Future<BotSkillAttachment> attachBotSkill(
    String botId,
    String skillId, {
    String? idempotencyKey,
  });
  Future<void> detachBotSkill(
    String botId,
    String skillId, {
    String? idempotencyKey,
  });
}

class ApiSkillsGateway implements SkillsGateway {
  ApiSkillsGateway({required HugoApi api})
      : _skillsApi = api.getSkillsApi(),
        _botsApi = api.getBotsApi();

  final SkillsApi _skillsApi;
  final BotsApi _botsApi;

  @override
  Future<List<Skill>> listSkills({String? botId}) async {
    try {
      final resp = await _skillsApi.listSkills(botId: botId);
      return List<Skill>.unmodifiable(resp.data?.items ?? const <Skill>[]);
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<List<Bot>> listBots() async {
    try {
      final resp = await _botsApi.listBots();
      return List<Bot>.unmodifiable(resp.data?.items ?? const <Bot>[]);
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<Skill> getSkill(String skillId) async {
    try {
      final resp = await _skillsApi.getSkill(skillId: skillId);
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<Skill> createSkill(
    SkillCreateRequest request, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _skillsApi.createSkill(
        skillCreateRequest: request,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<Skill> putSkill(
    String skillId,
    SkillPutRequest request, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _skillsApi.putSkill(
        skillId: skillId,
        skillPutRequest: request,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<void> deleteSkill(String skillId, {String? idempotencyKey}) async {
    try {
      await _skillsApi.deleteSkill(
        skillId: skillId,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<List<SkillRevision>> listSkillRevisions(String skillId) async {
    try {
      final resp = await _skillsApi.listSkillRevisions(skillId: skillId);
      return List<SkillRevision>.unmodifiable(
        resp.data?.items ?? const <SkillRevision>[],
      );
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<Skill> rollbackSkill(
    String skillId,
    SkillRollbackRequest request, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _skillsApi.rollbackSkill(
        skillId: skillId,
        skillRollbackRequest: request,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<SkillImportResponse> importSkill(
    SkillImportRequest request, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _skillsApi.importSkill(
        skillImportRequest: request,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<List<SkillFile>> listSkillFiles(
    String skillId, {
    int? revision,
  }) async {
    try {
      final resp = await _skillsApi.listSkillFiles(
        skillId: skillId,
        revision: revision,
      );
      return List<SkillFile>.unmodifiable(
        resp.data?.items ?? const <SkillFile>[],
      );
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<SkillFileContent> getSkillFile(
    String skillId,
    String path, {
    int? revision,
  }) async {
    try {
      final resp = await _skillsApi.getSkillFile(
        skillId: skillId,
        path: path,
        revision: revision,
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<SkillFilePutResponse> putSkillFile(
    String skillId,
    SkillFilePutRequest request, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _skillsApi.putSkillFile(
        skillId: skillId,
        skillFilePutRequest: request,
        path: request.path,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<SkillFileDeleteResponse> deleteSkillFile(
    String skillId,
    String path, {
    int? baseRevision,
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _skillsApi.deleteSkillFile(
        skillId: skillId,
        path: path,
        baseRevision: baseRevision,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<SkillScriptApproval> approveSkillScript(
    String skillId,
    SkillScriptApprovalRequest request, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _skillsApi.approveSkillScript(
        skillId: skillId,
        skillScriptApprovalRequest: request,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<void> revokeSkillScriptApproval(
    String skillId,
    String approvalId, {
    String? idempotencyKey,
  }) async {
    try {
      await _skillsApi.revokeSkillScriptApproval(
        skillId: skillId,
        approvalId: approvalId,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<BotSkillAttachment> attachBotSkill(
    String botId,
    String skillId, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _skillsApi.attachBotSkill(
        botId: botId,
        skillId: skillId,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<void> detachBotSkill(
    String botId,
    String skillId, {
    String? idempotencyKey,
  }) async {
    try {
      await _skillsApi.detachBotSkill(
        botId: botId,
        skillId: skillId,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }
}

final skillsGatewayProvider = Provider<SkillsGateway>(
  (ref) => ApiSkillsGateway(api: ref.watch(hugoApiProvider)),
);

/// Categorizes a bundle-relative path for the multi-file skill tree (`D-041`).
String classifySkillFileFolder(String path) {
  final clean = path.trim();
  if (clean.startsWith('scripts/')) return 'scripts/';
  if (clean.startsWith('references/')) return 'references/';
  if (clean.startsWith('assets/')) return 'assets/';
  return 'root';
}

/// Infers runtime (`python3` or `bash`) from a script path.
String inferScriptRuntime(String path) {
  final lower = path.trim().toLowerCase();
  if (lower.endsWith('.sh') || lower.endsWith('.bash')) return 'bash';
  return 'python3';
}

/// Immutable view state for `S12` Skills (`FL-SKILLS`, `D-041`).
@immutable
class SkillsState {
  const SkillsState({
    this.status = HugoScreenStatus.loading,
    this.skills = const <Skill>[],
    this.bots = const <Bot>[],
    this.selectedSkillId,
    this.revisionsBySkillId = const <String, List<SkillRevision>>{},
    this.filesBySkillId = const <String, List<SkillFile>>{},
    this.selectedFilePath,
    this.selectedFileContent,
    this.attachedBotsBySkillId = const <String, Set<String>>{},
    this.selectedAttachBotId = '',
    this.editorOpen = false,
    this.editingSkillId,
    this.draftSkillMd = '',
    this.fileFormOpen = false,
    this.draftFilePath = 'scripts/summarize.py',
    this.draftFileContent = '',
    this.importOpen = false,
    this.importUrl = '',
    this.importPreview,
    this.busyAction,
    this.feedbackMessage,
    this.errorMessage,
  });

  final HugoScreenStatus status;
  final List<Skill> skills;
  final List<Bot> bots;
  final String? selectedSkillId;
  final Map<String, List<SkillRevision>> revisionsBySkillId;
  final Map<String, List<SkillFile>> filesBySkillId;
  final String? selectedFilePath;
  final SkillFileContent? selectedFileContent;
  final Map<String, Set<String>> attachedBotsBySkillId;
  final String selectedAttachBotId;
  final bool editorOpen;
  final String? editingSkillId;
  final String draftSkillMd;
  final bool fileFormOpen;
  final String draftFilePath;
  final String draftFileContent;
  final bool importOpen;
  final String importUrl;
  final SkillImportResponse? importPreview;
  final String? busyAction;
  final String? feedbackMessage;
  final String? errorMessage;

  bool get isBusy => busyAction != null;

  Skill? get selectedSkill {
    final id = selectedSkillId;
    if (id == null || id.isEmpty) {
      return skills.isNotEmpty ? skills.first : null;
    }
    for (final skill in skills) {
      if (skill.id == id) return skill;
    }
    return skills.isNotEmpty ? skills.first : null;
  }

  List<SkillRevision> get selectedRevisions {
    final id = selectedSkill?.id;
    if (id == null) return const <SkillRevision>[];
    return revisionsBySkillId[id] ?? const <SkillRevision>[];
  }

  List<SkillFile> get selectedFiles {
    final id = selectedSkill?.id;
    if (id == null) return const <SkillFile>[];
    return filesBySkillId[id] ?? const <SkillFile>[];
  }

  SkillFile? get selectedFile {
    final path = selectedFilePath;
    if (path == null || path.isEmpty) {
      return selectedFiles.isNotEmpty ? selectedFiles.first : null;
    }
    for (final file in selectedFiles) {
      if (file.path == path) return file;
    }
    return selectedFiles.isNotEmpty ? selectedFiles.first : null;
  }

  SkillFileContent? get selectedFileContentForView {
    final content = selectedFileContent;
    final file = selectedFile;
    if (content == null || file == null) return null;
    if (content.skillId != selectedSkill?.id || content.path != file.path) {
      return null;
    }
    final fileSha = file.sha256?.trim() ?? '';
    if (fileSha.isNotEmpty && content.sha256 != fileSha) {
      return null;
    }
    if (file.revision != null &&
        content.revision != null &&
        content.revision != file.revision) {
      return null;
    }
    return content;
  }

  Set<String> attachedBotsFor(String skillId) =>
      attachedBotsBySkillId[skillId] ?? const <String>{};

  SkillsState copyWith({
    HugoScreenStatus? status,
    List<Skill>? skills,
    List<Bot>? bots,
    String? selectedSkillId,
    bool clearSelectedSkill = false,
    Map<String, List<SkillRevision>>? revisionsBySkillId,
    Map<String, List<SkillFile>>? filesBySkillId,
    String? selectedFilePath,
    bool clearSelectedFile = false,
    SkillFileContent? selectedFileContent,
    bool clearSelectedFileContent = false,
    Map<String, Set<String>>? attachedBotsBySkillId,
    String? selectedAttachBotId,
    bool? editorOpen,
    String? editingSkillId,
    bool clearEditingSkill = false,
    String? draftSkillMd,
    bool? fileFormOpen,
    String? draftFilePath,
    String? draftFileContent,
    bool? importOpen,
    String? importUrl,
    SkillImportResponse? importPreview,
    bool clearImportPreview = false,
    String? busyAction,
    bool clearBusy = false,
    String? feedbackMessage,
    bool clearFeedback = false,
    String? errorMessage,
    bool clearError = false,
  }) {
    return SkillsState(
      status: status ?? this.status,
      skills: skills ?? this.skills,
      bots: bots ?? this.bots,
      selectedSkillId: clearSelectedSkill
          ? null
          : (selectedSkillId ?? this.selectedSkillId),
      revisionsBySkillId: revisionsBySkillId ?? this.revisionsBySkillId,
      filesBySkillId: filesBySkillId ?? this.filesBySkillId,
      selectedFilePath: clearSelectedFile
          ? null
          : (selectedFilePath ?? this.selectedFilePath),
      selectedFileContent: clearSelectedFileContent
          ? null
          : (selectedFileContent ?? this.selectedFileContent),
      attachedBotsBySkillId:
          attachedBotsBySkillId ?? this.attachedBotsBySkillId,
      selectedAttachBotId: selectedAttachBotId ?? this.selectedAttachBotId,
      editorOpen: editorOpen ?? this.editorOpen,
      editingSkillId: clearEditingSkill
          ? null
          : (editingSkillId ?? this.editingSkillId),
      draftSkillMd: draftSkillMd ?? this.draftSkillMd,
      fileFormOpen: fileFormOpen ?? this.fileFormOpen,
      draftFilePath: draftFilePath ?? this.draftFilePath,
      draftFileContent: draftFileContent ?? this.draftFileContent,
      importOpen: importOpen ?? this.importOpen,
      importUrl: importUrl ?? this.importUrl,
      importPreview: clearImportPreview
          ? null
          : (importPreview ?? this.importPreview),
      busyAction: clearBusy ? null : (busyAction ?? this.busyAction),
      feedbackMessage: clearFeedback
          ? null
          : (feedbackMessage ?? this.feedbackMessage),
      errorMessage: clearError ? null : (errorMessage ?? this.errorMessage),
    );
  }
}

/// Riverpod controller backing `S12` Skills (`FL-SKILLS`).
class SkillsController extends Notifier<SkillsState> {
  final Random _random = Random.secure();
  int _fileRequestSeq = 0;

  @override
  SkillsState build() {
    ref.listen<ConnectivityStatus>(
      connectivityStatusProvider,
      (ConnectivityStatus? prev, ConnectivityStatus next) {
        if (!ref.mounted) return;
        if (next == ConnectivityStatus.offline &&
            (state.status == HugoScreenStatus.ready ||
                state.status == HugoScreenStatus.empty)) {
          state = state.copyWith(status: HugoScreenStatus.offline);
        } else if (next == ConnectivityStatus.online &&
            state.status == HugoScreenStatus.offline) {
          unawaited(load());
        }
      },
    );

    Future<void>.microtask(() {
      if (ref.mounted) {
        unawaited(load());
      }
    });
    return const SkillsState(status: HugoScreenStatus.loading);
  }

  Future<void> load() async {
    state = state.copyWith(
      status: HugoScreenStatus.loading,
      clearError: true,
    );
    final gateway = ref.read(skillsGatewayProvider);
    final connectivity = ref.read(connectivityStatusProvider);

    try {
      final results = await Future.wait<Object>(<Future<Object>>[
        gateway.listSkills(),
        gateway.listBots(),
      ]);
      if (!ref.mounted) return;

      final skills = results[0] as List<Skill>;
      final bots = results[1] as List<Bot>;

      final attached = <String, Set<String>>{};
      for (final skill in skills) {
        if (skill.id != null) {
          final set = <String>{};
          if (skill.botId != null && skill.botId!.isNotEmpty) {
            set.add(skill.botId!);
          }
          attached[skill.id!] = set;
        }
      }
      if (skills.isNotEmpty && bots.isNotEmpty) {
        final perBotQueries = await Future.wait<List<Skill>>(
          bots.map((bot) async {
            final botId = bot.id;
            if (botId == null || botId.isEmpty) return const <Skill>[];
            try {
              return await gateway.listSkills(botId: botId);
            } catch (_) {
              return const <Skill>[];
            }
          }),
        );
        if (!ref.mounted) return;
        for (var i = 0; i < bots.length; i++) {
          final botId = bots[i].id;
          if (botId == null || botId.isEmpty) continue;
          for (final botSkill in perBotQueries[i]) {
            if (botSkill.id != null) {
              attached.putIfAbsent(botSkill.id!, () => <String>{}).add(botId);
            }
          }
        }
      }
      final frozenAttached = <String, Set<String>>{
        for (final entry in attached.entries)
          entry.key: Set<String>.unmodifiable(entry.value),
      };

      final selectedId = skills.isNotEmpty
          ? (skills.any((s) => s.id == state.selectedSkillId)
              ? state.selectedSkillId
              : skills.first.id)
          : null;
      final defaultAttachBot = state.selectedAttachBotId.isNotEmpty
          ? state.selectedAttachBotId
          : (bots.isNotEmpty ? (bots.first.id ?? '') : '');

      final nextStatus = connectivity == ConnectivityStatus.offline
          ? HugoScreenStatus.offline
          : (skills.isEmpty ? HugoScreenStatus.empty : HugoScreenStatus.ready);

      final selectionChanged = selectedId != state.selectedSkillId;
      if (selectedId == null || selectionChanged) {
        _fileRequestSeq++;
      }

      state = state.copyWith(
        status: nextStatus,
        skills: skills,
        bots: bots,
        selectedSkillId: selectedId,
        clearSelectedSkill: selectedId == null,
        clearSelectedFile: selectedId == null || selectionChanged,
        clearSelectedFileContent: selectedId == null || selectionChanged,
        attachedBotsBySkillId: frozenAttached,
        selectedAttachBotId: defaultAttachBot,
      );
      _log('skills_loaded', msg: 'skills list loaded');

      if (selectedId != null && selectedId.isNotEmpty) {
        await _loadSkillDetails(selectedId);
      }
    } catch (err) {
      if (!ref.mounted) return;
      final offline = isNetworkOfflineError(err) ||
          ref.read(connectivityStatusProvider) == ConnectivityStatus.offline;
      state = state.copyWith(
        status: offline ? HugoScreenStatus.offline : HugoScreenStatus.error,
        errorMessage: _formatError(err),
      );
      _log(
        offline ? 'skills_load_offline' : 'skills_load_error',
        level: 'warn',
        msg: 'failed to load skills',
      );
    }
  }

  Future<void> selectSkill(String skillId) async {
    if (skillId.isEmpty) return;
    _fileRequestSeq++;
    state = state.copyWith(
      selectedSkillId: skillId,
      clearSelectedFile: true,
      clearSelectedFileContent: true,
      fileFormOpen: false,
      clearError: true,
    );
    await _loadSkillDetails(skillId);
  }

  bool _isCurrentFile(String skillId, String path) =>
      state.selectedSkill?.id == skillId && state.selectedFilePath == path;

  Future<void> _loadSkillDetails(String skillId) async {
    final gateway = ref.read(skillsGatewayProvider);
    try {
      final results = await Future.wait<Object>(<Future<Object>>[
        gateway.listSkillRevisions(skillId),
        gateway.listSkillFiles(skillId),
      ]);
      if (!ref.mounted) return;

      final revisions = results[0] as List<SkillRevision>;
      final files = results[1] as List<SkillFile>;

      final nextRevs =
          Map<String, List<SkillRevision>>.from(state.revisionsBySkillId)
            ..[skillId] = revisions;
      final nextFiles = Map<String, List<SkillFile>>.from(state.filesBySkillId)
        ..[skillId] = files;

      if (state.selectedSkill?.id != skillId) {
        state = state.copyWith(
          revisionsBySkillId: nextRevs,
          filesBySkillId: nextFiles,
        );
        return;
      }

      final initialPath = files.isNotEmpty ? files.first.path : null;
      _fileRequestSeq++;

      state = state.copyWith(
        revisionsBySkillId: nextRevs,
        filesBySkillId: nextFiles,
        selectedFilePath: initialPath,
        clearSelectedFile: initialPath == null,
        clearSelectedFileContent: true,
      );

      if (initialPath != null && initialPath.isNotEmpty) {
        await openFile(skillId, initialPath);
      }
    } catch (_) {
      // Preserve skill list when auxiliary bundle calls fail.
    }
  }

  Future<void> openFile(String skillId, String path) async {
    if (state.selectedSkill?.id != skillId) return;
    final seq = ++_fileRequestSeq;
    SkillFile? targetFile;
    for (final file in state.filesBySkillId[skillId] ?? const <SkillFile>[]) {
      if (file.path == path) {
        targetFile = file;
        break;
      }
    }
    final targetRevision = targetFile?.revision ?? state.selectedSkill?.revision;
    state = state.copyWith(
      selectedFilePath: path,
      clearSelectedFileContent: true,
      clearError: true,
    );
    try {
      final content = await ref
          .read(skillsGatewayProvider)
          .getSkillFile(skillId, path, revision: targetRevision);
      if (!ref.mounted ||
          seq != _fileRequestSeq ||
          !_isCurrentFile(skillId, path)) {
        return;
      }
      state = state.copyWith(
        selectedFilePath: path,
        selectedFileContent: content,
      );
    } catch (err) {
      if (!ref.mounted ||
          seq != _fileRequestSeq ||
          !_isCurrentFile(skillId, path)) {
        return;
      }
      state = state.copyWith(
        errorMessage: 'Unable to load $path: ${_formatError(err)}',
      );
    }
  }

  void openNewEditor() {
    state = state.copyWith(
      editorOpen: true,
      importOpen: false,
      clearEditingSkill: true,
      draftSkillMd: '---\nname: new-skill\ndescription: Describe what this skill does.\n---\n\n# Steps\n1. Inspect inputs.\n',
      clearError: true,
      clearFeedback: true,
    );
    _log('skill_editor_opened', msg: 'opened new skill editor');
  }

  Future<void> openEditEditor(Skill skill) async {
    final skillId = skill.id;
    final cached = state.selectedFileContent;
    final hasMatchingSkillMd = skillId != null &&
        cached != null &&
        cached.skillId == skillId &&
        cached.path == 'SKILL.md';

    if (hasMatchingSkillMd) {
      if (cached.encoding == SkillFileContentEncodingEnum.base64) {
        state = state.copyWith(
          errorMessage: 'Binary SKILL.md files cannot be edited inline.',
        );
        return;
      }
      state = state.copyWith(
        editorOpen: true,
        importOpen: false,
        editingSkillId: skillId,
        draftSkillMd: cached.content ?? '',
        clearError: true,
        clearFeedback: true,
      );
      return;
    }

    if (skillId == null || skillId.isEmpty) return;

    state = state.copyWith(
      busyAction: 'edit-load:$skillId',
      clearError: true,
      clearFeedback: true,
    );
    try {
      final fetched =
          await ref.read(skillsGatewayProvider).getSkillFile(skillId, 'SKILL.md');
      if (!ref.mounted) return;
      if (fetched.encoding == SkillFileContentEncodingEnum.base64) {
        state = state.copyWith(
          clearBusy: true,
          errorMessage: 'Binary SKILL.md files cannot be edited inline.',
        );
        return;
      }
      _fileRequestSeq++;
      state = state.copyWith(
        editorOpen: true,
        importOpen: false,
        editingSkillId: skillId,
        selectedSkillId: skillId,
        selectedFilePath: 'SKILL.md',
        selectedFileContent: fetched,
        draftSkillMd: fetched.content ?? '',
        clearBusy: true,
      );
    } catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        clearBusy: true,
        errorMessage: 'Unable to load SKILL.md for editing: ${_formatError(err)}',
      );
    }
  }

  void closeEditor() {
    state = state.copyWith(editorOpen: false, clearEditingSkill: true);
  }

  void setDraftSkillMd(String value) {
    state = state.copyWith(draftSkillMd: value);
  }

  Future<void> saveSkill() async {
    if (state.isBusy) return;
    final md = state.draftSkillMd.trim();
    if (md.isEmpty) {
      state = state.copyWith(errorMessage: 'SKILL.md content is required.');
      return;
    }

    state = state.copyWith(
      busyAction: 'save',
      clearError: true,
      clearFeedback: true,
    );

    try {
      final gateway = ref.read(skillsGatewayProvider);
      final Skill saved;
      SkillFile? updatedFile;
      final editingId = state.editingSkillId;
      if (editingId != null && editingId.isNotEmpty) {
        final current = state.skills.cast<Skill?>().firstWhere(
              (s) => s?.id == editingId,
              orElse: () => null,
            );
        final fileResp = await gateway.putSkillFile(
          editingId,
          SkillFilePutRequest(
            path: 'SKILL.md',
            content: md,
            encoding: SkillFilePutRequestEncodingEnum.utf8,
            executable: false,
            baseRevision: current?.revision,
          ),
          idempotencyKey: resolveIdempotencyKey(null),
        );
        updatedFile = fileResp.file;
        saved = fileResp.skill ??
            (current != null
                ? current.copyWith(
                    revision: fileResp.revision ?? ((current.revision ?? 1) + 1),
                    digest: fileResp.bundleDigest ?? current.digest,
                  )
                : await gateway.getSkill(editingId));
      } else {
        saved = await gateway.createSkill(
          SkillCreateRequest(
            source_: 'authored',
            enabled: true,
            skillMd: md,
          ),
          idempotencyKey: resolveIdempotencyKey(null),
        );
      }
      if (!ref.mounted) return;

      final nextSkills = <Skill>[];
      var replaced = false;
      for (final item in state.skills) {
        if (item.id == saved.id) {
          nextSkills.add(saved);
          replaced = true;
        } else {
          nextSkills.add(item);
        }
      }
      if (!replaced) {
        nextSkills.insert(0, saved);
      }

      final nextRevMap =
          Map<String, List<SkillRevision>>.from(state.revisionsBySkillId);
      final nextFilesMap =
          Map<String, List<SkillFile>>.from(state.filesBySkillId);
      if (saved.id != null) {
        final detailResults = await Future.wait<Object>(<Future<Object>>[
          gateway.listSkillRevisions(saved.id!),
          gateway.listSkillFiles(saved.id!),
        ]);
        if (!ref.mounted) return;
        nextRevMap[saved.id!] = detailResults[0] as List<SkillRevision>;
        final fetchedFiles = detailResults[1] as List<SkillFile>;
        if (fetchedFiles.isNotEmpty) {
          nextFilesMap[saved.id!] = fetchedFiles;
        } else if (updatedFile != null) {
          final existing = List<SkillFile>.from(
            nextFilesMap[saved.id!] ?? const <SkillFile>[],
          )..removeWhere((f) => f.path == updatedFile!.path);
          existing.insert(0, updatedFile);
          nextFilesMap[saved.id!] = List<SkillFile>.unmodifiable(existing);
        }
      }

      final nextFileContent = saved.id != null
          ? SkillFileContent(
              skillId: saved.id,
              revision: saved.revision,
              path: 'SKILL.md',
              encoding: SkillFileContentEncodingEnum.utf8,
              content: md,
              sha256: updatedFile?.sha256,
              sizeBytes: updatedFile?.sizeBytes,
            )
          : state.selectedFileContent;

      _fileRequestSeq++;
      state = state.copyWith(
        status: HugoScreenStatus.ready,
        skills: List<Skill>.unmodifiable(nextSkills),
        selectedSkillId: saved.id,
        revisionsBySkillId: nextRevMap,
        filesBySkillId: nextFilesMap,
        selectedFilePath: 'SKILL.md',
        selectedFileContent: nextFileContent,
        editorOpen: false,
        clearEditingSkill: true,
        clearBusy: true,
        feedbackMessage:
            'Saved "${saved.name ?? 'skill'}" at revision r${saved.revision ?? 1}.',
      );
      _log('skill_saved', msg: 'skill saved', botId: saved.botId ?? '');
    } catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        clearBusy: true,
        errorMessage: _formatError(err),
      );
      _log(
        'skill_save_failed',
        level: 'warn',
        msg: 'failed to save skill',
      );
    }
  }

  Future<void> rollbackToPreviousRevision(Skill skill) async {
    if (state.isBusy || skill.id == null) return;
    final currentRev = skill.revision ?? 1;
    final targetRev = currentRev > 1 ? currentRev - 1 : 1;

    state = state.copyWith(
      busyAction: 'rollback:${skill.id}',
      clearError: true,
      clearFeedback: true,
    );
    try {
      final gateway = ref.read(skillsGatewayProvider);
      final rolledBack = await gateway.rollbackSkill(
        skill.id!,
        SkillRollbackRequest(
          targetRevision: targetRev,
          baseRevision: currentRev,
        ),
        idempotencyKey: resolveIdempotencyKey(null),
      );
      if (!ref.mounted) return;

      final nextSkills = state.skills
          .map((s) => s.id == rolledBack.id ? rolledBack : s)
          .toList(growable: false);
      final details = await Future.wait<Object>(<Future<Object>>[
        gateway.listSkillRevisions(skill.id!),
        gateway.listSkillFiles(skill.id!),
      ]);
      if (!ref.mounted) return;

      final revs = details[0] as List<SkillRevision>;
      final files = details[1] as List<SkillFile>;
      final nextRevMap =
          Map<String, List<SkillRevision>>.from(state.revisionsBySkillId)
            ..[skill.id!] = revs;
      final nextFilesMap =
          Map<String, List<SkillFile>>.from(state.filesBySkillId)
            ..[skill.id!] = files;
      final activePath = (state.selectedFilePath != null &&
              files.any((f) => f.path == state.selectedFilePath))
          ? state.selectedFilePath
          : (files.isNotEmpty ? files.first.path : null);

      SkillFileContent? refreshedContent;
      if (activePath != null && activePath.isNotEmpty) {
        SkillFile? activeFile;
        for (final f in files) {
          if (f.path == activePath) {
            activeFile = f;
            break;
          }
        }
        try {
          refreshedContent = await gateway.getSkillFile(
            skill.id!,
            activePath,
            revision: activeFile?.revision ?? rolledBack.revision,
          );
        } catch (_) {
          refreshedContent = null;
        }
      }
      if (!ref.mounted) return;

      _fileRequestSeq++;
      state = state.copyWith(
        skills: nextSkills,
        revisionsBySkillId: nextRevMap,
        filesBySkillId: nextFilesMap,
        selectedFilePath: activePath,
        clearSelectedFile: activePath == null,
        selectedFileContent: refreshedContent,
        clearSelectedFileContent: refreshedContent == null,
        clearBusy: true,
        feedbackMessage:
            'Rolled back to revision r$targetRev (active revision r${rolledBack.revision ?? targetRev}).',
      );
      _log(
        'skill_rolled_back',
        msg: 'skill rolled back to previous revision',
        botId: skill.botId ?? '',
      );
    } catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        clearBusy: true,
        errorMessage: _formatError(err),
      );
    }
  }

  void openImportPanel() {
    state = state.copyWith(
      importOpen: true,
      editorOpen: false,
      clearImportPreview: true,
      clearError: true,
      clearFeedback: true,
    );
  }

  void closeImportPanel() {
    state = state.copyWith(importOpen: false, clearImportPreview: true);
  }

  void setImportUrl(String url) {
    final changed = url != state.importUrl;
    state = state.copyWith(
      importUrl: url,
      clearImportPreview: changed,
    );
  }

  Future<void> previewOrCommitImport() async {
    if (state.isBusy) return;
    final url = state.importUrl.trim();
    if (url.isEmpty) {
      state = state.copyWith(errorMessage: 'Enter a Git repository URL to import.');
      return;
    }

    final isPreview = state.importPreview == null;
    final pinnedCommitSha = isPreview ? null : state.importPreview?.commitSha;
    state = state.copyWith(
      busyAction: isPreview ? 'import-preview' : 'import-commit',
      clearError: true,
      clearFeedback: true,
    );

    try {
      final gateway = ref.read(skillsGatewayProvider);
      final response = await gateway.importSkill(
        SkillImportRequest(
          url: url,
          preview: isPreview,
          commitSha: pinnedCommitSha,
        ),
        idempotencyKey: resolveIdempotencyKey(null),
      );
      if (!ref.mounted) return;

      if (isPreview) {
        state = state.copyWith(
          importPreview: response,
          clearBusy: true,
          feedbackMessage:
              'Preview ready (${response.imported?.length ?? 1} skill(s) discovered). Confirm import to add.',
        );
        _log('skill_import_previewed', msg: 'skill import preview generated');
      } else {
        final importedList = response.imported ??
            (response.id != null
                ? <Skill>[
                    Skill(
                      id: response.id,
                      botId: response.botId,
                      name: response.name,
                      description: response.description,
                      source_: response.source_ ?? 'imported',
                      revision: response.revision ?? 1,
                      digest: response.digest,
                      enabled: response.enabled ?? true,
                    ),
                  ]
                : const <Skill>[]);
        final merged = <Skill>[...importedList, ...state.skills];
        final firstId = importedList.isNotEmpty ? importedList.first.id : null;
        state = state.copyWith(
          status: HugoScreenStatus.ready,
          skills: List<Skill>.unmodifiable(merged),
          selectedSkillId: firstId ?? state.selectedSkillId,
          importOpen: false,
          importUrl: '',
          clearImportPreview: true,
          clearBusy: true,
          feedbackMessage:
              'Imported ${importedList.length} skill(s). Executable scripts stay unapproved until explicitly consented.',
        );
        _log('skill_imported', msg: 'skill imported into workspace');
        if (firstId != null && firstId.isNotEmpty) {
          await _loadSkillDetails(firstId);
        }
      }
    } catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        clearBusy: true,
        errorMessage: _formatError(err),
      );
    }
  }

  void openAddFileForm() {
    state = state.copyWith(
      fileFormOpen: true,
      clearError: true,
      clearFeedback: true,
    );
  }

  void closeAddFileForm() {
    state = state.copyWith(fileFormOpen: false);
  }

  void setDraftFilePath(String path) {
    state = state.copyWith(draftFilePath: path);
  }

  void setDraftFileContent(String content) {
    state = state.copyWith(draftFileContent: content);
  }

  Future<void> addOrUploadFile(Skill skill) async {
    if (state.isBusy || skill.id == null) return;
    final path = state.draftFilePath.trim();
    if (path.isEmpty) {
      state = state.copyWith(
        errorMessage:
            'File path is required (e.g. scripts/check.py, references/spec.md, assets/template.txt).',
      );
      return;
    }

    state = state.copyWith(
      busyAction: 'file-add',
      clearError: true,
      clearFeedback: true,
    );
    try {
      final gateway = ref.read(skillsGatewayProvider);
      final isScript = path.startsWith('scripts/');
      final resp = await gateway.putSkillFile(
        skill.id!,
        SkillFilePutRequest(
          path: path,
          content: state.draftFileContent,
          encoding: SkillFilePutRequestEncodingEnum.utf8,
          executable: isScript,
          baseRevision: skill.revision,
        ),
        idempotencyKey: resolveIdempotencyKey(null),
      );
      if (!ref.mounted) return;

      final updatedSkill = resp.skill ??
          skill.copyWith(
            revision: resp.revision ?? ((skill.revision ?? 1) + 1),
            digest: resp.bundleDigest ?? skill.digest,
          );
      final nextSkills = state.skills
          .map((s) => s.id == updatedSkill.id ? updatedSkill : s)
          .toList(growable: false);

      final existingFiles =
          List<SkillFile>.from(state.filesBySkillId[skill.id!] ?? const <SkillFile>[]);
      if (resp.file != null) {
        existingFiles.removeWhere((f) => f.path == resp.file!.path);
        existingFiles.add(resp.file!);
      }
      final nextFilesMap = Map<String, List<SkillFile>>.from(state.filesBySkillId)
        ..[skill.id!] = List<SkillFile>.unmodifiable(existingFiles);
      final savedPath = resp.file?.path ?? path;
      final savedContent = state.draftFileContent;

      List<SkillRevision> revs =
          state.revisionsBySkillId[skill.id!] ?? const <SkillRevision>[];
      try {
        revs = await gateway.listSkillRevisions(skill.id!);
      } catch (_) {
        // Keep existing revision history if auxiliary fetch fails.
      }
      if (!ref.mounted) return;
      final nextRevMap =
          Map<String, List<SkillRevision>>.from(state.revisionsBySkillId)
            ..[skill.id!] = revs;

      _fileRequestSeq++;
      state = state.copyWith(
        skills: nextSkills,
        filesBySkillId: nextFilesMap,
        revisionsBySkillId: nextRevMap,
        selectedFilePath: savedPath,
        selectedFileContent: SkillFileContent(
          skillId: skill.id,
          revision: resp.file?.revision ?? updatedSkill.revision,
          path: savedPath,
          encoding: SkillFileContentEncodingEnum.utf8,
          content: savedContent,
          sha256: resp.file?.sha256,
          sizeBytes: resp.file?.sizeBytes,
          executable: resp.file?.executable ?? isScript,
        ),
        fileFormOpen: false,
        draftFileContent: '',
        clearBusy: true,
        feedbackMessage:
            'Added "$path" (revision r${updatedSkill.revision ?? 1}).',
      );
      _log('skill_file_added', msg: 'added file to multi-file skill bundle');
    } catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        clearBusy: true,
        errorMessage: _formatError(err),
      );
    }
  }

  Future<void> deleteSelectedFile(Skill skill, SkillFile file) async {
    if (state.isBusy || skill.id == null || file.path == null) return;
    if (file.path == 'SKILL.md') {
      state = state.copyWith(
        errorMessage: 'SKILL.md cannot be deleted from a skill bundle.',
      );
      return;
    }
    state = state.copyWith(
      busyAction: 'file-delete:${file.path}',
      clearError: true,
      clearFeedback: true,
    );
    try {
      final gateway = ref.read(skillsGatewayProvider);
      final resp = await gateway.deleteSkillFile(
        skill.id!,
        file.path!,
        baseRevision: skill.revision,
        idempotencyKey: resolveIdempotencyKey(null),
      );
      if (!ref.mounted) return;

      final updatedSkill = resp.skill ??
          skill.copyWith(
            revision: resp.revision ?? ((skill.revision ?? 1) + 1),
            digest: resp.bundleDigest ?? skill.digest,
          );
      final nextSkills = state.skills
          .map((s) => s.id == updatedSkill.id ? updatedSkill : s)
          .toList(growable: false);

      final remaining = List<SkillFile>.from(
        state.filesBySkillId[skill.id!] ?? const <SkillFile>[],
      )..removeWhere((f) => f.path == file.path);

      final nextFilesMap = Map<String, List<SkillFile>>.from(state.filesBySkillId)
        ..[skill.id!] = List<SkillFile>.unmodifiable(remaining);

      List<SkillRevision> revs =
          state.revisionsBySkillId[skill.id!] ?? const <SkillRevision>[];
      try {
        revs = await gateway.listSkillRevisions(skill.id!);
      } catch (_) {
        // Keep existing revision history if auxiliary fetch fails.
      }
      if (!ref.mounted) return;
      final nextRevMap =
          Map<String, List<SkillRevision>>.from(state.revisionsBySkillId)
            ..[skill.id!] = revs;

      final nextPath = remaining.isNotEmpty ? remaining.first.path : null;
      SkillFileContent? nextContent;
      if (nextPath != null && nextPath.isNotEmpty) {
        try {
          nextContent = await gateway.getSkillFile(
            skill.id!,
            nextPath,
            revision: remaining.first.revision ?? updatedSkill.revision,
          );
        } catch (_) {
          nextContent = null;
        }
      }
      if (!ref.mounted) return;

      _fileRequestSeq++;
      state = state.copyWith(
        skills: nextSkills,
        filesBySkillId: nextFilesMap,
        revisionsBySkillId: nextRevMap,
        selectedFilePath: nextPath,
        clearSelectedFile: nextPath == null,
        selectedFileContent: nextContent,
        clearSelectedFileContent: nextContent == null,
        clearBusy: true,
        feedbackMessage:
            'Removed "${file.path}" (revision r${updatedSkill.revision ?? 1}).',
      );
      _log('skill_file_deleted', msg: 'removed file from skill bundle');
    } catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        clearBusy: true,
        errorMessage: _formatError(err),
      );
    }
  }

  Future<void> approveScriptDigest(Skill skill, SkillFile scriptFile) async {
    if (state.isBusy ||
        skill.id == null ||
        scriptFile.path == null ||
        scriptFile.sha256 == null) {
      return;
    }
    state = state.copyWith(
      busyAction: 'script-approve:${scriptFile.path}',
      clearError: true,
      clearFeedback: true,
    );
    try {
      final gateway = ref.read(skillsGatewayProvider);
      final runtime = inferScriptRuntime(scriptFile.path!);
      final approval = await gateway.approveSkillScript(
        skill.id!,
        SkillScriptApprovalRequest(
          scriptPath: scriptFile.path!,
          scriptSha256: scriptFile.sha256!,
          runtime: runtime,
          revision: skill.revision,
        ),
        idempotencyKey: resolveIdempotencyKey(null),
      );
      if (!ref.mounted) return;

      final existingFiles =
          List<SkillFile>.from(state.filesBySkillId[skill.id!] ?? const <SkillFile>[]);
      final updatedFiles = existingFiles.map((f) {
        if (f.path != scriptFile.path) return f;
        return f.copyWith(
          approval: SkillScriptApprovalSummary(
            approved: true,
            approvalId: approval.id,
            runtime: approval.runtime?.value ?? runtime,
            approvedBy: approval.approvedBy,
            approvedAt: approval.approvedAt ?? DateTime.now().toUtc(),
          ),
        );
      }).toList(growable: false);

      final nextFilesMap = Map<String, List<SkillFile>>.from(state.filesBySkillId)
        ..[skill.id!] = updatedFiles;

      state = state.copyWith(
        filesBySkillId: nextFilesMap,
        clearBusy: true,
        feedbackMessage:
            'Approved script "${scriptFile.path}" for SHA-256 ${scriptFile.sha256!.substring(0, scriptFile.sha256!.length >= 12 ? 12 : scriptFile.sha256!.length)}.',
      );
      _log('skill_script_approved', msg: 'approved skill script digest');
    } catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        clearBusy: true,
        errorMessage: _formatError(err),
      );
    }
  }

  void selectAttachBot(String botId) {
    state = state.copyWith(selectedAttachBotId: botId);
  }

  Future<void> toggleBotAttachment(Skill skill) async {
    final botId = state.selectedAttachBotId;
    if (state.isBusy || skill.id == null || botId.isEmpty) return;

    final currentSet = Set<String>.from(state.attachedBotsFor(skill.id!));
    final isAttached = currentSet.contains(botId);
    if (isAttached && skill.botId == botId) {
      state = state.copyWith(
        errorMessage: 'Owner bot cannot be detached from a bot-scoped skill.',
      );
      return;
    }

    state = state.copyWith(
      busyAction: 'bot-attach:$botId',
      clearError: true,
      clearFeedback: true,
    );
    try {
      final gateway = ref.read(skillsGatewayProvider);
      if (isAttached) {
        await gateway.detachBotSkill(
          botId,
          skill.id!,
          idempotencyKey: resolveIdempotencyKey(null),
        );
        currentSet.remove(botId);
      } else {
        await gateway.attachBotSkill(
          botId,
          skill.id!,
          idempotencyKey: resolveIdempotencyKey(null),
        );
        currentSet.add(botId);
      }
      if (!ref.mounted) return;

      final nextAttached =
          Map<String, Set<String>>.from(state.attachedBotsBySkillId)
            ..[skill.id!] = Set<String>.unmodifiable(currentSet);
      final botName = state.bots
              .cast<Bot?>()
              .firstWhere((b) => b?.id == botId, orElse: () => null)
              ?.name ??
          botId;

      state = state.copyWith(
        attachedBotsBySkillId: nextAttached,
        clearBusy: true,
        feedbackMessage: isAttached
            ? 'Detached "${skill.name ?? skill.id}" from $botName.'
            : 'Attached "${skill.name ?? skill.id}" to $botName.',
      );
      _log(
        isAttached ? 'skill_bot_detached' : 'skill_bot_attached',
        msg: isAttached ? 'detached skill from bot' : 'attached skill to bot',
        botId: botId,
      );
    } catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        clearBusy: true,
        errorMessage: _formatError(err),
      );
    }
  }

  void _log(
    String outcome, {
    required String msg,
    String level = 'info',
    String botId = '',
  }) {
    final buildInfo = ref.read(buildInfoProvider);
    final auth = ref.read(authStateProvider);
    ref.read(hugoShellLoggerProvider).emit(
          HugoShellLogRecord(
            ts: DateTime.now().toUtc(),
            level: level,
            msg: msg,
            event: kSkillsLogEvent,
            service: HugoShellLogRecord.serviceName,
            version: buildInfo.version,
            commit: buildInfo.commit,
            traceId: _hexId(16),
            spanId: _hexId(8),
            accountId: auth.accountId,
            botId: botId,
            runId: '',
            outcome: outcome,
          ),
        );
  }

  String _hexId(int byteLength) {
    final buffer = StringBuffer();
    for (var i = 0; i < byteLength; i++) {
      buffer.write(_random.nextInt(256).toRadixString(16).padLeft(2, '0'));
    }
    return buffer.toString();
  }

  String _formatError(Object err) {
    if (err is HugoApiException) return err.message;
    return err.toString();
  }
}

final skillsControllerProvider =
    NotifierProvider.autoDispose<SkillsController, SkillsState>(
  SkillsController.new,
);
