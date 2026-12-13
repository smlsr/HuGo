import { describe, expect, it } from 'vitest';
import {
  ExtensionConnection,
  InMemoryExtensionStorage,
  MemoryOriginPermissionManager,
  UnavailableNativeMessagingTransport,
  writeCloudBaseUrl,
  writePairedDevice,
} from '../../core/index.ts';
import { ExtensionApiClient } from '../../send/client.ts';
import {
  PageRuleStore,
  matchPageRulePattern,
  resolveExtrasTargetTab,
  watchThisPage,
  type PageRule,
} from '../rules.ts';

const SAMPLE_RULES: PageRule[] = [
  {
    id: 'rule_crm_leads',
    name: 'CRM Leads Export',
    urlPattern: 'https://hugo.localtest.me/fake/sites/crm*',
    botId: 'bot_atlas',
    skillId: 'skl_crm_01',
    skillName: 'export-crm-leads',
    enabled: true,
    source: 'user',
  },
  {
    id: 'rule_disabled',
    name: 'Disabled Rule',
    urlPattern: 'https://hugo.localtest.me/fake/sites/crm*',
    botId: 'bot_atlas',
    skillId: 'skl_off',
    skillName: 'old-skill',
    enabled: false,
    source: 'user',
  },
  {
    id: 'rule_vendor_glob',
    name: 'Invoice Triage',
    urlPattern: '*.acme.test/invoices/*',
    botId: 'bot_atlas',
    skillId: 'skl_inv_01',
    skillName: 'triage-invoices',
    enabled: true,
    source: 'plugin',
  },
];

describe('EXT-EXTRAS page rules and watch-this-page shortcut', () => {
  it('matches configured page rules on allowed sites and refuses blocked sites', async () => {
    expect(matchPageRulePattern('https://hugo.localtest.me/fake/sites/crm*', 'https://hugo.localtest.me/fake/sites/crm/leads')).toBe(true);
    expect(matchPageRulePattern('*.acme.test/invoices/*', 'https://billing.acme.test/invoices/2026')).toBe(true);
    expect(matchPageRulePattern('*.chase.com/*', 'https://secure.chase.com/accounts')).toBe(false);
    expect(matchPageRulePattern('chrome://*', 'chrome://settings')).toBe(false);

    const storage = new InMemoryExtensionStorage();
    const store = new PageRuleStore({ storage, defaultRules: SAMPLE_RULES });

    const crmMatch = await store.matchUrl('https://hugo.localtest.me/fake/sites/crm/leads', {
      botId: 'bot_atlas',
    });
    expect(crmMatch.blocked).toBe(false);
    expect(crmMatch.matches.map((r) => r.id)).toEqual(['rule_crm_leads']);

    const invoiceMatch = await store.matchUrl('https://billing.acme.test/invoices/42', {
      botId: 'bot_atlas',
    });
    expect(invoiceMatch.blocked).toBe(false);
    expect(invoiceMatch.matches.map((r) => r.id)).toEqual(['rule_vendor_glob']);

    const blockedMatch = await store.matchUrl('https://vault.1password.com/items', {
      botId: 'bot_atlas',
    });
    expect(blockedMatch.blocked).toBe(true);
    expect(blockedMatch.matches).toEqual([]);
  });

  it('watchThisPage creates a watch routine with sanitized URL, Idempotency-Key, and blocklist enforcement', async () => {
    const storage = new InMemoryExtensionStorage();
    await writeCloudBaseUrl(storage, 'https://hugo.localtest.me');
    await writePairedDevice(storage, {
      device_id: 'dev_ext_1',
      account_id: 'acct_acme',
      token_type: 'Bearer',
      credential: 'tok_ext_1',
      cloud_base_url: 'https://hugo.localtest.me',
      expires_at: '2099-01-01T00:00:00Z',
      linked_at: '2026-12-12T00:00:00Z',
    });

    const sent: Array<{ url: string; headers: Record<string, string>; body: Record<string, unknown> }> = [];
    const fakeFetch: typeof fetch = async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const headers = Object.fromEntries(new Headers(init?.headers).entries());
      const body = JSON.parse(String(init?.body ?? '{}')) as Record<string, unknown>;
      sent.push({ url, headers, body });
      return new Response(
        JSON.stringify({
          id: 'rtn_watch_01',
          bot_id: 'bot_atlas',
          name: body.name,
          enabled: true,
          workflow_mode: 'single',
          triggers: body.triggers,
        }),
        { status: 201, headers: { 'Content-Type': 'application/json' } },
      );
    };

    const permissions = new MemoryOriginPermissionManager({ initiallyGranted: ['https://hugo.localtest.me'] });
    const nativeTransport = new UnavailableNativeMessagingTransport();
    const connection = new ExtensionConnection({
      storage,
      permissions,
      fetchFn: fakeFetch,
      nativeTransport,
    });
    const api = new ExtensionApiClient({
      storage,
      connection,
      permissions,
      fetchFn: fakeFetch,
      nativeTransport,
    });

    // Refuses blocked site.
    const blocked = await watchThisPage(api, {
      botId: 'bot_atlas',
      url: 'https://secure.chase.com/dashboard',
    });
    expect(blocked.ok).toBe(false);
    if (!blocked.ok) expect(blocked.reason).toBe('blocked_site');

    // Refuses out-of-range watch interval (<5m or >24h).
    const tooFast = await watchThisPage(api, {
      botId: 'bot_atlas',
      url: 'https://hugo.localtest.me/fake/sites/crm/leads',
      interval: '1m',
    });
    expect(tooFast.ok).toBe(false);
    if (!tooFast.ok) expect(tooFast.reason).toBe('invalid_interval');

    // Refuses URLs with embedded credentials (site policy Finding #6).
    const credBlocked = await watchThisPage(api, {
      botId: 'bot_atlas',
      url: 'https://user:secret@hugo.localtest.me/fake/sites/crm/leads?token=abc&view=open',
      title: 'CRM Leads',
      interval: '15m',
      accountId: 'acct_acme',
    });
    expect(credBlocked.ok).toBe(false);
    if (!credBlocked.ok) expect(credBlocked.reason).toBe('blocked_site');

    // Succeeds on allowed site and strips sensitive query params & fragments.
    const created = await watchThisPage(api, {
      botId: 'bot_atlas',
      url: 'https://hugo.localtest.me/fake/sites/crm/leads?token=abc&view=open#secret_hash',
      title: 'CRM Leads',
      interval: '15m',
      accountId: 'acct_acme',
    });
    expect(created.ok).toBe(true);
    if (created.ok) {
      expect(created.routine.id).toBe('rtn_watch_01');
      expect(created.sanitizedUrl).toBe('https://hugo.localtest.me/fake/sites/crm/leads?view=open');
      expect(created.sanitizedUrl).not.toContain('secret');
      expect(created.sanitizedUrl).not.toContain('abc');
    }

    expect(sent).toHaveLength(1);
    expect(sent[0].url).toBe('https://hugo.localtest.me/api/v1/bots/bot_atlas/routines');
    expect(sent[0].headers['idempotency-key']).toBeTruthy();
    expect(sent[0].body.workflow_mode).toBe('single');
    expect(sent[0].body.triggers).toEqual([
      {
        kind: 'watch',
        spec: {
          source: 'url',
          url: 'https://hugo.localtest.me/fake/sites/crm/leads?view=open',
          interval: '15m',
          owner: 'cloud',
        },
      },
    ]);
  });

  it('Bugbot R2 regression (#5): resolveExtrasTargetTab supports ?tabUrl/?tabId, skips extras.html itself, and surfaces restricted chrome:// URLs directly', async () => {
    // 1. Explicit ?tabUrl=
    const byUrl = await resolveExtrasTargetTab({
      search: '?tabUrl=chrome%3A%2F%2Fsettings%2Fpasswords&tabTitle=Passwords',
      selfUrl: 'chrome-extension://ext123/extras.html',
    });
    expect(byUrl).toEqual({
      url: 'chrome://settings/passwords',
      title: 'Passwords',
    });

    // 2. Explicit ?tabId=
    const byId = await resolveExtrasTargetTab({
      search: '?tabId=42',
      selfUrl: 'chrome-extension://ext123/extras.html',
      chromeTabs: {
        async get(id) {
          return id === 42
            ? { id: 42, url: 'chrome://extensions', title: 'Extensions' }
            : undefined;
        },
      },
    });
    expect(byId).toEqual({ url: 'chrome://extensions', title: 'Extensions' });

    // 3. Current window active tab is restricted chrome:// — surface directly, do NOT fall through to other window!
    let queriedNormalOtherWindow = false;
    const restrictedCurrent = await resolveExtrasTargetTab({
      search: '',
      selfUrl: 'chrome-extension://ext123/extras.html',
      chromeTabs: {
        async query(q) {
          if (q.currentWindow && q.active) {
            return [{ id: 1, url: 'chrome://settings', title: 'Settings' }];
          }
          if (q.lastFocusedWindow) {
            queriedNormalOtherWindow = true;
            return [{ id: 9, url: 'https://example.com', title: 'Other Window' }];
          }
          return [];
        },
      },
    });
    expect(restrictedCurrent).toEqual({ url: 'chrome://settings', title: 'Settings' });
    expect(queriedNormalOtherWindow).toBe(false);

    // 4. Current window active tab IS chrome-extension://.../extras.html — skip itself and inspect same window's restricted tab
    const selfActive = await resolveExtrasTargetTab({
      search: '',
      selfUrl: 'chrome-extension://ext123/extras.html',
      chromeTabs: {
        async query(q) {
          if (q.currentWindow && q.active) {
            return [{ id: 2, url: 'chrome-extension://ext123/extras.html', title: 'Extras' }];
          }
          if (q.currentWindow && !q.active) {
            return [
              { id: 2, url: 'chrome-extension://ext123/extras.html', title: 'Extras', lastAccessed: 200 },
              { id: 3, url: 'chrome://flags', title: 'Experiments', lastAccessed: 150 },
            ];
          }
          return [{ id: 9, url: 'https://other-window.example.com', title: 'Other' }];
        },
      },
    });
    expect(selfActive).toEqual({ url: 'chrome://flags', title: 'Experiments' });
  });

  it('Bugbot R3a (#3): resolveExtrasTargetTab treats empty/undefined tab URL as non-self and does not fall through to other tabs or windows', async () => {
    let queriedAllCurrentTabs = false;
    let queriedNormalOtherWindow = false;
    const unexposedActive = await resolveExtrasTargetTab({
      search: '',
      selfUrl: 'chrome-extension://ext123/extras.html',
      chromeTabs: {
        async query(q) {
          if (q.currentWindow && q.active) {
            return [{ id: 1, url: undefined, title: 'Restricted Active Tab' }];
          }
          if (q.currentWindow && !q.active) {
            queriedAllCurrentTabs = true;
            return [{ id: 2, url: 'https://unrelated.example.com', title: 'Other Tab', lastAccessed: 999 }];
          }
          if (q.lastFocusedWindow) {
            queriedNormalOtherWindow = true;
            return [{ id: 9, url: 'https://other-window.example.com', title: 'Other Window' }];
          }
          return [];
        },
      },
    });
    expect(unexposedActive).toEqual({ url: '', title: 'Restricted Active Tab' });
    expect(queriedAllCurrentTabs).toBe(false);
    expect(queriedNormalOtherWindow).toBe(false);

    // Empty activeInCurrent still falls through to normalActive in another window.
    const emptyActive = await resolveExtrasTargetTab({
      search: '',
      selfUrl: 'chrome-extension://ext123/extras.html',
      chromeTabs: {
        async query(q) {
          if (q.currentWindow) {
            return [];
          }
          if (q.lastFocusedWindow) {
            return [{ id: 9, url: 'https://crm.acme.test/leads', title: 'CRM' }];
          }
          return [];
        },
      },
    });
    expect(emptyActive).toEqual({ url: 'https://crm.acme.test/leads', title: 'CRM' });
  });
});
