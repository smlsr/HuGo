import { useEffect, useMemo, useState } from 'react';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
  DialogContent,
  DialogRoot,
  EntityLabel,
  Input,
  ScreenState,
  StatusPill,
  type ScreenLifecycleState,
  type StatusTone,
} from '../../components/ui';
import { PermissionGate, useOnlineStatus, usePermissions } from '../../app/auth';
import {
  isOfflineApiError,
  useCreateRoutineMutation,
  useDeleteRoutineMutation,
  useRotateRoutineWebhookMutation,
  useRoutineBotsQuery,
  useRoutineQuery,
  useRoutineRunsQuery,
  useRoutineRunStepsQuery,
  useRoutinesQuery,
  useRoutineWebhookQuery,
  useRunRoutineNowMutation,
  useUpdateRoutineMutation,
  type Routine,
  type RoutineStep,
  type RoutineStepRun,
  type RoutineTrigger,
  type WebhookEndpoint,
} from './queries';

type TriggerKind = NonNullable<RoutineTrigger['kind']>;
type WorkflowMode = NonNullable<Routine['workflow_mode']>;
type StepFailureMode = NonNullable<RoutineStep['on_failure']>;

export type SchedulePreset = 'weekdays' | 'daily' | 'hourly' | 'custom';

export interface DraftTrigger {
  localId: string;
  kind: TriggerKind;
  preset: SchedulePreset;
  cron: string;
  hour: number;
  minute: number;
  tz: string;
  header: string;
  source: string;
}

export interface DraftStep {
  localId: string;
  step_key: string;
  title: string;
  prompt: string;
  depends_on: string[];
  /** Stable localId references used by the DAG editor so transient step_key edits never drop or hijack edges. */
  depends_on_ids?: string[];
  timeout_sec: number;
  on_failure: StepFailureMode;
}

let nextDraftStepSeq = 1;

function syncDraftStepDependencies(steps: readonly DraftStep[]): DraftStep[] {
  const byLocalId = new Map<string, DraftStep>();
  for (const s of steps) {
    byLocalId.set(s.localId, s);
  }
  return steps.map((s) => {
    if (!s.depends_on_ids) return s;
    const validIds = s.depends_on_ids.filter((id) => id !== s.localId && byLocalId.has(id));
    const derivedKeys = Array.from(
      new Set(
        validIds
          .map((id) => byLocalId.get(id)?.step_key.trim() ?? '')
          .filter(Boolean),
      ),
    );
    return {
      ...s,
      depends_on_ids: validIds,
      depends_on: derivedKeys,
    };
  });
}

const TRIGGER_KINDS: readonly TriggerKind[] = [
  'schedule',
  'once',
  'webhook',
  'email',
  'app_event',
  'watch',
  'page',
  'manual',
] as const;

const FAILURE_MODES: readonly StepFailureMode[] = ['continue', 'abort', 'fallback'] as const;

function readStringProp(obj: unknown, key: string): string | undefined {
  if (!obj || typeof obj !== 'object') return undefined;
  const val = (obj as Record<string, unknown>)[key];
  return typeof val === 'string' && val.trim() !== '' ? val.trim() : undefined;
}

function readNumberProp(obj: unknown, key: string): number | undefined {
  if (!obj || typeof obj !== 'object') return undefined;
  const val = (obj as Record<string, unknown>)[key];
  return typeof val === 'number' && Number.isFinite(val) ? val : undefined;
}

function cronForPreset(
  preset: Exclude<SchedulePreset, 'custom'>,
  hour: number,
  minute: number,
): string {
  switch (preset) {
    case 'weekdays':
      return `${minute} ${hour} * * 1-5`;
    case 'daily':
      return `${minute} ${hour} * * *`;
    case 'hourly':
      return `${minute} * * * *`;
  }
}

interface ParsedCron {
  minutes: Set<number>;
  hours: Set<number>;
  doms: Set<number>;
  months: Set<number>;
  dows: Set<number>;
  domWildcard: boolean;
  dowWildcard: boolean;
  lastDayOfMonth?: boolean;
}

const MONTH_NAME_MAP: Record<string, number> = {
  JAN: 1,
  FEB: 2,
  MAR: 3,
  APR: 4,
  MAY: 5,
  JUN: 6,
  JUL: 7,
  AUG: 8,
  SEP: 9,
  OCT: 10,
  NOV: 11,
  DEC: 12,
};

const DOW_NAME_MAP: Record<string, number> = {
  SUN: 0,
  MON: 1,
  TUE: 2,
  WED: 3,
  THU: 4,
  FRI: 5,
  SAT: 6,
};

function parseCronToken(
  token: string,
  min: number,
  max: number,
  kind: 'num' | 'month' | 'dow',
): number | null {
  const upper = token.trim().toUpperCase();
  if (!upper) return null;
  if (kind === 'month' && MONTH_NAME_MAP[upper] !== undefined) {
    return MONTH_NAME_MAP[upper]!;
  }
  if (kind === 'dow' && DOW_NAME_MAP[upper] !== undefined) {
    return DOW_NAME_MAP[upper]!;
  }
  if (!/^\d+$/.test(upper)) return null;
  const val = Number.parseInt(upper, 10);
  if (val < min || val > max) return null;
  return val;
}

function parseCronField(
  expr: string,
  min: number,
  max: number,
  kind: 'num' | 'month' | 'dow' = 'num',
): Set<number> | null {
  const out = new Set<number>();
  const segments = expr.split(',');
  for (const segRaw of segments) {
    const seg = segRaw.trim();
    if (!seg) return null;
    const slashParts = seg.split('/');
    if (slashParts.length > 2) return null;
    const base = slashParts[0]!;
    let step = 1;
    if (slashParts.length === 2) {
      if (!/^\d+$/.test(slashParts[1]!)) return null;
      step = Number.parseInt(slashParts[1]!, 10);
      if (step <= 0) return null;
    }

    let start = min;
    let end = max;
    if (base === '*') {
      start = min;
      end = max;
    } else if (base.includes('-')) {
      const bounds = base.split('-');
      if (bounds.length !== 2) return null;
      const parsedStart = parseCronToken(bounds[0]!, min, max, kind);
      const parsedEnd = parseCronToken(bounds[1]!, min, max, kind);
      if (parsedStart === null || parsedEnd === null || parsedStart > parsedEnd) return null;
      start = parsedStart;
      end = parsedEnd;
    } else {
      const val = parseCronToken(base, min, max, kind);
      if (val === null) return null;
      start = val;
      end = slashParts.length === 2 ? max : val;
    }

    for (let n = start; n <= end; n += step) {
      out.add(kind === 'dow' && n === 7 ? 0 : n);
    }
  }
  return out.size > 0 ? out : null;
}

function parseFullCron(cron: string): ParsedCron | null {
  const parts = cron.trim().split(/\s+/);
  if (parts.length !== 5) return null;
  const minutes = parseCronField(parts[0]!, 0, 59, 'num');
  const hours = parseCronField(parts[1]!, 0, 23, 'num');
  const doms = parseCronField(parts[2]!, 1, 31, 'num');
  const months = parseCronField(parts[3]!, 1, 12, 'month');
  const dows = parseCronField(parts[4]!, 0, 7, 'dow');
  if (!minutes || !hours || !doms || !months || !dows) return null;
  return {
    minutes,
    hours,
    doms,
    months,
    dows,
    domWildcard: parts[2]!.trim() === '*',
    dowWildcard: parts[4]!.trim() === '*',
  };
}

function buildPresetParsedCron(
  rawPreset: string,
  hour: number,
  minute: number,
): ParsedCron | null {
  const normalized = rawPreset.trim().toLowerCase();
  if (!Number.isInteger(hour) || hour < 0 || hour > 23) return null;
  if (!Number.isInteger(minute) || minute < 0 || minute > 59) return null;

  if (normalized === 'hourly') {
    return parseFullCron(`${minute} * * * *`);
  }
  if (normalized === 'daily') {
    return parseFullCron(`${minute} ${hour} * * *`);
  }
  if (normalized === 'weekdays') {
    return parseFullCron(`${minute} ${hour} * * 1-5`);
  }
  if (normalized === 'weekly') {
    // Matches Go buildPresetSchedule: weekly runs on Sunday (dow=0).
    return parseFullCron(`${minute} ${hour} * * 0`);
  }
  if (normalized === 'monthly') {
    return parseFullCron(`${minute} ${hour} 1 * *`);
  }
  if (normalized === 'last_day' || normalized === 'last day' || normalized === 'last-day') {
    const base = parseFullCron(`${minute} ${hour} * * *`);
    return base ? { ...base, lastDayOfMonth: true } : null;
  }
  return null;
}

const WEEKDAY_SHORT_TO_INDEX: Record<string, number> = {
  Sun: 0,
  Mon: 1,
  Tue: 2,
  Wed: 3,
  Thu: 4,
  Fri: 5,
  Sat: 6,
};

function createStrictZonedFormatter(
  tz: string,
): { formatter: Intl.DateTimeFormat; resolvedTz: string } | null {
  const candidate = tz.trim() || 'UTC';
  try {
    const formatter = new Intl.DateTimeFormat('en-US', {
      timeZone: candidate,
      year: 'numeric',
      month: 'numeric',
      day: 'numeric',
      hour: 'numeric',
      minute: 'numeric',
      weekday: 'short',
      hourCycle: 'h23',
    });
    return { formatter, resolvedTz: candidate };
  } catch {
    return null;
  }
}

function getZonedDateParts(
  date: Date,
  formatter: Intl.DateTimeFormat,
): { year: number; month: number; day: number; hour: number; minute: number; dow: number } {
  let year = 1970;
  let month = 1;
  let day = 1;
  let hour = 0;
  let minute = 0;
  let dow = 0;
  for (const part of formatter.formatToParts(date)) {
    if (part.type === 'year') year = Number.parseInt(part.value, 10);
    else if (part.type === 'month') month = Number.parseInt(part.value, 10);
    else if (part.type === 'day') day = Number.parseInt(part.value, 10);
    else if (part.type === 'hour') {
      const parsed = Number.parseInt(part.value, 10);
      hour = parsed === 24 ? 0 : parsed;
    } else if (part.type === 'minute') minute = Number.parseInt(part.value, 10);
    else if (part.type === 'weekday') dow = WEEKDAY_SHORT_TO_INDEX[part.value] ?? 0;
  }
  return { year, month, day, hour, minute, dow };
}

function daysInMonth(year: number, month: number): number {
  return new Date(Date.UTC(year, month, 0)).getUTCDate();
}

function matchesCronDay(
  parsed: ParsedCron,
  year: number,
  month: number,
  day: number,
  dow: number,
): boolean {
  if (parsed.lastDayOfMonth) {
    return day === daysInMonth(year, month);
  }
  const domMatch = parsed.doms.has(day);
  const dowMatch = parsed.dows.has(dow);
  if (parsed.domWildcard && parsed.dowWildcard) return true;
  if (parsed.domWildcard) return dowMatch;
  if (parsed.dowWildcard) return domMatch;
  return domMatch || dowMatch;
}

function extractCronTzPrefix(cron: string): { tzFromCron?: string; expr: string } {
  const match = cron.trim().match(/^(?:CRON_TZ|TZ)=([^\s]+)\s+(.+)$/);
  if (!match) return { expr: cron.trim() };
  return { tzFromCron: match[1]!.trim(), expr: match[2]!.trim() };
}

/**
 * Validates a schedule draft trigger against `ParseScheduleSpec` semantics so
 * invalid cron expressions, presets, or IANA time zones are caught before saving.
 */
export function validateScheduleTrigger(trigger: DraftTrigger): string | null {
  if (trigger.kind !== 'schedule') return null;
  const { tzFromCron, expr } = extractCronTzPrefix(trigger.cron);
  const tzCandidate = trigger.tz.trim() || tzFromCron || 'UTC';
  if (!createStrictZonedFormatter(tzCandidate)) {
    return `Invalid IANA timezone "${tzCandidate}".`;
  }
  if (trigger.preset !== 'custom') {
    const parsed = buildPresetParsedCron(trigger.preset, trigger.hour, trigger.minute);
    if (!parsed) {
      return `Invalid schedule preset "${trigger.preset}".`;
    }
    return null;
  }
  if (!expr) {
    return 'Cron expression is required when using Custom cron.';
  }
  if (expr.startsWith('@')) {
    const parsed = buildPresetParsedCron(expr.slice(1), 0, 0);
    if (!parsed) {
      return `Unsupported schedule macro "${expr}". Use a 5-field cron expression or @hourly/@daily/@weekdays/@weekly/@monthly/@last_day.`;
    }
    return null;
  }
  if (!parseFullCron(expr)) {
    return `Invalid 5-field cron expression "${expr}".`;
  }
  return null;
}

function isRepeatedDSTFallbackMinute(
  ts: number,
  parts: { year: number; month: number; day: number; hour: number; minute: number },
  formatter: Intl.DateTimeFormat,
): boolean {
  for (const delta of [60 * 60_000, 30 * 60_000]) {
    const prev = getZonedDateParts(new Date(ts - delta), formatter);
    if (
      prev.year === parts.year &&
      prev.month === parts.month &&
      prev.day === parts.day &&
      prev.hour === parts.hour &&
      prev.minute === parts.minute
    ) {
      return true;
    }
  }
  return false;
}

function parseOnceTimestampInZone(
  rawAt: string,
  formatter: Intl.DateTimeFormat,
): Date | null {
  const trimmed = rawAt.trim();
  if (!trimmed) return null;

  if (/(?:[zZ]|[+-]\d{2}:?\d{2})$/.test(trimmed)) {
    const parsed = new Date(trimmed);
    if (Number.isNaN(parsed.getTime())) return null;
    return new Date(Math.floor(parsed.getTime() / 60_000) * 60_000);
  }

  const m = /^(\d{4})-(\d{2})-(\d{2})[T ](\d{2}):(\d{2})(?::(\d{2}))?$/.exec(trimmed);
  if (!m) return null;
  const year = Number(m[1]);
  const month = Number(m[2]);
  const day = Number(m[3]);
  const hour = Number(m[4]);
  const minute = Number(m[5]);
  const second = m[6] !== undefined ? Number(m[6]) : 0;
  if (
    month < 1 ||
    month > 12 ||
    day < 1 ||
    day > 31 ||
    hour > 23 ||
    minute > 59 ||
    second > 59
  ) {
    return null;
  }
  const check = new Date(Date.UTC(year, month - 1, day));
  if (
    check.getUTCFullYear() !== year ||
    check.getUTCMonth() + 1 !== month ||
    check.getUTCDate() !== day
  ) {
    return null;
  }

  const targetWallUtc = Date.UTC(year, month - 1, day, hour, minute, 0);
  let guess = targetWallUtc;
  for (let i = 0; i < 4; i += 1) {
    const zonedParts = getZonedDateParts(new Date(guess), formatter);
    const zonedWallUtc = Date.UTC(
      zonedParts.year,
      zonedParts.month - 1,
      zonedParts.day,
      zonedParts.hour,
      zonedParts.minute,
      0,
    );
    const diff = targetWallUtc - zonedWallUtc;
    if (diff === 0) {
      for (const delta of [60 * 60_000, 30 * 60_000]) {
        const earlier = guess - delta;
        const earlierParts = getZonedDateParts(new Date(earlier), formatter);
        if (
          earlierParts.year === year &&
          earlierParts.month === month &&
          earlierParts.day === day &&
          earlierParts.hour === hour &&
          earlierParts.minute === minute
        ) {
          guess = earlier;
          break;
        }
      }
      return new Date(Math.floor(guess / 60_000) * 60_000);
    }
    guess += diff;
  }
  return new Date(Math.floor(guess / 60_000) * 60_000);
}

/**
 * Computes the next three upcoming fire times for a routine from its `schedule`
 * or `once` trigger, mirroring backend `ParseScheduleSpec` semantics and evaluating
 * in the trigger's IANA timezone (DST-aware).
 * Returns `[]` for non-scheduled triggers (e.g. webhook-only / manual), invalid
 * schedules/timezones, or past `once` schedules.
 */
export function computeNextThreeFireTimes(
  routine: Routine,
  now: Date = new Date(),
): string[] {
  const triggers = routine.triggers ?? [];
  const sched = triggers.find((t) => t.kind === 'schedule' || t.kind === 'once');
  if (!sched) {
    return [];
  }
  const spec = sched.spec;
  const rawCronFull = readStringProp(spec, 'cron') ?? '';
  const { tzFromCron, expr: cronExpr } = extractCronTzPrefix(rawCronFull);
  const explicitTz = readStringProp(spec, 'tz') ?? readStringProp(spec, 'timezone');
  const requestedTz = explicitTz ?? tzFromCron ?? 'UTC';
  const zoned = createStrictZonedFormatter(requestedTz);
  if (!zoned) {
    return [];
  }
  const { formatter, resolvedTz } = zoned;

  if (sched.kind === 'once') {
    const rawAt = readStringProp(spec, 'at') ?? readStringProp(spec, 'run_at');
    if (!rawAt) return [];
    const atDate = parseOnceTimestampInZone(rawAt, formatter);
    if (!atDate || atDate.getTime() <= now.getTime()) {
      return [];
    }
    return [`${atDate.toISOString().replace('.000Z', 'Z')} (${resolvedTz})`];
  }

  // Mirror backend ParseScheduleSpec precedence:
  // 1. Non-empty preset overrides cron (hour & minute default to 0).
  // 2. Empty preset + `@...` cron delegates to preset expansion.
  // 3. Otherwise parse 5-field cron.
  const preset = readStringProp(spec, 'preset');
  const hour = readNumberProp(spec, 'hour') ?? 0;
  const minute = readNumberProp(spec, 'minute') ?? 0;

  let parsed: ParsedCron | null = null;
  if (preset) {
    parsed = buildPresetParsedCron(preset, hour, minute);
  } else if (cronExpr.startsWith('@')) {
    parsed = buildPresetParsedCron(cronExpr.slice(1), hour, minute);
  } else if (cronExpr) {
    parsed = parseFullCron(cronExpr);
  }

  if (!parsed) {
    return [];
  }

  const sortedMinutes = Array.from(parsed.minutes).sort((a, b) => a - b);
  const results: string[] = [];
  let ts = Math.floor(now.getTime() / 60_000) * 60_000 + 60_000;
  const maxTs = ts + 366 * 24 * 60 * 60_000;
  let iterations = 0;

  while (results.length < 3 && ts <= maxTs && iterations < 50_000) {
    iterations += 1;
    const d = new Date(ts);
    const parts = getZonedDateParts(d, formatter);

    if (
      !parsed.months.has(parts.month) ||
      !matchesCronDay(parsed, parts.year, parts.month, parts.day, parts.dow)
    ) {
      if (parts.hour < 22) {
        ts += (22 - parts.hour) * 60 * 60_000;
      } else {
        const stepMins = Math.max(1, Math.min(30, 60 - parts.minute));
        ts += stepMins * 60_000;
      }
      continue;
    }

    if (!parsed.hours.has(parts.hour)) {
      const stepMins = parts.minute < 30 ? 30 - parts.minute : 60 - parts.minute;
      ts += Math.max(1, stepMins) * 60_000;
      continue;
    }

    if (parsed.minutes.has(parts.minute)) {
      if (!isRepeatedDSTFallbackMinute(ts, parts, formatter)) {
        results.push(`${d.toISOString().replace('.000Z', 'Z')} (${resolvedTz})`);
      }
      ts += 60_000;
      continue;
    }

    const nextMin = sortedMinutes.find((m) => m > parts.minute);
    if (nextMin !== undefined) {
      ts += (nextMin - parts.minute) * 60_000;
    } else {
      ts += Math.max(1, 60 - parts.minute) * 60_000;
    }
  }

  return results;
}

export interface DagWavePlan {
  waves: DraftStep[][];
  cycleError: string | null;
}

/**
 * Computes topological parallel execution waves for multi-step DAG routines (D-055).
 * Returns a deterministic error if a dependency cycle or unknown key is detected.
 */
export function computeDagWaves(steps: readonly DraftStep[]): DagWavePlan {
  if (steps.length === 0) {
    return { waves: [], cycleError: null };
  }

  const byKey = new Map<string, DraftStep>();
  for (const step of steps) {
    const key = step.step_key.trim();
    if (!key) {
      return { waves: [], cycleError: 'Every DAG step requires a non-empty step key.' };
    }
    if (byKey.has(key)) {
      return { waves: [], cycleError: `Duplicate step key "${key}".` };
    }
    byKey.set(key, step);
  }

  const inDegree = new Map<string, number>();
  const dependents = new Map<string, string[]>();
  for (const key of byKey.keys()) {
    inDegree.set(key, 0);
    dependents.set(key, []);
  }

  for (const [key, step] of byKey.entries()) {
    const seenDeps = new Set<string>();
    for (const rawDep of step.depends_on) {
      const dep = rawDep.trim();
      if (!dep || seenDeps.has(dep)) continue;
      seenDeps.add(dep);
      if (!byKey.has(dep)) {
        return { waves: [], cycleError: `Step "${key}" depends on unknown step "${dep}".` };
      }
      if (dep === key) {
        return { waves: [], cycleError: `Step "${key}" cannot depend on itself.` };
      }
      inDegree.set(key, (inDegree.get(key) ?? 0) + 1);
      dependents.get(dep)!.push(key);
    }
  }

  const waves: DraftStep[][] = [];
  let ready = Array.from(inDegree.entries())
    .filter(([, deg]) => deg === 0)
    .map(([key]) => key);
  let visited = 0;

  while (ready.length > 0) {
    waves.push(ready.map((key) => byKey.get(key)!));
    visited += ready.length;
    const nextReady: string[] = [];
    for (const key of ready) {
      for (const child of dependents.get(key) ?? []) {
        const nextDeg = (inDegree.get(child) ?? 1) - 1;
        inDegree.set(child, nextDeg);
        if (nextDeg === 0) {
          nextReady.push(child);
        }
      }
    }
    ready = nextReady;
  }

  if (visited !== byKey.size) {
    return {
      waves: [],
      cycleError: 'Cycle detected in DAG dependencies. Remove circular step references.',
    };
  }

  return { waves, cycleError: null };
}

function runStatusMeta(status: string | undefined): { tone: StatusTone; label: string } {
  const normalized = (status ?? 'pending').toLowerCase();
  switch (normalized) {
    case 'done':
    case 'completed':
      return { tone: 'ok', label: 'Done' };
    case 'running':
    case 'dispatched':
    case 'fired':
      return { tone: 'info', label: normalized === 'running' ? 'Running' : 'Dispatched' };
    case 'failed':
      return { tone: 'error', label: 'Failed' };
    case 'waiting_approval':
    case 'queued':
    case 'pending':
      return {
        tone: 'warn',
        label:
          normalized === 'waiting_approval'
            ? 'Waiting approval'
            : normalized === 'queued'
              ? 'Queued'
              : 'Pending',
      };
    case 'skipped':
    case 'skipped_late':
    case 'no_changes':
    case 'coalesced':
    case 'cancelled':
      return { tone: 'idle', label: normalized.replace(/_/g, ' ') };
    default:
      return { tone: 'idle', label: status ?? 'Unknown' };
  }
}

function stepRunStatusMeta(status: RoutineStepRun['status']): { tone: StatusTone; label: string } {
  switch (status) {
    case 'done':
      return { tone: 'ok', label: 'Done' };
    case 'running':
      return { tone: 'info', label: 'Running' };
    case 'waiting_approval':
      return { tone: 'warn', label: 'Waiting approval' };
    case 'pending':
      return { tone: 'warn', label: 'Pending' };
    case 'failed':
      return { tone: 'error', label: 'Failed' };
    case 'skipped':
      return { tone: 'idle', label: 'Skipped' };
    default: {
      const _exhaustive: never = status;
      return _exhaustive;
    }
  }
}

function buildDefaultTrigger(index: number, kind: TriggerKind = 'schedule'): DraftTrigger {
  return {
    localId: `trg-${Date.now()}-${index}`,
    kind,
    preset: 'weekdays',
    cron: '0 9 * * 1-5',
    hour: 9,
    minute: 0,
    tz: 'America/New_York',
    header: 'X-Hugo-Signature',
    source: 'ci-build',
  };
}

function buildDefaultStep(index: number): DraftStep {
  nextDraftStepSeq += 1;
  return {
    localId: `step-${Date.now()}-${nextDraftStepSeq}-${index}`,
    step_key: `step_${index + 1}`,
    title: `Step ${index + 1}`,
    prompt: 'Gather updates and summarize findings.',
    depends_on: [],
    depends_on_ids: [],
    timeout_sec: 60,
    on_failure: 'continue',
  };
}

export function serializeDraftTriggers(triggers: readonly DraftTrigger[]) {
  return triggers.map((t) => {
    if (t.kind === 'schedule') {
      const trimmedCron = t.cron.trim();
      const { tzFromCron } = extractCronTzPrefix(trimmedCron);
      const explicitTz = t.tz.trim();
      if (
        t.preset === 'custom' ||
        trimmedCron !== cronForPreset(t.preset, t.hour, t.minute)
      ) {
        const tz = explicitTz || tzFromCron || 'UTC';
        return {
          kind: t.kind,
          spec: {
            cron: trimmedCron,
            tz,
          },
        };
      }
      return {
        kind: t.kind,
        spec: {
          preset: t.preset,
          hour: t.hour,
          minute: t.minute,
          tz: explicitTz || 'UTC',
        },
      };
    }
    if (t.kind === 'webhook') {
      return {
        kind: t.kind,
        spec: {
          header: t.header || 'X-Hugo-Signature',
          source: t.source || 'webhook',
        },
      };
    }
    return {
      kind: t.kind,
      spec: {},
    };
  });
}

export function serializeDraftSteps(steps: readonly DraftStep[]) {
  return steps.map((s, idx) => ({
    step_key: s.step_key.trim(),
    title: s.title.trim() || s.step_key.trim(),
    step_order: idx + 1,
    depends_on: Array.from(new Set(s.depends_on.map((k) => k.trim()).filter(Boolean))),
    tool_or_prompt: { prompt: s.prompt.trim() },
    timeout_sec: s.timeout_sec,
    on_failure: s.on_failure,
  }));
}

function formatWebhookInfo(endpoint: WebhookEndpoint | null | undefined) {
  if (!endpoint) return null;
  const url =
    readStringProp(endpoint, 'url') ??
    (endpoint.id ? `/api/v1/hooks/${endpoint.id}` : undefined);
  const signatureHeader = readStringProp(endpoint, 'signature_header') ?? 'X-Hugo-Signature';
  const secret = readStringProp(endpoint, 'secret');
  return {
    id: endpoint.id ?? '',
    url: url ?? '',
    signatureHeader,
    secret,
    createdAt: endpoint.created_at,
  };
}

export function RoutinesRoute() {
  const online = useOnlineStatus();
  const { hasPermission, permissionsLoaded } = usePermissions();
  const canReadRoutines = permissionsLoaded && hasPermission('routine', 'read');
  const canReadBots = permissionsLoaded && hasPermission('bot', 'read');
  const canWrite = permissionsLoaded && hasPermission('routine', 'write');

  const botsQuery = useRoutineBotsQuery(canReadRoutines && canReadBots);
  const [selectedBotId, setSelectedBotId] = useState<string>('');
  const [selectedRoutineId, setSelectedRoutineId] = useState<string>('');
  const [selectedFireId, setSelectedFireId] = useState<string>('');

  // Editor state
  const [editorOpen, setEditorOpen] = useState(false);
  const [editingRoutineId, setEditingRoutineId] = useState<string | null>(null);
  const [editingVersion, setEditingVersion] = useState<number | undefined>(undefined);
  const [name, setName] = useState('');
  const [instruction, setInstruction] = useState('');
  const [workflowMode, setWorkflowMode] = useState<WorkflowMode>('single');
  const [briefingTemplate, setBriefingTemplate] = useState('morning-executive-v1');
  const [rememberItems, setRememberItems] = useState(true);
  const [retryMode, setRetryMode] = useState<'none' | 'safe'>('safe');
  const [draftTriggers, setDraftTriggers] = useState<DraftTrigger[]>([
    buildDefaultTrigger(0, 'schedule'),
  ]);
  const [draftSteps, setDraftSteps] = useState<DraftStep[]>([]);
  const [dagPreviewVisible, setDagPreviewVisible] = useState(false);

  // Action feedback & transient one-time secret
  const [actionError, setActionError] = useState<string | null>(null);
  const [actionNotice, setActionNotice] = useState<string | null>(null);
  const [rotatedSecret, setRotatedSecret] = useState<{
    routineId: string;
    secret: string;
    url?: string;
  } | null>(null);
  const [briefingOpen, setBriefingOpen] = useState(false);

  const bots = botsQuery.data ?? [];
  const effectiveBotId = useMemo(() => {
    if (selectedBotId && bots.some((b) => b.id === selectedBotId)) {
      return selectedBotId;
    }
    const atlas = bots.find((b) => b.name?.toLowerCase() === 'atlas');
    return atlas?.id ?? bots[0]?.id ?? '';
  }, [selectedBotId, bots]);

  const routinesQuery = useRoutinesQuery(
    canReadRoutines ? effectiveBotId || undefined : undefined,
    canReadRoutines,
  );
  const routines = routinesQuery.data ?? [];

  const effectiveRoutineId = useMemo(() => {
    if (selectedRoutineId && routines.some((r) => r.id === selectedRoutineId)) {
      return selectedRoutineId;
    }
    return routines[0]?.id ?? '';
  }, [selectedRoutineId, routines]);

  const routineDetailQuery = useRoutineQuery(
    canReadRoutines ? effectiveRoutineId || undefined : undefined,
    canReadRoutines,
  );
  const runsQuery = useRoutineRunsQuery(
    canReadRoutines ? effectiveRoutineId || undefined : undefined,
    canReadRoutines,
  );
  const webhookQuery = useRoutineWebhookQuery(
    canReadRoutines ? effectiveRoutineId || undefined : undefined,
    canReadRoutines,
  );

  const runs = runsQuery.data ?? [];
  const effectiveFireId = useMemo(() => {
    if (selectedFireId && runs.some((r) => r.fire_id === selectedFireId)) {
      return selectedFireId;
    }
    return runs[0]?.fire_id ?? '';
  }, [selectedFireId, runs]);

  const activeRoutine =
    routineDetailQuery.data ?? routines.find((r) => r.id === effectiveRoutineId) ?? null;

  const isDagRoutine =
    activeRoutine?.workflow_mode === 'dag' || (activeRoutine?.steps?.length ?? 0) > 0;

  const runStepsQuery = useRoutineRunStepsQuery(
    canReadRoutines && isDagRoutine ? effectiveRoutineId || undefined : undefined,
    canReadRoutines && isDagRoutine ? effectiveFireId || undefined : undefined,
    canReadRoutines && isDagRoutine,
  );

  const createMutation = useCreateRoutineMutation(effectiveBotId || undefined);
  const updateMutation = useUpdateRoutineMutation(effectiveBotId || undefined);
  const deleteMutation = useDeleteRoutineMutation(effectiveBotId || undefined);
  const runNowMutation = useRunRoutineNowMutation();
  const rotateWebhookMutation = useRotateRoutineWebhookMutation();

  // Clear one-time secret whenever selected routine changes.
  useEffect(() => {
    if (rotatedSecret && rotatedSecret.routineId !== effectiveRoutineId) {
      setRotatedSecret(null);
    }
  }, [effectiveRoutineId, rotatedSecret]);

  const dagPlan = useMemo(() => computeDagWaves(draftSteps), [draftSteps]);
  const dagValidationError =
    workflowMode === 'dag' && draftSteps.length === 0
      ? 'Add at least one DAG step before saving.'
      : dagPlan.cycleError;

  const scheduleValidationError = useMemo(() => {
    for (const trg of draftTriggers) {
      const err = validateScheduleTrigger(trg);
      if (err) return err;
    }
    return null;
  }, [draftTriggers]);

  const primaryError = botsQuery.error ?? routinesQuery.error;
  let screenState: ScreenLifecycleState = 'ready';
  if (!permissionsLoaded) {
    screenState = 'loading';
  } else if (!online && routines.length === 0 && !botsQuery.data) {
    screenState = 'offline';
  } else if (
    (canReadBots && botsQuery.isLoading) ||
    (Boolean(effectiveBotId) && routinesQuery.isLoading)
  ) {
    screenState = 'loading';
  } else if (primaryError) {
    screenState = isOfflineApiError(primaryError) || !online ? 'offline' : 'error';
  } else if (routines.length === 0) {
    screenState = 'empty';
  }

  const openNewEditor = () => {
    setActionError(null);
    setActionNotice(null);
    setEditingRoutineId(null);
    setEditingVersion(undefined);
    setName('');
    setInstruction('');
    setWorkflowMode('single');
    setBriefingTemplate('morning-executive-v1');
    setRememberItems(true);
    setRetryMode('safe');
    setDraftTriggers([buildDefaultTrigger(0, 'schedule')]);
    setDraftSteps([]);
    setDagPreviewVisible(false);
    setEditorOpen(true);
  };

  const handleEnableDagMode = () => {
    setWorkflowMode('dag');
    if (draftSteps.length === 0) {
      setDraftSteps([
        {
          localId: 'step-calendar',
          step_key: 'calendar',
          title: 'Check calendar',
          prompt: "Fetch today's meetings and conflicts.",
          depends_on: [],
          depends_on_ids: [],
          timeout_sec: 60,
          on_failure: 'continue',
        },
        {
          localId: 'step-inbox',
          step_key: 'inbox',
          title: 'Triage inbox',
          prompt: 'Summarize overnight priority emails.',
          depends_on: [],
          depends_on_ids: [],
          timeout_sec: 60,
          on_failure: 'continue',
        },
        {
          localId: 'step-briefing',
          step_key: 'compile',
          title: 'Compile briefing',
          prompt: 'Synthesize consolidated morning briefing.',
          depends_on: ['calendar', 'inbox'],
          depends_on_ids: ['step-calendar', 'step-inbox'],
          timeout_sec: 120,
          on_failure: 'abort',
        },
      ]);
    }
  };

  const handleAddTrigger = () => {
    setDraftTriggers((prev) => [...prev, buildDefaultTrigger(prev.length, 'webhook')]);
  };

  const handleAddStep = () => {
    setDraftSteps((prev) => [...prev, buildDefaultStep(prev.length)]);
  };

  const handleToggleStepDependency = (stepLocalId: string, depLocalId: string) => {
    if (!depLocalId || depLocalId === stepLocalId) return;
    setDraftSteps((prev) =>
      syncDraftStepDependencies(
        prev.map((step) => {
          if (step.localId !== stepLocalId) return step;
          const existingIds = step.depends_on_ids ?? [];
          const exists = existingIds.includes(depLocalId);
          return {
            ...step,
            depends_on_ids: exists
              ? existingIds.filter((id) => id !== depLocalId)
              : [...existingIds, depLocalId],
          };
        }),
      ),
    );
  };

  const handleRenameStepKey = (stepLocalId: string, nextRawKey: string) => {
    setDraftSteps((prev) =>
      syncDraftStepDependencies(
        prev.map((s) => (s.localId === stepLocalId ? { ...s, step_key: nextRawKey } : s)),
      ),
    );
  };

  const handleRemoveStep = (stepLocalId: string) => {
    setDraftSteps((prev) =>
      syncDraftStepDependencies(
        prev
          .filter((s) => s.localId !== stepLocalId)
          .map((s) => ({
            ...s,
            depends_on_ids: (s.depends_on_ids ?? []).filter((id) => id !== stepLocalId),
          })),
      ),
    );
  };

  const handleSaveRoutine = async () => {
    setActionError(null);
    setActionNotice(null);

    const trimmedName = name.trim();
    if (!trimmedName) {
      setActionError('Routine name is required.');
      return;
    }
    if (workflowMode === 'single' && !instruction.trim()) {
      setActionError('Instruction is required for single-prompt routines.');
      return;
    }
    if (scheduleValidationError) {
      setActionError(scheduleValidationError);
      return;
    }
    if (workflowMode === 'dag' && dagValidationError) {
      setActionError(dagValidationError);
      return;
    }

    const payload: Record<string, unknown> = {
      name: trimmedName,
      instruction: instruction.trim() || `Execute ${trimmedName} workflow.`,
      enabled: true,
      remember_items: rememberItems,
      retry: retryMode,
      workflow_mode: workflowMode,
      triggers: serializeDraftTriggers(draftTriggers),
      ...(workflowMode === 'dag'
        ? {
            briefing_template: briefingTemplate.trim() || 'morning-executive-v1',
            steps: serializeDraftSteps(draftSteps),
          }
        : {}),
    };

    try {
      if (editingRoutineId) {
        const res = await updateMutation.mutateAsync({
          routineId: editingRoutineId,
          body: {
            ...payload,
            ...(editingVersion !== undefined ? { base_version: editingVersion } : {}),
          },
        });
        setSelectedRoutineId(res.routine.id ?? editingRoutineId);
        setActionNotice(
          res.queued
            ? `Saved "${res.routine.name ?? trimmedName}" (queued for offline bot).`
            : `Saved "${res.routine.name ?? trimmedName}".`,
        );
      } else {
        const res = await createMutation.mutateAsync(payload);
        if (res.routine.id) {
          setSelectedRoutineId(res.routine.id);
        }
        setActionNotice(
          res.queued
            ? `Created "${res.routine.name ?? trimmedName}" (queued for offline bot).`
            : `Created "${res.routine.name ?? trimmedName}".`,
        );
      }
      setEditorOpen(false);
    } catch (err: unknown) {
      setActionError(err instanceof Error ? err.message : 'Unable to save routine.');
    }
  };

  const handleTogglePause = async (routine: Routine) => {
    if (!routine.id) return;
    setActionError(null);
    setActionNotice(null);
    const nextEnabled = routine.enabled === false;
    try {
      const res = await updateMutation.mutateAsync({
        routineId: routine.id,
        body: {
          enabled: nextEnabled,
          ...(routine.version !== undefined ? { base_version: routine.version } : {}),
        },
      });
      setActionNotice(
        res.routine.enabled === false
          ? `Routine "${routine.name ?? routine.id}" paused.`
          : `Routine "${routine.name ?? routine.id}" resumed.`,
      );
    } catch (err: unknown) {
      setActionError(err instanceof Error ? err.message : 'Unable to update routine status.');
    }
  };

  const handleRunNow = async (routine: Routine) => {
    if (!routine.id) return;
    setActionError(null);
    setActionNotice(null);
    setSelectedRoutineId(routine.id);
    try {
      const res = await runNowMutation.mutateAsync({
        routineId: routine.id,
        body: {
          event_id: `manual-${Date.now()}`,
          payload: { reason: 'web_run_now' },
        },
      });
      if (res.run.fire_id) {
        setSelectedFireId(res.run.fire_id);
      }
      setActionNotice(
        res.queued
          ? `Run queued while bot is offline (fire ${res.run.fire_id ?? ''}).`
          : `Run started (fire ${res.run.fire_id ?? ''}).`,
      );
    } catch (err: unknown) {
      setActionError(err instanceof Error ? err.message : 'Unable to trigger routine run.');
    }
  };

  const handleRotateWebhook = async (routine: Routine) => {
    if (!routine.id) return;
    setActionError(null);
    setActionNotice(null);
    try {
      const endpoint = await rotateWebhookMutation.mutateAsync(routine.id);
      const info = formatWebhookInfo(endpoint);
      if (!info?.secret) {
        setRotatedSecret(null);
        setActionError('Webhook rotation not available yet — the server did not return a secret.');
        return;
      }
      setRotatedSecret({
        routineId: routine.id,
        secret: info.secret,
        url: info.url,
      });
      setActionNotice('Webhook secret rotated. Copy it now — it will only be shown once.');
    } catch (err: unknown) {
      setRotatedSecret(null);
      setActionError(err instanceof Error ? err.message : 'Unable to rotate webhook secret.');
    }
  };

  const handleDeleteRoutine = async (routine: Routine) => {
    if (!routine.id) return;
    setActionError(null);
    setActionNotice(null);
    try {
      await deleteMutation.mutateAsync(routine.id);
      setActionNotice(`Deleted routine "${routine.name ?? routine.id}".`);
    } catch (err: unknown) {
      setActionError(err instanceof Error ? err.message : 'Unable to delete routine.');
    }
  };

  const handleRetryAll = () => {
    setActionError(null);
    void botsQuery.refetch();
    if (effectiveBotId) {
      void routinesQuery.refetch();
    }
    if (effectiveRoutineId) {
      void routineDetailQuery.refetch();
      void runsQuery.refetch();
      void webhookQuery.refetch();
    }
  };

  const webhookLoading = webhookQuery.isLoading || webhookQuery.isPending;
  const webhookUnavailable = webhookQuery.data?.status === 'unimplemented';
  const webhookError = webhookQuery.isError;
  const webhookReadyForRotate =
    !webhookLoading && !webhookUnavailable && !webhookError && webhookQuery.isSuccess;
  const webhookState: 'loading' | 'unimplemented' | 'error' | 'ready' = webhookLoading
    ? 'loading'
    : webhookUnavailable
      ? 'unimplemented'
      : webhookError
        ? 'error'
        : 'ready';
  const webhookInfo = formatWebhookInfo(webhookQuery.data?.endpoint);
  const stepRunsPage = runStepsQuery.data;
  const stepRuns = stepRunsPage?.items ?? [];
  const stepSummaryCounts = useMemo(() => {
    let done = 0;
    let failed = 0;
    let running = 0;
    for (const s of stepRuns) {
      if (s.status === 'done') done += 1;
      else if (s.status === 'failed') failed += 1;
      else if (s.status === 'running') running += 1;
    }
    return { done, failed, running, total: stepRuns.length };
  }, [stepRuns]);

  const saving = createMutation.isPending || updateMutation.isPending;

  if (permissionsLoaded && !hasPermission('routine', 'read')) {
    return (
      <section data-testid="screen-routines" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="You do not have permission to view routines."
          />
        </div>
      </section>
    );
  }

  return (
    <section data-testid="screen-routines" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">Routines</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            List, create, pause, and inspect single-prompt and multi-step DAG routines and their runs.
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <StatusPill
            tone={online ? 'ok' : 'warn'}
            label={online ? 'Online' : 'Offline'}
          />

          {bots.length > 0 && (
            <label className="inline-flex items-center gap-2 text-xs">
              <span style={{ color: 'var(--hugo-ink-secondary)' }}>Bot</span>
              <select
                aria-label="Select bot"
                data-testid="routine-bot-select"
                value={effectiveBotId}
                onChange={(e) => {
                  setSelectedBotId(e.target.value);
                  setSelectedRoutineId('');
                  setSelectedFireId('');
                }}
                className="hugo-focus-ring border px-3.5 py-2 text-sm"
                style={{
                  backgroundColor: 'var(--hugo-fill-subtle)',
                  borderColor: 'var(--hugo-fill-border-strong)',
                  color: 'var(--hugo-ink-primary)',
                  borderRadius: 'var(--hugo-radius-md)',
                }}
              >
                {bots.map((bot) => (
                  <option key={bot.id} value={bot.id ?? ''}>
                    {bot.name ?? bot.id}
                  </option>
                ))}
              </select>
            </label>
          )}

          <PermissionGate require={{ obj: 'routine', act: 'write' }}>
            <Button
              data-testid="routine-new"
              variant="primary"
              disabled={!online}
              onClick={openNewEditor}
            >
              New routine
            </Button>
          </PermissionGate>
        </div>
      </header>

      {actionError !== null && (
        <div
          data-testid="routines-action-error"
          role="alert"
          className="flex flex-wrap items-center justify-between gap-2 border px-3 py-2 text-sm"
          style={{
            backgroundColor: 'var(--hugo-status-error-surface)',
            borderColor: 'var(--hugo-status-error)',
            color: 'var(--hugo-status-error)',
            borderRadius: 'var(--hugo-radius-md)',
          }}
        >
          <span>{actionError}</span>
          <Button size="sm" variant="outline" data-testid="routines-error-retry" onClick={handleRetryAll}>
            Retry
          </Button>
        </div>
      )}

      {actionNotice !== null && (
        <div
          data-testid="routines-action-notice"
          role="status"
          className="border px-3 py-2 text-sm"
          style={{
            backgroundColor: 'var(--hugo-status-ok-surface)',
            borderColor: 'var(--hugo-status-ok)',
            color: 'var(--hugo-status-ok)',
            borderRadius: 'var(--hugo-radius-md)',
          }}
        >
          {actionNotice}
        </div>
      )}

      {editorOpen && canWrite && (
        <Card data-testid="routine-editor">
          <CardHeader>
            <div>
              <CardTitle>{editingRoutineId ? 'Edit routine' : 'New routine'}</CardTitle>
              <CardDescription>
                Configure schedule or webhook triggers, single-prompt or multi-step DAG workflow, and retry policy.
              </CardDescription>
            </div>
            <div data-testid="routine-dag-mode-toggle" className="flex items-center gap-2">
              <Button
                size="sm"
                variant={workflowMode === 'single' ? 'primary' : 'outline'}
                data-testid="routine-workflow-mode-single"
                onClick={() => setWorkflowMode('single')}
              >
                Single prompt
              </Button>
              <Button
                size="sm"
                variant={workflowMode === 'dag' ? 'primary' : 'outline'}
                data-testid="routine-workflow-mode-dag"
                onClick={handleEnableDagMode}
              >
                Multi-step DAG
              </Button>
            </div>
          </CardHeader>

          <CardContent className="space-y-4">
            <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
              <label className="space-y-1 text-sm">
                <span className="block font-medium">Name</span>
                <Input
                  data-testid="routine-name-input"
                  placeholder="Morning brief"
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                />
              </label>

              <label className="space-y-1 text-sm">
                <span className="block font-medium">Retry policy</span>
                <select
                  aria-label="Retry policy"
                  data-testid="routine-retry-select"
                  value={retryMode}
                  onChange={(e) => setRetryMode(e.target.value === 'none' ? 'none' : 'safe')}
                  className="hugo-focus-ring w-full border px-3 py-2 text-sm"
                  style={{
                    backgroundColor: 'var(--hugo-fill-subtle)',
                    borderColor: 'var(--hugo-fill-border-strong)',
                    color: 'var(--hugo-ink-primary)',
                    borderRadius: 'var(--hugo-radius-md)',
                  }}
                >
                  <option value="safe">Safe (retry read-only failures)</option>
                  <option value="none">None</option>
                </select>
              </label>
            </div>

            <label className="block space-y-1 text-sm">
              <span className="block font-medium">Instruction</span>
              <textarea
                data-testid="routine-instruction-input"
                rows={3}
                placeholder="Summarize overnight leads, open approvals, and #ops highlights."
                value={instruction}
                onChange={(e) => setInstruction(e.target.value)}
                className="hugo-focus-ring w-full border p-2.5 text-sm"
                style={{
                  backgroundColor: 'var(--hugo-fill-subtle)',
                  borderColor: 'var(--hugo-fill-border-strong)',
                  color: 'var(--hugo-ink-primary)',
                  borderRadius: 'var(--hugo-radius-md)',
                }}
              />
            </label>

            <label className="inline-flex items-center gap-2 text-sm">
              <input
                type="checkbox"
                checked={rememberItems}
                onChange={(e) => setRememberItems(e.target.checked)}
              />
              <span>Remember processed items for 30 days (deduplicate repeats)</span>
            </label>

            {/* Triggers section */}
            <div className="space-y-2 border-t pt-3" style={{ borderColor: 'var(--hugo-fill-border)' }}>
              <div className="flex items-center justify-between gap-2">
                <h4 className="m-0 text-sm font-semibold">Triggers ({draftTriggers.length})</h4>
                <Button size="sm" variant="outline" data-testid="trigger-add" onClick={handleAddTrigger}>
                  Add trigger
                </Button>
              </div>

              <div className="space-y-2" data-testid="routine-triggers-editor">
                {draftTriggers.map((trg, idx) => (
                  <div
                    key={trg.localId}
                    data-testid="routine-trigger-row"
                    className="grid grid-cols-1 gap-2 border p-2.5 md:grid-cols-4"
                    style={{
                      backgroundColor: 'var(--hugo-surface-panel)',
                      borderColor: 'var(--hugo-fill-border)',
                      borderRadius: 'var(--hugo-radius-md)',
                    }}
                  >
                    <label className="space-y-1 text-xs">
                      <span>Kind</span>
                      <select
                        aria-label={`Trigger ${idx + 1} kind`}
                        value={trg.kind}
                        onChange={(e) => {
                          const nextKind = e.target.value as TriggerKind;
                          setDraftTriggers((prev) =>
                            prev.map((item) =>
                              item.localId === trg.localId ? { ...item, kind: nextKind } : item,
                            ),
                          );
                        }}
                        className="w-full border px-3.5 py-1.5 text-xs"
                        style={{
                          backgroundColor: 'var(--hugo-fill-subtle)',
                          borderColor: 'var(--hugo-fill-border-strong)',
                          color: 'var(--hugo-ink-primary)',
                          borderRadius: 'var(--hugo-radius-sm)',
                        }}
                      >
                        {TRIGGER_KINDS.map((k) => (
                          <option key={k} value={k}>
                            {k}
                          </option>
                        ))}
                      </select>
                    </label>

                    {trg.kind === 'schedule' ? (
                      <>
                        <label className="space-y-1 text-xs">
                          <span>Preset</span>
                          <select
                            aria-label={`Trigger ${idx + 1} preset`}
                            value={trg.preset}
                            onChange={(e) => {
                              const nextPreset = e.target.value as SchedulePreset;
                              setDraftTriggers((prev) =>
                                prev.map((item) =>
                                  item.localId === trg.localId
                                    ? {
                                        ...item,
                                        preset: nextPreset,
                                        cron:
                                          nextPreset === 'custom'
                                            ? item.cron
                                            : cronForPreset(nextPreset, item.hour, item.minute),
                                      }
                                    : item,
                                ),
                              );
                            }}
                            className="w-full border px-3.5 py-1.5 text-xs"
                            style={{
                              backgroundColor: 'var(--hugo-fill-subtle)',
                              borderColor: 'var(--hugo-fill-border-strong)',
                              color: 'var(--hugo-ink-primary)',
                              borderRadius: 'var(--hugo-radius-sm)',
                            }}
                          >
                            <option value="weekdays">Weekdays</option>
                            <option value="daily">Daily</option>
                            <option value="hourly">Hourly</option>
                            <option value="custom">Custom cron</option>
                          </select>
                        </label>

                        <label className="space-y-1 text-xs">
                          <span>Cron</span>
                          <Input
                            value={trg.cron}
                            aria-label={`Trigger ${idx + 1} cron`}
                            onChange={(e) => {
                              const val = e.target.value;
                              setDraftTriggers((prev) =>
                                prev.map((item) =>
                                  item.localId === trg.localId
                                    ? { ...item, cron: val, preset: 'custom' }
                                    : item,
                                ),
                              );
                            }}
                          />
                        </label>

                        <label className="space-y-1 text-xs">
                          <span>Timezone</span>
                          <Input
                            value={trg.tz}
                            aria-label={`Trigger ${idx + 1} timezone`}
                            onChange={(e) => {
                              const val = e.target.value;
                              setDraftTriggers((prev) =>
                                prev.map((item) =>
                                  item.localId === trg.localId ? { ...item, tz: val } : item,
                                ),
                              );
                            }}
                          />
                        </label>
                      </>
                    ) : (
                      <div className="md:col-span-3 flex items-center justify-between gap-2 text-xs">
                        <span style={{ color: 'var(--hugo-ink-secondary)' }}>
                          Trigger kind: <code>{trg.kind}</code>
                        </span>
                        {draftTriggers.length > 1 && (
                          <Button
                            size="sm"
                            variant="ghost"
                            onClick={() =>
                              setDraftTriggers((prev) =>
                                prev.filter((item) => item.localId !== trg.localId),
                              )
                            }
                          >
                            Remove
                          </Button>
                        )}
                      </div>
                    )}
                  </div>
                ))}
              </div>
              {scheduleValidationError !== null && (
                <div
                  role="alert"
                  data-testid="routine-schedule-error"
                  className="border px-3 py-2 text-xs"
                  style={{
                    backgroundColor: 'var(--hugo-status-error-surface)',
                    borderColor: 'var(--hugo-status-error)',
                    color: 'var(--hugo-status-error)',
                    borderRadius: 'var(--hugo-radius-sm)',
                  }}
                >
                  {scheduleValidationError}
                </div>
              )}
            </div>

            {/* CR-009 Multi-step DAG Builder */}
            {workflowMode === 'dag' && (
              <div
                data-testid="routine-dag-builder"
                className="space-y-3 border-t pt-3"
                style={{ borderColor: 'var(--hugo-fill-border)' }}
              >
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div>
                    <h4 className="m-0 text-sm font-semibold">DAG Steps ({draftSteps.length})</h4>
                    <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                      Independent steps fan out in parallel waves; dependent steps wait for upstream outputs.
                    </p>
                  </div>
                  <div className="flex items-center gap-2">
                    <Button
                      size="sm"
                      variant="outline"
                      data-testid="routine-step-add"
                      onClick={handleAddStep}
                    >
                      Add step
                    </Button>
                    <Button
                      size="sm"
                      variant="outline"
                      data-testid="routine-dag-preview"
                      onClick={() => setDagPreviewVisible((prev) => !prev)}
                    >
                      {dagPreviewVisible ? 'Hide wave preview' : 'Preview parallel waves'}
                    </Button>
                  </div>
                </div>

                <label className="block space-y-1 text-xs">
                  <span className="font-medium">Consolidated briefing template</span>
                  <Input
                    data-testid="routine-briefing-template-input"
                    value={briefingTemplate}
                    onChange={(e) => setBriefingTemplate(e.target.value)}
                  />
                </label>

                <div className="space-y-2">
                  {draftSteps.map((step, idx) => {
                    const otherSteps = draftSteps.filter((other) => other.localId !== step.localId);
                    return (
                      <div
                        key={step.localId}
                        data-testid={`routine-dag-step-node-${step.step_key}`}
                        className="space-y-2 border p-3"
                        style={{
                          backgroundColor: 'var(--hugo-surface-panel)',
                          borderColor: 'var(--hugo-fill-border)',
                          borderRadius: 'var(--hugo-radius-md)',
                        }}
                      >
                        <div className="grid grid-cols-1 gap-2 md:grid-cols-3">
                          <label className="space-y-1 text-xs">
                            <span>Step key</span>
                            <Input
                              aria-label={`Step ${idx + 1} key`}
                              value={step.step_key}
                              onChange={(e) => handleRenameStepKey(step.localId, e.target.value)}
                            />
                          </label>
                          <label className="space-y-1 text-xs">
                            <span>Title</span>
                            <Input
                              aria-label={`Step ${idx + 1} title`}
                              value={step.title}
                              onChange={(e) => {
                                const val = e.target.value;
                                setDraftSteps((prev) =>
                                  prev.map((s) =>
                                    s.localId === step.localId ? { ...s, title: val } : s,
                                  ),
                                );
                              }}
                            />
                          </label>
                          <label className="space-y-1 text-xs">
                            <span>On failure</span>
                            <select
                              aria-label={`Step ${idx + 1} failure mode`}
                              value={step.on_failure}
                              onChange={(e) => {
                                const val = e.target.value as StepFailureMode;
                                setDraftSteps((prev) =>
                                  prev.map((s) =>
                                    s.localId === step.localId ? { ...s, on_failure: val } : s,
                                  ),
                                );
                              }}
                              className="w-full border px-3.5 py-1.5 text-xs"
                              style={{
                                backgroundColor: 'var(--hugo-fill-subtle)',
                                borderColor: 'var(--hugo-fill-border-strong)',
                                color: 'var(--hugo-ink-primary)',
                                borderRadius: 'var(--hugo-radius-sm)',
                              }}
                            >
                              {FAILURE_MODES.map((m) => (
                                <option key={m} value={m}>
                                  {m}
                                </option>
                              ))}
                            </select>
                          </label>
                        </div>

                        <label className="block space-y-1 text-xs">
                          <span>Prompt / tool instruction</span>
                          <Input
                            aria-label={`Step ${idx + 1} prompt`}
                            value={step.prompt}
                            onChange={(e) => {
                              const val = e.target.value;
                              setDraftSteps((prev) =>
                                prev.map((s) =>
                                  s.localId === step.localId ? { ...s, prompt: val } : s,
                                ),
                              );
                            }}
                          />
                        </label>

                        <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                          <div className="flex flex-wrap items-center gap-2">
                            <span style={{ color: 'var(--hugo-ink-secondary)' }}>Depends on:</span>
                            {otherSteps.length === 0 ? (
                              <span style={{ color: 'var(--hugo-ink-muted)' }}>None (root wave)</span>
                            ) : (
                              otherSteps.map((dep) => {
                                const depKey = dep.step_key.trim();
                                const checked = step.depends_on_ids
                                  ? step.depends_on_ids.includes(dep.localId)
                                  : step.depends_on.some((k) => k.trim() === depKey && depKey !== '');
                                return (
                                  <label
                                    key={dep.localId}
                                    className="inline-flex items-center gap-1 border px-2 py-0.5"
                                    style={{
                                      borderColor: 'var(--hugo-fill-border)',
                                      borderRadius: 'var(--hugo-radius-sm)',
                                    }}
                                  >
                                    <input
                                      type="checkbox"
                                      data-testid="routine-step-depends"
                                      data-step-key={step.step_key.trim()}
                                      data-dep-key={depKey}
                                      checked={checked}
                                      onChange={() =>
                                        handleToggleStepDependency(step.localId, dep.localId)
                                      }
                                    />
                                    <code>{depKey || '(unnamed)'}</code>
                                  </label>
                                );
                              })
                            )}
                          </div>

                          <Button
                            size="sm"
                            variant="ghost"
                            onClick={() => handleRemoveStep(step.localId)}
                          >
                            Remove step
                          </Button>
                        </div>
                      </div>
                    );
                  })}
                </div>

                {dagValidationError !== null && (
                  <div
                    role="alert"
                    data-testid="routine-dag-cycle-error"
                    className="border px-3 py-2 text-xs"
                    style={{
                      backgroundColor: 'var(--hugo-status-error-surface)',
                      borderColor: 'var(--hugo-status-error)',
                      color: 'var(--hugo-status-error)',
                      borderRadius: 'var(--hugo-radius-sm)',
                    }}
                  >
                    {dagValidationError}
                  </div>
                )}

                {dagPreviewVisible && dagValidationError === null && (
                  <div
                    data-testid="routine-dag-waves"
                    className="space-y-2 border p-3"
                    style={{
                      backgroundColor: 'var(--hugo-surface-panel)',
                      borderColor: 'var(--hugo-fill-border-strong)',
                      borderRadius: 'var(--hugo-radius-md)',
                    }}
                  >
                    <div className="text-xs font-semibold">
                      Parallel execution waves ({dagPlan.waves.length} waves)
                    </div>
                    {dagPlan.waves.map((wave, waveIdx) => (
                      <div key={waveIdx} className="flex flex-wrap items-center gap-2 text-xs">
                        <StatusPill tone="info" label={`Wave ${waveIdx + 1}`} />
                        {wave.map((step) => (
                          <span
                            key={step.localId}
                            className="border px-3 py-1 font-mono"
                            style={{
                              borderColor: 'var(--hugo-fill-border)',
                              borderRadius: 'var(--hugo-radius-sm)',
                            }}
                          >
                            {step.step_key} ({step.title})
                          </span>
                        ))}
                      </div>
                    ))}
                  </div>
                )}
              </div>
            )}
          </CardContent>

          <CardFooter>
            <Button
              data-testid="routine-save"
              variant="primary"
              disabled={
                saving ||
                scheduleValidationError !== null ||
                (workflowMode === 'dag' && dagValidationError !== null)
              }
              onClick={() => void handleSaveRoutine()}
            >
              {saving ? 'Saving…' : 'Save routine'}
            </Button>
            <Button
              variant="ghost"
              disabled={saving}
              onClick={() => setEditorOpen(false)}
            >
              Cancel
            </Button>
          </CardFooter>
        </Card>
      )}

      <ScreenState
        state={screenState}
        emptyTitle="No routines configured for this bot yet"
        emptyDescription="Create a scheduled, webhook, or multi-step DAG routine to automate recurring work."
        errorMessage={primaryError instanceof Error ? primaryError.message : 'Unable to load routines.'}
        onRetry={handleRetryAll}
        retryTestId="routines-retry"
      >
        {screenState === 'offline' ? (
          <div
            data-testid="routines-offline-panel"
            className="flex flex-wrap items-center justify-between gap-3 border p-4 text-sm"
            style={{
              backgroundColor: 'var(--hugo-surface-card)',
              borderColor: 'var(--hugo-fill-border)',
              borderRadius: 'var(--hugo-radius-md)',
            }}
          >
            <span>
              {primaryError instanceof Error
                ? primaryError.message
                : 'Routines are temporarily unavailable while offline.'}
            </span>
            <Button
              size="sm"
              variant="outline"
              data-testid="routines-offline-retry"
              onClick={handleRetryAll}
            >
              Retry
            </Button>
          </div>
        ) : (
        <div className="grid grid-cols-1 gap-4 lg:grid-cols-12">
          {/* Routines list */}
          <div className="space-y-3 lg:col-span-5" data-testid="routines-list">
            {routines.map((routine) => {
              const isSelected = routine.id === effectiveRoutineId;
              const isPaused = routine.enabled === false;
              const nextFires = computeNextThreeFireTimes(routine);
              return (
                <Card
                  key={routine.id ?? routine.name}
                  data-testid="routine-card"
                  data-routine-id={routine.id}
                  style={{
                    borderColor: isSelected
                      ? 'var(--hugo-identity-teal)'
                      : 'var(--hugo-fill-border)',
                  }}
                >
                  <CardHeader>
                    <button
                      type="button"
                      onClick={() => {
                        if (routine.id) {
                          setSelectedRoutineId(routine.id);
                          setSelectedFireId('');
                        }
                      }}
                      className="hugo-focus-ring cursor-pointer border-0 bg-transparent p-0 text-left"
                    >
                      <CardTitle>
                        {routine.id ? (
                          <EntityLabel
                            id={routine.id}
                            displayName={routine.name}
                            fallbackLabel="Unnamed routine"
                            nested
                          />
                        ) : (
                          routine.name ?? 'Unnamed routine'
                        )}
                      </CardTitle>
                      <CardDescription>
                        {routine.instruction ?? 'No instruction specified.'}
                      </CardDescription>
                    </button>
                    <div className="flex flex-wrap items-center gap-1.5">
                      <StatusPill
                        tone={isPaused ? 'warn' : 'ok'}
                        label={isPaused ? 'Paused' : 'Active'}
                      />
                      <StatusPill
                        tone={routine.workflow_mode === 'dag' ? 'info' : 'idle'}
                        label={routine.workflow_mode === 'dag' ? 'DAG' : 'Single'}
                      />
                    </div>
                  </CardHeader>

                  <CardContent className="space-y-2">
                    <div data-testid="routine-next-fires" className="text-xs space-y-1">
                      <div className="font-medium" style={{ color: 'var(--hugo-ink-secondary)' }}>
                        Next 3 fire times
                      </div>
                      {nextFires.length === 0 ? (
                        <div style={{ color: 'var(--hugo-ink-muted)' }}>
                          No scheduled fires (event-triggered or past schedule)
                        </div>
                      ) : (
                        <ul className="m-0 list-disc pl-4 font-mono">
                          {nextFires.map((fireTime) => (
                            <li key={fireTime}>{fireTime}</li>
                          ))}
                        </ul>
                      )}
                    </div>
                  </CardContent>

                  <CardFooter>
                    <PermissionGate require={{ obj: 'routine', act: 'write' }}>
                      <Button
                        size="sm"
                        variant="outline"
                        data-testid={isSelected ? 'routine-pause' : `routine-pause-${routine.id}`}
                        disabled={updateMutation.isPending}
                        onClick={() => void handleTogglePause(routine)}
                      >
                        {isPaused ? 'Resume' : 'Pause'}
                      </Button>
                      <Button
                        size="sm"
                        variant="primary"
                        data-testid={isSelected ? 'routine-run-now' : `routine-run-now-${routine.id}`}
                        disabled={runNowMutation.isPending}
                        onClick={() => void handleRunNow(routine)}
                      >
                        {runNowMutation.isPending ? 'Running…' : 'Run now'}
                      </Button>
                      <Button
                        size="sm"
                        variant="danger"
                        data-testid={`routine-delete-${routine.id}`}
                        disabled={deleteMutation.isPending}
                        onClick={() => void handleDeleteRoutine(routine)}
                      >
                        Delete
                      </Button>
                    </PermissionGate>
                  </CardFooter>
                </Card>
              );
            })}
          </div>

          {/* Detail, Webhook & Run history */}
          <div className="space-y-4 lg:col-span-7">
            {activeRoutine && (
              <>
                <Card data-testid="routine-detail-card">
                  <CardHeader>
                    <div>
                      <CardTitle>{activeRoutine.name ?? 'Routine details'}</CardTitle>
                      <CardDescription>
                        Version {activeRoutine.version ?? 1} · Mode:{' '}
                        {activeRoutine.workflow_mode === 'dag' ? 'Multi-step DAG' : 'Single prompt'}
                      </CardDescription>
                    </div>
                    <StatusPill
                      tone={activeRoutine.enabled === false ? 'warn' : 'ok'}
                      label={activeRoutine.enabled === false ? 'Paused' : 'Active'}
                    />
                  </CardHeader>

                  <CardContent className="space-y-3">
                    <div className="text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
                      {activeRoutine.instruction}
                    </div>

                    {/* Webhook endpoint & one-time rotation */}
                    <div
                      data-testid="routine-webhook-panel"
                      data-webhook-state={webhookState}
                      className="space-y-2 border p-3"
                      style={{
                        backgroundColor: 'var(--hugo-surface-panel)',
                        borderColor: 'var(--hugo-fill-border)',
                        borderRadius: 'var(--hugo-radius-md)',
                      }}
                    >
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <div>
                          <div className="text-sm font-semibold">Webhook ingress</div>
                          <div className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                            {webhookLoading
                              ? 'Checking webhook endpoint availability…'
                              : webhookUnavailable
                                ? 'Webhook rotation not available yet.'
                                : webhookError
                                  ? webhookQuery.error instanceof Error
                                    ? webhookQuery.error.message
                                    : 'Unable to check webhook endpoint.'
                                  : webhookInfo
                                    ? `Endpoint: ${webhookInfo.url} (${webhookInfo.signatureHeader})`
                                    : 'Rotate to provision or refresh the HMAC-SHA256 webhook secret.'}
                          </div>
                        </div>
                        {webhookReadyForRotate && (
                          <PermissionGate require={{ obj: 'routine', act: 'write' }}>
                            <Button
                              size="sm"
                              variant="outline"
                              data-testid="webhook-rotate"
                              disabled={rotateWebhookMutation.isPending}
                              onClick={() => void handleRotateWebhook(activeRoutine)}
                            >
                              {rotateWebhookMutation.isPending ? 'Rotating…' : 'Rotate webhook secret'}
                            </Button>
                          </PermissionGate>
                        )}
                      </div>

                      {rotatedSecret && rotatedSecret.routineId === activeRoutine.id && (
                        <div
                          data-testid="webhook-secret-once"
                          role="status"
                          className="space-y-1 border p-2.5 text-xs"
                          style={{
                            backgroundColor: 'var(--hugo-status-warn-surface)',
                            borderColor: 'var(--hugo-status-warn)',
                            color: 'var(--hugo-ink-primary)',
                            borderRadius: 'var(--hugo-radius-sm)',
                          }}
                        >
                          <div className="font-semibold">
                            New webhook secret (shown once — copy now):
                          </div>
                          <code data-testid="webhook-secret-value" className="block break-all">
                            {rotatedSecret.secret}
                          </code>
                          <Button
                            size="sm"
                            variant="ghost"
                            data-testid="webhook-secret-dismiss"
                            onClick={() => setRotatedSecret(null)}
                          >
                            I have saved this secret
                          </Button>
                        </div>
                      )}
                    </div>
                  </CardContent>
                </Card>

                {/* Run history */}
                <Card data-testid="routine-runs-card">
                  <CardHeader>
                    <div>
                      <CardTitle>Run history</CardTitle>
                      <CardDescription>
                        Deterministic fire history and per-step DAG execution timelines.
                      </CardDescription>
                    </div>
                    {isDagRoutine && (
                      <Button
                        size="sm"
                        variant="outline"
                        data-testid="routine-briefing-open"
                        disabled={!stepRunsPage && stepRuns.length === 0}
                        onClick={() => setBriefingOpen(true)}
                      >
                        Open Morning Briefing
                      </Button>
                    )}
                  </CardHeader>

                  <CardContent className="space-y-3">
                    {runsQuery.isPending ? (
                      <ScreenState state="loading" />
                    ) : runsQuery.error ? (
                      <ScreenState
                        state={isOfflineApiError(runsQuery.error) ? 'offline' : 'error'}
                        errorMessage={
                          runsQuery.error instanceof Error
                            ? runsQuery.error.message
                            : 'Unable to load run history.'
                        }
                        onRetry={() => void runsQuery.refetch()}
                      />
                    ) : runs.length === 0 ? (
                      <ScreenState
                        state="empty"
                        emptyTitle="No routine runs yet"
                        emptyDescription="Trigger Run now or wait for the next scheduled fire."
                      />
                    ) : (
                      <ul className="m-0 list-none space-y-2 p-0" data-testid="routine-runs-list">
                        {runs.map((run) => {
                          const badge = runStatusMeta(run.status);
                          const fireKey = run.fire_id ?? run.id ?? '';
                          const active = fireKey !== '' && fireKey === effectiveFireId;
                          return (
                            <li
                              key={fireKey || run.created_at}
                              data-testid="routine-run-row"
                              className="flex flex-wrap items-center justify-between gap-2 border px-3 py-2 text-xs"
                              style={{
                                borderColor: active
                                  ? 'var(--hugo-identity-teal)'
                                  : 'var(--hugo-fill-border)',
                                backgroundColor: 'var(--hugo-surface-panel)',
                                borderRadius: 'var(--hugo-radius-md)',
                              }}
                            >
                              <button
                                type="button"
                                onClick={() => {
                                  if (run.fire_id) setSelectedFireId(run.fire_id);
                                }}
                                className="cursor-pointer border-0 bg-transparent p-0 text-left font-mono"
                                style={{ color: 'var(--hugo-ink-primary)' }}
                              >
                                fire: {run.fire_id ?? run.id ?? 'manual'} ·{' '}
                                {run.scheduled_at ?? run.created_at ?? 'now'}
                              </button>
                              <StatusPill tone={badge.tone} label={badge.label} />
                            </li>
                          );
                        })}
                      </ul>
                    )}

                    {/* Per-step DAG run timeline (CR-009 D-055) */}
                    {isDagRoutine && effectiveFireId && (
                      <div
                        data-testid="routine-dag-run-timeline"
                        className="space-y-2 border-t pt-3"
                        style={{ borderColor: 'var(--hugo-fill-border)' }}
                      >
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <h4 className="m-0 text-sm font-semibold">
                            DAG Step Timeline ({effectiveFireId})
                          </h4>
                          <div className="flex items-center gap-2 text-xs">
                            <StatusPill
                              tone={stepSummaryCounts.failed > 0 ? 'warn' : 'ok'}
                              label={
                                stepSummaryCounts.failed > 0
                                  ? `Partial failure: ${stepSummaryCounts.done} done, ${stepSummaryCounts.failed} failed`
                                  : `${stepSummaryCounts.done}/${stepSummaryCounts.total} steps done`
                              }
                            />
                          </div>
                        </div>

                        {runStepsQuery.isPending ? (
                          <ScreenState state="loading" />
                        ) : runStepsQuery.error ? (
                          <ScreenState
                            state="error"
                            errorMessage={
                              runStepsQuery.error instanceof Error
                                ? runStepsQuery.error.message
                                : 'Unable to load step timeline.'
                            }
                            onRetry={() => void runStepsQuery.refetch()}
                          />
                        ) : stepRuns.length === 0 ? (
                          <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                            No step executions recorded for this fire yet.
                          </p>
                        ) : (
                          <ul className="m-0 list-none space-y-2 p-0">
                            {stepRuns.map((stepRun) => {
                              const badge = stepRunStatusMeta(stepRun.status);
                              const key = stepRun.step_key ?? stepRun.step_id;
                              return (
                                <li
                                  key={stepRun.id}
                                  data-testid={`routine-dag-step-node-${key}`}
                                  className="flex flex-wrap items-start justify-between gap-2 border p-2.5 text-xs"
                                  style={{
                                    borderColor: 'var(--hugo-fill-border)',
                                    backgroundColor: 'var(--hugo-surface-panel)',
                                    borderRadius: 'var(--hugo-radius-sm)',
                                  }}
                                >
                                  <div className="space-y-0.5">
                                    <div className="font-medium">
                                      {stepRun.title ?? key}{' '}
                                      <code style={{ color: 'var(--hugo-ink-muted)' }}>({key})</code>
                                    </div>
                                    {stepRun.output_summary && (
                                      <div style={{ color: 'var(--hugo-ink-secondary)' }}>
                                        {stepRun.output_summary}
                                      </div>
                                    )}
                                    {stepRun.error_code && (
                                      <div style={{ color: 'var(--hugo-status-error)' }}>
                                        Error: {stepRun.error_code} (attempt {stepRun.attempt})
                                      </div>
                                    )}
                                  </div>
                                  <StatusPill tone={badge.tone} label={badge.label} />
                                </li>
                              );
                            })}
                          </ul>
                        )}
                      </div>
                    )}
                  </CardContent>
                </Card>
              </>
            )}
          </div>
        </div>
        )}
      </ScreenState>

      {/* Consolidated Morning Briefing Drawer (CR-009 D-055) */}
      <DialogRoot open={briefingOpen} onOpenChange={setBriefingOpen}>
        <DialogContent
          title="Consolidated Morning Briefing"
          description={`Template: ${stepRunsPage?.briefing_template ?? activeRoutine?.briefing_template ?? 'morning-executive-v1'}`}
          data-testid="routine-briefing-drawer"
        >
          <div className="space-y-3 text-sm">
            {stepSummaryCounts.failed > 0 && (
              <div
                className="border px-3 py-2 text-xs"
                style={{
                  backgroundColor: 'var(--hugo-status-warn-surface)',
                  borderColor: 'var(--hugo-status-warn)',
                  borderRadius: 'var(--hugo-radius-sm)',
                }}
              >
                Completed with partial failures ({stepSummaryCounts.failed} step failed; non-blocking steps continued).
              </div>
            )}

            {stepRunsPage?.briefing_url && (
              <div className="text-xs">
                Artifact:{' '}
                <code data-testid="routine-briefing-url">{stepRunsPage.briefing_url}</code>
              </div>
            )}

            <ul className="m-0 list-disc space-y-1 pl-5 text-xs">
              {stepRuns.map((sr) => (
                <li key={sr.id}>
                  <strong>{sr.title ?? sr.step_key}:</strong>{' '}
                  {sr.output_summary ?? (sr.error_code ? `Failed (${sr.error_code})` : sr.status)}
                </li>
              ))}
            </ul>

            <div className="flex justify-end pt-2">
              <Button variant="outline" size="sm" onClick={() => setBriefingOpen(false)}>
                Close
              </Button>
            </div>
          </div>
        </DialogContent>
      </DialogRoot>
    </section>
  );
}

export default RoutinesRoute;
