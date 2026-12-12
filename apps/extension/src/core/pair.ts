import { createApiClient, type components } from '@hugo/api-client-ts';
import { EXTENSION_BUILD_INFO, type ExtensionBuildInfo } from './buildinfo.ts';
import {
  ConsoleExtensionLogger,
  createShellLogEvent,
  type ExtensionLogger,
} from './logging.ts';
import {
  clearPairedDevice,
  normalizeCloudBaseUrl,
  writeCloudBaseUrl,
  writePairedDevice,
  type ExtensionStorage,
  type PairedDeviceRecord,
} from './storage.ts';

export type DeviceLinkStartResponse = components['schemas']['DeviceLinkStartResponse'];
export type DeviceLinkPollResponse = components['schemas']['DeviceLinkPollResponse'];

export const DEVICE_LINK_PROOF_PREFIX = 'hugo-device-link-v1:';
export const EXTENSION_DEVICE_KIND = 'companion' as const;
export const DEFAULT_EXTENSION_DEVICE_NAME = 'HuGo Browser Extension';

export interface PairingKeyPair {
  readonly publicKeyBase64: string;
  signProof(deviceCode: string): Promise<string>;
}

export interface PairingCrypto {
  generateKeyPair(): Promise<PairingKeyPair>;
  randomIdempotencyKey(): string;
}

export interface ActivePairingSession {
  readonly cloudBaseUrl: string;
  readonly deviceName: string;
  readonly start: DeviceLinkStartResponse;
  readonly verificationUrl: string;
  readonly keyPair: PairingKeyPair;
}

export type PairingPollOutcome =
  | { readonly kind: 'pending'; readonly intervalSeconds: number }
  | { readonly kind: 'linked'; readonly device: PairedDeviceRecord }
  | { readonly kind: 'expired'; readonly message: string }
  | { readonly kind: 'refused'; readonly message: string }
  | { readonly kind: 'offline'; readonly message: string }
  | { readonly kind: 'error'; readonly status?: number; readonly message: string };

export interface PairingClientOptions {
  readonly storage: ExtensionStorage;
  readonly fetchFn?: typeof fetch;
  readonly crypto?: PairingCrypto;
  readonly logger?: ExtensionLogger;
  readonly buildInfo?: ExtensionBuildInfo;
  readonly now?: () => number;
}

function bytesToBase64(bytes: Uint8Array): string {
  let binary = '';
  for (let i = 0; i < bytes.length; i += 1) {
    binary += String.fromCharCode(bytes[i] ?? 0);
  }
  return btoa(binary);
}

export function buildLinkVerificationUrl(
  cloudBaseUrl: string,
  start: Pick<DeviceLinkStartResponse, 'user_code' | 'verification_url'>,
): string {
  const origin = normalizeCloudBaseUrl(cloudBaseUrl);
  const fallback = `${origin}/link?code=${encodeURIComponent(start.user_code)}`;
  if (!start.verification_url) {
    return fallback;
  }
  try {
    const parsed = new URL(start.verification_url, origin);
    if (parsed.protocol !== 'https:' && parsed.protocol !== 'http:') {
      return fallback;
    }
    return parsed.toString();
  } catch {
    return fallback;
  }
}

export function createWebCryptoPairingCrypto(): PairingCrypto {
  return {
    async generateKeyPair(): Promise<PairingKeyPair> {
      const subtle = globalThis.crypto?.subtle;
      if (!subtle) {
        throw new Error('Web Crypto API is unavailable for Ed25519 device pairing');
      }
      const pair = (await subtle.generateKey('Ed25519', true, [
        'sign',
        'verify',
      ])) as CryptoKeyPair;
      const rawPublic = new Uint8Array(await subtle.exportKey('raw', pair.publicKey));
      const publicKeyBase64 = bytesToBase64(rawPublic);
      return {
        publicKeyBase64,
        async signProof(deviceCode: string): Promise<string> {
          const payload = new TextEncoder().encode(
            `${DEVICE_LINK_PROOF_PREFIX}${deviceCode}`,
          );
          const signature = new Uint8Array(
            await subtle.sign('Ed25519', pair.privateKey, payload),
          );
          return bytesToBase64(signature);
        },
      };
    },
    randomIdempotencyKey(): string {
      if (typeof globalThis.crypto?.randomUUID === 'function') {
        return `ext-link-${globalThis.crypto.randomUUID()}`;
      }
      return `ext-link-${Date.now()}-${Math.random().toString(16).slice(2)}`;
    },
  };
}

export class ExtensionPairingClient {
  private readonly storage: ExtensionStorage;
  private readonly fetchFn?: typeof fetch;
  private readonly crypto: PairingCrypto;
  private readonly logger: ExtensionLogger;
  private readonly buildInfo: ExtensionBuildInfo;
  private readonly now: () => number;

  constructor(options: PairingClientOptions) {
    this.storage = options.storage;
    this.fetchFn = options.fetchFn;
    this.crypto = options.crypto ?? createWebCryptoPairingCrypto();
    this.logger = options.logger ?? new ConsoleExtensionLogger();
    this.buildInfo = options.buildInfo ?? EXTENSION_BUILD_INFO;
    this.now = options.now ?? (() => Date.now());
  }

  async startPairing(params: {
    readonly cloudBaseUrl: string;
    readonly deviceName?: string;
    readonly signal?: AbortSignal;
  }): Promise<ActivePairingSession> {
    const cloudBaseUrl = await writeCloudBaseUrl(this.storage, params.cloudBaseUrl);
    const deviceName = (params.deviceName ?? '').trim() || DEFAULT_EXTENSION_DEVICE_NAME;
    const keyPair = await this.crypto.generateKeyPair();

    const api = createApiClient({
      baseUrl: cloudBaseUrl,
      ...(this.fetchFn ? { fetch: this.fetchFn } : {}),
      headers: {
        'X-Hugo-Client-Version': this.buildInfo.version,
        'X-Hugo-Platform': 'extension',
      },
    });

    const { data, response } = await api.POST('/api/v1/devices/link/start', {
      params: {
        header: {
          'Idempotency-Key': this.crypto.randomIdempotencyKey(),
        },
      },
      body: {
        public_key: keyPair.publicKeyBase64,
        name: deviceName,
        kind: EXTENSION_DEVICE_KIND,
        version: this.buildInfo.version,
      },
      signal: params.signal,
    });

    if (!response.ok || !data) {
      this.logger.emit(
        createShellLogEvent(
          {
            action: 'pair_start',
            outcome: 'error',
            transport: 'cloud',
            status: response.status,
            error_code: `http_${response.status}`,
          },
          this.buildInfo,
        ),
      );
      throw new Error(`Unable to start pairing (HTTP ${response.status})`);
    }

    const verificationUrl = buildLinkVerificationUrl(cloudBaseUrl, data);
    this.logger.emit(
      createShellLogEvent(
        {
          action: 'pair_start',
          outcome: 'pair_started',
          transport: 'cloud',
          status: response.status,
        },
        this.buildInfo,
      ),
    );

    return {
      cloudBaseUrl,
      deviceName,
      start: data,
      verificationUrl,
      keyPair,
    };
  }

  async pollPairing(
    session: ActivePairingSession,
    signal?: AbortSignal,
  ): Promise<PairingPollOutcome> {
    const signature = await session.keyPair.signProof(session.start.device_code);
    const api = createApiClient({
      baseUrl: session.cloudBaseUrl,
      ...(this.fetchFn ? { fetch: this.fetchFn } : {}),
      headers: {
        'X-Hugo-Client-Version': this.buildInfo.version,
        'X-Hugo-Platform': 'extension',
      },
    });

    let data: DeviceLinkPollResponse | undefined;
    let response: Response;
    try {
      const result = await api.POST('/api/v1/devices/link/poll', {
        params: {
          header: {
            'Idempotency-Key': this.crypto.randomIdempotencyKey(),
          },
        },
        body: {
          device_code: session.start.device_code,
          signature,
          name: session.deviceName,
          kind: EXTENSION_DEVICE_KIND,
          version: this.buildInfo.version,
        },
        signal,
      });
      data = result.data;
      response = result.response;
    } catch {
      this.logger.emit(
        createShellLogEvent(
          {
            action: 'pair_poll',
            outcome: 'offline',
            transport: 'cloud',
            error_code: 'network_unreachable',
          },
          this.buildInfo,
        ),
      );
      return {
        kind: 'offline',
        message: 'HuGo Cloud is unreachable. Check your connection and retry.',
      };
    }

    if (response.status === 410) {
      this.logger.emit(
        createShellLogEvent(
          {
            action: 'pair_poll',
            outcome: 'pair_expired',
            transport: 'cloud',
            status: 410,
            error_code: 'link_expired',
          },
          this.buildInfo,
        ),
      );
      return {
        kind: 'expired',
        message: 'Pairing code expired. Request a new code to continue.',
      };
    }

    if (response.status === 401) {
      this.logger.emit(
        createShellLogEvent(
          {
            action: 'pair_poll',
            outcome: 'pair_refused',
            transport: 'cloud',
            status: 401,
            error_code: 'invalid_credentials',
          },
          this.buildInfo,
        ),
      );
      return {
        kind: 'refused',
        message: 'Pairing verification was refused. Request a new code to retry.',
      };
    }

    if (!response.ok || !data) {
      this.logger.emit(
        createShellLogEvent(
          {
            action: 'pair_poll',
            outcome: 'error',
            transport: 'cloud',
            status: response.status,
            error_code: `http_${response.status}`,
          },
          this.buildInfo,
        ),
      );
      return {
        kind: 'error',
        status: response.status,
        message: `Pairing poll failed (HTTP ${response.status}).`,
      };
    }

    switch (data.status) {
      case 'pending': {
        this.logger.emit(
          createShellLogEvent(
            {
              action: 'pair_poll',
              outcome: 'pair_pending',
              transport: 'cloud',
              status: response.status,
            },
            this.buildInfo,
          ),
        );
        return {
          kind: 'pending',
          intervalSeconds:
            data.interval_seconds ?? session.start.interval_seconds ?? 5,
        };
      }
      case 'linked': {
        if (!data.credential || !data.device_id || !data.account_id) {
          this.logger.emit(
            createShellLogEvent(
              {
                action: 'pair_poll',
                outcome: 'error',
                transport: 'cloud',
                status: response.status,
                error_code: 'incomplete_link_payload',
              },
              this.buildInfo,
            ),
          );
          return {
            kind: 'error',
            status: response.status,
            message: 'Pairing succeeded but the server returned an incomplete device record.',
          };
        }
        const record: PairedDeviceRecord = {
          device_id: data.device_id,
          account_id: data.account_id,
          ...(data.account_slug ? { account_slug: data.account_slug } : {}),
          credential: data.credential,
          token_type: data.token_type ?? 'Bearer',
          expires_at: data.expires_at ?? '',
          cloud_base_url: session.cloudBaseUrl,
          linked_at: new Date(this.now()).toISOString(),
        };
        await writePairedDevice(this.storage, record);
        this.logger.emit(
          createShellLogEvent(
            {
              action: 'pair_poll',
              outcome: 'pair_linked',
              account_id: record.account_id,
              transport: 'cloud',
              status: response.status,
            },
            this.buildInfo,
          ),
        );
        return { kind: 'linked', device: record };
      }
      default: {
        const exhaustive: never = data.status;
        return {
          kind: 'error',
          message: `Unexpected pairing status: ${String(exhaustive)}`,
        };
      }
    }
  }

  async unpair(): Promise<void> {
    await clearPairedDevice(this.storage);
    this.logger.emit(
      createShellLogEvent(
        {
          action: 'pair_clear',
          outcome: 'pair_cleared',
          transport: 'unpaired',
        },
        this.buildInfo,
      ),
    );
  }
}
