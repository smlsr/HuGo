import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { ApiClient, components, operations } from '@hugo/api-client-ts';
import { createIdempotencyKey, useApiClient } from '../../app/api';

export type IntegrationTemplate = components['schemas']['IntegrationTemplate'];
export type KnownConnectorDirectoryEntry = components['schemas']['KnownConnectorDirectoryEntry'];
export type DiscoveredIntegration = components['schemas']['DiscoveredIntegration'];
export type IntegrationDiscoverRequest = components['schemas']['IntegrationDiscoverRequest'];
export type IntegrationDiscoverResponse = components['schemas']['IntegrationDiscoverResponse'];
export type IntegrationDomainPolicy = components['schemas']['IntegrationDomainPolicy'];
export type IntegrationDecisionRequest = components['schemas']['IntegrationDecisionRequest'];
export type IntegrationDecisionResponse = components['schemas']['IntegrationDecisionResponse'];
export type PutIntegrationDomainPolicyRequest =
  components['schemas']['PutIntegrationDomainPolicyRequest'];

export type IntegrationRoutingMode = IntegrationDomainPolicy['routing_mode'];
export type IntegrationCandidateStatus = DiscoveredIntegration['status'];

export const integrationKeys = {
  all: ['integrations'] as const,
  top20: (filters: { category?: string; connectorKind?: string }) =>
    [...integrationKeys.all, 'top20', filters] as const,
  directory: (domain?: string) => [...integrationKeys.all, 'directory', domain ?? ''] as const,
  policies: (domain?: string) => [...integrationKeys.all, 'policies', domain ?? ''] as const,
};

function readProblemMessage(error: unknown, fallback: string): string {
  if (error && typeof error === 'object') {
    const rec = error as Record<string, unknown>;
    if (typeof rec.detail === 'string' && rec.detail.trim() !== '') {
      return rec.detail.trim();
    }
    if (typeof rec.title === 'string' && rec.title.trim() !== '') {
      return rec.title.trim();
    }
  }
  return fallback;
}

export async function fetchTop20Integrations(
  client: ApiClient,
  filters: { category?: string; connectorKind?: string } = {},
  signal?: AbortSignal,
): Promise<IntegrationTemplate[]> {
  const { data, error, response } = await client.GET('/api/v1/integrations/top20', {
    params: {
      query: {
        ...(filters.category ? { category: filters.category } : {}),
        ...(filters.connectorKind ? { connector_kind: filters.connectorKind } : {}),
      },
    },
    signal,
  });

  if (!response.ok || !data) {
    throw new Error(
      readProblemMessage(error, `Failed to load Top-20 integrations (HTTP ${response.status}).`),
    );
  }
  return data.items;
}

export async function fetchKnownDirectory(
  client: ApiClient,
  domain?: string,
  signal?: AbortSignal,
): Promise<KnownConnectorDirectoryEntry[]> {
  const { data, error, response } = await client.GET('/api/v1/integrations/directory', {
    params: {
      query: domain ? { domain } : {},
    },
    signal,
  });

  if (!response.ok || !data) {
    throw new Error(
      readProblemMessage(
        error,
        `Failed to load known connector directory (HTTP ${response.status}).`,
      ),
    );
  }
  return data.items;
}

export async function fetchDomainPolicies(
  client: ApiClient,
  domain?: string,
  signal?: AbortSignal,
): Promise<IntegrationDomainPolicy[]> {
  const { data, error, response } = await client.GET('/api/v1/integrations/domain-policies', {
    params: {
      query: domain ? { domain } : {},
    },
    signal,
  });

  if (!response.ok || !data) {
    throw new Error(
      readProblemMessage(error, `Failed to load domain policies (HTTP ${response.status}).`),
    );
  }
  return data.items;
}

export async function discoverDomainIntegrationsRequest(
  client: ApiClient,
  body: IntegrationDiscoverRequest,
): Promise<IntegrationDiscoverResponse> {
  const { data, error, response } = await client.POST('/api/v1/integrations/discover', {
    params: {
      header: {
        'Idempotency-Key': createIdempotencyKey('int-discover'),
      },
    },
    body,
  });

  if (!response.ok || !data) {
    throw new Error(
      readProblemMessage(
        error,
        `Failed to discover integrations for ${body.domain} (HTTP ${response.status}).`,
      ),
    );
  }
  return data;
}

export async function decideDiscoveredIntegrationRequest(
  client: ApiClient,
  id: string,
  body: IntegrationDecisionRequest,
): Promise<IntegrationDecisionResponse> {
  const { data, error, response } = await client.POST('/api/v1/integrations/discover/{id}:decide', {
    params: {
      path: { id },
      header: {
        'Idempotency-Key': createIdempotencyKey('int-decide'),
      },
    },
    body,
  });

  if (!response.ok || !data) {
    throw new Error(
      readProblemMessage(error, `Failed to record integration decision (HTTP ${response.status}).`),
    );
  }
  return data;
}

export async function putDomainRoutingPolicyRequest(
  client: ApiClient,
  body: PutIntegrationDomainPolicyRequest,
): Promise<IntegrationDomainPolicy> {
  const { data, error, response } = await client.PUT('/api/v1/integrations/domain-policies', {
    params: {
      header: {
        'Idempotency-Key': createIdempotencyKey('int-policy'),
      },
    },
    body,
  });

  if (!response.ok || !data) {
    throw new Error(
      readProblemMessage(error, `Failed to save domain policy (HTTP ${response.status}).`),
    );
  }
  return data;
}

export interface ConnectTemplateInput {
  template: IntegrationTemplate;
  serverName: string;
  endpointUrl?: string;
  envRefs: Record<string, string>;
  headerRefs: Record<string, string>;
  startOAuth: boolean;
}

export interface ConnectTemplateResult {
  serverId: string;
  serverName: string;
  oauthAuthorizeUrl?: string;
  oauthError?: string;
}

export type McpOAuthStartResponse = components['schemas']['McpOAuthStartResponse'];
type CreateMcpServerBody =
  operations['createMcpServer']['requestBody']['content']['application/json'];

export interface StartServerOAuthResult {
  oauthAuthorizeUrl?: string;
  oauthError?: string;
}

export async function startServerOAuthRequest(
  client: ApiClient,
  serverId: string,
  scopes?: readonly string[],
): Promise<StartServerOAuthResult> {
  const oauthResp = await client.POST('/api/v1/mcp/servers/{serverId}/oauth/start', {
    params: {
      path: { serverId },
      header: {
        'Idempotency-Key': createIdempotencyKey('int-oauth'),
      },
    },
    body: {
      ...(scopes && scopes.length > 0 ? { scopes: [...scopes] } : {}),
    },
  });

  if (!oauthResp.response.ok) {
    return {
      oauthError: readProblemMessage(
        oauthResp.error,
        `Connector was registered, but OAuth authorization failed to start (HTTP ${oauthResp.response.status}).`,
      ),
    };
  }

  const authorizationUrl = oauthResp.data?.authorization_url?.trim();
  if (!authorizationUrl) {
    return {
      oauthError:
        'Connector was registered, but OAuth authorization_url was missing in the server response.',
    };
  }

  return {
    oauthAuthorizeUrl: authorizationUrl,
  };
}

export async function connectTemplateRequest(
  client: ApiClient,
  input: ConnectTemplateInput,
): Promise<ConnectTemplateResult> {
  const transport = input.template.default_transport || 'http';
  const payload: CreateMcpServerBody = {
    name: input.serverName,
    transport,
    runs_on: input.template.default_runs_on || 'cloud',
    scope: 'account',
    source: `top20:${input.template.id}`,
    enabled: true,
    sampling: false,
  };

  if (transport === 'stdio') {
    if (input.template.default_command) {
      payload.command = input.template.default_command;
    }
    if (input.template.default_args && input.template.default_args.length > 0) {
      payload.args = input.template.default_args;
    }
  } else {
    payload.url = input.endpointUrl?.trim() || input.template.default_url || '';
  }

  if (Object.keys(input.envRefs).length > 0) {
    payload.env_refs = input.envRefs;
  }
  if (Object.keys(input.headerRefs).length > 0) {
    payload.header_refs = input.headerRefs;
  }

  const created = await client.POST('/api/v1/mcp/servers', {
    params: {
      header: {
        'Idempotency-Key': createIdempotencyKey('int-connect'),
      },
    },
    body: payload,
  });

  if (!created.response.ok || !created.data) {
    throw new Error(
      readProblemMessage(
        created.error,
        `Failed to connect ${input.template.vendor_name} (HTTP ${created.response.status}).`,
      ),
    );
  }

  const serverId = created.data.id ?? '';
  const serverName = created.data.name ?? input.serverName;
  let oauthAuthorizeUrl: string | undefined;
  let oauthError: string | undefined;

  if (serverId && input.startOAuth && input.template.auth_method.toLowerCase().includes('oauth')) {
    const oauthResult = await startServerOAuthRequest(
      client,
      serverId,
      input.template.oauth_scopes,
    );
    oauthAuthorizeUrl = oauthResult.oauthAuthorizeUrl;
    oauthError = oauthResult.oauthError;
  }

  return {
    serverId,
    serverName,
    oauthAuthorizeUrl,
    oauthError,
  };
}

export function useTop20IntegrationsQuery(
  filters: { category?: string; connectorKind?: string } = {},
  enabled = true,
) {
  const client = useApiClient();
  return useQuery({
    queryKey: integrationKeys.top20(filters),
    queryFn: ({ signal }) => fetchTop20Integrations(client, filters, signal),
    enabled,
  });
}

export function useKnownDirectoryQuery(domain?: string, enabled = true) {
  const client = useApiClient();
  return useQuery({
    queryKey: integrationKeys.directory(domain),
    queryFn: ({ signal }) => fetchKnownDirectory(client, domain, signal),
    enabled,
  });
}

export function useDomainPoliciesQuery(domain?: string, enabled = true) {
  const client = useApiClient();
  return useQuery({
    queryKey: integrationKeys.policies(domain),
    queryFn: ({ signal }) => fetchDomainPolicies(client, domain, signal),
    enabled,
  });
}

export function useDiscoverDomainIntegrationsMutation() {
  const client = useApiClient();
  return useMutation({
    mutationFn: (body: IntegrationDiscoverRequest) =>
      discoverDomainIntegrationsRequest(client, body),
  });
}

export function useDecideDiscoveredIntegrationMutation() {
  const client = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ id, body }: { id: string; body: IntegrationDecisionRequest }) =>
      decideDiscoveredIntegrationRequest(client, id, body),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: integrationKeys.policies() });
    },
  });
}

export function usePutDomainRoutingPolicyMutation() {
  const client = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (body: PutIntegrationDomainPolicyRequest) =>
      putDomainRoutingPolicyRequest(client, body),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: integrationKeys.policies() });
    },
  });
}

export function useConnectTemplateMutation() {
  const client = useApiClient();
  return useMutation({
    mutationFn: (input: ConnectTemplateInput) => connectTemplateRequest(client, input),
  });
}

export function useStartServerOAuthMutation() {
  const client = useApiClient();
  return useMutation({
    mutationFn: ({ serverId, scopes }: { serverId: string; scopes?: readonly string[] }) =>
      startServerOAuthRequest(client, serverId, scopes),
  });
}
