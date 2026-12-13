import type { components } from '@hugo/api-client-ts';
import {
  generateIdempotencyKey,
  type ExtensionApiClient,
} from '../send/client.ts';
import { logExtrasEvent, type ExtrasLogSink } from './logging.ts';

export type McpOAuthStartResponse = components['schemas']['McpOAuthStartResponse'];
export type McpOAuthCallbackResult = components['schemas']['McpOAuthCallbackResult'];

export interface WebAuthFlowRequest {
  url: string;
  interactive: boolean;
}

/**
 * Minimal adapter over `chrome.identity.launchWebAuthFlow` and
 * `chrome.identity.getRedirectURL` so OAuth sign-in can be tested cleanly.
 */
export interface WebAuthFlowAdapter {
  getRedirectURL(path?: string): string;
  launchWebAuthFlow(details: WebAuthFlowRequest): Promise<string | undefined>;
}

interface ChromeIdentityLike {
  getRedirectURL?: (path?: string) => string;
  launchWebAuthFlow?: (
    details: WebAuthFlowRequest,
    callback?: (responseUrl?: string) => void,
  ) => Promise<string | undefined> | void;
}

export function createDefaultWebAuthFlowAdapter(): WebAuthFlowAdapter {
  return {
    getRedirectURL(path = 'mcp-oauth'): string {
      const chromeObj = (globalThis as { chrome?: { identity?: ChromeIdentityLike } }).chrome;
      if (typeof chromeObj?.identity?.getRedirectURL === 'function') {
        return chromeObj.identity.getRedirectURL(path);
      }
      return `https://hugo-extension.chromiumapp.org/${path.replace(/^\/+/, '')}`;
    },

    async launchWebAuthFlow(details: WebAuthFlowRequest): Promise<string | undefined> {
      const chromeObj = (
        globalThis as {
          chrome?: {
            identity?: ChromeIdentityLike;
            runtime?: { lastError?: { message?: string } };
          };
        }
      ).chrome;
      const fn = chromeObj?.identity?.launchWebAuthFlow;
      if (typeof fn !== 'function') {
        throw new Error('chrome.identity.launchWebAuthFlow is unavailable in this browser.');
      }
      if (fn.length >= 2) {
        return new Promise<string | undefined>((resolve, reject) => {
          fn(details, (responseUrl?: string) => {
            const errMsg = chromeObj?.runtime?.lastError?.message;
            if (errMsg) {
              reject(new Error(errMsg));
              return;
            }
            resolve(responseUrl);
          });
        });
      }
      const result = await fn(details);
      return typeof result === 'string' ? result : undefined;
    },
  };
}

export interface CompleteMcpOAuthParams {
  serverId: string;
  scopes?: string[];
  clientId?: string;
  resourceMetadataUrl?: string;
  redirectPath?: string;
  accountId?: string;
  botId?: string;
}

export type CompleteMcpOAuthResult =
  | {
      ok: true;
      status: 'connected';
      serverId: string;
      callbackResult: McpOAuthCallbackResult;
    }
  | {
      ok: false;
      status: 'signed_out';
      serverId: string;
      reason:
        | 'cancelled'
        | 'authorization_denied'
        | 'state_mismatch'
        | 'missing_code'
        | 'invalid_authorization_url'
        | 'invalid_redirect_url'
        | 'callback_failed'
        | 'start_failed';
      oauthError?: string;
      message: string;
    };

export interface ExtensionMcpOAuthHelperOptions {
  api: ExtensionApiClient;
  identity?: WebAuthFlowAdapter;
  logger?: ExtrasLogSink;
}

function isAllowedAuthUrl(raw: string): boolean {
  try {
    const parsed = new URL(raw);
    if (parsed.protocol === 'https:') return true;
    if (
      parsed.protocol === 'http:' &&
      (parsed.hostname === '127.0.0.1' || parsed.hostname === 'localhost')
    ) {
      return true;
    }
    return false;
  } catch {
    return false;
  }
}

function isCancellationError(err: unknown): boolean {
  const msg = err instanceof Error ? err.message : String(err ?? '');
  return /(cancel|closed|user did not approve|interaction_required|aborted|dismissed)/i.test(msg);
}

/**
 * Completes an MCP OAuth 2.1 flow using `chrome.identity.launchWebAuthFlow`
 * and hands the authorization code + state directly to `hugod` (or cloud fallback).
 *
 * Security invariant:
 * - Never persists access tokens, refresh tokens, or authorization codes in extension storage.
 * - If the person closes the OAuth window or authorization fails, no callback with a token
 *   is performed and the server stays `signed_out`.
 */
export class ExtensionMcpOAuthHelper {
  private readonly api: ExtensionApiClient;
  private readonly identity: WebAuthFlowAdapter;
  private readonly logger?: ExtrasLogSink;

  constructor(options: ExtensionMcpOAuthHelperOptions) {
    this.api = options.api;
    this.identity = options.identity ?? createDefaultWebAuthFlowAdapter();
    this.logger = options.logger;
  }

  async completeMcpOAuth(params: CompleteMcpOAuthParams): Promise<CompleteMcpOAuthResult> {
    const serverId = params.serverId.trim();
    const redirectUri = this.identity.getRedirectURL(params.redirectPath ?? 'mcp-oauth');

    let start: McpOAuthStartResponse;
    try {
      const body: Record<string, unknown> = {
        redirect_uri: redirectUri,
      };
      if (params.scopes && params.scopes.length > 0) body.scopes = params.scopes;
      if (params.clientId) body.client_id = params.clientId;
      if (params.resourceMetadataUrl) body.resource_metadata_url = params.resourceMetadataUrl;

      const res = await this.api.request<McpOAuthStartResponse>({
        method: 'POST',
        path: `/api/v1/mcp/servers/${encodeURIComponent(serverId)}/oauth/start`,
        body,
        idempotencyKey: generateIdempotencyKey('ext-oauth-start'),
      });
      if (!res.ok) {
        logExtrasEvent(
          {
            outcome: 'oauth_failed',
            level: 'error',
            accountId: params.accountId,
            botId: params.botId,
            action: 'startMcpOAuth',
            errorCode: res.errorCode ?? 'start_failed',
          },
          this.logger,
        );
        return {
          ok: false,
          status: 'signed_out',
          serverId,
          reason: 'start_failed',
          message: res.message,
        };
      }
      start = res.data;
    } catch (err) {
      logExtrasEvent(
        {
          outcome: 'oauth_failed',
          level: 'error',
          accountId: params.accountId,
          botId: params.botId,
          action: 'startMcpOAuth',
          errorCode: 'start_failed',
        },
        this.logger,
      );
      return {
        ok: false,
        status: 'signed_out',
        serverId,
        reason: 'start_failed',
        message: err instanceof Error ? err.message : 'Could not start MCP OAuth flow.',
      };
    }

    if (!start.authorization_url || !isAllowedAuthUrl(start.authorization_url) || !start.state) {
      logExtrasEvent(
        {
          outcome: 'oauth_failed',
          level: 'error',
          accountId: params.accountId,
          botId: params.botId,
          action: 'startMcpOAuth',
          errorCode: 'invalid_authorization_url',
        },
        this.logger,
      );
      return {
        ok: false,
        status: 'signed_out',
        serverId,
        reason: 'invalid_authorization_url',
        message: 'Server returned an invalid OAuth authorization URL or missing state.',
      };
    }

    logExtrasEvent(
      {
        outcome: 'oauth_started',
        accountId: params.accountId,
        botId: params.botId,
        action: 'launchWebAuthFlow',
      },
      this.logger,
    );

    let redirectResponseUrl: string | undefined;
    try {
      redirectResponseUrl = await this.identity.launchWebAuthFlow({
        url: start.authorization_url,
        interactive: true,
      });
    } catch (err) {
      const cancelled = isCancellationError(err);
      logExtrasEvent(
        {
          outcome: cancelled ? 'oauth_cancelled' : 'oauth_failed',
          level: cancelled ? 'info' : 'error',
          accountId: params.accountId,
          botId: params.botId,
          action: 'launchWebAuthFlow',
          errorCode: cancelled ? 'window_closed' : 'web_auth_flow_failed',
        },
        this.logger,
      );
      return {
        ok: false,
        status: 'signed_out',
        serverId,
        reason: 'cancelled',
        message: cancelled
          ? 'Sign-in window closed. Server stays signed out and no token was stored.'
          : 'OAuth sign-in did not complete. Server stays signed out and no token was stored.',
      };
    }

    if (!redirectResponseUrl || redirectResponseUrl.trim() === '') {
      logExtrasEvent(
        {
          outcome: 'oauth_cancelled',
          accountId: params.accountId,
          botId: params.botId,
          action: 'launchWebAuthFlow',
          errorCode: 'empty_redirect',
        },
        this.logger,
      );
      return {
        ok: false,
        status: 'signed_out',
        serverId,
        reason: 'cancelled',
        message: 'Sign-in window closed before completing sign-in. Server stays signed out.',
      };
    }

    let parsedRedirect: URL;
    try {
      parsedRedirect = new URL(redirectResponseUrl);
    } catch {
      logExtrasEvent(
        {
          outcome: 'oauth_failed',
          level: 'error',
          accountId: params.accountId,
          botId: params.botId,
          action: 'parseRedirect',
          errorCode: 'invalid_redirect_url',
        },
        this.logger,
      );
      return {
        ok: false,
        status: 'signed_out',
        serverId,
        reason: 'invalid_redirect_url',
        message: 'OAuth provider returned a malformed redirect URL. Server stays signed out.',
      };
    }

    const oauthError = parsedRedirect.searchParams.get('error');
    if (oauthError) {
      logExtrasEvent(
        {
          outcome: 'oauth_failed',
          level: 'warn',
          accountId: params.accountId,
          botId: params.botId,
          action: 'oauthCallback',
          errorCode: 'authorization_denied',
        },
        this.logger,
      );
      return {
        ok: false,
        status: 'signed_out',
        serverId,
        reason: 'authorization_denied',
        oauthError,
        message:
          parsedRedirect.searchParams.get('error_description') ||
          `OAuth sign-in denied (${oauthError}). Server stays signed out.`,
      };
    }

    const returnedState = parsedRedirect.searchParams.get('state') ?? '';
    if (!returnedState || returnedState !== start.state) {
      logExtrasEvent(
        {
          outcome: 'oauth_failed',
          level: 'warn',
          accountId: params.accountId,
          botId: params.botId,
          action: 'oauthCallback',
          errorCode: 'state_mismatch',
        },
        this.logger,
      );
      return {
        ok: false,
        status: 'signed_out',
        serverId,
        reason: 'state_mismatch',
        message: 'OAuth state validation failed. Server stays signed out.',
      };
    }

    const code = parsedRedirect.searchParams.get('code') ?? '';
    if (!code) {
      logExtrasEvent(
        {
          outcome: 'oauth_failed',
          level: 'warn',
          accountId: params.accountId,
          botId: params.botId,
          action: 'oauthCallback',
          errorCode: 'missing_code',
        },
        this.logger,
      );
      return {
        ok: false,
        status: 'signed_out',
        serverId,
        reason: 'missing_code',
        message: 'OAuth redirect did not include an authorization code. Server stays signed out.',
      };
    }

    // Hand state + code directly to hugod / cloud callback endpoint.
    // The extension never exchanges or stores any token locally.
    try {
      const qs = new URLSearchParams({ state: returnedState, code });
      const callbackRes = await this.api.request<McpOAuthCallbackResult>({
        method: 'GET',
        path: `/api/v1/mcp/oauth/callback?${qs.toString()}`,
        publicAuth: true,
      });

      if (!callbackRes.ok || callbackRes.data.status !== 'connected') {
        logExtrasEvent(
          {
            outcome: 'oauth_failed',
            level: 'warn',
            accountId: params.accountId,
            botId: params.botId,
            action: 'mcpOAuthCallback',
            errorCode: callbackRes.ok ? 'not_connected' : (callbackRes.errorCode ?? 'callback_failed'),
          },
          this.logger,
        );
        return {
          ok: false,
          status: 'signed_out',
          serverId,
          reason: 'callback_failed',
          message: callbackRes.ok
            ? 'OAuth callback did not confirm a connected server.'
            : callbackRes.message,
        };
      }

      logExtrasEvent(
        {
          outcome: 'oauth_connected',
          accountId: params.accountId,
          botId: params.botId,
          action: 'mcpOAuthCallback',
        },
        this.logger,
      );

      return {
        ok: true,
        status: 'connected',
        serverId: callbackRes.data.server_id || serverId,
        callbackResult: callbackRes.data,
      };
    } catch (err) {
      logExtrasEvent(
        {
          outcome: 'oauth_failed',
          level: 'error',
          accountId: params.accountId,
          botId: params.botId,
          action: 'mcpOAuthCallback',
          errorCode: 'callback_failed',
        },
        this.logger,
      );
      return {
        ok: false,
        status: 'signed_out',
        serverId,
        reason: 'callback_failed',
        message: err instanceof Error ? err.message : 'Failed to hand OAuth code to HUGO.',
      };
    }
  }
}
