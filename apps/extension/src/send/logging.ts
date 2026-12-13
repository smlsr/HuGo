import {
  EXTENSION_BUILD_INFO,
  type ExtensionBuildInfo,
} from '../core/buildinfo.ts';

export type SendLogOutcome =
  | 'ok'
  | 'blocked_site'
  | 'unpaired'
  | 'offline'
  | 'permission_denied'
  | 'error';

export type SendKind = 'page' | 'selection' | 'link' | 'image' | 'screenshot';

export interface ExtSendLogEvent {
  readonly event: 'ext.ext_send';
  readonly action: string;
  readonly outcome: SendLogOutcome;
  readonly account_id: string;
  readonly bot_id: string;
  readonly run_id: string;
  readonly version: string;
  readonly commit: string;
  readonly send_kind?: SendKind;
  readonly transport?: 'native' | 'cloud' | 'unpaired';
  readonly status?: number;
  readonly error_code?: string;
}

export interface ExtSendLogger {
  emit(entry: ExtSendLogEvent): void;
}

export class ConsoleSendLogger implements ExtSendLogger {
  emit(entry: ExtSendLogEvent): void {
    // Structured event without tokens, secrets, passwords, message content, or email.
    if (typeof console !== 'undefined' && typeof console.info === 'function') {
      console.info(JSON.stringify(entry));
    }
  }
}

export class MemorySendLogger implements ExtSendLogger {
  readonly entries: ExtSendLogEvent[] = [];

  emit(entry: ExtSendLogEvent): void {
    this.entries.push(entry);
  }
}

export function createSendLogEvent(
  input: {
    readonly action: string;
    readonly outcome: SendLogOutcome;
    readonly account_id?: string;
    readonly bot_id?: string;
    readonly run_id?: string;
    readonly send_kind?: SendKind;
    readonly transport?: 'native' | 'cloud' | 'unpaired';
    readonly status?: number;
    readonly error_code?: string;
  },
  buildInfo: ExtensionBuildInfo = EXTENSION_BUILD_INFO,
): ExtSendLogEvent {
  return {
    event: 'ext.ext_send',
    action: input.action,
    outcome: input.outcome,
    account_id: input.account_id ?? '',
    bot_id: input.bot_id ?? '',
    run_id: input.run_id ?? '',
    version: buildInfo.version,
    commit: buildInfo.commit,
    ...(input.send_kind !== undefined ? { send_kind: input.send_kind } : {}),
    ...(input.transport !== undefined ? { transport: input.transport } : {}),
    ...(input.status !== undefined ? { status: input.status } : {}),
    ...(input.error_code !== undefined ? { error_code: input.error_code } : {}),
  };
}
