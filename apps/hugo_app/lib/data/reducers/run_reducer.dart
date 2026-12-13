import 'package:hugo_api/events.gen.dart';
import 'package:meta/meta.dart';

import '../cache/db.dart';

/// Immutable message item rendered in a conversation timeline, hydrated either
/// from the local Drift cache or from incoming `message.created` events.
@immutable
class ChatMessageItem {
  const ChatMessageItem({
    required this.id,
    required this.conversationId,
    required this.role,
    required this.blocks,
    required this.createdAt,
    this.runId,
    this.seq,
  });

  factory ChatMessageItem.fromCacheRow(CachedMessageRow row) {
    return ChatMessageItem(
      id: row.id,
      conversationId: row.conversationId,
      role: row.role,
      blocks: HugoCacheDb.decodeMessageBlocks(row.blocksJson),
      runId: row.runId,
      seq: row.seq,
      createdAt: row.createdAt.toUtc(),
    );
  }

  factory ChatMessageItem.fromEvent(
    MessageCreatedEvent event, {
    required String fallbackConversationId,
  }) {
    final parsedAt = event.data.createdAt != null
        ? DateTime.tryParse(event.data.createdAt!)?.toUtc()
        : null;
    return ChatMessageItem(
      id: event.data.id,
      conversationId: event.conversationId ??
          event.data.conversationId ??
          fallbackConversationId,
      role: event.data.role,
      blocks: List<EventMessageBlock>.unmodifiable(event.data.blocks),
      runId: event.runId ?? event.data.runId,
      seq: event.seq,
      createdAt: parsedAt ?? event.at.toUtc(),
    );
  }

  final String id;
  final String conversationId;
  final String role;
  final List<EventMessageBlock> blocks;
  final String? runId;
  final int? seq;
  final DateTime createdAt;

  String get plainText => blocks
      .where((b) => b.text != null && b.text!.isNotEmpty)
      .map((b) => b.text!)
      .join('\n');

  @override
  bool operator ==(Object other) {
    if (identical(this, other)) return true;
    if (other is! ChatMessageItem) return false;
    if (other.id != id ||
        other.conversationId != conversationId ||
        other.role != role ||
        other.runId != runId ||
        other.seq != seq ||
        other.createdAt != createdAt ||
        other.blocks.length != blocks.length) {
      return false;
    }
    for (var i = 0; i < blocks.length; i++) {
      final a = blocks[i];
      final b = other.blocks[i];
      if (a.kind != b.kind ||
          a.text != b.text ||
          a.ref != b.ref ||
          a.mimeType != b.mimeType) {
        return false;
      }
    }
    return true;
  }

  @override
  int get hashCode =>
      Object.hash(id, conversationId, role, runId, seq, createdAt, blocks.length);
}

/// Accumulated streaming text/reasoning block produced by `run.delta` events.
@immutable
class StreamingBlock {
  const StreamingBlock({
    required this.index,
    required this.kind,
    required this.text,
  });

  final int index;
  final String kind;
  final String text;

  StreamingBlock append(String delta) => StreamingBlock(
        index: index,
        kind: kind,
        text: '$text$delta',
      );
}

/// Immutable tool execution row tracked across `tool.started`,
/// `run.delta` (`tool_call_args`), and `tool.finished` events.
@immutable
class ToolActivityItem {
  const ToolActivityItem({
    required this.callId,
    required this.runId,
    required this.tool,
    required this.kind,
    required this.summary,
    required this.decision,
    this.ruleId,
    this.outcome,
    this.durationMs,
    this.error,
    this.resultRef,
    this.argumentsText = '',
  });

  final String callId;
  final String runId;
  final String tool;
  final String kind;
  final String summary;
  final String decision;
  final String? ruleId;
  final String? outcome;
  final int? durationMs;
  final String? error;
  final String? resultRef;
  final String argumentsText;

  bool get isFinished => outcome != null;

  ToolActivityItem copyWith({
    String? runId,
    String? tool,
    String? kind,
    String? summary,
    String? decision,
    String? ruleId,
    String? outcome,
    int? durationMs,
    String? error,
    String? resultRef,
    String? argumentsText,
  }) {
    return ToolActivityItem(
      callId: callId,
      runId: runId ?? this.runId,
      tool: tool ?? this.tool,
      kind: kind ?? this.kind,
      summary: summary ?? this.summary,
      decision: decision ?? this.decision,
      ruleId: ruleId ?? this.ruleId,
      outcome: outcome ?? this.outcome,
      durationMs: durationMs ?? this.durationMs,
      error: error ?? this.error,
      resultRef: resultRef ?? this.resultRef,
      argumentsText: argumentsText ?? this.argumentsText,
    );
  }
}

/// Inline approval card state driven by `approval.requested` and
/// `approval.answered` events.
@immutable
class ApprovalCardItem {
  const ApprovalCardItem({
    required this.id,
    required this.kind,
    required this.summary,
    required this.status,
    this.runId,
    this.toolCallId,
    this.detail,
    this.answer,
    this.answeredBy,
    this.answeredAt,
    this.expiresAt,
    this.note,
  });

  final String id;
  final String? runId;
  final String? toolCallId;
  final String kind;
  final String summary;
  final Map<String, Object?>? detail;
  final String status;
  final String? answer;
  final String? answeredBy;
  final DateTime? answeredAt;
  final DateTime? expiresAt;
  final String? note;

  ApprovalCardItem copyWith({
    String? status,
    String? answer,
    String? answeredBy,
    DateTime? answeredAt,
    String? note,
  }) {
    return ApprovalCardItem(
      id: id,
      runId: runId,
      toolCallId: toolCallId,
      kind: kind,
      summary: summary,
      detail: detail,
      status: status ?? this.status,
      answer: answer ?? this.answer,
      answeredBy: answeredBy ?? this.answeredBy,
      answeredAt: answeredAt ?? this.answeredAt,
      expiresAt: expiresAt,
      note: note ?? this.note,
    );
  }
}

/// Inline question card state driven by `question.asked` and
/// `question.answered` events.
@immutable
class QuestionCardItem {
  const QuestionCardItem({
    required this.id,
    required this.kind,
    required this.answered,
    this.prompt,
    this.choices,
    this.expiresAt,
    this.selected,
    this.answeredBy,
    this.answeredAt,
  });

  final String id;
  final String kind;
  final String? prompt;
  final List<String>? choices;
  final DateTime? expiresAt;
  final bool answered;
  final String? selected;
  final String? answeredBy;
  final DateTime? answeredAt;

  QuestionCardItem copyWith({
    bool? answered,
    String? selected,
    String? answeredBy,
    DateTime? answeredAt,
  }) {
    return QuestionCardItem(
      id: id,
      kind: kind,
      prompt: prompt,
      choices: choices,
      expiresAt: expiresAt,
      answered: answered ?? this.answered,
      selected: selected ?? this.selected,
      answeredBy: answeredBy ?? this.answeredBy,
      answeredAt: answeredAt ?? this.answeredAt,
    );
  }
}

/// Per-run streaming and terminal lifecycle state.
@immutable
class ActiveRunItem {
  const ActiveRunItem({
    required this.runId,
    required this.status,
    required this.fence,
    this.model,
    this.origin,
    this.parentRunId,
    this.streamingBlocks = const <int, StreamingBlock>{},
    this.usage,
    this.errorCode,
    this.errorMessage,
    this.reason,
    this.cancelledBy,
    this.startedAt,
    this.endedAt,
  });

  final String runId;
  final String status;
  final int fence;
  final String? model;
  final String? origin;
  final String? parentRunId;
  final Map<int, StreamingBlock> streamingBlocks;
  final EventRunUsage? usage;
  final String? errorCode;
  final String? errorMessage;
  final String? reason;
  final String? cancelledBy;
  final DateTime? startedAt;
  final DateTime? endedAt;

  /// Concatenated text of all streaming `text` blocks ordered by block index.
  String get streamingText {
    if (streamingBlocks.isEmpty) return '';
    final keys = streamingBlocks.keys.toList()..sort();
    final buffer = StringBuffer();
    for (final k in keys) {
      final block = streamingBlocks[k]!;
      if (block.kind == 'text') {
        buffer.write(block.text);
      }
    }
    return buffer.toString();
  }

  ActiveRunItem copyWith({
    String? status,
    int? fence,
    String? model,
    String? origin,
    String? parentRunId,
    Map<int, StreamingBlock>? streamingBlocks,
    EventRunUsage? usage,
    String? errorCode,
    String? errorMessage,
    String? reason,
    String? cancelledBy,
    DateTime? startedAt,
    DateTime? endedAt,
  }) {
    return ActiveRunItem(
      runId: runId,
      status: status ?? this.status,
      fence: fence ?? this.fence,
      model: model ?? this.model,
      origin: origin ?? this.origin,
      parentRunId: parentRunId ?? this.parentRunId,
      streamingBlocks: streamingBlocks ?? this.streamingBlocks,
      usage: usage ?? this.usage,
      errorCode: errorCode ?? this.errorCode,
      errorMessage: errorMessage ?? this.errorMessage,
      reason: reason ?? this.reason,
      cancelledBy: cancelledBy ?? this.cancelledBy,
      startedAt: startedAt ?? this.startedAt,
      endedAt: endedAt ?? this.endedAt,
    );
  }
}

/// Pure, immutable conversation and run state reduced from AsyncAPI
/// [HugoEvent] envelopes (`docs/spec/DESIGN.md`, `docs/spec/DOMAIN-FLOWS.md` F4/F5).
@immutable
class RunStreamState {
  const RunStreamState({
    required this.conversationId,
    this.messages = const <ChatMessageItem>[],
    this.runs = const <String, ActiveRunItem>{},
    this.toolActivities = const <String, ToolActivityItem>{},
    this.approvals = const <String, ApprovalCardItem>{},
    this.questions = const <String, QuestionCardItem>{},
    this.lastSeqByDevice = const <String, int>{},
    this.seenEventKeys = const <String>{},
    this.compactedFloorByDevice = const <String, int>{},
    this.highestFence = 0,
    this.appliedEventCount = 0,
    this.isOffline = false,
    this.offlineBanner,
    this.lastSyncedAt,
  });

  factory RunStreamState.initial(
    String conversationId, {
    List<ChatMessageItem> cachedMessages = const <ChatMessageItem>[],
    bool isOffline = false,
    String? offlineBanner,
    DateTime? lastSyncedAt,
  }) {
    return RunStreamState(
      conversationId: conversationId,
      messages: List<ChatMessageItem>.unmodifiable(cachedMessages),
      isOffline: isOffline,
      offlineBanner: offlineBanner ??
          (isOffline ? defaultOfflineBanner : null),
      lastSyncedAt: lastSyncedAt,
    );
  }

  static const String defaultOfflineBanner =
      'Offline — showing cached messages';

  static const int _maxSeenEventKeys = 8192;

  final String conversationId;
  final List<ChatMessageItem> messages;
  final Map<String, ActiveRunItem> runs;
  final Map<String, ToolActivityItem> toolActivities;
  final Map<String, ApprovalCardItem> approvals;
  final Map<String, QuestionCardItem> questions;
  final Map<String, int> lastSeqByDevice;
  final Set<String> seenEventKeys;
  final Map<String, int> compactedFloorByDevice;
  final int highestFence;
  final int appliedEventCount;
  final bool isOffline;
  final String? offlineBanner;
  final DateTime? lastSyncedAt;

  RunStreamState copyWithConnectivity({
    required bool isOffline,
    String? offlineBanner,
    DateTime? lastSyncedAt,
  }) {
    return RunStreamState(
      conversationId: conversationId,
      messages: messages,
      runs: runs,
      toolActivities: toolActivities,
      approvals: approvals,
      questions: questions,
      lastSeqByDevice: lastSeqByDevice,
      seenEventKeys: seenEventKeys,
      compactedFloorByDevice: compactedFloorByDevice,
      highestFence: highestFence,
      appliedEventCount: appliedEventCount,
      isOffline: isOffline,
      offlineBanner: isOffline
          ? (offlineBanner ?? defaultOfflineBanner)
          : null,
      lastSyncedAt: lastSyncedAt ?? this.lastSyncedAt,
    );
  }

  RunStreamState mergeMessages(
    List<ChatMessageItem> incoming, {
    bool? isOffline,
    String? offlineBanner,
    DateTime? lastSyncedAt,
  }) {
    final byId = <String, ChatMessageItem>{
      for (final msg in messages) msg.id: msg,
    };
    for (final msg in incoming) {
      byId[msg.id] = msg;
    }
    final sorted = byId.values.toList()
      ..sort((a, b) {
        final cmp = a.createdAt.compareTo(b.createdAt);
        if (cmp != 0) return cmp;
        final seqA = a.seq ?? 0;
        final seqB = b.seq ?? 0;
        if (seqA != seqB) return seqA.compareTo(seqB);
        return a.id.compareTo(b.id);
      });
    final nextOffline = isOffline ?? this.isOffline;
    return RunStreamState(
      conversationId: conversationId,
      messages: List<ChatMessageItem>.unmodifiable(sorted),
      runs: runs,
      toolActivities: toolActivities,
      approvals: approvals,
      questions: questions,
      lastSeqByDevice: lastSeqByDevice,
      seenEventKeys: seenEventKeys,
      compactedFloorByDevice: compactedFloorByDevice,
      highestFence: highestFence,
      appliedEventCount: appliedEventCount,
      isOffline: nextOffline,
      offlineBanner: nextOffline
          ? (offlineBanner ?? this.offlineBanner ?? defaultOfflineBanner)
          : null,
      lastSyncedAt: lastSyncedAt ?? this.lastSyncedAt,
    );
  }

  /// Pure reducer applying a single [HugoEvent] with exact `(deviceId, seq)`
  /// idempotency and monotonic `fence` enforcement (`DOMAIN-FLOWS.md` F4/F5).
  RunStreamState reduce(HugoEvent event) {
    // Scope guard: drop events explicitly targeting another conversation.
    if (event.conversationId != null &&
        event.conversationId!.isNotEmpty &&
        event.conversationId != conversationId) {
      return this;
    }

    // Exact (device_id, seq) idempotency guard.
    final dedupKey = '${event.deviceId}:${event.seq}';
    final floor = compactedFloorByDevice[event.deviceId] ?? -1;
    if (seenEventKeys.contains(dedupKey) || event.seq <= floor) {
      return this;
    }

    // Stale-fence guard on conversation/run mutations (F5).
    if (_isFencedConversationEvent(event) && event.fence < highestFence) {
      return this;
    }

    var nextMessages = messages;
    var nextRuns = runs;
    var nextTools = toolActivities;
    var nextApprovals = approvals;
    var nextQuestions = questions;
    var nextHighestFence =
        event.fence > highestFence ? event.fence : highestFence;

    switch (event) {
      case RunStartedEvent():
        final data = event.data;
        final existing = runs[data.runId];
        final startedAt = _parseDateTime(data.startedAt) ?? event.at.toUtc();
        nextRuns = Map<String, ActiveRunItem>.unmodifiable(<String, ActiveRunItem>{
          ...runs,
          data.runId: (existing ??
                  ActiveRunItem(
                    runId: data.runId,
                    status: data.status,
                    fence: event.fence,
                  ))
              .copyWith(
            status: data.status,
            fence: event.fence,
            model: data.model,
            origin: data.origin,
            parentRunId: data.parentRunId,
            startedAt: startedAt,
          ),
        });

      case RunDeltaEvent():
        final data = event.data;
        final existing = runs[data.runId] ??
            ActiveRunItem(
              runId: data.runId,
              status: data.status,
              fence: event.fence,
            );

        var updatedBlocks = existing.streamingBlocks;
        if (data.text != null && data.text!.isNotEmpty) {
          final index = data.blockIndex ?? 0;
          final currentBlock = updatedBlocks[index] ??
              StreamingBlock(index: index, kind: data.kind, text: '');
          updatedBlocks = Map<int, StreamingBlock>.unmodifiable(
            <int, StreamingBlock>{
              ...updatedBlocks,
              index: currentBlock.append(data.text!),
            },
          );
        }

        if (data.toolCallId != null &&
            data.toolCallId!.isNotEmpty &&
            data.argumentsDelta != null &&
            data.argumentsDelta!.isNotEmpty) {
          final callId = data.toolCallId!;
          final existingTool = toolActivities[callId] ??
              ToolActivityItem(
                callId: callId,
                runId: data.runId,
                tool: data.toolName ?? '',
                kind: 'tool',
                summary: '',
                decision: 'pending',
              );
          nextTools = Map<String, ToolActivityItem>.unmodifiable(
            <String, ToolActivityItem>{
              ...toolActivities,
              callId: existingTool.copyWith(
                tool: (existingTool.tool.isEmpty && data.toolName != null)
                    ? data.toolName
                    : null,
                argumentsText:
                    '${existingTool.argumentsText}${data.argumentsDelta!}',
              ),
            },
          );
        }

        nextRuns = Map<String, ActiveRunItem>.unmodifiable(<String, ActiveRunItem>{
          ...runs,
          data.runId: existing.copyWith(
            status: data.status,
            fence: event.fence,
            streamingBlocks: updatedBlocks,
            usage: data.usage ?? existing.usage,
          ),
        });

      case RunFinishedEvent():
        final data = event.data;
        final existing = runs[data.runId] ??
            ActiveRunItem(
              runId: data.runId,
              status: data.status,
              fence: event.fence,
            );
        nextRuns = Map<String, ActiveRunItem>.unmodifiable(<String, ActiveRunItem>{
          ...runs,
          data.runId: existing.copyWith(
            status: data.status,
            fence: event.fence,
            usage: data.usage,
            endedAt: _parseDateTime(data.endedAt) ?? event.at.toUtc(),
          ),
        });

      case RunFailedEvent():
        final data = event.data;
        final existing = runs[data.runId] ??
            ActiveRunItem(
              runId: data.runId,
              status: data.status,
              fence: event.fence,
            );
        nextRuns = Map<String, ActiveRunItem>.unmodifiable(<String, ActiveRunItem>{
          ...runs,
          data.runId: existing.copyWith(
            status: data.status,
            fence: event.fence,
            errorCode: data.errorCode,
            errorMessage: data.errorMessage,
            usage: data.usage ?? existing.usage,
            endedAt: _parseDateTime(data.endedAt) ?? event.at.toUtc(),
          ),
        });

      case RunCancelledEvent():
        final data = event.data;
        final existing = runs[data.runId] ??
            ActiveRunItem(
              runId: data.runId,
              status: data.status,
              fence: event.fence,
            );
        nextRuns = Map<String, ActiveRunItem>.unmodifiable(<String, ActiveRunItem>{
          ...runs,
          data.runId: existing.copyWith(
            status: data.status,
            fence: event.fence,
            cancelledBy: data.cancelledBy,
            reason: data.reason,
            usage: data.usage ?? existing.usage,
            endedAt: _parseDateTime(data.endedAt) ?? event.at.toUtc(),
          ),
        });

      case RunInterruptedEvent():
        final data = event.data;
        if (data.expectedFence != null &&
            data.expectedFence! > nextHighestFence) {
          nextHighestFence = data.expectedFence!;
        }
        final existing = runs[data.runId] ??
            ActiveRunItem(
              runId: data.runId,
              status: data.status,
              fence: event.fence,
            );
        nextRuns = Map<String, ActiveRunItem>.unmodifiable(<String, ActiveRunItem>{
          ...runs,
          data.runId: existing.copyWith(
            status: data.status,
            fence: event.fence,
            reason: data.reason,
            usage: data.usage ?? existing.usage,
            endedAt: _parseDateTime(data.endedAt) ?? event.at.toUtc(),
          ),
        });

      case ToolStartedEvent():
        final data = event.data;
        final existing = toolActivities[data.callId];
        nextTools = Map<String, ToolActivityItem>.unmodifiable(
          <String, ToolActivityItem>{
            ...toolActivities,
            data.callId: ToolActivityItem(
              callId: data.callId,
              runId: event.runId ?? existing?.runId ?? '',
              tool: data.tool,
              kind: data.kind,
              summary: data.summary,
              decision: data.decision,
              ruleId: data.ruleId,
              outcome: existing?.outcome,
              durationMs: existing?.durationMs,
              error: existing?.error,
              resultRef: existing?.resultRef,
              argumentsText: existing?.argumentsText ?? '',
            ),
          },
        );

      case ToolFinishedEvent():
        final data = event.data;
        final existing = toolActivities[data.callId];
        nextTools = Map<String, ToolActivityItem>.unmodifiable(
          <String, ToolActivityItem>{
            ...toolActivities,
            data.callId: ToolActivityItem(
              callId: data.callId,
              runId: event.runId ?? existing?.runId ?? '',
              tool: data.tool,
              kind: data.kind,
              summary: data.summary,
              decision: data.decision,
              ruleId: existing?.ruleId,
              outcome: data.outcome,
              durationMs: data.durationMs,
              error: data.error,
              resultRef: data.resultRef,
              argumentsText: existing?.argumentsText ?? '',
            ),
          },
        );

      case MessageCreatedEvent():
        final item = ChatMessageItem.fromEvent(
          event,
          fallbackConversationId: conversationId,
        );
        final updated = <ChatMessageItem>[
          for (final existing in messages)
            if (existing.id != item.id) existing,
          item,
        ]..sort((a, b) {
            final cmp = a.createdAt.compareTo(b.createdAt);
            if (cmp != 0) return cmp;
            final seqA = a.seq ?? 0;
            final seqB = b.seq ?? 0;
            if (seqA != seqB) return seqA.compareTo(seqB);
            return a.id.compareTo(b.id);
          });
        nextMessages = List<ChatMessageItem>.unmodifiable(updated);

      case ApprovalRequestedEvent():
        final data = event.data;
        nextApprovals = Map<String, ApprovalCardItem>.unmodifiable(
          <String, ApprovalCardItem>{
            ...approvals,
            data.id: ApprovalCardItem(
              id: data.id,
              runId: event.runId,
              toolCallId: data.toolCallId,
              kind: data.kind,
              summary: data.summary,
              detail: data.detail,
              status: 'pending',
              expiresAt: _parseDateTime(data.expiresAt),
            ),
          },
        );

      case ApprovalAnsweredEvent():
        final data = event.data;
        final existing = approvals[data.id];
        nextApprovals = Map<String, ApprovalCardItem>.unmodifiable(
          <String, ApprovalCardItem>{
            ...approvals,
            data.id: (existing ??
                    ApprovalCardItem(
                      id: data.id,
                      runId: event.runId,
                      kind: data.kind,
                      summary: data.summary,
                      status: 'answered',
                    ))
                .copyWith(
              status: 'answered',
              answer: data.answer,
              answeredBy: data.answeredBy,
              answeredAt: _parseDateTime(data.answeredAt) ?? event.at.toUtc(),
              note: data.note,
            ),
          },
        );

      case QuestionAskedEvent():
        final data = event.data;
        nextQuestions = Map<String, QuestionCardItem>.unmodifiable(
          <String, QuestionCardItem>{
            ...questions,
            data.id: QuestionCardItem(
              id: data.id,
              kind: data.kind,
              prompt: data.prompt,
              choices: data.choices == null
                  ? null
                  : List<String>.unmodifiable(data.choices!),
              expiresAt: _parseDateTime(data.expiresAt),
              answered: false,
            ),
          },
        );

      case QuestionAnsweredEvent():
        final data = event.data;
        final existing = questions[data.id];
        nextQuestions = Map<String, QuestionCardItem>.unmodifiable(
          <String, QuestionCardItem>{
            ...questions,
            data.id: (existing ??
                    QuestionCardItem(
                      id: data.id,
                      kind: data.kind,
                      answered: true,
                    ))
                .copyWith(
              answered: data.answered ?? true,
              selected: data.selected,
              answeredBy: data.answeredBy,
              answeredAt: _parseDateTime(data.answeredAt) ?? event.at.toUtc(),
            ),
          },
        );

      case AssignmentCompletedEvent():
      case AssignmentCreatedEvent():
      case AssignmentUpdatedEvent():
      case AuditAppendedEvent():
      case BoardMemberChangedEvent():
      case BoardPostCreatedEvent():
      case BoardTopicUpdatedEvent():
      case BotActivateEvent():
      case BotPresenceEvent():
      case BrowserBackendFailoverEvent():
      case BrowserBackendHealthEvent():
      case BrowserRouteSelectedEvent():
      case ComputerBrowserRestartedEvent():
      case ComputerStateEvent():
      case ConfigChangedEvent():
      case ConfigConflictEvent():
      case CredentialRevokedEvent():
      case CredentialRotatedEvent():
      case CredentialUsedEvent():
      case DeviceRevokedEvent():
      case DmMessageCreatedEvent():
      case FleetDriftEvent():
      case KnowledgeApprovedEvent():
      case KnowledgeProposedEvent():
      case KnowledgeUpdatedEvent():
      case LeaseGrantedEvent():
      case McpReconnectNeededEvent():
      case McpServerHealthEvent():
      case MemoryChangedEvent():
      case ModelPolicyChangedEvent():
      case ModelProfileChangedEvent():
      case ModelSelectionResolvedEvent():
      case PeerGuardTrippedEvent():
      case PeerRequestCreatedEvent():
      case PeerRequestDecidedEvent():
      case PluginInstalledEvent():
      case PluginRevokedEvent():
      case RoutineFiredEvent():
      case RoutinePausedEvent():
      case RoutineRunFinishedEvent():
      case SessionRevokedEvent():
      case SigninFinishedEvent():
      case SigninRequestedEvent():
      case SkillProposedEvent():
      case SkillSavedEvent():
      case SkillScriptExecutedEvent():
      case TeachDraftedEvent():
      case ResearchBundleUpdatedEvent():
      case TeachStartedEvent():
      case TeachStoppedEvent():
      case UsageBudgetExceededEvent():
      case UsageBudgetThresholdEvent():
      case UsageReconciledEvent():
      case UsageRecordedEvent():
        break;
    }

    final prevSeq = lastSeqByDevice[event.deviceId] ?? -1;
    final nextDeviceSeq = event.seq > prevSeq ? event.seq : prevSeq;
    final nextLastSeq = Map<String, int>.unmodifiable(<String, int>{
      ...lastSeqByDevice,
      event.deviceId: nextDeviceSeq,
    });

    final mutableSeen = <String>{...seenEventKeys, dedupKey};
    var nextFloors = compactedFloorByDevice;
    if (mutableSeen.length > _maxSeenEventKeys) {
      final newFloor = nextDeviceSeq - (_maxSeenEventKeys ~/ 4);
      if (newFloor > floor) {
        final prefix = '${event.deviceId}:';
        mutableSeen.removeWhere((entry) {
          if (!entry.startsWith(prefix)) return false;
          final parsed = int.tryParse(entry.substring(prefix.length));
          return parsed != null && parsed <= newFloor;
        });
        nextFloors = Map<String, int>.unmodifiable(<String, int>{
          ...compactedFloorByDevice,
          event.deviceId: newFloor,
        });
      }
    }

    return RunStreamState(
      conversationId: conversationId,
      messages: nextMessages,
      runs: nextRuns,
      toolActivities: nextTools,
      approvals: nextApprovals,
      questions: nextQuestions,
      lastSeqByDevice: nextLastSeq,
      seenEventKeys: Set<String>.unmodifiable(mutableSeen),
      compactedFloorByDevice: nextFloors,
      highestFence: nextHighestFence,
      appliedEventCount: appliedEventCount + 1,
      isOffline: isOffline,
      offlineBanner: offlineBanner,
      lastSyncedAt: lastSyncedAt,
    );
  }

  static bool _isFencedConversationEvent(HugoEvent event) {
    return switch (event) {
      RunStartedEvent() ||
      RunDeltaEvent() ||
      RunFinishedEvent() ||
      RunFailedEvent() ||
      RunCancelledEvent() ||
      RunInterruptedEvent() ||
      ToolStartedEvent() ||
      ToolFinishedEvent() ||
      MessageCreatedEvent() ||
      ApprovalRequestedEvent() ||
      ApprovalAnsweredEvent() ||
      QuestionAskedEvent() ||
      QuestionAnsweredEvent() =>
        true,
      _ => false,
    };
  }

  static DateTime? _parseDateTime(String? raw) {
    if (raw == null || raw.isEmpty) return null;
    return DateTime.tryParse(raw)?.toUtc();
  }
}
