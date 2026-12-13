import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'package:crypto/crypto.dart';
import 'package:dio/dio.dart';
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

/// Uploads raw attachment bytes to the presigned or server-supplied upload URL
/// returned by step 1 of `POST /api/v1/blobs/uploads` without leaking
/// cloud bearer credentials (`extra: {'secure': []}`).
typedef ChatBlobByteUploader = Future<void> Function({
  required Uri uploadUrl,
  required String method,
  required Map<String, String> headers,
  required List<int> bytes,
  required String contentType,
});

/// Validates canonical CR-010 `model_ref` format (`cloud:<provider>/<model>`
/// or `local:<engine>/<model>`).
bool isCanonicalModelRef(String? raw) {
  if (raw == null) return false;
  final trimmed = raw.trim();
  return RegExp(r'^(cloud|local):[^/\s]+/[^\s]+$').hasMatch(trimmed);
}

/// Injectable file picker callback for `Key('attach-file')` so desktop/mobile
/// pickers and widget tests share one upload pipeline (`createBlobUpload`).
final chatFilePickerProvider = Provider<ChatFilePicker>(
  (ref) => () async => ChatPickedFile(
        name: 'context-note.txt',
        contentType: 'text/plain',
        bytes: utf8.encode('Attached context from HUGO chat'),
      ),
);

/// Default 2nd-step byte uploader using a dedicated, unauthenticated [Dio]
/// instance (zero auth interceptors, zero local-socket pinning, no redirects)
/// so presigned object-storage URLs never receive `Authorization: Bearer` even
/// on a `401` retry and signed `Content-Type` headers are preserved verbatim.
final chatBlobByteUploaderProvider = Provider<ChatBlobByteUploader>((ref) {
  final dio = Dio(
    BaseOptions(
      connectTimeout: const Duration(seconds: 15),
      sendTimeout: const Duration(minutes: 2),
      receiveTimeout: const Duration(seconds: 30),
      followRedirects: false,
      responseType: ResponseType.plain,
    ),
  );
  ref.onDispose(() => dio.close(force: true));
  return ({
    required Uri uploadUrl,
    required String method,
    required Map<String, String> headers,
    required List<int> bytes,
    required String contentType,
  }) async {
    final scheme = uploadUrl.scheme.toLowerCase();
    if (!uploadUrl.isAbsolute ||
        uploadUrl.host.isEmpty ||
        (scheme != 'https' && scheme != 'http')) {
      throw const HugoApiException(
        message: 'Blob upload URL must be an absolute presigned URL.',
      );
    }
    final payload = bytes is Uint8List ? bytes : Uint8List.fromList(bytes);
    final hasCt =
        headers.keys.any((String k) => k.toLowerCase() == 'content-type');
    final reqHeaders = <String, Object?>{
      for (final entry in headers.entries)
        if (entry.key.toLowerCase() != 'authorization' &&
            entry.key.toLowerCase() != 'content-length')
          entry.key: entry.value,
      if (!hasCt) Headers.contentTypeHeader: contentType,
      Headers.contentLengthHeader: payload.length,
    };
    try {
      await dio.requestUri<String>(
        uploadUrl,
        data: payload,
        options: Options(
          method: method.isEmpty ? 'PUT' : method.toUpperCase(),
          headers: reqHeaders,
        ),
      );
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  };
});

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
    this.selectedProfileId,
    this.selectedProfileText,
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
  final String? selectedProfileId;
  final String? selectedProfileText;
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
    return switch (selectionMode) {
      ModelSelectionModeEnum.cloud => 'CLOUD · Auto',
      ModelSelectionModeEnum.profile =>
        'PROFILE · ${selectedProfileText ?? selectedProfileId ?? 'Default'}',
      ModelSelectionModeEnum.manual =>
        (selectedModelId != null && selectedModelId!.isNotEmpty)
            ? selectedModelId!
            : 'MANUAL',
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
    bool clearSelectedModelId = false,
    String? selectedProfileId,
    bool clearSelectedProfileId = false,
    String? selectedProfileText,
    bool clearSelectedProfileText = false,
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
      selectedModelId: clearSelectedModelId
          ? null
          : (selectedModelId ?? this.selectedModelId),
      selectedProfileId: clearSelectedProfileId
          ? null
          : (selectedProfileId ?? this.selectedProfileId),
      selectedProfileText: clearSelectedProfileText
          ? null
          : (selectedProfileText ?? this.selectedProfileText),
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

/// Sentinel option id for automatic cloud routing (`ModelSelectionModeEnum.cloud`).
const String kCloudAutoOptionId = 'cloud:auto';

List<HugoModelOption> defaultChatModelOptions() =>
    const <HugoModelOption>[
      HugoModelOption(
        id: kCloudAutoOptionId,
        label: 'CLOUD · Auto',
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
      HugoModelOption(
        id: 'local:ollama/llama3.3',
        label: 'Local · ollama/llama3.3',
        roleLabel: 'Local',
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

@immutable
class _PendingSend {
  const _PendingSend(this.signature, this.baselineIds);

  final String signature;
  final Set<String> baselineIds;
}

/// Riverpod controller powering `S03` Chat (`FL-CHAT`).
class ChatController extends Notifier<ChatScreenState> {
  ChatController(this.routeKey);

  final ChatRouteKey routeKey;
  StreamSubscription<CachedSnapshot<Bot?>>? _botSub;
  StreamSubscription<CachedSnapshot<List<Conversation>>>? _convSub;
  StreamSubscription<CachedSnapshot<List<ChatMessageItem>>>? _msgSub;
  final Map<String, _PendingSend> _pendingSends = <String, _PendingSend>{};
  final Set<String> _claimedPersistedEchoIds = <String>{};
  int _optimisticSeq = 0;

  @override
  ChatScreenState build() {
    ref.onDispose(() {
      unawaited(_botSub?.cancel());
      unawaited(_convSub?.cancel());
      unawaited(_msgSub?.cancel());
      _botSub = null;
      _convSub = null;
      _msgSub = null;
      _pendingSends.clear();
      _claimedPersistedEchoIds.clear();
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
        selectedModelId: kCloudAutoOptionId,
        selectionMode: ModelSelectionModeEnum.cloud,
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
        final merged = _reconcileOptimisticMessages(
          state.stream.mergeMessages(
            snapshot.data,
            isOffline: snapshot.isOffline,
            offlineBanner: snapshot.isOffline
                ? RunStreamState.defaultOfflineBanner
                : null,
            lastSyncedAt: snapshot.lastSyncedAt,
          ),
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
        final nextMode = defaultSel?.mode ?? state.selectionMode;
        final candidateRef = defaultSel?.modelRef ?? _extractMainModel(bot);
        final resolvedId = nextMode == ModelSelectionModeEnum.cloud
            ? kCloudAutoOptionId
            : (isCanonicalModelRef(candidateRef)
                ? candidateRef
                : state.selectedModelId);
        state = state.copyWith(
          bot: bot,
          approvalMode: parseApprovalMode(bot.approvalMode),
          selectionMode: nextMode,
          selectedModelId: resolvedId,
          selectedProfileId: defaultSel?.profileId,
          clearSelectedProfileId: defaultSel?.profileId == null,
          selectedProfileText: defaultSel?.profileText,
          clearSelectedProfileText: defaultSel?.profileText == null,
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
      final options = <HugoModelOption>[
        const HugoModelOption(
          id: kCloudAutoOptionId,
          label: 'CLOUD · Auto',
          roleLabel: 'Cloud',
        ),
      ];
      final seen = <String>{kCloudAutoOptionId};
      for (final row in page.data) {
        final rawId =
            (row['model_ref'] ?? row['id'] ?? row['model'] ?? '').toString().trim();
        if (rawId.isEmpty) continue;
        final provider = (row['provider'] ?? 'cloud').toString().trim();
        final runtime = (row['runtime'] ?? 'cloud').toString().trim().toLowerCase();
        final canonicalId = isCanonicalModelRef(rawId)
            ? rawId
            : (rawId.contains('/')
                ? '${runtime == 'local' ? 'local' : 'cloud'}:$rawId'
                : '${runtime == 'local' ? 'local' : 'cloud'}:$provider/$rawId');
        if (!isCanonicalModelRef(canonicalId) || !seen.add(canonicalId)) {
          continue;
        }
        final label = (row['display_name'] ?? row['name'] ?? canonicalId).toString();
        options.add(
          HugoModelOption(
            id: canonicalId,
            label: label,
            roleLabel: runtime == 'local' ? 'Local' : provider,
          ),
        );
      }
      if (options.length > 1) {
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
    final reconciled = next.whenData(_reconcileOptimisticMessages);
    state = _stateFromAsync(reconciled, base: state);
  }

  /// Evicts an optimistic `local_*` user bubble only once a *new* persisted
  /// user message (not present in that send's pre-send `baselineIds`) arrives
  /// with a matching signature, preventing earlier duplicate messages in
  /// history from prematurely dropping newly sent bubbles.
  RunStreamState _reconcileOptimisticMessages(RunStreamState incoming) {
    final pendingOptimistic = <ChatMessageItem>[
      for (final msg in state.stream.messages)
        if (_isOptimisticUserMessage(msg) &&
            !incoming.messages.any((ChatMessageItem m) => m.id == msg.id))
          msg,
    ];
    final combined = pendingOptimistic.isEmpty
        ? incoming.messages
        : <ChatMessageItem>[...incoming.messages, ...pendingOptimistic];

    final persistedUserMessages = <ChatMessageItem>[
      for (final msg in combined)
        if (!_isOptimisticUserMessage(msg) &&
            msg.role.toLowerCase() == 'user')
          msg,
    ];
    final optimisticInOrder = <ChatMessageItem>[
      for (final msg in combined)
        if (_isOptimisticUserMessage(msg)) msg,
    ]..sort((ChatMessageItem a, ChatMessageItem b) =>
        a.createdAt.compareTo(b.createdAt));

    if (optimisticInOrder.isEmpty && pendingOptimistic.isEmpty) {
      return incoming;
    }

    if (incoming.conversationId != state.stream.conversationId) {
      _pendingSends.clear();
      _claimedPersistedEchoIds.clear();
    }

    final droppedOptimisticIds = <String>{};
    for (final opt in optimisticInOrder) {
      final pending = _pendingSends[opt.id];
      if (pending == null) continue;
      for (final persisted in persistedUserMessages) {
        if (_claimedPersistedEchoIds.contains(persisted.id)) continue;
        if (pending.baselineIds.contains(persisted.id)) continue;
        if (_messageMatchSignature(persisted) == pending.signature) {
          _claimedPersistedEchoIds.add(persisted.id);
          droppedOptimisticIds.add(opt.id);
          _pendingSends.remove(opt.id);
          break;
        }
      }
    }

    final changed =
        pendingOptimistic.isNotEmpty || droppedOptimisticIds.isNotEmpty;
    if (!changed) return incoming;

    final deduped = <ChatMessageItem>[
      for (final msg in combined)
        if (!droppedOptimisticIds.contains(msg.id)) msg,
    ];

    return RunStreamState(
      conversationId: incoming.conversationId,
      messages: List<ChatMessageItem>.unmodifiable(deduped),
      runs: incoming.runs,
      toolActivities: incoming.toolActivities,
      approvals: incoming.approvals,
      questions: incoming.questions,
      lastSeqByDevice: incoming.lastSeqByDevice,
      seenEventKeys: incoming.seenEventKeys,
      compactedFloorByDevice: incoming.compactedFloorByDevice,
      highestFence: incoming.highestFence,
      appliedEventCount: incoming.appliedEventCount,
      isOffline: incoming.isOffline,
      offlineBanner: incoming.offlineBanner,
      lastSyncedAt: incoming.lastSyncedAt,
    );
  }

  static bool _isOptimisticUserMessage(ChatMessageItem msg) =>
      msg.id.startsWith('local_') && msg.role.toLowerCase() == 'user';

  static String _messageMatchSignature(ChatMessageItem msg) {
    final text = msg.plainText.trim();
    final fileRefs = msg.blocks
        .where((EventMessageBlock b) => b.kind == 'file' && b.ref != null)
        .map((EventMessageBlock b) => b.ref!)
        .toList()
      ..sort();
    return '$text||${fileRefs.join(',')}';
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

    final selectionPayload = _buildSelectionPayload();
    final body = <String, Object?>{
      'role': 'user',
      if (trimmed.isNotEmpty) 'text': trimmed,
      'blocks': blocks,
      'selection': ?selectionPayload,
    };

    // Capture persisted message IDs before the network await so a server echo
    // arriving over WebSocket while `sendMessage` is in flight still reconciles
    // immediately without flashing a duplicate bubble.
    final baselineIds = <String>{
      for (final msg in state.stream.messages)
        if (!_isOptimisticUserMessage(msg)) msg.id,
    };

    try {
      await ref
          .read(conversationRepositoryProvider)
          .sendMessage(routeKey.conversationId, body);
      if (!ref.mounted) return false;

      // Optimistically show the user message immediately if the stream has not
      // emitted the server echo yet.
      final optimistic = ChatMessageItem(
        id: 'local_${DateTime.now().microsecondsSinceEpoch}_${++_optimisticSeq}',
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
      _pendingSends[optimistic.id] = _PendingSend(
        _messageMatchSignature(optimistic),
        baselineIds,
      );
      final merged = _reconcileOptimisticMessages(
        state.stream.mergeMessages(<ChatMessageItem>[optimistic]),
      );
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

  /// Builds a backend-valid CR-010 `selection` JSON map (`ValidateModelSelection`).
  Map<String, Object?>? _buildSelectionPayload() {
    if (state.isCloudAutoLocked) return null;
    switch (state.selectionMode) {
      case ModelSelectionModeEnum.cloud:
        return <String, Object?>{'mode': 'cloud'};
      case ModelSelectionModeEnum.profile:
        final profileId = state.selectedProfileId?.trim();
        final profileText = state.selectedProfileText?.trim();
        if (profileId != null && profileId.isNotEmpty) {
          return <String, Object?>{
            'mode': 'profile',
            'profile_id': profileId,
          };
        }
        if (profileText != null && profileText.isNotEmpty) {
          return <String, Object?>{
            'mode': 'profile',
            'profile_text': profileText,
          };
        }
        return null;
      case ModelSelectionModeEnum.manual:
        final refValue = state.selectedModelId?.trim();
        if (!isCanonicalModelRef(refValue)) return null;
        return <String, Object?>{
          'mode': 'manual',
          'model_ref': refValue,
        };
    }
  }

  /// Uploads and stages a file attachment (`attach-file`) via the 3-step
  /// `/api/v1/blobs/uploads` contract:
  /// 1. Request upload (`{sha256, size, content_type, filename}`)
  /// 2. If `!blob.exists`, upload raw bytes to `blob.uploadUrl` using
  ///    `blob.uploadMethod` & `blob.uploadHeaders` (without cloud auth)
  /// 3. Finalize (`{..., finalize: true}`) and stage the finalized [Blob].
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
    final nonce = DateTime.now().microsecondsSinceEpoch;
    final basePayload = <String, Object?>{
      'sha256': digest,
      'size': picked.bytes.length,
      'content_type': picked.contentType,
      'filename': picked.name,
    };
    try {
      final blobsRepo = ref.read(blobsRepositoryProvider);
      final initiated = await blobsRepo.createBlobUpload(
        basePayload,
        idempotencyKey: 'blob_init_${digest}_$nonce',
      );
      if (!ref.mounted) return false;

      var readyBlob = initiated;
      if (initiated.exists != true) {
        final rawUploadUrl = initiated.uploadUrl?.trim();
        if (rawUploadUrl == null || rawUploadUrl.isEmpty) {
          throw const HugoApiException(
            message: 'Blob upload URL was not provided by the server.',
          );
        }
        final targetUri = Uri.tryParse(rawUploadUrl);
        final targetScheme = targetUri?.scheme.toLowerCase();
        if (targetUri == null ||
            !targetUri.isAbsolute ||
            targetUri.host.isEmpty ||
            (targetScheme != 'https' && targetScheme != 'http')) {
          throw const HugoApiException(
            message: 'Blob upload URL must be an absolute presigned URL.',
          );
        }
        final uploader = ref.read(chatBlobByteUploaderProvider);
        await uploader(
          uploadUrl: targetUri,
          method: initiated.uploadMethod ?? 'PUT',
          headers: initiated.uploadHeaders ?? const <String, String>{},
          bytes: picked.bytes,
          contentType: picked.contentType,
        );
        if (!ref.mounted) return false;
        readyBlob = await blobsRepo.createBlobUpload(
          <String, Object?>{
            ...basePayload,
            'finalize': true,
          },
          idempotencyKey: 'blob_fin_${digest}_$nonce',
        );
        if (!ref.mounted) return false;
      }

      final sizeKb = (picked.bytes.length / 1024).toStringAsFixed(1);
      final staged = ChatStagedAttachment(
        attachment: HugoAttachment(
          id: readyBlob.sha256,
          name: picked.name,
          sizeLabel: '$sizeKb KB',
        ),
        blob: readyBlob,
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
    } catch (_) {
      if (!ref.mounted) return false;
      state = state.copyWith(
        busyAction: false,
        actionError: 'Unable to attach file.',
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

  Future<void> selectCloudMode() async {
    if (state.isCloudAutoLocked) return;
    state = state.copyWith(
      selectionMode: ModelSelectionModeEnum.cloud,
      selectedModelId: kCloudAutoOptionId,
      clearSelectedProfileId: true,
      clearSelectedProfileText: true,
      actionNotice: 'Model routing set to CLOUD · Auto.',
      clearActionError: true,
    );
  }

  Future<void> selectProfileMode({
    String? profileId,
    String? profileText,
  }) async {
    if (state.isCloudAutoLocked) return;
    final cleanId = profileId?.trim();
    final cleanText = profileText?.trim();
    if ((cleanId == null || cleanId.isEmpty) &&
        (cleanText == null || cleanText.isEmpty)) {
      state = state.copyWith(
        actionError: 'Provide a profile ID or profile preference text.',
      );
      return;
    }
    state = state.copyWith(
      selectionMode: ModelSelectionModeEnum.profile,
      clearSelectedModelId: true,
      selectedProfileId: (cleanId != null && cleanId.isNotEmpty) ? cleanId : null,
      clearSelectedProfileId: cleanId == null || cleanId.isEmpty,
      selectedProfileText: (cleanId == null || cleanId.isEmpty) ? cleanText : null,
      clearSelectedProfileText: cleanId != null && cleanId.isNotEmpty,
      actionNotice:
          'Model profile set to ${cleanText ?? cleanId}.',
      clearActionError: true,
    );
  }

  Future<void> selectModel(HugoModelOption option) async {
    if (state.isCloudAutoLocked) return;
    if (option.id == kCloudAutoOptionId) {
      await selectCloudMode();
      return;
    }
    if (!isCanonicalModelRef(option.id)) {
      state = state.copyWith(
        actionError:
            'Model reference must use cloud:<provider>/<model> or local:<engine>/<model>.',
      );
      return;
    }
    state = state.copyWith(
      selectedModelId: option.id,
      selectionMode: ModelSelectionModeEnum.manual,
      clearSelectedProfileId: true,
      clearSelectedProfileText: true,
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
    final nextStream = _reconcileOptimisticMessages(state.stream.reduce(event));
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
