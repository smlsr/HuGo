/// Priority-ordered attention states shared identically across Dart and
/// TypeScript (`CR-009`, `D-052`).
///
/// Priority order (highest to lowest):
/// `urgent` (1) > `attentionNeeded` (2) > `working` (3) > `idle` (4) > `offline` (5).
enum AttentionState {
  urgent(1, 'urgent', 'Urgent'),
  attentionNeeded(2, 'attention_needed', 'Needs input'),
  working(3, 'working', 'Working'),
  idle(4, 'idle', 'Ready'),
  offline(5, 'offline', 'Offline');

  const AttentionState(this.priority, this.wireName, this.shortLabel);

  /// 1 (highest) through 5 (lowest).
  final int priority;

  /// Canonical cross-platform string name matching TypeScript & docs.
  final String wireName;

  /// Concise visible text label paired with colour so status is never colour-alone.
  final String shortLabel;
}

/// Default badge cap before displaying `<cap>+` (e.g. `99+`).
const int defaultMaxBadgeCount = 99;

/// Actionable target categories for click-to-navigate indicators.
enum AttentionTargetKind {
  urgentAlert(1),
  failedRun(2),
  mfa(3),
  approval(4),
  signIn(5),
  discoveryConsent(6),
  question(7),
  run(8);

  const AttentionTargetKind(this.rank);

  final int rank;
}

/// Navigation target associated with a pending or urgent attention item.
final class AttentionTarget {
  const AttentionTarget({
    required this.kind,
    required this.id,
    required this.route,
    this.botId,
    this.conversationId,
    this.label,
  });

  final AttentionTargetKind kind;
  final String id;
  final String route;
  final String? botId;
  final String? conversationId;
  final String? label;

  @override
  bool operator ==(Object other) {
    return identical(this, other) ||
        (other is AttentionTarget &&
            other.kind == kind &&
            other.id == id &&
            other.route == route &&
            other.botId == botId &&
            other.conversationId == conversationId &&
            other.label == label);
  }

  @override
  int get hashCode =>
      Object.hash(kind, id, route, botId, conversationId, label);
}

/// Inputs fed into [computeAttentionState].
final class AttentionSignals {
  const AttentionSignals({
    this.failedRuns = 0,
    this.urgentAlerts = 0,
    this.pendingApprovals = 0,
    this.pendingMfaPrompts = 0,
    this.pendingSignInRequests = 0,
    this.pendingDiscoveryConsents = 0,
    this.pendingQuestions = 0,
    this.activeRuns = 0,
    this.online = true,
    this.targets = const <AttentionTarget>[],
    this.maxBadgeCount = defaultMaxBadgeCount,
  });

  final int failedRuns;
  final int urgentAlerts;
  final int pendingApprovals;
  final int pendingMfaPrompts;
  final int pendingSignInRequests;
  final int pendingDiscoveryConsents;
  final int pendingQuestions;
  final int activeRuns;
  final bool online;
  final List<AttentionTarget> targets;
  final int maxBadgeCount;
}

/// Aggregate raw counts by priority tier.
final class AttentionTotals {
  const AttentionTotals({
    required this.urgent,
    required this.attentionNeeded,
    required this.working,
  });

  final int urgent;
  final int attentionNeeded;
  final int working;

  @override
  bool operator ==(Object other) {
    return identical(this, other) ||
        (other is AttentionTotals &&
            other.urgent == urgent &&
            other.attentionNeeded == attentionNeeded &&
            other.working == working);
  }

  @override
  int get hashCode => Object.hash(urgent, attentionNeeded, working);
}

/// Immutable output produced by [computeAttentionState].
final class AttentionSnapshot {
  const AttentionSnapshot({
    required this.state,
    required this.priority,
    required this.badgeCount,
    required this.badgeText,
    required this.accessibleLabel,
    required this.shortLabel,
    required this.isOffline,
    required this.totals,
    this.primaryTarget,
  });

  final AttentionState state;
  final int priority;
  final int badgeCount;
  final String? badgeText;
  final String accessibleLabel;
  final String shortLabel;
  final bool isOffline;
  final AttentionTotals totals;
  final AttentionTarget? primaryTarget;

  @override
  bool operator ==(Object other) {
    return identical(this, other) ||
        (other is AttentionSnapshot &&
            other.state == state &&
            other.priority == priority &&
            other.badgeCount == badgeCount &&
            other.badgeText == badgeText &&
            other.accessibleLabel == accessibleLabel &&
            other.shortLabel == shortLabel &&
            other.isOffline == isOffline &&
            other.totals == totals &&
            other.primaryTarget == primaryTarget);
  }

  @override
  int get hashCode => Object.hash(
        state,
        priority,
        badgeCount,
        badgeText,
        accessibleLabel,
        shortLabel,
        isOffline,
        totals,
        primaryTarget,
      );
}

int _sanitizeCount(int value) => value <= 0 ? 0 : value;

int _sanitizeMaxBadge(int maxBadgeCount) =>
    maxBadgeCount < 1 ? defaultMaxBadgeCount : maxBadgeCount;

/// Formats a numeric badge count with a configurable cap (default `99` -> `'99+'`).
/// Returns `null` when [count] <= 0.
String? formatAttentionBadge(
  int count, {
  int maxBadgeCount = defaultMaxBadgeCount,
}) {
  final safeCount = _sanitizeCount(count);
  if (safeCount == 0) {
    return null;
  }
  final cap = _sanitizeMaxBadge(maxBadgeCount);
  if (safeCount > cap) {
    return '$cap+';
  }
  return '$safeCount';
}

/// Returns the canonical accessible text label for an attention state and count
/// (docs/spec/FRONTEND.md §Attention-State Dynamic Icon & Glowing Rim, D-052).
String formatAttentionAccessibleLabel(
  AttentionState state, {
  int badgeCount = 0,
  int maxBadgeCount = defaultMaxBadgeCount,
}) {
  final badge = formatAttentionBadge(badgeCount, maxBadgeCount: maxBadgeCount);
  switch (state) {
    case AttentionState.urgent:
      return badge != null
          ? 'Urgent attention required ($badge)'
          : 'Urgent attention required';
    case AttentionState.attentionNeeded:
      return badge != null ? 'Needs your input ($badge)' : 'Needs your input';
    case AttentionState.working:
      return badge != null ? 'Working ($badge active)' : 'Working';
    case AttentionState.idle:
      return 'Ready';
    case AttentionState.offline:
      return 'Offline — reconnecting';
  }
}

/// Compares two [AttentionState] values by priority (negative means [a] wins).
int compareAttentionPriority(AttentionState a, AttentionState b) =>
    a.priority.compareTo(b.priority);

/// Picks the highest-priority state from [states] (defaults to [AttentionState.idle]).
AttentionState pickHighestPriorityState(Iterable<AttentionState> states) {
  AttentionState? winner;
  for (final state in states) {
    if (winner == null || state.priority < winner.priority) {
      winner = state;
      if (winner == AttentionState.urgent) {
        return winner;
      }
    }
  }
  return winner ?? AttentionState.idle;
}

AttentionTarget? _selectPrimaryTarget(
  AttentionState state,
  List<AttentionTarget> targets,
) {
  if (targets.isEmpty ||
      state == AttentionState.idle ||
      state == AttentionState.offline) {
    return null;
  }
  AttentionTarget? best;
  for (final target in targets) {
    if (best == null || target.kind.rank < best.kind.rank) {
      best = target;
    }
  }
  return best;
}

/// Pure priority-ordered AttentionState reducer (`D-052`).
/// Priority order: `urgent` > `attentionNeeded` > `working` > `idle` > `offline`.
AttentionSnapshot computeAttentionState([
  AttentionSignals signals = const AttentionSignals(),
]) {
  final urgentTotal =
      _sanitizeCount(signals.failedRuns) + _sanitizeCount(signals.urgentAlerts);
  final attentionTotal = _sanitizeCount(signals.pendingApprovals) +
      _sanitizeCount(signals.pendingMfaPrompts) +
      _sanitizeCount(signals.pendingSignInRequests) +
      _sanitizeCount(signals.pendingDiscoveryConsents) +
      _sanitizeCount(signals.pendingQuestions);
  final workingTotal = _sanitizeCount(signals.activeRuns);
  final cap = _sanitizeMaxBadge(signals.maxBadgeCount);

  final AttentionState state;
  final int badgeCount;

  if (urgentTotal > 0) {
    state = AttentionState.urgent;
    badgeCount = urgentTotal;
  } else if (attentionTotal > 0) {
    state = AttentionState.attentionNeeded;
    badgeCount = attentionTotal;
  } else if (workingTotal > 0) {
    state = AttentionState.working;
    badgeCount = workingTotal;
  } else if (signals.online) {
    state = AttentionState.idle;
    badgeCount = 0;
  } else {
    state = AttentionState.offline;
    badgeCount = 0;
  }

  return AttentionSnapshot(
    state: state,
    priority: state.priority,
    badgeCount: badgeCount,
    badgeText: formatAttentionBadge(badgeCount, maxBadgeCount: cap),
    accessibleLabel: formatAttentionAccessibleLabel(
      state,
      badgeCount: badgeCount,
      maxBadgeCount: cap,
    ),
    shortLabel: state.shortLabel,
    isOffline: !signals.online,
    primaryTarget: _selectPrimaryTarget(state, signals.targets),
    totals: AttentionTotals(
      urgent: urgentTotal,
      attentionNeeded: attentionTotal,
      working: workingTotal,
    ),
  );
}

/// Merges multiple per-bot or per-surface attention snapshots into one aggregate
/// indicator using identical priority ordering.
AttentionSnapshot mergeAttentionSnapshots(
  Iterable<AttentionSnapshot> snapshots, {
  int maxBadgeCount = defaultMaxBadgeCount,
}) {
  var urgentTotal = 0;
  var attentionTotal = 0;
  var workingTotal = 0;
  var anyOnline = false;
  var count = 0;
  final targets = <AttentionTarget>[];

  for (final snap in snapshots) {
    count += 1;
    urgentTotal += _sanitizeCount(snap.totals.urgent);
    attentionTotal += _sanitizeCount(snap.totals.attentionNeeded);
    workingTotal += _sanitizeCount(snap.totals.working);
    if (!snap.isOffline && snap.state != AttentionState.offline) {
      anyOnline = true;
    }
    final target = snap.primaryTarget;
    if (target != null) {
      targets.add(target);
    }
  }

  return computeAttentionState(
    AttentionSignals(
      urgentAlerts: urgentTotal,
      pendingApprovals: attentionTotal,
      activeRuns: workingTotal,
      online: count == 0 ? true : anyOnline,
      targets: targets,
      maxBadgeCount: maxBadgeCount,
    ),
  );
}

/// Lightweight envelope for folding AsyncAPI `HugoEvent` messages into
/// deterministic [AttentionSnapshot] state without hard-coupling packages.
final class AttentionStreamEvent {
  const AttentionStreamEvent({
    required this.type,
    this.runId,
    this.botId,
    this.conversationId,
    this.data = const <String, Object?>{},
  });

  final String type;
  final String? runId;
  final String? botId;
  final String? conversationId;
  final Map<String, Object?> data;
}

/// Immutable event-stream tracker mirroring the TypeScript `AttentionEventTracker`.
final class AttentionEventTracker {
  AttentionEventTracker({
    Set<String>? activeRunIds,
    Set<String>? failedRunIds,
    Set<String>? approvalIds,
    Set<String>? mfaIds,
    Set<String>? signInIds,
    Set<String>? questionIds,
    Set<String>? discoveryIds,
    Map<String, AttentionTarget>? targetsByKey,
    this.online = true,
  })  : _activeRunIds = Set<String>.unmodifiable(activeRunIds ?? const <String>{}),
        _failedRunIds = Set<String>.unmodifiable(failedRunIds ?? const <String>{}),
        _approvalIds = Set<String>.unmodifiable(approvalIds ?? const <String>{}),
        _mfaIds = Set<String>.unmodifiable(mfaIds ?? const <String>{}),
        _signInIds = Set<String>.unmodifiable(signInIds ?? const <String>{}),
        _questionIds = Set<String>.unmodifiable(questionIds ?? const <String>{}),
        _discoveryIds = Set<String>.unmodifiable(discoveryIds ?? const <String>{}),
        _targetsByKey = Map<String, AttentionTarget>.unmodifiable(
          targetsByKey ?? const <String, AttentionTarget>{},
        );

  final Set<String> _activeRunIds;
  final Set<String> _failedRunIds;
  final Set<String> _approvalIds;
  final Set<String> _mfaIds;
  final Set<String> _signInIds;
  final Set<String> _questionIds;
  final Set<String> _discoveryIds;
  final Map<String, AttentionTarget> _targetsByKey;
  final bool online;

  AttentionEventTracker _copyWith({
    Set<String>? activeRunIds,
    Set<String>? failedRunIds,
    Set<String>? approvalIds,
    Set<String>? mfaIds,
    Set<String>? signInIds,
    Set<String>? questionIds,
    Set<String>? discoveryIds,
    Map<String, AttentionTarget>? targetsByKey,
    bool? online,
  }) {
    return AttentionEventTracker(
      activeRunIds: activeRunIds ?? _activeRunIds,
      failedRunIds: failedRunIds ?? _failedRunIds,
      approvalIds: approvalIds ?? _approvalIds,
      mfaIds: mfaIds ?? _mfaIds,
      signInIds: signInIds ?? _signInIds,
      questionIds: questionIds ?? _questionIds,
      discoveryIds: discoveryIds ?? _discoveryIds,
      targetsByKey: targetsByKey ?? _targetsByKey,
      online: online ?? this.online,
    );
  }

  AttentionEventTracker setOnline(bool value) {
    if (online == value) {
      return this;
    }
    return _copyWith(online: value);
  }

  AttentionEventTracker acknowledgeFailedRun(String runId) {
    if (!_failedRunIds.contains(runId)) {
      return this;
    }
    final nextFailed = Set<String>.of(_failedRunIds)..remove(runId);
    final nextTargets = Map<String, AttentionTarget>.of(_targetsByKey)
      ..remove('failed_run:$runId');
    return _copyWith(failedRunIds: nextFailed, targetsByKey: nextTargets);
  }

  String? _readString(Map<String, Object?> data, String key) {
    final val = data[key];
    if (val is String && val.trim().isNotEmpty) {
      return val.trim();
    }
    return null;
  }

  AttentionEventTracker applyEvent(AttentionStreamEvent event) {
    switch (event.type) {
      case 'run.started':
        final id = _readString(event.data, 'run_id') ?? event.runId ?? 'run';
        final nextFailed = Set<String>.of(_failedRunIds)..remove(id);
        final nextTargets = Map<String, AttentionTarget>.of(_targetsByKey)
          ..remove('failed_run:$id');
        return _copyWith(
          activeRunIds: Set<String>.of(_activeRunIds)..add(id),
          failedRunIds: nextFailed,
          targetsByKey: nextTargets,
        );
      case 'run.finished':
      case 'run.cancelled':
      case 'run.interrupted':
        final id = _readString(event.data, 'run_id') ?? event.runId ?? 'run';
        return _copyWith(
          activeRunIds: Set<String>.of(_activeRunIds)..remove(id),
        );
      case 'run.failed':
        final id = _readString(event.data, 'run_id') ?? event.runId ?? 'run';
        final nextActive = Set<String>.of(_activeRunIds)..remove(id);
        final nextFailed = Set<String>.of(_failedRunIds)..add(id);
        final route = (event.botId != null && event.conversationId != null)
            ? '/bots/${event.botId}/c/${event.conversationId}'
            : '/audit';
        final nextTargets = Map<String, AttentionTarget>.of(_targetsByKey)
          ..['failed_run:$id'] = AttentionTarget(
            kind: AttentionTargetKind.failedRun,
            id: id,
            route: route,
            botId: event.botId,
            conversationId: event.conversationId,
          );
        return _copyWith(
          activeRunIds: nextActive,
          failedRunIds: nextFailed,
          targetsByKey: nextTargets,
        );
      case 'approval.requested':
        final id = _readString(event.data, 'approval_id') ??
            _readString(event.data, 'id') ??
            'approval';
        final nextApprovals = Set<String>.of(_approvalIds)..add(id);
        final nextTargets = Map<String, AttentionTarget>.of(_targetsByKey)
          ..['approval:$id'] = AttentionTarget(
            kind: AttentionTargetKind.approval,
            id: id,
            route: '/approvals',
            botId: event.botId,
            conversationId: event.conversationId,
          );
        return _copyWith(approvalIds: nextApprovals, targetsByKey: nextTargets);
      case 'approval.answered':
        final id = _readString(event.data, 'approval_id') ??
            _readString(event.data, 'id') ??
            'approval';
        final nextApprovals = Set<String>.of(_approvalIds)..remove(id);
        final nextTargets = Map<String, AttentionTarget>.of(_targetsByKey)
          ..remove('approval:$id');
        return _copyWith(approvalIds: nextApprovals, targetsByKey: nextTargets);
      case 'signin.requested':
        final id = _readString(event.data, 'request_id') ??
            _readString(event.data, 'id') ??
            'signin';
        final isMfa = _readString(event.data, 'kind') == 'mfa';
        final kind =
            isMfa ? AttentionTargetKind.mfa : AttentionTargetKind.signIn;
        final route = (event.botId != null && event.conversationId != null)
            ? '/bots/${event.botId}/c/${event.conversationId}#card'
            : '/approvals';
        final nextTargets = Map<String, AttentionTarget>.of(_targetsByKey)
          ..['${isMfa ? 'mfa' : 'sign_in'}:$id'] = AttentionTarget(
            kind: kind,
            id: id,
            route: route,
            botId: event.botId,
            conversationId: event.conversationId,
          );
        if (isMfa) {
          return _copyWith(
            mfaIds: Set<String>.of(_mfaIds)..add(id),
            targetsByKey: nextTargets,
          );
        }
        return _copyWith(
          signInIds: Set<String>.of(_signInIds)..add(id),
          targetsByKey: nextTargets,
        );
      case 'signin.finished':
        final id = _readString(event.data, 'request_id') ??
            _readString(event.data, 'id') ??
            'signin';
        final nextMfa = Set<String>.of(_mfaIds)..remove(id);
        final nextSignIn = Set<String>.of(_signInIds)..remove(id);
        final nextTargets = Map<String, AttentionTarget>.of(_targetsByKey)
          ..remove('mfa:$id')
          ..remove('sign_in:$id');
        return _copyWith(
          mfaIds: nextMfa,
          signInIds: nextSignIn,
          targetsByKey: nextTargets,
        );
      case 'question.asked':
        final id = _readString(event.data, 'question_id') ??
            _readString(event.data, 'id') ??
            'question';
        final route = (event.botId != null && event.conversationId != null)
            ? '/bots/${event.botId}/c/${event.conversationId}#card'
            : '/approvals';
        final nextTargets = Map<String, AttentionTarget>.of(_targetsByKey)
          ..['question:$id'] = AttentionTarget(
            kind: AttentionTargetKind.question,
            id: id,
            route: route,
            botId: event.botId,
            conversationId: event.conversationId,
          );
        return _copyWith(
          questionIds: Set<String>.of(_questionIds)..add(id),
          targetsByKey: nextTargets,
        );
      case 'question.answered':
        final id = _readString(event.data, 'question_id') ??
            _readString(event.data, 'id') ??
            'question';
        final nextTargets = Map<String, AttentionTarget>.of(_targetsByKey)
          ..remove('question:$id');
        return _copyWith(
          questionIds: Set<String>.of(_questionIds)..remove(id),
          targetsByKey: nextTargets,
        );
      case 'mcp.reconnect.needed':
        final id = _readString(event.data, 'server_id') ??
            _readString(event.data, 'id') ??
            'mcp';
        final nextTargets = Map<String, AttentionTarget>.of(_targetsByKey)
          ..['discovery:$id'] = AttentionTarget(
            kind: AttentionTargetKind.discoveryConsent,
            id: id,
            route: '/mcp',
          );
        return _copyWith(
          discoveryIds: Set<String>.of(_discoveryIds)..add(id),
          targetsByKey: nextTargets,
        );
      default:
        return this;
    }
  }

  AttentionSnapshot toSnapshot({int maxBadgeCount = defaultMaxBadgeCount}) {
    return computeAttentionState(
      AttentionSignals(
        failedRuns: _failedRunIds.length,
        pendingApprovals: _approvalIds.length,
        pendingMfaPrompts: _mfaIds.length,
        pendingSignInRequests: _signInIds.length,
        pendingQuestions: _questionIds.length,
        pendingDiscoveryConsents: _discoveryIds.length,
        activeRuns: _activeRunIds.length,
        online: online,
        targets: _targetsByKey.values.toList(growable: false),
        maxBadgeCount: maxBadgeCount,
      ),
    );
  }
}
