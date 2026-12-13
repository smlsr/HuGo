import { describe, expect, it } from 'vitest';
import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import {
  ExtensionConnection,
  InMemoryExtensionStorage,
  MemoryOriginPermissionManager,
  UnavailableNativeMessagingTransport,
  writeCloudBaseUrl,
  writePairedDevice,
} from '../../core/index.ts';
import { ExtensionApiClient } from '../../send/client.ts';
import { ExtensionExtrasPanel } from '../panel.tsx';
import { PageRuleStore, type PageRule } from '../rules.ts';
import type { WebAuthFlowAdapter } from '../oauth.ts';

async function buildApi(handlers: {
  permissions?: Array<{ obj: string; act: string }>;
  failPermissions?: boolean;
  onRequest?: (req: { url: string; method: string; body: Record<string, unknown> | null }) => void;
}) {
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

  const fakeFetch: typeof fetch = async (input, init) => {
    const url = typeof input === 'string' ? input : input.toString();
    const method = init?.method ?? 'GET';
    const body =
      typeof init?.body === 'string' && init.body.trim().startsWith('{')
        ? (JSON.parse(init.body) as Record<string, unknown>)
        : null;
    handlers.onRequest?.({ url, method, body });

    if (url.endsWith('/api/v1/me/permissions')) {
      if (handlers.failPermissions) {
        return new Response(JSON.stringify({ detail: 'server error' }), { status: 500 });
      }
      return new Response(
        JSON.stringify({
          account_id: 'acct_acme',
          role: 'owner',
          permissions: handlers.permissions ?? [
            { obj: 'teach', act: 'write' },
            { obj: 'mcp_server', act: 'write' },
            { obj: 'routine', act: 'write' },
            { obj: 'conversation', act: 'write' },
          ],
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }
    if (url.endsWith('/teach/sessions') && method === 'POST') {
      return new Response(
        JSON.stringify({ id: 'tch_ui_1', bot_id: 'bot_atlas', status: 'recording', target_mode: 'extension' }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }
    if (url.endsWith('/teach/sessions/tch_ui_1/stop') && method === 'POST') {
      return new Response(
        JSON.stringify({
          id: 'tch_ui_1',
          status: 'drafted',
          draft: { name: 'export-crm-leads', steps_count: 3 },
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }
    if (url.endsWith('/teach/sessions/tch_ui_1/save') && method === 'POST') {
      return new Response(
        JSON.stringify({ id: 'tch_ui_1', status: 'saved', skill_id: 'skl_1' }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }
    if (url.includes('/oauth/start') && method === 'POST') {
      return new Response(
        JSON.stringify({
          server_id: 'mcp_linear',
          authorization_url: 'https://auth.acme.test/authorize?state=st_ui_1',
          state: 'st_ui_1',
          redirect_uri: 'https://hugo-ext.chromiumapp.org/mcp-oauth',
          callback_mode: 'cloud',
          expires_at: '2026-12-12T16:00:00Z',
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }
    if (url.endsWith('/bots/bot_atlas/routines') && method === 'POST') {
      return new Response(
        JSON.stringify({ id: 'rtn_1', name: 'Watch: CRM Leads', enabled: true }),
        { status: 201, headers: { 'Content-Type': 'application/json' } },
      );
    }
    if (url.endsWith('/bots/bot_atlas/conversations') && method === 'POST') {
      return new Response(JSON.stringify({ id: 'conv_1' }), {
        status: 201,
        headers: { 'Content-Type': 'application/json' },
      });
    }
    if (url.endsWith('/conversations/conv_1/messages') && method === 'POST') {
      return new Response(JSON.stringify({ id: 'msg_1', role: 'user', content: 'ok' }), {
        status: 201,
        headers: { 'Content-Type': 'application/json' },
      });
    }
    return new Response('not found', { status: 404 });
  };

  const permissions = new MemoryOriginPermissionManager({ initiallyGranted: ['https://hugo.localtest.me'] });
  const nativeTransport = new UnavailableNativeMessagingTransport();
  const connection = new ExtensionConnection({
    storage,
    permissions,
    fetchFn: fakeFetch,
    nativeTransport,
  });
  return {
    api: new ExtensionApiClient({
      storage,
      connection,
      permissions,
      fetchFn: fakeFetch,
      nativeTransport,
    }),
    storage,
  };
}

const CRM_RULE: PageRule = {
  id: 'rule_crm',
  name: 'CRM Leads',
  urlPattern: 'https://hugo.localtest.me/fake/sites/crm*',
  botId: 'bot_atlas',
  skillId: 'skl_crm',
  skillName: 'export-crm-leads',
  enabled: true,
  source: 'user',
};

describe('EXT-EXTRAS panel UI states and interactions', () => {
  it('AC4: renders loading, offline, error, empty, and ready states with Casbin gating and working clickables', async () => {
    const user = userEvent.setup();
    const { api, storage } = await buildApi({});
    const ruleStore = new PageRuleStore({ storage, defaultRules: [CRM_RULE] });

    // 1. Offline state
    const offlineView = render(
      <ExtensionExtrasPanel
        api={api}
        botId="bot_atlas"
        currentTabUrl="https://hugo.localtest.me/fake/sites/crm"
        ruleStore={ruleStore}
        isOnline={() => false}
      />,
    );
    expect(screen.getByTestId('ext-extras-offline')).toBeTruthy();
    expect(screen.getByTestId('ui-version')).toBeTruthy();
    offlineView.unmount();

    // 2. Error state
    const failing = await buildApi({ failPermissions: true });
    const errorView = render(
      <ExtensionExtrasPanel
        api={failing.api}
        botId="bot_atlas"
        currentTabUrl="https://hugo.localtest.me/fake/sites/crm"
        ruleStore={new PageRuleStore({ storage: failing.storage })}
      />,
    );
    await waitFor(() => expect(screen.getByTestId('ext-extras-error')).toBeTruthy());
    expect(screen.getByTestId('ext-extras-retry')).toBeTruthy();
    errorView.unmount();

    // 3. Empty state (no permissions, no rules, no servers)
    const emptyApi = await buildApi({ permissions: [] });
    const emptyView = render(
      <ExtensionExtrasPanel
        api={emptyApi.api}
        botId="bot_atlas"
        currentTabUrl="https://example.com"
        ruleStore={new PageRuleStore({ storage: emptyApi.storage })}
      />,
    );
    await waitFor(() => expect(screen.getByTestId('ext-extras-empty')).toBeTruthy());
    emptyView.unmount();

    // 4. Ready state — exercise Teach, cancelled OAuth, Rule skill offer, and Watch This Page.
    const cancelledIdentity: WebAuthFlowAdapter = {
      getRedirectURL: () => 'https://hugo-ext.chromiumapp.org/mcp-oauth',
      launchWebAuthFlow: async () => {
        throw new Error('The user did not approve access.');
      },
    };

    render(
      <ExtensionExtrasPanel
        api={api}
        botId="bot_atlas"
        currentTabUrl="https://hugo.localtest.me/fake/sites/crm/leads"
        currentTabTitle="CRM Leads"
        ruleStore={ruleStore}
        identity={cancelledIdentity}
        mcpServers={[{ id: 'mcp_linear', name: 'Linear', status: 'signed_out' }]}
        getRecordedEvents={() => [
          {
            at: '2026-12-12T10:00:00.000Z',
            kind: 'click',
            url: 'https://hugo.localtest.me/fake/sites/crm/leads',
            target: { role: 'button', name: 'Export', test_id: 'crm-export-btn' },
          },
        ]}
      />,
    );

    await waitFor(() => expect(screen.getByTestId('ext-extras-ready')).toBeTruthy());
    expect(screen.getByTestId('ui-version')).toBeTruthy();

    // Teach flow: start -> protected toggle -> stop -> save -> run skill.
    await user.type(screen.getByTestId('ext-teach-goal'), 'Export CRM leads');
    await user.click(screen.getByTestId('ext-teach-start'));
    await waitFor(() => expect(screen.getByTestId('ext-teach-stop')).toBeTruthy());

    await user.click(screen.getByTestId('ext-teach-protected-toggle'));
    expect(screen.getByTestId('ext-teach-protected-toggle').textContent).toContain('On');

    await user.click(screen.getByTestId('ext-teach-stop'));
    await waitFor(() => expect(screen.getByTestId('ext-teach-save')).toBeTruthy());

    await user.click(screen.getByTestId('ext-teach-save'));
    await waitFor(() => expect(screen.getByTestId('ext-teach-run-skill')).toBeTruthy());

    await user.click(screen.getByTestId('ext-teach-run-skill'));
    await waitFor(() =>
      expect(screen.getByTestId('ext-teach-status').textContent).toContain('Started skill'),
    );

    // OAuth window closed keeps Linear Signed out.
    await user.click(screen.getByTestId('ext-oauth-connect-mcp_linear'));
    await waitFor(() =>
      expect(screen.getByTestId('ext-oauth-status').textContent).toContain('stays signed out'),
    );
    expect(screen.getByTestId('ext-oauth-server-mcp_linear').textContent).toContain('Signed out');

    // Page rule offer click.
    await user.click(screen.getByTestId('ext-rule-run-rule_crm'));
    await waitFor(() =>
      expect(screen.getByTestId('ext-rules-status').textContent).toContain('export-crm-leads'),
    );

    // Watch this page shortcut.
    await user.click(screen.getByTestId('ext-watch-page'));
    await waitFor(() => expect(screen.getByTestId('ext-watch-created')).toBeTruthy());
  });

  it('Bugbot R2 regression (#4): shows loading when botLoading=true and disables Teach/Watch/skill controls without falling back to atlas when botId is empty', async () => {
    const { api, storage } = await buildApi({});
    const ruleStore = new PageRuleStore({ storage, defaultRules: [CRM_RULE] });

    // Loading bot state
    const loadingView = render(
      <ExtensionExtrasPanel
        api={api}
        botId=""
        botLoading={true}
        currentTabUrl="https://hugo.localtest.me/fake/sites/crm/leads"
        ruleStore={ruleStore}
      />,
    );
    expect(screen.getByTestId('ext-extras-loading')).toBeTruthy();
    loadingView.unmount();

    // Empty botId state: no 'atlas' default, shows ext-extras-no-bot, disables Teach/Watch/skill buttons
    const anyBotRuleStore = new PageRuleStore({
      storage,
      defaultRules: [{ ...CRM_RULE, id: 'rule_any', botId: '' }],
    });
    render(
      <ExtensionExtrasPanel
        api={api}
        botId="   "
        currentTabUrl="https://hugo.localtest.me/fake/sites/crm/leads"
        ruleStore={anyBotRuleStore}
      />,
    );
    await waitFor(() => expect(screen.getByTestId('ext-extras-ready')).toBeTruthy());
    expect(screen.getByTestId('ext-extras-no-bot')).toBeTruthy();
    expect(screen.getByTestId('ext-extras-ready').textContent).not.toContain('Bot: atlas');
    expect(screen.getByTestId('ext-teach-start')).toBeDisabled();
    expect(screen.getByTestId('ext-teach-goal')).toBeDisabled();
    expect(screen.getByTestId('ext-watch-page')).toBeDisabled();
    expect(screen.getByTestId('ext-rule-run-rule_any')).toBeDisabled();
  });

  it('Bugbot R3a (#4): guards loadPanel with a monotonic request counter so a stale earlier load cannot overwrite newer matchedRules', async () => {
    const { api, storage } = await buildApi({});
    const ruleStore = new PageRuleStore({ storage, defaultRules: [CRM_RULE] });

    let resolveStaleMatch!: (value: Awaited<ReturnType<PageRuleStore['matchUrl']>>) => void;
    const origMatchUrl = ruleStore.matchUrl.bind(ruleStore);
    let callCount = 0;
    ruleStore.matchUrl = (rawUrl, options) => {
      callCount += 1;
      if (callCount === 1) {
        return new Promise((resolve) => {
          resolveStaleMatch = resolve;
        });
      }
      return origMatchUrl(rawUrl, options);
    };

    const view = render(
      <ExtensionExtrasPanel
        api={api}
        botId=""
        currentTabUrl=""
        ruleStore={ruleStore}
      />,
    );
    expect(callCount).toBe(1);

    // Re-render with resolved botId & CRM URL before the initial load settles.
    view.rerender(
      <ExtensionExtrasPanel
        api={api}
        botId="bot_atlas"
        currentTabUrl="https://hugo.localtest.me/fake/sites/crm/leads"
        ruleStore={ruleStore}
      />,
    );

    await waitFor(() => expect(screen.getByTestId('ext-rule-offer-rule_crm')).toBeTruthy());

    // Now resolve the stale first matchUrl call with empty matches and blocked=true.
    resolveStaleMatch({
      url: '',
      blocked: true,
      blockMessage: 'Stale empty URL error',
      matches: [],
    });
    await new Promise((r) => setTimeout(r, 20));

    // Newer matchedRules and unblocked state must remain intact!
    expect(screen.getByTestId('ext-rule-offer-rule_crm')).toBeTruthy();
    expect(screen.queryByTestId('ext-extras-blocked')).toBeNull();
  });

  it('Bugbot R3a (#5): sanitizes currentTabUrl via sanitizeSourceUrl before interpolating into Teach goal and rule skill prompt', async () => {
    const user = userEvent.setup();
    const captured: Array<{ url: string; method: string; body: Record<string, unknown> | null }> = [];
    const { api, storage } = await buildApi({
      onRequest: (req) => captured.push(req),
    });
    const ruleStore = new PageRuleStore({ storage, defaultRules: [CRM_RULE] });

    const sensitiveUrl =
      'https://hugo.localtest.me/fake/sites/crm/leads?token=super_secret_tok&view=open#private-fragment';

    render(
      <ExtensionExtrasPanel
        api={api}
        botId="bot_atlas"
        currentTabUrl={sensitiveUrl}
        currentTabTitle=""
        ruleStore={ruleStore}
      />,
    );

    await waitFor(() => expect(screen.getByTestId('ext-extras-ready')).toBeTruthy());

    // Start Teach without typing a custom goal or providing a tab title -> uses sanitized URL.
    await user.click(screen.getByTestId('ext-teach-start'));
    await waitFor(() => expect(screen.getByTestId('ext-teach-stop')).toBeTruthy());

    const teachStartReq = captured.find((r) => r.url.endsWith('/teach/sessions'));
    expect(teachStartReq?.body?.goal).toBe(
      'Demonstrate task on https://hugo.localtest.me/fake/sites/crm/leads?token=%5BREDACTED%5D&view=open',
    );
    expect(String(teachStartReq?.body?.goal ?? '')).not.toContain('super_secret_tok');
    expect(String(teachStartReq?.body?.goal ?? '')).not.toContain('private-fragment');

    // Run matching rule skill -> prompt uses sanitized URL.
    await user.click(screen.getByTestId('ext-rule-run-rule_crm'));
    await waitFor(() =>
      expect(screen.getByTestId('ext-rules-status').textContent).toContain('export-crm-leads'),
    );

    const msgReq = captured.find((r) => r.url.endsWith('/conversations/conv_1/messages'));
    const sentText = String(msgReq?.body?.text ?? '');
    expect(sentText).toContain(
      'Apply on https://hugo.localtest.me/fake/sites/crm/leads?token=%5BREDACTED%5D&view=open',
    );
    expect(sentText).not.toContain('super_secret_tok');
    expect(sentText).not.toContain('private-fragment');
  });
});
