import 'dart:async';
import 'dart:convert';
import 'dart:math';

import 'package:dio/dio.dart';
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
    this.queuedIds = const <String>{},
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
  final Set<String> queuedIds;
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
    Set<String>? queuedIds,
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
      queuedIds: queuedIds ?? this.queuedIds,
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

/// Returns `true` when [approval] is still open and unanswered (`status == 'open'`
/// or `'pending'` with no recorded `answer`).
bool isApprovalPending(Approval approval) {
  final status = (approval.status ?? 'open').toLowerCase();
  if (status != 'open' && status != 'pending') return false;
  final answer = approval.answer;
  return answer == null || answer.trim().isEmpty;
}

/// Returns `true` when an `answerApproval` response was queued for offline
/// delivery (`HTTP 202`, `X-Hugo-Command-CSeq`, or `detail['queued_command_cseq']`).
bool isInboxApprovalQueuedResponse(
  int? statusCode,
  Approval answered, {
  String? commandCSeqHeader,
}) {
  if (statusCode == 202) return true;
  if (commandCSeqHeader != null && commandCSeqHeader.trim().isNotEmpty) {
    return true;
  }
  if ((answered.status ?? '').toLowerCase() == 'queued') return true;
  final detail = answered.detail;
  if (detail is Map && detail['queued_command_cseq'] != null) return true;
  return false;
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

/// Scoped account-wide event stream for S10 Approvals Inbox.
final approvalsInboxScopedEventsProvider =
    StreamProvider.autoDispose<HugoEvent>((Ref ref) {
  final perms = ref.watch(shellPermissionsProvider).maybeWhen(
        data: (ShellPermissions value) => value,
        orElse: ShellPermissions.empty,
      );
  if (!perms.can('event', 'read')) {
    return const Stream<HugoEvent>.empty();
  }
  final accountId = ref.watch(activeAccountIdProvider);
  final scope = accountId.isNotEmpty
      ? EventSubscriptionScope.account(accountId)
      : const EventSubscriptionScope();
  return ref.watch(eventStreamClientProvider).subscribe(scope);
});

const String _kInboxQueuedMetaScope = 'approvals:queued_answers';

typedef _InboxQueuedEntry = ({String answer, String idempotencyKey});

enum _InboxConflictKind {
  alreadyAnswered,
  expired,
  cancelled,
  idempotencyReuse,
  unknown,
}

bool _isInboxApprovalTerminal(Approval approval) {
  final status = (approval.status ?? '').toLowerCase();
  return status == 'answered' ||
      status == 'expired' ||
      status == 'cancelled' ||
      status == 'denied';
}

/// Controller for S10 Approvals Inbox across all tenant bots.
class ApprovalsInboxController extends Notifier<ApprovalsInboxState> {
  StreamSubscription<CachedSnapshot<List<Approval>>>? _approvalsSub;
  StreamSubscription<CachedSnapshot<List<Bot>>>? _botsSub;
  Map<String, _InboxQueuedEntry> _queuedCache = <String, _InboxQueuedEntry>{};
  final Map<String, String> _idempotencyKeys = <String, String>{};
  String _accountId = '';
  int _subGen = 0;
  int _queuedVersion = 0;
  final Random _random = Random.secure();

  Map<String, _InboxQueuedEntry> _decodeQueued(String? raw) {
    final out = <String, _InboxQueuedEntry>{};
    if (raw == null || raw.isEmpty) return out;
    try {
      final decoded = jsonDecode(raw);
      if (decoded is! Map) return out;
      for (final entry in decoded.entries) {
        final id = entry.key.toString();
        final val = entry.value;
        if (val is Map) {
          final ans = val['answer']?.toString() ?? '';
          final key = val['idempotency_key']?.toString() ?? '';
          if (ans.isNotEmpty) {
            out[id] = (
              answer: ans,
              idempotencyKey:
                  key.isNotEmpty ? key : resolveIdempotencyKey(null),
            );
          }
        }
      }
    } catch (_) {
      // Corrupt Drift row falls back cleanly to empty map.
      return <String, _InboxQueuedEntry>{};
    }
    return out;
  }

  Map<String, Object?> _encodeQueued(Map<String, _InboxQueuedEntry> map) {
    return <String, Object?>{
      for (final entry in map.entries)
        entry.key: <String, String>{
          'answer': entry.value.answer,
          'idempotency_key': entry.value.idempotencyKey,
        },
    };
  }

  Future<Map<String, _InboxQueuedEntry>> _readQueued() async {
    final accountId = _accountId;
    try {
      final meta = await ref.read(hugoCacheDbProvider).getSyncMeta(
            accountId: accountId,
            scopeKey: _kInboxQueuedMetaScope,
          );
      return _decodeQueued(meta?.nextCursor);
    } catch (_) {
      return <String, _InboxQueuedEntry>{};
    }
  }

  Future<Map<String, _InboxQueuedEntry>> _mutateQueued(
    void Function(Map<String, _InboxQueuedEntry> map) edit, {
    HugoCacheDb? db,
    String? accountId,
  }) {
    final HugoCacheDb targetDb = db ?? ref.read<HugoCacheDb>(hugoCacheDbProvider);
    final targetAccountId = accountId ?? _accountId;
    return targetDb.transaction(() async {
      final meta = await targetDb.getSyncMeta(
        accountId: targetAccountId,
        scopeKey: _kInboxQueuedMetaScope,
      );
      final map = _decodeQueued(meta?.nextCursor);
      edit(map);
      await targetDb.setSyncMeta(
        accountId: targetAccountId,
        scopeKey: _kInboxQueuedMetaScope,
        lastSyncedAt: DateTime.now().toUtc(),
        nextCursor: jsonEncode(_encodeQueued(map)),
      );
      return map;
    });
  }

  String _stableIdempotencyKey(String approvalId, String wireAnswer) {
    final compositeKey = '$approvalId|$wireAnswer';
    final persisted = _queuedCache[approvalId];
    if (persisted != null &&
        persisted.answer == wireAnswer &&
        persisted.idempotencyKey.isNotEmpty) {
      _idempotencyKeys[compositeKey] = persisted.idempotencyKey;
      return persisted.idempotencyKey;
    }
    return _idempotencyKeys.putIfAbsent(
      compositeKey,
      () => resolveIdempotencyKey(null),
    );
  }

  _InboxConflictKind _classify409(HugoApiException apiError) {
    final code = (apiError.problem?.code ?? '').trim().toLowerCase();
    final detail =
        '${apiError.problem?.title ?? ''} ${apiError.problem?.detail ?? ''}'
            .toLowerCase();
    if (code == 'approval_already_answered' ||
        detail.contains('approval_already_answered') ||
        detail.contains('already answered')) {
      return _InboxConflictKind.alreadyAnswered;
    }
    if (code == 'approval_cancelled' ||
        detail.contains('approval_cancelled') ||
        detail.contains('cancelled')) {
      return _InboxConflictKind.cancelled;
    }
    if (code == 'approval_expired' ||
        detail.contains('approval_expired') ||
        detail.contains('expired')) {
      return _InboxConflictKind.expired;
    }
    if (code == 'idempotency_key_reuse' ||
        detail.contains('idempotency_key_reuse')) {
      return _InboxConflictKind.idempotencyReuse;
    }
    return _InboxConflictKind.unknown;
  }

  ({
    List<Approval> items,
    Set<String> queuedIds,
    Set<String> evictIds,
  }) _overlayQueued(
    List<Approval> raw,
  ) {
    final evictIds = <String>{};
    final nextQueued = <String>{};
    final out = <Approval>[];
    for (final item in raw) {
      final id = item.id;
      if (id == null || id.isEmpty) {
        out.add(item);
        continue;
      }
      final statusLower = (item.status ?? '').trim().toLowerCase();
      final isOpenOrQueuedStatus = statusLower == 'open' ||
          statusLower == 'pending' ||
          statusLower == 'queued';
      if (_isInboxApprovalTerminal(item) ||
          (!isOpenOrQueuedStatus &&
              item.answer != null &&
              item.answer!.trim().isNotEmpty &&
              !isInboxApprovalQueuedResponse(null, item))) {
        if (_queuedCache.containsKey(id)) evictIds.add(id);
        out.add(item);
        continue;
      }
      final persisted = _queuedCache[id];
      if (persisted != null) {
        nextQueued.add(id);
        out.add(
          item.answer != null && item.answer!.trim().isNotEmpty
              ? item
              : item.copyWith(answer: persisted.answer),
        );
      } else if (isInboxApprovalQueuedResponse(null, item)) {
        nextQueued.add(id);
        out.add(item);
      } else {
        out.add(item);
      }
    }
    return (items: out, queuedIds: nextQueued, evictIds: evictIds);
  }

  @override
  ApprovalsInboxState build() {
    _accountId = ref.watch(activeAccountIdProvider);
    _queuedCache = <String, _InboxQueuedEntry>{};
    _idempotencyKeys.clear();
    _subGen++;
    _queuedVersion++;

    ref.onDispose(() {
      _subGen++;
      unawaited(_approvalsSub?.cancel());
      unawaited(_botsSub?.cancel());
      _approvalsSub = null;
      _botsSub = null;
    });

    ref.listen<AsyncValue<HugoEvent>>(approvalsInboxScopedEventsProvider, (
      AsyncValue<HugoEvent>? previous,
      AsyncValue<HugoEvent> next,
    ) {
      next.whenData(applyEvent);
    });

    ref.listen<AsyncValue<HugoEvent>>(allEventsProvider, (
      AsyncValue<HugoEvent>? previous,
      AsyncValue<HugoEvent> next,
    ) {
      next.whenData(applyEvent);
    });

    scheduleMicrotask(() => unawaited(_subscribe()));
    return const ApprovalsInboxState.loading();
  }

  Future<void> _subscribe() async {
    final gen = ++_subGen;
    final prevApprovals = _approvalsSub;
    _approvalsSub = null;
    if (prevApprovals != null) {
      unawaited(prevApprovals.cancel());
    }
    final prevBots = _botsSub;
    _botsSub = null;
    if (prevBots != null) {
      unawaited(prevBots.cancel());
    }
    if (!ref.mounted || gen != _subGen) return;

    Map<String, _InboxQueuedEntry> hydrated;
    int ver;
    do {
      ver = _queuedVersion;
      hydrated = await _readQueued();
      if (!ref.mounted || gen != _subGen) return;
    } while (ver != _queuedVersion);
    _queuedCache = hydrated;

    _botsSub = ref.read(botRepositoryProvider).watchBots().listen(
      (CachedSnapshot<List<Bot>> snapshot) {
        if (!ref.mounted || gen != _subGen) return;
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
      (CachedSnapshot<List<Approval>> snapshot) => _onSnapshot(snapshot, gen),
      onError: (Object error, StackTrace stackTrace) =>
          _onError(error, stackTrace, gen),
    );
  }

  void _onSnapshot(CachedSnapshot<List<Approval>> snapshot, int gen) {
    if (!ref.mounted || gen != _subGen) return;
    final overlaid = _overlayQueued(snapshot.data);
    if (overlaid.evictIds.isNotEmpty) {
      final toEvict = Set<String>.from(overlaid.evictIds);
      final accountId = _accountId;
      unawaited(
        _mutateQueued(
          (Map<String, _InboxQueuedEntry> map) {
            for (final id in toEvict) {
              map.remove(id);
            }
          },
          accountId: accountId,
        ).then((Map<String, _InboxQueuedEntry> updated) {
          if (ref.mounted && accountId == _accountId) {
            final merged = Map<String, _InboxQueuedEntry>.from(_queuedCache);
            for (final id in toEvict) {
              merged.remove(id);
            }
            for (final entry in updated.entries) {
              if (!toEvict.contains(entry.key)) {
                merged.putIfAbsent(entry.key, () => entry.value);
              }
            }
            _queuedCache = merged;
            _queuedVersion++;
            _reapplyQueuedOverlay();
          }
        }).catchError((Object _) {
          // Best-effort Drift eviction.
        }),
      );
    }
    final items = overlaid.items;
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
      queuedIds: overlaid.queuedIds,
      isOffline: snapshot.isOffline,
      offlineBanner: snapshot.isOffline
          ? 'Offline — showing cached approvals.'
          : null,
      clearOfflineBanner: !snapshot.isOffline,
      clearError: true,
      lastSyncedAt: snapshot.lastSyncedAt,
    );
  }

  void _onError(Object error, StackTrace stackTrace, int gen) {
    if (!ref.mounted || gen != _subGen) return;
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
  }

  void refresh() {
    state = state.copyWith(
      status: HugoScreenStatus.loading,
      clearError: true,
      clearActionError: true,
    );
    unawaited(_subscribe());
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
          status: 'open',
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
        final answeredId = event.data.id;
        final accountId = _accountId;
        if (_queuedCache.containsKey(answeredId)) {
          _queuedCache = Map<String, _InboxQueuedEntry>.from(_queuedCache)
            ..remove(answeredId);
        }
        unawaited(
          _mutateQueued(
            (Map<String, _InboxQueuedEntry> map) {
              map.remove(answeredId);
            },
            accountId: accountId,
          ).then((Map<String, _InboxQueuedEntry> updated) {
            if (ref.mounted && accountId == _accountId) {
              final merged = Map<String, _InboxQueuedEntry>.from(_queuedCache);
              for (final entry in updated.entries) {
                merged.putIfAbsent(entry.key, () => entry.value);
              }
              merged.remove(answeredId);
              _queuedCache = merged;
              _queuedVersion++;
              _reapplyQueuedOverlay();
            }
          }).catchError((Object _) {
            // Best-effort Drift eviction.
          }),
        );
        final next = state.approvals
            .map(
              (Approval a) => a.id == answeredId
                  ? a.copyWith(
                      status: 'answered',
                      answer: event.data.answer,
                      answeredBy: event.data.answeredBy,
                      answeredAt: event.at,
                    )
                  : a,
            )
            .toList(growable: false);
        final nextQueued = Set<String>.from(state.queuedIds)..remove(answeredId);
        state = state.copyWith(approvals: next, queuedIds: nextQueued);
      default:
        break;
    }
  }

  void _reapplyQueuedOverlay() {
    if (!ref.mounted || state.approvals.isEmpty) return;
    final overlaid = _overlayQueued(state.approvals);
    state = state.copyWith(
      approvals: overlaid.items,
      queuedIds: overlaid.queuedIds,
    );
  }

  Future<({Approval approval, bool queued})> _submitInboxAnswer(
    String approvalId,
    Map<String, Object?> requestBody,
  ) async {
    final wireAnswer = requestBody['answer']?.toString() ?? 'allow_once';
    final idemKey = _stableIdempotencyKey(approvalId, wireAnswer);
    final accountId = _accountId;
    final db = ref.read(hugoCacheDbProvider);
    try {
      final response = await ref
          .read(hugoApiProvider)
          .getApprovalsApi()
          .answerApproval(
            approvalId: approvalId,
            requestBody: requestBody,
            idempotencyKey: idemKey,
          );
      final rawAnswered = response.data!;
      final queued = isInboxApprovalQueuedResponse(
        response.statusCode,
        rawAnswered,
        commandCSeqHeader: response.headers.value('x-hugo-command-cseq'),
      );
      final resolvedAnswer =
          (rawAnswered.answer != null && rawAnswered.answer!.trim().isNotEmpty)
              ? rawAnswered.answer!
              : wireAnswer;
      final answered = queued &&
              (rawAnswered.answer == null || rawAnswered.answer!.trim().isEmpty)
          ? rawAnswered.copyWith(answer: resolvedAnswer)
          : rawAnswered;

      try {
        final updated = await _mutateQueued(
          (Map<String, _InboxQueuedEntry> map) {
            if (queued) {
              map[approvalId] = (
                answer: resolvedAnswer,
                idempotencyKey: idemKey,
              );
            } else {
              map.remove(approvalId);
            }
          },
          db: db,
          accountId: accountId,
        );
        if (ref.mounted && accountId == _accountId) {
          final merged = Map<String, _InboxQueuedEntry>.from(_queuedCache);
          for (final entry in updated.entries) {
            merged[entry.key] = entry.value;
          }
          if (queued) {
            merged[approvalId] = (
              answer: resolvedAnswer,
              idempotencyKey: idemKey,
            );
          } else {
            merged.remove(approvalId);
          }
          _queuedCache = merged;
          _queuedVersion++;
          _reapplyQueuedOverlay();
        }
      } catch (_) {
        // Best-effort Drift persistence.
      }
      try {
        // Persist the raw server payload for queued responses so cache-first
        // reloads never mistake a synthetic answer on an open row for a
        // server-answered approval.
        await db.upsertApproval(
              queued ? rawAnswered : answered,
              accountId: accountId,
              cachedAt: DateTime.now().toUtc(),
            );
      } catch (_) {
        // Cache update is best-effort.
      }
      return (approval: answered, queued: queued);
    } on DioException catch (err) {
      throw _toApiException(err);
    }
  }

  HugoApiException _toApiException(DioException err) {
    final base = HugoApiException.fromDio(err);
    if (base.problem != null) return base;
    final data = err.response?.data;
    if (data is Map) {
      final code = data['code']?.toString() ?? '';
      final detail = data['detail']?.toString();
      final title = data['title']?.toString();
      if (code.isNotEmpty ||
          (detail != null && detail.isNotEmpty) ||
          (title != null && title.isNotEmpty)) {
        final status = err.response?.statusCode ?? base.statusCode ?? 0;
        final problem = Problem(
          type: data['type']?.toString() ?? 'about:blank',
          title: (title != null && title.isNotEmpty) ? title : 'Request failed',
          status: status,
          code: code,
          detail: detail,
        );
        return HugoApiException(
          message: detail ?? problem.title,
          statusCode: status,
          problem: problem,
          isOffline: base.isOffline,
        );
      }
    }
    return base;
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
      final result = await _submitInboxAnswer(
        approvalId,
        <String, Object?>{'answer': wire},
      );
      if (!ref.mounted) return;
      final answered = result.approval;
      final queued = result.queued;
      final nextItems = state.approvals
          .map((Approval a) => a.id == approvalId ? answered : a)
          .toList(growable: false);
      final nextSubmitting = Set<String>.from(state.submittingIds)
        ..remove(approvalId);
      final nextRuleAdded = Set<String>.from(state.ruleAddedIds);
      if (answer == HugoApprovalAnswer.allowAlways) {
        nextRuleAdded.add(approvalId);
      }
      final nextQueued = Set<String>.from(state.queuedIds);
      if (queued) {
        nextQueued.add(approvalId);
      } else {
        nextQueued.remove(approvalId);
      }
      state = state.copyWith(
        approvals: nextItems,
        submittingIds: nextSubmitting,
        ruleAddedIds: nextRuleAdded,
        queuedIds: nextQueued,
        bulkResultMessage: queued
            ? 'Answer queued — will apply when bot reconnects.'
            : state.bulkResultMessage,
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

  /// Bulk-allows all pending approvals matching the active identical action
  /// kind, locking target IDs up front and persisting each succeeded answer
  /// immediately so partial failures never replay already-answered IDs.
  Future<void> bulkAllowIdentical() async {
    if (state.bulkSubmitting) return;
    final targets = state.bulkIdenticalTargets
        .where(
          (Approval a) =>
              a.id != null &&
              a.id!.isNotEmpty &&
              !state.submittingIds.contains(a.id) &&
              !state.queuedIds.contains(a.id),
        )
        .toList(growable: false);
    if (targets.isEmpty) return;

    final kind = targets.first.kind ?? 'change';
    final lockedIds = targets.map((Approval a) => a.id!).toSet();
    state = state.copyWith(
      bulkSubmitting: true,
      submittingIds: <String>{...state.submittingIds, ...lockedIds},
      clearBulkResult: true,
      clearActionError: true,
    );

    var succeeded = 0;
    var queuedCount = 0;
    try {
      for (final item in targets) {
        final id = item.id!;
        try {
          final result = await _submitInboxAnswer(
            id,
            <String, Object?>{'answer': 'allow_once'},
          );
          if (!ref.mounted) return;
          succeeded++;
          if (result.queued) queuedCount++;
          final nextItems = state.approvals
              .map((Approval a) => a.id == id ? result.approval : a)
              .toList(growable: false);
          final nextQueued = Set<String>.from(state.queuedIds);
          if (result.queued) {
            nextQueued.add(id);
          } else {
            nextQueued.remove(id);
          }
          state = state.copyWith(
            approvals: nextItems,
            queuedIds: nextQueued,
          );
        } on HugoApiException catch (apiError) {
          if (!ref.mounted) return;
          if (apiError.statusCode == 409) {
            switch (_classify409(apiError)) {
              case _InboxConflictKind.alreadyAnswered:
                succeeded++;
                state = state.copyWith(
                  approvals: state.approvals
                      .map(
                        (Approval a) =>
                            a.id == id ? a.copyWith(status: 'answered') : a,
                      )
                      .toList(growable: false),
                );
                continue;
              case _InboxConflictKind.expired:
                state = state.copyWith(
                  approvals: state.approvals
                      .map(
                        (Approval a) =>
                            a.id == id ? a.copyWith(status: 'expired') : a,
                      )
                      .toList(growable: false),
                );
                continue;
              case _InboxConflictKind.cancelled:
                state = state.copyWith(
                  approvals: state.approvals
                      .map(
                        (Approval a) =>
                            a.id == id ? a.copyWith(status: 'cancelled') : a,
                      )
                      .toList(growable: false),
                );
                continue;
              case _InboxConflictKind.idempotencyReuse:
                // Another submit with the same idempotency key is in flight;
                // do not mutate local status or count as succeeded.
                continue;
              case _InboxConflictKind.unknown:
                rethrow;
            }
          }
          rethrow;
        } finally {
          lockedIds.remove(id);
          if (ref.mounted) {
            final nextSubmitting = Set<String>.from(state.submittingIds)
              ..remove(id);
            state = state.copyWith(submittingIds: nextSubmitting);
          }
        }
      }
      if (!ref.mounted) return;
      final msg = queuedCount > 0
          ? 'Allowed $succeeded identical "$kind" approvals ($queuedCount queued for offline delivery).'
          : 'Allowed $succeeded identical "$kind" approvals.';
      state = state.copyWith(
        bulkSubmitting: false,
        bulkResultMessage: msg,
      );
      _emitLog(
        level: 'info',
        msg: 'inbox bulk allow identical succeeded',
        outcome: queuedCount > 0 ? 'bulk_queued' : 'bulk_allow_once',
      );
    } catch (error) {
      if (!ref.mounted) return;
      final detail = _describeError(error);
      state = state.copyWith(
        bulkSubmitting: false,
        actionError: succeeded > 0
            ? 'Allowed $succeeded of ${targets.length} approvals before error: $detail'
            : detail,
      );
      _emitLog(
        level: 'warn',
        msg: 'inbox bulk allow identical failed',
        outcome: _errorOutcome(error),
      );
    } finally {
      if (ref.mounted && lockedIds.isNotEmpty) {
        final nextSubmitting = Set<String>.from(state.submittingIds)
          ..removeAll(lockedIds);
        state = state.copyWith(
          bulkSubmitting: false,
          submittingIds: nextSubmitting,
        );
      }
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
    NotifierProvider.autoDispose<ApprovalsInboxController, ApprovalsInboxState>(
  ApprovalsInboxController.new,
);
