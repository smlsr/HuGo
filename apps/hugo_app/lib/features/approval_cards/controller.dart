import 'dart:async';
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

/// UI state for an inline bot question card (`ask_user` / `question.asked`).
@immutable
class ApprovalQuestionItem {
  const ApprovalQuestionItem({
    required this.id,
    required this.question,
    this.options = const <HugoQuestionOption>[],
    this.recordedAnswer,
    this.allowCustomAnswer = true,
  });

  final String id;
  final String question;
  final List<HugoQuestionOption> options;
  final String? recordedAnswer;
  final bool allowCustomAnswer;

  ApprovalQuestionItem copyWith({
    String? recordedAnswer,
  }) {
    return ApprovalQuestionItem(
      id: id,
      question: question,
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
      if (_isPending(item)) return item;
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

bool _isPending(Approval approval) {
  final status = approval.status?.toLowerCase() ?? 'pending';
  return status == 'pending' || status == 'open';
}

/// Controller for S04 Approval, Question, and CR-009 Interactive Cards.
class ApprovalCardsController extends Notifier<ApprovalCardsState> {
  ApprovalCardsController(this.args);

  final ApprovalCardsArgs args;
  StreamSubscription<CachedSnapshot<List<Approval>>>? _approvalsSub;
  final Random _random = Random.secure();

  @override
  ApprovalCardsState build() {
    ref.onDispose(() {
      unawaited(_approvalsSub?.cancel());
      _approvalsSub = null;
    });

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
      (CachedSnapshot<List<Approval>> snapshot) {
        if (!ref.mounted) return;
        final filtered = _filterForConversation(snapshot.data);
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
    try {
      final response = await ref
          .read(hugoApiProvider)
          .getSigninApi()
          .listSignInRequests(botId: args.botId, status: 'open');
      if (!ref.mounted) return;
      final items = response.data?.items ?? const <SignInRequest>[];
      final mfaFromSignIns = <MfaQuickEntryItem>[];
      for (final req in items) {
        final id = req.id;
        if (id == null || id.isEmpty) continue;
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
      if (cardKind == 'question') {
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
        questions.add(
          ApprovalQuestionItem(
            id: item.id ?? 'q_${questions.length}',
            question: detail['prompt']?.toString() ??
                item.summary ??
                'Please answer the bot question.',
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
      if (batchId != null && batchId.isNotEmpty && _isPending(item)) {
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
      if (_isPending(a)) return a.id;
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

  /// Applies live AsyncAPI events to keep cards synchronized across devices.
  void applyEvent(HugoEvent event) {
    if (!ref.mounted) return;
    switch (event) {
      case ApprovalRequestedEvent():
        final next = Approval(
          id: event.data.id,
          runId: event.runId,
          toolCallId: event.data.toolCallId,
          kind: event.data.kind,
          summary: event.data.summary,
          detail: event.data.detail,
          status: 'pending',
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
        state = state.copyWith(
          approvals: updated,
          ruleAddedApprovalIds: ruleAdded,
        );
      case QuestionAskedEvent():
        final options = <HugoQuestionOption>[
          for (var i = 0; i < (event.data.choices?.length ?? 0); i++)
            HugoQuestionOption(
              id: 'choice_$i',
              label: event.data.choices![i],
            ),
        ];
        final item = ApprovalQuestionItem(
          id: event.data.id,
          question: event.data.prompt ?? 'Question from bot',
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
        final answerText = event.data.selected ?? 'Answered';
        final updated = state.questions
            .map(
              (ApprovalQuestionItem q) => q.id == event.data.id
                  ? q.copyWith(recordedAnswer: answerText)
                  : q,
            )
            .toList(growable: false);
        state = state.copyWith(questions: updated);
      case SigninRequestedEvent():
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
        final updated = state.mfaChallenges
            .map(
              (MfaQuickEntryItem m) => m.requestId == event.data.requestId
                  ? m.copyWith(submitted: true, accepted: true)
                  : m,
            )
            .toList(growable: false);
        state = state.copyWith(mfaChallenges: updated);
      default:
        break;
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
      final answered = await ref.read(approvalRepositoryProvider).answerApproval(
            approvalId,
            <String, Object?>{'answer': wireAnswer},
            idempotencyKey: resolveIdempotencyKey(null),
          );
      if (!ref.mounted) return;
      final updated = state.approvals
          .map((Approval a) => a.id == approvalId ? answered : a)
          .toList(growable: false);
      final nextSubmitting = Set<String>.from(state.submittingApprovalIds)
        ..remove(approvalId);
      final nextRuleAdded = Set<String>.from(state.ruleAddedApprovalIds);
      if (answer == HugoApprovalAnswer.allowAlways) {
        nextRuleAdded.add(approvalId);
      }
      final queued = (answered.status ?? '').toLowerCase() == 'queued';
      final nextQueued = Set<String>.from(state.queuedApprovalIds);
      if (queued) {
        nextQueued.add(approvalId);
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

  /// Records a human answer for an inline bot question card.
  Future<void> answerQuestion(String questionId, String answer) async {
    final trimmed = answer.trim();
    if (trimmed.isEmpty) return;

    final matchesApproval = state.approvals.any((Approval a) => a.id == questionId);
    if (matchesApproval) {
      await ref.read(approvalRepositoryProvider).answerApproval(
            questionId,
            <String, Object?>{'answer': trimmed},
            idempotencyKey: resolveIdempotencyKey(null),
          );
    }

    if (!ref.mounted) return;
    final updated = state.questions
        .map(
          (ApprovalQuestionItem q) =>
              q.id == questionId ? q.copyWith(recordedAnswer: trimmed) : q,
        )
        .toList(growable: false);
    state = state.copyWith(
      questions: updated,
      actionNotice: 'Question answered.',
    );
    _emitLog(
      level: 'info',
      msg: 'question card answered',
      outcome: 'answered',
    );
  }

  /// Submits a masked 6-digit MFA verification code to `submitSignInMFACode`
  /// without ever storing, echoing, or logging the submitted code (CR-009, F26).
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
              challengeId: target.challengeId,
              domain: target.site,
            ),
            idempotencyKey: resolveIdempotencyKey(null),
          );
      if (!ref.mounted) return;
      final result = response.data;
      final accepted = result?.accepted ?? true;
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

  /// Answers every grouped approval inside a CR-009 Routine Approval Bundle.
  Future<void> approveRoutineBatch(String batchId) async {
    final idx = state.routineBatches
        .indexWhere((RoutineBatchItem b) => b.batchId == batchId);
    if (idx < 0) return;
    final batch = state.routineBatches[idx];
    if (batch.submitting || batch.approved) return;

    _replaceBatch(batchId, batch.copyWith(submitting: true, clearError: true));

    try {
      final repo = ref.read(approvalRepositoryProvider);
      final updatedById = <String, Approval>{};
      for (final approvalId in batch.approvalIds) {
        final answered = await repo.answerApproval(
          approvalId,
          <String, Object?>{'answer': 'allow_once'},
          idempotencyKey: resolveIdempotencyKey(null),
        );
        updatedById[approvalId] = answered;
      }
      if (!ref.mounted) return;
      final nextApprovals = state.approvals
          .map((Approval a) => updatedById[a.id] ?? a)
          .toList(growable: false);
      _replaceBatch(
        batchId,
        batch.copyWith(submitting: false, approved: true, clearError: true),
      );
      state = state.copyWith(
        approvals: nextApprovals,
        actionNotice:
            'Approved ${batch.approvalIds.length} routine steps in ${batch.routineName}.',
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
      _replaceBatch(
        batchId,
        batch.copyWith(
          submitting: false,
          errorMessage: _describeError(apiError),
        ),
      );
      _emitLog(
        level: 'warn',
        msg: 'routine approval batch failed',
        outcome: _errorOutcome(apiError),
      );
    }
  }

  /// Submits a human consent decision on a CR-009 Discovered Digital MCP card
  /// and writes `force_browser` domain routing policy when denying permanently.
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
      await mcpApi.decideDiscoveredIntegration(
        id: integrationId,
        integrationDecisionRequest: IntegrationDecisionRequest(
          decision: decision,
          botId: card.botId ?? args.botId,
          reason: 'user_consent_card',
        ),
        idempotencyKey: resolveIdempotencyKey(null),
      );

      PutIntegrationDomainPolicyRequestRoutingModeEnum? routingMode;
      if (decision ==
          IntegrationDecisionRequestDecisionEnum.denyAndForceBrowser) {
        routingMode =
            PutIntegrationDomainPolicyRequestRoutingModeEnum.forceBrowser;
        await mcpApi.putDomainRoutingPolicy(
          putIntegrationDomainPolicyRequest: PutIntegrationDomainPolicyRequest(
            domain: card.domain,
            botId: card.botId ?? args.botId,
            routingMode: routingMode,
            deniedConnectors: <String>[card.connectorName],
            reason: 'user_denied_discovery_force_browser',
          ),
          idempotencyKey: resolveIdempotencyKey(null),
        );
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
