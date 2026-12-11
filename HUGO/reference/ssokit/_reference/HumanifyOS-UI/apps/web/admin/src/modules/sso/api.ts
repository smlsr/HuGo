import type { AdminHttp } from '@/lib/http';
import {
  ssoProviderCreate,
  ssoProviderList,
  ssoProviderPatch,
  ssoProviderTest,
  type OidcProvider,
  type OidcProviderCreate,
  type OidcProviderList,
  type OidcProviderPatch,
  type OidcProviderTest,
} from './contract';

export const ssoKeys = {
  all: ['admin', 'sso', 'providers'] as const,
};

// The admin http client is typed to generated operations. These four are the same Operation shape.
async function send<T>(http: AdminHttp, op: unknown, opts?: { params?: { id: string }; body?: unknown }): Promise<T> {
  const res = await http.send(op as never, opts as never);
  return res.data as T;
}

export function listProviders(http: AdminHttp): Promise<OidcProviderList> {
  return send(http, ssoProviderList);
}

export function createProvider(http: AdminHttp, body: OidcProviderCreate): Promise<OidcProvider> {
  return send(http, ssoProviderCreate, { body });
}

export function patchProvider(http: AdminHttp, id: string, body: OidcProviderPatch): Promise<OidcProvider> {
  return send(http, ssoProviderPatch, { params: { id }, body });
}

export function testProvider(http: AdminHttp, id: string): Promise<OidcProviderTest> {
  return send(http, ssoProviderTest, { params: { id } });
}
