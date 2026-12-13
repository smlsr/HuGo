import { describe, expect, it, vi } from 'vitest';
import {
  ExtensionConnection,
  InMemoryExtensionStorage,
  MemoryOriginPermissionManager,
  UnavailableNativeMessagingTransport,
  writeCloudBaseUrl,
  writePairedDevice,
  type NativeHostRequest,
  type NativeHostResponse,
  type NativeMessagingTransport,
} from '../../core/index.ts';
import { ExtensionApiClient } from '../../send/client.ts';
import { ExtensionMcpOAuthHelper, type WebAuthFlowAdapter } from '../oauth.ts';
import type { ExtrasLogEntry } from '../logging.ts';

async function createPairedApi(options: {
  nativeOnline?: boolean;
  onNativeSend?: (payload: NativeHostRequest) => Promise<NativeHostResponse<unknown>>;
  onFetch?: typeof fetch;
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

  const permissions = new MemoryOriginPermissionManager({ initiallyGranted: ['https://hugo.localtest.me'] });
  const nativeTransport: NativeMessagingTransport = options.nativeOnline
    ? {
        send: async <T = unknown>(_host: string, req: NativeHostRequest): Promise<NativeHostResponse<T>> => {
          if (req.type === 'ping') {
            return {
              id: req.id,
              ok: true,
              status: 200,
              version: '0.1.0.99.abcdef123',
            } as NativeHostResponse<T>;
          }
          if (options.onNativeSend) {
            return (await options.onNativeSend(req)) as NativeHostResponse<T>;
          }
          return { id: req.id, ok: false, status: 404 };
        },
      }
    : new UnavailableNativeMessagingTransport();

  const connection = new ExtensionConnection({
    storage,
    permissions,
    fetchFn: options.onFetch,
    nativeTransport,
  });
  const api = new ExtensionApiClient({
    storage,
    connection,
    permissions,
    fetchFn: options.onFetch,
    nativeTransport,
  });
  return { storage, api };
}

describe('EXT-EXTRAS MCP OAuth sign-in helper', () => {
  it('AC2: when the person closes the OAuth window, no token is stored and the server stays signed out', async () => {
    const callbackSpy = vi.fn();
    const { storage, api } = await createPairedApi({
      onFetch: async (input, init) => {
        const url = typeof input === 'string' ? input : input.toString();
        if (url.includes('/oauth/start') && init?.method === 'POST') {
          return new Response(
            JSON.stringify({
              server_id: 'mcp_linear_01',
              authorization_url: 'https://auth.acme.test/authorize?client_id=hugo&state=st_close_test',
              state: 'st_close_test',
              redirect_uri: 'https://hugo-ext.chromiumapp.org/mcp-oauth',
              callback_mode: 'cloud',
              expires_at: '2026-12-12T16:00:00Z',
            }),
            { status: 200, headers: { 'Content-Type': 'application/json' } },
          );
        }
        if (url.includes('/mcp/oauth/callback')) {
          callbackSpy(url);
          return new Response(JSON.stringify({ status: 'connected', server_id: 'mcp_linear_01' }), {
            status: 200,
          });
        }
        return new Response('unexpected', { status: 404 });
      },
    });

    const storageSetSpy = vi.spyOn(storage, 'set');
    const logs: ExtrasLogEntry[] = [];

    // Case A: launchWebAuthFlow rejects when user closes window.
    const identityRejected: WebAuthFlowAdapter = {
      getRedirectURL: () => 'https://hugo-ext.chromiumapp.org/mcp-oauth',
      launchWebAuthFlow: async () => {
        throw new Error('The user did not approve access.');
      },
    };

    const helperA = new ExtensionMcpOAuthHelper({
      api,
      identity: identityRejected,
      logger: (entry) => logs.push(entry),
    });

    const resA = await helperA.completeMcpOAuth({
      serverId: 'mcp_linear_01',
      accountId: 'acct_acme',
      botId: 'bot_atlas',
    });

    expect(resA.ok).toBe(false);
    expect(resA.status).toBe('signed_out');
    if (!resA.ok) {
      expect(resA.reason).toBe('cancelled');
    }
    expect(callbackSpy).not.toHaveBeenCalled();
    expect(storageSetSpy).not.toHaveBeenCalled();
    expect(logs.some((l) => l.outcome === 'oauth_cancelled')).toBe(true);

    // Case B: launchWebAuthFlow resolves with undefined (window dismissed).
    const identityEmpty: WebAuthFlowAdapter = {
      getRedirectURL: () => 'https://hugo-ext.chromiumapp.org/mcp-oauth',
      launchWebAuthFlow: async () => undefined,
    };
    const helperB = new ExtensionMcpOAuthHelper({ api, identity: identityEmpty });
    const resB = await helperB.completeMcpOAuth({ serverId: 'mcp_linear_01' });

    expect(resB.ok).toBe(false);
    expect(resB.status).toBe('signed_out');
    if (!resB.ok) {
      expect(resB.reason).toBe('cancelled');
    }
    expect(callbackSpy).not.toHaveBeenCalled();
    expect(storageSetSpy).not.toHaveBeenCalled();
  });

  it('hands authorization code and state directly to hugod via native messaging without storing tokens in extension storage', async () => {
    const nativeCalls: NativeHostRequest[] = [];
    const { storage, api } = await createPairedApi({
      nativeOnline: true,
      onNativeSend: async (payload) => {
        nativeCalls.push(payload);
        if (payload.path === '/api/v1/mcp/servers/mcp_github_01/oauth/start') {
          return {
            id: payload.id,
            ok: true,
            status: 200,
            body: {
              server_id: 'mcp_github_01',
              authorization_url: 'https://auth.acme.test/authorize?client_id=hugo&state=st_good_123',
              state: 'st_good_123',
              redirect_uri: 'https://hugo-ext.chromiumapp.org/mcp-oauth',
              callback_mode: 'local_loopback',
              expires_at: '2026-12-12T16:00:00Z',
            },
          };
        }
        if (
          payload.path === '/api/v1/mcp/oauth/callback' &&
          payload.query?.state === 'st_good_123' &&
          payload.query?.code === 'secret_auth_code_999'
        ) {
          return {
            id: payload.id,
            ok: true,
            status: 200,
            body: {
              status: 'connected',
              server_id: 'mcp_github_01',
              client_id: 'hugo',
              scopes: ['mcp:tools'],
              has_refresh: true,
            },
          };
        }
        return { id: payload.id, ok: false, status: 404, error: { code: 'not_found', message: 'not found' } };
      },
    });

    const storageSetSpy = vi.spyOn(storage, 'set');
    const logs: ExtrasLogEntry[] = [];
    const identity: WebAuthFlowAdapter = {
      getRedirectURL: () => 'https://hugo-ext.chromiumapp.org/mcp-oauth',
      launchWebAuthFlow: async () =>
        'https://hugo-ext.chromiumapp.org/mcp-oauth?state=st_good_123&code=secret_auth_code_999',
    };

    const helper = new ExtensionMcpOAuthHelper({
      api,
      identity,
      logger: (entry) => logs.push(entry),
    });

    const res = await helper.completeMcpOAuth({
      serverId: 'mcp_github_01',
      scopes: ['mcp:tools'],
      accountId: 'acct_acme',
      botId: 'bot_atlas',
    });

    expect(res.ok).toBe(true);
    expect(res.status).toBe('connected');
    expect(nativeCalls.length).toBe(2);
    expect(nativeCalls[1].path).toBe('/api/v1/mcp/oauth/callback');
    expect(nativeCalls[1].query).toEqual({
      state: 'st_good_123',
      code: 'secret_auth_code_999',
    });
    expect(storageSetSpy).not.toHaveBeenCalled();
    // Never log authorization codes or tokens.
    expect(JSON.stringify(logs)).not.toContain('secret_auth_code_999');
    expect(logs.some((l) => l.outcome === 'oauth_connected')).toBe(true);
  });

  it('rejects OAuth state mismatch and access_denied without calling callback', async () => {
    const callbackSpy = vi.fn();
    const { api } = await createPairedApi({
      onFetch: async (input) => {
        const url = typeof input === 'string' ? input : input.toString();
        if (url.includes('/oauth/start')) {
          return new Response(
            JSON.stringify({
              server_id: 'mcp_slack_01',
              authorization_url: 'https://auth.acme.test/authorize?state=st_expected',
              state: 'st_expected',
              redirect_uri: 'https://hugo-ext.chromiumapp.org/mcp-oauth',
              callback_mode: 'cloud',
              expires_at: '2026-12-12T16:00:00Z',
            }),
            { status: 200, headers: { 'Content-Type': 'application/json' } },
          );
        }
        callbackSpy(url);
        return new Response('should not run', { status: 500 });
      },
    });

    const mismatchHelper = new ExtensionMcpOAuthHelper({
      api,
      identity: {
        getRedirectURL: () => 'https://hugo-ext.chromiumapp.org/mcp-oauth',
        launchWebAuthFlow: async () =>
          'https://hugo-ext.chromiumapp.org/mcp-oauth?state=st_tampered&code=abc',
      },
    });
    const mismatchRes = await mismatchHelper.completeMcpOAuth({ serverId: 'mcp_slack_01' });
    expect(mismatchRes.ok).toBe(false);
    expect(mismatchRes.status).toBe('signed_out');
    if (!mismatchRes.ok) expect(mismatchRes.reason).toBe('state_mismatch');

    const deniedHelper = new ExtensionMcpOAuthHelper({
      api,
      identity: {
        getRedirectURL: () => 'https://hugo-ext.chromiumapp.org/mcp-oauth',
        launchWebAuthFlow: async () =>
          'https://hugo-ext.chromiumapp.org/mcp-oauth?error=access_denied&error_description=Denied',
      },
    });
    const deniedRes = await deniedHelper.completeMcpOAuth({ serverId: 'mcp_slack_01' });
    expect(deniedRes.ok).toBe(false);
    expect(deniedRes.status).toBe('signed_out');
    if (!deniedRes.ok) expect(deniedRes.reason).toBe('authorization_denied');

    expect(callbackSpy).not.toHaveBeenCalled();
  });
});
