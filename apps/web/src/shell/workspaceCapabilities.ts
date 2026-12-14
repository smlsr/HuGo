import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { components } from '@hugo/api-client-ts';
import { useApiClient } from '../app/api';

export type WorkspaceCapabilities = components['schemas']['WorkspaceCapabilities'];
export type SettingsMenuItemCapability = components['schemas']['SettingsMenuItemCapability'];
export type WorkspaceSettingsMenuCapabilities =
  components['schemas']['WorkspaceSettingsMenuCapabilities'];
export type MemberTeamMcpServer = components['schemas']['MemberTeamMcpServer'];
export type TeamSharedIntegration = components['schemas']['TeamSharedIntegration'];
export type TeamSharedSkill = components['schemas']['TeamSharedSkill'];
export type TeamSharedPlugin = components['schemas']['TeamSharedPlugin'];
export type ConnectTeamMcpAuthRequest = components['schemas']['ConnectTeamMcpAuthRequest'];

export const WORKSPACE_CAPABILITIES_QUERY_KEY = ['shell', 'workspace-capabilities'] as const;
export const MY_TEAM_MCP_SERVERS_QUERY_KEY = ['me', 'team-mcp-servers'] as const;

export interface UseWorkspaceCapabilitiesOptions {
  readonly userId?: string;
  readonly accountId?: string;
  readonly enabled: boolean;
}

export function useWorkspaceCapabilitiesQuery(options: UseWorkspaceCapabilitiesOptions) {
  const api = useApiClient();
  const userId = options.userId ?? '';
  const accountId = options.accountId ?? '';

  return useQuery<WorkspaceCapabilities | null>({
    queryKey: [...WORKSPACE_CAPABILITIES_QUERY_KEY, userId, accountId] as const,
    enabled: options.enabled && userId !== '',
    staleTime: 30_000,
    queryFn: async ({ signal }) => {
      try {
        const { data, response } = await api.GET('/api/v1/me/workspace-capabilities', {
          signal,
        });
        if (!response.ok || !data) {
          return null;
        }
        const raw = data as Partial<WorkspaceCapabilities>;
        if (
          typeof raw.account_id !== 'string' ||
          typeof raw.allow_personal_mcp !== 'boolean' ||
          typeof raw.settings_menu !== 'object' ||
          raw.settings_menu === null
        ) {
          return null;
        }
        return data;
      } catch (err) {
        if (signal?.aborted) {
          throw err;
        }
        return null;
      }
    },
  });
}

export function useMyTeamMcpServersQuery(enabled: boolean) {
  const api = useApiClient();
  return useQuery<MemberTeamMcpServer[]>({
    queryKey: MY_TEAM_MCP_SERVERS_QUERY_KEY,
    enabled,
    staleTime: 15_000,
    queryFn: async ({ signal }) => {
      const { data, response } = await api.GET('/api/v1/me/team-mcp-servers', { signal });
      if (!response.ok || !data) {
        return [];
      }
      return data.items ?? [];
    },
  });
}

export function useConnectMyTeamMcpAuthMutation() {
  const api = useApiClient();
  const qc = useQueryClient();
  return useMutation<
    MemberTeamMcpServer,
    Error,
    { serverId: string; body: ConnectTeamMcpAuthRequest }
  >({
    mutationFn: async ({ serverId, body }) => {
      const { data, error, response } = await api.PUT(
        '/api/v1/me/team-mcp-servers/{serverId}/auth',
        {
          params: { path: { serverId } },
          body,
        },
      );
      if (!response.ok || !data) {
        const errObj = error as { detail?: string; code?: string } | undefined;
        throw new Error(
          errObj?.detail ?? 'Failed to connect your personal credentials to Team MCP server.',
        );
      }
      return data;
    },
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: MY_TEAM_MCP_SERVERS_QUERY_KEY });
      void qc.invalidateQueries({ queryKey: WORKSPACE_CAPABILITIES_QUERY_KEY });
    },
  });
}

export function useDisconnectMyTeamMcpAuthMutation() {
  const api = useApiClient();
  const qc = useQueryClient();
  return useMutation<MemberTeamMcpServer, Error, { serverId: string }>({
    mutationFn: async ({ serverId }) => {
      const { data, error, response } = await api.DELETE(
        '/api/v1/me/team-mcp-servers/{serverId}/auth',
        {
          params: { path: { serverId } },
        },
      );
      if (!response.ok || !data) {
        const errObj = error as { detail?: string; code?: string } | undefined;
        throw new Error(
          errObj?.detail ?? 'Failed to disconnect your Team MCP credentials.',
        );
      }
      return data;
    },
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: MY_TEAM_MCP_SERVERS_QUERY_KEY });
      void qc.invalidateQueries({ queryKey: WORKSPACE_CAPABILITIES_QUERY_KEY });
    },
  });
}
