// shortcut: these schemas mirror OidcProvider* in the admin OpenAPI (ssoProviderList, ssoProviderCreate,
// ssoProviderPatch, ssoProviderTest). packages/contracts/admin in this repo does not list those operations yet.
import type { Operation } from '@hos/platform/http';
import { z } from 'zod';

const textList = z.array(z.string());

export const OidcProvider = z.strictObject({
  id: z.string(),
  enterprise_id: z.string(),
  client_id: z.string().nullable().optional(),
  idp: z.string(),
  issuer: z.string(),
  audience: z.string(),
  scopes: textList.optional(),
  groups_claim: z.string().optional(),
  redirect_uris: textList.optional(),
  secret_ref: z.string().nullable().optional(),
  secret_set: z.boolean(),
  enabled: z.boolean(),
});
export type OidcProvider = z.infer<typeof OidcProvider>;

export const OidcProviderList = z.strictObject({
  providers: z.array(OidcProvider),
});
export type OidcProviderList = z.infer<typeof OidcProviderList>;

export const OidcProviderCreate = z.strictObject({
  enterprise_id: z.string(),
  client_id: z.string().nullable().optional(),
  idp: z.string(),
  issuer: z.string(),
  audience: z.string(),
  scopes: textList.optional(),
  groups_claim: z.string().optional(),
  redirect_uris: textList.optional(),
  secret_ref: z.string().optional(),
  enabled: z.boolean().optional(),
});
export type OidcProviderCreate = z.infer<typeof OidcProviderCreate>;

export const OidcProviderPatch = z.strictObject({
  client_id: z.string().nullable().optional(),
  issuer: z.string().optional(),
  audience: z.string().optional(),
  scopes: textList.optional(),
  groups_claim: z.string().optional(),
  redirect_uris: textList.optional(),
  secret_ref: z.string().optional(),
  enabled: z.boolean().optional(),
});
export type OidcProviderPatch = z.infer<typeof OidcProviderPatch>;

export const OidcProviderTest = z.strictObject({
  ok: z.boolean(),
  issuer: z.string().optional(),
});
export type OidcProviderTest = z.infer<typeof OidcProviderTest>;

const json = { bodyType: 'json', responseType: 'json' } as const;

export const ssoProviderList = {
  operationId: 'ssoProviderList',
  method: 'GET',
  path: '/admin/sso/providers',
  bodyType: 'none',
  response: OidcProviderList,
  responseType: 'json',
  status: 200,
  errors: [401, 403],
} as const satisfies Operation;

export const ssoProviderCreate = {
  operationId: 'ssoProviderCreate',
  method: 'POST',
  path: '/admin/sso/providers',
  body: OidcProviderCreate,
  response: OidcProvider,
  status: 200,
  errors: [401, 403, 409, 422],
  ...json,
} as const satisfies Operation;

export const ssoProviderPatch = {
  operationId: 'ssoProviderPatch',
  method: 'PATCH',
  path: '/admin/sso/providers/{id}',
  params: z.object({ id: z.string() }),
  body: OidcProviderPatch,
  response: OidcProvider,
  status: 200,
  errors: [401, 403, 404, 422],
  ...json,
} as const satisfies Operation;

export const ssoProviderTest = {
  operationId: 'ssoProviderTest',
  method: 'POST',
  path: '/admin/sso/providers/{id}:test',
  params: z.object({ id: z.string() }),
  bodyType: 'none',
  response: OidcProviderTest,
  responseType: 'json',
  status: 200,
  errors: [401, 403, 404, 422],
} as const satisfies Operation;
