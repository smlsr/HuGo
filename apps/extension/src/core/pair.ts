import { createApiClient, type components } from '@hugo/api-client-ts';
import { EXTENSION_BUILD_INFO, type ExtensionBuildInfo } from './buildinfo.ts';
import {
  ConsoleExtensionLogger,
  createShellLogEvent,
  type ExtensionLogger,
} from './logging.ts';
import {
  OriginPermissionDeniedError,
  createDefaultOriginPermissionManager,
  type OriginPermissionManager,
} from './permissions.ts';
import {
  bumpPairingControlEpoch,
  clearLastPairingOutcome,
  clearPairedDevice,
  clearPendingPairing,
  clearPendingPairingIfMatches,
  isTimestampExpired,
  normalizeCloudBaseUrl,
  readLastPairingOutcome,
  readPairedDevice,
  readPairingControlEpoch,
  readPendingPairing,
  readRawPendingPairing,
  writeCloudBaseUrl,
  writeLastPairingOutcome,
  writePairedDevice,
  writePendingPairing,
  type ExtensionStorage,
  type LastPairingOutcomeRecord,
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
  exportPrivateKey(): Promise<string>;
}

export interface PairingCrypto {
  generateKeyPair(): Promise<PairingKeyPair>;
  importKeyPair(
    publicKeyBase64: string,
    privateKeyBase64: string,
  ): Promise<PairingKeyPair>;
  randomIdempotencyKey(): string;
}

export interface ActivePairingSession {
  readonly cloudBaseUrl: string;
  readonly deviceName: string;
  readonly start: DeviceLinkStartResponse;
  readonly verificationUrl: string;
  readonly keyPair: PairingKeyPair;
  readonly startedAt?: string;
  readonly controlEpoch?: number;
}

export type PairingPollOutcome =
  | {
      readonly kind: 'pending';
      readonly intervalSeconds: number;
      readonly stale?: boolean;
    }
  | {
      readonly kind: 'linked';
      readonly device: PairedDeviceRecord;
      readonly stale?: boolean;
    }
  | {
      readonly kind: 'expired';
      readonly message: string;
      readonly stale?: boolean;
    }
  | {
      readonly kind: 'refused';
      readonly message: string;
      readonly stale?: boolean;
    }
  | {
      readonly kind: 'offline';
      readonly message: string;
      readonly stale?: boolean;
    }
  | {
      readonly kind: 'error';
      readonly status?: number;
      readonly message: string;
      readonly stale?: boolean;
    };

export type PendingPairingInspection =
  | { readonly kind: 'none' }
  | {
      readonly kind: 'expired';
      readonly deviceCode: string;
      readonly controlEpoch: number;
      readonly outcome: Extract<PairingPollOutcome, { kind: 'expired' }>;
    }
  | {
      readonly kind: 'active';
      readonly session: ActivePairingSession;
    };

export interface PairingClientOptions {
  readonly storage: ExtensionStorage;
  readonly sessionStorage?: ExtensionStorage;
  readonly permissions?: OriginPermissionManager;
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

function base64ToBytes(encoded: string): Uint8Array<ArrayBuffer> {
  const binary = atob(encoded);
  const buffer = new ArrayBuffer(binary.length);
  const bytes = new Uint8Array(buffer);
  for (let i = 0; i < binary.length; i += 1) {
    bytes[i] = binary.charCodeAt(i);
  }
  return bytes;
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

function wrapWebCryptoKeyPair(
  subtle: SubtleCrypto,
  publicKeyBase64: string,
  privateKey: CryptoKey,
): PairingKeyPair {
  return {
    publicKeyBase64,
    async signProof(deviceCode: string): Promise<string> {
      const payload = new TextEncoder().encode(
        `${DEVICE_LINK_PROOF_PREFIX}${deviceCode}`,
      );
      const signature = new Uint8Array(
        await subtle.sign('Ed25519', privateKey, payload),
      );
      return bytesToBase64(signature);
    },
    async exportPrivateKey(): Promise<string> {
      const pkcs8 = new Uint8Array(await subtle.exportKey('pkcs8', privateKey));
      return bytesToBase64(pkcs8);
    },
  };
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
      return wrapWebCryptoKeyPair(subtle, publicKeyBase64, pair.privateKey);
    },
    async importKeyPair(
      publicKeyBase64: string,
      privateKeyBase64: string,
    ): Promise<PairingKeyPair> {
      const subtle = globalThis.crypto?.subtle;
      if (!subtle) {
        throw new Error('Web Crypto API is unavailable for Ed25519 device pairing');
      }
      const pkcs8 = base64ToBytes(privateKeyBase64);
      const privateKey = await subtle.importKey('pkcs8', pkcs8, 'Ed25519', true, [
        'sign',
      ]);
      return wrapWebCryptoKeyPair(subtle, publicKeyBase64, privateKey);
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
  private readonly sessionStorage: ExtensionStorage;
  private readonly permissions: OriginPermissionManager;
  private readonly fetchFn?: typeof fetch;
  private readonly crypto: PairingCrypto;
  private readonly logger: ExtensionLogger;
  private readonly buildInfo: ExtensionBuildInfo;
  private readonly now: () => number;

  constructor(options: PairingClientOptions) {
    this.storage = options.storage;
    this.sessionStorage = options.sessionStorage ?? options.storage;
    this.permissions =
      options.permissions ?? createDefaultOriginPermissionManager();
    this.fetchFn = options.fetchFn;
    this.crypto = options.crypto ?? createWebCryptoPairingCrypto();
    this.logger = options.logger ?? new ConsoleExtensionLogger();
    this.buildInfo = options.buildInfo ?? EXTENSION_BUILD_INFO;
    this.now = options.now ?? (() => Date.now());
  }

  getPermissions(): OriginPermissionManager {
    return this.permissions;
  }

  getSessionStorage(): ExtensionStorage {
    return this.sessionStorage;
  }

  getNow(): number {
    return this.now();
  }

  async readControlEpoch(): Promise<number> {
    return readPairingControlEpoch(this.sessionStorage);
  }

  async readLastPairingOutcome(): Promise<LastPairingOutcomeRecord | undefined> {
    return readLastPairingOutcome(this.sessionStorage);
  }

  async writeLastPairingOutcome(
    record: LastPairingOutcomeRecord,
  ): Promise<void> {
    await writeLastPairingOutcome(this.sessionStorage, record);
  }

  async clearLastPairingOutcome(): Promise<void> {
    await clearLastPairingOutcome(this.sessionStorage);
  }

  async startPairing(params: {
    readonly cloudBaseUrl: string;
    readonly deviceName?: string;
    readonly signal?: AbortSignal;
  }): Promise<ActivePairingSession> {
    const normalizedUrl = normalizeCloudBaseUrl(params.cloudBaseUrl);
    const granted = await this.permissions.requestOriginPermission(normalizedUrl);
    if (!granted) {
      this.logger.emit(
        createShellLogEvent(
          {
            action: 'pair_start',
            outcome: 'permission_denied',
            transport: 'cloud',
            error_code: 'host_permission_denied',
          },
          this.buildInfo,
        ),
      );
      throw new OriginPermissionDeniedError(normalizedUrl);
    }

    const cloudBaseUrl = await writeCloudBaseUrl(this.storage, normalizedUrl);
    const deviceName =
      (params.deviceName ?? '').trim() || DEFAULT_EXTENSION_DEVICE_NAME;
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
    const privateKeyPkcs8Base64 = await keyPair.exportPrivateKey();
    const startedAt = new Date(this.now()).toISOString();
    const controlEpoch = await bumpPairingControlEpoch(this.sessionStorage);
    await clearLastPairingOutcome(this.sessionStorage);
    await writePendingPairing(this.sessionStorage, {
      cloud_base_url: cloudBaseUrl,
      device_name: deviceName,
      start: data,
      verification_url: verificationUrl,
      public_key_base64: keyPair.publicKeyBase64,
      private_key_pkcs8_base64: privateKeyPkcs8Base64,
      started_at: startedAt,
      control_epoch: controlEpoch,
    });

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
      startedAt,
      controlEpoch,
    };
  }

  async inspectPendingPairing(): Promise<PendingPairingInspection> {
    const currentEpoch = await readPairingControlEpoch(this.sessionStorage);
    const record = await readRawPendingPairing(this.sessionStorage);
    if (!record) {
      return { kind: 'none' };
    }
    const sessionEpoch = record.control_epoch ?? currentEpoch;
    if (isTimestampExpired(record.start.expires_at, this.now())) {
      if ((await readPairingControlEpoch(this.sessionStorage)) !== sessionEpoch) {
        return { kind: 'none' };
      }
      const cleared = await clearPendingPairingIfMatches(
        this.sessionStorage,
        record.start.device_code,
      );
      if (
        !cleared ||
        (await readPairingControlEpoch(this.sessionStorage)) !== sessionEpoch
      ) {
        return { kind: 'none' };
      }
      this.logger.emit(
        createShellLogEvent(
          {
            action: 'pair_poll',
            outcome: 'pair_expired',
            transport: 'cloud',
            error_code: 'link_expired',
          },
          this.buildInfo,
        ),
      );
      return {
        kind: 'expired',
        deviceCode: record.start.device_code,
        controlEpoch: sessionEpoch,
        outcome: {
          kind: 'expired',
          message: 'Pairing code expired. Request a new code to continue.',
        },
      };
    }
    try {
      const keyPair = await this.crypto.importKeyPair(
        record.public_key_base64,
        record.private_key_pkcs8_base64,
      );
      this.logger.emit(
        createShellLogEvent(
          {
            action: 'pair_resume',
            outcome: 'pair_resumed',
            transport: 'cloud',
          },
          this.buildInfo,
        ),
      );
      return {
        kind: 'active',
        session: {
          cloudBaseUrl: record.cloud_base_url,
          deviceName: record.device_name,
          start: record.start,
          verificationUrl: record.verification_url,
          keyPair,
          startedAt: record.started_at,
          controlEpoch: sessionEpoch,
        },
      };
    } catch {
      await clearPendingPairingIfMatches(
        this.sessionStorage,
        record.start.device_code,
      );
      return { kind: 'none' };
    }
  }

  async resumePairing(): Promise<ActivePairingSession | undefined> {
    const inspected = await this.inspectPendingPairing();
    if (inspected.kind === 'expired') {
      if (
        (await readPairingControlEpoch(this.sessionStorage)) ===
        inspected.controlEpoch
      ) {
        await writeLastPairingOutcome(this.sessionStorage, {
          device_code: inspected.deviceCode,
          status: 'expired',
          message: inspected.outcome.message,
          at: new Date(this.now()).toISOString(),
        });
      }
      return undefined;
    }
    if (inspected.kind === 'active') {
      return inspected.session;
    }
    return undefined;
  }

  private async checkAlreadyLinkedForSession(
    session: ActivePairingSession,
  ): Promise<PairedDeviceRecord | undefined> {
    const paired = await readPairedDevice(this.storage, this.now());
    if (!paired || paired.cloud_base_url !== session.cloudBaseUrl) {
      return undefined;
    }
    const pending = await readPendingPairing(this.sessionStorage, this.now());
    // If a different, newer replacement session is currently pending, do not
    // treat this stale session as linked.
    if (pending && pending.start.device_code !== session.start.device_code) {
      return undefined;
    }
    if (session.startedAt) {
      const linkedAtMs = Date.parse(paired.linked_at);
      const startedAtMs = Date.parse(session.startedAt);
      if (Number.isFinite(linkedAtMs) && Number.isFinite(startedAtMs)) {
        if (linkedAtMs >= startedAtMs) {
          return paired;
        }
        return undefined;
      }
    }
    return pending ? undefined : paired;
  }

  async pollPairing(
    session: ActivePairingSession,
    signal?: AbortSignal,
  ): Promise<PairingPollOutcome> {
    const startEpoch =
      session.controlEpoch ??
      (await readPairingControlEpoch(this.sessionStorage));
    if ((await readPairingControlEpoch(this.sessionStorage)) !== startEpoch) {
      return {
        kind: 'error',
        message: 'Pairing session was cancelled or replaced.',
        stale: true,
      };
    }

    const alreadyLinked = await this.checkAlreadyLinkedForSession(session);
    if (alreadyLinked) {
      if ((await readPairingControlEpoch(this.sessionStorage)) !== startEpoch) {
        return {
          kind: 'error',
          message: 'Pairing session was cancelled or replaced.',
          stale: true,
        };
      }
      return { kind: 'linked', device: alreadyLinked };
    }

    if (isTimestampExpired(session.start.expires_at, this.now())) {
      const epochBeforeClear = await readPairingControlEpoch(
        this.sessionStorage,
      );
      if (epochBeforeClear !== startEpoch) {
        return {
          kind: 'expired',
          message: 'Pairing code expired. Request a new code to continue.',
          stale: true,
        };
      }
      await clearPendingPairingIfMatches(
        this.sessionStorage,
        session.start.device_code,
      );
      const isStale =
        (await readPairingControlEpoch(this.sessionStorage)) !== startEpoch;
      this.logger.emit(
        createShellLogEvent(
          {
            action: 'pair_poll',
            outcome: 'pair_expired',
            transport: 'cloud',
            error_code: 'link_expired',
          },
          this.buildInfo,
        ),
      );
      return {
        kind: 'expired',
        message: 'Pairing code expired. Request a new code to continue.',
        ...(isStale ? { stale: true } : {}),
      };
    }

    const hasPerm = await this.permissions.hasOriginPermission(
      session.cloudBaseUrl,
    );
    if (!hasPerm) {
      const isStale =
        (await readPairingControlEpoch(this.sessionStorage)) !== startEpoch;
      this.logger.emit(
        createShellLogEvent(
          {
            action: 'pair_poll',
            outcome: 'permission_denied',
            transport: 'cloud',
            error_code: 'host_permission_required',
          },
          this.buildInfo,
        ),
      );
      return {
        kind: 'error',
        message: `Host permission for ${session.cloudBaseUrl} is required to complete pairing.`,
        ...(isStale ? { stale: true } : {}),
      };
    }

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
      const isStale =
        (await readPairingControlEpoch(this.sessionStorage)) !== startEpoch;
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
        ...(isStale ? { stale: true } : {}),
      };
    }

    if (response.status === 410) {
      const epochBeforeClear = await readPairingControlEpoch(
        this.sessionStorage,
      );
      if (epochBeforeClear === startEpoch) {
        await clearPendingPairingIfMatches(
          this.sessionStorage,
          session.start.device_code,
        );
      }
      const isStale =
        epochBeforeClear !== startEpoch ||
        (await readPairingControlEpoch(this.sessionStorage)) !== startEpoch;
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
        ...(isStale ? { stale: true } : {}),
      };
    }

    if (response.status === 401) {
      const epochBeforeHandle = await readPairingControlEpoch(
        this.sessionStorage,
      );
      if (epochBeforeHandle !== startEpoch) {
        return {
          kind: 'refused',
          message:
            'Pairing verification was refused. Request a new code to retry.',
          stale: true,
        };
      }
      // PollDeviceLink consumes device_code on first linked response and returns
      // 401 on any concurrent loser poll; check if another poller already saved
      // the paired device before surfacing a refusal.
      let winnerPaired = await this.checkAlreadyLinkedForSession(session);
      if (!winnerPaired) {
        await Promise.resolve();
        winnerPaired = await this.checkAlreadyLinkedForSession(session);
      }
      if (winnerPaired) {
        if (
          (await readPairingControlEpoch(this.sessionStorage)) !== startEpoch
        ) {
          return {
            kind: 'refused',
            message:
              'Pairing verification was refused. Request a new code to retry.',
            stale: true,
          };
        }
        return { kind: 'linked', device: winnerPaired };
      }
      await clearPendingPairingIfMatches(
        this.sessionStorage,
        session.start.device_code,
      );
      const isStale =
        (await readPairingControlEpoch(this.sessionStorage)) !== startEpoch;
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
        ...(isStale ? { stale: true } : {}),
      };
    }

    if (!response.ok || !data) {
      const isStale =
        (await readPairingControlEpoch(this.sessionStorage)) !== startEpoch;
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
        ...(isStale ? { stale: true } : {}),
      };
    }

    switch (data.status) {
      case 'pending': {
        const isStale =
          (await readPairingControlEpoch(this.sessionStorage)) !== startEpoch;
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
          ...(isStale ? { stale: true } : {}),
        };
      }
      case 'linked': {
        if (!data.credential || !data.device_id || !data.account_id) {
          const isStale =
            (await readPairingControlEpoch(this.sessionStorage)) !== startEpoch;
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
            message:
              'Pairing succeeded but the server returned an incomplete device record.',
            ...(isStale ? { stale: true } : {}),
          };
        }
        // Only discard a single-use server credential when an explicit user
        // control action (startPairing/cancelPairing/unpair) bumped the epoch;
        // passive local clock expiry clearing pendingPairing must NOT drop it.
        if (
          (await readPairingControlEpoch(this.sessionStorage)) !== startEpoch
        ) {
          return {
            kind: 'error',
            message: 'Pairing session was cancelled or replaced.',
            stale: true,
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
        await Promise.all([
          writePairedDevice(this.storage, record),
          clearPendingPairingIfMatches(
            this.sessionStorage,
            session.start.device_code,
          ),
        ]);
        if (
          (await readPairingControlEpoch(this.sessionStorage)) !== startEpoch
        ) {
          const currentPaired = await readPairedDevice(this.storage, this.now());
          if (
            currentPaired &&
            currentPaired.device_id === record.device_id &&
            currentPaired.credential === record.credential
          ) {
            await clearPairedDevice(this.storage);
          }
          return {
            kind: 'error',
            message: 'Pairing session was cancelled or replaced.',
            stale: true,
          };
        }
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

  async cancelPairing(): Promise<void> {
    await bumpPairingControlEpoch(this.sessionStorage);
    await clearPendingPairing(this.sessionStorage);
    await clearLastPairingOutcome(this.sessionStorage);
    this.logger.emit(
      createShellLogEvent(
        {
          action: 'pair_cancel',
          outcome: 'pair_cleared',
          transport: 'unpaired',
        },
        this.buildInfo,
      ),
    );
  }

  async unpair(): Promise<void> {
    await bumpPairingControlEpoch(this.sessionStorage);
    await clearPendingPairing(this.sessionStorage);
    await clearPairedDevice(this.storage);
    await clearLastPairingOutcome(this.sessionStorage);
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
