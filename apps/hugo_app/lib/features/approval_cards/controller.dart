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

/// Route arguments identifying the conversation card context for S04.
@immutable
class ApprovalCardsArgs {
  const ApprovalCardsArgs({
    required this.botId,
    required this.conversationId,
    this.focusApprovalId,
  });

  final String botId;
  final String conversationId;
  final String? focusApprovalId;

  @override
  bool operator ==(Object other) =>
      identical(this, other) ||
      other is ApprovalCardsArgs &&
          other.botId == botId &&
          other.conversationId == conversationId &&
          other.focusApprovalId == focusApprovalId;

  @override
  int get hashCode => Object.hash(botId, conversationId, focusApprovalId);
}

/// UI state for an inline bot question card (`ask_user`, `request_secret`,
/// or `question.asked`).
///
/// Only approval-backed choices whose values map to the OpenAPI approval answer
/// enum (`allow_once`, `allow_conversation`, `allow_always`, `deny`) are
/// interactive; general `ask_user` and `request_secret` cards render read-only
/// until the Question Answer REST endpoint ships (`GAP-REPORT.md` G-048).
@immutable
class ApprovalQuestionItem {
  const ApprovalQuestionItem({
    required this.id,
    required this.question,
    this.kind = 'ask_user',
    this.secretName,
    this.options = const <HugoQuestionOption>[],
    this.recordedAnswer,
    this.allowCustomAnswer = false,
  });

  final String id;
  final String question;
  final String kind;
  final String? secretName;
  final List<HugoQuestionOption> options;
  final String? recordedAnswer;
  final bool allowCustomAnswer;

  bool get isSecret => kind == 'request_secret';

  ApprovalQuestionItem copyWith({
    String? recordedAnswer,
  }) {
    return ApprovalQuestionItem(
      id: id,
      question: question,
      kind: kind,
      secretName: secretName,
      options: options,
      recordedAnswer: recordedAnswer ?? this.recordedAnswer,
      allowCustomAnswer: allowCustomAnswer,
    );
  }
}

/// UI state for a CR-009 masked 6-digit MFA Quick-Entry card (F26).
/// Never stores or exposes entered verification codes.
@immutable
class MfaQuickEntryItem {
  const MfaQuickEntryItem({
    required this.requestId,
    required this.site,
    this.challengeId,
    this.computerId,
    this.attemptsRemaining = 3,
    this.submitted = false,
    this.accepted = false,
    this.escalatedToTakeover = false,
    this.submitting = false,
    this.errorMessage,
  });

  final String requestId;
  final String site;
  final String? challengeId;
  final String? computerId;
  final int attemptsRemaining;
  final bool submitted;
  final bool accepted;
  final bool escalatedToTakeover;
  final bool submitting;
  final String? errorMessage;

  MfaQuickEntryItem copyWith({
    int? attemptsRemaining,
    bool? submitted,
    bool? accepted,
    bool? escalatedToTakeover,
    bool? submitting,
    String? errorMessage,
    bool clearError = false,
  }) {
    return MfaQuickEntryItem(
      requestId: requestId,
      site: site,
      challengeId: challengeId,
      computerId: computerId,
      attemptsRemaining: attemptsRemaining ?? this.attemptsRemaining,
      submitted: submitted ?? this.submitted,
      accepted: accepted ?? this.accepted,
      escalatedToTakeover: escalatedToTakeover ?? this.escalatedToTakeover,
      submitting: submitting ?? this.submitting,
      errorMessage: clearError ? null : (errorMessage ?? this.errorMessage),
    );
  }
}

/// UI state for a CR-009 Batched Routine Approval Bundle card (F25).
@immutable
class RoutineBatchItem {
  const RoutineBatchItem({
    required this.batchId,
    required this.routineName,
    required this.approvalIds,
    required this.stepSummaries,
    this.approved = false,
    this.submitting = false,
    this.errorMessage,
  });

  final String batchId;
  final String routineName;
  final List<String> approvalIds;
  final List<String> stepSummaries;
  final bool approved;
  final bool submitting;
  final String? errorMessage;

  RoutineBatchItem copyWith({
    bool? approved,
    bool? submitting,
    String? errorMessage,
    bool clearError = false,
  }) {
    return RoutineBatchItem(
      batchId: batchId,
      routineName: routineName,
      approvalIds: approvalIds,
      stepSummaries: stepSummaries,
      approved: approved ?? this.approved,
      submitting: submitting ?? this.submitting,
      errorMessage: clearError ? null : (errorMessage ?? this.errorMessage),
    );
  }
}

/// UI state for a CR-009 Discovered Digital MCP Consent card (F28).
@immutable
class DiscoveryConsentItem {
  const DiscoveryConsentItem({
    required this.integrationId,
    required this.domain,
    required this.connectorName,
    this.transport = 'streamable_http',
    this.origin = 'dns_discovery',
    this.botId,
    this.decision,
    this.policyRoutingMode,
    this.submitting = false,
    this.errorMessage,
  });

  final String integrationId;
  final String domain;
  final String connectorName;
  final String transport;
  final String origin;
  final String? botId;
  final IntegrationDecisionRequestDecisionEnum? decision;
  final PutIntegrationDomainPolicyRequestRoutingModeEnum? policyRoutingMode;
  final bool submitting;
  final String? errorMessage;

  bool get isDecided => decision != null;

  DiscoveryConsentItem copyWith({
    IntegrationDecisionRequestDecisionEnum? decision,
    PutIntegrationDomainPolicyRequestRoutingModeEnum? policyRoutingMode,
    bool? submitting,
    String? errorMessage,
    bool clearError = false,
  }) {
    return DiscoveryConsentItem(
      integrationId: integrationId,
      domain: domain,
      connectorName: connectorName,
      transport: transport,
      origin: origin,
      botId: botId,
      decision: decision ?? this.decision,
      policyRoutingMode: policyRoutingMode ?? this.policyRoutingMode,
      submitting: submitting ?? this.submitting,
      errorMessage: clearError ? null : (errorMessage ?? this.errorMessage),
    );
  }
}

/// Optional supplemental cards injected via provider override (for live runtime
/// wiring or focused tests alongside cloud API responses).
@immutable
class ApprovalCardsSupplement {
  const ApprovalCardsSupplement({
    this.questions = const <ApprovalQuestionItem>[],
    this.mfaChallenges = const <MfaQuickEntryItem>[],
    this.routineBatches = const <RoutineBatchItem>[],
    this.discoveryCards = const <DiscoveryConsentItem>[],
  });

  final List<ApprovalQuestionItem> questions;
  final List<MfaQuickEntryItem> mfaChallenges;
  final List<RoutineBatchItem> routineBatches;
  final List<DiscoveryConsentItem> discoveryCards;
}

final approvalCardsSupplementProvider =
    Provider.family<ApprovalCardsSupplement, ApprovalCardsArgs>(
  (Ref ref, ApprovalCardsArgs args) => const ApprovalCardsSupplement(),
);

/// Controls whether S04 automatically queries sign-in requests on load.
final approvalCardsLoadSignInsProvider = Provider<bool>((Ref ref) => true);

/// Immutable screen state for S04 Approval & Question Cards.
@immutable
class ApprovalCardsState {
  const ApprovalCardsState({
    required this.status,
    this.approvals = const <Approval>[],
    this.focusedApprovalId,
    this.questions = const <ApprovalQuestionItem>[],
    this.mfaChallenges = const <MfaQuickEntryItem>[],
    this.routineBatches = const <RoutineBatchItem>[],
    this.discoveryCards = const <DiscoveryConsentItem>[],
    this.ruleAddedApprovalIds = const <String>{},
    this.queuedApprovalIds = const <String>{},
    this.submittingApprovalIds = const <String>{},
    this.isOffline = false,
    this.offlineBanner,
    this.errorMessage,
    this.actionNotice,
    this.lastSyncedAt,
  });

  const ApprovalCardsState.loading() : this(status: HugoScreenStatus.loading);

  final HugoScreenStatus status;
  final List<Approval> approvals;
  final String? focusedApprovalId;
  final List<ApprovalQuestionItem> questions;
  final List<MfaQuickEntryItem> mfaChallenges;
  final List<RoutineBatchItem> routineBatches;
  final List<DiscoveryConsentItem> discoveryCards;
  final Set<String> ruleAddedApprovalIds;
  final Set<String> queuedApprovalIds;
  final Set<String> submittingApprovalIds;
  final bool isOffline;
  final String? offlineBanner;
  final String? errorMessage;
  final String? actionNotice;
  final DateTime? lastSyncedAt;

  bool get hasAnyCards =>
      approvals.isNotEmpty ||
      questions.isNotEmpty ||
      mfaChallenges.isNotEmpty ||
      routineBatches.isNotEmpty ||
      discoveryCards.isNotEmpty;

  Approval? get focusedApproval {
    if (approvals.isEmpty) return null;
    if (focusedApprovalId != null) {
      for (final item in approvals) {
        if (item.id == focusedApprovalId) return item;
      }
    }
    for (final item in approvals) {
      if (isApprovalOpen(item)) return item;
    }
    return approvals.first;
  }

  ApprovalCardsState copyWith({
    HugoScreenStatus? status,
    List<Approval>? approvals,
    String? focusedApprovalId,
    List<ApprovalQuestionItem>? questions,
    List<MfaQuickEntryItem>? mfaChallenges,
    List<RoutineBatchItem>? routineBatches,
    List<DiscoveryConsentItem>? discoveryCards,
    Set<String>? ruleAddedApprovalIds,
    Set<String>? queuedApprovalIds,
    Set<String>? submittingApprovalIds,
    bool? isOffline,
    String? offlineBanner,
    bool clearOfflineBanner = false,
    String? errorMessage,
    bool clearError = false,
    String? actionNotice,
    bool clearActionNotice = false,
    DateTime? lastSyncedAt,
  }) {
    return ApprovalCardsState(
      status: status ?? this.status,
      approvals: approvals ?? this.approvals,
      focusedApprovalId: focusedApprovalId ?? this.focusedApprovalId,
      questions: questions ?? this.questions,
      mfaChallenges: mfaChallenges ?? this.mfaChallenges,
      routineBatches: routineBatches ?? this.routineBatches,
      discoveryCards: discoveryCards ?? this.discoveryCards,
      ruleAddedApprovalIds: ruleAddedApprovalIds ?? this.ruleAddedApprovalIds,
      queuedApprovalIds: queuedApprovalIds ?? this.queuedApprovalIds,
      submittingApprovalIds:
          submittingApprovalIds ?? this.submittingApprovalIds,
      isOffline: isOffline ?? this.isOffline,
      offlineBanner: clearOfflineBanner
          ? null
          : (offlineBanner ?? this.offlineBanner),
      errorMessage: clearError ? null : (errorMessage ?? this.errorMessage),
      actionNotice: clearActionNotice
          ? null
          : (actionNotice ?? this.actionNotice),
      lastSyncedAt: lastSyncedAt ?? this.lastSyncedAt,
    );
  }
}

/// Maps wire answer strings (`allow_once`, `allow_conversation`, `allow_always`,
/// `deny`) into [HugoApprovalAnswer].
HugoApprovalAnswer? parseApprovalAnswer(String? raw) {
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

/// Converts [HugoApprovalAnswer] into the canonical OpenAPI wire string.
String encodeApprovalAnswer(HugoApprovalAnswer answer) {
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

/// Extracts display-safe plain-language detail rows from [Approval.detail].
Map<String, String> formatApprovalDetails(Object? detail) {
  if (detail is! Map) return const <String, String>{};
  final out = <String, String>{};
  const hiddenKeys = <String>{
    'card_kind',
    'batch_approvals',
    'secret',
    'password',
    'token',
    'code',
  };
  for (final entry in detail.entries) {
    final key = entry.key.toString();
    if (hiddenKeys.contains(key.toLowerCase())) continue;
    final val = entry.value;
    if (val == null) continue;
    final rendered = val is List ? val.join(', ') : val.toString();
    if (rendered.trim().isNotEmpty) {
      out[key.replaceAll('_', ' ')] = rendered;
    }
  }
  return out;
}

const String _kQueuedApprovalsMetaScope = 'approvals:queued_answers';

/// Returns `true` when [approval] is still unanswered and awaiting human action
/// (`status == 'open'`, or `'pending'` from local cache, with no recorded answer).
bool isApprovalOpen(Approval approval) {
  final status = (approval.status ?? 'open').toLowerCase();
  if (status != 'open' && status != 'pending') return false;
  final answer = approval.answer;
  return answer == null || answer.trim().isEmpty;
}

/// Returns `true` when [approval] is in a terminal server state (`answered`,
/// `expired`, `cancelled`, `denied`).
bool _isApprovalTerminal(Approval approval) {
  final status = (approval.status ?? '').toLowerCase();
  return status == 'answered' ||
      status == 'expired' ||
      status == 'cancelled' ||
      status == 'denied';
}

/// Returns `true` when an `answerApproval` response was queued for offline
/// bot delivery (`HTTP 202 Accepted`, `X-Hugo-Command-CSeq`, or
/// `detail['queued_command_cseq']`).
bool isApprovalQueuedResponse(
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

/// Scoped event stream for S04 Approval Cards.
///
/// Subscribes to `conversation:<conversationId>` and `bot:<botId>` on the
/// shared [EventStreamClient] (which calls `connect()` and sends WebSocket
/// `subscribe` frames) whenever `shellPermissionsProvider` grants `event:read`.
final approvalCardsScopedEventsProvider =
    StreamProvider.autoDispose.family<HugoEvent, ApprovalCardsArgs>(
  (Ref ref, ApprovalCardsArgs args) {
    final perms = ref.watch(shellPermissionsProvider).maybeWhen(
          data: (ShellPermissions value) => value,
          orElse: ShellPermissions.empty,
        );
    if (!perms.can('event', 'read')) {
      return const Stream<HugoEvent>.empty();
    }
    final client = ref.watch(eventStreamClientProvider);
    final controller = StreamController<HugoEvent>.broadcast();
    final convSub = client
        .subscribe(EventSubscriptionScope.conversation(args.conversationId))
        .listen(controller.add);
    final botSub = client
        .subscribe(EventSubscriptionScope.bot(args.botId))
        .listen(controller.add);
    ref.onDispose(() {
      unawaited(convSub.cancel());
      unawaited(botSub.cancel());
      unawaited(controller.close());
    });
    return controller.stream;
  },
);

/// Controller for S04 Approval, Question, and CR-009 Interactive Cards.
class ApprovalCardsController extends Notifier<ApprovalCardsState> {
  ApprovalCardsController(this.args);

  final ApprovalCardsArgs args;
  StreamSubscription<CachedSnapshot<List<Approval>>>? _approvalsSub;
  final Map<String, ({String answer, String idempotencyKey})> _queuedStore =
      <String, ({String answer, String idempotencyKey})>{};
  final Map<String, String> _idempotencyKeys = <String, String>{};
  bool _queuedStoreLoaded = false;
  final Random _random = Random.secure();

  Future<void> _ensureQueuedStoreLoaded() async {
    if (_queuedStoreLoaded) return;
    _queuedStoreLoaded = true;
    try {
      final accountId = ref.read(activeAccountIdProvider);
      final meta = await ref.read(hugoCacheDbProvider).getSyncMeta(
            accountId: accountId,
            scopeKey: _kQueuedApprovalsMetaScope,
          );
      final raw = meta?.nextCursor;
      if (raw == null || raw.isEmpty) return;
      final decoded = jsonDecode(raw);
      if (decoded is! Map) return;
      for (final entry in decoded.entries) {
        final id = entry.key.toString();
        final val = entry.value;
        if (val is Map) {
          final ans = val['answer']?.toString() ?? '';
          final key = val['idempotency_key']?.toString() ?? '';
          if (ans.isNotEmpty) {
            _queuedStore[id] = (
              answer: ans,
              idempotencyKey:
                  key.isNotEmpty ? key : resolveIdempotencyKey(null),
            );
            if (key.isNotEmpty) {
              _idempotencyKeys[id] = key;
            }
          }
        }
      }
    } catch (_) {
      // Best-effort Drift hydration; never block approval card rendering.
    }
  }

  Future<void> _persistQueuedStore() async {
    try {
      final accountId = ref.read(activeAccountIdProvider);
      final encoded = jsonEncode(<String, Object?>{
        for (final entry in _queuedStore.entries)
          entry.key: <String, String>{
            'answer': entry.value.answer,
            'idempotency_key': entry.value.idempotencyKey,
          },
      });
      await ref.read(hugoCacheDbProvider).setSyncMeta(
            accountId: accountId,
            scopeKey: _kQueuedApprovalsMetaScope,
            lastSyncedAt: DateTime.now().toUtc(),
            nextCursor: encoded,
          );
    } catch (_) {
      // Best-effort Drift write.
    }
  }

  String _stableIdempotencyKey(String approvalId) {
    final existingQueued = _queuedStore[approvalId]?.idempotencyKey;
    if (existingQueued != null && existingQueued.isNotEmpty) {
      _idempotencyKeys[approvalId] = existingQueued;
      return existingQueued;
    }
    return _idempotencyKeys.putIfAbsent(
      approvalId,
      () => resolveIdempotencyKey(null),
    );
  }

  ({List<Approval> items, Set<String> queuedIds, bool dirty})
      _overlayQueuedApprovals(List<Approval> raw) {
    var dirty = false;
    final nextQueued = <String>{};
    final out = <Approval>[];
    for (final item in raw) {
      final id = item.id;
      if (id == null || id.isEmpty) {
        out.add(item);
        continue;
      }
      if (_isApprovalTerminal(item) ||
          (item.answer != null &&
              item.answer!.trim().isNotEmpty &&
              !isApprovalQueuedResponse(null, item))) {
        if (_queuedStore.remove(id) != null) {
          dirty = true;
        }
        out.add(item);
        continue;
      }
      final persisted = _queuedStore[id];
      if (persisted != null) {
        nextQueued.add(id);
        out.add(
          item.answer != null && item.answer!.trim().isNotEmpty
              ? item
              : item.copyWith(answer: persisted.answer),
        );
      } else if (isApprovalQueuedResponse(null, item)) {
        nextQueued.add(id);
        out.add(item);
      } else {
        out.add(item);
      }
    }
    return (items: out, queuedIds: nextQueued, dirty: dirty);
  }

  @override
  ApprovalCardsState build() {
    ref.onDispose(() {
      unawaited(_approvalsSub?.cancel());
      _approvalsSub = null;
    });

    ref.listen<AsyncValue<HugoEvent>>(
      approvalCardsScopedEventsProvider(args),
      (AsyncValue<HugoEvent>? previous, AsyncValue<HugoEvent> next) {
        next.whenData(applyEvent);
      },
    );

    ref.listen<AsyncValue<HugoEvent>>(allEventsProvider, (
      AsyncValue<HugoEvent>? previous,
      AsyncValue<HugoEvent> next,
    ) {
      next.whenData(applyEvent);
    });

    final supplement = ref.watch(approvalCardsSupplementProvider(args));
    final initial = ApprovalCardsState(
      status: supplement.questions.isNotEmpty ||
              supplement.mfaChallenges.isNotEmpty ||
              supplement.routineBatches.isNotEmpty ||
              supplement.discoveryCards.isNotEmpty
          ? HugoScreenStatus.ready
          : HugoScreenStatus.loading,
      focusedApprovalId: args.focusApprovalId,
      questions: supplement.questions,
      mfaChallenges: supplement.mfaChallenges,
      routineBatches: supplement.routineBatches,
      discoveryCards: supplement.discoveryCards,
    );

    scheduleMicrotask(_subscribe);
    return initial;
  }

  void _subscribe() {
    if (!ref.mounted) return;
    unawaited(_approvalsSub?.cancel());
    final repo = ref.read(approvalRepositoryProvider);
    _approvalsSub = repo.watchApprovals().listen(
      (CachedSnapshot<List<Approval>> snapshot) async {
        await _ensureQueuedStoreLoaded();
        if (!ref.mounted) return;
        final rawFiltered = _filterForConversation(snapshot.data);
        final overlaid = _overlayQueuedApprovals(rawFiltered);
        if (overlaid.dirty) {
          unawaited(_persistQueuedStore());
        }
        final filtered = overlaid.items;
        final derived = _deriveCardsFromApprovals(filtered);
        final supplement = ref.read(approvalCardsSupplementProvider(args));

        final mergedQuestions = _mergeQuestions(
          <ApprovalQuestionItem>[...supplement.questions, ...derived.questions],
          state.questions,
        );
        final mergedMfa = _mergeMfa(
          <MfaQuickEntryItem>[
            ...supplement.mfaChallenges,
            ...derived.mfaChallenges,
          ],
          state.mfaChallenges,
        );
        final mergedBatches = _mergeBatches(
          <RoutineBatchItem>[
            ...supplement.routineBatches,
            ...derived.routineBatches,
          ],
          state.routineBatches,
        );
        final mergedDiscovery = _mergeDiscovery(
          <DiscoveryConsentItem>[
            ...supplement.discoveryCards,
            ...derived.discoveryCards,
          ],
          state.discoveryCards,
        );

        final hasData = filtered.isNotEmpty ||
            mergedQuestions.isNotEmpty ||
            mergedMfa.isNotEmpty ||
            mergedBatches.isNotEmpty ||
            mergedDiscovery.isNotEmpty;

        final HugoScreenStatus nextStatus;
        if (snapshot.isOffline) {
          nextStatus = HugoScreenStatus.offline;
        } else if (!hasData) {
          nextStatus = HugoScreenStatus.empty;
        } else {
          nextStatus = HugoScreenStatus.ready;
        }

        state = state.copyWith(
          status: nextStatus,
          approvals: filtered,
          focusedApprovalId: _pickFocusedId(filtered, state.focusedApprovalId),
          questions: mergedQuestions,
          mfaChallenges: mergedMfa,
          routineBatches: mergedBatches,
          discoveryCards: mergedDiscovery,
          queuedApprovalIds: overlaid.queuedIds,
          isOffline: snapshot.isOffline,
          offlineBanner: snapshot.isOffline
              ? 'Offline — showing cached approvals. Answers will queue when reconnected.'
              : null,
          clearOfflineBanner: !snapshot.isOffline,
          clearError: true,
          lastSyncedAt: snapshot.lastSyncedAt,
        );
      },
      onError: (Object error, StackTrace stackTrace) {
        if (!ref.mounted) return;
        final offline = isNetworkOfflineError(error);
        final hasExisting = state.hasAnyCards;
        if (offline && hasExisting) {
          state = state.copyWith(
            status: HugoScreenStatus.offline,
            isOffline: true,
            offlineBanner: 'Offline — showing cached approval cards.',
            clearError: true,
          );
        } else if (offline) {
          state = state.copyWith(
            status: HugoScreenStatus.offline,
            isOffline: true,
            offlineBanner: 'Offline — reconnect to load approvals.',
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
          msg: 'failed to load approval cards',
          outcome: offline ? 'offline' : 'error',
        );
      },
    );

    if (ref.read(approvalCardsLoadSignInsProvider)) {
      unawaited(_loadMfaSignIns());
    }
  }

  Future<void> _loadMfaSignIns() async {
    ShellPermissions perms;
    try {
      perms = await ref.read(shellPermissionsProvider.future);
    } catch (_) {
      perms = ShellPermissions.empty();
    }
    if (!ref.mounted) return;
    // `approver` holds `signin:write` but not `sign_in:read`; gate REST polling
    // on `sign_in:read` so approvers do not trigger noisy 403s (GAP-REPORT G-049).
    if (!perms.can('sign_in', 'read')) return;

    try {
      // Omit `status` query parameter and filter client-side for non-closed
      // sign-in requests (`pending` or `taken_over`), since the backend accepts
      // MFA quick-entry codes in any non-closed state.
      final response = await ref
          .read(hugoApiProvider)
          .getSigninApi()
          .listSignInRequests(botId: args.botId);
      if (!ref.mounted) return;
      final items = response.data?.items ?? const <SignInRequest>[];
      final mfaFromSignIns = <MfaQuickEntryItem>[];
      for (final req in items) {
        final id = req.id;
        if (id == null || id.isEmpty) continue;
        final status = (req.status ?? 'pending').toLowerCase();
        if (status != 'pending' && status != 'taken_over') continue;
        final reasonLower = (req.reason ?? '').toLowerCase();
        if (reasonLower.contains('mfa') ||
            reasonLower.contains('otp') ||
            reasonLower.contains('2fa') ||
            reasonLower.contains('code')) {
          mfaFromSignIns.add(
            MfaQuickEntryItem(
              requestId: id,
              site: req.site ?? 'sign-in site',
              computerId: req.computerId,
            ),
          );
        }
      }
      if (mfaFromSignIns.isEmpty) return;
      final merged = _mergeMfa(mfaFromSignIns, state.mfaChallenges);
      state = state.copyWith(
        status: state.isOffline
            ? HugoScreenStatus.offline
            : HugoScreenStatus.ready,
        mfaChallenges: merged,
      );
    } catch (_) {
      // Sign-in MFA enrichment is best-effort; never fail approval cards on it.
    }
  }

  List<Approval> _filterForConversation(List<Approval> all) {
    final matching = <Approval>[];
    for (final item in all) {
      final detail = item.detail is Map ? item.detail as Map : null;
      final itemBotId = detail?['bot_id']?.toString();
      final itemConvId = detail?['conversation_id']?.toString();
      final matchesConv = itemConvId == null ||
          itemConvId.isEmpty ||
          itemConvId == args.conversationId;
      final matchesBot = itemBotId == null ||
          itemBotId.isEmpty ||
          itemBotId == args.botId;
      final isFocused = args.focusApprovalId != null &&
          args.focusApprovalId!.isNotEmpty &&
          item.id == args.focusApprovalId;
      if (isFocused || (matchesConv && matchesBot)) {
        matching.add(item);
      }
    }
    return matching;
  }

  ApprovalCardsSupplement _deriveCardsFromApprovals(List<Approval> approvals) {
    final questions = <ApprovalQuestionItem>[];
    final mfaChallenges = <MfaQuickEntryItem>[];
    final discoveryCards = <DiscoveryConsentItem>[];
    final batchGroups = <String, List<Approval>>{};

    for (final item in approvals) {
      final detail = item.detail is Map ? item.detail as Map : null;
      if (detail == null) continue;
      final cardKind = detail['card_kind']?.toString();
      if (cardKind == 'question' || cardKind == 'request_secret') {
        final rawChoices = detail['choices'];
        final options = <HugoQuestionOption>[];
        if (rawChoices is List) {
          for (var i = 0; i < rawChoices.length; i++) {
            final label = rawChoices[i].toString();
            options.add(
              HugoQuestionOption(id: 'opt_$i', label: label),
            );
          }
        }
        final questionKind = cardKind == 'request_secret'
            ? 'request_secret'
            : (detail['question_kind']?.toString() ?? 'ask_user');
        questions.add(
          ApprovalQuestionItem(
            id: item.id ?? 'q_${questions.length}',
            question: detail['prompt']?.toString() ??
                item.summary ??
                'Please answer the bot question.',
            kind: questionKind,
            secretName: detail['secret_name']?.toString() ??
                detail['name']?.toString(),
            options: options,
            recordedAnswer: item.answer,
          ),
        );
      } else if (cardKind == 'mfa_quick_entry') {
        final requestId = detail['request_id']?.toString() ?? item.id ?? '';
        if (requestId.isNotEmpty) {
          mfaChallenges.add(
            MfaQuickEntryItem(
              requestId: requestId,
              site: detail['site']?.toString() ?? item.summary ?? 'account',
              challengeId: detail['challenge_id']?.toString(),
              computerId: detail['computer_id']?.toString(),
            ),
          );
        }
      } else if (cardKind == 'discovery_consent') {
        final integrationId =
            detail['integration_id']?.toString() ?? item.id ?? '';
        final domain = detail['domain']?.toString() ?? '';
        if (integrationId.isNotEmpty && domain.isNotEmpty) {
          discoveryCards.add(
            DiscoveryConsentItem(
              integrationId: integrationId,
              domain: domain,
              connectorName:
                  detail['connector_name']?.toString() ?? 'discovered-mcp',
              transport: detail['transport']?.toString() ?? 'streamable_http',
              origin: detail['origin']?.toString() ?? 'dns_discovery',
              botId: detail['bot_id']?.toString() ?? args.botId,
            ),
          );
        }
      }

      final batchId = detail['routine_fire_id']?.toString() ??
          detail['batch_id']?.toString();
      if (batchId != null && batchId.isNotEmpty && isApprovalOpen(item)) {
        batchGroups.putIfAbsent(batchId, () => <Approval>[]).add(item);
      }
    }

    final batches = <RoutineBatchItem>[];
    for (final entry in batchGroups.entries) {
      if (entry.value.length < 2) continue;
      final firstDetail =
          entry.value.first.detail is Map ? entry.value.first.detail as Map : null;
      batches.add(
        RoutineBatchItem(
          batchId: entry.key,
          routineName:
              firstDetail?['routine_name']?.toString() ?? 'Routine wave',
          approvalIds: entry.value
              .map((Approval a) => a.id ?? '')
              .where((String id) => id.isNotEmpty)
              .toList(growable: false),
          stepSummaries: entry.value
              .map((Approval a) => a.summary ?? a.kind ?? 'Pending step')
              .toList(growable: false),
        ),
      );
    }

    return ApprovalCardsSupplement(
      questions: questions,
      mfaChallenges: mfaChallenges,
      routineBatches: batches,
      discoveryCards: discoveryCards,
    );
  }

  String? _pickFocusedId(List<Approval> items, String? current) {
    if (items.isEmpty) return null;
    if (current != null && items.any((Approval a) => a.id == current)) {
      return current;
    }
    if (args.focusApprovalId != null &&
        items.any((Approval a) => a.id == args.focusApprovalId)) {
      return args.focusApprovalId;
    }
    for (final a in items) {
      if (isApprovalOpen(a)) return a.id;
    }
    return items.first.id;
  }

  void selectApproval(String approvalId) {
    state = state.copyWith(focusedApprovalId: approvalId);
  }

  void refresh() {
    state = state.copyWith(
      status: HugoScreenStatus.loading,
      clearError: true,
    );
    _subscribe();
  }

  /// Filters incoming AsyncAPI events by `botId` and `conversationId`,
  /// treating omitted/null optional envelope fields as a match (consistent
  /// with `_filterForConversation`) so `signin.requested` and other events
  /// without conversation IDs are never silently dropped.
  bool _matchesEventScope(
    HugoEvent event, {
    Map<String, Object?>? detail,
  }) {
    final evBot = event.botId ?? detail?['bot_id']?.toString();
    if (evBot != null && evBot.isNotEmpty && evBot != args.botId) {
      return false;
    }
    final evConv = event.conversationId ?? detail?['conversation_id']?.toString();
    if (evConv != null && evConv.isNotEmpty && evConv != args.conversationId) {
      return false;
    }
    return true;
  }

  /// Applies live AsyncAPI events to keep cards synchronized across devices.
  void applyEvent(HugoEvent event) {
    if (!ref.mounted) return;
    switch (event) {
      case ApprovalRequestedEvent():
        if (!_matchesEventScope(event, detail: event.data.detail)) {
          return;
        }
        final next = Approval(
          id: event.data.id,
          runId: event.runId,
          toolCallId: event.data.toolCallId,
          kind: event.data.kind,
          summary: event.data.summary,
          detail: event.data.detail,
          status: 'open',
          createdAt: event.at,
        );
        final updated = <Approval>[
          next,
          ...state.approvals.where((Approval a) => a.id != next.id),
        ];
        state = state.copyWith(
          status: state.isOffline
              ? HugoScreenStatus.offline
              : HugoScreenStatus.ready,
          approvals: updated,
          focusedApprovalId: state.focusedApprovalId ?? next.id,
        );
      case ApprovalAnsweredEvent():
        if (_queuedStore.remove(event.data.id) != null) {
          unawaited(_persistQueuedStore());
        }
        if (!state.approvals.any((Approval a) => a.id == event.data.id)) {
          return;
        }
        final updated = state.approvals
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
        final ruleAdded = Set<String>.from(state.ruleAddedApprovalIds);
        if (event.data.answer == 'allow_always') {
          ruleAdded.add(event.data.id);
        }
        final nextQueued = Set<String>.from(state.queuedApprovalIds)
          ..remove(event.data.id);
        state = state.copyWith(
          approvals: updated,
          ruleAddedApprovalIds: ruleAdded,
          queuedApprovalIds: nextQueued,
        );
      case QuestionAskedEvent():
        if (!_matchesEventScope(event)) {
          return;
        }
        final options = <HugoQuestionOption>[
          for (var i = 0; i < (event.data.choices?.length ?? 0); i++)
            HugoQuestionOption(
              id: 'choice_$i',
              label: event.data.choices![i],
            ),
        ];
        final isSecret = event.data.kind == 'request_secret';
        final item = ApprovalQuestionItem(
          id: event.data.id,
          question: event.data.prompt ??
              (isSecret ? 'Secret requested by bot' : 'Question from bot'),
          kind: event.data.kind,
          secretName: isSecret ? _deriveSecretName(event.data.prompt, event.data.id) : null,
          options: options,
        );
        state = state.copyWith(
          status: state.isOffline
              ? HugoScreenStatus.offline
              : HugoScreenStatus.ready,
          questions: <ApprovalQuestionItem>[
            item,
            ...state.questions.where((ApprovalQuestionItem q) => q.id != item.id),
          ],
        );
      case QuestionAnsweredEvent():
        if (!state.questions.any((ApprovalQuestionItem q) => q.id == event.data.id)) {
          return;
        }
        final answerText = event.data.selected ?? 'Answered';
        final updated = state.questions
            .map(
              (ApprovalQuestionItem q) => q.id == event.data.id
                  ? q.copyWith(
                      recordedAnswer: q.isSecret
                          ? 'Stored in vault (${q.secretName ?? q.id})'
                          : answerText,
                    )
                  : q,
            )
            .toList(growable: false);
        state = state.copyWith(questions: updated);
      case SigninRequestedEvent():
        if (!_matchesEventScope(event)) {
          return;
        }
        final item = MfaQuickEntryItem(
          requestId: event.data.requestId,
          site: event.data.site,
          computerId: event.data.computerId,
        );
        state = state.copyWith(
          status: state.isOffline
              ? HugoScreenStatus.offline
              : HugoScreenStatus.ready,
          mfaChallenges: <MfaQuickEntryItem>[
            item,
            ...state.mfaChallenges.where(
              (MfaQuickEntryItem m) => m.requestId != item.requestId,
            ),
          ],
        );
      case SigninFinishedEvent():
        if (!state.mfaChallenges
            .any((MfaQuickEntryItem m) => m.requestId == event.data.requestId)) {
          return;
        }
        final accepted = event.data.status == 'completed' ||
            event.data.status == 'finished';
        final updated = state.mfaChallenges
            .map(
              (MfaQuickEntryItem m) => m.requestId == event.data.requestId
                  ? m.copyWith(submitted: true, accepted: accepted)
                  : m,
            )
            .toList(growable: false);
        state = state.copyWith(mfaChallenges: updated);
      default:
        break;
    }
  }

  String _deriveSecretName(String? prompt, String fallbackId) {
    if (prompt != null) {
      final tokenMatch = RegExp(r'\b([A-Za-z][A-Za-z0-9_.-]{1,63})\b')
          .allMatches(prompt)
          .map((RegExpMatch m) => m.group(1)!)
          .where((String w) => w.contains('_') || w == w.toUpperCase())
          .toList();
      if (tokenMatch.isNotEmpty) return tokenMatch.first;
    }
    return 'secret_$fallbackId';
  }

  Future<({Approval approval, bool queued})> _submitApprovalAnswer(
    String approvalId,
    Map<String, Object?> requestBody,
  ) async {
    await _ensureQueuedStoreLoaded();
    final idemKey = _stableIdempotencyKey(approvalId);
    try {
      final response = await ref
          .read(hugoApiProvider)
          .getApprovalsApi()
          .answerApproval(
            approvalId: approvalId,
            requestBody: requestBody,
            idempotencyKey: idemKey,
          );
      final answered = response.data!;
      final queued = isApprovalQueuedResponse(
        response.statusCode,
        answered,
        commandCSeqHeader: response.headers.value('x-hugo-command-cseq'),
      );
      final wireAnswer =
          answered.answer ?? requestBody['answer']?.toString() ?? 'allow_once';
      if (queued) {
        _queuedStore[approvalId] = (
          answer: wireAnswer,
          idempotencyKey: idemKey,
        );
        await _persistQueuedStore();
      } else if (_queuedStore.remove(approvalId) != null) {
        await _persistQueuedStore();
      }
      try {
        await ref.read(hugoCacheDbProvider).upsertApproval(
              answered,
              accountId: ref.read(activeAccountIdProvider),
              cachedAt: DateTime.now().toUtc(),
            );
      } catch (_) {
        // Cache update is best-effort; never fail an already-recorded answer.
      }
      return (approval: answered, queued: queued);
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  /// Answers a pending approval card with an idempotency key and updates UI state.
  Future<void> answerApproval(
    String approvalId,
    HugoApprovalAnswer answer,
  ) async {
    if (state.submittingApprovalIds.contains(approvalId)) return;
    final wireAnswer = encodeApprovalAnswer(answer);
    final submitting = Set<String>.from(state.submittingApprovalIds)
      ..add(approvalId);
    state = state.copyWith(
      submittingApprovalIds: submitting,
      clearActionNotice: true,
    );

    try {
      final result = await _submitApprovalAnswer(
        approvalId,
        <String, Object?>{'answer': wireAnswer},
      );
      if (!ref.mounted) return;
      final answered = result.approval;
      final queued = result.queued;
      final updated = state.approvals
          .map((Approval a) => a.id == approvalId ? answered : a)
          .toList(growable: false);
      final nextSubmitting = Set<String>.from(state.submittingApprovalIds)
        ..remove(approvalId);
      final nextRuleAdded = Set<String>.from(state.ruleAddedApprovalIds);
      if (answer == HugoApprovalAnswer.allowAlways) {
        nextRuleAdded.add(approvalId);
      }
      final nextQueued = Set<String>.from(state.queuedApprovalIds);
      if (queued) {
        nextQueued.add(approvalId);
      } else {
        nextQueued.remove(approvalId);
      }
      state = state.copyWith(
        approvals: updated,
        submittingApprovalIds: nextSubmitting,
        ruleAddedApprovalIds: nextRuleAdded,
        queuedApprovalIds: nextQueued,
        actionNotice: answer == HugoApprovalAnswer.allowAlways
            ? 'Rule added for future matching actions.'
            : queued
                ? 'Answer queued — will apply when bot reconnects.'
                : 'Recorded: ${answer.displayLabel}',
      );
      _emitLog(
        level: 'info',
        msg: 'approval card answered',
        outcome: queued ? 'queued' : wireAnswer,
        runId: answered.runId ?? '',
      );
    } catch (error) {
      if (!ref.mounted) return;
      final nextSubmitting = Set<String>.from(state.submittingApprovalIds)
        ..remove(approvalId);
      final message = _describeError(error);
      state = state.copyWith(
        submittingApprovalIds: nextSubmitting,
        actionNotice: message,
      );
      _emitLog(
        level: 'warn',
        msg: 'approval card answer failed',
        outcome: _errorOutcome(error),
      );
      rethrow;
    }
  }

  /// Answers an approval-backed question whose selected value maps to a valid
  /// OpenAPI approval answer enum (`allow_once`, `allow_conversation`,
  /// `allow_always`, `deny`).
  ///
  /// Standalone `ask_user` and `request_secret` questions currently have no
  /// REST answer endpoint (`docs/spec/GAP-REPORT.md` G-048) and are rendered
  /// read-only so neither free-text nor plaintext secrets are ever placed on
  /// `answerApproval` or sent to unrelated routes.
  Future<void> answerQuestion(String questionId, String answer) async {
    final trimmed = answer.trim();
    if (trimmed.isEmpty) return;

    final matchesApproval = state.approvals.any((Approval a) => a.id == questionId);
    final parsed = parseApprovalAnswer(trimmed);
    if (!matchesApproval || parsed == null) {
      return;
    }

    final wireAnswer = encodeApprovalAnswer(parsed);
    final result = await _submitApprovalAnswer(
      questionId,
      <String, Object?>{'answer': wireAnswer},
    );
    if (!ref.mounted) return;
    final updatedApprovals = state.approvals
        .map((Approval a) => a.id == questionId ? result.approval : a)
        .toList(growable: false);
    final updatedQuestions = state.questions
        .map(
          (ApprovalQuestionItem q) =>
              q.id == questionId ? q.copyWith(recordedAnswer: wireAnswer) : q,
        )
        .toList(growable: false);
    final nextQueued = Set<String>.from(state.queuedApprovalIds);
    if (result.queued) {
      nextQueued.add(questionId);
    }
    state = state.copyWith(
      approvals: updatedApprovals,
      questions: updatedQuestions,
      queuedApprovalIds: nextQueued,
      actionNotice: result.queued
          ? 'Answer queued — will apply when bot reconnects.'
          : 'Recorded: ${parsed.displayLabel}',
    );
    _emitLog(
      level: 'info',
      msg: 'approval-backed question answered',
      outcome: result.queued ? 'queued' : wireAnswer,
    );
  }

  /// Submits a masked 6-digit MFA verification code to `submitSignInMFACode`
  /// without ever storing, echoing, or logging the submitted code (CR-009, F26).
  ///
  /// `challenge_id` and `domain` are intentionally omitted so the backend binds
  /// them authoritatively from `requestId` and the sign-in request's host.
  Future<void> submitMfaCode(String requestId, String code) async {
    final sanitized = code.trim();
    if (sanitized.isEmpty) return;

    final idx = state.mfaChallenges
        .indexWhere((MfaQuickEntryItem m) => m.requestId == requestId);
    if (idx < 0 || state.mfaChallenges[idx].submitting) return;

    final target = state.mfaChallenges[idx];
    _replaceMfa(
      requestId,
      target.copyWith(submitting: true, clearError: true),
    );

    try {
      final response = await ref
          .read(hugoApiProvider)
          .getSigninApi()
          .submitSignInMFACode(
            requestId: requestId,
            signInMFACodeInput: SignInMFACodeInput(
              code: sanitized,
            ),
            idempotencyKey: resolveIdempotencyKey(null),
          );
      if (!ref.mounted) return;
      final result = response.data;
      final accepted = result?.accepted ?? false;
      final remaining = result?.attemptsRemaining ?? 0;
      final escalated = !accepted && remaining == 0;
      _replaceMfa(
        requestId,
        target.copyWith(
          submitting: false,
          submitted: true,
          accepted: accepted,
          attemptsRemaining: remaining,
          escalatedToTakeover: escalated,
          clearError: true,
        ),
      );
      state = state.copyWith(
        actionNotice: accepted
            ? 'Verification code accepted for ${target.site}.'
            : escalated
                ? 'Verification attempts exhausted — switch to Live Browser Takeover.'
                : 'Code rejected ($remaining attempts remaining).',
      );
      _emitLog(
        level: 'info',
        msg: 'mfa quick entry submitted',
        outcome: accepted ? 'accepted' : 'rejected',
      );
    } catch (error) {
      if (!ref.mounted) return;
      final apiError = error is DioException
          ? HugoApiException.fromDio(error)
          : error;
      final escalated =
          apiError is HugoApiException && apiError.statusCode == 409;
      _replaceMfa(
        requestId,
        target.copyWith(
          submitting: false,
          attemptsRemaining: escalated ? 0 : target.attemptsRemaining,
          escalatedToTakeover: escalated,
          errorMessage: _describeError(apiError),
        ),
      );
      _emitLog(
        level: 'warn',
        msg: 'mfa quick entry failed',
        outcome: _errorOutcome(apiError),
      );
    }
  }

  /// Escalates an MFA quick-entry card to interactive browser takeover.
  Future<String?> takeOverMfaFallback(String requestId) async {
    final idx = state.mfaChallenges
        .indexWhere((MfaQuickEntryItem m) => m.requestId == requestId);
    if (idx < 0 || state.mfaChallenges[idx].submitting) return null;

    final target = state.mfaChallenges[idx];
    _replaceMfa(
      requestId,
      target.copyWith(submitting: true, clearError: true),
    );

    try {
      final response = await ref
          .read(hugoApiProvider)
          .getSigninApi()
          .takeOverSignIn(
            requestId: requestId,
            signInTakeOverInput: SignInTakeOverInput(),
            idempotencyKey: resolveIdempotencyKey(null),
          );
      if (!ref.mounted) return null;
      final computerId = response.data?.computerId ?? target.computerId;
      _replaceMfa(
        requestId,
        target.copyWith(
          submitting: false,
          escalatedToTakeover: true,
          clearError: true,
        ),
      );
      state = state.copyWith(
        actionNotice: 'Browser takeover started for ${target.site}.',
      );
      _emitLog(
        level: 'info',
        msg: 'mfa escalated to takeover',
        outcome: 'taken_over',
      );
      return computerId;
    } catch (error) {
      if (!ref.mounted) return null;
      final apiError = error is DioException
          ? HugoApiException.fromDio(error)
          : error;
      _replaceMfa(
        requestId,
        target.copyWith(
          submitting: false,
          errorMessage: _describeError(apiError),
        ),
      );
      _emitLog(
        level: 'warn',
        msg: 'mfa takeover failed',
        outcome: _errorOutcome(apiError),
      );
      return null;
    }
  }

  /// Answers every grouped unanswered approval inside a CR-009 Routine
  /// Approval Bundle, persisting each succeeded answer immediately so partial
  /// failures never replay already-answered IDs on retry.
  Future<void> approveRoutineBatch(String batchId) async {
    final idx = state.routineBatches
        .indexWhere((RoutineBatchItem b) => b.batchId == batchId);
    if (idx < 0) return;
    final batch = state.routineBatches[idx];
    if (batch.submitting || batch.approved) return;

    final pendingIds = batch.approvalIds.where((String id) {
      for (final a in state.approvals) {
        if (a.id == id) return isApprovalOpen(a);
      }
      return true;
    }).toList(growable: false);

    if (pendingIds.isEmpty) {
      _replaceBatch(
        batchId,
        batch.copyWith(submitting: false, approved: true, clearError: true),
      );
      return;
    }

    _replaceBatch(batchId, batch.copyWith(submitting: true, clearError: true));

    var succeededCount = 0;
    try {
      for (final approvalId in pendingIds) {
        try {
          final result = await _submitApprovalAnswer(
            approvalId,
            <String, Object?>{'answer': 'allow_once'},
          );
          if (!ref.mounted) return;
          succeededCount++;
          final nextApprovals = state.approvals
              .map((Approval a) => a.id == approvalId ? result.approval : a)
              .toList(growable: false);
          final nextQueued = Set<String>.from(state.queuedApprovalIds);
          if (result.queued) {
            nextQueued.add(approvalId);
          }
          state = state.copyWith(
            approvals: nextApprovals,
            queuedApprovalIds: nextQueued,
          );
        } on HugoApiException catch (apiError) {
          if (apiError.statusCode == 409) {
            final codeText =
                '${apiError.problem?.code ?? ''} ${apiError.problem?.detail ?? ''}'
                    .toLowerCase();
            final isAlreadyAnswered =
                codeText.contains('approval_already_answered') ||
                    codeText.contains('already answered');
            final terminalStatus = isAlreadyAnswered ? 'answered' : 'expired';
            final nextApprovals = state.approvals
                .map(
                  (Approval a) => a.id == approvalId
                      ? a.copyWith(status: terminalStatus)
                      : a,
                )
                .toList(growable: false);
            state = state.copyWith(approvals: nextApprovals);
            if (isAlreadyAnswered) {
              succeededCount++;
            }
            continue;
          }
          rethrow;
        }
      }
      if (!ref.mounted) return;
      _replaceBatch(
        batchId,
        batch.copyWith(submitting: false, approved: true, clearError: true),
      );
      state = state.copyWith(
        actionNotice:
            'Approved $succeededCount routine steps in ${batch.routineName}.',
      );
      _emitLog(
        level: 'info',
        msg: 'routine approval batch approved',
        outcome: 'approved',
      );
    } catch (error) {
      if (!ref.mounted) return;
      final apiError = error is DioException
          ? HugoApiException.fromDio(error)
          : error;
      final detail = _describeError(apiError);
      _replaceBatch(
        batchId,
        batch.copyWith(
          submitting: false,
          errorMessage: succeededCount > 0
              ? 'Approved $succeededCount of ${pendingIds.length} steps before error: $detail'
              : detail,
        ),
      );
      _emitLog(
        level: 'warn',
        msg: 'routine approval batch failed',
        outcome: _errorOutcome(apiError),
      );
    }
  }

  /// Submits a human consent decision on a CR-009 Discovered Digital MCP card.
  ///
  /// `POST /api/v1/integrations/discover/{id}:decide` atomically merges
  /// `denied_connectors` and upserts the `force_browser` domain routing policy
  /// on `deny_and_force_browser`, returning the updated `policy` directly.
  /// No separate `PUT /api/v1/integrations/domain-policies` call is made.
  Future<void> decideDiscovery(
    String integrationId,
    IntegrationDecisionRequestDecisionEnum decision,
  ) async {
    final idx = state.discoveryCards.indexWhere(
      (DiscoveryConsentItem c) => c.integrationId == integrationId,
    );
    if (idx < 0) return;
    final card = state.discoveryCards[idx];
    if (card.submitting || card.isDecided) return;

    _replaceDiscovery(
      integrationId,
      card.copyWith(submitting: true, clearError: true),
    );

    try {
      final mcpApi = ref.read(hugoApiProvider).getMcpApi();
      final targetBotId = card.botId ?? args.botId;
      final decideResponse = await mcpApi.decideDiscoveredIntegration(
        id: integrationId,
        integrationDecisionRequest: IntegrationDecisionRequest(
          decision: decision,
          botId: targetBotId,
          reason: 'user_consent_card',
        ),
        idempotencyKey: resolveIdempotencyKey(null),
      );

      final serverPolicy = decideResponse.data?.policy;
      PutIntegrationDomainPolicyRequestRoutingModeEnum? routingMode;
      if (serverPolicy != null) {
        routingMode = switch (serverPolicy.routingMode) {
          IntegrationDomainPolicyRoutingModeEnum.forceBrowser =>
            PutIntegrationDomainPolicyRequestRoutingModeEnum.forceBrowser,
          IntegrationDomainPolicyRoutingModeEnum.digitalPreferred =>
            PutIntegrationDomainPolicyRequestRoutingModeEnum.digitalPreferred,
          IntegrationDomainPolicyRoutingModeEnum.askOnDiscover =>
            PutIntegrationDomainPolicyRequestRoutingModeEnum.askOnDiscover,
          IntegrationDomainPolicyRoutingModeEnum.digitalOnly =>
            PutIntegrationDomainPolicyRequestRoutingModeEnum.digitalOnly,
        };
      } else if (decision ==
          IntegrationDecisionRequestDecisionEnum.denyAndForceBrowser) {
        routingMode =
            PutIntegrationDomainPolicyRequestRoutingModeEnum.forceBrowser;
      } else if (decision == IntegrationDecisionRequestDecisionEnum.approve) {
        routingMode =
            PutIntegrationDomainPolicyRequestRoutingModeEnum.digitalPreferred;
      }

      if (!ref.mounted) return;
      _replaceDiscovery(
        integrationId,
        card.copyWith(
          submitting: false,
          decision: decision,
          policyRoutingMode: routingMode,
          clearError: true,
        ),
      );
      final notice = switch (decision) {
        IntegrationDecisionRequestDecisionEnum.approve =>
          'Approved Digital MCP ${card.connectorName} for ${card.domain}.',
        IntegrationDecisionRequestDecisionEnum.denyAndForceBrowser =>
          'Saved force_browser policy for ${card.domain}.',
        IntegrationDecisionRequestDecisionEnum.deny =>
          'Using browser once for ${card.domain}.',
      };
      state = state.copyWith(actionNotice: notice);
      _emitLog(
        level: 'info',
        msg: 'discovery consent decided',
        outcome: decision.value,
      );
    } catch (error) {
      if (!ref.mounted) return;
      final apiError = error is DioException
          ? HugoApiException.fromDio(error)
          : error;
      _replaceDiscovery(
        integrationId,
        card.copyWith(
          submitting: false,
          errorMessage: _describeError(apiError),
        ),
      );
      _emitLog(
        level: 'warn',
        msg: 'discovery consent failed',
        outcome: _errorOutcome(apiError),
      );
    }
  }

  void _replaceMfa(String requestId, MfaQuickEntryItem replacement) {
    state = state.copyWith(
      mfaChallenges: state.mfaChallenges
          .map(
            (MfaQuickEntryItem m) =>
                m.requestId == requestId ? replacement : m,
          )
          .toList(growable: false),
    );
  }

  void _replaceBatch(String batchId, RoutineBatchItem replacement) {
    state = state.copyWith(
      routineBatches: state.routineBatches
          .map((RoutineBatchItem b) => b.batchId == batchId ? replacement : b)
          .toList(growable: false),
    );
  }

  void _replaceDiscovery(
    String integrationId,
    DiscoveryConsentItem replacement,
  ) {
    state = state.copyWith(
      discoveryCards: state.discoveryCards
          .map(
            (DiscoveryConsentItem c) =>
                c.integrationId == integrationId ? replacement : c,
          )
          .toList(growable: false),
    );
  }

  List<ApprovalQuestionItem> _mergeQuestions(
    List<ApprovalQuestionItem> incoming,
    List<ApprovalQuestionItem> existing,
  ) {
    final byId = <String, ApprovalQuestionItem>{
      for (final q in existing) q.id: q,
    };
    for (final q in incoming) {
      final prev = byId[q.id];
      byId[q.id] = prev != null && prev.recordedAnswer != null
          ? q.copyWith(recordedAnswer: prev.recordedAnswer)
          : q;
    }
    return byId.values.toList(growable: false);
  }

  List<MfaQuickEntryItem> _mergeMfa(
    List<MfaQuickEntryItem> incoming,
    List<MfaQuickEntryItem> existing,
  ) {
    final byId = <String, MfaQuickEntryItem>{
      for (final m in existing) m.requestId: m,
    };
    for (final m in incoming) {
      byId.putIfAbsent(m.requestId, () => m);
    }
    return byId.values.toList(growable: false);
  }

  List<RoutineBatchItem> _mergeBatches(
    List<RoutineBatchItem> incoming,
    List<RoutineBatchItem> existing,
  ) {
    final byId = <String, RoutineBatchItem>{
      for (final b in existing) b.batchId: b,
    };
    for (final b in incoming) {
      byId.putIfAbsent(b.batchId, () => b);
    }
    return byId.values.toList(growable: false);
  }

  List<DiscoveryConsentItem> _mergeDiscovery(
    List<DiscoveryConsentItem> incoming,
    List<DiscoveryConsentItem> existing,
  ) {
    final byId = <String, DiscoveryConsentItem>{
      for (final c in existing) c.integrationId: c,
    };
    for (final c in incoming) {
      byId.putIfAbsent(c.integrationId, () => c);
    }
    return byId.values.toList(growable: false);
  }

  String _describeError(Object error) {
    if (error is HugoApiException) {
      if (error.statusCode == 403) {
        return 'Permission denied (403): you are not authorized to perform this action.';
      }
      if (error.statusCode == 409) {
        return error.problem?.detail ??
            'Conflict (409): this card was already handled.';
      }
      if (error.statusCode == 503) {
        return 'Bot is offline (503). Retry when the device reconnects.';
      }
      return error.problem?.detail ??
          error.problem?.title ??
          error.message;
    }
    if (isNetworkOfflineError(error)) {
      return 'Offline — network unreachable. Retry when connected.';
    }
    return 'Unable to complete request. Please retry.';
  }

  String _errorOutcome(Object error) {
    if (error is HugoApiException) {
      if (error.statusCode == 403) return 'forbidden';
      if (error.statusCode == 409) return 'conflict';
      if (error.statusCode == 503) return 'bot_offline';
      return 'http_${error.statusCode}';
    }
    return isNetworkOfflineError(error) ? 'offline' : 'error';
  }

  void _emitLog({
    required String level,
    required String msg,
    required String outcome,
    String runId = '',
  }) {
    final buildInfo = ref.read(buildInfoProvider);
    final auth = ref.read(authStateProvider);
    ref.read(hugoShellLoggerProvider).emit(
          HugoShellLogRecord(
            ts: DateTime.now().toUtc(),
            level: level,
            msg: msg,
            event: 'fl.fl_approval_cards',
            service: HugoShellLogRecord.serviceName,
            version: buildInfo.version,
            commit: buildInfo.commit,
            traceId: _hexId(16),
            spanId: _hexId(8),
            accountId: auth.accountId,
            botId: args.botId,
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

final approvalCardsControllerProvider = NotifierProvider.family<
    ApprovalCardsController, ApprovalCardsState, ApprovalCardsArgs>(
  ApprovalCardsController.new,
);
