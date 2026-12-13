import type { ApiClient, components, operations } from '@hugo/api-client-ts';

export type AuditEvent = components['schemas']['AuditEvent'];
export type AuditEventExport = components['schemas']['AuditEventExport'];
export type PlatformAuditEvent = components['schemas']['PlatformAuditEvent'];
export type PlatformAuditEventExport = components['schemas']['PlatformAuditEventExport'];
export type AuditListQuery = NonNullable<operations['listAuditEvents']['parameters']['query']>;
export type AuditExportQuery = NonNullable<operations['exportAuditEvents']['parameters']['query']>;
export type PlatformAuditListQuery = NonNullable<
  operations['listPlatformAuditEvents']['parameters']['query']
>;
export type PlatformAuditExportQuery = NonNullable<
  operations['exportPlatformAuditEvents']['parameters']['query']
>;
export type AuditExportFormat = NonNullable<AuditExportQuery['format']>;

export type AuditScopeMode = 'org' | 'platform';
export type PlatformAuditSubScope = 'all' | 'platform' | 'org';

export interface AuditFilterValues {
  q: string;
  actor: string;
  action: string;
  kind: string;
  resource_type: string;
  outcome: string;
  bot_id: string;
  run_id: string;
  account_id: string;
  since: string;
  until: string;
  platform_scope: PlatformAuditSubScope;
}

export const EMPTY_AUDIT_FILTERS: AuditFilterValues = {
  q: '',
  actor: '',
  action: '',
  kind: '',
  resource_type: '',
  outcome: '',
  bot_id: '',
  run_id: '',
  account_id: '',
  since: '',
  until: '',
  platform_scope: 'all',
};

/**
 * Unified row model rendered across both Team/Org Audit Logs (`S20`) and
 * Platform/System Audit Logs (`S53`).
 */
export interface UnifiedAuditRow {
  id: string;
  scope: 'org' | 'platform';
  at: string;
  actor: string;
  action: string;
  kind?: string;
  resource_type?: string;
  resource_id?: string;
  target?: string;
  account_id?: string;
  account_name?: string;
  account_slug?: string;
  bot_id?: string;
  run_id?: string;
  rule_id?: string;
  outcome: string;
  reason?: string;
  request_id?: string;
  ip_address?: string;
  metadata?: Record<string, unknown>;
  hash_prev?: string;
  hash?: string;
}

export interface AuditListPage {
  items: UnifiedAuditRow[];
  nextCursor?: string;
  chainValid?: boolean;
}

export interface AuditExportResult {
  format: AuditExportFormat;
  filename: string;
  contentType: string;
  body: string;
  rowCount: number;
}

export function auditQueryKey(
  scope: AuditScopeMode,
  filters: AuditFilterValues,
  cursor?: string,
) {
  return ['audit', 'events', scope, filters, cursor ?? ''] as const;
}

export function buildAuditQueryParams(
  filters: AuditFilterValues,
  cursor?: string,
  limit = 50,
): AuditListQuery {
  const query: AuditListQuery = { limit };
  if (cursor) query.cursor = cursor;
  if (filters.q.trim()) query.q = filters.q.trim();
  if (filters.actor.trim()) query.actor = filters.actor.trim();
  if (filters.action.trim()) query.action = filters.action.trim();
  if (filters.kind.trim()) query.kind = filters.kind.trim();
  if (filters.resource_type.trim()) query.resource_type = filters.resource_type.trim();
  if (filters.outcome.trim()) query.outcome = filters.outcome.trim();
  if (filters.bot_id.trim()) query.bot_id = filters.bot_id.trim();
  if (filters.run_id.trim()) query.run_id = filters.run_id.trim();
  if (filters.since.trim()) query.since = filters.since.trim();
  if (filters.until.trim()) query.until = filters.until.trim();
  return query;
}

export function buildPlatformAuditQueryParams(
  filters: AuditFilterValues,
  cursor?: string,
  limit = 50,
): PlatformAuditListQuery {
  const query: PlatformAuditListQuery = {
    limit,
    scope: filters.platform_scope || 'all',
  };
  if (cursor) query.cursor = cursor;
  if (filters.q.trim()) query.q = filters.q.trim();
  if (filters.actor.trim()) query.actor = filters.actor.trim();
  if (filters.action.trim()) query.action = filters.action.trim();
  if (filters.resource_type.trim()) query.resource_type = filters.resource_type.trim();
  if (filters.outcome.trim()) query.outcome = filters.outcome.trim();
  if (filters.account_id.trim()) query.account_id = filters.account_id.trim();
  if (filters.since.trim()) query.since = filters.since.trim();
  if (filters.until.trim()) query.until = filters.until.trim();
  return query;
}

export function hasActiveAuditFilters(
  filters: AuditFilterValues,
  scope: AuditScopeMode = 'org',
): boolean {
  const shared =
    filters.q.trim() !== '' ||
    filters.actor.trim() !== '' ||
    filters.action.trim() !== '' ||
    filters.resource_type.trim() !== '' ||
    filters.outcome.trim() !== '' ||
    filters.since.trim() !== '' ||
    filters.until.trim() !== '';
  if (shared) return true;
  if (scope === 'platform') {
    return filters.account_id.trim() !== '' || filters.platform_scope !== 'all';
  }
  return (
    filters.kind.trim() !== '' ||
    filters.bot_id.trim() !== '' ||
    filters.run_id.trim() !== ''
  );
}

export class AuditApiError extends Error {
  readonly status: number;

  constructor(message: string, status: number) {
    super(message);
    this.name = 'AuditApiError';
    this.status = status;
  }
}

export function extractProblemDetail(error: unknown, fallback: string): string {
  if (error && typeof error === 'object') {
    const rec = error as Record<string, unknown>;
    if (typeof rec.detail === 'string' && rec.detail.trim() !== '') {
      return rec.detail;
    }
    if (typeof rec.title === 'string' && rec.title.trim() !== '') {
      return rec.title;
    }
    if (typeof rec.message === 'string' && rec.message.trim() !== '') {
      return rec.message;
    }
  }
  return fallback;
}

function normalizeOrgEvent(ev: AuditEvent, index: number): UnifiedAuditRow {
  return {
    id: ev.id ?? `org-${index}`,
    scope: 'org',
    at: ev.at ?? '',
    actor: ev.actor ?? '',
    action: ev.action ?? '',
    kind: ev.kind,
    resource_type: ev.kind,
    resource_id: ev.target,
    target: ev.target,
    bot_id: ev.bot_id,
    run_id: ev.run_id,
    rule_id: ev.rule_id,
    outcome: ev.outcome ?? 'recorded',
    hash_prev: ev.hash_prev,
    hash: ev.hash,
  };
}

function normalizePlatformEvent(ev: PlatformAuditEvent): UnifiedAuditRow {
  const meta = ev.metadata as Record<string, unknown> | undefined;
  const reqId =
    ev.request_id ??
    (meta && typeof meta.request_id === 'string' ? meta.request_id : undefined);
  const ip =
    ev.ip_address ??
    (meta && typeof meta.ip_address === 'string' ? meta.ip_address : undefined);
  const metaOrgName =
    meta && typeof meta.org_name === 'string' ? meta.org_name : undefined;
  const metaOrgSlug =
    meta && typeof meta.org_slug === 'string'
      ? meta.org_slug
      : meta && typeof meta.slug === 'string'
        ? meta.slug
        : undefined;

  return {
    id: ev.id,
    scope: ev.scope,
    at: ev.at,
    actor: ev.actor,
    action: ev.action,
    kind: ev.resource_type,
    resource_type: ev.resource_type,
    resource_id: ev.resource_id,
    target: ev.resource_id,
    account_id: ev.account_id,
    account_name: metaOrgName,
    account_slug: metaOrgSlug,
    bot_id: ev.bot_id,
    run_id: ev.run_id,
    rule_id: ev.rule_id,
    outcome: ev.outcome,
    reason: ev.reason,
    request_id: reqId,
    ip_address: ip,
    metadata: meta,
    hash_prev: ev.hash_prev,
    hash: ev.hash,
  };
}

export async function fetchAuditEvents(
  api: ApiClient,
  filters: AuditFilterValues,
  cursor?: string,
  signal?: AbortSignal,
): Promise<AuditListPage> {
  const { data, error, response } = await api.GET('/api/v1/audit/events', {
    params: {
      query: buildAuditQueryParams(filters, cursor),
    },
    signal,
  });

  if (error || !response.ok) {
    throw new AuditApiError(
      extractProblemDetail(
        error,
        response.status === 403
          ? 'You do not have permission to view audit events (HTTP 403).'
          : `Failed to load audit events (HTTP ${response.status}).`,
      ),
      response.status,
    );
  }

  return {
    items: (data?.items ?? []).map(normalizeOrgEvent),
    nextCursor: data?.next_cursor,
  };
}

export async function fetchPlatformAuditEvents(
  api: ApiClient,
  filters: AuditFilterValues,
  cursor?: string,
  signal?: AbortSignal,
): Promise<AuditListPage> {
  const { data, error, response } = await api.GET('/api/v1/platform/audit/events', {
    params: {
      query: buildPlatformAuditQueryParams(filters, cursor),
    },
    signal,
  });

  if (error || !response.ok) {
    throw new AuditApiError(
      extractProblemDetail(
        error,
        response.status === 403
          ? 'You do not have permission to view platform audit events (HTTP 403).'
          : `Failed to load platform audit events (HTTP ${response.status}).`,
      ),
      response.status,
    );
  }

  return {
    items: (data?.items ?? []).map(normalizePlatformEvent),
    nextCursor: data?.next_cursor,
    chainValid: data?.chain_valid,
  };
}

function parseFilename(
  contentDisposition: string | null,
  format: AuditExportFormat,
  prefix = 'hugo-audit-events',
): string {
  if (contentDisposition) {
    const match = /filename="?([^";]+)"?/i.exec(contentDisposition);
    if (match?.[1]) {
      return match[1];
    }
  }
  return `${prefix}.${format}`;
}

export async function exportAuditLog(
  api: ApiClient,
  filters: AuditFilterValues,
  format: AuditExportFormat = 'csv',
  signal?: AbortSignal,
): Promise<AuditExportResult> {
  const query: AuditExportQuery = {
    ...buildAuditQueryParams(filters, undefined, 200),
    format,
  };
  const acceptHeader =
    format === 'json'
      ? 'application/json'
      : format === 'ndjson'
        ? 'application/x-ndjson'
        : 'text/csv';

  const { data, error, response } = await api.GET('/api/v1/audit/export', {
    params: { query },
    headers: { Accept: acceptHeader },
    parseAs: format === 'json' ? 'json' : 'text',
    signal,
  });

  if (error || !response.ok) {
    throw new AuditApiError(
      extractProblemDetail(
        error,
        response.status === 403
          ? 'You do not have permission to export audit events (HTTP 403).'
          : `Failed to export audit events (HTTP ${response.status}).`,
      ),
      response.status,
    );
  }

  const filename = parseFilename(response.headers.get('Content-Disposition'), format);

  if (format === 'json') {
    const payload = data as AuditEventExport | undefined;
    const body = JSON.stringify(payload ?? { items: [], count: 0 }, null, 2);
    return {
      format,
      filename,
      contentType: 'application/json',
      body,
      rowCount: payload?.count ?? payload?.items?.length ?? 0,
    };
  }

  const textBody = typeof data === 'string' ? data : '';
  const nonEmptyLines = textBody
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter(Boolean);
  const rowCount =
    format === 'csv' ? Math.max(0, nonEmptyLines.length - 1) : nonEmptyLines.length;

  return {
    format,
    filename,
    contentType: format === 'ndjson' ? 'application/x-ndjson' : 'text/csv',
    body: textBody,
    rowCount,
  };
}

export async function exportPlatformAuditLog(
  api: ApiClient,
  filters: AuditFilterValues,
  format: AuditExportFormat = 'csv',
  signal?: AbortSignal,
): Promise<AuditExportResult> {
  const query: PlatformAuditExportQuery = {
    ...buildPlatformAuditQueryParams(filters, undefined, 200),
    format,
  };
  const acceptHeader =
    format === 'json'
      ? 'application/json'
      : format === 'ndjson'
        ? 'application/x-ndjson'
        : 'text/csv';

  const { data, error, response } = await api.GET('/api/v1/platform/audit/export', {
    params: { query },
    headers: { Accept: acceptHeader },
    parseAs: format === 'json' ? 'json' : 'text',
    signal,
  });

  if (error || !response.ok) {
    throw new AuditApiError(
      extractProblemDetail(
        error,
        response.status === 403
          ? 'You do not have permission to export platform audit events (HTTP 403).'
          : `Failed to export platform audit events (HTTP ${response.status}).`,
      ),
      response.status,
    );
  }

  const filename = parseFilename(
    response.headers.get('Content-Disposition'),
    format,
    'hugo-platform-audit',
  );

  if (format === 'json') {
    const payload = data as PlatformAuditEventExport | undefined;
    const body = JSON.stringify(payload ?? { items: [], count: 0 }, null, 2);
    return {
      format,
      filename,
      contentType: 'application/json',
      body,
      rowCount: payload?.count ?? payload?.items?.length ?? 0,
    };
  }

  const textBody = typeof data === 'string' ? data : '';
  const nonEmptyLines = textBody
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter(Boolean);
  const rowCount =
    format === 'csv' ? Math.max(0, nonEmptyLines.length - 1) : nonEmptyLines.length;

  return {
    format,
    filename,
    contentType: format === 'ndjson' ? 'application/x-ndjson' : 'text/csv',
    body: textBody,
    rowCount,
  };
}

export function triggerFileDownload(result: {
  filename: string;
  contentType: string;
  body: string;
}): void {
  if (typeof document === 'undefined' || typeof URL === 'undefined' || !URL.createObjectURL) {
    return;
  }
  const blob = new Blob([result.body], { type: result.contentType });
  const objectUrl = URL.createObjectURL(blob);
  const link = document.createElement('a');
  link.href = objectUrl;
  link.download = result.filename;
  link.style.display = 'none';
  document.body.appendChild(link);
  link.click();
  document.body.removeChild(link);
  if (typeof URL.revokeObjectURL === 'function') {
    URL.revokeObjectURL(objectUrl);
  }
}
