import createClient, { type Client, type ClientOptions } from 'openapi-fetch';
import type { components, operations, paths, webhooks } from './schema.gen.js';

export type { components, operations, paths, webhooks };
export * from './events.gen.js';

export type ApiClient = Client<paths>;
export type ApiClientOptions = ClientOptions;

export function createApiClient(options?: ApiClientOptions): ApiClient {
  return createClient<paths>(options);
}
