import { useState } from 'react';
import { useMutation, useQueries, useQuery, useQueryClient } from '@tanstack/react-query';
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
import { createIdempotencyKey, useApiClient } from '../../app/api';
import { useOnlineStatus, usePermissions } from '../../app/auth';

type Bot = components['schemas']['Bot'];
type PeerRequest = components['schemas']['PeerRequest'];
type PeerRequestDecision = components['schemas']['PeerRequestDecision'];

interface PeerRequestWithBot {
  readonly request: PeerRequest;
  readonly bot: Bot;
}

export interface ApprovalsInboxWithPeersProps {
  embedded?: boolean;
}

export function ApprovalsInboxWithPeers({ embedded = false }: ApprovalsInboxWithPeersProps = {}) {
  const sectionTestId = embedded ? 'approvals-peer-requests-panel' : 'screen-approvals';
  const api = useApiClient();
  const queryClient = useQueryClient();
  const online = useOnlineStatus();
  const { permissionsLoaded, hasPermission } = usePermissions();

  const canReadApproval = hasPermission('approval', 'read');
  const canReadBot = hasPermission('bot', 'read');
  const canReadPeer = hasPermission('dm', 'read') || canReadBot;
  const canDecide = hasPermission('approval', 'answer');

  const [expandedId, setExpandedId] = useState<string | null>(null);
  const [feedback, setFeedback] = useState<string | null>(null);
  const [errorBanner, setErrorBanner] = useState<string | null>(null);

  const botsQuery = useQuery<Bot[]>({
    queryKey: ['approvals-bots'],
    enabled: permissionsLoaded && canReadApproval && canReadBot,
    queryFn: async ({ signal }) => {
      const { data, response } = await api.GET('/api/v1/bots', { signal });
      if (!response.ok || !data) {
        throw new Error(`Failed to load bots for approvals inbox (HTTP ${response.status}).`);
      }
      return data.items;
    },
  });

  const bots = (botsQuery.data ?? []).filter(
    (b): b is Bot & { id: string } => typeof b.id === 'string' && b.id.length > 0,
  );

  const peerRequestQueries = useQueries({
    queries: bots.map((bot) => ({
      queryKey: ['approvals-peer-requests', bot.id] as const,
      enabled: permissionsLoaded && canReadApproval && canReadPeer,
      queryFn: async ({ signal }: { signal: AbortSignal }): Promise<PeerRequestWithBot[]> => {
        const { data, response } = await api.GET('/api/v1/bots/{botId}/peer-requests', {
          params: { path: { botId: bot.id }, query: { status: 'pending' } },
          signal,
        });
        if (!response.ok || !data) {
          throw new Error(`Failed to load peer requests for ${bot.name} (HTTP ${response.status}).`);
        }
        return data.items
          .filter((r) => r.status === 'pending')
          .map((request) => ({ request, bot }));
      },
    })),
  });

  const decideMutation = useMutation({
    mutationFn: async ({
      requestId,
      decision,
    }: {
      requestId: string;
      decision: PeerRequestDecision;
    }) => {
      setErrorBanner(null);
      const { data, response } = await api.POST('/api/v1/peer-requests/{requestId}/decision', {
        params: {
          path: { requestId },
          header: { 'Idempotency-Key': createIdempotencyKey('approval-peer-decision') },
        },
        body: { decision },
      });
      if (!response.ok || !data) {
        throw new Error(`Failed to decide peer request (HTTP ${response.status}).`);
      }
      return data;
    },
    onSuccess: async (res) => {
      setFeedback(`Peer request resolved: ${res.decision ?? res.status}.`);
      await queryClient.invalidateQueries({ queryKey: ['approvals-peer-requests'] });
    },
    onError: (err) => {
      setErrorBanner(err instanceof Error ? err.message : 'Unable to decide peer request.');
    },
  });

  if (!permissionsLoaded) {
    return (
      <section data-testid={sectionTestId} className="space-y-4">
        <ScreenState state="loading" />
      </section>
    );
  }

  if (!canReadApproval) {
    return (
      <section data-testid={sectionTestId} className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="You do not have permission to view Approvals Inbox."
          />
        </div>
      </section>
    );
  }

  const anyPending =
    (canReadBot && botsQuery.isPending) ||
    peerRequestQueries.some((q) => q.isPending);
  const firstError =
    (canReadBot && botsQuery.isError ? botsQuery.error : undefined) ??
    peerRequestQueries.find((q) => q.isError)?.error;
  const pending: PeerRequestWithBot[] = peerRequestQueries.flatMap((q) => q.data ?? []);

  const handleRetry = () => {
    void botsQuery.refetch();
    for (const q of peerRequestQueries) {
      void q.refetch();
    }
  };

  return (
    <section data-testid={sectionTestId} className="space-y-4">
      <header className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h1 className="m-0 text-xl font-semibold">Approvals Inbox</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Pending action approvals and inbound agent peer requests across your bots.
          </p>
        </div>
        <StatusPill tone={online ? 'ok' : 'warn'} label={online ? 'Ready' : 'Offline'} />
      </header>

      {feedback && (
        <div role="status" className="border px-3 py-2 text-sm">
          {feedback}
        </div>
      )}

      {errorBanner && (
        <div
          role="alert"
          data-testid="approvals-error-banner"
          className="border px-3 py-2 text-sm"
          style={{
            borderColor: 'var(--hugo-status-error)',
            backgroundColor: 'var(--hugo-status-error-surface)',
            color: 'var(--hugo-status-error)',
            borderRadius: 'var(--hugo-radius-md)',
          }}
        >
          {errorBanner}
        </div>
      )}

      {anyPending ? (
        <ScreenState state="loading" />
      ) : firstError ? (
        <ScreenState
          state={online ? 'error' : 'offline'}
          errorMessage={
            firstError instanceof Error ? firstError.message : 'Unable to load peer requests.'
          }
          onRetry={handleRetry}
        />
      ) : pending.length === 0 ? (
        <ScreenState
          state={online ? 'empty' : 'offline'}
          emptyTitle="No pending approvals"
          emptyDescription="Action approvals and peer message requests appear here."
        />
      ) : (
        <div className="space-y-3">
          {pending.map(({ request: req, bot }) => {
            const expanded = expandedId === req.id;
            const targetLabel =
              req.to_address ?? bot.address ?? (bot.handle ? `@${bot.handle}` : bot.name);
            return (
              <Card key={req.id}>
                <CardHeader>
                  <button
                    type="button"
                    data-testid="approval-peer-request"
                    onClick={() => setExpandedId(expanded ? null : req.id)}
                    className="flex w-full cursor-pointer items-center justify-between border-0 bg-transparent p-0 text-left"
                  >
                    <div>
                      <CardTitle>
                        {req.from_address} wants to message {targetLabel}
                      </CardTitle>
                      <CardDescription>Channel: {req.channel}</CardDescription>
                    </div>
                    <StatusPill tone="warn" label="Pending approval" />
                  </button>
                </CardHeader>
                {expanded && (
                  <CardContent className="space-y-3">
                    {req.preview && (
                      <div className="space-y-1">
                        <StatusPill tone="warn" label="Untrusted" />
                        <p className="m-0 text-sm">{req.preview}</p>
                      </div>
                    )}
                    {canDecide && (
                      <div className="flex flex-wrap gap-2">
                        <Button
                          data-testid="peer-request-allow-once"
                          variant="primary"
                          size="sm"
                          disabled={decideMutation.isPending}
                          onClick={() =>
                            decideMutation.mutate({ requestId: req.id, decision: 'allow_once' })
                          }
                        >
                          Allow once
                        </Button>
                        <Button
                          data-testid="peer-request-always"
                          variant="outline"
                          size="sm"
                          disabled={decideMutation.isPending}
                          onClick={() =>
                            decideMutation.mutate({ requestId: req.id, decision: 'always_allow' })
                          }
                        >
                          Always allow
                        </Button>
                        <Button
                          data-testid="peer-request-deny"
                          variant="outline"
                          size="sm"
                          disabled={decideMutation.isPending}
                          onClick={() =>
                            decideMutation.mutate({ requestId: req.id, decision: 'deny' })
                          }
                        >
                          Deny
                        </Button>
                        <Button
                          data-testid="peer-request-block"
                          variant="danger"
                          size="sm"
                          disabled={decideMutation.isPending}
                          onClick={() =>
                            decideMutation.mutate({ requestId: req.id, decision: 'block' })
                          }
                        >
                          Block
                        </Button>
                      </div>
                    )}
                  </CardContent>
                )}
              </Card>
            );
          })}
        </div>
      )}
    </section>
  );
}
