import 'dart:async';
import 'dart:math';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/events.gen.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_chat/hugo_chat.dart';
import 'package:meta/meta.dart';

import '../../app/auth_state.dart';
import '../../app/logging.dart';
import '../../app/screen_state.dart';
import '../../data/data.dart';
import '../../platform/build_info.dart';

/// Immutable state for S10 Approvals Inbox (`/approvals`).
@immutable
class ApprovalsInboxState {
  const ApprovalsInboxState({
    required this.status,
    this.approvals = const <Approval>[],
    this.botNames = const <String, String>{},
    this.selectedBotId,
    this.selectedApprovalId,
    this.submittingIds = const <String>{},
    this.bulkSubmitting = false,
    this.ruleAddedIds = const <String>{},
    this.bulkResultMessage,
    this.actionError,
    this.isOffline = false,
    this.offlineBanner,
    this.errorMessage,
    this.lastSyncedAt,
  });

  const ApprovalsInboxState.loading() : this(status: HugoScreenStatus.loading);

  final HugoScreenStatus status;
  final List<Approval> approvals;
  final Map<String, String> botNames;
  final String? selectedBotId;
  final String? selectedApprovalId;
  final Set<String> submittingIds;
  final bool bulkSubmitting;
  final Set<String> ruleAddedIds;
  final String? bulkResultMessage;
  final String? actionError;
  final bool isOffline;
  final String? offlineBanner;
  final String? errorMessage;
  final DateTime? lastSyncedAt;

  /// All distinct bot IDs known from bots list and approval payloads.
  List<String> get availableBotIds {
    final ids = <String>{...botNames.keys};
    for (final item in approvals) {
      final botId = extractApprovalBotId(item);
      if (botId != null && botId.isNotEmpty) {
        ids.add(botId);
      }
    }
    final sorted = ids.toList()..sort();
    return sorted;
  }

  /// Approvals matching the active [selectedBotId] filter.
  List<Approval> get filteredApprovals {
    if (selectedBotId == null || selectedBotId!.isEmpty) {
      return approvals;
    }
    return approvals
        .where((Approval a) => extractApprovalBotId(a) == selectedBotId)
        .toList(growable: false);
  }

  Approval? get selectedApproval {
    final list = filteredApprovals;
    if (selectedApprovalId == null) return null;
    for (final item in list) {
      if (item.id == selectedApprovalId) return item;
    }
    return null;
  }

  /// Pending approvals sharing the dominant (or selected) action kind for
  /// `inbox-bulk-allow`.
  List<Approval> get bulkIdenticalTargets {
    final pending = filteredApprovals.where(isApprovalPending).toList();
    if (pending.isEmpty) return const <Approval>[];

    final selected = selectedApproval;
    if (selected != null && isApprovalPending(selected)) {
      final kind = selected.kind ?? 'change';
      return pending
          .where((Approval a) => (a.kind ?? 'change') == kind)
          .toList(growable: false);
    }

    final grouped = <String, List<Approval>>{};
    for (final item in pending) {
      final kind = item.kind ?? 'change';
      grouped.putIfAbsent(kind, () => <Approval>[]).add(item);
    }
    List<Approval> best = const <Approval>[];
    for (final group in grouped.values) {
      if (group.length > best.length) {
        best = group;
      }
    }
    return best;
  }

  ApprovalsInboxState copyWith({
    HugoScreenStatus? status,
    List<Approval>? approvals,
    Map<String, String>? botNames,
    String? selectedBotId,
    bool clearSelectedBot = false,
    String? selectedApprovalId,
    bool clearSelectedApproval = false,
    Set<String>? submittingIds,
    bool? bulkSubmitting,
    Set<String>? ruleAddedIds,
    String? bulkResultMessage,
    bool clearBulkResult = false,
    String? actionError,
    bool clearActionError = false,
    bool? isOffline,
    String? offlineBanner,
    bool clearOfflineBanner = false,
    String? errorMessage,
    bool clearError = false,
    DateTime? lastSyncedAt,
  }) {
    return ApprovalsInboxState(
      status: status ?? this.status,
      approvals: approvals ?? this.approvals,
      botNames: botNames ?? this.botNames,
      selectedBotId: clearSelectedBot
          ? null
          : (selectedBotId ?? this.selectedBotId),
      selectedApprovalId: clearSelectedApproval
          ? null
          : (selectedApprovalId ?? this.selectedApprovalId),
      submittingIds: submittingIds ?? this.submittingIds,
      bulkSubmitting: bulkSubmitting ?? this.bulkSubmitting,
      ruleAddedIds: ruleAddedIds ?? this.ruleAddedIds,
      bulkResultMessage: clearBulkResult
          ? null
          : (bulkResultMessage ?? this.bulkResultMessage),
      actionError: clearActionError ? null : (actionError ?? this.actionError),
      isOffline: isOffline ?? this.isOffline,
      offlineBanner: clearOfflineBanner
          ? null
          : (offlineBanner ?? this.offlineBanner),
      errorMessage: clearError ? null : (errorMessage ?? this.errorMessage),
      lastSyncedAt: lastSyncedAt ?? this.lastSyncedAt,
    );
  }
}

bool isApprovalPending(Approval approval) {
  final status = (approval.status ?? 'pending').toLowerCase();
  return status == 'pending' || status == 'open';
}

String? extractApprovalBotId(Approval approval) {
  final detail = approval.detail;
  if (detail is Map) {
    final direct = detail['bot_id'] ?? detail['botId'];
    if (direct != null && direct.toString().isNotEmpty) {
      return direct.toString();
    }
  }
  return null;
}

HugoApprovalAnswer? parseInboxApprovalAnswer(String? raw) {
  switch (raw?.trim().toLowerCase()) {
    case 'allow_once':
      return HugoApprovalAnswer.allowOnce;
    case 'allow_conversation':
      return HugoApprovalAnswer.allowConversation;
    case 'allow_always':
      return HugoApprovalAnswer.allowAlways;
    case 'deny':
      return HugoApprovalAnswer.deny;
    default:
      return null;
  }
}

String encodeInboxApprovalAnswer(HugoApprovalAnswer answer) {
  switch (answer) {
    case HugoApprovalAnswer.allowOnce:
      return 'allow_once';
    case HugoApprovalAnswer.allowConversation:
      return 'allow_conversation';
    case HugoApprovalAnswer.allowAlways:
      return 'allow_always';
    case HugoApprovalAnswer.deny:
      return 'deny';
  }
}

Map<String, String> formatInboxApprovalDetails(Object? detail) {
  if (detail is! Map) return const <String, String>{};
  final out = <String, String>{};
  for (final entry in detail.entries) {
    final key = entry.key.toString();
    if (key == 'secret' || key == 'password' || key == 'token') continue;
    final value = entry.value;
    if (value == null) continue;
    out[key.replaceAll('_', ' ')] =
        value is List ? value.join(', ') : value.toString();
  }
  return out;
}

/// Controller for S10 Approvals Inbox across all tenant bots.
class ApprovalsInboxController extends Notifier<ApprovalsInboxState> {
  StreamSubscription<CachedSnapshot<List<Approval>>>? _approvalsSub;
  StreamSubscription<CachedSnapshot<List<Bot>>>? _botsSub;
  final Random _random = Random.secure();

  @override
  ApprovalsInboxState build() {
    ref.onDispose(() {
      unawaited(_approvalsSub?.cancel());
      unawaited(_botsSub?.cancel());
      _approvalsSub = null;
      _botsSub = null;
    });

    ref.listen<AsyncValue<HugoEvent>>(allEventsProvider, (
      AsyncValue<HugoEvent>? previous,
      AsyncValue<HugoEvent> next,
    ) {
      next.whenData(applyEvent);
    });

    scheduleMicrotask(_subscribe);
    return const ApprovalsInboxState.loading();
  }

  void _subscribe() {
    if (!ref.mounted) return;
    unawaited(_approvalsSub?.cancel());
    unawaited(_botsSub?.cancel());

    _botsSub = ref.read(botRepositoryProvider).watchBots().listen(
      (CachedSnapshot<List<Bot>> snapshot) {
        if (!ref.mounted) return;
        final names = <String, String>{...state.botNames};
        for (final bot in snapshot.data) {
          final id = bot.id;
          if (id != null && id.isNotEmpty) {
            names[id] =
                (bot.name != null && bot.name!.isNotEmpty) ? bot.name! : id;
          }
        }
        state = state.copyWith(botNames: names);
      },
      onError: (_, _) {
        // Bot display names are optional enrichment for the filter menu.
      },
    );

    _approvalsSub = ref.read(approvalRepositoryProvider).watchApprovals().listen(
      (CachedSnapshot<List<Approval>> snapshot) {
        if (!ref.mounted) return;
        final items = snapshot.data;
        final HugoScreenStatus nextStatus;
        if (snapshot.isOffline) {
          nextStatus = HugoScreenStatus.offline;
        } else if (items.isEmpty) {
          nextStatus = HugoScreenStatus.empty;
        } else {
          nextStatus = HugoScreenStatus.ready;
        }

        state = state.copyWith(
          status: nextStatus,
          approvals: items,
          isOffline: snapshot.isOffline,
          offlineBanner: snapshot.isOffline
              ? 'Offline — showing cached approvals.'
              : null,
          clearOfflineBanner: !snapshot.isOffline,
          clearError: true,
          lastSyncedAt: snapshot.lastSyncedAt,
        );
      },
      onError: (Object error, StackTrace stackTrace) {
        if (!ref.mounted) return;
        final offline = isNetworkOfflineError(error);
        if (offline && state.approvals.isNotEmpty) {
          state = state.copyWith(
            status: HugoScreenStatus.offline,
            isOffline: true,
            offlineBanner: 'Offline — showing cached approvals.',
            clearError: true,
          );
        } else if (offline) {
          state = state.copyWith(
            status: HugoScreenStatus.offline,
            isOffline: true,
            offlineBanner: 'Offline — reconnect to load open approvals.',
            errorMessage: _describeError(error),
          );
        } else {
          state = state.copyWith(
            status: HugoScreenStatus.error,
            errorMessage: _describeError(error),
          );
        }
        _emitLog(
          level: 'warn',
          msg: 'approvals inbox load failed',
          outcome: offline ? 'offline' : 'error',
        );
      },
    );
  }

  void refresh() {
    state = state.copyWith(
      status: HugoScreenStatus.loading,
      clearError: true,
      clearActionError: true,
    );
    _subscribe();
  }

  void setBotFilter(String? botId) {
    if (botId == null || botId.isEmpty) {
      state = state.copyWith(
        clearSelectedBot: true,
        clearBulkResult: true,
      );
      return;
    }
    state = state.copyWith(
      selectedBotId: botId,
      clearBulkResult: true,
    );
  }

  void openApproval(String approvalId) {
    state = state.copyWith(
      selectedApprovalId: approvalId,
      clearActionError: true,
    );
  }

  void closeSelectedApproval() {
    state = state.copyWith(clearSelectedApproval: true);
  }

  void applyEvent(HugoEvent event) {
    if (!ref.mounted) return;
    switch (event) {
      case ApprovalRequestedEvent():
        final detail = <String, Object?>{
          ...?event.data.detail,
          if (event.botId != null && event.botId!.isNotEmpty)
            'bot_id': event.botId,
        };
        final incoming = Approval(
          id: event.data.id,
          runId: event.runId,
          toolCallId: event.data.toolCallId,
          kind: event.data.kind,
          summary: event.data.summary,
          detail: detail,
          status: 'pending',
          createdAt: event.at,
        );
        final next = <Approval>[
          incoming,
          ...state.approvals.where((Approval a) => a.id != incoming.id),
        ];
        state = state.copyWith(
          status: state.isOffline
              ? HugoScreenStatus.offline
              : HugoScreenStatus.ready,
          approvals: next,
        );
      case ApprovalAnsweredEvent():
        final next = state.approvals
            .map(
              (Approval a) => a.id == event.data.id
                  ? a.copyWith(
                      status: 'answered',
                      answer: event.data.answer,
                      answeredBy: event.data.answeredBy,
                      answeredAt: event.at,
                    )
                  : a,
            )
            .toList(growable: false);
        state = state.copyWith(approvals: next);
      default:
        break;
    }
  }

  Future<void> answerApproval(
    String approvalId,
    HugoApprovalAnswer answer,
  ) async {
    if (state.submittingIds.contains(approvalId)) return;
    final wire = encodeInboxApprovalAnswer(answer);
    final submitting = Set<String>.from(state.submittingIds)..add(approvalId);
    state = state.copyWith(
      submittingIds: submitting,
      clearActionError: true,
    );

    try {
      final answered = await ref.read(approvalRepositoryProvider).answerApproval(
            approvalId,
            <String, Object?>{'answer': wire},
            idempotencyKey: resolveIdempotencyKey(null),
          );
      if (!ref.mounted) return;
      final nextItems = state.approvals
          .map((Approval a) => a.id == approvalId ? answered : a)
          .toList(growable: false);
      final nextSubmitting = Set<String>.from(state.submittingIds)
        ..remove(approvalId);
      final nextRuleAdded = Set<String>.from(state.ruleAddedIds);
      if (answer == HugoApprovalAnswer.allowAlways) {
        nextRuleAdded.add(approvalId);
      }
      final queued = (answered.status ?? '').toLowerCase() == 'queued';
      state = state.copyWith(
        approvals: nextItems,
        submittingIds: nextSubmitting,
        ruleAddedIds: nextRuleAdded,
      );
      _emitLog(
        level: 'info',
        msg: 'inbox approval answered',
        outcome: queued ? 'queued' : wire,
        botId: extractApprovalBotId(answered) ?? '',
        runId: answered.runId ?? '',
      );
    } catch (error) {
      if (!ref.mounted) return;
      final nextSubmitting = Set<String>.from(state.submittingIds)
        ..remove(approvalId);
      state = state.copyWith(
        submittingIds: nextSubmitting,
        actionError: _describeError(error),
      );
      _emitLog(
        level: 'warn',
        msg: 'inbox approval answer failed',
        outcome: _errorOutcome(error),
      );
      rethrow;
    }
  }

  /// Bulk-allows all pending approvals matching the active identical action kind.
  Future<void> bulkAllowIdentical() async {
    if (state.bulkSubmitting) return;
    final targets = state.bulkIdenticalTargets;
    if (targets.isEmpty) return;

    final kind = targets.first.kind ?? 'change';
    state = state.copyWith(
      bulkSubmitting: true,
      clearBulkResult: true,
      clearActionError: true,
    );

    try {
      final repo = ref.read(approvalRepositoryProvider);
      final updatedById = <String, Approval>{};
      for (final item in targets) {
        final id = item.id;
        if (id == null || id.isEmpty) continue;
        final answered = await repo.answerApproval(
          id,
          <String, Object?>{'answer': 'allow_once'},
          idempotencyKey: resolveIdempotencyKey(null),
        );
        updatedById[id] = answered;
      }
      if (!ref.mounted) return;
      final nextItems = state.approvals
          .map((Approval a) => updatedById[a.id] ?? a)
          .toList(growable: false);
      state = state.copyWith(
        approvals: nextItems,
        bulkSubmitting: false,
        bulkResultMessage:
            'Allowed ${updatedById.length} identical "$kind" approvals.',
      );
      _emitLog(
        level: 'info',
        msg: 'inbox bulk allow identical succeeded',
        outcome: 'bulk_allow_once',
      );
    } catch (error) {
      if (!ref.mounted) return;
      state = state.copyWith(
        bulkSubmitting: false,
        actionError: _describeError(error),
      );
      _emitLog(
        level: 'warn',
        msg: 'inbox bulk allow identical failed',
        outcome: _errorOutcome(error),
      );
    }
  }

  String _describeError(Object error) {
    if (error is HugoApiException) {
      if (error.statusCode == 403) {
        return 'Permission denied (403): you cannot answer approvals.';
      }
      if (error.statusCode == 503) {
        return 'Bot is offline (503). Retry when reconnected.';
      }
      return error.problem?.detail ??
          error.problem?.title ??
          error.message;
    }
    if (isNetworkOfflineError(error)) {
      return 'Offline — network unreachable.';
    }
    return 'Unable to load approvals inbox.';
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
    String botId = '',
    String runId = '',
  }) {
    final buildInfo = ref.read(buildInfoProvider);
    final auth = ref.read(authStateProvider);
    ref.read(hugoShellLoggerProvider).emit(
          HugoShellLogRecord(
            ts: DateTime.now().toUtc(),
            level: level,
            msg: msg,
            event: 'fl.fl_approvals_inbox',
            service: HugoShellLogRecord.serviceName,
            version: buildInfo.version,
            commit: buildInfo.commit,
            traceId: _hexId(16),
            spanId: _hexId(8),
            accountId: auth.accountId,
            botId: botId,
            runId: runId,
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

final approvalsInboxControllerProvider =
    NotifierProvider<ApprovalsInboxController, ApprovalsInboxState>(
  ApprovalsInboxController.new,
);
