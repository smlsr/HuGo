import { EXTENSION_BUILD_INFO, type ExtensionBuildInfo } from './buildinfo.ts';

export type ExtensionLogOutcome =
  | 'ok'
  | 'connected_native'
  | 'connected_cloud'
  | 'unpaired'
  | 'offline'
  | 'permission_denied'
  | 'pair_started'
  | 'pair_resumed'
  | 'pair_pending'
  | 'pair_linked'
  | 'pair_expired'
  | 'pair_refused'
  | 'pair_cleared'
  | 'error';

export interface ExtensionLogEvent {
  readonly event: 'ext.ext_shell';
  readonly action: string;
  readonly outcome: ExtensionLogOutcome;
  readonly account_id: string;
  readonly bot_id: string;
  readonly run_id: string;
  readonly version: string;
  readonly commit: string;
  readonly transport?: 'native' | 'cloud' | 'unpaired';
  readonly status?: number;
  readonly error_code?: string;
}

export interface ExtensionLogger {
  emit(entry: ExtensionLogEvent): void;
}

export class ConsoleExtensionLogger implements ExtensionLogger {
  emit(entry: ExtensionLogEvent): void {
    // Emit structured JSON without tokens, secrets, device codes, emails, or content.
    if (typeof console !== 'undefined' && typeof console.info === 'function') {
      console.info(JSON.stringify(entry));
    }
  }
}

export class MemoryExtensionLogger implements ExtensionLogger {
  readonly entries: ExtensionLogEvent[] = [];

  emit(entry: ExtensionLogEvent): void {
    this.entries.push(entry);
  }
}

export function createShellLogEvent(
  input: {
    readonly action: string;
    readonly outcome: ExtensionLogOutcome;
    readonly account_id?: string;
    readonly bot_id?: string;
    readonly run_id?: string;
    readonly transport?: 'native' | 'cloud' | 'unpaired';
    readonly status?: number;
    readonly error_code?: string;
  },
  buildInfo: ExtensionBuildInfo = EXTENSION_BUILD_INFO,
): ExtensionLogEvent {
  return {
    event: 'ext.ext_shell',
    action: input.action,
    outcome: input.outcome,
    account_id: input.account_id ?? '',
    bot_id: input.bot_id ?? '',
    run_id: input.run_id ?? '',
    version: buildInfo.version,
    commit: buildInfo.commit,
    ...(input.transport !== undefined ? { transport: input.transport } : {}),
    ...(input.status !== undefined ? { status: input.status } : {}),
    ...(input.error_code !== undefined ? { error_code: input.error_code } : {}),
  };
}
