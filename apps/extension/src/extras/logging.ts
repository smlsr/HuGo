import { EXTENSION_BUILD_INFO } from '../core/buildinfo.ts';

export type ExtrasLogOutcome =
  | 'teach_started'
  | 'teach_stopped'
  | 'teach_timeout'
  | 'teach_draft_saved'
  | 'teach_skill_run'
  | 'teach_blocked'
  | 'oauth_started'
  | 'oauth_connected'
  | 'oauth_cancelled'
  | 'oauth_failed'
  | 'rule_matched'
  | 'rule_blocked'
  | 'rule_saved'
  | 'watch_created'
  | 'watch_blocked'
  | 'error';

export interface ExtrasLogEntry {
  ts: string;
  level: 'info' | 'warn' | 'error';
  msg: 'ext.ext_extras';
  service: 'extension';
  version: string;
  commit: string;
  trace_id: string;
  span_id: string;
  account_id: string;
  bot_id: string;
  run_id: string;
  outcome: ExtrasLogOutcome;
  action?: string;
  error_code?: string;
}

export type ExtrasLogSink = (entry: ExtrasLogEntry) => void;

function randomHex(bytes: number): string {
  const buf = new Uint8Array(bytes);
  if (typeof crypto !== 'undefined' && typeof crypto.getRandomValues === 'function') {
    crypto.getRandomValues(buf);
  } else {
    for (let i = 0; i < bytes; i++) {
      buf[i] = Math.floor(Math.random() * 256);
    }
  }
  return Array.from(buf, (b) => b.toString(16).padStart(2, '0')).join('');
}

const defaultSink: ExtrasLogSink = (entry) => {
  if (entry.level === 'error') {
    console.error(JSON.stringify(entry));
  } else if (entry.level === 'warn') {
    console.warn(JSON.stringify(entry));
  } else {
    console.info(JSON.stringify(entry));
  }
};

/**
 * Emits a structured `ext.ext_extras` log event carrying zero secrets,
 * tokens, authorization codes, passwords, or typed field values.
 */
export function logExtrasEvent(
  params: {
    outcome: ExtrasLogOutcome;
    level?: 'info' | 'warn' | 'error';
    accountId?: string;
    botId?: string;
    runId?: string;
    action?: string;
    errorCode?: string;
    traceId?: string;
    spanId?: string;
  },
  sink: ExtrasLogSink = defaultSink,
): ExtrasLogEntry {
  const entry: ExtrasLogEntry = {
    ts: new Date().toISOString(),
    level: params.level ?? (params.outcome === 'error' || params.outcome === 'oauth_failed' ? 'error' : 'info'),
    msg: 'ext.ext_extras',
    service: 'extension',
    version: EXTENSION_BUILD_INFO.version,
    commit: EXTENSION_BUILD_INFO.commit,
    trace_id: params.traceId ?? randomHex(16),
    span_id: params.spanId ?? randomHex(8),
    account_id: params.accountId ?? '',
    bot_id: params.botId ?? '',
    run_id: params.runId ?? '',
    outcome: params.outcome,
    ...(params.action ? { action: params.action } : {}),
    ...(params.errorCode ? { error_code: params.errorCode } : {}),
  };
  sink(entry);
  return entry;
}
