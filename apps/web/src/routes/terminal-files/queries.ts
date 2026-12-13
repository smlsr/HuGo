import type { ApiClient, components } from '@hugo/api-client-ts';
import { createIdempotencyKey } from '../../app/api';

export type ComputerRecord = components['schemas']['Computer'];
export type ComputerFileEntry = components['schemas']['ComputerFileEntry'];
export type ComputerFileContent = components['schemas']['ComputerFileContent'];
export type WriteComputerFileRequest = components['schemas']['WriteComputerFileRequest'];
export type ComputerFileWriteResponse = components['schemas']['ComputerFileWriteResponse'];
export type ComputerProcess = components['schemas']['ComputerProcess'];
export type KillComputerProcessRequest = components['schemas']['KillComputerProcessRequest'];
export type ComputerProcessKillResponse = components['schemas']['ComputerProcessKillResponse'];

export class TerminalFilesApiError extends Error {
  readonly status: number;
  readonly code?: string;
  readonly offline: boolean;

  constructor(message: string, status: number, code?: string) {
    super(message);
    this.name = 'TerminalFilesApiError';
    this.status = status;
    this.code = code;
    this.offline = status === 503 || code === 'bot_offline';
  }
}

export const terminalFilesQueryKeys = {
  all: ['terminal-files'] as const,
  computer: (computerId: string) => ['terminal-files', 'computer', computerId] as const,
  files: (computerId: string, dirPath: string) =>
    ['terminal-files', 'files', computerId, dirPath] as const,
  processes: (computerId: string) => ['terminal-files', 'processes', computerId] as const,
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

export function isComputerControllableState(state: string | undefined): boolean {
  return !state || state.trim() === '' || state === 'running';
}

export function buildComputerTerminalWsUrl(computerId: string): string {
  const origin =
    typeof window !== 'undefined' && window.location?.origin
      ? window.location.origin
      : 'http://localhost';
  const wsOrigin = origin.replace(/^http:/i, 'ws:').replace(/^https:/i, 'wss:');
  return `${wsOrigin}/api/v1/computers/${encodeURIComponent(computerId)}/terminal`;
}

export function decodeBase64ToBytes(data: string): Uint8Array | null {
  try {
    const binary = globalThis.atob(data);
    return Uint8Array.from(binary, (c) => c.charCodeAt(0));
  } catch {
    return null;
  }
}

export function decodeTerminalChunk(
  data: string,
  encoding?: string,
  decoder?: TextDecoder,
): string {
  if (encoding !== 'base64') {
    const flushed = decoder ? decoder.decode(new Uint8Array(0), { stream: false }) : '';
    return flushed + data;
  }
  const bytes = decodeBase64ToBytes(data);
  if (!bytes) {
    const flushed = decoder ? decoder.decode(new Uint8Array(0), { stream: false }) : '';
    return flushed + data;
  }
  try {
    if (decoder) {
      return decoder.decode(bytes, { stream: true });
    }
    return new TextDecoder('utf-8').decode(bytes);
  } catch {
    const flushed = decoder ? decoder.decode(new Uint8Array(0), { stream: false }) : '';
    return flushed + data;
  }
}

function hasBinaryBytes(bytes: Uint8Array): boolean {
  let controlCount = 0;
  for (let i = 0; i < bytes.length; i += 1) {
    const b = bytes[i]!;
    if (b === 0) {
      return true;
    }
    if (b < 0x20 && b !== 0x09 && b !== 0x0a && b !== 0x0d) {
      controlCount += 1;
    }
  }
  return bytes.length > 0 && controlCount / bytes.length > 0.1;
}

function hasBinaryTextContent(text: string): boolean {
  let controlCount = 0;
  for (let i = 0; i < text.length; i += 1) {
    const code = text.charCodeAt(i);
    if (code === 0) {
      return true;
    }
    if (code < 0x20 && code !== 0x09 && code !== 0x0a && code !== 0x0d) {
      controlCount += 1;
    }
  }
  return text.length > 0 && controlCount / text.length > 0.1;
}

export function decodeFilePreviewContent(
  content: string,
  encoding: string | undefined,
): { text: string; isBinary: boolean } {
  if (encoding !== 'base64') {
    if (hasBinaryTextContent(content)) {
      return { text: '', isBinary: true };
    }
    return { text: content, isBinary: false };
  }
  const bytes = decodeBase64ToBytes(content);
  if (!bytes) {
    return { text: content, isBinary: true };
  }
  if (hasBinaryBytes(bytes)) {
    return { text: '', isBinary: true };
  }
  return {
    text: new TextDecoder('utf-8', { fatal: false }).decode(bytes),
    isBinary: false,
  };
}

export function joinPosixPath(baseDir: string, fileName: string): string {
  const cleanFile = fileName.trim().replace(/^\/+/, '');
  const cleanBase = baseDir.trim().replace(/^\/+|\/+$/g, '');
  if (!cleanBase || cleanBase === '.') {
    return cleanFile;
  }
  return `${cleanBase}/${cleanFile}`;
}

export function parentPosixPath(dirPath: string): string {
  const clean = dirPath.trim().replace(/^\/+|\/+$/g, '');
  if (!clean || clean === '.') return '.';
  const idx = clean.lastIndexOf('/');
  return idx <= 0 ? '.' : clean.slice(0, idx);
}

export async function fetchToolsComputer(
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
    throw new TerminalFilesApiError(parsed.message, response.status, parsed.code);
  }
  return data;
}

export async function fetchComputerFiles(
  api: ApiClient,
  computerId: string,
  dirPath: string,
  signal?: AbortSignal,
): Promise<{ path: string; items: ComputerFileEntry[] }> {
  const { data, error, response } = await api.GET('/api/v1/computers/{computerId}/files', {
    params: {
      path: { computerId },
      query: { path: dirPath || '.', limit: 100 },
    },
    signal,
  });
  if (!response.ok || !data) {
    const parsed = parseProblem(error, `Unable to list files (HTTP ${response.status}).`);
    throw new TerminalFilesApiError(parsed.message, response.status, parsed.code);
  }
  return {
    path: data.path ?? dirPath,
    items: data.items ?? [],
  };
}

export const DEFAULT_FILE_READ_LIMIT_BYTES = 262_144;

export async function fetchComputerFileContent(
  api: ApiClient,
  computerId: string,
  filePath: string,
  signal?: AbortSignal,
  limit: number = DEFAULT_FILE_READ_LIMIT_BYTES,
): Promise<ComputerFileContent> {
  const { data, error, response } = await api.GET('/api/v1/computers/{computerId}/files/content', {
    params: {
      path: { computerId },
      query: { path: filePath, limit },
    },
    signal,
  });
  if (!response.ok || !data) {
    const parsed = parseProblem(error, `Unable to read file (HTTP ${response.status}).`);
    throw new TerminalFilesApiError(parsed.message, response.status, parsed.code);
  }
  return data;
}

export async function writeComputerFileContent(
  api: ApiClient,
  computerId: string,
  body: WriteComputerFileRequest,
): Promise<{
  status: number;
  data?: ComputerFileWriteResponse;
  error?: unknown;
}> {
  const res = await api.PUT('/api/v1/computers/{computerId}/files/content', {
    params: {
      path: { computerId },
      header: {
        'Idempotency-Key': createIdempotencyKey('file-write'),
      },
    },
    body,
  });
  return {
    status: res.response.status,
    data: res.data,
    error: res.error,
  };
}

export async function fetchComputerProcesses(
  api: ApiClient,
  computerId: string,
  signal?: AbortSignal,
): Promise<ComputerProcess[]> {
  const { data, error, response } = await api.GET('/api/v1/computers/{computerId}/processes', {
    params: {
      path: { computerId },
      query: { limit: 100 },
    },
    signal,
  });
  if (!response.ok || !data) {
    const parsed = parseProblem(error, `Unable to list processes (HTTP ${response.status}).`);
    throw new TerminalFilesApiError(parsed.message, response.status, parsed.code);
  }
  return data.items ?? [];
}

export async function killComputerProcessAction(
  api: ApiClient,
  computerId: string,
  pid: number,
  body: KillComputerProcessRequest = { signal: 'TERM' },
): Promise<{
  status: number;
  data?: ComputerProcessKillResponse;
  error?: unknown;
}> {
  const res = await api.POST('/api/v1/computers/{computerId}/processes/{pid}/kill', {
    params: {
      path: {
        computerId,
        pid: String(pid),
      },
      header: {
        'Idempotency-Key': createIdempotencyKey('proc-kill'),
      },
    },
    body,
  });
  return {
    status: res.response.status,
    data: res.data,
    error: res.error,
  };
}
