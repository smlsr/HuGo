import type { ApiClient, components } from '@hugo/api-client-ts';
import { createIdempotencyKey } from '../../app/api';
import type { ActionResponseLike } from '../../components/chat';

export type ActionErrorPayload = ActionResponseLike['error'];
export type ComputerRecord = components['schemas']['Computer'];
export type SignInRequestRecord = components['schemas']['SignInRequest'];
export type SignInTakeOverInput = components['schemas']['SignInTakeOverInput'];
export type SignInFinishInput = components['schemas']['SignInFinishInput'];
export type SignInCancelInput = components['schemas']['SignInCancelInput'];
export type RestartComputerBrowserRequest = components['schemas']['RestartComputerBrowserRequest'];
export type ComputerBrowserRestartResponse =
  components['schemas']['ComputerBrowserRestartResponse'];

export class LiveComputerApiError extends Error {
  readonly status: number;
  readonly code?: string;
  readonly offline: boolean;

  constructor(message: string, status: number, code?: string) {
    super(message);
    this.name = 'LiveComputerApiError';
    this.status = status;
    this.code = code;
    this.offline = status === 503 || code === 'bot_offline';
  }
}

export const liveComputerQueryKeys = {
  all: ['live-computer'] as const,
  computer: (computerId: string) => ['live-computer', 'computer', computerId] as const,
  signInRequests: (computerId: string) => ['live-computer', 'sign-in-requests', computerId] as const,
};

function asRecord(value: unknown): Record<string, unknown> | null {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : null;
}

function readString(record: Record<string, unknown> | null, key: string): string | undefined {
  if (!record) return undefined;
  const val = record[key];
  return typeof val === 'string' && val.trim() !== '' ? val.trim() : undefined;
}

function parseProblem(error: unknown, fallback: string): { message: string; code?: string } {
  const rec = asRecord(error);
  return {
    message:
      readString(rec, 'detail') ??
      readString(rec, 'message') ??
      readString(rec, 'title') ??
      fallback,
    code: readString(rec, 'code'),
  };
}

export function backendKindLabel(kind: SignInRequestRecord['backend_kind']): string {
  switch (kind) {
    case 'browserbase-mcp':
      return 'Browserbase';
    case 'kernel-mcp':
      return 'Kernel';
    case 'custom-mcp-browser':
      return 'Custom MCP Browser';
    case 'playwright-mcp':
      return 'Playwright MCP';
    case 'playwright-persistent-mcp':
      return 'Playwright Persistent';
    case 'chrome-devtools-mcp':
      return 'Chrome DevTools';
    case 'box-chromedp':
      return 'Companion Chrome';
    case undefined:
      return 'Managed Cloud Browser';
    default: {
      const _exhaustive: never = kind;
      return _exhaustive;
    }
  }
}

function currentWindowOrigin(): string {
  return typeof window !== 'undefined' && window.location?.origin
    ? window.location.origin
    : 'http://localhost';
}

export function isSafeLiveViewUrl(raw: string | undefined): boolean {
  if (!raw) return false;
  const trimmed = raw.trim();
  if (trimmed === '') return false;
  if (trimmed.startsWith('//')) {
    return false;
  }
  const baseOrigin = currentWindowOrigin();
  if (trimmed.startsWith('/')) {
    try {
      const parsed = new URL(trimmed, baseOrigin);
      if (parsed.origin !== baseOrigin) return false;
      if (parsed.username !== '' || parsed.password !== '') return false;
      return parsed.protocol === 'https:' || parsed.protocol === 'http:';
    } catch {
      return false;
    }
  }
  try {
    const parsed = new URL(trimmed);
    if (parsed.username !== '' || parsed.password !== '') {
      return false;
    }
    if (parsed.protocol === 'https:') {
      return true;
    }
    if (
      parsed.protocol === 'http:' &&
      (parsed.hostname === 'localhost' || parsed.hostname === '127.0.0.1')
    ) {
      return true;
    }
    return false;
  } catch {
    return false;
  }
}

/**
 * Returns the iframe `sandbox` attribute for a validated Live View URL.
 * Same-origin URLs (such as local `/fake/...` or matching `window.location.origin`)
 * MUST omit `allow-same-origin` so the framed page cannot escape its sandbox via
 * `window.parent`; cross-origin managed browser providers keep `allow-same-origin`.
 */
export function resolveLiveViewSandbox(raw: string): string {
  const baseOrigin = currentWindowOrigin();
  try {
    const parsed = new URL(raw.trim(), baseOrigin);
    if (parsed.origin === baseOrigin) {
      return 'allow-scripts allow-forms';
    }
  } catch {
    return 'allow-scripts allow-forms';
  }
  return 'allow-scripts allow-forms allow-same-origin';
}

export function isComputerControllableState(state: string | undefined): boolean {
  return !state || state.trim() === '' || state === 'running';
}

export function buildComputerScreenWsUrl(computerId: string): string {
  const origin =
    typeof window !== 'undefined' && window.location?.origin
      ? window.location.origin
      : 'http://localhost';
  const wsOrigin = origin.replace(/^http:/i, 'ws:').replace(/^https:/i, 'wss:');
  // Always open in view capability so viewing never preempts the bot lease;
  // human takeover is explicitly upgraded via `{"type":"takeover","force":false}`.
  return `${wsOrigin}/api/v1/computers/${encodeURIComponent(computerId)}/screen?capability=view`;
}

export function mouseButtonName(button: number): 'left' | 'middle' | 'right' {
  switch (button) {
    case 1:
      return 'middle';
    case 2:
      return 'right';
    default:
      return 'left';
  }
}

export function normalizeWheelNotches(delta: number): number {
  if (!Number.isFinite(delta) || delta === 0) return 0;
  return Math.sign(delta) * Math.min(20, Math.max(1, Math.round(Math.abs(delta) / 100)));
}

const DOM_KEY_TO_X_KEYSYM: Readonly<Record<string, string>> = {
  Enter: 'Return',
  Backspace: 'BackSpace',
  ArrowLeft: 'Left',
  ArrowRight: 'Right',
  ArrowUp: 'Up',
  ArrowDown: 'Down',
  PageUp: 'Prior',
  PageDown: 'Next',
  Escape: 'Escape',
  Tab: 'Tab',
  Delete: 'Delete',
  Home: 'Home',
  End: 'End',
  Insert: 'Insert',
  Shift: 'Shift_L',
  Control: 'Control_L',
  Alt: 'Alt_L',
  Meta: 'Super_L',
  CapsLock: 'Caps_Lock',
  ' ': 'space',
};

const VALID_KEYSYM_RE = /^[A-Za-z0-9_+]{1,64}$/;

export function isPrintableSingleChar(key: string): boolean {
  return key.length === 1 && key.charCodeAt(0) >= 0x20 && key.charCodeAt(0) !== 0x7f;
}

export function mapDomKeyToXKeysym(key: string): string | null {
  const mapped = DOM_KEY_TO_X_KEYSYM[key] ?? key;
  return VALID_KEYSYM_RE.test(mapped) ? mapped : null;
}

export function buildScreenModifiers(event: {
  ctrlKey: boolean;
  shiftKey: boolean;
  altKey: boolean;
  metaKey: boolean;
}): string[] {
  const mods: string[] = [];
  if (event.ctrlKey) mods.push('ctrl');
  if (event.shiftKey) mods.push('shift');
  if (event.altKey) mods.push('alt');
  if (event.metaKey) mods.push('meta');
  return mods;
}

export async function fetchComputer(
  api: ApiClient,
  computerId: string,
  signal?: AbortSignal,
): Promise<ComputerRecord | null> {
  const { data, error, response } = await api.GET('/api/v1/computers/{computerId}', {
    params: { path: { computerId } },
    signal,
  });
  if (response.status === 404) {
    return null;
  }
  if (!response.ok || !data) {
    const parsed = parseProblem(error, `Unable to load computer (HTTP ${response.status}).`);
    throw new LiveComputerApiError(parsed.message, response.status, parsed.code);
  }
  return data;
}

export async function fetchComputerSignInRequests(
  api: ApiClient,
  computerId: string,
  signal?: AbortSignal,
): Promise<SignInRequestRecord[]> {
  const { data, error, response } = await api.GET('/api/v1/sign-in-requests', {
    params: { query: { computer_id: computerId, limit: 25 } },
    signal,
  });
  if (response.status === 403 || response.status === 404) {
    return [];
  }
  if (!response.ok || !data) {
    const parsed = parseProblem(
      error,
      `Unable to load sign-in requests (HTTP ${response.status}).`,
    );
    throw new LiveComputerApiError(parsed.message, response.status, parsed.code);
  }
  return (data.items ?? []).filter(
    (req) => req.status === 'pending' || req.status === 'taken_over' || req.status === undefined,
  );
}

function toActionError(error: unknown): ActionErrorPayload {
  if (typeof error === 'string') return error;
  const rec = asRecord(error);
  if (!rec) return undefined;
  return rec as Partial<components['schemas']['Problem']>;
}

export async function restartComputerBrowserAction(
  api: ApiClient,
  computerId: string,
  body: RestartComputerBrowserRequest = {},
): Promise<{
  response: { status: number };
  data?: ComputerBrowserRestartResponse;
  error?: ActionErrorPayload;
}> {
  const res = await api.POST('/api/v1/computers/{computerId}/restart-browser', {
    params: {
      path: { computerId },
      header: {
        'Idempotency-Key': createIdempotencyKey('browser-restart'),
      },
    },
    body,
  });
  return {
    response: { status: res.response.status },
    data: res.data,
    error: toActionError(res.error),
  };
}

export async function takeOverSignInAction(
  api: ApiClient,
  requestId: string,
  body: SignInTakeOverInput = {},
): Promise<{
  response: { status: number };
  data?: SignInRequestRecord;
  error?: ActionErrorPayload;
}> {
  const res = await api.POST('/api/v1/sign-in-requests/{requestId}/take-over', {
    params: {
      path: { requestId },
      header: {
        'Idempotency-Key': createIdempotencyKey('signin-takeover'),
      },
    },
    body,
  });
  return {
    response: { status: res.response.status },
    data: res.data,
    error: toActionError(res.error),
  };
}

export async function finishSignInAction(
  api: ApiClient,
  requestId: string,
  body: SignInFinishInput = {},
): Promise<{
  response: { status: number };
  data?: SignInRequestRecord;
  error?: ActionErrorPayload;
  queued: boolean;
}> {
  const res = await api.POST('/api/v1/sign-in-requests/{requestId}/finish', {
    params: {
      path: { requestId },
      header: {
        'Idempotency-Key': createIdempotencyKey('signin-finish'),
      },
    },
    body,
  });
  return {
    response: { status: res.response.status },
    data: res.data,
    error: toActionError(res.error),
    queued: res.response.status === 202,
  };
}

export async function cancelSignInAction(
  api: ApiClient,
  requestId: string,
  body: SignInCancelInput = {},
): Promise<{
  response: { status: number };
  data?: SignInRequestRecord;
  error?: ActionErrorPayload;
  queued: boolean;
}> {
  const res = await api.POST('/api/v1/sign-in-requests/{requestId}/cancel', {
    params: {
      path: { requestId },
      header: {
        'Idempotency-Key': createIdempotencyKey('signin-cancel'),
      },
    },
    body,
  });
  return {
    response: { status: res.response.status },
    data: res.data,
    error: toActionError(res.error),
    queued: res.response.status === 202,
  };
}
