import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:crypto/crypto.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/events.gen.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_chat/hugo_chat.dart';
import 'package:meta/meta.dart';

import '../../app/screen_state.dart';
import '../../data/data.dart';

/// Route arguments uniquely identifying one chat screen instance (`S03`).
@immutable
class ChatRouteKey {
  const ChatRouteKey({
    required this.botId,
    required this.conversationId,
  });

  final String botId;
  final String conversationId;

  @override
  bool operator ==(Object other) =>
      identical(this, other) ||
      other is ChatRouteKey &&
          other.botId == botId &&
          other.conversationId == conversationId;

  @override
  int get hashCode => Object.hash(botId, conversationId);
}

/// File payload returned by [ChatFilePicker] prior to `createBlobUpload`.
@immutable
class ChatPickedFile {
  const ChatPickedFile({
    required this.name,
    required this.contentType,
    required this.bytes,
  });

  final String name;
  final String contentType;
  final List<int> bytes;
}

typedef ChatFilePicker = Future<ChatPickedFile?> Function();

/// Injectable file picker callback for `Key('attach-file')` so desktop/mobile
/// pickers and widget tests share one upload pipeline (`createBlobUpload`).
final chatFilePickerProvider = Provider<ChatFilePicker>(
  (ref) => () async => ChatPickedFile(
        name: 'context-note.txt',
        contentType: 'text/plain',
        bytes: utf8.encode('Attached context from HUGO chat'),
      ),
);

/// Controls whether `FL-CHAT` automatically fetches bot details, conversation
/// list, and inference models on build.
final chatAutoLoadProvider = Provider<bool>((ref) => true);

/// Optional organization model policy lock mode (`cloud_auto_only` under CR-010).
final chatModelLockModeProvider = Provider<String?>((ref) => null);

/// Staged file attachment backed by a generated [Blob] upload receipt.
@immutable
class ChatStagedAttachment {
  const ChatStagedAttachment({
    required this.attachment,
    required this.blob,
  });

  final HugoAttachment attachment;
  final Blob blob;
}

/// Immutable view state for `S03` Chat (`FL-CHAT`).
@immutable
class ChatScreenState {
  const ChatScreenState({
    required this.botId,
    required this.conversationId,
    required this.status,
    required this.stream,
    this.bot,
    this.conversations = const <Conversation>[],
    this.stagedAttachments = const <ChatStagedAttachment>[],
    this.modelOptions = const <HugoModelOption>[],
    this.selectedModelId,
    this.selectionMode = ModelSelectionModeEnum.cloud,
    this.approvalMode = HugoApprovalMode.ask,
    this.busyAction = false,
    this.errorMessage,
    this.actionError,
    this.actionNotice,
    this.lockMode,
  });

  final String botId;
  final String conversationId;
  final HugoScreenStatus status;
  final RunStreamState stream;
  final Bot? bot;
  final List<Conversation> conversations;
  final List<ChatStagedAttachment> stagedAttachments;
  final List<HugoModelOption> modelOptions;
  final String? selectedModelId;
  final ModelSelectionModeEnum selectionMode;
  final HugoApprovalMode approvalMode;
  final bool busyAction;
  final String? errorMessage;
  final String? actionError;
  final String? actionNotice;
  final String? lockMode;

  bool get isCloudAutoLocked => lockMode == 'cloud_auto_only';

  ActiveRunItem? get activeRun {
    for (final run in stream.runs.values.toList().reversed) {
      if (run.status == 'running' ||
          run.status == 'streaming' ||
          run.status == 'started' ||
          run.status == 'queued') {
        return run;
      }
    }
    return null;
  }

  ActiveRunItem? get latestFinishedRun {
    for (final run in stream.runs.values.toList().reversed) {
      if (run.status == 'finished' ||
          run.status == 'completed' ||
          run.status == 'cancelled' ||
          run.status == 'failed') {
        return run;
      }
    }
    return null;
  }

  String get displayBotName {
    final name = bot?.name?.trim();
    if (name != null && name.isNotEmpty) return name;
    return botId;
  }

  String get resolvedModelLabel {
    if (isCloudAutoLocked) return 'CLOUD (Managed)';
    final activeModel = activeRun?.model ?? latestFinishedRun?.usage?.model;
    if (activeModel != null && activeModel.isNotEmpty) {
      return activeModel;
    }
    if (selectedModelId != null && selectedModelId!.isNotEmpty) {
      return selectedModelId!;
    }
    return switch (selectionMode) {
      ModelSelectionModeEnum.cloud => 'CLOUD · hugo/smart',
      ModelSelectionModeEnum.profile => 'PROFILE',
      ModelSelectionModeEnum.manual => 'MANUAL',
    };
  }

  ChatScreenState copyWith({
    HugoScreenStatus? status,
    RunStreamState? stream,
    Bot? bot,
    List<Conversation>? conversations,
    List<ChatStagedAttachment>? stagedAttachments,
    List<HugoModelOption>? modelOptions,
    String? selectedModelId,
    ModelSelectionModeEnum? selectionMode,
    HugoApprovalMode? approvalMode,
    bool? busyAction,
    String? errorMessage,
    bool clearError = false,
    String? actionError,
    bool clearActionError = false,
    String? actionNotice,
    bool clearActionNotice = false,
    String? lockMode,
  }) {
    return ChatScreenState(
      botId: botId,
      conversationId: conversationId,
      status: status ?? this.status,
      stream: stream ?? this.stream,
      bot: bot ?? this.bot,
      conversations: conversations ?? this.conversations,
      stagedAttachments: stagedAttachments ?? this.stagedAttachments,
      modelOptions: modelOptions ?? this.modelOptions,
      selectedModelId: selectedModelId ?? this.selectedModelId,
      selectionMode: selectionMode ?? this.selectionMode,
      approvalMode: approvalMode ?? this.approvalMode,
      busyAction: busyAction ?? this.busyAction,
      errorMessage: clearError ? null : (errorMessage ?? this.errorMessage),
      actionError:
          clearActionError ? null : (actionError ?? this.actionError),
      actionNotice:
          clearActionNotice ? null : (actionNotice ?? this.actionNotice),
      lockMode: lockMode ?? this.lockMode,
    );
  }
}

List<HugoModelOption> defaultChatModelOptions() =>
    const <HugoModelOption>[
      HugoModelOption(
        id: 'hugo/smart',
        label: 'hugo/smart',
        roleLabel: 'Cloud',
      ),
      HugoModelOption(
        id: 'hugo/fast',
        label: 'hugo/fast',
        roleLabel: 'Cloud',
      ),
      HugoModelOption(
        id: 'cloud:xai/grok-4',
        label: 'xAI · grok-4',
        roleLabel: 'Cloud',
      ),
      HugoModelOption(
        id: 'cloud:anthropic/claude-sonnet-4-6',
        label: 'Anthropic · claude-sonnet-4-6',
        roleLabel: 'Cloud',
      ),
    ];

HugoApprovalMode parseApprovalMode(String? raw) {
  switch ((raw ?? '').trim().toLowerCase()) {
    case 'auto':
      return HugoApprovalMode.auto;
    case 'full':
    case 'strict':
      return HugoApprovalMode.strict;
    default:
      return HugoApprovalMode.ask;
  }
}

String serializeApprovalMode(HugoApprovalMode mode) {
  switch (mode) {
    case HugoApprovalMode.ask:
      return 'ask';
    case HugoApprovalMode.auto:
      return 'auto';
    case HugoApprovalMode.strict:
      return 'full';
  }
}

/// Controls whether `FL-CHAT` attaches to the live WebSocket `chatSessionProvider`.
final chatUseLiveSessionProvider = Provider<bool>(
  (ref) => HttpOverrides.current == null,
);

/// Riverpod controller powering `S03` Chat (`FL-CHAT`).
class ChatController extends Notifier<ChatScreenState> {
  ChatController(this.routeKey);

  final ChatRouteKey routeKey;
  StreamSubscription<CachedSnapshot<Bot?>>? _botSub;
  StreamSubscription<CachedSnapshot<List<Conversation>>>? _convSub;
  StreamSubscription<CachedSnapshot<List<ChatMessageItem>>>? _msgSub;

  @override
  ChatScreenState build() {
    ref.onDispose(() {
      unawaited(_botSub?.cancel());
      unawaited(_convSub?.cancel());
      unawaited(_msgSub?.cancel());
      _botSub = null;
      _convSub = null;
      _msgSub = null;
    });

    final lockMode = ref.watch(chatModelLockModeProvider);
    final autoLoad = ref.watch(chatAutoLoadProvider);
    final useLiveSession = ref.watch(chatUseLiveSessionProvider);

    if (autoLoad) {
      if (useLiveSession) {
        ref.listen<AsyncValue<RunStreamState>>(
          chatSessionProvider(routeKey.conversationId),
          (prev, next) {
            _applySessionAsync(next);
          },
        );
      }
      Future<void>.microtask(() {
        if (!ref.mounted) return;
        _subscribeMetadata();
        if (!useLiveSession) {
          _subscribeDirectMessages();
        }
      });
    }

    final initialSession = (autoLoad && useLiveSession)
        ? ref.read(chatSessionProvider(routeKey.conversationId))
        : AsyncValue<RunStreamState>.data(
            RunStreamState.initial(routeKey.conversationId),
          );

    return _stateFromAsync(
      initialSession,
      base: ChatScreenState(
        botId: routeKey.botId,
        conversationId: routeKey.conversationId,
        status: autoLoad ? HugoScreenStatus.loading : HugoScreenStatus.ready,
        stream: RunStreamState.initial(routeKey.conversationId),
        modelOptions: defaultChatModelOptions(),
        selectedModelId: 'hugo/smart',
        lockMode: lockMode,
      ),
    );
  }

  void _subscribeDirectMessages() {
    unawaited(_msgSub?.cancel());
    _msgSub = ref
        .read(conversationRepositoryProvider)
        .watchMessages(routeKey.conversationId)
        .listen(
      (CachedSnapshot<List<ChatMessageItem>> snapshot) {
        if (!ref.mounted) return;
        final merged = state.stream.mergeMessages(
          snapshot.data,
          isOffline: snapshot.isOffline,
          offlineBanner: snapshot.isOffline
              ? RunStreamState.defaultOfflineBanner
              : null,
          lastSyncedAt: snapshot.lastSyncedAt,
        );
        _applySessionAsync(AsyncValue<RunStreamState>.data(merged));
      },
      onError: (Object err, StackTrace st) {
        if (!ref.mounted) return;
        _applySessionAsync(AsyncValue<RunStreamState>.error(err, st));
      },
    );
  }

  void _subscribeMetadata() {
    unawaited(_botSub?.cancel());
    unawaited(_convSub?.cancel());

    _botSub = ref.read(botRepositoryProvider).watchBot(routeKey.botId).listen(
      (CachedSnapshot<Bot?> snapshot) {
        if (!ref.mounted) return;
        final bot = snapshot.data;
        if (bot == null) return;
        final defaultSel = bot.defaultSelection;
        state = state.copyWith(
          bot: bot,
          approvalMode: parseApprovalMode(bot.approvalMode),
          selectionMode: defaultSel?.mode ?? state.selectionMode,
          selectedModelId: defaultSel?.modelRef ?? _extractMainModel(bot) ?? state.selectedModelId,
        );
      },
      onError: (_) {},
    );

    _convSub = ref
        .read(conversationRepositoryProvider)
        .watchConversations(routeKey.botId)
        .listen(
      (CachedSnapshot<List<Conversation>> snapshot) {
        if (!ref.mounted) return;
        state = state.copyWith(conversations: snapshot.data);
      },
      onError: (_) {},
    );

    unawaited(_loadModels());
  }

  Future<void> _loadModels() async {
    try {
      final page = await ref.read(inferenceRepositoryProvider).listModels();
      if (!ref.mounted || page.data.isEmpty) return;
      final options = <HugoModelOption>[];
      for (final row in page.data) {
        final id = (row['id'] ?? row['model_ref'] ?? row['model'] ?? '').toString();
        if (id.isEmpty) continue;
        final provider = (row['provider'] ?? 'cloud').toString();
        final label = (row['display_name'] ?? row['name'] ?? id).toString();
        options.add(
          HugoModelOption(
            id: id,
            label: label,
            roleLabel: provider,
          ),
        );
      }
      if (options.isNotEmpty) {
        state = state.copyWith(
          modelOptions: List<HugoModelOption>.unmodifiable(options),
        );
      }
    } catch (_) {
      // Keep default model options when catalog lookup is unavailable.
    }
  }

  void _applySessionAsync(AsyncValue<RunStreamState> next) {
    if (!ref.mounted) return;
    state = _stateFromAsync(next, base: state);
  }

  ChatScreenState _stateFromAsync(
    AsyncValue<RunStreamState> next, {
    required ChatScreenState base,
  }) {
    return next.when(
      loading: () => base.copyWith(
        status: base.stream.messages.isEmpty
            ? HugoScreenStatus.loading
            : base.status,
      ),
      error: (Object err, StackTrace _) {
        final apiErr = err is HugoApiException ? err : null;
        if (apiErr != null && apiErr.isOffline) {
          return base.copyWith(
            status: HugoScreenStatus.offline,
            errorMessage: apiErr.message,
          );
        }
        return base.copyWith(
          status: HugoScreenStatus.error,
          errorMessage: _formatError(err),
        );
      },
      data: (RunStreamState stream) {
        final HugoScreenStatus resolved;
        if (stream.isOffline) {
          resolved = HugoScreenStatus.offline;
        } else if (stream.messages.isEmpty &&
            stream.runs.isEmpty &&
            stream.approvals.isEmpty &&
            stream.questions.isEmpty) {
          resolved = HugoScreenStatus.empty;
        } else {
          resolved = HugoScreenStatus.ready;
        }
        return base.copyWith(
          status: resolved,
          stream: stream,
          clearError: true,
        );
      },
    );
  }

  void refresh() {
    if (ref.read(chatAutoLoadProvider)) {
      if (ref.read(chatUseLiveSessionProvider)) {
        ref
            .read(chatSessionProvider(routeKey.conversationId).notifier)
            .refresh();
      } else {
        _subscribeDirectMessages();
      }
      _subscribeMetadata();
    }
  }

  /// Sends a message (`composer-send`) with staged attachments and
  /// `Idempotency-Key`.
  Future<bool> sendMessage(
    String text,
    List<HugoAttachment> attachments,
  ) async {
    final trimmed = text.trim();
    if (trimmed.isEmpty && state.stagedAttachments.isEmpty) return false;
    state = state.copyWith(
      busyAction: true,
      clearActionError: true,
      clearActionNotice: true,
    );

    final blocks = <Map<String, Object?>>[
      if (trimmed.isNotEmpty)
        <String, Object?>{'kind': 'text', 'text': trimmed},
      for (final staged in state.stagedAttachments)
        <String, Object?>{
          'kind': 'file',
          'ref': staged.blob.sha256,
          'mime_type': staged.blob.contentType,
          'text': staged.attachment.name,
        },
    ];

    final body = <String, Object?>{
      'role': 'user',
      if (trimmed.isNotEmpty) 'text': trimmed,
      'blocks': blocks,
      if (!state.isCloudAutoLocked && state.selectedModelId != null)
        'model_selection': ModelSelection(
          mode: state.selectionMode,
          modelRef: state.selectionMode == ModelSelectionModeEnum.manual
              ? state.selectedModelId
              : null,
        ).toJson(),
    };

    try {
      await ref
          .read(conversationRepositoryProvider)
          .sendMessage(routeKey.conversationId, body);
      if (!ref.mounted) return false;

      // Optimistically show the user message immediately if the stream has not
      // emitted the server echo yet.
      final optimistic = ChatMessageItem(
        id: 'local_${DateTime.now().microsecondsSinceEpoch}',
        conversationId: routeKey.conversationId,
        role: 'user',
        blocks: <EventMessageBlock>[
          if (trimmed.isNotEmpty) EventMessageBlock(kind: 'text', text: trimmed),
          for (final staged in state.stagedAttachments)
            EventMessageBlock(
              kind: 'file',
              ref: staged.blob.sha256,
              mimeType: staged.blob.contentType,
              text: staged.attachment.name,
            ),
        ],
        createdAt: DateTime.now().toUtc(),
      );
      final merged = state.stream.mergeMessages(<ChatMessageItem>[optimistic]);
      state = state.copyWith(
        status: merged.isOffline
            ? HugoScreenStatus.offline
            : HugoScreenStatus.ready,
        stream: merged,
        stagedAttachments: const <ChatStagedAttachment>[],
        busyAction: false,
        actionNotice: 'Message sent.',
      );
      return true;
    } on HugoApiException catch (err) {
      if (!ref.mounted) return false;
      state = state.copyWith(
        busyAction: false,
        actionError: _formatError(err),
      );
      return false;
    }
  }

  /// Cancels the active run (`run-cancel`).
  Future<bool> cancelActiveRun() async {
    final active = state.activeRun;
    if (active == null) return false;
    state = state.copyWith(
      busyAction: true,
      clearActionError: true,
      clearActionNotice: true,
    );
    try {
      await ref.read(conversationRepositoryProvider).cancelRun(active.runId);
      if (!ref.mounted) return false;
      final updatedRuns = Map<String, ActiveRunItem>.unmodifiable(
        <String, ActiveRunItem>{
          ...state.stream.runs,
          active.runId: active.copyWith(
            status: 'cancelled',
            endedAt: DateTime.now().toUtc(),
          ),
        },
      );
      state = state.copyWith(
        busyAction: false,
        stream: RunStreamState(
          conversationId: state.stream.conversationId,
          messages: state.stream.messages,
          runs: updatedRuns,
          toolActivities: state.stream.toolActivities,
          approvals: state.stream.approvals,
          questions: state.stream.questions,
          lastSeqByDevice: state.stream.lastSeqByDevice,
          seenEventKeys: state.stream.seenEventKeys,
          compactedFloorByDevice: state.stream.compactedFloorByDevice,
          highestFence: state.stream.highestFence,
          appliedEventCount: state.stream.appliedEventCount,
          isOffline: state.stream.isOffline,
          offlineBanner: state.stream.offlineBanner,
          lastSyncedAt: state.stream.lastSyncedAt,
        ),
        actionNotice: 'Run cancelled.',
      );
      return true;
    } on HugoApiException catch (err) {
      if (!ref.mounted) return false;
      state = state.copyWith(
        busyAction: false,
        actionError: _formatError(err),
      );
      return false;
    }
  }

  /// Starts a new conversation for the current bot (`conv-new`).
  Future<Conversation?> createNewConversation() async {
    state = state.copyWith(
      busyAction: true,
      clearActionError: true,
      clearActionNotice: true,
    );
    try {
      final conv = await ref
          .read(conversationRepositoryProvider)
          .createConversation(routeKey.botId, <String, Object?>{
        'title': 'New conversation',
      });
      if (!ref.mounted) return null;
      final nextList = <Conversation>[
        conv,
        for (final c in state.conversations)
          if (c.id != conv.id) c,
      ];
      state = state.copyWith(
        conversations: List<Conversation>.unmodifiable(nextList),
        busyAction: false,
        actionNotice: 'Started new conversation.',
      );
      return conv;
    } on HugoApiException catch (err) {
      if (!ref.mounted) return null;
      state = state.copyWith(
        busyAction: false,
        actionError: _formatError(err),
      );
      return null;
    }
  }

  /// Uploads and stages a file attachment (`attach-file`) via
  /// `BlobsRepository.createBlobUpload`.
  Future<bool> attachFile() async {
    final picker = ref.read(chatFilePickerProvider);
    final picked = await picker();
    if (picked == null || !ref.mounted) return false;

    state = state.copyWith(
      busyAction: true,
      clearActionError: true,
      clearActionNotice: true,
    );

    final digest = sha256.convert(picked.bytes).toString();
    try {
      final blob = await ref.read(blobsRepositoryProvider).createBlobUpload(
        <String, Object?>{
          'sha256': digest,
          'size': picked.bytes.length,
          'content_type': picked.contentType,
          'filename': picked.name,
        },
      );
      if (!ref.mounted) return false;
      final sizeKb = (picked.bytes.length / 1024).toStringAsFixed(1);
      final staged = ChatStagedAttachment(
        attachment: HugoAttachment(
          id: blob.sha256,
          name: picked.name,
          sizeLabel: '$sizeKb KB',
        ),
        blob: blob,
      );
      state = state.copyWith(
        stagedAttachments: List<ChatStagedAttachment>.unmodifiable(
          <ChatStagedAttachment>[...state.stagedAttachments, staged],
        ),
        busyAction: false,
        actionNotice: 'Attached ${picked.name}.',
      );
      return true;
    } on HugoApiException catch (err) {
      if (!ref.mounted) return false;
      state = state.copyWith(
        busyAction: false,
        actionError: _formatError(err),
      );
      return false;
    }
  }

  void removeAttachment(HugoAttachment attachment) {
    state = state.copyWith(
      stagedAttachments: state.stagedAttachments
          .where((ChatStagedAttachment s) => s.attachment.id != attachment.id)
          .toList(growable: false),
    );
  }

  Future<void> selectModel(HugoModelOption option) async {
    if (state.isCloudAutoLocked) return;
    final nextMode = option.id.startsWith('hugo/')
        ? ModelSelectionModeEnum.cloud
        : ModelSelectionModeEnum.manual;
    state = state.copyWith(
      selectedModelId: option.id,
      selectionMode: nextMode,
      actionNotice: 'Model set to ${option.label}.',
      clearActionError: true,
    );
  }

  Future<void> selectApprovalMode(HugoApprovalMode mode) async {
    state = state.copyWith(
      approvalMode: mode,
      clearActionError: true,
    );
    try {
      await ref.read(botRepositoryProvider).updateBot(
        routeKey.botId,
        <String, Object?>{'approval_mode': serializeApprovalMode(mode)},
      );
      if (!ref.mounted) return;
      state = state.copyWith(
        actionNotice: 'Approval mode set to ${mode.displayLabel}.',
      );
    } on HugoApiException catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(actionError: _formatError(err));
    }
  }

  Future<void> answerApproval(
    String approvalId,
    HugoApprovalAnswer answer,
  ) async {
    final wireAnswer = switch (answer) {
      HugoApprovalAnswer.allowOnce => 'allow_once',
      HugoApprovalAnswer.allowConversation => 'allow_conversation',
      HugoApprovalAnswer.allowAlways => 'allow_always',
      HugoApprovalAnswer.deny => 'deny',
    };
    await ref.read(approvalRepositoryProvider).answerApproval(
      approvalId,
      <String, Object?>{'answer': wireAnswer},
    );
  }

  /// Applies a live AsyncAPI [HugoEvent] directly into the chat stream state.
  void applyEvent(HugoEvent event) {
    final nextStream = state.stream.reduce(event);
    final nextStatus = nextStream.isOffline
        ? HugoScreenStatus.offline
        : HugoScreenStatus.ready;
    state = state.copyWith(
      status: nextStatus,
      stream: nextStream,
      clearError: true,
    );
  }

  void setStateForTesting(ChatScreenState next) {
    state = next;
  }

  String? _extractMainModel(Bot bot) {
    final models = bot.models;
    if (models is Map) {
      final main = models['main'];
      if (main is String && main.isNotEmpty) return main;
    }
    return null;
  }

  String _formatError(Object err) {
    if (err is HugoApiException) {
      if (err.statusCode == 403) {
        return 'Permission denied (403). You cannot perform this action in this conversation.';
      }
      if (err.statusCode == 404) {
        return 'Conversation or bot not found (404).';
      }
      return err.message;
    }
    return 'Chat request failed.';
  }
}

final chatControllerProvider = NotifierProvider.family<ChatController,
    ChatScreenState, ChatRouteKey>(
  ChatController.new,
);
