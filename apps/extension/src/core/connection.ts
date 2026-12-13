import {
  createApiClient,
  type components,
  type operations,
} from '@hugo/api-client-ts';
import { EXTENSION_BUILD_INFO, type ExtensionBuildInfo } from './buildinfo.ts';
import {
  ConsoleExtensionLogger,
  createShellLogEvent,
  type ExtensionLogger,
} from './logging.ts';
import {
  createDefaultOriginPermissionManager,
  type OriginPermissionManager,
} from './permissions.ts';
import {
  clearPairedDevice,
  readCloudBaseUrl,
  readPairedDevice,
  type ExtensionStorage,
  type PairedDeviceRecord,
} from './storage.ts';

export const NATIVE_HOST_NAME = 'ai.hugo.native_host';

export type Bot = components['schemas']['Bot'];
export type HealthInfo = components['schemas']['HealthInfo'];
export type ListBotsResponse =
  operations['listBots']['responses'][200]['content']['application/json'];

export interface NativeHostRequest {
  readonly id: string;
  readonly type: 'ping' | 'api';
  readonly method?: string;
  readonly path?: string;
  readonly query?: Record<string, string>;
  readonly headers?: Record<string, string>;
  readonly body?: unknown;
}

export interface NativeHostResponse<T = unknown> {
  readonly id?: string;
  readonly ok: boolean;
  readonly status: number;
  readonly version?: string;
  readonly commit?: string;
  readonly headers?: Record<string, string>;
  readonly body?: T;
  readonly error?: {
    readonly code: string;
    readonly message: string;
  };
}

export interface NativeMessagingTransport {
  send<T = unknown>(
    hostName: string,
    message: NativeHostRequest,
  ): Promise<NativeHostResponse<T>>;
}

export type ConnectionState =
  | {
      readonly mode: 'native';
      readonly hostName: string;
      readonly daemonVersion?: string;
      readonly label: 'Connected to local hugod';
    }
  | {
      readonly mode: 'cloud';
      readonly cloudBaseUrl: string;
      readonly device: PairedDeviceRecord;
      readonly label: 'Connected to HuGo Cloud';
    }
  | {
      readonly mode: 'unpaired';
      readonly cloudBaseUrl: string;
      readonly label: 'Pairing required';
    };

export type ListBotsResult =
  | {
      readonly kind: 'ok';
      readonly connection: Extract<ConnectionState, { mode: 'native' | 'cloud' }>;
      readonly bots: readonly Bot[];
    }
  | {
      readonly kind: 'unpaired';
      readonly connection: Extract<ConnectionState, { mode: 'unpaired' }>;
      readonly bots: readonly [];
    }
  | {
      readonly kind: 'offline';
      readonly connection: ConnectionState;
      readonly message: string;
      readonly bots: readonly [];
    }
  | {
      readonly kind: 'error';
      readonly connection: ConnectionState;
      readonly status?: number;
      readonly permissionRequired?: boolean;
      readonly message: string;
      readonly bots: readonly [];
    };

export interface ExtensionConnectionOptions {
  readonly storage: ExtensionStorage;
  readonly nativeTransport?: NativeMessagingTransport;
  readonly permissions?: OriginPermissionManager;
  readonly fetchFn?: typeof fetch;
  readonly logger?: ExtensionLogger;
  readonly buildInfo?: ExtensionBuildInfo;
  readonly isOnline?: () => boolean;
  readonly now?: () => number;
}

export class ChromeNativeMessagingTransport implements NativeMessagingTransport {
  send<T = unknown>(
    hostName: string,
    message: NativeHostRequest,
  ): Promise<NativeHostResponse<T>> {
    return new Promise((resolve, reject) => {
      if (typeof chrome === 'undefined' || !chrome.runtime?.sendNativeMessage) {
        reject(new Error('chrome.runtime.sendNativeMessage is unavailable'));
        return;
      }
      try {
        chrome.runtime.sendNativeMessage(hostName, message, (response: unknown) => {
          const lastError = chrome.runtime?.lastError;
          if (lastError) {
            reject(new Error(lastError.message ?? 'native host unavailable'));
            return;
          }
          if (!response || typeof response !== 'object') {
            reject(new Error('empty native host response'));
            return;
          }
          resolve(response as NativeHostResponse<T>);
        });
      } catch (err) {
        reject(err instanceof Error ? err : new Error(String(err)));
      }
    });
  }
}

export class UnavailableNativeMessagingTransport implements NativeMessagingTransport {
  private readonly reason: string;

  constructor(reason = 'Specified native messaging host not found.') {
    this.reason = reason;
  }

  async send(): Promise<never> {
    throw new Error(this.reason);
  }
}

function nextRequestId(): string {
  if (typeof globalThis.crypto?.randomUUID === 'function') {
    return `ext-${globalThis.crypto.randomUUID()}`;
  }
  return `ext-${Date.now()}-${Math.random().toString(16).slice(2)}`;
}

export class ExtensionConnection {
  private readonly storage: ExtensionStorage;
  private readonly nativeTransport: NativeMessagingTransport;
  private readonly permissions: OriginPermissionManager;
  private readonly fetchFn?: typeof fetch;
  private readonly logger: ExtensionLogger;
  private readonly buildInfo: ExtensionBuildInfo;
  private readonly isOnline: () => boolean;
  private readonly now: () => number;

  constructor(options: ExtensionConnectionOptions) {
    this.storage = options.storage;
    this.nativeTransport =
      options.nativeTransport ?? new ChromeNativeMessagingTransport();
    this.permissions =
      options.permissions ?? createDefaultOriginPermissionManager();
    this.fetchFn = options.fetchFn;
    this.logger = options.logger ?? new ConsoleExtensionLogger();
    this.buildInfo = options.buildInfo ?? EXTENSION_BUILD_INFO;
    this.isOnline =
      options.isOnline ??
      (() => (typeof navigator === 'undefined' ? true : navigator.onLine));
    this.now = options.now ?? (() => Date.now());
  }

  async probeNativeHost(): Promise<{
    readonly reachable: boolean;
    readonly daemonVersion?: string;
  }> {
    try {
      const resp = await this.nativeTransport.send<HealthInfo>(NATIVE_HOST_NAME, {
        id: nextRequestId(),
        type: 'ping',
      });
      if (resp.ok && resp.status >= 200 && resp.status < 300) {
        return {
          reachable: true,
          daemonVersion: resp.version ?? resp.body?.version,
        };
      }
      return { reachable: false };
    } catch {
      return { reachable: false };
    }
  }

  async resolveConnection(): Promise<ConnectionState> {
    const probe = await this.probeNativeHost();
    if (probe.reachable) {
      this.logger.emit(
        createShellLogEvent(
          {
            action: 'connect',
            outcome: 'connected_native',
            transport: 'native',
          },
          this.buildInfo,
        ),
      );
      return {
        mode: 'native',
        hostName: NATIVE_HOST_NAME,
        ...(probe.daemonVersion ? { daemonVersion: probe.daemonVersion } : {}),
        label: 'Connected to local hugod',
      };
    }

    const paired = await readPairedDevice(this.storage, this.now());
    if (paired) {
      this.logger.emit(
        createShellLogEvent(
          {
            action: 'connect',
            outcome: 'connected_cloud',
            account_id: paired.account_id,
            transport: 'cloud',
          },
          this.buildInfo,
        ),
      );
      return {
        mode: 'cloud',
        cloudBaseUrl: paired.cloud_base_url,
        device: paired,
        label: 'Connected to HuGo Cloud',
      };
    }

    const cloudBaseUrl = await readCloudBaseUrl(this.storage);
    this.logger.emit(
      createShellLogEvent(
        {
          action: 'connect',
          outcome: 'unpaired',
          transport: 'unpaired',
        },
        this.buildInfo,
      ),
    );
    return {
      mode: 'unpaired',
      cloudBaseUrl,
      label: 'Pairing required',
    };
  }

  async listBots(): Promise<ListBotsResult> {
    const connection = await this.resolveConnection();
    switch (connection.mode) {
      case 'unpaired': {
        return {
          kind: 'unpaired',
          connection,
          bots: [],
        };
      }
      case 'native': {
        return this.listBotsViaNative(connection);
      }
      case 'cloud': {
        return this.listBotsViaCloud(connection);
      }
      default: {
        const exhaustive: never = connection;
        throw new Error(`Unhandled connection mode: ${String(exhaustive)}`);
      }
    }
  }

  private async listBotsViaNative(
    connection: Extract<ConnectionState, { mode: 'native' }>,
  ): Promise<ListBotsResult> {
    try {
      const resp = await this.nativeTransport.send<ListBotsResponse>(
        connection.hostName,
        {
          id: nextRequestId(),
          type: 'api',
          method: 'GET',
          path: '/api/v1/bots',
        },
      );
      if (!resp.ok) {
        this.logger.emit(
          createShellLogEvent(
            {
              action: 'list_bots',
              outcome: 'error',
              transport: 'native',
              status: resp.status,
              error_code: resp.error?.code ?? `http_${resp.status}`,
            },
            this.buildInfo,
          ),
        );
        return {
          kind: 'error',
          connection,
          status: resp.status,
          message:
            resp.error?.message ??
            `Local hugod returned HTTP ${resp.status} while listing bots.`,
          bots: [],
        };
      }
      const bots = resp.body?.items ?? [];
      this.logger.emit(
        createShellLogEvent(
          {
            action: 'list_bots',
            outcome: 'ok',
            transport: 'native',
            status: resp.status,
          },
          this.buildInfo,
        ),
      );
      return {
        kind: 'ok',
        connection,
        bots,
      };
    } catch {
      this.logger.emit(
        createShellLogEvent(
          {
            action: 'list_bots',
            outcome: 'offline',
            transport: 'native',
            error_code: 'native_host_disconnected',
          },
          this.buildInfo,
        ),
      );
      return {
        kind: 'offline',
        connection,
        message: 'Local hugod disconnected. Restart hugod or pair with HuGo Cloud.',
        bots: [],
      };
    }
  }

  private async listBotsViaCloud(
    connection: Extract<ConnectionState, { mode: 'cloud' }>,
  ): Promise<ListBotsResult> {
    if (!this.isOnline()) {
      this.logger.emit(
        createShellLogEvent(
          {
            action: 'list_bots',
            outcome: 'offline',
            account_id: connection.device.account_id,
            transport: 'cloud',
            error_code: 'browser_offline',
          },
          this.buildInfo,
        ),
      );
      return {
        kind: 'offline',
        connection,
        message: 'You appear to be offline. Reconnect to reach HuGo Cloud.',
        bots: [],
      };
    }

    const hasPerm = await this.permissions.hasOriginPermission(
      connection.cloudBaseUrl,
    );
    if (!hasPerm) {
      this.logger.emit(
        createShellLogEvent(
          {
            action: 'list_bots',
            outcome: 'permission_denied',
            account_id: connection.device.account_id,
            transport: 'cloud',
            error_code: 'host_permission_required',
          },
          this.buildInfo,
        ),
      );
      return {
        kind: 'error',
        connection,
        permissionRequired: true,
        message: `Host permission for ${connection.cloudBaseUrl} is required. Grant access or unpair.`,
        bots: [],
      };
    }

    const api = createApiClient({
      baseUrl: connection.cloudBaseUrl,
      ...(this.fetchFn ? { fetch: this.fetchFn } : {}),
      headers: {
        Authorization: `${connection.device.token_type || 'Bearer'} ${connection.device.credential}`,
        'X-Hugo-Client-Version': this.buildInfo.version,
        'X-Hugo-Platform': 'extension',
      },
    });

    try {
      const { data, response } = await api.GET('/api/v1/bots', {});
      if (response.status === 401) {
        await clearPairedDevice(this.storage);
        this.logger.emit(
          createShellLogEvent(
            {
              action: 'list_bots',
              outcome: 'unpaired',
              account_id: connection.device.account_id,
              transport: 'cloud',
              status: 401,
              error_code: 'device_credential_invalid',
            },
            this.buildInfo,
          ),
        );
        return {
          kind: 'unpaired',
          connection: {
            mode: 'unpaired',
            cloudBaseUrl: connection.cloudBaseUrl,
            label: 'Pairing required',
          },
          bots: [],
        };
      }
      if (!response.ok || !data) {
        this.logger.emit(
          createShellLogEvent(
            {
              action: 'list_bots',
              outcome: 'error',
              account_id: connection.device.account_id,
              transport: 'cloud',
              status: response.status,
              error_code: `http_${response.status}`,
            },
            this.buildInfo,
          ),
        );
        return {
          kind: 'error',
          connection,
          status: response.status,
          message: `HuGo Cloud returned HTTP ${response.status} while listing bots.`,
          bots: [],
        };
      }

      const bots = data.items ?? [];
      this.logger.emit(
        createShellLogEvent(
          {
            action: 'list_bots',
            outcome: 'ok',
            account_id: connection.device.account_id,
            transport: 'cloud',
            status: response.status,
          },
          this.buildInfo,
        ),
      );
      return {
        kind: 'ok',
        connection,
        bots,
      };
    } catch {
      this.logger.emit(
        createShellLogEvent(
          {
            action: 'list_bots',
            outcome: 'offline',
            account_id: connection.device.account_id,
            transport: 'cloud',
            error_code: 'cloud_unreachable',
          },
          this.buildInfo,
        ),
      );
      return {
        kind: 'offline',
        connection,
        message: 'HuGo Cloud is unreachable. Check your connection and retry.',
        bots: [],
      };
    }
  }
}
