import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { components } from '@hugo/api-client-ts';
import { useApiClient } from '../../app/api';
import { extractApiError } from '../byok/queries';

export type PlatformJevOverview = components['schemas']['PlatformJevOverview'];
export type PlatformJevSettings = components['schemas']['PlatformJevSettings'];
export type PutPlatformJevSettingsRequest = components['schemas']['PutPlatformJevSettingsRequest'];
export type JevRoutingProfile = components['schemas']['JevRoutingProfile'];
export type JevRoutingRules = components['schemas']['JevRoutingRules'];
export type JevMaxCostTier = components['schemas']['JevMaxCostTier'];
export type JevProfileScope = components['schemas']['JevProfileScope'];
export type CreateJevRoutingProfileRequest = components['schemas']['CreateJevRoutingProfileRequest'];
export type UpdateJevRoutingProfileRequest = components['schemas']['UpdateJevRoutingProfileRequest'];
export type TeamJevConfig = components['schemas']['TeamJevConfig'];
export type PutTeamJevPolicyRequest = components['schemas']['PutTeamJevPolicyRequest'];
export type MyJevRoutingConfig = components['schemas']['MyJevRoutingConfig'];
export type JevDecideRequest = components['schemas']['JevDecideRequest'];
export type JevDecideResponse = components['schemas']['JevDecideResponse'];
export type JevSelectionMode = components['schemas']['JevSelectionMode'];

export const PLATFORM_JEV_QUERY_KEY = ['platform', 'jev', 'config'] as const;
export const TEAM_JEV_QUERY_KEY = ['team', 'jev', 'config'] as const;
export const MY_JEV_QUERY_KEY = ['me', 'jev', 'config'] as const;

export class TeamJevOrgRequiredError extends Error {
  constructor(message: string) {
    super(message);
    this.name = 'TeamJevOrgRequiredError';
  }
}

export function formatMicrosUsd(micros: number): string {
  const usd = micros / 1_000_000;
  if (usd === 0) return '$0.00';
  if (usd < 0.01) return `$${usd.toFixed(6)}`;
  return `$${usd.toFixed(4)}`;
}

export function formatDipPer1kUsd(dipFeeMicros: number): string {
  const per1k = dipFeeMicros / 1_000;
  return `$${per1k.toFixed(4)} / 1k dips`;
}

export function formatScopeLabel(scope: JevProfileScope): string {
  switch (scope) {
    case 'platform':
      return 'Platform Cloud';
    case 'team':
      return 'Team / Org';
    case 'individual':
      return 'Personal';
    default: {
      const _exhaustive: never = scope;
      return _exhaustive;
    }
  }
}

// =============================================================================
// Level 1 — Platform Cloud JEV Hooks
// =============================================================================

export function usePlatformJevConfigQuery(enabled: boolean) {
  const api = useApiClient();
  return useQuery({
    queryKey: PLATFORM_JEV_QUERY_KEY,
    enabled,
    queryFn: async (): Promise<PlatformJevOverview> => {
      const { data, error, response } = await api.GET('/api/v1/platform/jev');
      if (error || !response.ok || !data) {
        throw new Error(extractApiError(error, 'Unable to load Platform JEV routing settings.'));
      }
      return data;
    },
  });
}

export function usePutPlatformJevSettingsMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (body: PutPlatformJevSettingsRequest): Promise<PlatformJevSettings> => {
      const { data, error, response } = await api.PUT('/api/v1/platform/jev/settings', { body });
      if (error || !response.ok || !data) {
        throw new Error(extractApiError(error, 'Unable to save Platform JEV settings.'));
      }
      return data;
    },
    onSuccess: async (updated) => {
      queryClient.setQueryData<PlatformJevOverview>(PLATFORM_JEV_QUERY_KEY, (prev) =>
        prev ? { ...prev, settings: updated } : prev,
      );
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: PLATFORM_JEV_QUERY_KEY }),
        queryClient.invalidateQueries({ queryKey: TEAM_JEV_QUERY_KEY }),
        queryClient.invalidateQueries({ queryKey: MY_JEV_QUERY_KEY }),
      ]);
    },
  });
}

export function useCreatePlatformJevProfileMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (body: CreateJevRoutingProfileRequest): Promise<JevRoutingProfile> => {
      const { data, error, response } = await api.POST('/api/v1/platform/jev/profiles', { body });
      if (error || !response.ok || !data) {
        throw new Error(extractApiError(error, 'Unable to create Platform JEV profile.'));
      }
      return data;
    },
    onSuccess: async () => {
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: PLATFORM_JEV_QUERY_KEY }),
        queryClient.invalidateQueries({ queryKey: TEAM_JEV_QUERY_KEY }),
        queryClient.invalidateQueries({ queryKey: MY_JEV_QUERY_KEY }),
      ]);
    },
  });
}

export function useUpdatePlatformJevProfileMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (args: {
      profileId: string;
      body: UpdateJevRoutingProfileRequest;
    }): Promise<JevRoutingProfile> => {
      const { data, error, response } = await api.PATCH(
        '/api/v1/platform/jev/profiles/{profileId}',
        {
          params: { path: { profileId: args.profileId } },
          body: args.body,
        },
      );
      if (error || !response.ok || !data) {
        throw new Error(extractApiError(error, 'Unable to update Platform JEV profile.'));
      }
      return data;
    },
    onSuccess: async (updated) => {
      queryClient.setQueryData<PlatformJevOverview>(PLATFORM_JEV_QUERY_KEY, (prev) =>
        prev
          ? {
              ...prev,
              profiles: prev.profiles.map((p) => (p.id === updated.id ? updated : p)),
            }
          : prev,
      );
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: PLATFORM_JEV_QUERY_KEY }),
        queryClient.invalidateQueries({ queryKey: TEAM_JEV_QUERY_KEY }),
        queryClient.invalidateQueries({ queryKey: MY_JEV_QUERY_KEY }),
      ]);
    },
  });
}

export function useDeletePlatformJevProfileMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (profileId: string): Promise<void> => {
      const { error, response } = await api.DELETE('/api/v1/platform/jev/profiles/{profileId}', {
        params: { path: { profileId } },
      });
      if (error || !response.ok) {
        throw new Error(extractApiError(error, 'Unable to delete Platform JEV profile.'));
      }
    },
    onSuccess: async () => {
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: PLATFORM_JEV_QUERY_KEY }),
        queryClient.invalidateQueries({ queryKey: TEAM_JEV_QUERY_KEY }),
        queryClient.invalidateQueries({ queryKey: MY_JEV_QUERY_KEY }),
      ]);
    },
  });
}

// =============================================================================
// Level 2 — Team / Org JEV Hooks
// =============================================================================

export function useTeamJevConfigQuery(enabled: boolean) {
  const api = useApiClient();
  return useQuery({
    queryKey: TEAM_JEV_QUERY_KEY,
    enabled,
    retry: (count, err) => {
      if (err instanceof TeamJevOrgRequiredError) {
        return false;
      }
      return count < 1;
    },
    queryFn: async (): Promise<TeamJevConfig> => {
      const { data, error, response } = await api.GET('/api/v1/team/jev');
      if (response.status === 403) {
        const rec = error as Record<string, unknown> | undefined;
        const code = typeof rec?.code === 'string' ? rec.code : '';
        if (code === 'team_jev_org_required') {
          throw new TeamJevOrgRequiredError(
            extractApiError(
              error,
              'Team/Org JEV routing governance is only available on organization accounts.',
            ),
          );
        }
      }
      if (error || !response.ok || !data) {
        throw new Error(extractApiError(error, 'Unable to load Team JEV routing settings.'));
      }
      return data;
    },
  });
}

export function usePutTeamJevPolicyMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (body: PutTeamJevPolicyRequest): Promise<TeamJevConfig> => {
      const { data, error, response } = await api.PUT('/api/v1/team/jev/policy', { body });
      if (error || !response.ok || !data) {
        throw new Error(extractApiError(error, 'Unable to save Team JEV routing policy.'));
      }
      return data;
    },
    onSuccess: async (updated) => {
      queryClient.setQueryData<TeamJevConfig>(TEAM_JEV_QUERY_KEY, updated);
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: TEAM_JEV_QUERY_KEY }),
        queryClient.invalidateQueries({ queryKey: MY_JEV_QUERY_KEY }),
      ]);
    },
  });
}

export function useCreateTeamJevProfileMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (body: CreateJevRoutingProfileRequest): Promise<JevRoutingProfile> => {
      const { data, error, response } = await api.POST('/api/v1/team/jev/profiles', { body });
      if (error || !response.ok || !data) {
        throw new Error(extractApiError(error, 'Unable to create Team JEV profile.'));
      }
      return data;
    },
    onSuccess: async () => {
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: TEAM_JEV_QUERY_KEY }),
        queryClient.invalidateQueries({ queryKey: MY_JEV_QUERY_KEY }),
      ]);
    },
  });
}

export function useUpdateTeamJevProfileMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (args: {
      profileId: string;
      body: UpdateJevRoutingProfileRequest;
    }): Promise<JevRoutingProfile> => {
      const { data, error, response } = await api.PATCH('/api/v1/team/jev/profiles/{profileId}', {
        params: { path: { profileId: args.profileId } },
        body: args.body,
      });
      if (error || !response.ok || !data) {
        throw new Error(extractApiError(error, 'Unable to update Team JEV profile.'));
      }
      return data;
    },
    onSuccess: async (updated) => {
      queryClient.setQueryData<TeamJevConfig>(TEAM_JEV_QUERY_KEY, (prev) =>
        prev
          ? {
              ...prev,
              team_profiles: prev.team_profiles.map((p) => (p.id === updated.id ? updated : p)),
            }
          : prev,
      );
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: TEAM_JEV_QUERY_KEY }),
        queryClient.invalidateQueries({ queryKey: MY_JEV_QUERY_KEY }),
      ]);
    },
  });
}

export function useDeleteTeamJevProfileMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (profileId: string): Promise<void> => {
      const { error, response } = await api.DELETE('/api/v1/team/jev/profiles/{profileId}', {
        params: { path: { profileId } },
      });
      if (error || !response.ok) {
        throw new Error(extractApiError(error, 'Unable to delete Team JEV profile.'));
      }
    },
    onSuccess: async () => {
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: TEAM_JEV_QUERY_KEY }),
        queryClient.invalidateQueries({ queryKey: MY_JEV_QUERY_KEY }),
      ]);
    },
  });
}

// =============================================================================
// Level 3 — Individual / User JEV Hooks
// =============================================================================

export function useMyJevRoutingConfigQuery(enabled: boolean) {
  const api = useApiClient();
  return useQuery({
    queryKey: MY_JEV_QUERY_KEY,
    enabled,
    queryFn: async (): Promise<MyJevRoutingConfig> => {
      const { data, error, response } = await api.GET('/api/v1/me/jev');
      if (error || !response.ok || !data) {
        throw new Error(extractApiError(error, 'Unable to load your JEV routing profiles.'));
      }
      return data;
    },
  });
}

export function useCreateMyJevProfileMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (body: CreateJevRoutingProfileRequest): Promise<JevRoutingProfile> => {
      const { data, error, response } = await api.POST('/api/v1/me/jev/profiles', { body });
      if (error || !response.ok || !data) {
        throw new Error(extractApiError(error, 'Unable to create personal JEV routing profile.'));
      }
      return data;
    },
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: MY_JEV_QUERY_KEY });
    },
  });
}

export function useUpdateMyJevProfileMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (args: {
      profileId: string;
      body: UpdateJevRoutingProfileRequest;
    }): Promise<JevRoutingProfile> => {
      const { data, error, response } = await api.PATCH('/api/v1/me/jev/profiles/{profileId}', {
        params: { path: { profileId: args.profileId } },
        body: args.body,
      });
      if (error || !response.ok || !data) {
        throw new Error(extractApiError(error, 'Unable to update personal JEV routing profile.'));
      }
      return data;
    },
    onSuccess: async (updated) => {
      queryClient.setQueryData<MyJevRoutingConfig>(MY_JEV_QUERY_KEY, (prev) =>
        prev
          ? {
              ...prev,
              personal_profiles: prev.personal_profiles.map((p) =>
                p.id === updated.id ? updated : p,
              ),
            }
          : prev,
      );
      await queryClient.invalidateQueries({ queryKey: MY_JEV_QUERY_KEY });
    },
  });
}

export function useDeleteMyJevProfileMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (profileId: string): Promise<void> => {
      const { error, response } = await api.DELETE('/api/v1/me/jev/profiles/{profileId}', {
        params: { path: { profileId } },
      });
      if (error || !response.ok) {
        throw new Error(extractApiError(error, 'Unable to delete personal JEV routing profile.'));
      }
    },
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: MY_JEV_QUERY_KEY });
    },
  });
}

// =============================================================================
// Runtime JEV Decisioning + Dip Preview Hook
// =============================================================================

export function useDecideJevModelMutation() {
  const api = useApiClient();
  return useMutation({
    mutationFn: async (body: JevDecideRequest): Promise<JevDecideResponse> => {
      const { data, error, response } = await api.POST('/api/v1/inference/jev/decide', { body });
      if (error || !response.ok || !data) {
        throw new Error(extractApiError(error, 'JEV prompt decisioning request failed.'));
      }
      return data;
    },
  });
}
