import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  createIdempotencyKey,
  useApiClient,
  type ApiClient,
  type components,
  type operations,
} from '../../app/api';

export type MemberAccount = components['schemas']['Account'];
export type MemberRole = NonNullable<MemberAccount['role']>;
export type MemberStatus = NonNullable<MemberAccount['status']>;
export type Problem = components['schemas']['Problem'];

export type InviteMemberBody =
  operations['inviteMember']['requestBody']['content']['application/json'];
export type UpdateMemberRoleBody =
  operations['updateMemberRole']['requestBody']['content']['application/json'];
export type ListMembersResponse =
  operations['listMembers']['responses'][200]['content']['application/json'];

export const MEMBER_ROLES: readonly MemberRole[] = [
  'owner',
  'admin',
  'member',
  'viewer',
  'approver',
] as const;

export class OrgMembersApiError extends Error {
  readonly status: number;
  readonly code?: string;
  readonly pointer?: string;

  constructor(message: string, status: number, problem?: Partial<Problem>) {
    super(message);
    this.name = 'OrgMembersApiError';
    this.status = status;
    this.code = problem?.code;
    this.pointer = problem?.pointer;
  }
}

export function extractProblemError(
  error: unknown,
  status: number,
  fallback: string,
): OrgMembersApiError {
  if (error && typeof error === 'object') {
    const p = error as Partial<Problem>;
    const detail = typeof p.detail === 'string' && p.detail.trim() ? p.detail.trim() : '';
    const title = typeof p.title === 'string' && p.title.trim() ? p.title.trim() : '';
    const message = detail || title || fallback;
    return new OrgMembersApiError(message, status, p);
  }
  return new OrgMembersApiError(fallback, status);
}

export function memberQueryKey(accountId: string | undefined) {
  return ['hugo', 'org-members', accountId ?? 'current'] as const;
}

export async function resolveActiveAccountId(
  api: ApiClient,
  knownAccountId: string | undefined,
  signal?: AbortSignal,
): Promise<string> {
  if (knownAccountId && knownAccountId.trim().length > 0) {
    return knownAccountId.trim();
  }
  const entRes = await api.GET('/api/v1/entitlements', { signal });
  if (entRes.data?.account_id) {
    return entRes.data.account_id;
  }
  throw extractProblemError(
    entRes.error,
    entRes.response.status,
    'Could not resolve current organization account.',
  );
}

export async function fetchMembersList(
  api: ApiClient,
  accountId: string,
  signal?: AbortSignal,
): Promise<ListMembersResponse> {
  const res = await api.GET('/api/v1/accounts/{accountId}/members', {
    params: { path: { accountId } },
    signal,
  });
  if (res.error || !res.data) {
    throw extractProblemError(
      res.error,
      res.response.status,
      'Could not load organization members.',
    );
  }
  return res.data;
}

export function useOrgMembersQuery(knownAccountId: string | undefined, enabled: boolean) {
  const api = useApiClient();
  return useQuery<{ accountId: string; items: MemberAccount[]; nextCursor?: string }>({
    queryKey: memberQueryKey(knownAccountId),
    enabled,
    queryFn: async ({ signal }) => {
      const accountId = await resolveActiveAccountId(api, knownAccountId, signal);
      const data = await fetchMembersList(api, accountId, signal);
      return {
        accountId,
        items: data.items ?? [],
        nextCursor: data.next_cursor,
      };
    },
  });
}

export function useInviteMemberMutation(knownAccountId: string | undefined) {
  const api = useApiClient();
  const queryClient = useQueryClient();

  return useMutation<
    MemberAccount,
    OrgMembersApiError,
    { accountId: string; body: InviteMemberBody }
  >({
    mutationFn: async ({ accountId, body }) => {
      const res = await api.POST('/api/v1/accounts/{accountId}/members', {
        params: {
          path: { accountId },
          header: { 'Idempotency-Key': createIdempotencyKey('member-invite') },
        },
        body,
      });
      if (res.error || !res.data) {
        throw extractProblemError(
          res.error,
          res.response.status,
          'Could not invite member.',
        );
      }
      return res.data;
    },
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: memberQueryKey(knownAccountId) });
    },
  });
}

export function useUpdateMemberRoleMutation(knownAccountId: string | undefined) {
  const api = useApiClient();
  const queryClient = useQueryClient();

  return useMutation<
    MemberAccount,
    OrgMembersApiError,
    { accountId: string; userId: string; body: UpdateMemberRoleBody }
  >({
    mutationFn: async ({ accountId, userId, body }) => {
      const res = await api.PATCH('/api/v1/accounts/{accountId}/members/{userId}', {
        params: {
          path: { accountId, userId },
          header: { 'Idempotency-Key': createIdempotencyKey('member-role') },
        },
        body,
      });
      if (res.error || !res.data) {
        throw extractProblemError(
          res.error,
          res.response.status,
          'Could not update member role.',
        );
      }
      return res.data;
    },
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: memberQueryKey(knownAccountId) });
    },
  });
}

export function useRemoveMemberMutation(knownAccountId: string | undefined) {
  const api = useApiClient();
  const queryClient = useQueryClient();

  return useMutation<void, OrgMembersApiError, { accountId: string; userId: string }>({
    mutationFn: async ({ accountId, userId }) => {
      const res = await api.DELETE('/api/v1/accounts/{accountId}/members/{userId}', {
        params: {
          path: { accountId, userId },
          header: { 'Idempotency-Key': createIdempotencyKey('member-remove') },
        },
      });
      if (res.error) {
        throw extractProblemError(
          res.error,
          res.response.status,
          'Could not remove member.',
        );
      }
    },
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: memberQueryKey(knownAccountId) });
    },
  });
}
