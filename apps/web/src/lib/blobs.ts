import type { ApiClient } from '../app/api';

export interface UploadedBlobDescriptor {
  readonly sha256: string;
  readonly filename: string;
  readonly mime_type: string;
  readonly size_bytes: number;
}

function makeIdempotencyKey(prefix: string): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
    return `${prefix}-${crypto.randomUUID()}`;
  }
  return `${prefix}-${Date.now()}-${Math.random().toString(36).slice(2, 10)}`;
}

async function computeSha256Hex(file: File): Promise<string> {
  const bytes = await file.arrayBuffer();
  const digest = await crypto.subtle.digest('SHA-256', bytes);
  return Array.from(new Uint8Array(digest))
    .map((b) => b.toString(16).padStart(2, '0'))
    .join('');
}

/**
 * 3-step content-addressed blob upload (`POST /api/v1/blobs/uploads` initiate ->
 * unauthenticated presigned `PUT` when `!exists` -> `POST` with `finalize: true`).
 */
export async function uploadBlob(
  api: ApiClient,
  file: File,
): Promise<UploadedBlobDescriptor> {
  const sha256 = await computeSha256Hex(file);
  const contentType = file.type || 'application/octet-stream';
  const size = file.size;

  const initResp = await api.POST('/api/v1/blobs/uploads', {
    params: { header: { 'Idempotency-Key': makeIdempotencyKey('blob-init') } },
    body: {
      sha256,
      size,
      content_type: contentType,
      storage_tier: 'cloud',
      category: 'artifacts',
    },
  });
  if (initResp.error || !initResp.data) {
    throw new Error('Failed to initiate blob upload.');
  }

  if (!initResp.data.exists) {
    const uploadUrl = initResp.data.upload_url;
    if (!uploadUrl) {
      throw new Error('Server did not return a presigned upload URL.');
    }
    const putResp = await fetch(uploadUrl, {
      method: initResp.data.upload_method ?? 'PUT',
      headers: initResp.data.upload_headers ?? { 'Content-Type': contentType },
      body: file,
    });
    if (!putResp.ok) {
      throw new Error(`Blob storage upload failed (${putResp.status}).`);
    }

    const finResp = await api.POST('/api/v1/blobs/uploads', {
      params: { header: { 'Idempotency-Key': makeIdempotencyKey('blob-fin') } },
      body: {
        sha256,
        size,
        content_type: contentType,
        finalize: true,
        storage_tier: 'cloud',
        category: 'artifacts',
      },
    });
    if (finResp.error || !finResp.data) {
      throw new Error('Failed to finalize blob upload.');
    }
  }

  return {
    sha256,
    filename: file.name,
    mime_type: contentType,
    size_bytes: size,
  };
}

/** Delay before revoking a download's object URL; Safari/Firefox read it asynchronously after click(). */
export const OBJECT_URL_REVOKE_DELAY_MS = 1_000;

/**
 * Triggers a browser download for a binary Blob and schedules revocation of the temporary object URL.
 */
export function saveBlob(blob: Blob, filename: string): void {
  const url = URL.createObjectURL(blob);
  const anchor = document.createElement('a');
  anchor.href = url;
  anchor.download = filename;
  document.body.appendChild(anchor);
  anchor.click();
  anchor.remove();
  window.setTimeout(() => URL.revokeObjectURL(url), OBJECT_URL_REVOKE_DELAY_MS);
}

/**
 * Downloads an attachment's binary content through the typed OpenAPI client and
 * triggers a browser save (`GET /api/v1/attachments/{attachmentId}/content`).
 */
export async function downloadAttachmentBlob(
  api: ApiClient,
  attachmentId: string,
  filename: string,
): Promise<void> {
  const resp = await api.GET('/api/v1/attachments/{attachmentId}/content', {
    params: { path: { attachmentId } },
    parseAs: 'blob',
  });
  if (resp.error || !resp.data) {
    throw new Error('Failed to download attachment.');
  }
  const blob =
    resp.data instanceof Blob
      ? resp.data
      : new Blob([resp.data as BlobPart], { type: 'application/octet-stream' });
  saveBlob(blob, filename);
}
