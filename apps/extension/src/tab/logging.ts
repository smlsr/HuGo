import {
  EXTENSION_BUILD_INFO,
  type ExtensionBuildInfo,
} from '../core/buildinfo.ts';

export type TabLogOutcome =
  | 'ok'
  | 'consent_granted'
  | 'consent_denied'
  | 'consent_revoked'
  | 'consent_required'
  | 'blocked_site'
  | 'banner_shown'
  | 'banner_cleared'
  | 'permission_denied'
  | 'error';

export interface ExtTabLogEvent {
  readonly event: 'ext.ext_tab';
  readonly action: string;
  readonly outcome: TabLogOutcome;
  readonly account_id: string;
  readonly bot_id: string;
  readonly run_id: string;
  readonly version: string;
  readonly commit: string;
  readonly error_code?: string;
}

export interface ExtTabLogger {
  emit(entry: ExtTabLogEvent): void;
}

export class ConsoleTabLogger implements ExtTabLogger {
  emit(entry: ExtTabLogEvent): void {
    // Structured event without tokens, secrets, typed values, page content, or unconsented URLs.
    if (typeof console !== 'undefined' && typeof console.info === 'function') {
      console.info(JSON.stringify(entry));
    }
  }
}

export class MemoryTabLogger implements ExtTabLogger {
  readonly entries: ExtTabLogEvent[] = [];

  emit(entry: ExtTabLogEvent): void {
    this.entries.push(entry);
  }
}

export function createTabLogEvent(
  input: {
    readonly action: string;
    readonly outcome: TabLogOutcome;
    readonly account_id?: string;
    readonly bot_id?: string;
    readonly run_id?: string;
    readonly error_code?: string;
  },
  buildInfo: ExtensionBuildInfo = EXTENSION_BUILD_INFO,
): ExtTabLogEvent {
  return {
    event: 'ext.ext_tab',
    action: input.action,
    outcome: input.outcome,
    account_id: input.account_id ?? '',
    bot_id: input.bot_id ?? '',
    run_id: input.run_id ?? '',
    version: buildInfo.version,
    commit: buildInfo.commit,
    ...(input.error_code !== undefined ? { error_code: input.error_code } : {}),
  };
}
