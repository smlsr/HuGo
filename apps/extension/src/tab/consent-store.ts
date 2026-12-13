import {
  EXTENSION_BUILD_INFO,
  type ExtensionBuildInfo,
} from '../core/buildinfo.ts';
import {
  InMemoryExtensionStorage,
  type ExtensionStorage,
} from '../core/storage.ts';
import {
  evaluateSiteBlocklist,
  type SiteBlockCategory,
} from '../send/blocklist.ts';
import {
  ConsoleTabLogger,
  createTabLogEvent,
  type ExtTabLogger,
} from './logging.ts';

export const TAB_CONSENT_STORAGE_KEY = 'hugo.ext.tab_consents';

export interface TabConsentGrant {
  readonly id: string;
  readonly origin: string;
  readonly tabId: number;
  readonly botId: string;
  readonly botName: string;
  readonly sessionId: string;
  readonly accountId: string;
  readonly grantedAt: string;
  readonly expiresAt?: string;
  readonly revokedAt?: string;
  readonly active: boolean;
}

export type ConsentGrantResult =
  | { readonly ok: true; readonly grant: TabConsentGrant }
  | {
      readonly ok: false;
      readonly code: 'blocked_site' | 'invalid_input';
      readonly category?: SiteBlockCategory;
      readonly reason: string;
    };

export type ConsentCheckResult =
  | { readonly allowed: true; readonly grant: TabConsentGrant }
  | {
      readonly allowed: false;
      readonly code: 'consent_required' | 'blocked_site';
      readonly category?: SiteBlockCategory;
      readonly reason: string;
    };

export type ConsentChangeListener = (grants: readonly TabConsentGrant[]) => void;

export interface TabConsentClient {
  checkConsent(params: {
    readonly url: string;
    readonly tabId: number;
    readonly botId: string;
    readonly sessionId: string;
    readonly runId?: string;
    readonly extraBlockedDomains?: readonly string[];
  }): Promise<ConsentCheckResult>;
  revokeTab(tabId: number): Promise<number>;
  subscribe(listener: ConsentChangeListener): () => void;
}

export interface TabConsentManagerOptions {
  readonly sessionStorage?: ExtensionStorage;
  readonly logger?: ExtTabLogger;
  readonly buildInfo?: ExtensionBuildInfo;
  readonly now?: () => number;
}

function nextGrantId(): string {
  if (typeof globalThis.crypto?.randomUUID === 'function') {
    return `tgrant-${globalThis.crypto.randomUUID()}`;
  }
  return `tgrant-${Date.now()}-${Math.random().toString(16).slice(2)}`;
}

function isExpired(expiresAt: string | undefined, nowMs: number): boolean {
  if (!expiresAt) {
    return false;
  }
  const parsed = Date.parse(expiresAt);
  return Number.isFinite(parsed) && parsed <= nowMs;
}

/**
 * Manages per-site, per-session tab control consent grants in ephemeral
 * session storage. Non-overridable sensitive sites are always rejected before
 * granting or honoring consent, and revocation takes effect immediately.
 */
export class TabConsentManager implements TabConsentClient {
  private readonly storage: ExtensionStorage;
  private readonly logger: ExtTabLogger;
  private readonly buildInfo: ExtensionBuildInfo;
  private readonly now: () => number;
  private readonly listeners = new Set<ConsentChangeListener>();
  private writeQueue: Promise<unknown> = Promise.resolve();

  constructor(options: TabConsentManagerOptions = {}) {
    this.storage = options.sessionStorage ?? new InMemoryExtensionStorage();
    this.logger = options.logger ?? new ConsoleTabLogger();
    this.buildInfo = options.buildInfo ?? EXTENSION_BUILD_INFO;
    this.now = options.now ?? (() => Date.now());
  }

  private runSerialized<T>(fn: () => Promise<T>): Promise<T> {
    const next = this.writeQueue.then(fn, fn);
    this.writeQueue = next.then(
      () => undefined,
      () => undefined,
    );
    return next;
  }

  subscribe(listener: ConsentChangeListener): () => void {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  }

  private async readAll(): Promise<TabConsentGrant[]> {
    const raw = await this.storage.get(TAB_CONSENT_STORAGE_KEY);
    if (!Array.isArray(raw)) {
      return [];
    }
    return raw.filter(
      (item): item is TabConsentGrant =>
        Boolean(item) &&
        typeof item === 'object' &&
        typeof (item as TabConsentGrant).id === 'string' &&
        typeof (item as TabConsentGrant).origin === 'string',
    );
  }

  private async writeAll(grants: readonly TabConsentGrant[]): Promise<void> {
    await this.storage.set(TAB_CONSENT_STORAGE_KEY, [...grants]);
    for (const listener of this.listeners) {
      listener(grants);
    }
  }

  async listAllGrants(): Promise<readonly TabConsentGrant[]> {
    return this.readAll();
  }

  async listActiveGrants(): Promise<readonly TabConsentGrant[]> {
    const nowMs = this.now();
    const all = await this.readAll();
    return all.filter((g) => g.active && !g.revokedAt && !isExpired(g.expiresAt, nowMs));
  }

  async grantConsent(params: {
    readonly url: string;
    readonly tabId: number;
    readonly botId: string;
    readonly botName?: string;
    readonly sessionId: string;
    readonly accountId?: string;
    readonly ttlMs?: number;
    readonly extraBlockedDomains?: readonly string[];
  }): Promise<ConsentGrantResult> {
    return this.runSerialized(async () => {
      const botId = params.botId.trim();
      const sessionId = params.sessionId.trim();
      if (!botId || !sessionId || !Number.isFinite(params.tabId)) {
        return {
          ok: false,
          code: 'invalid_input',
          reason: 'Bot ID, session ID, and tab ID are required to grant consent.',
        };
      }

      const decision = evaluateSiteBlocklist(
        params.url,
        params.extraBlockedDomains,
      );
      if (decision.blocked || !decision.origin) {
        this.logger.emit(
          createTabLogEvent(
            {
              action: 'grant_consent',
              outcome: 'blocked_site',
              account_id: params.accountId,
              bot_id: botId,
              error_code: decision.category ?? 'blocked_site',
            },
            this.buildInfo,
          ),
        );
        return {
          ok: false,
          code: 'blocked_site',
          ...(decision.category ? { category: decision.category } : {}),
          reason:
            decision.reason ??
            'Blocked by non-overridable site policy: consent cannot be granted for this site.',
        };
      }

      const nowMs = this.now();
      const grant: TabConsentGrant = {
        id: nextGrantId(),
        origin: decision.origin,
        tabId: params.tabId,
        botId,
        botName: (params.botName ?? '').trim() || botId,
        sessionId,
        accountId: params.accountId ?? '',
        grantedAt: new Date(nowMs).toISOString(),
        ...(params.ttlMs && params.ttlMs > 0
          ? { expiresAt: new Date(nowMs + params.ttlMs).toISOString() }
          : {}),
        active: true,
      };

      const existing = await this.readAll();
      const filtered = existing.filter(
        (item) =>
          !(
            item.origin === grant.origin &&
            item.tabId === grant.tabId &&
            item.botId === grant.botId &&
            item.sessionId === grant.sessionId
          ),
      );
      await this.writeAll([...filtered, grant]);

      this.logger.emit(
        createTabLogEvent(
          {
            action: 'grant_consent',
            outcome: 'consent_granted',
            account_id: grant.accountId,
            bot_id: grant.botId,
          },
          this.buildInfo,
        ),
      );

      return { ok: true, grant };
    });
  }

  async checkConsent(params: {
    readonly url: string;
    readonly tabId: number;
    readonly botId: string;
    readonly sessionId: string;
    readonly runId?: string;
    readonly extraBlockedDomains?: readonly string[];
  }): Promise<ConsentCheckResult> {
    const decision = evaluateSiteBlocklist(
      params.url,
      params.extraBlockedDomains,
    );
    if (decision.blocked || !decision.origin) {
      this.logger.emit(
        createTabLogEvent(
          {
            action: 'check_consent',
            outcome: 'blocked_site',
            bot_id: params.botId,
            run_id: params.runId,
            error_code: decision.category ?? 'blocked_site',
          },
          this.buildInfo,
        ),
      );
      return {
        allowed: false,
        code: 'blocked_site',
        ...(decision.category ? { category: decision.category } : {}),
        reason:
          decision.reason ??
          'Blocked by non-overridable site policy: tab access is refused.',
      };
    }

    const nowMs = this.now();
    const all = await this.readAll();
    const match = all.find(
      (g) =>
        g.active &&
        !g.revokedAt &&
        !isExpired(g.expiresAt, nowMs) &&
        g.origin === decision.origin &&
        g.tabId === params.tabId &&
        g.botId === params.botId &&
        g.sessionId === params.sessionId,
    );

    if (!match) {
      this.logger.emit(
        createTabLogEvent(
          {
            action: 'check_consent',
            outcome: 'consent_required',
            bot_id: params.botId,
            run_id: params.runId,
            error_code: 'consent_required',
          },
          this.buildInfo,
        ),
      );
      return {
        allowed: false,
        code: 'consent_required',
        reason: `consent_required: explicit per-site consent for ${decision.origin} is required before controlling this tab.`,
      };
    }

    return { allowed: true, grant: match };
  }

  async revokeGrant(grantId: string): Promise<boolean> {
    return this.runSerialized(async () => {
      const all = await this.readAll();
      const revokedAt = new Date(this.now()).toISOString();
      let changed = false;
      let revokedGrant: TabConsentGrant | undefined;
      const next = all.map((g) => {
        if (g.id === grantId && g.active) {
          changed = true;
          revokedGrant = g;
          return { ...g, active: false, revokedAt };
        }
        return g;
      });
      if (changed) {
        await this.writeAll(next);
        this.logger.emit(
          createTabLogEvent(
            {
              action: 'revoke_consent',
              outcome: 'consent_revoked',
              account_id: revokedGrant?.accountId,
              bot_id: revokedGrant?.botId,
            },
            this.buildInfo,
          ),
        );
      }
      return changed;
    });
  }

  async revokeTab(tabId: number): Promise<number> {
    return this.runSerialized(async () => {
      const all = await this.readAll();
      const revokedAt = new Date(this.now()).toISOString();
      let count = 0;
      const next = all.map((g) => {
        if (g.tabId === tabId && g.active) {
          count += 1;
          return { ...g, active: false, revokedAt };
        }
        return g;
      });
      if (count > 0) {
        await this.writeAll(next);
        this.logger.emit(
          createTabLogEvent(
            {
              action: 'revoke_tab',
              outcome: 'consent_revoked',
            },
            this.buildInfo,
          ),
        );
      }
      return count;
    });
  }

  async revokeAll(): Promise<number> {
    return this.runSerialized(async () => {
      const all = await this.readAll();
      const revokedAt = new Date(this.now()).toISOString();
      let count = 0;
      const next = all.map((g) => {
        if (g.active) {
          count += 1;
          return { ...g, active: false, revokedAt };
        }
        return g;
      });
      if (count > 0) {
        await this.writeAll(next);
        this.logger.emit(
          createTabLogEvent(
            {
              action: 'revoke_all',
              outcome: 'consent_revoked',
            },
            this.buildInfo,
          ),
        );
      }
      return count;
    });
  }
}
