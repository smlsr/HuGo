import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { components } from '@hugo/api-client-ts';
import { createIdempotencyKey, useApiClient } from '../../app/api';

export type Bot = components['schemas']['Bot'];
export type Skill = components['schemas']['Skill'];
export type SkillRevision = components['schemas']['SkillRevision'];
export type SkillCreateRequest = components['schemas']['SkillCreateRequest'];
export type SkillPutRequest = components['schemas']['SkillPutRequest'];
export type SkillRollbackRequest = components['schemas']['SkillRollbackRequest'];
export type SkillImportRequest = components['schemas']['SkillImportRequest'];
export type SkillImportResponse = components['schemas']['SkillImportResponse'];
export type SkillFile = components['schemas']['SkillFile'];
export type SkillFileContent = components['schemas']['SkillFileContent'];
export type SkillFilePutRequest = components['schemas']['SkillFilePutRequest'];
export type SkillScriptApprovalRequest = components['schemas']['SkillScriptApprovalRequest'];
export type SkillScriptApproval = components['schemas']['SkillScriptApproval'];
export type SkillTestRequest = components['schemas']['SkillTestRequest'];
export type SkillTestResponse = components['schemas']['SkillTestResponse'];

export interface SkillApiError extends Error {
  status?: number;
  code?: string;
  offline?: boolean;
}

export function createSkillApiError(
  error: unknown,
  status: number | undefined,
  fallbackMessage: string,
): SkillApiError {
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

  const err = new Error(detail) as SkillApiError;
  err.status = status;
  err.code = code;
  err.offline = status === 503 && code === 'bot_offline';
  return err;
}

export function isSkillOfflineError(error: unknown): boolean {
  if (!error || typeof error !== 'object') return false;
  const rec = error as { offline?: boolean; status?: number; code?: string; name?: string };
  if (rec.offline === true) return true;
  if (rec.status === 503 && rec.code === 'bot_offline') return true;
  if (rec.name === 'TypeError' && typeof navigator !== 'undefined' && !navigator.onLine) {
    return true;
  }
  return false;
}

export const skillQueryKeys = {
  bots: ['skills', 'bots'] as const,
  list: (source?: string) => ['skills', 'list', source ?? 'all'] as const,
  botSkills: (botId: string, skillName?: string) =>
    ['skills', 'by-bot', botId, skillName ?? '*'] as const,
  detail: (skillId: string) => ['skills', 'detail', skillId] as const,
  revisions: (skillId: string) => ['skills', 'revisions', skillId] as const,
  files: (skillId: string, revision?: number) =>
    ['skills', 'files', skillId, revision ?? 'latest'] as const,
  fileContent: (skillId: string, path: string, revision?: number) =>
    ['skills', 'file-content', skillId, path, revision ?? 'latest'] as const,
};

export function useBotSkillsQuery(botId: string | undefined, skillName?: string) {
  const api = useApiClient();
  return useQuery({
    queryKey: skillQueryKeys.botSkills(botId ?? '', skillName),
    enabled: Boolean(botId),
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/skills', {
        params: {
          query: {
            bot_id: botId!,
            ...(skillName ? { name: skillName } : {}),
          },
        },
        signal,
      });
      if (!response.ok || !data) {
        throw createSkillApiError(
          error,
          response.status,
          `Unable to load skills attached to bot (HTTP ${response.status}).`,
        );
      }
      return data.items;
    },
  });
}

export function useSkillBotsQuery() {
  const api = useApiClient();
  return useQuery({
    queryKey: skillQueryKeys.bots,
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/bots', { signal });
      if (!response.ok || !data) {
        throw createSkillApiError(error, response.status, `Unable to load bots (HTTP ${response.status}).`);
      }
      return data.items;
    },
  });
}

export function useSkillsQuery(source?: string) {
  const api = useApiClient();
  return useQuery({
    queryKey: skillQueryKeys.list(source),
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/skills', {
        params: {
          query: source && source !== 'all' ? { source } : undefined,
        },
        signal,
      });
      if (!response.ok || !data) {
        throw createSkillApiError(
          error,
          response.status,
          `Unable to load skills (HTTP ${response.status}).`,
        );
      }
      return data.items;
    },
  });
}

export function useSkillQuery(skillId: string | undefined) {
  const api = useApiClient();
  return useQuery({
    queryKey: skillQueryKeys.detail(skillId ?? ''),
    enabled: Boolean(skillId),
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/skills/{skillId}', {
        params: { path: { skillId: skillId! } },
        signal,
      });
      if (!response.ok || !data) {
        throw createSkillApiError(
          error,
          response.status,
          `Unable to load skill details (HTTP ${response.status}).`,
        );
      }
      return data;
    },
  });
}

export function useSkillRevisionsQuery(skillId: string | undefined) {
  const api = useApiClient();
  return useQuery({
    queryKey: skillQueryKeys.revisions(skillId ?? ''),
    enabled: Boolean(skillId),
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/skills/{skillId}/revisions', {
        params: { path: { skillId: skillId! } },
        signal,
      });
      if (!response.ok || !data) {
        throw createSkillApiError(
          error,
          response.status,
          `Unable to load skill revisions (HTTP ${response.status}).`,
        );
      }
      return data.items;
    },
  });
}

export function useSkillFilesQuery(skillId: string | undefined, revision?: number) {
  const api = useApiClient();
  return useQuery({
    queryKey: skillQueryKeys.files(skillId ?? '', revision),
    enabled: Boolean(skillId),
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/skills/{skillId}/files', {
        params: {
          path: { skillId: skillId! },
          query: revision !== undefined ? { revision } : undefined,
        },
        signal,
      });
      if (!response.ok || !data) {
        throw createSkillApiError(
          error,
          response.status,
          `Unable to load skill bundle files (HTTP ${response.status}).`,
        );
      }
      return data.items;
    },
  });
}

export function useSkillFileContentQuery(
  skillId: string | undefined,
  path: string | undefined,
  revision?: number,
) {
  const api = useApiClient();
  return useQuery({
    queryKey: skillQueryKeys.fileContent(skillId ?? '', path ?? '', revision),
    enabled: Boolean(skillId && path),
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/skills/{skillId}/files/content', {
        params: {
          path: { skillId: skillId! },
          query: {
            path: path!,
            ...(revision !== undefined ? { revision } : {}),
          },
        },
        signal,
      });
      if (!response.ok || !data) {
        throw createSkillApiError(
          error,
          response.status,
          `Unable to read skill file "${path}" (HTTP ${response.status}).`,
        );
      }
      return data;
    },
  });
}

export function useCreateSkillMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (body: SkillCreateRequest) => {
      const { data, error, response } = await api.POST('/api/v1/skills', {
        params: {
          header: { 'Idempotency-Key': createIdempotencyKey('skill-create') },
        },
        body,
      });
      if (!response.ok || !data) {
        throw createSkillApiError(
          error,
          response.status,
          `Unable to create skill (HTTP ${response.status}).`,
        );
      }
      return data;
    },
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: ['skills', 'list'] });
    },
  });
}

export function usePutSkillMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({ skillId, body }: { skillId: string; body: SkillPutRequest }) => {
      const { data, error, response } = await api.PUT('/api/v1/skills/{skillId}', {
        params: {
          path: { skillId },
          header: { 'Idempotency-Key': createIdempotencyKey('skill-save') },
        },
        body,
      });
      if (!response.ok || !data) {
        throw createSkillApiError(
          error,
          response.status,
          `Unable to save skill revision (HTTP ${response.status}).`,
        );
      }
      return data;
    },
    onSuccess: async (_data, vars) => {
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: ['skills', 'list'] }),
        queryClient.invalidateQueries({ queryKey: skillQueryKeys.detail(vars.skillId) }),
        queryClient.invalidateQueries({ queryKey: skillQueryKeys.revisions(vars.skillId) }),
        queryClient.invalidateQueries({ queryKey: ['skills', 'files', vars.skillId] }),
        queryClient.invalidateQueries({ queryKey: ['skills', 'file-content', vars.skillId] }),
      ]);
    },
  });
}

export function useDeleteSkillMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (skillId: string) => {
      const { error, response } = await api.DELETE('/api/v1/skills/{skillId}', {
        params: {
          path: { skillId },
          header: { 'Idempotency-Key': createIdempotencyKey('skill-delete') },
        },
      });
      if (!response.ok) {
        throw createSkillApiError(
          error,
          response.status,
          `Unable to delete skill (HTTP ${response.status}).`,
        );
      }
      return skillId;
    },
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: ['skills', 'list'] });
    },
  });
}

export function useRollbackSkillMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({
      skillId,
      body,
    }: {
      skillId: string;
      body: SkillRollbackRequest;
    }) => {
      const { data, error, response } = await api.POST('/api/v1/skills/{skillId}/rollback', {
        params: {
          path: { skillId },
          header: { 'Idempotency-Key': createIdempotencyKey('skill-rollback') },
        },
        body,
      });
      if (!response.ok || !data) {
        throw createSkillApiError(
          error,
          response.status,
          `Unable to roll back skill (HTTP ${response.status}).`,
        );
      }
      return data;
    },
    onSuccess: async (_data, vars) => {
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: ['skills', 'list'] }),
        queryClient.invalidateQueries({ queryKey: skillQueryKeys.detail(vars.skillId) }),
        queryClient.invalidateQueries({ queryKey: skillQueryKeys.revisions(vars.skillId) }),
        queryClient.invalidateQueries({ queryKey: ['skills', 'files', vars.skillId] }),
        queryClient.invalidateQueries({ queryKey: ['skills', 'file-content', vars.skillId] }),
      ]);
    },
  });
}

export function useImportSkillMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (body: SkillImportRequest) => {
      const { data, error, response } = await api.POST('/api/v1/skills/import', {
        params: {
          header: { 'Idempotency-Key': createIdempotencyKey('skill-import') },
        },
        body,
      });
      if (!response.ok || !data) {
        throw createSkillApiError(
          error,
          response.status,
          `Unable to import skill (HTTP ${response.status}).`,
        );
      }
      return data;
    },
    onSuccess: async (_data, vars) => {
      if (!vars.preview) {
        await queryClient.invalidateQueries({ queryKey: ['skills', 'list'] });
      }
    },
  });
}

export function usePutSkillFileMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({
      skillId,
      body,
    }: {
      skillId: string;
      body: SkillFilePutRequest;
    }) => {
      const { data, error, response } = await api.PUT('/api/v1/skills/{skillId}/files/content', {
        params: {
          path: { skillId },
          query: body.path ? { path: body.path } : undefined,
          header: { 'Idempotency-Key': createIdempotencyKey('skill-file-put') },
        },
        body,
      });
      if (!response.ok || !data) {
        throw createSkillApiError(
          error,
          response.status,
          `Unable to save skill file (HTTP ${response.status}).`,
        );
      }
      return data;
    },
    onSuccess: async (_data, vars) => {
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: ['skills', 'list'] }),
        queryClient.invalidateQueries({ queryKey: skillQueryKeys.detail(vars.skillId) }),
        queryClient.invalidateQueries({ queryKey: skillQueryKeys.revisions(vars.skillId) }),
        queryClient.invalidateQueries({ queryKey: ['skills', 'files', vars.skillId] }),
        queryClient.invalidateQueries({ queryKey: ['skills', 'file-content', vars.skillId] }),
      ]);
    },
  });
}

export function useDeleteSkillFileMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({
      skillId,
      path,
      baseRevision,
    }: {
      skillId: string;
      path: string;
      baseRevision?: number;
    }) => {
      const { data, error, response } = await api.DELETE('/api/v1/skills/{skillId}/files/content', {
        params: {
          path: { skillId },
          query: {
            path,
            ...(baseRevision !== undefined ? { base_revision: baseRevision } : {}),
          },
          header: { 'Idempotency-Key': createIdempotencyKey('skill-file-delete') },
        },
      });
      if (!response.ok || !data) {
        throw createSkillApiError(
          error,
          response.status,
          `Unable to delete skill file "${path}" (HTTP ${response.status}).`,
        );
      }
      return data;
    },
    onSuccess: async (_data, vars) => {
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: ['skills', 'list'] }),
        queryClient.invalidateQueries({ queryKey: skillQueryKeys.detail(vars.skillId) }),
        queryClient.invalidateQueries({ queryKey: skillQueryKeys.revisions(vars.skillId) }),
        queryClient.invalidateQueries({ queryKey: ['skills', 'files', vars.skillId] }),
        queryClient.invalidateQueries({ queryKey: ['skills', 'file-content', vars.skillId] }),
      ]);
    },
  });
}

export function useApproveSkillScriptMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({
      skillId,
      body,
    }: {
      skillId: string;
      body: SkillScriptApprovalRequest;
    }) => {
      const { data, error, response } = await api.POST('/api/v1/skills/{skillId}/scripts/approvals', {
        params: {
          path: { skillId },
          header: { 'Idempotency-Key': createIdempotencyKey('skill-script-approve') },
        },
        body,
      });
      if (!response.ok || !data) {
        throw createSkillApiError(
          error,
          response.status,
          `Unable to approve script digest (HTTP ${response.status}).`,
        );
      }
      return data;
    },
    onSuccess: async (_data, vars) => {
      await queryClient.invalidateQueries({ queryKey: ['skills', 'files', vars.skillId] });
    },
  });
}

export function useRevokeSkillScriptApprovalMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({ skillId, approvalId }: { skillId: string; approvalId: string }) => {
      const { error, response } = await api.DELETE(
        '/api/v1/skills/{skillId}/scripts/approvals/{approvalId}',
        {
          params: {
            path: { skillId, approvalId },
            header: { 'Idempotency-Key': createIdempotencyKey('skill-script-revoke') },
          },
        },
      );
      if (!response.ok) {
        throw createSkillApiError(
          error,
          response.status,
          `Unable to revoke script approval (HTTP ${response.status}).`,
        );
      }
      return approvalId;
    },
    onSuccess: async (_data, vars) => {
      await queryClient.invalidateQueries({ queryKey: ['skills', 'files', vars.skillId] });
    },
  });
}

export function useAttachBotSkillMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({ botId, skillId }: { botId: string; skillId: string }) => {
      const { data, error, response } = await api.PUT('/api/v1/bots/{botId}/skills/{skillId}', {
        params: {
          path: { botId, skillId },
          header: { 'Idempotency-Key': createIdempotencyKey('skill-bot-attach') },
        },
      });
      if (!response.ok || !data) {
        throw createSkillApiError(
          error,
          response.status,
          `Unable to attach skill to bot (HTTP ${response.status}).`,
        );
      }
      return data;
    },
    onSuccess: async (_data, vars) => {
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: ['skills', 'list'] }),
        queryClient.invalidateQueries({ queryKey: ['skills', 'by-bot', vars.botId] }),
      ]);
    },
  });
}

export function useDetachBotSkillMutation() {
  const api = useApiClient();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({ botId, skillId }: { botId: string; skillId: string }) => {
      const { error, response } = await api.DELETE('/api/v1/bots/{botId}/skills/{skillId}', {
        params: {
          path: { botId, skillId },
          header: { 'Idempotency-Key': createIdempotencyKey('skill-bot-detach') },
        },
      });
      if (!response.ok) {
        throw createSkillApiError(
          error,
          response.status,
          `Unable to detach skill from bot (HTTP ${response.status}).`,
        );
      }
      return { botId, skillId };
    },
    onSuccess: async (_data, vars) => {
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: ['skills', 'list'] }),
        queryClient.invalidateQueries({ queryKey: ['skills', 'by-bot', vars.botId] }),
      ]);
    },
  });
}

export function useTestSkillMutation() {
  const api = useApiClient();
  return useMutation({
    mutationFn: async ({ skillId, body }: { skillId: string; body: SkillTestRequest }) => {
      const { data, error, response } = await api.POST('/api/v1/skills/{skillId}/test', {
        params: {
          path: { skillId },
          header: { 'Idempotency-Key': createIdempotencyKey('skill-test') },
        },
        body,
      });
      if (!response.ok || !data) {
        throw createSkillApiError(
          error,
          response.status,
          `Unable to validate skill bundle (HTTP ${response.status}).`,
        );
      }
      return data;
    },
  });
}
