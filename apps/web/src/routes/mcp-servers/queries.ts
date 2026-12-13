import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { components } from '@hugo/api-client-ts';
import { createIdempotencyKey, useApiClient } from '../../app/api';

export type McpServer = components['schemas']['McpServer'];
export type McpParseDraft = components['schemas']['McpParseDraft'];
export type McpParseResponse = components['schemas']['McpParseResponse'];
export type McpTool = components['schemas']['McpTool'];
export type McpTestResult = components['schemas']['McpTestResult'];
export type McpOAuthStartResponse = components['schemas']['McpOAuthStartResponse'];
export type IntegrationDomainPolicy = components['schemas']['IntegrationDomainPolicy'];
export type PutIntegrationDomainPolicyRequest =
  components['schemas']['PutIntegrationDomainPolicyRequest'];

export interface McpApiError extends Error {
  status?: number;
  code?: string;
  offline?: boolean;
}

export function createMcpApiError(
  error: unknown,
  status: number | undefined,
  fallbackMessage: string,
): McpApiError {
  const errRecord =
    error !== null && typeof error === 'object' && !Array.isArray(error)
      ? (error as Record<string, unknown>)
      : null;

  const detail =
    typeof errRecord?.detail === 'string' && errRecord.detail.trim() !== ''
      ? errRecord.detail.trim()
      : typeof errRecord?.title === 'string' && errRecord.title.trim() !== ''
        ? errRecord.title.trim()
        : fallbackMessage;

  const code =
    typeof errRecord?.code === 'string' && errRecord.code.trim() !== ''
      ? errRecord.code.trim()
      : undefined;

  const err = new Error(detail) as McpApiError;
  err.status = status;
  err.code = code;
  err.offline = status === 503 && code === 'bot_offline';
  return err;
}

export function isMcpOfflineError(error: unknown): boolean {
  if (!error || typeof error !== 'object') return false;
  const rec = error as { offline?: boolean; status?: number; code?: string; name?: string };
  if (rec.offline === true) return true;
  if (rec.status === 503 && rec.code === 'bot_offline') return true;
  if (rec.name === 'TypeError' && typeof navigator !== 'undefined' && !navigator.onLine) {
    return true;
  }
  return false;
}

export const mcpQueryKeys = {
  servers: ['mcp', 'servers'] as const,
  detail: (serverId: string) => ['mcp', 'server', serverId] as const,
  tools: (serverId: string) => ['mcp', 'tools', serverId] as const,
  domainPolicies: ['mcp', 'domain-policies'] as const,
};

export function useMcpServersQuery() {
  const api = useApiClient();
  return useQuery({
    queryKey: mcpQueryKeys.servers,
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/mcp/servers', { signal });
      if (!response.ok || !data) {
        throw createMcpApiError(
          error,
          response.status,
          `Unable to load MCP servers (HTTP ${response.status}).`,
        );
      }
      return data.items;
    },
  });
}

export function useMcpToolsQuery(serverId: string | undefined) {
  const api = useApiClient();
  return useQuery({
    queryKey: mcpQueryKeys.tools(serverId ?? ''),
    enabled: Boolean(serverId),
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/mcp/servers/{serverId}/tools', {
        params: { path: { serverId: serverId! } },
        signal,
      });
      if (!response.ok || !data) {
        throw createMcpApiError(
          error,
          response.status,
          `Unable to load MCP tools (HTTP ${response.status}).`,
        );
      }
      return data.items;
    },
  });
}

export function useDomainPoliciesQuery(enabled: boolean) {
  const api = useApiClient();
  return useQuery({
    queryKey: mcpQueryKeys.domainPolicies,
    enabled,
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/integrations/domain-policies', {
        signal,
      });
      if (response.status === 404 || response.status === 403) {
        return [] as IntegrationDomainPolicy[];
      }
      if (!response.ok || !data) {
        throw createMcpApiError(
          error,
          response.status,
          `Unable to load domain routing policies (HTTP ${response.status}).`,
        );
      }
      return data.items;
    },
  });
}

export function useParseMcpPasteMutation() {
  const api = useApiClient();
  return useMutation({
    mutationFn: async (input: string) => {
      const { data, error, response } = await api.POST('/api/v1/mcp/parse', {
        params: {
          header: { 'Idempotency-Key': createIdempotencyKey('mcp-parse') },
        },
        body: { input },
      });
      if (!response.ok || !data) {
        throw createMcpApiError(
          error,
          response.status,
          `Unable to parse MCP snippet (HTTP ${response.status}).`,
        );
      }
      return data;
    },
  });
}

export function useCreateMcpServerMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (body: Record<string, unknown>) => {
      const { data, error, response } = await api.POST('/api/v1/mcp/servers', {
        params: {
          header: { 'Idempotency-Key': createIdempotencyKey('mcp-create') },
        },
        body,
      });
      if (!response.ok || !data) {
        throw createMcpApiError(
          error,
          response.status,
          `Unable to create MCP server (HTTP ${response.status}).`,
        );
      }
      return data;
    },
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: mcpQueryKeys.servers });
    },
  });
}

export function useUpdateMcpServerMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({
      serverId,
      body,
    }: {
      serverId: string;
      body: Record<string, unknown>;
    }) => {
      const { data, error, response } = await api.PATCH('/api/v1/mcp/servers/{serverId}', {
        params: {
          path: { serverId },
          header: { 'Idempotency-Key': createIdempotencyKey('mcp-update') },
        },
        body,
      });
      if (!response.ok || !data) {
        throw createMcpApiError(
          error,
          response.status,
          `Unable to update MCP server (HTTP ${response.status}).`,
        );
      }
      return data;
    },
    onSuccess: async (_data, vars) => {
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: mcpQueryKeys.servers }),
        queryClient.invalidateQueries({ queryKey: mcpQueryKeys.detail(vars.serverId) }),
      ]);
    },
  });
}

export function useDeleteMcpServerMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (serverId: string) => {
      const { error, response } = await api.DELETE('/api/v1/mcp/servers/{serverId}', {
        params: {
          path: { serverId },
          header: { 'Idempotency-Key': createIdempotencyKey('mcp-delete') },
        },
      });
      if (!response.ok) {
        throw createMcpApiError(
          error,
          response.status,
          `Unable to delete MCP server (HTTP ${response.status}).`,
        );
      }
      return serverId;
    },
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: mcpQueryKeys.servers });
    },
  });
}

export function useTestMcpServerMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (serverId: string) => {
      const { data, error, response } = await api.POST('/api/v1/mcp/servers/{serverId}/test', {
        params: {
          path: { serverId },
          header: { 'Idempotency-Key': createIdempotencyKey('mcp-test') },
        },
        body: {},
      });
      if (!response.ok || !data) {
        throw createMcpApiError(
          error,
          response.status,
          `MCP server test failed (HTTP ${response.status}).`,
        );
      }
      return data;
    },
    onSuccess: async (_data, serverId) => {
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: mcpQueryKeys.servers }),
        queryClient.invalidateQueries({ queryKey: mcpQueryKeys.tools(serverId) }),
      ]);
    },
  });
}

export function usePutMcpToolPolicyMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({
      serverId,
      tool,
      policy,
    }: {
      serverId: string;
      tool: string;
      policy: McpTool['policy'];
    }) => {
      const { data, error, response } = await api.PUT(
        '/api/v1/mcp/servers/{serverId}/tools/{tool}/policy',
        {
          params: {
            path: { serverId, tool },
            header: { 'Idempotency-Key': createIdempotencyKey('mcp-tool-policy') },
          },
          body: { policy },
        },
      );
      if (!response.ok || !data) {
        throw createMcpApiError(
          error,
          response.status,
          `Unable to save tool policy for "${tool}" (HTTP ${response.status}).`,
        );
      }
      return data;
    },
    onSuccess: async (_data, vars) => {
      await queryClient.invalidateQueries({ queryKey: mcpQueryKeys.tools(vars.serverId) });
    },
  });
}

export function useStartMcpOAuthMutation() {
  const api = useApiClient();
  return useMutation({
    mutationFn: async (serverId: string) => {
      const { data, error, response } = await api.POST(
        '/api/v1/mcp/servers/{serverId}/oauth/start',
        {
          params: {
            path: { serverId },
            header: { 'Idempotency-Key': createIdempotencyKey('mcp-oauth') },
          },
          body: {},
        },
      );
      if (!response.ok || !data) {
        throw createMcpApiError(
          error,
          response.status,
          `Unable to start OAuth sign-in (HTTP ${response.status}).`,
        );
      }
      return data;
    },
  });
}

export function usePutDomainRoutingPolicyMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (body: PutIntegrationDomainPolicyRequest) => {
      const { data, error, response } = await api.PUT('/api/v1/integrations/domain-policies', {
        params: {
          header: { 'Idempotency-Key': createIdempotencyKey('domain-policy') },
        },
        body,
      });
      if (!response.ok || !data) {
        throw createMcpApiError(
          error,
          response.status,
          `Unable to save domain routing policy (HTTP ${response.status}).`,
        );
      }
      return data;
    },
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: mcpQueryKeys.domainPolicies });
    },
  });
}
