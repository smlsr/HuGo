import type { ApiClient, ApprovalAnsweredData, ApprovalRequestedData, components } from '@hugo/api-client-ts';
import { createIdempotencyKey } from '../../app/api';
import type { ActionResponseLike } from '../../components/chat';

export type ApprovalRecord = components['schemas']['Approval'];
export type ApprovalAnswer = ApprovalAnsweredData['answer'];
export type BotRecord = components['schemas']['Bot'];
export type ApprovalStatusFilter = 'open' | 'answered' | 'all';
export type ActionErrorPayload = ActionResponseLike['error'];

export class InboxApiError extends Error {
  readonly status: number;
  readonly code?: string;
  readonly offline: boolean;

  constructor(message: string, status: number, code?: string) {
    super(message);
    this.name = 'InboxApiError';
    this.status = status;
    this.code = code;
    this.offline = status === 503 || code === 'bot_offline';
  }
}

export const approvalsInboxQueryKeys = {
  all: ['approvals-inbox'] as const,
  list: (status: ApprovalStatusFilter) => ['approvals-inbox', 'list', status] as const,
  bots: ['approvals-inbox', 'bots'] as const,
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

export function extractApprovalBotId(approval: ApprovalRecord): string {
  const detail = asRecord(approval.detail);
  return readString(detail, 'bot_id') ?? readString(detail, 'botId') ?? 'unassigned';
}

export function extractApprovalConversationId(approval: ApprovalRecord): string | undefined {
  const detail = asRecord(approval.detail);
  return readString(detail, 'conversation_id') ?? readString(detail, 'conversationId');
}

export function extractApprovalTool(approval: ApprovalRecord): string {
  const detail = asRecord(approval.detail);
  return readString(detail, 'tool') ?? approval.kind ?? 'action';
}

export function approvalActionSignature(approval: ApprovalRecord): string {
  return `${approval.kind ?? 'change'}::${extractApprovalTool(approval)}`;
}

function toActionError(error: unknown): ActionErrorPayload {
  if (typeof error === 'string') return error;
  const rec = asRecord(error);
  if (!rec) return undefined;
  return rec as Partial<components['schemas']['Problem']>;
}

function normalizeApprovalKind(kind: string | undefined): ApprovalRequestedData['kind'] {
  switch (kind) {
    case 'read':
    case 'change':
    case 'send':
    case 'publish':
    case 'delete':
    case 'share':
    case 'pay':
    case 'credential_change':
    case 'account_setting':
    case 'exec':
      return kind;
    default:
      return 'change';
  }
}

export function toApprovalCardData(approval: ApprovalRecord): ApprovalRequestedData {
  return {
    id: approval.id ?? '',
    kind: normalizeApprovalKind(approval.kind),
    summary: approval.summary ?? 'Approval required',
    detail: asRecord(approval.detail) ?? undefined,
  };
}

export async function fetchApprovalsInbox(
  api: ApiClient,
  status: ApprovalStatusFilter,
  signal?: AbortSignal,
): Promise<ApprovalRecord[]> {
  const query =
    status === 'all'
      ? { limit: 100 }
      : { status, limit: 100 };

  const { data, error, response } = await api.GET('/api/v1/approvals', {
    params: { query },
    signal,
  });

  if (!response.ok || !data) {
    const parsed = parseProblem(error, `Unable to load approvals inbox (HTTP ${response.status}).`);
    throw new InboxApiError(parsed.message, response.status, parsed.code);
  }
  return data.items ?? [];
}

export async function fetchInboxBots(
  api: ApiClient,
  signal?: AbortSignal,
): Promise<BotRecord[]> {
  const { data, response } = await api.GET('/api/v1/bots', {
    params: { query: { limit: 100 } },
    signal,
  });
  if (!response.ok || !data) {
    return [];
  }
  return data.items ?? [];
}

export async function answerInboxApproval(
  api: ApiClient,
  approvalId: string,
  answer: ApprovalAnswer,
  note?: string,
): Promise<{
  response: { status: number };
  data?: ApprovalRecord;
  error?: ActionErrorPayload;
  queued: boolean;
}> {
  const body: Record<string, unknown> = note ? { answer, note } : { answer };
  const result = await api.POST('/api/v1/approvals/{approvalId}/answer', {
    params: {
      path: { approvalId },
      header: {
        'Idempotency-Key': createIdempotencyKey('inbox-answer'),
      },
    },
    body,
  });
  return {
    response: { status: result.response.status },
    data: result.data,
    error: toActionError(result.error),
    queued: result.response.status === 202,
  };
}
