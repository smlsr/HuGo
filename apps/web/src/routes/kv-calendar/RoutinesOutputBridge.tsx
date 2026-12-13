import { useState } from 'react';
import { useQueries, useQuery } from '@tanstack/react-query';
import type { components } from '@hugo/api-client-ts';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  ScreenState,
  StatusPill,
} from '../../components/ui';
import { useApiClient } from '../../app/api';
import { useOnlineStatus, usePermissions } from '../../app/auth';
import { RunTransferAttachmentsScreen } from './RunTransferAttachmentsScreen';

type Bot = components['schemas']['Bot'];
type Routine = components['schemas']['Routine'];

interface RoutineFireEntry {
  readonly routineId: string;
  readonly routineName: string;
  readonly fireId: string;
  readonly status: string;
  readonly botName: string;
}

export interface RoutinesOutputBridgeProps {
  onOpenRoutineOutput?: (routineId: string, fireId: string) => void;
  embedded?: boolean;
}

export function RoutinesOutputBridge({
  onOpenRoutineOutput,
  embedded = false,
}: RoutinesOutputBridgeProps) {
  const sectionTestId = embedded ? 'routines-output-bridge' : 'screen-routines';
  const api = useApiClient();
  const online = useOnlineStatus();
  const { permissionsLoaded, hasPermission } = usePermissions();
  const [openedFire, setOpenedFire] = useState<{ routineId: string; fireId: string } | null>(null);

  const canReadRoutines = hasPermission('routine', 'read');
  const canReadBots = hasPermission('bot', 'read');

  const botsQuery = useQuery<Bot[]>({
    queryKey: ['routines-bridge-bots'],
    enabled: permissionsLoaded && canReadRoutines && canReadBots,
    queryFn: async ({ signal }) => {
      const { data, response } = await api.GET('/api/v1/bots', { signal });
      if (!response.ok || !data) {
        throw new Error(`Failed to load bots (HTTP ${response.status}).`);
      }
      return data.items;
    },
  });

  const bots = (botsQuery.data ?? []).filter(
    (b): b is Bot & { id: string } => typeof b.id === 'string' && b.id.length > 0,
  );

  const routinesQueries = useQueries({
    queries: bots.map((bot) => ({
      queryKey: ['bot-routines', bot.id] as const,
      enabled: permissionsLoaded && canReadRoutines,
      queryFn: async ({ signal }: { signal: AbortSignal }): Promise<{ bot: Bot; routines: Routine[] }> => {
        const { data, response } = await api.GET('/api/v1/bots/{botId}/routines', {
          params: { path: { botId: bot.id } },
          signal,
        });
        if (!response.ok || !data) {
          throw new Error(`Failed to load routines for ${bot.name} (HTTP ${response.status}).`);
        }
        return { bot, routines: data.items };
      },
    })),
  });

  const routinesWithBot = routinesQueries.flatMap((q) =>
    (q.data?.routines ?? [])
      .filter((r): r is Routine & { id: string } => Boolean(r.id))
      .map((routine) => ({ routine, bot: q.data!.bot })),
  );

  const runsQueries = useQueries({
    queries: routinesWithBot.map(({ routine, bot }) => ({
      queryKey: ['routine-runs-preview', routine.id] as const,
      enabled: permissionsLoaded && canReadRoutines,
      queryFn: async ({ signal }: { signal: AbortSignal }): Promise<RoutineFireEntry[]> => {
        const { data, response } = await api.GET('/api/v1/routines/{routineId}/runs', {
          params: { path: { routineId: routine.id }, query: { limit: 5 } },
          signal,
        });
        if (!response.ok || !data) {
          throw new Error(`Failed to load runs for routine ${routine.name ?? routine.id} (HTTP ${response.status}).`);
        }
        return data.items
          .map((item): RoutineFireEntry | null => {
            const fireId = item.fire_id ?? item.id;
            if (!fireId) return null;
            return {
              routineId: item.routine_id ?? routine.id,
              routineName: routine.name ?? routine.id,
              fireId,
              status: item.status ?? 'done',
              botName: bot.address ?? bot.name ?? bot.id ?? '',
            };
          })
          .filter((entry): entry is RoutineFireEntry => entry !== null);
      },
    })),
  });

  if (!permissionsLoaded) {
    return (
      <section data-testid={sectionTestId} className="space-y-4">
        <ScreenState state="loading" />
      </section>
    );
  }

  if (!canReadRoutines) {
    return (
      <section data-testid={sectionTestId} className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState state="error" errorMessage="You do not have permission to view routines." />
        </div>
      </section>
    );
  }

  const isLoading =
    (canReadBots && botsQuery.isPending) ||
    routinesQueries.some((q) => q.isPending) ||
    runsQueries.some((q) => q.isPending);
  const firstError =
    (canReadBots && botsQuery.isError ? botsQuery.error : undefined) ??
    routinesQueries.find((q) => q.isError)?.error ??
    runsQueries.find((q) => q.isError)?.error;
  const fires = runsQueries.flatMap((q) => q.data ?? []);

  const handleRetry = () => {
    void botsQuery.refetch();
    for (const q of routinesQueries) void q.refetch();
    for (const q of runsQueries) void q.refetch();
  };

  return (
    <section data-testid={sectionTestId} className="space-y-4">
      <header className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h1 className="m-0 text-xl font-semibold">Routines</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Scheduled runs, standing attachments, and routine run outputs.
          </p>
        </div>
        <StatusPill tone={online ? 'ok' : 'warn'} label={online ? 'Ready' : 'Offline'} />
      </header>

      <Card>
        <CardHeader>
          <CardTitle>Recent Routine Fires</CardTitle>
          <CardDescription>
            Open a routine fire output to inspect summary, sentinel, and output files.
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-2">
          {isLoading ? (
            <ScreenState state="loading" />
          ) : firstError ? (
            <ScreenState
              state={online ? 'error' : 'offline'}
              errorMessage={
                firstError instanceof Error ? firstError.message : 'Unable to load routine fires.'
              }
              onRetry={handleRetry}
            />
          ) : fires.length === 0 ? (
            <ScreenState
              state={online ? 'empty' : 'offline'}
              emptyTitle="No routine fires yet"
              emptyDescription="Recent routine executions will appear here once scheduled routines run."
            />
          ) : (
            <ul className="m-0 list-none space-y-2 p-0">
              {fires.map((fire) => (
                <li
                  key={`${fire.routineId}-${fire.fireId}`}
                  className="flex flex-wrap items-center justify-between gap-2 border p-3"
                  style={{
                    borderColor: 'var(--hugo-fill-border)',
                    borderRadius: 'var(--hugo-radius-sm)',
                  }}
                >
                  <div>
                    <div className="font-medium">
                      {fire.routineName} ({fire.botName})
                    </div>
                    <div className="font-mono text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                      {fire.fireId} · {fire.status}
                    </div>
                  </div>
                  <Button
                    data-testid="routine-run-output"
                    variant="primary"
                    size="sm"
                    onClick={() => {
                      if (onOpenRoutineOutput) {
                        onOpenRoutineOutput(fire.routineId, fire.fireId);
                      } else {
                        setOpenedFire({ routineId: fire.routineId, fireId: fire.fireId });
                      }
                    }}
                  >
                    View routine output
                  </Button>
                </li>
              ))}
            </ul>
          )}
        </CardContent>
      </Card>

      {openedFire && (
        <RunTransferAttachmentsScreen
          routineId={openedFire.routineId}
          fireId={openedFire.fireId}
        />
      )}
    </section>
  );
}
