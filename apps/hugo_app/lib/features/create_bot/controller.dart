import 'dart:async';
import 'dart:convert';
import 'dart:math';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:meta/meta.dart';

import '../../app/screen_state.dart';
import '../../data/data.dart';

/// Gateway wrapping generated [RegistryApi.searchRegistry] for `FL-CREATE-BOT`
/// templates so tests can inject deterministic template lists or failure modes.
abstract class CreateBotRegistryGateway {
  Future<List<RegistryPlugin>> searchTemplates({String? query});
}

class ApiCreateBotRegistryGateway implements CreateBotRegistryGateway {
  ApiCreateBotRegistryGateway(this._api);

  final HugoApi _api;

  @override
  Future<List<RegistryPlugin>> searchTemplates({String? query}) async {
    try {
      final resp = await _api.getRegistryApi().searchRegistry(
            q: query,
            limit: 12,
          );
      return List<RegistryPlugin>.unmodifiable(
        resp.data?.items ?? const <RegistryPlugin>[],
      );
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }
}

final createBotRegistryGatewayProvider =
    Provider<CreateBotRegistryGateway>((ref) {
  return ApiCreateBotRegistryGateway(ref.watch(hugoApiProvider));
});

/// Controls whether `FL-CREATE-BOT` automatically loads templates on build.
final createBotAutoLoadProvider = Provider<bool>((ref) => true);

/// Interactive creation path selected on `S06` Create a bot.
enum CreateBotMode { describe, templates, importJson }

/// Editable draft assembled from Describe-a-job or a Registry template before
/// `POST /api/v1/bots`.
@immutable
class BotDraft {
  const BotDraft({
    required this.name,
    required this.instructions,
    required this.approvalMode,
    required this.placement,
    required this.mainModel,
    required this.computerModel,
    required this.idempotencyKey,
    this.sourceTemplate,
  });

  final String name;
  final String instructions;
  final String approvalMode;
  final String placement;
  final String mainModel;
  final String computerModel;
  final String idempotencyKey;
  final String? sourceTemplate;

  Map<String, Object?> toCreatePayload() => <String, Object?>{
        'name': name.trim(),
        'slug': _slugify(name),
        'instructions': instructions.trim(),
        'approval_mode': approvalMode,
        'placement': placement,
        'models': <String, Object?>{
          'main': mainModel,
          'computer': computerModel,
        },
        if (sourceTemplate != null) 'template': sourceTemplate,
      };

  static String _slugify(String raw) {
    final cleaned = raw
        .trim()
        .toLowerCase()
        .replaceAll(RegExp(r'[^a-z0-9]+'), '-')
        .replaceAll(RegExp(r'^-+|-+$'), '');
    return cleaned.isEmpty ? 'bot' : cleaned;
  }

  BotDraft copyWith({
    String? name,
    String? instructions,
    String? approvalMode,
    String? placement,
    String? mainModel,
    String? computerModel,
    String? idempotencyKey,
    String? sourceTemplate,
    bool clearSourceTemplate = false,
  }) {
    return BotDraft(
      name: name ?? this.name,
      instructions: instructions ?? this.instructions,
      approvalMode: approvalMode ?? this.approvalMode,
      placement: placement ?? this.placement,
      mainModel: mainModel ?? this.mainModel,
      computerModel: computerModel ?? this.computerModel,
      idempotencyKey: idempotencyKey ?? this.idempotencyKey,
      sourceTemplate: clearSourceTemplate
          ? null
          : (sourceTemplate ?? this.sourceTemplate),
    );
  }
}

/// Clarifying question posed after submitting a plain-English bot description.
@immutable
class CreateBotClarification {
  const CreateBotClarification({
    required this.id,
    required this.prompt,
    required this.options,
    this.answer,
  });

  final String id;
  final String prompt;
  final List<String> options;
  final String? answer;

  CreateBotClarification copyWith({String? answer}) {
    return CreateBotClarification(
      id: id,
      prompt: prompt,
      options: options,
      answer: answer ?? this.answer,
    );
  }
}

/// Outcome returned when `createBot` or `importBot` succeeds so the screen can
/// open `/bots/:botId/c/:conversationId`.
@immutable
class CreatedBotNavigation {
  const CreatedBotNavigation({
    required this.bot,
    required this.conversationId,
  });

  final Bot bot;
  final String conversationId;

  String get chatRoute => '/bots/${bot.id}/c/$conversationId';
}

/// Immutable state for `S06` Create a bot (`FL-CREATE-BOT`).
@immutable
class CreateBotState {
  const CreateBotState({
    required this.status,
    this.mode = CreateBotMode.describe,
    this.templates = const <RegistryPlugin>[],
    this.jobDescription = '',
    this.clarifications = const <CreateBotClarification>[],
    this.draft,
    this.submitting = false,
    this.errorMessage,
    this.templatesError,
    this.actionError,
    this.actionNotice,
    this.lastCreated,
  });

  final HugoScreenStatus status;
  final CreateBotMode mode;
  final List<RegistryPlugin> templates;
  final String jobDescription;
  final List<CreateBotClarification> clarifications;
  final BotDraft? draft;
  final bool submitting;
  final String? errorMessage;
  final String? templatesError;
  final String? actionError;
  final String? actionNotice;
  final CreatedBotNavigation? lastCreated;

  CreateBotState copyWith({
    HugoScreenStatus? status,
    CreateBotMode? mode,
    List<RegistryPlugin>? templates,
    String? jobDescription,
    List<CreateBotClarification>? clarifications,
    BotDraft? draft,
    bool clearDraft = false,
    bool? submitting,
    String? errorMessage,
    bool clearError = false,
    String? templatesError,
    bool clearTemplatesError = false,
    String? actionError,
    bool clearActionError = false,
    String? actionNotice,
    bool clearActionNotice = false,
    CreatedBotNavigation? lastCreated,
  }) {
    return CreateBotState(
      status: status ?? this.status,
      mode: mode ?? this.mode,
      templates: templates ?? this.templates,
      jobDescription: jobDescription ?? this.jobDescription,
      clarifications: clarifications ?? this.clarifications,
      draft: clearDraft ? null : (draft ?? this.draft),
      submitting: submitting ?? this.submitting,
      errorMessage: clearError ? null : (errorMessage ?? this.errorMessage),
      templatesError: clearTemplatesError
          ? null
          : (templatesError ?? this.templatesError),
      actionError:
          clearActionError ? null : (actionError ?? this.actionError),
      actionNotice:
          clearActionNotice ? null : (actionNotice ?? this.actionNotice),
      lastCreated: lastCreated ?? this.lastCreated,
    );
  }
}

/// Riverpod controller powering `S06` Create a bot (`FL-CREATE-BOT`).
class CreateBotController extends Notifier<CreateBotState> {
  static final Random _rng = Random();

  @override
  CreateBotState build() {
    if (ref.watch(createBotAutoLoadProvider)) {
      Future<void>.microtask(() {
        if (!ref.mounted) return;
        unawaited(loadTemplates());
      });
    }
    return const CreateBotState(
      status: HugoScreenStatus.ready,
    );
  }

  /// Loads starter templates from generated `RegistryApi.searchRegistry`.
  Future<void> loadTemplates({String? query}) async {
    state = state.copyWith(
      status: state.templates.isEmpty ? HugoScreenStatus.loading : state.status,
      clearError: true,
      clearTemplatesError: true,
    );
    try {
      final items = await ref
          .read(createBotRegistryGatewayProvider)
          .searchTemplates(query: query);
      if (!ref.mounted) return;
      state = state.copyWith(
        status: HugoScreenStatus.ready,
        templates: items,
        clearError: true,
        clearTemplatesError: true,
        clearActionError: true,
      );
    } on HugoApiException catch (err) {
      if (!ref.mounted) return;
      if (err.isOffline) {
        state = state.copyWith(
          status: HugoScreenStatus.offline,
          errorMessage: err.message,
          templatesError: err.message,
        );
        return;
      }
      final formatted = _formatError(err);
      state = state.copyWith(
        status: state.mode == CreateBotMode.templates
            ? HugoScreenStatus.error
            : HugoScreenStatus.ready,
        errorMessage: formatted,
        templatesError: formatted,
        actionError: formatted,
      );
    } catch (_) {
      if (!ref.mounted) return;
      const msg = 'Unable to load registry templates. Retry to try again.';
      state = state.copyWith(
        status: state.mode == CreateBotMode.templates
            ? HugoScreenStatus.error
            : HugoScreenStatus.ready,
        templates: const <RegistryPlugin>[],
        errorMessage: msg,
        templatesError: msg,
        actionError: msg,
      );
    }
  }

  void setMode(CreateBotMode mode) {
    final nextStatus = mode == CreateBotMode.templates &&
            state.templatesError != null &&
            state.templates.isEmpty
        ? HugoScreenStatus.error
        : (state.status == HugoScreenStatus.error
            ? HugoScreenStatus.ready
            : state.status);
    state = state.copyWith(
      mode: mode,
      status: nextStatus,
      clearActionError: true,
    );
  }

  /// Processes a plain-English job description (`newbot-describe-send`),
  /// generating clarifying [HugoQuestionCard] items and a proposed [BotDraft].
  void submitDescription(String description) {
    final trimmed = description.trim();
    if (trimmed.isEmpty) {
      state = state.copyWith(
        actionError: 'Describe the job you want this bot to handle.',
      );
      return;
    }

    final proposedName = _proposeBotName(trimmed);
    final clarifications = <CreateBotClarification>[
      const CreateBotClarification(
        id: 'approval_mode',
        prompt: 'How should this bot handle approvals before side effects?',
        options: <String>['ask', 'auto', 'full'],
      ),
      const CreateBotClarification(
        id: 'placement',
        prompt: 'Where should this bot run its computer and browser sessions?',
        options: <String>['host', 'companion', 'host_with_failover'],
      ),
    ];

    state = state.copyWith(
      status: HugoScreenStatus.ready,
      mode: CreateBotMode.describe,
      jobDescription: trimmed,
      clarifications: List<CreateBotClarification>.unmodifiable(clarifications),
      draft: BotDraft(
        name: proposedName,
        instructions: trimmed,
        approvalMode: 'ask',
        placement: 'host',
        mainModel: 'cloud:xai/grok-4',
        computerModel: 'cloud:xai/grok-2-vision-1212',
        idempotencyKey: _newIdempotencyKey('create-bot'),
      ),
      clearActionError: true,
      actionNotice: 'Draft prepared. Review answers and create your bot.',
    );
  }

  /// Applies an answer from an inline `HugoQuestionCard`.
  void answerClarification(String questionId, String answer) {
    final updatedQuestions = state.clarifications
        .map(
          (CreateBotClarification q) =>
              q.id == questionId ? q.copyWith(answer: answer) : q,
        )
        .toList(growable: false);

    var nextDraft = state.draft;
    if (nextDraft != null) {
      if (questionId == 'approval_mode') {
        nextDraft = nextDraft.copyWith(approvalMode: answer);
      } else if (questionId == 'placement') {
        nextDraft = nextDraft.copyWith(placement: answer);
      }
    }

    state = state.copyWith(
      clarifications:
          List<CreateBotClarification>.unmodifiable(updatedQuestions),
      draft: nextDraft,
      clearActionError: true,
    );
  }

  void updateDraftName(String name) {
    final current = state.draft;
    if (current == null) return;
    state = state.copyWith(draft: current.copyWith(name: name));
  }

  /// Prefills the proposed [BotDraft] from a registry template (`newbot-template`).
  void selectTemplate(RegistryPlugin template) {
    final rawName = template.name?.trim().isNotEmpty == true
        ? template.name!.trim()
        : 'Starter Bot';
    final shortName =
        rawName.contains('/') ? rawName.split('/').last : rawName;
    final displayName = _titleCase(shortName.replaceAll('-', ' '));
    final instructions = template.description?.trim().isNotEmpty == true
        ? template.description!.trim()
        : 'Assist the team using the $rawName template.';

    state = state.copyWith(
      status: HugoScreenStatus.ready,
      draft: BotDraft(
        name: displayName,
        instructions: instructions,
        approvalMode: 'ask',
        placement: 'host',
        mainModel: 'cloud:xai/grok-4',
        computerModel: 'cloud:xai/grok-2-vision-1212',
        idempotencyKey: _newIdempotencyKey('template-bot'),
        sourceTemplate: rawName,
      ),
      clearActionError: true,
      actionNotice: 'Template "$rawName" loaded into bot draft.',
    );
  }

  /// Creates the drafted bot via `createBot` with an `Idempotency-Key` and
  /// creates its initial conversation so the screen can open `S03` Chat.
  Future<CreatedBotNavigation?> acceptAndCreate() async {
    final draft = state.draft;
    if (draft == null) {
      state = state.copyWith(
        actionError: 'Describe a job or choose a template before creating a bot.',
      );
      return null;
    }
    if (draft.name.trim().isEmpty) {
      state = state.copyWith(actionError: 'Bot name cannot be empty.');
      return null;
    }
    if (state.submitting) return null;

    state = state.copyWith(
      submitting: true,
      clearActionError: true,
      clearActionNotice: true,
    );
    try {
      final bot = await ref.read(botRepositoryProvider).createBot(
            draft.toCreatePayload(),
            idempotencyKey: draft.idempotencyKey,
          );
      final convId = await _openInitialConversation(bot);
      if (!ref.mounted) return null;
      final nav = CreatedBotNavigation(bot: bot, conversationId: convId);
      state = state.copyWith(
        submitting: false,
        lastCreated: nav,
        actionNotice: 'Created bot "${bot.name ?? bot.id}".',
      );
      return nav;
    } on HugoApiException catch (err) {
      if (!ref.mounted) return null;
      state = state.copyWith(
        submitting: false,
        actionError: _formatError(err),
      );
      return null;
    }
  }

  /// Validates pasted JSON and calls `importBot` (`newbot-import`).
  Future<CreatedBotNavigation?> importBotJson(String rawJson) async {
    final trimmed = rawJson.trim();
    if (trimmed.isEmpty) {
      state = state.copyWith(
        actionError: 'Paste an exported bot JSON document before importing.',
      );
      return null;
    }
    Object? decoded;
    try {
      decoded = jsonDecode(trimmed);
    } on FormatException catch (err) {
      state = state.copyWith(
        actionError: 'Invalid JSON: ${err.message}',
      );
      return null;
    }
    if (decoded is! Map) {
      state = state.copyWith(
        actionError: 'Imported bot payload must be a JSON object.',
      );
      return null;
    }
    final payload = Map<String, Object?>.from(decoded);
    if (state.submitting) return null;

    state = state.copyWith(
      submitting: true,
      clearActionError: true,
      clearActionNotice: true,
    );
    try {
      final bot = await ref.read(botRepositoryProvider).importBot(
            payload,
            idempotencyKey: _newIdempotencyKey('import-bot'),
          );
      final convId = await _openInitialConversation(bot);
      if (!ref.mounted) return null;
      final nav = CreatedBotNavigation(bot: bot, conversationId: convId);
      state = state.copyWith(
        submitting: false,
        lastCreated: nav,
        actionNotice: 'Imported bot "${bot.name ?? bot.id}".',
      );
      return nav;
    } on HugoApiException catch (err) {
      if (!ref.mounted) return null;
      state = state.copyWith(
        submitting: false,
        actionError: _formatError(err),
      );
      return null;
    }
  }

  Future<String> _openInitialConversation(Bot bot) async {
    final botId = bot.id;
    if (botId == null || botId.isEmpty) return 'new';
    try {
      final conv = await ref
          .read(conversationRepositoryProvider)
          .createConversation(
            botId,
            <String, Object?>{'title': 'Welcome'},
            idempotencyKey: _newIdempotencyKey('welcome-conv'),
          );
      if (conv.id != null && conv.id!.isNotEmpty) {
        return conv.id!;
      }
    } catch (_) {
      // Fall back to 'new' conversation route if initial creation fails.
    }
    return 'new';
  }

  void setStateForTesting(CreateBotState next) {
    state = next;
  }

  static String _proposeBotName(String description) {
    final words = description
        .replaceAll(RegExp(r'[^a-zA-Z0-9\s]'), ' ')
        .split(RegExp(r'\s+'))
        .where((String w) => w.length > 2)
        .take(3)
        .toList(growable: false);
    if (words.isEmpty) return 'New Assistant';
    return _titleCase(words.join(' '));
  }

  static String _titleCase(String input) {
    return input
        .split(RegExp(r'\s+'))
        .where((String w) => w.isNotEmpty)
        .map((String w) => '${w[0].toUpperCase()}${w.substring(1).toLowerCase()}')
        .join(' ');
  }

  static String _newIdempotencyKey(String prefix) {
    final ts = DateTime.now().toUtc().microsecondsSinceEpoch.toRadixString(36);
    final salt = _rng.nextInt(1 << 30).toRadixString(36);
    return '$prefix-$ts-$salt';
  }

  String _formatError(Object err) {
    if (err is HugoApiException) {
      if (err.statusCode == 403) {
        return 'Permission denied (403). You do not have permission to create bots.';
      }
      if (err.statusCode == 409) {
        return 'A bot with that slug already exists (409). Try another name.';
      }
      return err.message;
    }
    return 'Could not create bot.';
  }
}

final createBotControllerProvider =
    NotifierProvider<CreateBotController, CreateBotState>(
  CreateBotController.new,
);
