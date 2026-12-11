import { AdminButton, Banner, EntityDrawer, fieldLook, type EntityDrawerLabels, type EntityField } from '@hos/ui/admin';
import { cn } from '@hos/platform/utils/cn';
import { useState, type ReactNode } from 'react';
import { SSO } from './copy';
import type { OidcProviderTest } from './contract';
import { ssoSchema, testLine, type SsoForm } from './model';

const LABELS: EntityDrawerLabels = {
  close: SSO.helpClose,
  save: SSO.save,
  cancel: SSO.cancel,
  detailsTab: 'Details',
  auditTab: 'Audit',
  conflict: 'Someone else saved this connection. Reload to see their changes.',
  reload: 'Reload',
  deactivate: 'Deactivate',
  deactivateTitle: 'Deactivate',
  deactivateBody: '',
  deactivateConfirm: 'Deactivate',
  hasChildren: '',
};

const inputLook = cn(fieldLook, 'w-full px-3 py-2.5 text-adm-base font-adm-mono');

function fields(options: {
  creating: boolean;
  secretStored: boolean;
  revealSecret: boolean;
  onToggleReveal: () => void;
  busy: boolean;
  testing: boolean;
  onTest: (() => void) | null;
}): EntityField[] {
  const rows: EntityField[] = [];
  if (options.creating) {
    rows.push(
      { name: 'enterprise_id', label: SSO.enterprise, hint: SSO.enterpriseHint, mono: true },
      { name: 'idp', label: SSO.idp, hint: SSO.idpHint, mono: true },
    );
  }
  rows.push(
    { name: 'issuer', label: SSO.issuer, hint: SSO.issuerHint, mono: true },
    { name: 'audience', label: SSO.clientId, hint: SSO.clientHint, mono: true },
    { name: 'groups_claim', label: SSO.groupClaim, hint: SSO.groupHint },
    { name: 'scopes', label: SSO.scopes, hint: SSO.scopesHint },
    { name: 'redirect_uris', label: SSO.redirectUris, hint: SSO.redirectHint, kind: 'textarea', mono: true },
    {
      name: 'secret_ref',
      label: SSO.secret,
      hint: SSO.secretHint,
      render: (api) => (
        <>
          <div className="mb-[5px] flex items-center justify-between gap-2">
            <label htmlFor={api.id} className="block text-[12px] font-bold text-adm-slate">
              {SSO.secret}
            </label>
            <button
              type="button"
              onClick={options.onToggleReveal}
              className="text-[11.5px] font-bold text-adm-kale-dark underline"
            >
              {options.revealSecret ? SSO.hideSecret : SSO.showSecret}
            </button>
          </div>
          <input
            id={api.id}
            type={options.revealSecret ? 'text' : 'password'}
            autoComplete="new-password"
            placeholder={options.secretStored ? 'Stored — enter secret reference or value' : 'e.g. TTECD_SSO_DEV or hos-dev-ttecd-sso-dev'}
            value={typeof api.value === 'string' ? api.value : ''}
            readOnly={api.readOnly}
            aria-invalid={api.invalid || undefined}
            aria-describedby={api.describedBy}
            onBlur={api.onBlur}
            onChange={(event) => api.onChange(event.target.value)}
            className={inputLook}
          />
          {options.secretStored ? <p className="mt-1.5 text-[12.5px] text-adm-ink">{SSO.secretStored}</p> : null}
        </>
      ),
    },
    {
      name: 'enabled',
      label: SSO.enabled,
      render: (api) => (
        <div>
          <label className="flex items-center gap-2 text-[13px] font-bold text-adm-ink">
            <input
              id={api.id}
              type="checkbox"
              checked={api.value === true}
              disabled={api.readOnly}
              onBlur={api.onBlur}
              onChange={(event) => api.onChange(event.target.checked)}
            />
            {SSO.enabled}
          </label>
          {options.onTest ? (
            <div className="mt-4">
              <AdminButton type="button" onClick={options.onTest} disabled={options.busy}>
                {options.testing ? SSO.testing : SSO.test}
              </AdminButton>
            </div>
          ) : null}
        </div>
      ),
    },
  );
  return rows;
}

export interface SsoDrawerProps {
  entityId: string;
  title: string;
  subtitle: string;
  creating: boolean;
  secretStored: boolean;
  initialValues: SsoForm;
  busy: 'save' | 'test' | null;
  failure: string | null;
  testResult: OidcProviderTest | null;
  onClose: () => void;
  onSave: (values: SsoForm) => Promise<void>;
  onTest: (() => void) | null;
  onHelp: () => void;
  onReload: () => void;
}

export function SsoDrawer(props: SsoDrawerProps): ReactNode {
  const [revealSecret, setRevealSecret] = useState(false);
  return (
    <EntityDrawer<SsoForm>
      open
      onOpenChange={(next) => {
        if (!next) props.onClose();
      }}
      entityId={props.entityId}
      title={props.title}
      subtitle={props.subtitle}
      headerChips={
        <div className="flex w-full flex-col items-start gap-2">
          <button
            type="button"
            aria-label={SSO.help}
            onClick={props.onHelp}
            className="inline-flex size-[22px] shrink-0 items-center justify-center rounded-full border border-adm-kale/40 bg-adm-kale/8 text-[12px] font-bold text-adm-kale-dark hover:bg-adm-kale/15"
          >
            i
          </button>
          {props.failure ? <Banner kind="err">{props.failure}</Banner> : null}
          {props.testResult ? <Banner kind={props.testResult.ok ? 'ok' : 'err'}>{testLine(props.testResult)}</Banner> : null}
        </div>
      }
      schema={ssoSchema}
      fields={fields({
        creating: props.creating,
        secretStored: props.secretStored,
        revealSecret,
        onToggleReveal: () => setRevealSecret((prev) => !prev),
        busy: props.busy !== null,
        testing: props.busy === 'test',
        onTest: props.onTest,
      })}
      initialValues={props.initialValues}
      etag=""
      onSave={(values) => props.onSave(values)}
      onReload={props.onReload}
      labels={LABELS}
    />
  );
}
