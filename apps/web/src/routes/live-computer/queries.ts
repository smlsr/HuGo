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

export function isSafeLiveViewUrl(raw: string | undefined): boolean {
  if (!raw) return false;
  const trimmed = raw.trim();
  if (trimmed === '') return false;
  if (trimmed.startsWith('/')) {
    return !trimmed.startsWith('//');
  }
  try {
    const parsed = new URL(trimmed);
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

export function buildComputerScreenWsUrl(computerId: string, canControl: boolean): string {
  const origin =
    typeof window !== 'undefined' && window.location?.origin
      ? window.location.origin
      : 'http://localhost';
  const wsOrigin = origin.replace(/^http:/i, 'ws:').replace(/^https:/i, 'wss:');
  const capability = canControl ? 'control' : 'view';
  return `${wsOrigin}/api/v1/computers/${encodeURIComponent(computerId)}/screen?capability=${capability}`;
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
