import type {
  ApiClient,
  ApprovalAnsweredData,
  ApprovalRequestedData,
  QuestionAskedData,
  components,
} from '@hugo/api-client-ts';
import { createIdempotencyKey } from '../../app/api';
import type { ActionResponseLike } from '../../components/chat';

export type ApprovalRecord = components['schemas']['Approval'];
export type ApprovalAnswer = ApprovalAnsweredData['answer'];
export type ActionErrorPayload = ActionResponseLike['error'];
export type SignInRequestRecord = components['schemas']['SignInRequest'];
export type SignInMFACodeInput = components['schemas']['SignInMFACodeInput'];
export type SignInMFACodeResult = components['schemas']['SignInMFACodeResult'];
export type DiscoveredIntegrationRecord = components['schemas']['DiscoveredIntegration'];
export type IntegrationDecisionRequest = components['schemas']['IntegrationDecisionRequest'];
export type IntegrationDecisionResponse = components['schemas']['IntegrationDecisionResponse'];

export interface ExtractedQuestionItem {
  approvalId: string;
  status: string;
  answer?: string;
  answeredBy?: string;
  question: QuestionAskedData;
}

export class ApiQueryError extends Error {
  readonly status: number;
  readonly code?: string;
  readonly offline: boolean;

  constructor(message: string, status: number, code?: string) {
    super(message);
    this.name = 'ApiQueryError';
    this.status = status;
    this.code = code;
    this.offline = status === 503 || code === 'bot_offline';
  }
}

export const approvalCardsQueryKeys = {
  all: ['approval-cards'] as const,
  conversation: (botId: string, conversationId: string, approvalId?: string) =>
    ['approval-cards', botId, conversationId, approvalId ?? 'all'] as const,
  signInRequests: (botId: string) => ['approval-cards', 'sign-in-requests', botId] as const,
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
  const message =
    readString(rec, 'detail') ??
    readString(rec, 'message') ??
    readString(rec, 'title') ??
    fallback;
  const code = readString(rec, 'code');
  return { message, code };
}

export function extractApprovalDetail(approval: ApprovalRecord): Record<string, unknown> | null {
  return asRecord(approval.detail);
}

export function approvalBotId(approval: ApprovalRecord): string | undefined {
  const detail = extractApprovalDetail(approval);
  return readString(detail, 'bot_id') ?? readString(detail, 'botId');
}

export function approvalConversationId(approval: ApprovalRecord): string | undefined {
  const detail = extractApprovalDetail(approval);
  return readString(detail, 'conversation_id') ?? readString(detail, 'conversationId');
}

export function isRoutineBatchApproval(approval: ApprovalRecord): boolean {
  const detail = extractApprovalDetail(approval);
  if (!detail) return false;
  return (
    readString(detail, 'origin') === 'routine' ||
    readString(detail, 'routine_id') !== undefined ||
    readString(detail, 'batch_id') !== undefined
  );
}

export function extractRoutineBatchName(approvals: readonly ApprovalRecord[]): string {
  for (const item of approvals) {
    const detail = extractApprovalDetail(item);
    const name =
      readString(detail, 'routine_name') ??
      readString(detail, 'batch_title') ??
      readString(detail, 'routine_id');
    if (name) return name;
  }
  return 'Scheduled routine wave';
}

export function extractDiscoveredIntegrations(
  approvals: readonly ApprovalRecord[],
): DiscoveredIntegrationRecord[] {
  const out: DiscoveredIntegrationRecord[] = [];
  const seen = new Set<string>();
  for (const item of approvals) {
    const detail = extractApprovalDetail(item);
    const raw = asRecord(detail?.discovered_integration);
    if (!raw) continue;
    const id = readString(raw, 'id');
    const domain = readString(raw, 'domain');
    const connectorKind = readString(raw, 'connector_kind') ?? 'mcp';
    const trustTier = readString(raw, 'trust_tier') ?? 'untrusted';
    const statusRaw = readString(raw, 'status') ?? 'discovered';
    if (!id || !domain || seen.has(id)) continue;
    seen.add(id);
    const status: DiscoveredIntegrationRecord['status'] =
      statusRaw === 'approved' || statusRaw === 'denied' || statusRaw === 'installed'
        ? statusRaw
        : 'discovered';
    out.push({
      id,
      bot_id: readString(raw, 'bot_id') ?? approvalBotId(item),
      domain,
      connector_kind: connectorKind,
      endpoint_url: readString(raw, 'endpoint_url'),
      trust_tier: trustTier,
      discovery_source: readString(raw, 'discovery_source'),
      status,
    });
  }
  return out;
}

export function isQuestionApproval(approval: ApprovalRecord): boolean {
  const detail = extractApprovalDetail(approval);
  return asRecord(detail?.question) !== null;
}

export function extractQuestionsFromApprovals(
  approvals: readonly ApprovalRecord[],
): ExtractedQuestionItem[] {
  const out: ExtractedQuestionItem[] = [];
  for (const item of approvals) {
    const detail = extractApprovalDetail(item);
    const raw = asRecord(detail?.question);
    if (!raw) continue;
    const approvalId = item.id ?? '';
    const questionId = readString(raw, 'id') ?? approvalId;
    if (!approvalId || !questionId) continue;
    const kindRaw = readString(raw, 'kind');
    const kind: QuestionAskedData['kind'] =
      kindRaw === 'request_secret' || kindRaw === 'signin' ? kindRaw : 'ask_user';
    const choicesRaw = raw.choices;
    const choices = Array.isArray(choicesRaw)
      ? choicesRaw.filter((c): c is string => typeof c === 'string')
      : undefined;
    out.push({
      approvalId,
      status: item.status ?? 'open',
      answer: item.answer,
      answeredBy: item.answered_by,
      question: {
        id: questionId,
        kind,
        prompt: readString(raw, 'prompt') ?? item.summary,
        choices,
      },
    });
  }
  return out;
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

export function toApprovalRequestedData(approval: ApprovalRecord): ApprovalRequestedData {
  return {
    id: approval.id ?? '',
    kind: normalizeApprovalKind(approval.kind),
    summary: approval.summary ?? 'Action requires approval',
    detail: extractApprovalDetail(approval) ?? undefined,
  };
}

export async function fetchConversationApprovals(
  api: ApiClient,
  params: {
    botId: string;
    conversationId: string;
    approvalId?: string;
    signal?: AbortSignal;
  },
): Promise<ApprovalRecord[]> {
  if (params.approvalId) {
    const { data, error, response } = await api.GET('/api/v1/approvals/{approvalId}', {
      params: { path: { approvalId: params.approvalId } },
      signal: params.signal,
    });
    if (response.status === 404) {
      return [];
    }
    if (!response.ok || !data) {
      const parsed = parseProblem(error, `Failed to load approval (HTTP ${response.status}).`);
      throw new ApiQueryError(parsed.message, response.status, parsed.code);
    }
    return [data];
  }

  const { data, error, response } = await api.GET('/api/v1/approvals', {
    params: { query: { limit: 100 } },
    signal: params.signal,
  });
  if (!response.ok || !data) {
    const parsed = parseProblem(error, `Failed to load approvals (HTTP ${response.status}).`);
    throw new ApiQueryError(parsed.message, response.status, parsed.code);
  }

  const items = data.items ?? [];
  return items.filter(
    (item) => approvalConversationId(item) === params.conversationId,
  );
}

export async function fetchBotSignInRequests(
  api: ApiClient,
  botId: string,
  signal?: AbortSignal,
): Promise<SignInRequestRecord[]> {
  const { data, error, response } = await api.GET('/api/v1/sign-in-requests', {
    params: { query: { bot_id: botId, limit: 25 } },
    signal,
  });
  if (response.status === 403 || response.status === 404) {
    return [];
  }
  if (!response.ok || !data) {
    const parsed = parseProblem(
      error,
      `Failed to load sign-in requests (HTTP ${response.status}).`,
    );
    throw new ApiQueryError(parsed.message, response.status, parsed.code);
  }
  return (data.items ?? []).filter(
    (req) => req.status === 'pending' || req.status === 'taken_over' || req.status === undefined,
  );
}

export interface ApprovalAnswerOutcome {
  response: { status: number };
  data?: ApprovalRecord;
  error?: ActionErrorPayload;
  queued: boolean;
}

function truncateUtf8Bytes(input: string, maxBytes: number): string {
  const trimmed = input.trim();
  const encoder = new TextEncoder();
  if (encoder.encode(trimmed).length <= maxBytes) {
    return trimmed;
  }
  let out = '';
  let used = 0;
  for (const ch of trimmed) {
    const chLen = encoder.encode(ch).length;
    if (used + chLen > maxBytes) break;
    out += ch;
    used += chLen;
  }
  return out.trim();
}

export async function answerApprovalRequest(
  api: ApiClient,
  approvalId: string,
  answer: ApprovalAnswer,
  note?: string,
): Promise<ApprovalAnswerOutcome> {
  const safeNote = note ? truncateUtf8Bytes(note, 1000) : '';
  const body: Record<string, unknown> = safeNote ? { answer, note: safeNote } : { answer };
  const result = await api.POST('/api/v1/approvals/{approvalId}/answer', {
    params: {
      path: { approvalId },
      header: {
        'Idempotency-Key': createIdempotencyKey('approval-answer'),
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

export async function submitMfaCodeRequest(
  api: ApiClient,
  requestId: string,
  input: SignInMFACodeInput,
): Promise<{
  status: number;
  data?: SignInMFACodeResult;
  error?: ActionErrorPayload;
}> {
  const result = await api.POST('/api/v1/sign-in-requests/{requestId}/mfa-code', {
    params: {
      path: { requestId },
      header: {
        'Idempotency-Key': createIdempotencyKey('signin-mfa'),
      },
    },
    body: input,
  });
  return {
    status: result.response.status,
    data: result.data,
    error: toActionError(result.error),
  };
}

export async function takeOverSignInRequest(
  api: ApiClient,
  requestId: string,
): Promise<{
  status: number;
  data?: SignInRequestRecord;
  error?: ActionErrorPayload;
}> {
  const result = await api.POST('/api/v1/sign-in-requests/{requestId}/take-over', {
    params: {
      path: { requestId },
      header: {
        'Idempotency-Key': createIdempotencyKey('signin-takeover'),
      },
    },
    body: {},
  });
  return {
    status: result.response.status,
    data: result.data,
    error: toActionError(result.error),
  };
}

export async function decideDiscoveredIntegrationRequest(
  api: ApiClient,
  integrationId: string,
  input: IntegrationDecisionRequest,
): Promise<{
  status: number;
  data?: IntegrationDecisionResponse;
  error?: ActionErrorPayload;
}> {
  const result = await api.POST('/api/v1/integrations/discover/{id}:decide', {
    params: {
      path: { id: integrationId },
      header: {
        'Idempotency-Key': createIdempotencyKey('integration-decide'),
      },
    },
    body: input,
  });
  return {
    status: result.response.status,
    data: result.data,
    error: toActionError(result.error),
  };
}
