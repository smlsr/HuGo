import { useQuery } from '@tanstack/react-query';
import type { components } from '@hugo/api-client-ts';
import { useApiClient } from '../app/api';
import { usePermissions } from '../app/auth';

export type BotResource = components['schemas']['Bot'];

/**
 * Fetches a single bot (`GET /api/v1/bots/{botId}`), gated on `bot:read`.
 */
export function useBot(botId: string | undefined) {
  const api = useApiClient();
  const { permissionsLoaded, hasPermission } = usePermissions();
  const canReadBot = hasPermission('bot', 'read');

  return useQuery({
    queryKey: ['bot', botId ?? ''],
    enabled: Boolean(botId) && permissionsLoaded && canReadBot,
    queryFn: async (): Promise<BotResource> => {
      const resp = await api.GET('/api/v1/bots/{botId}', {
        params: { path: { botId: botId! } },
      });
      if (resp.error || !resp.data) {
        throw new Error('Failed to load bot.');
      }
      return resp.data;
    },
  });
}
