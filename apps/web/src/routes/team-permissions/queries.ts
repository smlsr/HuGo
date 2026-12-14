import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { components } from '@hugo/api-client-ts';
import { useApiClient } from '../../app/api';
import { extractApiError } from '../byok/queries';
import {
  MY_TEAM_MCP_SERVERS_QUERY_KEY,
  WORKSPACE_CAPABILITIES_QUERY_KEY,
} from '../../shell/workspaceCapabilities';
import { TEAM_INFERENCE_CONFIG_QUERY_KEY } from '../team-inference/queries';

export type TeamPermissionsConfig = components['schemas']['TeamPermissionsConfig'];
export type PutTeamPermissionsRequest = components['schemas']['PutTeamPermissionsRequest'];
export type TeamMcpServer = components['schemas']['TeamMcpServer'];
export type CreateTeamMcpServerRequest = components['schemas']['CreateTeamMcpServerRequest'];
export type UpdateTeamMcpServerRequest = components['schemas']['UpdateTeamMcpServerRequest'];
export type TeamSharedIntegration = components['schemas']['TeamSharedIntegration'];
export type UpsertTeamSharedIntegrationRequest =
  components['schemas']['UpsertTeamSharedIntegrationRequest'];
export type TeamSharedSkill = components['schemas']['TeamSharedSkill'];
export type UpsertTeamSharedSkillRequest = components['schemas']['UpsertTeamSharedSkillRequest'];
export type TeamSharedPlugin = components['schemas']['TeamSharedPlugin'];
export type UpsertTeamSharedPluginRequest = components['schemas']['UpsertTeamSharedPluginRequest'];

export const TEAM_PERMISSIONS_QUERY_KEY = ['team', 'permissions', 'config'] as const;

export class TeamPermissionsOrgRequiredError extends Error {
  constructor(message: string) {
    super(message);
    this.name = 'TeamPermissionsOrgRequiredError';
  }
}

function invalidatePermissionQueries(queryClient: ReturnType<typeof useQueryClient>) {
  void queryClient.invalidateQueries({ queryKey: TEAM_PERMISSIONS_QUERY_KEY });
  void queryClient.invalidateQueries({ queryKey: WORKSPACE_CAPABILITIES_QUERY_KEY });
  void queryClient.invalidateQueries({ queryKey: MY_TEAM_MCP_SERVERS_QUERY_KEY });
  void queryClient.invalidateQueries({ queryKey: TEAM_INFERENCE_CONFIG_QUERY_KEY });
}

export function useTeamPermissionsQuery(accountId: string, enabled: boolean) {
  const api = useApiClient();
  return useQuery({
    queryKey: [...TEAM_PERMISSIONS_QUERY_KEY, accountId] as const,
    enabled: enabled && accountId.trim() !== '',
    retry: (count, err) => {
      if (err instanceof TeamPermissionsOrgRequiredError) {
        return false;
      }
      return count < 1;
    },
    queryFn: async (): Promise<TeamPermissionsConfig> => {
      const { data, error, response } = await api.GET('/api/v1/accounts/{accountId}/permissions', {
        params: { path: { accountId } },
      });
      if (response.status === 403) {
        const rec = error as Record<string, unknown> | undefined;
        const code = typeof rec?.code === 'string' ? rec.code : '';
        if (code === 'team_permissions_org_required') {
          throw new TeamPermissionsOrgRequiredError(
            extractApiError(
              error,
              'Team / Org Permissions governance is only available on organization accounts.',
            ),
          );
        }
      }
      if (error || !response.ok || !data || typeof data.account_id !== 'string') {
        throw new Error(extractApiError(error, 'Unable to load Team / Org Permissions.'));
      }
      return data;
    },
  });
}

export function useUpdateTeamPermissionsMutation(accountId: string) {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (body: PutTeamPermissionsRequest): Promise<TeamPermissionsConfig> => {
      const { data, error, response } = await api.PUT('/api/v1/accounts/{accountId}/permissions', {
        params: { path: { accountId } },
        body,
      });
      if (error || !response.ok || !data) {
        throw new Error(extractApiError(error, 'Unable to save Team / Org Permissions.'));
      }
      return data;
    },
    onSuccess: (updated) => {
      queryClient.setQueryData([...TEAM_PERMISSIONS_QUERY_KEY, accountId], updated);
      invalidatePermissionQueries(queryClient);
    },
  });
}

export function useCreateTeamMcpServerMutation(accountId: string) {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (body: CreateTeamMcpServerRequest): Promise<TeamMcpServer> => {
      const { data, error, response } = await api.POST(
        '/api/v1/accounts/{accountId}/permissions/mcp-servers',
        {
          params: { path: { accountId } },
          body,
        },
      );
      if (error || !response.ok || !data) {
        throw new Error(extractApiError(error, 'Unable to add Team-Enabled MCP server.'));
      }
      return data;
    },
    onSuccess: () => invalidatePermissionQueries(queryClient),
  });
}

export function useUpdateTeamMcpServerMutation(accountId: string) {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({
      serverId,
      body,
    }: {
      serverId: string;
      body: UpdateTeamMcpServerRequest;
    }): Promise<TeamMcpServer> => {
      const { data, error, response } = await api.PATCH(
        '/api/v1/accounts/{accountId}/permissions/mcp-servers/{serverId}',
        {
          params: { path: { accountId, serverId } },
          body,
        },
      );
      if (error || !response.ok || !data) {
        throw new Error(extractApiError(error, 'Unable to update Team-Enabled MCP server.'));
      }
      return data;
    },
    onSuccess: () => invalidatePermissionQueries(queryClient),
  });
}

export function useDeleteTeamMcpServerMutation(accountId: string) {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (serverId: string): Promise<void> => {
      const { error, response } = await api.DELETE(
        '/api/v1/accounts/{accountId}/permissions/mcp-servers/{serverId}',
        {
          params: { path: { accountId, serverId } },
        },
      );
      if (error || !response.ok) {
        throw new Error(extractApiError(error, 'Unable to remove Team-Enabled MCP server.'));
      }
    },
    onSuccess: () => invalidatePermissionQueries(queryClient),
  });
}

export function useUpsertTeamIntegrationMutation(accountId: string) {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (
      body: UpsertTeamSharedIntegrationRequest,
    ): Promise<TeamSharedIntegration> => {
      const { data, error, response } = await api.POST(
        '/api/v1/accounts/{accountId}/permissions/integrations',
        {
          params: { path: { accountId } },
          body,
        },
      );
      if (error || !response.ok || !data) {
        throw new Error(extractApiError(error, 'Unable to save Team Integration.'));
      }
      return data;
    },
    onSuccess: () => invalidatePermissionQueries(queryClient),
  });
}

export function useDeleteTeamIntegrationMutation(accountId: string) {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (integrationId: string): Promise<void> => {
      const { error, response } = await api.DELETE(
        '/api/v1/accounts/{accountId}/permissions/integrations/{integrationId}',
        {
          params: { path: { accountId, integrationId } },
        },
      );
      if (error || !response.ok) {
        throw new Error(extractApiError(error, 'Unable to remove Team Integration.'));
      }
    },
    onSuccess: () => invalidatePermissionQueries(queryClient),
  });
}

export function useUpsertTeamSkillMutation(accountId: string) {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (body: UpsertTeamSharedSkillRequest): Promise<TeamSharedSkill> => {
      const { data, error, response } = await api.POST(
        '/api/v1/accounts/{accountId}/permissions/skills',
        {
          params: { path: { accountId } },
          body,
        },
      );
      if (error || !response.ok || !data) {
        throw new Error(extractApiError(error, 'Unable to save Team Skill.'));
      }
      return data;
    },
    onSuccess: () => invalidatePermissionQueries(queryClient),
  });
}

export function useDeleteTeamSkillMutation(accountId: string) {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (skillId: string): Promise<void> => {
      const { error, response } = await api.DELETE(
        '/api/v1/accounts/{accountId}/permissions/skills/{skillId}',
        {
          params: { path: { accountId, skillId } },
        },
      );
      if (error || !response.ok) {
        throw new Error(extractApiError(error, 'Unable to remove Team Skill.'));
      }
    },
    onSuccess: () => invalidatePermissionQueries(queryClient),
  });
}

export function useUpsertTeamPluginMutation(accountId: string) {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (body: UpsertTeamSharedPluginRequest): Promise<TeamSharedPlugin> => {
      const { data, error, response } = await api.POST(
        '/api/v1/accounts/{accountId}/permissions/plugins',
        {
          params: { path: { accountId } },
          body,
        },
      );
      if (error || !response.ok || !data) {
        throw new Error(extractApiError(error, 'Unable to save Team Plugin.'));
      }
      return data;
    },
    onSuccess: () => invalidatePermissionQueries(queryClient),
  });
}

export function useDeleteTeamPluginMutation(accountId: string) {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (pluginId: string): Promise<void> => {
      const { error, response } = await api.DELETE(
        '/api/v1/accounts/{accountId}/permissions/plugins/{pluginId}',
        {
          params: { path: { accountId, pluginId } },
        },
      );
      if (error || !response.ok) {
        throw new Error(extractApiError(error, 'Unable to remove Team Plugin.'));
      }
    },
    onSuccess: () => invalidatePermissionQueries(queryClient),
  });
}
