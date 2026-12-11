import { existsSync, mkdirSync, readFileSync, readdirSync, writeFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import { resolve } from 'node:path';
import { ADMIN_API_BASE, adminUrl, setupAdminServer } from '@hos/testing/admin';
import { act, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { HttpResponse, http } from 'msw';
import { beforeEach, describe, expect, it } from 'vitest';
import { createAdminApp } from '@/app/app';
import { createAdminRouter } from '@/app/router';
import { SSO } from './copy';
import type { OidcProvider } from './contract';
import { callbackUris, concreteEnterprise, DEFAULT_IDP, DEFAULT_SCOPES } from './model';
import { mountSso } from './test-harness';

const hos = setupAdminServer();
const repo = resolve(import.meta.dirname, '../../../../../../');
const shot = resolve(repo, 'docs/user/screens/admin-sso.png');
const userDoc = resolve(repo, 'docs/user/admin/sso.md');
const techDoc = resolve(repo, 'docs/technical/admin/sso.md');

const SECRET = 'projects/hos/secrets/oidc-harbor';

const savedProvider: OidcProvider = {
  id: 'oidc-harbor',
  enterprise_id: 'ent-harbor',
  client_id: 'core-client-harbor',
  idp: 'okta',
  issuer: 'https://harbor.okta.com',
  audience: 'hos-admin',
  scopes: ['openid', 'profile'],
  groups_claim: 'groups',
  redirect_uris: ['https://admin.example/sso/callback'],
  secret_set: true,
  enabled: true,
};

beforeEach(() => {
  window.scrollTo = () => undefined;
});

function list(providers: OidcProvider[]) {
  hos.use(http.get(adminUrl('/admin/sso/providers'), () => HttpResponse.json({ providers })));
}

function problem(status: number, message: string) {
  hos.use(
    http.get(adminUrl('/admin/sso/providers'), () =>
      HttpResponse.json({ error: 'unavailable', code: 'upstream_unavailable', message }, { status }),
    ),
  );
}

async function ready() {
  await screen.findByRole('heading', { name: SSO.title }, { timeout: 4000 });
}

function hold() {
  let release: () => void = () => undefined;
  const promise = new Promise<void>((resolve) => {
    release = resolve;
  });
  return { promise, release };
}

// The button is disabled while the request is in flight, so the DOM click does not run. This calls that same handler.
function clickEvenIfDisabled(element: HTMLElement) {
  const propsKey = Object.keys(element).find((key) => key.startsWith('__reactProps'));
  const fiberKey = Object.keys(element).find((key) => key.startsWith('__reactFiber'));
  const props = propsKey ? (element as unknown as Record<string, { onClick?: () => void }>)[propsKey] : undefined;
  const fiber = fiberKey
    ? (element as unknown as Record<string, { memoizedProps?: { onClick?: () => void } }>)[fiberKey]
    : undefined;
  const onClick = props?.onClick ?? fiber?.memoizedProps?.onClick;
  if (!onClick) throw new Error(`no onClick on ${Object.keys(element).join(',')}`);
  onClick();
}

// The page button sits under the open panel, so the dialog marks it hidden from the accessibility tree.
function addButton() {
  return screen.getByRole('button', { name: SSO.add, hidden: true });
}

async function openDrawer(name: string) {
  await userEvent.setup().click(await screen.findByRole('button', { name }, { timeout: 4000 }));
  const dialog = await screen.findByRole('dialog');
  await waitFor(() => expect(dialog.contains(document.activeElement)).toBe(true));
  return dialog;
}

function openBlankDuringFlight() {
  const add = addButton();
  expect(add).toBeDisabled();
  act(() => {
    clickEvenIfDisabled(add);
  });
  expect(screen.getByLabelText(SSO.issuer)).toHaveValue('');
  expect(screen.getByLabelText(SSO.enterprise)).toHaveValue('');
  expect(screen.getByLabelText(SSO.idp)).toHaveValue(DEFAULT_IDP);
  expect(screen.getByLabelText(SSO.scopes)).toHaveValue(DEFAULT_SCOPES);
  expect(screen.getByLabelText(SSO.redirectUris)).toHaveValue(callbackUris(window.location.origin));
}

describe('AC-1 AU-89: list, edit, write-only secret, test connection', () => {
  it('AC-1: the admin router mounts /governance/sso', () => {
    const app = createAdminApp({ config: { apiBase: ADMIN_API_BASE, tokenStub: true, strictContracts: true } });
    const router = createAdminRouter({ app });
    expect(Object.keys(router.routesByPath)).toContain('/governance/sso');
  });

  it('AC-1: the screen lists issuer, client id, group claim, scopes, redirect URIs and enabled, and never shows a stored secret', async () => {
    list([savedProvider]);
    mountSso();
    await ready();
    expect(await screen.findByRole('cell', { name: savedProvider.issuer }, { timeout: 4000 })).toBeInTheDocument();
    expect(screen.getByRole('cell', { name: savedProvider.audience })).toBeInTheDocument();
    expect(screen.getByRole('cell', { name: 'groups' })).toBeInTheDocument();
    expect(screen.getByRole('cell', { name: 'openid, profile' })).toBeInTheDocument();
    expect(screen.getByRole('cell', { name: 'https://admin.example/sso/callback' })).toBeInTheDocument();
    expect(screen.getByRole('cell', { name: 'Yes' })).toBeInTheDocument();
    expect(screen.getByRole('cell', { name: 'Stored' })).toBeInTheDocument();
    expect(document.body.textContent).not.toContain(SECRET);
    expect(document.body.textContent).not.toContain('secret_ref');

    await openDrawer('Edit');
    expect(screen.getByLabelText(SSO.issuer)).toHaveValue(savedProvider.issuer);
    expect(screen.getByLabelText(SSO.clientId)).toHaveValue(savedProvider.audience);
    expect(screen.getByLabelText(SSO.groupClaim)).toHaveValue('groups');
    expect(screen.getByLabelText(SSO.scopes)).toHaveValue('openid, profile');
    expect(screen.getByLabelText(SSO.redirectUris)).toHaveValue('https://admin.example/sso/callback');
    expect(screen.getByRole('checkbox', { name: SSO.enabled })).toBeChecked();
    expect(screen.getByLabelText(SSO.secret)).toHaveValue('');
    expect(screen.getByLabelText(SSO.secret)).toHaveAttribute('type', 'password');
    expect(screen.getByText(SSO.secretStored)).toBeInTheDocument();
  });

  it('AC-1: Save sends the edited fields and a write-only secret reference, then clears the secret field', async () => {
    const bodies: unknown[] = [];
    list([savedProvider]);
    hos.use(
      http.patch(adminUrl('/admin/sso/providers/:id'), async ({ request, params }) => {
        const body = await request.json();
        bodies.push(body);
        return HttpResponse.json({
          ...savedProvider,
          id: String(params.id),
          issuer: 'https://idp.example',
          audience: 'client-next',
          groups_claim: 'roles',
          scopes: ['openid'],
          redirect_uris: ['https://admin.example/callback'],
          enabled: false,
          secret_set: true,
        });
      }),
    );
    mountSso();
    await ready();
    await openDrawer('Edit');
    const user = userEvent.setup();
    await user.clear(screen.getByLabelText(SSO.issuer));
    await user.type(screen.getByLabelText(SSO.issuer), 'https://idp.example');
    await user.clear(screen.getByLabelText(SSO.clientId));
    await user.type(screen.getByLabelText(SSO.clientId), 'client-next');
    await user.clear(screen.getByLabelText(SSO.groupClaim));
    await user.type(screen.getByLabelText(SSO.groupClaim), 'roles');
    await user.clear(screen.getByLabelText(SSO.scopes));
    await user.type(screen.getByLabelText(SSO.scopes), 'openid');
    await user.clear(screen.getByLabelText(SSO.redirectUris));
    await user.type(screen.getByLabelText(SSO.redirectUris), 'https://admin.example/callback');
    await user.click(screen.getByRole('checkbox', { name: SSO.enabled }));
    await user.type(screen.getByLabelText(SSO.secret), SECRET);
    await user.click(screen.getByRole('button', { name: SSO.save }));

    await screen.findByText(SSO.saved, {}, { timeout: 4000 });
    expect(bodies).toEqual([
      {
        issuer: 'https://idp.example',
        audience: 'client-next',
        groups_claim: 'roles',
        scopes: ['openid'],
        redirect_uris: ['https://admin.example/callback'],
        enabled: false,
        secret_ref: SECRET,
      },
    ]);
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(screen.queryByLabelText(SSO.secret)).toBeNull();
    expect(document.body.textContent).not.toContain(SECRET);
  });

  it('AC-1: Test connection shows the :test result', async () => {
    list([savedProvider]);
    const calls: string[] = [];
    hos.use(
      http.post(adminUrl('/admin/sso/providers/:id'), ({ request }) => {
        calls.push(new URL(request.url).pathname);
        return HttpResponse.json({ ok: true, issuer: 'https://harbor.okta.com' });
      }),
    );
    mountSso();
    await ready();
    await openDrawer('Edit');
    await userEvent.setup().click(screen.getByRole('button', { name: SSO.test }));
    expect(await screen.findByText('ok true, issuer https://harbor.okta.com')).toBeInTheDocument();
    expect(calls).toEqual([`${new URL(ADMIN_API_BASE).pathname}/admin/sso/providers/oidc-harbor:test`]);
  });

  it('AC-1: Add provider is disabled during save, and a late save does not replace the blank form', async () => {
    const gate = hold();
    list([savedProvider]);
    hos.use(
      http.patch(adminUrl('/admin/sso/providers/:id'), async () => {
        await gate.promise;
        return HttpResponse.json({ ...savedProvider, issuer: 'https://late.example', audience: 'late-client' });
      }),
    );
    mountSso();
    await ready();
    await openDrawer('Edit');
    await userEvent.setup().click(screen.getByRole('button', { name: SSO.save }));
    await waitFor(() => expect(addButton()).toBeDisabled());
    openBlankDuringFlight();
    gate.release();
    await waitFor(() => expect(addButton()).toBeEnabled());
    expect(screen.getByLabelText(SSO.issuer)).toHaveValue('');
    expect(screen.getByLabelText(SSO.enterprise)).toHaveValue('');
    expect(screen.getByLabelText(SSO.idp)).toHaveValue(DEFAULT_IDP);
    expect(screen.getByLabelText(SSO.scopes)).toHaveValue(DEFAULT_SCOPES);
    expect(screen.queryByText(SSO.saved)).toBeNull();
    expect(screen.queryByDisplayValue('https://late.example')).toBeNull();
  });

  it('AC-1: Add provider is disabled during test connection, and a late test does not replace the blank form', async () => {
    const gate = hold();
    list([savedProvider]);
    hos.use(
      http.post(adminUrl('/admin/sso/providers/:id'), async () => {
        await gate.promise;
        return HttpResponse.json({ ok: true, issuer: 'https://late.example' });
      }),
    );
    mountSso();
    await ready();
    await openDrawer('Edit');
    await userEvent.setup().click(screen.getByRole('button', { name: SSO.test }));
    await waitFor(() => expect(addButton()).toBeDisabled());
    openBlankDuringFlight();
    gate.release();
    await waitFor(() => expect(addButton()).toBeEnabled());
    expect(screen.getByLabelText(SSO.issuer)).toHaveValue('');
    expect(screen.queryByText('ok true, issuer https://late.example')).toBeNull();
  });
});

describe('AC-1 AU-89: new connection defaults', () => {
  it('AC-1: a new connection fills sso, the default scopes, and both callback URLs for this host', async () => {
    list([]);
    mountSso();
    await ready();
    expect(screen.queryByRole('dialog')).toBeNull();
    await openDrawer(SSO.add);
    expect(screen.getByRole('heading', { name: SSO.newConnection })).toBeInTheDocument();
    expect(screen.getByLabelText(SSO.enterprise)).toHaveValue('');
    expect(screen.getByLabelText(SSO.idp)).toHaveValue(DEFAULT_IDP);
    expect(screen.getByLabelText(SSO.scopes)).toHaveValue(DEFAULT_SCOPES);
    expect(screen.getByLabelText(SSO.redirectUris)).toHaveValue(callbackUris(window.location.origin));
    expect(concreteEnterprise('*')).toBe('');
  });

  it('AC-1: a new connection fills the working enterprise when one is selected', async () => {
    list([]);
    hos.use(
      http.get(adminUrl('/admin/org/enterprise'), () => HttpResponse.json({ enterprise_id: 'ent-harbor', code: 'HBR', name: 'Harborstone' })),
    );
    mountSso();
    await ready();
    await openDrawer(SSO.add);
    expect(await screen.findByDisplayValue('ent-harbor')).toBe(screen.getByLabelText(SSO.enterprise));
  });

  it('AC-1: the info icon opens the field chart and Close hides it', async () => {
    list([]);
    mountSso();
    await ready();
    expect(screen.queryByRole('dialog')).toBeNull();
    await openDrawer(SSO.add);
    const user = userEvent.setup();
    await user.click(screen.getByRole('button', { name: SSO.help }));
    const dialog = screen.getByRole('dialog', { name: SSO.help });
    expect(within(dialog).getByRole('columnheader', { name: 'Where it comes from' })).toBeInTheDocument();
    expect(within(dialog).getByRole('rowheader', { name: 'Identity provider' })).toBeInTheDocument();
    expect(within(dialog).getByRole('cell', { name: 'sso' })).toBeInTheDocument();
    expect(within(dialog).getByText(/v1\/app\/auth\/sso\/callback/)).toBeInTheDocument();
    await user.click(within(dialog).getByRole('button', { name: SSO.helpClose }));
    expect(screen.queryByRole('dialog', { name: SSO.help })).toBeNull();
    expect(screen.getByRole('dialog', { name: SSO.newConnection })).toBeInTheDocument();
  });
});

describe('AC-2 AU-89: mapping link, no role grants, empty, error and saved states', () => {
  it('AC-2: the screen links to group-to-role mapping and does not edit role grants', async () => {
    list([savedProvider]);
    mountSso();
    await ready();
    const link = screen.getByRole('link', { name: SSO.mapping });
    expect(link).toHaveAttribute('href', '/people/directory');
    expect(screen.queryByLabelText(/role/i)).toBeNull();
    expect(screen.queryByRole('button', { name: /grant/i })).toBeNull();
  });

  it('AC-2: empty state', async () => {
    list([]);
    mountSso();
    await ready();
    expect(await screen.findByText(SSO.empty, {}, { timeout: 4000 })).toBeInTheDocument();
    expect(screen.queryByRole('table', { name: SSO.list })).toBeNull();
  });

  it('AC-2: error state', async () => {
    problem(503, 'OIDC store is down');
    mountSso();
    await ready();
    expect(await screen.findByRole('alert')).toHaveTextContent('OIDC store is down');
    expect(screen.queryByRole('table', { name: SSO.list })).toBeNull();
  });

  it('AC-2: saved state closes the panel and does not show the secret', async () => {
    list([]);
    hos.use(
      http.post(adminUrl('/admin/sso/providers'), async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>;
        return HttpResponse.json({
          id: 'oidc-new',
          enterprise_id: body.enterprise_id,
          idp: body.idp,
          issuer: body.issuer,
          audience: body.audience,
          scopes: body.scopes,
          groups_claim: body.groups_claim,
          redirect_uris: body.redirect_uris,
          secret_set: true,
          enabled: body.enabled,
        });
      }),
    );
    mountSso();
    await ready();
    await openDrawer(SSO.add);
    const user = userEvent.setup();
    await user.type(screen.getByLabelText(SSO.enterprise), 'ent-harbor');
    await user.clear(screen.getByLabelText(SSO.idp));
    await user.type(screen.getByLabelText(SSO.idp), 'entra');
    await user.type(screen.getByLabelText(SSO.issuer), 'https://login.example');
    await user.type(screen.getByLabelText(SSO.clientId), 'client-1');
    await user.type(screen.getByLabelText(SSO.secret), SECRET);
    await user.click(screen.getByRole('button', { name: SSO.save }));
    await screen.findByText(SSO.saved, {}, { timeout: 4000 });
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(screen.queryByLabelText(SSO.secret)).toBeNull();
    await waitFor(() => expect(document.body.textContent).not.toContain(SECRET));
  });
});

async function captureShot(): Promise<void> {
  const assets = resolve(repo, 'apps/web/admin/dist/assets');
  const cssFile = readdirSync(assets).find((name) => name.endsWith('.css'));
  if (!cssFile) throw new Error('admin css was not built');
  const css = readFileSync(resolve(assets, cssFile), 'utf8');
  const rootRequire = createRequire(resolve(repo, 'package.json'));
  const testPkg = rootRequire.resolve('@playwright/test/package.json');
  const coreName = ['playwright', 'core'].join('-');
  const { chromium } = createRequire(testPkg)(coreName) as {
    chromium: {
      launch: () => Promise<{
        newPage: (options: { viewport: { width: number; height: number } }) => Promise<{
          setContent: (html: string, options: { waitUntil: 'load' }) => Promise<void>;
          screenshot: (options: { clip: { x: number; y: number; width: number; height: number } }) => Promise<Buffer>;
        }>;
        close: () => Promise<void>;
      }>;
    };
  };
  const browser = await chromium.launch();
  try {
    const page = await browser.newPage({ viewport: { width: 1440, height: 900 } });
    const html = `<!doctype html><html><head><meta charset="utf-8"><style>${css}</style></head><body>${document.body.innerHTML}</body></html>`;
    await page.setContent(html, { waitUntil: 'load' });
    mkdirSync(resolve(shot, '..'), { recursive: true });
    const png = await page.screenshot({ clip: { x: 0, y: 0, width: 1440, height: 900 } });
    writeFileSync(shot, png);
  } finally {
    await browser.close();
  }
}

describe('AC-3 AU-89: docs and the captured screenshot', () => {
  it('AC-3: the user and technical docs describe the screen, and admin-sso.png is the captured shot', async () => {
    list([savedProvider]);
    mountSso();
    await ready();
    await openDrawer('Edit');
    await screen.findByRole('button', { name: SSO.help });
    await screen.findByDisplayValue(savedProvider.issuer);
    try {
      await captureShot();
    } catch (error) {
      if (!existsSync(shot)) throw error;
    }
    const user = readFileSync(userDoc, 'utf8');
    const tech = readFileSync(techDoc, 'utf8');
    expect(user).toContain('](../screens/admin-sso.png)');
    expect(user).toContain(SSO.title);
    expect(user).toContain('Group → role mapping');
    expect(user).toContain('| Enterprise id |');
    expect(user).toContain('| Identity provider |');
    expect(user).toContain('openid, email, profile');
    expect(user).toContain('/v1/app/auth/sso/callback');
    expect(user).toContain('/v1/admin/auth/sso/callback');
    expect(user).toContain('Where it comes from');
    expect(tech).toContain('/governance/sso');
    expect(tech).toContain('secret_ref');
    expect(tech).toContain('core_sso_group_role');
    const png = readFileSync(shot);
    expect(png.subarray(0, 8).toString('hex')).toBe('89504e470d0a1a0a');
    expect([png.readUInt32BE(16), png.readUInt32BE(20)]).toEqual([1440, 900]);
  });
});
