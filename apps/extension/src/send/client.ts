import {
  type components,
  type EventMessageBlock,
  type operations,
} from '@hugo/api-client-ts';
import {
  EXTENSION_BUILD_INFO,
  type ExtensionBuildInfo,
} from '../core/buildinfo.ts';
import {
  ChromeNativeMessagingTransport,
  ExtensionConnection,
  NATIVE_HOST_NAME,
  type Bot,
  type ConnectionState,
  type ListBotsResult,
  type NativeMessagingTransport,
} from '../core/connection.ts';
import {
  createDefaultOriginPermissionManager,
  type OriginPermissionManager,
} from '../core/permissions.ts';
import {
  clearPairedDevice,
  type ExtensionStorage,
} from '../core/storage.ts';

export type Conversation = components['schemas']['Conversation'];
export type MyPermissions = components['schemas']['MyPermissions'];
export type TeachSession = components['schemas']['TeachSession'];
export type McpOAuthStartResponse = components['schemas']['McpOAuthStartResponse'];
export type McpOAuthCallbackResult = components['schemas']['McpOAuthCallbackResult'];
export type Routine = components['schemas']['Routine'];
export type Skill = components['schemas']['Skill'];
export type BlobUploadResponse =
  operations['createBlobUpload']['responses'][200]['content']['application/json'];
export type ListConversationsResponse =
  operations['listConversations']['responses'][200]['content']['application/json'];
export type ListSkillsResponse =
  operations['listSkills']['responses'][200]['content']['application/json'];

export type SendMessageBlock = EventMessageBlock & {
  readonly blob_sha?: string;
};

export interface SidePanelMessageRecord {
  readonly id: string;
  readonly conversation_id: string;
  readonly bot_id?: string;
  readonly role: 'user' | 'assistant' | 'system' | 'tool';
  readonly blocks: readonly EventMessageBlock[];
  readonly created_at?: string;
  readonly source_url?: string;
}

export type ApiCallOutcome<T> =
  | {
      readonly ok: true;
      readonly status: number;
      readonly transport: 'native' | 'cloud';
      readonly accountId: string;
      readonly data: T;
      readonly headers?: Readonly<Record<string, string>>;
    }
  | {
      readonly ok: false;
      readonly kind: 'unpaired' | 'offline' | 'permission_required' | 'error';
      readonly status?: number;
      readonly transport: 'native' | 'cloud' | 'unpaired';
      readonly accountId: string;
      readonly message: string;
      readonly errorCode?: string;
    };

export interface ExtensionApiClientOptions {
  readonly storage: ExtensionStorage;
  readonly connection?: ExtensionConnection;
  readonly nativeTransport?: NativeMessagingTransport;
  readonly permissions?: OriginPermissionManager;
  readonly fetchFn?: typeof fetch;
  readonly buildInfo?: ExtensionBuildInfo;
  readonly isOnline?: () => boolean;
  readonly now?: () => number;
  readonly idempotencyKeyFn?: () => string;
}

export function generateIdempotencyKey(prefix = 'ext'): string {
  if (typeof globalThis.crypto?.randomUUID === 'function') {
    return `${prefix}-${globalThis.crypto.randomUUID()}`;
  }
  return `${prefix}-${Date.now()}-${Math.random().toString(16).slice(2)}`;
}

/**
 * Synthesized local-owner capabilities used ONLY when talking to local `hugod`
 * over Chrome Native Messaging (`transport === 'native'`) and `GET /api/v1/me/permissions`
 * returns HTTP 501 `not_implemented` (because local single-user `hugod` does not
 * run the multi-tenant cloud permissions endpoint).
 */
export const LOCAL_NATIVE_OWNER_PERMISSIONS: MyPermissions = {
  sub: 'user:local',
  account_id: '',
  domain: 'acct:local',
  permissions: [
    { obj: 'blob', act: 'read' },
    { obj: 'blob', act: 'write' },
    { obj: 'bot', act: 'read' },
    { obj: 'bot', act: 'write' },
    { obj: 'computer', act: 'control' },
    { obj: 'computer', act: 'read' },
    { obj: 'computer', act: 'write' },
    { obj: 'conversation', act: 'read' },
    { obj: 'conversation', act: 'write' },
    { obj: 'mcp_server', act: 'read' },
    { obj: 'mcp_server', act: 'write' },
    { obj: 'routine', act: 'read' },
    { obj: 'routine', act: 'write' },
    { obj: 'run', act: 'read' },
    { obj: 'run', act: 'write' },
    { obj: 'skill', act: 'read' },
    { obj: 'skill', act: 'write' },
    { obj: 'teach', act: 'read' },
    { obj: 'teach', act: 'write' },
  ],
};

/**
 * Checks Casbin `(obj, act)` capability presence from `GET /api/v1/me/permissions`.
 * Never checks role names; fails closed (`false`) when permissions are unloaded
 * (`null`/`undefined`) or the capability pair is absent.
 */
export function hasCapability(
  permissions: MyPermissions | null | undefined,
  obj: string,
  act: string,
): boolean {
  if (!permissions) {
    return false;
  }
  const list = permissions.permissions ?? [];
  return list.some(
    (entry) =>
      (entry.obj === obj || entry.obj === '*') &&
      (entry.act === act || entry.act === '*'),
  );
}

function nextNativeMessageId(): string {
  return generateIdempotencyKey('ext-msg');
}

function normalizeMessageRecord(
  conversationId: string,
  raw: Record<string, unknown>,
  index: number,
): SidePanelMessageRecord {
  const id =
    typeof raw.id === 'string' && raw.id.trim() !== ''
      ? raw.id
      : `msg-${index + 1}`;
  const rawRole =
    typeof raw.role === 'string'
      ? raw.role
      : typeof raw.kind === 'string'
        ? raw.kind
        : 'assistant';
  const role: SidePanelMessageRecord['role'] =
    rawRole === 'user' ||
    rawRole === 'assistant' ||
    rawRole === 'system' ||
    rawRole === 'tool'
      ? rawRole
      : 'assistant';

  const blocks: EventMessageBlock[] = [];
  if (Array.isArray(raw.blocks)) {
    for (const item of raw.blocks) {
      if (!item || typeof item !== 'object') continue;
      const b = item as Record<string, unknown>;
      const kind = b.kind;
      if (
        kind === 'text' ||
        kind === 'image' ||
        kind === 'tool_call' ||
        kind === 'tool_result' ||
        kind === 'thinking'
      ) {
        const blockRef =
          typeof b.ref === 'string' && b.ref.trim() !== ''
            ? b.ref
            : typeof b.blob_sha === 'string' && b.blob_sha.trim() !== ''
              ? b.blob_sha
              : undefined;
        blocks.push({
          kind,
          ...(typeof b.text === 'string' ? { text: b.text } : {}),
          ...(blockRef !== undefined ? { ref: blockRef } : {}),
          ...(typeof b.mime_type === 'string' ? { mime_type: b.mime_type } : {}),
        });
      }
    }
  }
  if (blocks.length === 0) {
    const fallbackText =
      typeof raw.text === 'string'
        ? raw.text
        : typeof raw.content === 'string'
          ? raw.content
          : typeof raw.title === 'string'
            ? raw.title
            : '';
    if (fallbackText) {
      blocks.push({ kind: 'text', text: fallbackText });
    }
  }

  return {
    id,
    conversation_id: conversationId,
    ...(typeof raw.bot_id === 'string' ? { bot_id: raw.bot_id } : {}),
    role,
    blocks,
    ...(typeof raw.created_at === 'string' ? { created_at: raw.created_at } : {}),
    ...(typeof raw.source_url === 'string' ? { source_url: raw.source_url } : {}),
  };
}

/**
 * Shared native-messaging-first / cloud-fallback API client for extension
 * features (`EXT-SEND`, `EXT-TAB`, `EXT-EXTRAS`), reusing `ExtensionConnection`
 * and `@hugo/api-client-ts` schemas without hard-coding tokens or versions.
 */
export class ExtensionApiClient {
  private readonly storage: ExtensionStorage;
  private readonly connection: ExtensionConnection;
  private readonly nativeTransport: NativeMessagingTransport;
  private readonly permissions: OriginPermissionManager;
  private readonly fetchFn: typeof fetch;
  private readonly buildInfo: ExtensionBuildInfo;
  private readonly isOnline: () => boolean;
  private readonly idempotencyKeyFn: (prefix?: string) => string;

  constructor(options: ExtensionApiClientOptions) {
    this.storage = options.storage;
    this.nativeTransport =
      options.nativeTransport ?? new ChromeNativeMessagingTransport();
    this.permissions =
      options.permissions ?? createDefaultOriginPermissionManager();
    this.fetchFn = options.fetchFn ?? globalThis.fetch.bind(globalThis);
    this.buildInfo = options.buildInfo ?? EXTENSION_BUILD_INFO;
    this.isOnline =
      options.isOnline ??
      (() => (typeof navigator === 'undefined' ? true : navigator.onLine));
    this.idempotencyKeyFn =
      options.idempotencyKeyFn ?? ((prefix) => generateIdempotencyKey(prefix));
    this.connection =
      options.connection ??
      new ExtensionConnection({
        storage: this.storage,
        nativeTransport: this.nativeTransport,
        permissions: this.permissions,
        fetchFn: this.fetchFn,
        buildInfo: this.buildInfo,
        isOnline: this.isOnline,
        now: options.now,
      });
  }

  getConnection(): ExtensionConnection {
    return this.connection;
  }

  getBuildInfo(): ExtensionBuildInfo {
    return this.buildInfo;
  }

  async resolveConnection(): Promise<ConnectionState> {
    return this.connection.resolveConnection();
  }

  async listBots(): Promise<ListBotsResult> {
    return this.connection.listBots();
  }

  async request<T>(params: {
    readonly method: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE';
    readonly path: string;
    readonly query?: Readonly<Record<string, string>>;
    readonly body?: unknown;
    readonly idempotencyKey?: string;
    readonly headers?: Readonly<Record<string, string>>;
    readonly publicAuth?: boolean;
  }): Promise<ApiCallOutcome<T>> {
    const conn = await this.connection.resolveConnection();
    switch (conn.mode) {
      case 'unpaired': {
        if (params.publicAuth) {
          return this.requestViaCloud<T>(
            conn.cloudBaseUrl,
            '',
            '',
            '',
            params,
          );
        }
        return {
          ok: false,
          kind: 'unpaired',
          transport: 'unpaired',
          accountId: '',
          message: 'Extension is not connected to local hugod or paired with HuGo Cloud.',
          errorCode: 'unpaired',
        };
      }
      case 'native': {
        return this.requestViaNative<T>(conn.hostName, params);
      }
      case 'cloud': {
        return this.requestViaCloud<T>(
          conn.cloudBaseUrl,
          conn.device.account_id,
          conn.device.token_type || 'Bearer',
          conn.device.credential,
          params,
        );
      }
      default: {
        const exhaustive: never = conn;
        throw new Error(`Unhandled connection mode: ${String(exhaustive)}`);
      }
    }
  }

  private async requestViaNative<T>(
    hostName: string,
    params: {
      readonly method: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE';
      readonly path: string;
      readonly query?: Readonly<Record<string, string>>;
      readonly body?: unknown;
      readonly idempotencyKey?: string;
      readonly headers?: Readonly<Record<string, string>>;
    },
  ): Promise<ApiCallOutcome<T>> {
    const headers: Record<string, string> = {
      'X-Hugo-Client-Version': this.buildInfo.version,
      'X-Hugo-Platform': 'extension',
      ...(params.headers ?? {}),
    };
    if (params.idempotencyKey) {
      headers['Idempotency-Key'] = params.idempotencyKey;
    }

    try {
      const resp = await this.nativeTransport.send<T>(
        hostName || NATIVE_HOST_NAME,
        {
          id: nextNativeMessageId(),
          type: 'api',
          method: params.method,
          path: params.path,
          ...(params.query && Object.keys(params.query).length > 0
            ? { query: { ...params.query } }
            : {}),
          headers,
          ...(params.body !== undefined ? { body: params.body } : {}),
        },
      );
      if (!resp.ok) {
        return {
          ok: false,
          kind: 'error',
          status: resp.status,
          transport: 'native',
          accountId: '',
          message:
            resp.error?.message ??
            `Local hugod returned HTTP ${resp.status} for ${params.method} ${params.path}.`,
          errorCode: resp.error?.code ?? `http_${resp.status}`,
        };
      }
      const normalizedHeaders: Record<string, string> = {};
      if (resp.headers) {
        for (const [k, v] of Object.entries(resp.headers)) {
          normalizedHeaders[k.toLowerCase()] = v;
        }
      }
      return {
        ok: true,
        status: resp.status,
        transport: 'native',
        accountId: '',
        data: resp.body as T,
        ...(Object.keys(normalizedHeaders).length > 0
          ? { headers: normalizedHeaders }
          : {}),
      };
    } catch {
      return {
        ok: false,
        kind: 'offline',
        transport: 'native',
        accountId: '',
        message: 'Local hugod disconnected. Restart hugod or pair with HuGo Cloud.',
        errorCode: 'native_host_disconnected',
      };
    }
  }

  private async requestViaCloud<T>(
    cloudBaseUrl: string,
    accountId: string,
    tokenType: string,
    credential: string,
    params: {
      readonly method: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE';
      readonly path: string;
      readonly query?: Readonly<Record<string, string>>;
      readonly body?: unknown;
      readonly idempotencyKey?: string;
      readonly headers?: Readonly<Record<string, string>>;
      readonly publicAuth?: boolean;
    },
  ): Promise<ApiCallOutcome<T>> {
    if (!this.isOnline()) {
      return {
        ok: false,
        kind: 'offline',
        transport: 'cloud',
        accountId,
        message: 'You appear to be offline. Reconnect to reach HuGo Cloud.',
        errorCode: 'browser_offline',
      };
    }

    const hasPerm = await this.permissions.hasOriginPermission(cloudBaseUrl);
    if (!hasPerm) {
      return {
        ok: false,
        kind: 'permission_required',
        transport: 'cloud',
        accountId,
        message: `Host permission for ${cloudBaseUrl} is required.`,
        errorCode: 'host_permission_required',
      };
    }

    const headers: Record<string, string> = {
      Accept: 'application/json',
      'X-Hugo-Client-Version': this.buildInfo.version,
      'X-Hugo-Platform': 'extension',
      ...(params.headers ?? {}),
    };
    if (!params.publicAuth && credential) {
      headers.Authorization = `${tokenType || 'Bearer'} ${credential}`;
    }
    if (params.idempotencyKey) {
      headers['Idempotency-Key'] = params.idempotencyKey;
    }
    let bodyText: string | undefined;
    if (params.body !== undefined) {
      headers['Content-Type'] = 'application/json';
      bodyText = JSON.stringify(params.body);
    }

    try {
      const base = `${cloudBaseUrl.replace(/\/+$/, '')}${params.path}`;
      const queryEntries = params.query ? Object.entries(params.query) : [];
      const url =
        queryEntries.length > 0
          ? `${base}${base.includes('?') ? '&' : '?'}${new URLSearchParams(queryEntries).toString()}`
          : base;
      const response = await this.fetchFn(url, {
        method: params.method,
        headers,
        ...(bodyText !== undefined ? { body: bodyText } : {}),
      });

      if (response.status === 401 && !params.publicAuth) {
        await clearPairedDevice(this.storage);
        return {
          ok: false,
          kind: 'unpaired',
          status: 401,
          transport: 'cloud',
          accountId,
          message: 'Device credential was revoked or expired. Pair the extension again.',
          errorCode: 'device_credential_invalid',
        };
      }

      const responseHeaders: Record<string, string> = {};
      response.headers.forEach((value, key) => {
        responseHeaders[key.toLowerCase()] = value;
      });

      let parsed: unknown = undefined;
      const contentType = response.headers.get('content-type') ?? '';
      if (contentType.includes('json')) {
        try {
          parsed = await response.json();
        } catch {
          parsed = undefined;
        }
      } else {
        const text = await response.text().catch(() => '');
        if (text) {
          try {
            parsed = JSON.parse(text);
          } catch {
            parsed = text;
          }
        }
      }

      if (!response.ok) {
        const problem =
          parsed && typeof parsed === 'object'
            ? (parsed as Record<string, unknown>)
            : undefined;
        const detail =
          typeof problem?.detail === 'string'
            ? problem.detail
            : typeof problem?.title === 'string'
              ? problem.title
              : `HuGo Cloud returned HTTP ${response.status}.`;
        const code =
          typeof problem?.code === 'string'
            ? problem.code
            : `http_${response.status}`;
        return {
          ok: false,
          kind: 'error',
          status: response.status,
          transport: 'cloud',
          accountId,
          message: detail,
          errorCode: code,
        };
      }

      return {
        ok: true,
        status: response.status,
        transport: 'cloud',
        accountId,
        data: parsed as T,
        headers: responseHeaders,
      };
    } catch {
      return {
        ok: false,
        kind: 'offline',
        transport: 'cloud',
        accountId,
        message: 'HuGo Cloud is unreachable. Check your connection and retry.',
        errorCode: 'cloud_unreachable',
      };
    }
  }

  async getMyPermissions(): Promise<ApiCallOutcome<MyPermissions>> {
    const res = await this.request<MyPermissions>({
      method: 'GET',
      path: '/api/v1/me/permissions',
    });
    if (!res.ok && res.transport === 'native' && res.status === 501) {
      return {
        ok: true,
        status: 200,
        transport: 'native',
        accountId: res.accountId,
        data: LOCAL_NATIVE_OWNER_PERMISSIONS,
      };
    }
    return res;
  }

  async listConversations(
    botId: string,
  ): Promise<ApiCallOutcome<ListConversationsResponse>> {
    return this.request<ListConversationsResponse>({
      method: 'GET',
      path: `/api/v1/bots/${encodeURIComponent(botId)}/conversations`,
    });
  }

  async createConversation(
    botId: string,
    payload: { readonly title?: string; readonly kind?: 'direct' | 'channel' | 'thread' | 'routine' } = {},
  ): Promise<ApiCallOutcome<Conversation>> {
    return this.request<Conversation>({
      method: 'POST',
      path: `/api/v1/bots/${encodeURIComponent(botId)}/conversations`,
      idempotencyKey: this.idempotencyKeyFn('ext-conv'),
      body: {
        kind: payload.kind ?? 'direct',
        ...(payload.title ? { title: payload.title } : {}),
      },
    });
  }

  async listMessages(
    conversationId: string,
  ): Promise<ApiCallOutcome<readonly SidePanelMessageRecord[]>> {
    const res = await this.request<{ items?: Array<Record<string, unknown>> }>({
      method: 'GET',
      path: `/api/v1/conversations/${encodeURIComponent(conversationId)}/messages`,
    });
    if (!res.ok) {
      return res;
    }
    const items = Array.isArray(res.data?.items)
      ? res.data.items.map((item, idx) =>
          normalizeMessageRecord(conversationId, item, idx),
        )
      : [];
    return {
      ...res,
      data: items,
    };
  }

  async sendMessage(
    conversationId: string,
    body: {
      readonly blocks: readonly SendMessageBlock[];
      readonly text?: string;
      readonly origin?: string;
      readonly source_url?: string;
      readonly tainted?: boolean;
      readonly attachments?: readonly Record<string, unknown>[];
    },
    idempotencyKey?: string,
  ): Promise<
    ApiCallOutcome<{
      readonly conversation: Conversation | Record<string, unknown>;
      readonly messageId: string;
      readonly runId: string;
    }>
  > {
    const res = await this.request<Record<string, unknown>>({
      method: 'POST',
      path: `/api/v1/conversations/${encodeURIComponent(conversationId)}/messages`,
      idempotencyKey: idempotencyKey ?? this.idempotencyKeyFn('ext-send'),
      body,
    });
    if (!res.ok) {
      return res;
    }
    const headers = res.headers ?? {};
    const bodyObj =
      res.data && typeof res.data === 'object' ? res.data : {};
    const bodyMessageId =
      typeof bodyObj.message_id === 'string' && bodyObj.message_id.trim() !== ''
        ? bodyObj.message_id
        : typeof bodyObj.id === 'string'
          ? bodyObj.id
          : '';
    const messageId =
      (headers['x-hugo-message-id'] && headers['x-hugo-message-id'].trim() !== ''
        ? headers['x-hugo-message-id']
        : bodyMessageId);
    const bodyRunId = typeof bodyObj.run_id === 'string' ? bodyObj.run_id : '';
    const runId =
      (headers['x-hugo-run-id'] && headers['x-hugo-run-id'].trim() !== ''
        ? headers['x-hugo-run-id']
        : bodyRunId);
    return {
      ...res,
      data: {
        conversation: bodyObj,
        messageId,
        runId,
      },
    };
  }

  async createBlobUpload(
    payload: {
      readonly sha256: string;
      readonly size: number;
      readonly content_type: string;
      readonly finalize?: boolean;
    },
    idempotencyKey?: string,
  ): Promise<ApiCallOutcome<BlobUploadResponse>> {
    const prefix = payload.finalize ? 'ext-blob-finalize' : 'ext-blob-init';
    return this.request<BlobUploadResponse>({
      method: 'POST',
      path: '/api/v1/blobs/uploads',
      idempotencyKey: idempotencyKey ?? this.idempotencyKeyFn(prefix),
      body: payload,
    });
  }

  async putBlobBytes(
    uploadUrl: string,
    bytes: Uint8Array,
    contentType: string,
    uploadHeaders?: Readonly<Record<string, string>>,
  ): Promise<boolean> {
    try {
      const res = await this.fetchFn(uploadUrl, {
        method: 'PUT',
        headers: {
          'Content-Type': contentType,
          ...(uploadHeaders ?? {}),
        },
        body: bytes as unknown as BodyInit,
      });
      return res.ok;
    } catch {
      return false;
    }
  }

  async cancelRun(runId: string): Promise<ApiCallOutcome<Record<string, unknown>>> {
    return this.request<Record<string, unknown>>({
      method: 'POST',
      path: `/api/v1/runs/${encodeURIComponent(runId)}/cancel`,
      idempotencyKey: this.idempotencyKeyFn('ext-cancel'),
      body: {},
    });
  }
}

export type { Bot, ConnectionState, EventMessageBlock };
