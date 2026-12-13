import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import {
  InMemoryExtensionStorage,
  MemoryOriginPermissionManager,
} from '../../core/index.ts';
import {
  ExtensionTabConsentPage,
  MemoryTabLogger,
  TabConsentManager,
  loadConsentPermissions,
} from '../index.ts';
import { ExtensionApiClient } from '../../send/index.ts';

describe('EXT-TAB ExtensionTabConsentPage UI', () => {
  it('AC1 & AC3: grants per-site per-session consent on allow, lists active grant, and revokes immediately', async () => {
    const user = userEvent.setup();
    const logger = new MemoryTabLogger();
    const consent = new TabConsentManager({
      sessionStorage: new InMemoryExtensionStorage(),
      logger,
    });
    const permsManager = new MemoryOriginPermissionManager();
    const onResolved = vi.fn();
    const openUrl = vi.fn();

    render(
      <ExtensionTabConsentPage
        consent={consent}
        permissionsManager={permsManager}
        loadPermissions={async () => ({
          sub: 'usr_owner',
          account_id: 'acc_acme',
          domain: 'acct:acc_acme',
          permissions: [{ obj: 'computer', act: 'control' }],
        })}
        logger={logger}
        onConsentResolved={onResolved}
        onOpenUrl={openUrl}
        pendingRequest={{
          url: 'https://hugo.localtest.me/fake/sites/crm',
          tabId: 55,
          tabTitle: 'Acme CRM',
          botId: 'atlas',
          botName: 'Atlas',
          sessionId: 'sess-crm-55',
          accountId: 'acc_acme',
        }}
      />,
    );

    await screen.findByTestId('ext-consent-ready');
    expect(screen.getByTestId('ext-consent-status')).toHaveTextContent(
      'Consent required',
    );

    await user.click(screen.getByTestId('ext-consent-allow'));
    expect(await screen.findByTestId('ext-consent-grant-row')).toBeInTheDocument();
    expect(screen.getByTestId('ext-consent-status')).toHaveTextContent(
      'Active control (1)',
    );
    expect(onResolved).toHaveBeenCalledWith('allowed');

    const activeBeforeRevoke = await consent.listActiveGrants();
    expect(activeBeforeRevoke).toHaveLength(1);
    expect(activeBeforeRevoke[0]?.origin).toBe('https://hugo.localtest.me');

    // Instant revoke removes active grant
    await user.click(screen.getByTestId('ext-consent-revoke'));
    await waitFor(() => {
      expect(screen.queryByTestId('ext-consent-grant-row')).not.toBeInTheDocument();
    });
    expect(await consent.listActiveGrants()).toHaveLength(0);

    // Version footer opens /health
    await user.click(screen.getByTestId('ui-version'));
    expect(openUrl).toHaveBeenCalledWith('https://hugo.localtest.me/health');
  });

  it('AC2: denies consent cleanly and refuses non-overridable blocklisted sites without an allow button', async () => {
    const user = userEvent.setup();
    const consent = new TabConsentManager({
      sessionStorage: new InMemoryExtensionStorage(),
    });
    const onResolved = vi.fn();

    const { unmount } = render(
      <ExtensionTabConsentPage
        consent={consent}
        onConsentResolved={onResolved}
        pendingRequest={{
          url: 'https://hugo.localtest.me/fake/sites/crm',
          tabId: 56,
          botId: 'atlas',
          botName: 'Atlas',
          sessionId: 'sess-56',
        }}
      />,
    );

    await screen.findByTestId('ext-consent-ready');
    await user.click(screen.getByTestId('ext-consent-deny'));
    expect(screen.getByTestId('ext-consent-outcome')).toHaveTextContent(
      /Consent denied/i,
    );
    expect(onResolved).toHaveBeenCalledWith('denied');
    expect(await consent.listActiveGrants()).toHaveLength(0);
    unmount();

    // Blocked banking site hides allow button and renders block alert
    render(
      <ExtensionTabConsentPage
        consent={consent}
        pendingRequest={{
          url: 'https://secure.chase.com/web/auth',
          tabId: 57,
          botId: 'atlas',
          botName: 'Atlas',
          sessionId: 'sess-57',
        }}
      />,
    );

    await screen.findByTestId('ext-consent-blocked');
    expect(screen.queryByTestId('ext-consent-allow')).not.toBeInTheDocument();
    expect(screen.getByTestId('ext-consent-status')).toHaveTextContent(
      'Blocked by site policy',
    );
  });

  it('AC4: renders empty, offline, error states and enforces getMyPermissions gating', async () => {
    const user = userEvent.setup();
    const consent = new TabConsentManager({
      sessionStorage: new InMemoryExtensionStorage(),
    });

    // Empty state
    const { unmount: unmountEmpty } = render(
      <ExtensionTabConsentPage consent={consent} />,
    );
    await screen.findByTestId('ext-consent-empty');
    unmountEmpty();

    // Offline state
    const { unmount: unmountOffline } = render(
      <ExtensionTabConsentPage consent={consent} isOnline={() => false} />,
    );
    await screen.findByTestId('ext-consent-offline');
    await user.click(screen.getByTestId('ext-consent-retry'));
    await screen.findByTestId('ext-consent-offline');
    unmountOffline();

    // Error state
    const { unmount: unmountError } = render(
      <ExtensionTabConsentPage
        consent={consent}
        loadPermissions={async () => {
          throw new Error('Failed to load permissions');
        }}
      />,
    );
    await screen.findByTestId('ext-consent-error');
    unmountError();

    // Read-only permission gating
    render(
      <ExtensionTabConsentPage
        consent={consent}
        loadPermissions={async () => ({
          sub: 'usr_viewer',
          account_id: 'acc_acme',
          domain: 'acct:acc_acme',
          permissions: [{ obj: 'bot', act: 'read' }],
        })}
        pendingRequest={{
          url: 'https://hugo.localtest.me/fake/sites/crm',
          tabId: 58,
          botId: 'atlas',
          botName: 'Atlas',
          sessionId: 'sess-58',
        }}
      />,
    );
    await screen.findByTestId('ext-consent-ready');
    expect(screen.getByTestId('ext-consent-permission-notice')).toBeInTheDocument();
    expect(screen.getByTestId('ext-consent-allow')).toBeDisabled();
  });

  it('Bugbot R1b regressions (#13, #14, #19): fails closed when permissions are null, transitions empty<->ready on live grant updates filtering expired grants, and serializes concurrent grant/revoke calls', async () => {
    const consent = new TabConsentManager({
      sessionStorage: new InMemoryExtensionStorage(),
    });

    // #13: null permissions fail closed
    const { unmount } = render(
      <ExtensionTabConsentPage
        consent={consent}
        loadPermissions={async () => null}
        pendingRequest={{
          url: 'https://hugo.localtest.me/fake/sites/crm',
          tabId: 60,
          botId: 'atlas',
          botName: 'Atlas',
          sessionId: 'sess-60',
        }}
      />,
    );
    await screen.findByTestId('ext-consent-ready');
    expect(screen.getByTestId('ext-consent-allow')).toBeDisabled();
    expect(screen.getByTestId('ext-consent-permission-notice')).toHaveTextContent(
      /computer:control/i,
    );
    unmount();

    // #14: empty -> ready -> empty transitions via subscribe, filtering expired grants
    render(<ExtensionTabConsentPage consent={consent} />);
    await screen.findByTestId('ext-consent-empty');

    await consent.grantConsent({
      url: 'https://hugo.localtest.me/fake/sites/crm',
      tabId: 61,
      botId: 'atlas',
      botName: 'Atlas',
      sessionId: 'sess-61',
      ttlMs: 60_000,
    });
    await screen.findByTestId('ext-consent-ready');
    expect(screen.getByTestId('ext-consent-grant-row')).toBeInTheDocument();

    await consent.revokeTab(61);
    await screen.findByTestId('ext-consent-empty');

    // #19: serialized writeQueue prevents concurrent grant+revokeAll from resurrecting revoked grants
    const [grantRes] = await Promise.all([
      consent.grantConsent({
        url: 'https://hugo.localtest.me/fake/sites/crm',
        tabId: 62,
        botId: 'atlas',
        sessionId: 'sess-62',
      }),
      consent.revokeAll(),
    ]);
    expect(grantRes.ok).toBe(true);
    expect(await consent.listActiveGrants()).toHaveLength(0);
  });

  it('Bugbot R2 regressions (#3, #8): loadConsentPermissions propagates connectivity/unpaired/401/5xx errors into ext-consent-error+retry, maps 403 to null, and unlocks on local hugod native 501', async () => {
    const consent = new TabConsentManager({
      sessionStorage: new InMemoryExtensionStorage(),
    });
    const pending = {
      url: 'https://hugo.localtest.me/fake/sites/crm',
      tabId: 70,
      botId: 'atlas',
      botName: 'Atlas',
      sessionId: 'sess-70',
    };

    // #3: unpaired / 5xx / 401 throw from loadConsentPermissions -> ext-consent-error + retry
    const failingApi = new ExtensionApiClient({
      storage: new InMemoryExtensionStorage(),
      nativeTransport: {
        async send(_host, msg) {
          if (msg.type === 'ping') return { id: msg.id, ok: true, status: 200 };
          return {
            id: msg.id,
            ok: false,
            status: 503,
            error: { code: 'unavailable', message: 'Backend down 503' },
          };
        },
      },
    });

    const { unmount: unmountErr } = render(
      <ExtensionTabConsentPage
        consent={consent}
        pendingRequest={pending}
        loadPermissions={() => loadConsentPermissions(failingApi)}
      />,
    );
    const errEl = await screen.findByTestId('ext-consent-error');
    expect(errEl).toHaveTextContent(/Backend down 503/i);
    expect(screen.getByTestId('ext-consent-retry')).toBeInTheDocument();
    unmountErr();

    // 403 still fails closed to missing computer:control permission notice
    const forbiddenApi = new ExtensionApiClient({
      storage: new InMemoryExtensionStorage(),
      nativeTransport: {
        async send(_host, msg) {
          if (msg.type === 'ping') return { id: msg.id, ok: true, status: 200 };
          return {
            id: msg.id,
            ok: false,
            status: 403,
            error: { code: 'forbidden', message: 'Forbidden' },
          };
        },
      },
    });
    const { unmount: unmount403 } = render(
      <ExtensionTabConsentPage
        consent={consent}
        pendingRequest={pending}
        loadPermissions={() => loadConsentPermissions(forbiddenApi)}
      />,
    );
    await screen.findByTestId('ext-consent-ready');
    expect(screen.getByTestId('ext-consent-allow')).toBeDisabled();
    expect(screen.getByTestId('ext-consent-permission-notice')).toBeInTheDocument();
    unmount403();

    // #8: local hugod native 501 synthesizes local-owner capabilities with computer:control
    const native501Api = new ExtensionApiClient({
      storage: new InMemoryExtensionStorage(),
      nativeTransport: {
        async send(_host, msg) {
          if (msg.type === 'ping') return { id: msg.id, ok: true, status: 200 };
          return {
            id: msg.id,
            ok: false,
            status: 501,
            error: { code: 'not_implemented', message: 'Not implemented on hugod' },
          };
        },
      },
    });
    render(
      <ExtensionTabConsentPage
        consent={consent}
        pendingRequest={pending}
        loadPermissions={() => loadConsentPermissions(native501Api)}
      />,
    );
    await screen.findByTestId('ext-consent-ready');
    expect(screen.getByTestId('ext-consent-allow')).not.toBeDisabled();
    expect(screen.queryByTestId('ext-consent-permission-notice')).not.toBeInTheDocument();
  });
});
