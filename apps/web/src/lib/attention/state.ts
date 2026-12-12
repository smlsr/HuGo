export const ATTENTION_STATES = [
  'urgent',
  'attention_needed',
  'working',
  'idle',
  'offline',
] as const;

export type AttentionState = (typeof ATTENTION_STATES)[number];

export type AttentionPriority = 1 | 2 | 3 | 4 | 5;

export const ATTENTION_PRIORITY: Readonly<Record<AttentionState, AttentionPriority>> = {
  urgent: 1,
  attention_needed: 2,
  working: 3,
  idle: 4,
  offline: 5,
};

export const DEFAULT_MAX_BADGE_COUNT = 99;

export type AttentionTargetKind =
  | 'failed_run'
  | 'urgent_alert'
  | 'approval'
  | 'mfa'
  | 'sign_in'
  | 'discovery_consent'
  | 'question'
  | 'run';

export interface AttentionTarget {
  readonly kind: AttentionTargetKind;
  readonly id: string;
  readonly route: string;
  readonly botId?: string;
  readonly conversationId?: string;
  readonly label?: string;
}

export interface AttentionSignals {
  /** Failed runs requiring immediate operator/user intervention (urgent). */
  readonly failedRuns?: number;
  /** Critical alerts such as lockouts or security escalations (urgent). */
  readonly urgentAlerts?: number;
  /** Open approval cards awaiting a decision (attention_needed). */
  readonly pendingApprovals?: number;
  /** Open MFA quick-entry prompts (attention_needed). */
  readonly pendingMfaPrompts?: number;
  /** Open interactive sign-in handoff requests (attention_needed). */
  readonly pendingSignInRequests?: number;
  /** Open integration/MCP discovery consent prompts (attention_needed). */
  readonly pendingDiscoveryConsents?: number;
  /** Open bot question cards awaiting an answer (attention_needed). */
  readonly pendingQuestions?: number;
  /** Currently executing bot runs or tool calls (working). */
  readonly activeRuns?: number;
  /** Connectivity flag; defaults to true. */
  readonly online?: boolean;
  /** Optional ordered actionable targets for click-to-navigate indicators. */
  readonly targets?: readonly AttentionTarget[];
  /** Upper bound before badge displays `<cap>+`; defaults to 99. */
  readonly maxBadgeCount?: number;
}

export interface AttentionTotals {
  readonly urgent: number;
  readonly attentionNeeded: number;
  readonly working: number;
}

export interface AttentionSnapshot {
  readonly state: AttentionState;
  readonly priority: AttentionPriority;
  readonly badgeCount: number;
  readonly badgeText: string | null;
  readonly accessibleLabel: string;
  readonly shortLabel: string;
  readonly isOffline: boolean;
  readonly primaryTarget?: AttentionTarget;
  readonly totals: AttentionTotals;
}

const TARGET_PRIORITY: Readonly<Record<AttentionTargetKind, number>> = {
  urgent_alert: 1,
  failed_run: 2,
  mfa: 3,
  approval: 4,
  sign_in: 5,
  discovery_consent: 6,
  question: 7,
  run: 8,
};

function sanitizeCount(value: number | undefined): number {
  if (typeof value !== 'number' || !Number.isFinite(value) || value <= 0) {
    return 0;
  }
  return Math.floor(value);
}

function sanitizeMaxBadge(maxBadgeCount: number | undefined): number {
  if (
    typeof maxBadgeCount !== 'number' ||
    !Number.isFinite(maxBadgeCount) ||
    maxBadgeCount < 1
  ) {
    return DEFAULT_MAX_BADGE_COUNT;
  }
  return Math.floor(maxBadgeCount);
}

/**
 * Formats a numeric badge count with a configurable cap (default `99` -> `"99+"`).
 * Returns `null` when count <= 0.
 */
export function formatAttentionBadge(
  count: number,
  maxBadgeCount = DEFAULT_MAX_BADGE_COUNT,
): string | null {
  const safeCount = sanitizeCount(count);
  if (safeCount === 0) {
    return null;
  }
  const cap = sanitizeMaxBadge(maxBadgeCount);
  if (safeCount > cap) {
    return `${cap}+`;
  }
  return String(safeCount);
}

/**
 * Returns the canonical accessible text label for an attention state and count
 * (docs/spec/FRONTEND.md §Attention-State Dynamic Icon & Glowing Rim, D-052).
 */
export function formatAttentionAccessibleLabel(
  state: AttentionState,
  badgeCount = 0,
  maxBadgeCount = DEFAULT_MAX_BADGE_COUNT,
): string {
  const badgeText = formatAttentionBadge(badgeCount, maxBadgeCount);
  switch (state) {
    case 'urgent':
      return badgeText
        ? `Urgent attention required (${badgeText})`
        : 'Urgent attention required';
    case 'attention_needed':
      return badgeText ? `Needs your input (${badgeText})` : 'Needs your input';
    case 'working':
      return badgeText ? `Working (${badgeText} active)` : 'Working';
    case 'idle':
      return 'Ready';
    case 'offline':
      return 'Offline — reconnecting';
    default: {
      const _exhaustive: never = state;
      return _exhaustive;
    }
  }
}

export function formatAttentionShortLabel(state: AttentionState): string {
  switch (state) {
    case 'urgent':
      return 'Urgent';
    case 'attention_needed':
      return 'Needs input';
    case 'working':
      return 'Working';
    case 'idle':
      return 'Ready';
    case 'offline':
      return 'Offline';
    default: {
      const _exhaustive: never = state;
      return _exhaustive;
    }
  }
}

/**
 * Compares two attention states by priority (negative means `a` has higher priority).
 */
export function compareAttentionPriority(a: AttentionState, b: AttentionState): number {
  return ATTENTION_PRIORITY[a] - ATTENTION_PRIORITY[b];
}

/**
 * Picks the highest-priority state from a collection (defaults to `idle` when empty).
 */
export function pickHighestPriorityState(states: Iterable<AttentionState>): AttentionState {
  let winner: AttentionState | null = null;
  for (const state of states) {
    if (winner === null || ATTENTION_PRIORITY[state] < ATTENTION_PRIORITY[winner]) {
      winner = state;
      if (winner === 'urgent') {
        return winner;
      }
    }
  }
  return winner ?? 'idle';
}

function selectPrimaryTarget(
  state: AttentionState,
  targets: readonly AttentionTarget[] | undefined,
): AttentionTarget | undefined {
  if (!targets || targets.length === 0) {
    return undefined;
  }
  let best: AttentionTarget | undefined;
  let bestRank = Number.POSITIVE_INFINITY;
  for (const target of targets) {
    if (state === 'idle' || state === 'offline') {
      continue;
    }
    const rank = TARGET_PRIORITY[target.kind];
    if (rank < bestRank) {
      bestRank = rank;
      best = target;
    }
  }
  return best;
}

/**
 * Pure priority-ordered AttentionState reducer (`D-052`).
 * Priority order: `urgent` > `attention_needed` > `working` > `idle` > `offline`.
 */
export function computeAttentionState(signals: AttentionSignals = {}): AttentionSnapshot {
  const urgentTotal =
    sanitizeCount(signals.failedRuns) + sanitizeCount(signals.urgentAlerts);
  const attentionTotal =
    sanitizeCount(signals.pendingApprovals) +
    sanitizeCount(signals.pendingMfaPrompts) +
    sanitizeCount(signals.pendingSignInRequests) +
    sanitizeCount(signals.pendingDiscoveryConsents) +
    sanitizeCount(signals.pendingQuestions);
  const workingTotal = sanitizeCount(signals.activeRuns);
  const online = signals.online ?? true;
  const maxBadgeCount = sanitizeMaxBadge(signals.maxBadgeCount);

  let state: AttentionState;
  let badgeCount: number;

  if (urgentTotal > 0) {
    state = 'urgent';
    badgeCount = urgentTotal;
  } else if (attentionTotal > 0) {
    state = 'attention_needed';
    badgeCount = attentionTotal;
  } else if (workingTotal > 0) {
    state = 'working';
    badgeCount = workingTotal;
  } else if (online) {
    state = 'idle';
    badgeCount = 0;
  } else {
    state = 'offline';
    badgeCount = 0;
  }

  return {
    state,
    priority: ATTENTION_PRIORITY[state],
    badgeCount,
    badgeText: formatAttentionBadge(badgeCount, maxBadgeCount),
    accessibleLabel: formatAttentionAccessibleLabel(state, badgeCount, maxBadgeCount),
    shortLabel: formatAttentionShortLabel(state),
    isOffline: !online,
    primaryTarget: selectPrimaryTarget(state, signals.targets),
    totals: {
      urgent: urgentTotal,
      attentionNeeded: attentionTotal,
      working: workingTotal,
    },
  };
}

/**
 * Merges multiple per-bot or per-surface attention snapshots into one aggregate
 * indicator using identical priority ordering (`urgent > attention_needed > working > idle > offline`).
 */
export function mergeAttentionSnapshots(
  snapshots: Iterable<AttentionSnapshot>,
  maxBadgeCount = DEFAULT_MAX_BADGE_COUNT,
): AttentionSnapshot {
  let urgentTotal = 0;
  let attentionTotal = 0;
  let workingTotal = 0;
  let anyOnline = false;
  let count = 0;
  const targets: AttentionTarget[] = [];

  for (const snap of snapshots) {
    count += 1;
    urgentTotal += sanitizeCount(snap.totals.urgent);
    attentionTotal += sanitizeCount(snap.totals.attentionNeeded);
    workingTotal += sanitizeCount(snap.totals.working);
    if (!snap.isOffline && snap.state !== 'offline') {
      anyOnline = true;
    }
    if (snap.primaryTarget) {
      targets.push(snap.primaryTarget);
    }
  }

  return computeAttentionState({
    urgentAlerts: urgentTotal,
    pendingApprovals: attentionTotal,
    activeRuns: workingTotal,
    online: count === 0 ? true : anyOnline,
    targets,
    maxBadgeCount,
  });
}

/**
 * Formats the browser tab title with the attention badge prefix (`(<n>) HuGo`)
 * when urgent or awaiting input (docs/spec/FRONTEND.md §Attention-State Dynamic Icon & Glowing Rim).
 */
export function formatAttentionTabTitle(
  snapshot: Pick<AttentionSnapshot, 'state' | 'badgeCount' | 'badgeText'>,
  baseTitle = 'HuGo',
  maxBadgeCount = DEFAULT_MAX_BADGE_COUNT,
): string {
  const cleanBase = baseTitle.trim() || 'HuGo';
  const badge =
    snapshot.badgeText ?? formatAttentionBadge(snapshot.badgeCount, maxBadgeCount);

  switch (snapshot.state) {
    case 'urgent':
      return badge ? `(${badge}) ${cleanBase}` : `(!) ${cleanBase}`;
    case 'attention_needed':
      return badge ? `(${badge}) ${cleanBase}` : cleanBase;
    case 'working':
    case 'idle':
    case 'offline':
      return cleanBase;
    default: {
      const _exhaustive: never = snapshot.state;
      return _exhaustive;
    }
  }
}

export interface AttentionStreamEvent {
  readonly type: string;
  readonly run_id?: string;
  readonly bot_id?: string;
  readonly conversation_id?: string;
  readonly data?: Record<string, unknown>;
}

/**
 * Immutable event-stream tracker folding live AsyncAPI `HugoEvent` messages into
 * deterministic `AttentionSnapshot` state.
 */
export class AttentionEventTracker {
  private readonly activeRunIds: ReadonlySet<string>;
  private readonly failedRunIds: ReadonlySet<string>;
  private readonly approvalIds: ReadonlySet<string>;
  private readonly mfaIds: ReadonlySet<string>;
  private readonly signInIds: ReadonlySet<string>;
  private readonly questionIds: ReadonlySet<string>;
  private readonly discoveryIds: ReadonlySet<string>;
  private readonly targetsByKey: ReadonlyMap<string, AttentionTarget>;
  private readonly online: boolean;

  constructor(init?: {
    activeRunIds?: Iterable<string>;
    failedRunIds?: Iterable<string>;
    approvalIds?: Iterable<string>;
    mfaIds?: Iterable<string>;
    signInIds?: Iterable<string>;
    questionIds?: Iterable<string>;
    discoveryIds?: Iterable<string>;
    targetsByKey?: ReadonlyMap<string, AttentionTarget>;
    online?: boolean;
  }) {
    this.activeRunIds = new Set(init?.activeRunIds ?? []);
    this.failedRunIds = new Set(init?.failedRunIds ?? []);
    this.approvalIds = new Set(init?.approvalIds ?? []);
    this.mfaIds = new Set(init?.mfaIds ?? []);
    this.signInIds = new Set(init?.signInIds ?? []);
    this.questionIds = new Set(init?.questionIds ?? []);
    this.discoveryIds = new Set(init?.discoveryIds ?? []);
    this.targetsByKey = new Map(init?.targetsByKey ?? []);
    this.online = init?.online ?? true;
  }

  private clone(overrides: {
    activeRunIds?: Set<string>;
    failedRunIds?: Set<string>;
    approvalIds?: Set<string>;
    mfaIds?: Set<string>;
    signInIds?: Set<string>;
    questionIds?: Set<string>;
    discoveryIds?: Set<string>;
    targetsByKey?: Map<string, AttentionTarget>;
    online?: boolean;
  }): AttentionEventTracker {
    return new AttentionEventTracker({
      activeRunIds: overrides.activeRunIds ?? this.activeRunIds,
      failedRunIds: overrides.failedRunIds ?? this.failedRunIds,
      approvalIds: overrides.approvalIds ?? this.approvalIds,
      mfaIds: overrides.mfaIds ?? this.mfaIds,
      signInIds: overrides.signInIds ?? this.signInIds,
      questionIds: overrides.questionIds ?? this.questionIds,
      discoveryIds: overrides.discoveryIds ?? this.discoveryIds,
      targetsByKey: overrides.targetsByKey ?? this.targetsByKey,
      online: overrides.online ?? this.online,
    });
  }

  setOnline(online: boolean): AttentionEventTracker {
    if (this.online === online) {
      return this;
    }
    return this.clone({ online });
  }

  acknowledgeFailedRun(runId: string): AttentionEventTracker {
    if (!this.failedRunIds.has(runId)) {
      return this;
    }
    const failedRunIds = new Set(this.failedRunIds);
    failedRunIds.delete(runId);
    const targetsByKey = new Map(this.targetsByKey);
    targetsByKey.delete(`failed_run:${runId}`);
    return this.clone({ failedRunIds, targetsByKey });
  }

  applyEvent(event: AttentionStreamEvent): AttentionEventTracker {
    const data = event.data ?? {};
    const str = (key: string): string | undefined => {
      const val = data[key];
      return typeof val === 'string' && val.trim() !== '' ? val.trim() : undefined;
    };

    switch (event.type) {
      case 'run.started': {
        const id = str('run_id') ?? event.run_id ?? 'run';
        const activeRunIds = new Set(this.activeRunIds);
        activeRunIds.add(id);
        const failedRunIds = new Set(this.failedRunIds);
        failedRunIds.delete(id);
        const targetsByKey = new Map(this.targetsByKey);
        targetsByKey.delete(`failed_run:${id}`);
        return this.clone({ activeRunIds, failedRunIds, targetsByKey });
      }
      case 'run.finished':
      case 'run.cancelled':
      case 'run.interrupted': {
        const id = str('run_id') ?? event.run_id ?? 'run';
        const activeRunIds = new Set(this.activeRunIds);
        activeRunIds.delete(id);
        return this.clone({ activeRunIds });
      }
      case 'run.failed': {
        const id = str('run_id') ?? event.run_id ?? 'run';
        const activeRunIds = new Set(this.activeRunIds);
        activeRunIds.delete(id);
        const failedRunIds = new Set(this.failedRunIds);
        failedRunIds.add(id);
        const targetsByKey = new Map(this.targetsByKey);
        const route =
          event.bot_id && event.conversation_id
            ? `/bots/${event.bot_id}/c/${event.conversation_id}`
            : '/audit';
        targetsByKey.set(`failed_run:${id}`, {
          kind: 'failed_run',
          id,
          route,
          botId: event.bot_id,
          conversationId: event.conversation_id,
        });
        return this.clone({ activeRunIds, failedRunIds, targetsByKey });
      }
      case 'approval.requested': {
        const id = str('approval_id') ?? str('id') ?? 'approval';
        const approvalIds = new Set(this.approvalIds);
        approvalIds.add(id);
        const targetsByKey = new Map(this.targetsByKey);
        targetsByKey.set(`approval:${id}`, {
          kind: 'approval',
          id,
          route: '/approvals',
          botId: event.bot_id,
          conversationId: event.conversation_id,
        });
        return this.clone({ approvalIds, targetsByKey });
      }
      case 'approval.answered': {
        const id = str('approval_id') ?? str('id') ?? 'approval';
        const approvalIds = new Set(this.approvalIds);
        approvalIds.delete(id);
        const targetsByKey = new Map(this.targetsByKey);
        targetsByKey.delete(`approval:${id}`);
        return this.clone({ approvalIds, targetsByKey });
      }
      case 'signin.requested': {
        const id = str('request_id') ?? str('id') ?? 'signin';
        const kind = str('kind') === 'mfa' ? 'mfa' : 'sign_in';
        const targetsByKey = new Map(this.targetsByKey);
        const route =
          event.bot_id && event.conversation_id
            ? `/bots/${event.bot_id}/c/${event.conversation_id}#card`
            : '/approvals';
        targetsByKey.set(`${kind}:${id}`, {
          kind,
          id,
          route,
          botId: event.bot_id,
          conversationId: event.conversation_id,
        });
        if (kind === 'mfa') {
          const mfaIds = new Set(this.mfaIds);
          mfaIds.add(id);
          return this.clone({ mfaIds, targetsByKey });
        }
        const signInIds = new Set(this.signInIds);
        signInIds.add(id);
        return this.clone({ signInIds, targetsByKey });
      }
      case 'signin.finished': {
        const id = str('request_id') ?? str('id') ?? 'signin';
        const mfaIds = new Set(this.mfaIds);
        mfaIds.delete(id);
        const signInIds = new Set(this.signInIds);
        signInIds.delete(id);
        const targetsByKey = new Map(this.targetsByKey);
        targetsByKey.delete(`mfa:${id}`);
        targetsByKey.delete(`sign_in:${id}`);
        return this.clone({ mfaIds, signInIds, targetsByKey });
      }
      case 'question.asked': {
        const id = str('question_id') ?? str('id') ?? 'question';
        const questionIds = new Set(this.questionIds);
        questionIds.add(id);
        const targetsByKey = new Map(this.targetsByKey);
        const route =
          event.bot_id && event.conversation_id
            ? `/bots/${event.bot_id}/c/${event.conversation_id}#card`
            : '/approvals';
        targetsByKey.set(`question:${id}`, {
          kind: 'question',
          id,
          route,
          botId: event.bot_id,
          conversationId: event.conversation_id,
        });
        return this.clone({ questionIds, targetsByKey });
      }
      case 'question.answered': {
        const id = str('question_id') ?? str('id') ?? 'question';
        const questionIds = new Set(this.questionIds);
        questionIds.delete(id);
        const targetsByKey = new Map(this.targetsByKey);
        targetsByKey.delete(`question:${id}`);
        return this.clone({ questionIds, targetsByKey });
      }
      case 'mcp.reconnect.needed': {
        const id = str('server_id') ?? str('id') ?? 'mcp';
        const discoveryIds = new Set(this.discoveryIds);
        discoveryIds.add(id);
        const targetsByKey = new Map(this.targetsByKey);
        targetsByKey.set(`discovery:${id}`, {
          kind: 'discovery_consent',
          id,
          route: '/mcp',
        });
        return this.clone({ discoveryIds, targetsByKey });
      }
      default:
        return this;
    }
  }

  toSnapshot(maxBadgeCount = DEFAULT_MAX_BADGE_COUNT): AttentionSnapshot {
    return computeAttentionState({
      failedRuns: this.failedRunIds.size,
      pendingApprovals: this.approvalIds.size,
      pendingMfaPrompts: this.mfaIds.size,
      pendingSignInRequests: this.signInIds.size,
      pendingQuestions: this.questionIds.size,
      pendingDiscoveryConsents: this.discoveryIds.size,
      activeRuns: this.activeRunIds.size,
      online: this.online,
      targets: Array.from(this.targetsByKey.values()),
      maxBadgeCount,
    });
  }
}
