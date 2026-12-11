import { z } from 'zod';
import type { OidcProvider, OidcProviderCreate, OidcProviderPatch } from './contract';

// Client id on the screen is the OIDC audience. client_id on the wire is the core client, stamped by the server.
export type SsoForm = {
  enterprise_id: string;
  idp: string;
  issuer: string;
  audience: string;
  groups_claim: string;
  scopes: string;
  redirect_uris: string;
  enabled: boolean;
  secret_ref: string;
}

export const DEFAULT_IDP = 'sso';
export const DEFAULT_SCOPES = 'openid, email, profile';

const required = (message: string) => z.string().trim().min(1, message);

// Create and edit share one object. Edit still carries enterprise id and identity provider, so the same checks hold.
export const ssoSchema = z.object({
  enterprise_id: required('Enterprise id is required'),
  idp: required('Identity provider is required'),
  issuer: required('Issuer is required'),
  audience: required('Client id is required'),
  groups_claim: z.string(),
  scopes: z.string(),
  redirect_uris: z.string(),
  enabled: z.boolean(),
  secret_ref: z.string(),
}) as z.ZodType<SsoForm, SsoForm>;

// `*` is the working-enterprise sentinel for every enterprise. It is not a core_enterprise id.
const EVERY_ENTERPRISE = '*';

export function concreteEnterprise(id: string | null | undefined): string {
  const value = id?.trim() ?? '';
  if (!value || value === EVERY_ENTERPRISE) return '';
  return value;
}

// The two callbacks the IdP sends the browser back to, on the origin the admin is using.
export function callbackUris(origin: string): string {
  const base = origin.replace(/\/$/, '');
  return `${base}/v1/app/auth/sso/callback\n${base}/v1/admin/auth/sso/callback`;
}

export function blankForm(options: { origin: string; enterpriseId?: string | null }): SsoForm {
  return {
    enterprise_id: concreteEnterprise(options.enterpriseId),
    idp: DEFAULT_IDP,
    issuer: '',
    audience: '',
    groups_claim: '',
    scopes: DEFAULT_SCOPES,
    redirect_uris: callbackUris(options.origin),
    enabled: true,
    secret_ref: '',
  };
}

const join = (values: readonly string[] | undefined) => (values ?? []).join('\n');

export function formFrom(provider: OidcProvider): SsoForm {
  return {
    enterprise_id: provider.enterprise_id,
    idp: provider.idp,
    issuer: provider.issuer,
    audience: provider.audience,
    groups_claim: provider.groups_claim ?? '',
    scopes: (provider.scopes ?? []).join(', '),
    redirect_uris: join(provider.redirect_uris),
    enabled: provider.enabled,
    secret_ref: provider.secret_ref ?? '',
  };
}

export function splitCsv(value: string): string[] {
  return value.split(',').map((part) => part.trim()).filter((part) => part.length > 0);
}

export function splitLines(value: string): string[] {
  return value.split(/\r?\n/).map((part) => part.trim()).filter((part) => part.length > 0);
}

export function createMissing(form: SsoForm): string | null {
  if (!form.enterprise_id.trim()) return 'Enterprise id is required';
  if (!form.idp.trim()) return 'Identity provider is required';
  if (!form.issuer.trim()) return 'Issuer is required';
  if (!form.audience.trim()) return 'Client id is required';
  return null;
}

function shared(form: SsoForm): Pick<OidcProviderCreate, 'issuer' | 'audience' | 'scopes' | 'groups_claim' | 'redirect_uris' | 'enabled' | 'secret_ref'> {
  const body: Pick<OidcProviderCreate, 'issuer' | 'audience' | 'scopes' | 'groups_claim' | 'redirect_uris' | 'enabled' | 'secret_ref'> = {
    issuer: form.issuer.trim(),
    audience: form.audience.trim(),
    scopes: splitCsv(form.scopes),
    groups_claim: form.groups_claim.trim(),
    redirect_uris: splitLines(form.redirect_uris),
    enabled: form.enabled,
  };
  const secret = form.secret_ref.trim();
  if (secret) body.secret_ref = secret;
  return body;
}

export function createBody(form: SsoForm): OidcProviderCreate {
  return {
    enterprise_id: form.enterprise_id.trim(),
    idp: form.idp.trim(),
    ...shared(form),
  };
}

export function patchBody(form: SsoForm): OidcProviderPatch {
  const { issuer, audience, scopes, groups_claim, redirect_uris, enabled, secret_ref } = shared(form);
  const body: OidcProviderPatch = { issuer, audience, scopes, groups_claim, redirect_uris, enabled };
  if (secret_ref) body.secret_ref = secret_ref;
  return body;
}

export function testLine(result: { ok: boolean; issuer?: string | undefined }): string {
  const issuer = result.issuer ? `, issuer ${result.issuer}` : '';
  return `ok ${result.ok}${issuer}`;
}
