import type { Client, Enterprise } from '@hos/contracts/admin';
import { AdminButton, Banner } from '@hos/ui/admin';
import { cn } from '@hos/platform/utils/cn';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import { useCallback, useEffect, useRef, useState, type ReactNode, type RefObject } from 'react';
import { createPortal } from 'react-dom';
import { useAdminApp } from '@/app/app';
import { useEnterprises, useWorkingEnterprise } from '@/api/admin-enterprises';
import { isAdminProblem } from '@/lib/http';
import { createProvider, listProviders, patchProvider, ssoKeys, testProvider } from './api';
import { FIELD_HELP, SSO } from './copy';
import type { OidcProvider, OidcProviderTest } from './contract';
import { blankForm, concreteEnterprise, createBody, formFrom, patchBody, type SsoForm } from './model';
import { SsoDrawer } from './sso-drawer';

const cell = 'border-b border-adm-line px-3 py-2.5 text-left align-top text-[12.5px]';
const card = 'rounded-adm-card border border-adm-line bg-adm-card shadow-adm-card';

type OpenDrawer = { mode: 'create'; epoch: number } | { mode: 'edit'; id: string };

function problemMessage(error: unknown, fallback: string): string {
  return isAdminProblem(error) ? error.message : fallback;
}

function resolveOwner(
  provider: OidcProvider,
  clients: readonly Client[],
  enterprises: readonly Enterprise[],
): { id: string; name: string } {
  const ent = enterprises.find((e) => e.enterprise_id === provider.enterprise_id || e.code === provider.enterprise_id);
  if (provider.client_id) {
    const cl = clients.find((c) => c.client_id === provider.client_id || c.tenant_id === provider.client_id);
    const name = cl?.name ?? ent?.name ?? provider.enterprise_id;
    return { id: provider.client_id, name };
  }
  const entClients = clients.filter((c) => c.enterprise_id === provider.enterprise_id);
  const targetClients = entClients.length > 0 ? entClients : enterprises.length <= 1 ? clients : [];
  if (targetClients.length > 0) {
    const ids = targetClients.map((c) => c.client_id).join(', ');
    const names = targetClients.map((c) => c.name).join(', ');
    return {
      id: ids,
      name: ent ? `${ent.name} · ${names}` : names,
    };
  }
  return {
    id: provider.enterprise_id,
    name: ent?.name ?? 'Enterprise-wide',
  };
}

function FieldHelp({ open, onClose }: { open: boolean; onClose: () => void }) {
  const closeRef = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    if (!open) return;
    closeRef.current?.focus();
    const onKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape') onClose();
    };
    document.addEventListener('keydown', onKey);
    return () => document.removeEventListener('keydown', onKey);
  }, [open, onClose]);
  if (!open) return null;
  // The editor is a modal, so the page under it is hidden. The chart has to leave that tree.
  return createPortal(<FieldHelpDialog onClose={onClose} closeRef={closeRef} />, document.body);
}

function FieldHelpDialog({ onClose, closeRef }: { onClose: () => void; closeRef: RefObject<HTMLButtonElement | null> }) {
  return (
    <div className="fixed inset-0 z-50 flex items-start justify-center overflow-y-auto bg-adm-scrim p-4" onClick={onClose}>
      <div
        role="dialog"
        aria-modal="true"
        aria-labelledby="sso-field-help-title"
        className="my-6 w-[min(960px,100%)] rounded-adm-card border border-adm-line bg-adm-cream font-adm text-adm-ink shadow-adm-card"
        onClick={(event) => event.stopPropagation()}
      >
        <div className="flex items-center justify-between gap-3 border-b border-adm-line px-5 py-4">
          <h2 id="sso-field-help-title" className="text-[17px] font-extrabold">
            {SSO.help}
          </h2>
          <button
            ref={closeRef}
            type="button"
            onClick={onClose}
            className="rounded-adm-field border border-adm-line bg-adm-card px-3 py-1.5 text-[12.5px] font-bold"
          >
            {SSO.helpClose}
          </button>
        </div>
        <div className="overflow-x-auto px-5 py-4">
          <table className="w-full min-w-[720px] border-collapse text-[12.5px] leading-snug">
            <thead>
              <tr>
                {SSO.helpColumns.map((heading) => (
                  <th key={heading} className="border-b border-adm-line px-2 py-2 text-left text-[11px] font-bold tracking-wide text-adm-slate uppercase">
                    {heading}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {FIELD_HELP.map(([field, what, source]) => (
                <tr key={field} className="align-top">
                  <th scope="row" className="border-b border-adm-line px-2 py-2.5 text-left font-bold">
                    {field}
                  </th>
                  <td className="border-b border-adm-line px-2 py-2.5">{what}</td>
                  <td className="border-b border-adm-line px-2 py-2.5 text-adm-slate">{source}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </div>
    </div>
  );
}

function ProviderTable({
  providers,
  clients,
  enterprises,
  selectedId,
  onSelect,
}: {
  providers: readonly OidcProvider[];
  clients: readonly Client[];
  enterprises: readonly Enterprise[];
  selectedId: string | null;
  onSelect: (provider: OidcProvider) => void;
}) {
  return (
    <div className={cn(card, 'mb-6 overflow-hidden')}>
      <div className="border-b border-adm-line px-4 py-3">
        <h2 className="text-[15px] font-extrabold">{SSO.connections}</h2>
      </div>
      <div className="overflow-x-auto">
        <table className="w-full min-w-[960px] border-collapse" aria-label={SSO.list}>
          <thead>
            <tr className="bg-adm-cream/70">
              {[SSO.idp, SSO.customer, SSO.issuer, SSO.clientId, SSO.groupClaim, SSO.scopes, SSO.redirectUris, SSO.enabled, SSO.secret, SSO.actions].map((heading) => (
                <th key={heading} className={cn(cell, 'text-[11px] font-bold tracking-wide text-adm-slate uppercase')}>
                  {heading}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {providers.map((provider) => {
              const selected = provider.id === selectedId;
              const owner = resolveOwner(provider, clients, enterprises);
              return (
                <tr
                  key={provider.id}
                  data-selected={selected ? 'true' : 'false'}
                  onClick={(e) => {
                    if (!(e.target instanceof Element && e.target.closest('button, a, input, select, textarea, label'))) {
                      onSelect(provider);
                    }
                  }}
                  className={cn('cursor-pointer hover:bg-adm-kale/4', selected && 'bg-adm-kale/8')}
                >
                  <td className={cn(cell, 'font-bold')}>{provider.idp}</td>
                  <td className={cell}>
                    <div className="font-adm-mono text-[12px] font-bold break-all">{owner.id}</div>
                    <div className="mt-0.5 text-[11.5px] text-adm-slate">{owner.name}</div>
                  </td>
                  <td className={cn(cell, 'max-w-[220px] font-adm-mono break-all')}>{provider.issuer}</td>
                  <td className={cn(cell, 'font-adm-mono break-all')}>{provider.audience}</td>
                  <td className={cell}>{provider.groups_claim ?? ''}</td>
                  <td className={cell}>{(provider.scopes ?? []).join(', ')}</td>
                  <td className={cn(cell, 'max-w-[240px] font-adm-mono break-all')}>{(provider.redirect_uris ?? []).join(', ')}</td>
                  <td className={cell}>{provider.enabled ? SSO.yes : SSO.no}</td>
                  <td className={cell}>{provider.secret_set ? SSO.secretYes : SSO.secretNo}</td>
                  <td className={cell}>
                    <AdminButton size="sm" onClick={() => onSelect(provider)}>
                      Edit
                    </AdminButton>
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
    </div>
  );
}

/**
 * Admin screen for OIDC providers. The list stays on the page. Add provider and Edit open the right-hand panel,
 * the same editor customers use. The panel edits issuer, client id (the OIDC audience), group claim, scopes,
 * redirect URIs and enabled, and takes a write-only secret reference. Role grants stay on the directory mapping.
 */
export function SsoProvidersPage(): ReactNode {
  const app = useAdminApp();
  const queryClient = useQueryClient();
  const origin = window.location.origin;
  const working = useWorkingEnterprise(app.http);
  const enterprisesQ = useEnterprises(app.http);
  const clientsQ = useQuery({
    queryKey: ['sso', 'clients'] as const,
    queryFn: async ({ signal }) => (await app.http.get('orgClients', { query: { status: 'all' }, signal, scope: false })).data,
    retry: false,
    meta: { inlineErrors: true },
  });
  const list = useQuery({
    queryKey: ssoKeys.all,
    queryFn: () => listProviders(app.http),
    retry: false,
    meta: { inlineErrors: true },
  });
  const [drawer, setDrawer] = useState<OpenDrawer | null>(null);
  const [busy, setBusy] = useState<'save' | 'test' | null>(null);
  const [saved, setSaved] = useState(false);
  const [failure, setFailure] = useState<string | null>(null);
  const [testResult, setTestResult] = useState<OidcProviderTest | null>(null);
  const [helpOpen, setHelpOpen] = useState(false);
  const closeHelp = useCallback(() => setHelpOpen(false), []);
  // Opening Add provider or Edit bumps this so a save or test that already started cannot close the new panel.
  const formEpoch = useRef(0);
  const busyToken = useRef(0);

  const providers = list.data?.providers ?? [];
  const clients = clientsQ.data ?? [];
  const enterprises = enterprisesQ.data ?? [];
  const selected = drawer?.mode === 'edit' ? (providers.find((provider) => provider.id === drawer.id) ?? null) : null;
  const activeEnterprise = concreteEnterprise(working.data?.enterprise_id);

  const resetNotice = () => {
    setSaved(false);
    setFailure(null);
    setTestResult(null);
  };

  const openCreate = () => {
    formEpoch.current += 1;
    setDrawer({ mode: 'create', epoch: formEpoch.current });
    resetNotice();
  };

  const openEdit = (provider: OidcProvider) => {
    formEpoch.current += 1;
    setDrawer({ mode: 'edit', id: provider.id });
    resetNotice();
  };

  const onSave = async (values: SsoForm) => {
    const generation = formEpoch.current;
    const token = ++busyToken.current;
    const editing = drawer?.mode === 'edit' ? drawer : null;
    setBusy('save');
    setFailure(null);
    try {
      if (editing) await patchProvider(app.http, editing.id, patchBody(values));
      else await createProvider(app.http, createBody(values));
      if (formEpoch.current !== generation) {
        await queryClient.invalidateQueries({ queryKey: ssoKeys.all });
        return;
      }
      setSaved(true);
      setTestResult(null);
      setDrawer(null);
      await queryClient.invalidateQueries({ queryKey: ssoKeys.all });
    } catch (error) {
      if (formEpoch.current !== generation) return;
      setSaved(false);
      setFailure(problemMessage(error, SSO.saveError));
      if (isAdminProblem(error)) throw error;
      throw { code: 'save_failed', message: problemMessage(error, SSO.saveError) };
    } finally {
      if (busyToken.current === token) setBusy(null);
    }
  };

  const onTest = async () => {
    if (!selected) return;
    const generation = formEpoch.current;
    const token = ++busyToken.current;
    const id = selected.id;
    setBusy('test');
    setFailure(null);
    try {
      const result = await testProvider(app.http, id);
      if (formEpoch.current !== generation) return;
      setTestResult(result);
    } catch (error) {
      if (formEpoch.current !== generation) return;
      setTestResult(null);
      setFailure(problemMessage(error, SSO.testError));
    } finally {
      if (busyToken.current === token) setBusy(null);
    }
  };

  const drawerProps = (() => {
    if (drawer?.mode === 'create') {
      return {
        entityId: `__new-${activeEnterprise || 'pending'}-${drawer.epoch}`,
        title: SSO.newConnection,
        subtitle: SSO.newHint,
        creating: true,
        secretStored: false,
        initialValues: blankForm({ origin, enterpriseId: working.data?.enterprise_id }),
        onTest: null,
      };
    }
    if (drawer?.mode === 'edit' && selected) {
      const owner = resolveOwner(selected, clients, enterprises);
      return {
        entityId: selected.id,
        title: SSO.editConnection(selected.idp),
        subtitle: `${owner.name} (${owner.id}) · ${selected.idp}`,
        creating: false,
        secretStored: selected.secret_set,
        initialValues: formFrom(selected),
        onTest: () => void onTest(),
      };
    }
    return null;
  })();

  return (
    <section aria-labelledby="sso-title" className="mx-auto max-w-[1180px] px-6 py-6 font-adm leading-normal text-adm-ink" data-screen="SSO-PROVIDERS">
      <div className="mb-5 flex flex-wrap items-end justify-between gap-3">
        <div>
          <h1 id="sso-title" className="text-[22px] font-extrabold">
            {SSO.title}
          </h1>
          <p className="mt-1 max-w-[680px] text-[13px] leading-relaxed text-adm-slate">{SSO.intro}</p>
        </div>
        <div className="flex flex-wrap items-center gap-3">
          <Link to="/people/directory" className="text-[13px] font-bold text-adm-kale-dark underline">
            {SSO.mapping}
          </Link>
          <AdminButton variant="primary" onClick={openCreate} disabled={busy !== null}>
            {SSO.add}
          </AdminButton>
        </div>
      </div>

      {list.isError ? <Banner kind="err">{problemMessage(list.error, SSO.loadError)}</Banner> : null}
      {list.isSuccess && providers.length === 0 ? <Banner kind="info">{SSO.empty}</Banner> : null}
      {saved ? <Banner kind="ok">{SSO.saved}</Banner> : null}

      {list.isSuccess && providers.length > 0 ? (
        <ProviderTable
          providers={providers}
          clients={clients}
          enterprises={enterprises}
          selectedId={selected?.id ?? null}
          onSelect={openEdit}
        />
      ) : null}

      {drawerProps ? (
        <SsoDrawer
          {...drawerProps}
          busy={busy}
          failure={failure}
          testResult={testResult}
          onClose={() => setDrawer(null)}
          onSave={onSave}
          onHelp={() => setHelpOpen(true)}
          onReload={() => {
            void queryClient.invalidateQueries({ queryKey: ssoKeys.all });
          }}
        />
      ) : null}
      <FieldHelp open={helpOpen} onClose={closeHelp} />
    </section>
  );
}
