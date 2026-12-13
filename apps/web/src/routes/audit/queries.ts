import type { ApiClient, components, operations } from '@hugo/api-client-ts';

export type AuditEvent = components['schemas']['AuditEvent'];
export type AuditEventExport = components['schemas']['AuditEventExport'];
export type AuditListQuery = NonNullable<operations['listAuditEvents']['parameters']['query']>;
export type AuditExportQuery = NonNullable<operations['exportAuditEvents']['parameters']['query']>;
export type AuditExportFormat = NonNullable<AuditExportQuery['format']>;

export interface AuditFilterValues {
  actor: string;
  action: string;
  kind: string;
  outcome: string;
  bot_id: string;
  run_id: string;
  since: string;
  until: string;
}

export const EMPTY_AUDIT_FILTERS: AuditFilterValues = {
  actor: '',
  action: '',
  kind: '',
  outcome: '',
  bot_id: '',
  run_id: '',
  since: '',
  until: '',
};

export interface AuditListPage {
  items: AuditEvent[];
  nextCursor?: string;
}

export interface AuditExportResult {
  format: AuditExportFormat;
  filename: string;
  contentType: string;
  body: string;
  rowCount: number;
}

export function auditQueryKey(filters: AuditFilterValues, cursor?: string) {
  return ['audit', 'events', filters, cursor ?? ''] as const;
}

export function buildAuditQueryParams(
  filters: AuditFilterValues,
  cursor?: string,
  limit = 50,
): AuditListQuery {
  const query: AuditListQuery = { limit };
  if (cursor) query.cursor = cursor;
  if (filters.actor.trim()) query.actor = filters.actor.trim();
  if (filters.action.trim()) query.action = filters.action.trim();
  if (filters.kind.trim()) query.kind = filters.kind.trim();
  if (filters.outcome.trim()) query.outcome = filters.outcome.trim();
  if (filters.bot_id.trim()) query.bot_id = filters.bot_id.trim();
  if (filters.run_id.trim()) query.run_id = filters.run_id.trim();
  if (filters.since.trim()) query.since = filters.since.trim();
  if (filters.until.trim()) query.until = filters.until.trim();
  return query;
}

export function hasActiveAuditFilters(filters: AuditFilterValues): boolean {
  return Object.values(filters).some((v) => v.trim() !== '');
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
    items: data?.items ?? [],
    nextCursor: data?.next_cursor,
  };
}

function parseFilename(contentDisposition: string | null, format: AuditExportFormat): string {
  if (contentDisposition) {
    const match = /filename="?([^";]+)"?/i.exec(contentDisposition);
    if (match?.[1]) {
      return match[1];
    }
  }
  return `hugo-audit-events.${format}`;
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
