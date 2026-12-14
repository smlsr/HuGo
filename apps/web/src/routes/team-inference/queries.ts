import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { components } from '@hugo/api-client-ts';
import { useApiClient } from '../../app/api';
import { extractApiError } from '../byok/queries';

export type TeamInferenceConfig = components['schemas']['TeamInferenceConfig'];
export type PutTeamInferenceConfigRequest = components['schemas']['PutTeamInferenceConfigRequest'];
export type TeamByokKey = components['schemas']['TeamByokKey'];
export type CreateByokKeyRequest = components['schemas']['CreateByokKeyRequest'];
export type RotateByokKeyRequest = components['schemas']['RotateByokKeyRequest'];

export const TEAM_INFERENCE_CONFIG_QUERY_KEY = ['team', 'inference', 'config'] as const;

export class TeamInferenceOrgRequiredError extends Error {
  constructor(message: string) {
    super(message);
    this.name = 'TeamInferenceOrgRequiredError';
  }
}

export function useTeamInferenceConfigQuery(enabled: boolean) {
  const api = useApiClient();
  return useQuery({
    queryKey: TEAM_INFERENCE_CONFIG_QUERY_KEY,
    enabled,
    retry: (count, err) => {
      if (err instanceof TeamInferenceOrgRequiredError) {
        return false;
      }
      return count < 1;
    },
    queryFn: async (): Promise<TeamInferenceConfig> => {
      const { data, error, response } = await api.GET('/api/v1/team/inference');
      if (response.status === 403) {
        const rec = error as Record<string, unknown> | undefined;
        const code = typeof rec?.code === 'string' ? rec.code : '';
        if (code === 'team_inference_org_required') {
          throw new TeamInferenceOrgRequiredError(
            extractApiError(
              error,
              'Team/Org inference governance is only available on organization accounts.',
            ),
          );
        }
      }
      if (error || !response.ok || !data) {
        throw new Error(extractApiError(error, 'Unable to load Team/Org inference configuration.'));
      }
      return data;
    },
  });
}

export function useUpdateTeamInferenceConfigMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (body: PutTeamInferenceConfigRequest): Promise<TeamInferenceConfig> => {
      const { data, error, response } = await api.PUT('/api/v1/team/inference', { body });
      if (error || !response.ok || !data) {
        throw new Error(extractApiError(error, 'Unable to update Team/Org inference policy.'));
      }
      return data;
    },
    onSuccess: (updated) => {
      queryClient.setQueryData(TEAM_INFERENCE_CONFIG_QUERY_KEY, updated);
    },
  });
}

export function useCreateTeamByokKeyMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (body: CreateByokKeyRequest): Promise<TeamByokKey> => {
      const { data, error, response } = await api.POST('/api/v1/team/inference/byok-keys', {
        body,
      });
      if (error || !response.ok || !data) {
        throw new Error(extractApiError(error, 'Unable to add Team BYOK key.'));
      }
      return data;
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: TEAM_INFERENCE_CONFIG_QUERY_KEY });
    },
  });
}

export function useRotateTeamByokKeyMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (vars: {
      keyId: string;
      body: RotateByokKeyRequest;
    }): Promise<TeamByokKey> => {
      const { data, error, response } = await api.POST(
        '/api/v1/team/inference/byok-keys/{keyId}/rotate',
        {
          params: { path: { keyId: vars.keyId } },
          body: vars.body,
        },
      );
      if (error || !response.ok || !data) {
        throw new Error(extractApiError(error, 'Unable to rotate Team BYOK key.'));
      }
      return data;
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: TEAM_INFERENCE_CONFIG_QUERY_KEY });
    },
  });
}

export function useRevokeTeamByokKeyMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (keyId: string): Promise<TeamByokKey> => {
      const { data, error, response } = await api.DELETE(
        '/api/v1/team/inference/byok-keys/{keyId}',
        {
          params: { path: { keyId } },
        },
      );
      if (error || !response.ok || !data) {
        throw new Error(extractApiError(error, 'Unable to revoke Team BYOK key.'));
      }
      return data;
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: TEAM_INFERENCE_CONFIG_QUERY_KEY });
    },
  });
}
