import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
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

type PeerRequest = components['schemas']['PeerRequest'];
type PeerRequestDecision = components['schemas']['PeerRequestDecision'];

export interface ApprovalsInboxWithPeersProps {
  botId?: string;
}

export function ApprovalsInboxWithPeers({ botId = 'atlas' }: ApprovalsInboxWithPeersProps) {
  const api = useApiClient();
  const queryClient = useQueryClient();
  const online = useOnlineStatus();
  const { hasPermission } = usePermissions();

  const canDecide = hasPermission('approval', 'decide') || hasPermission('bot', 'write');
  const [expandedId, setExpandedId] = useState<string | null>(null);
  const [feedback, setFeedback] = useState<string | null>(null);

  const peerRequestsQuery = useQuery<PeerRequest[]>({
    queryKey: ['approvals-peer-requests', botId],
    queryFn: async ({ signal }) => {
      const { data, response } = await api.GET('/api/v1/bots/{botId}/peer-requests', {
        params: { path: { botId }, query: { status: 'pending' } },
        signal,
      });
      if (!response.ok || !data) return [];
      return data.items;
    },
  });

  const decideMutation = useMutation({
    mutationFn: async ({
      requestId,
      decision,
    }: {
      requestId: string;
      decision: PeerRequestDecision;
    }) => {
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
      await queryClient.invalidateQueries({ queryKey: ['approvals-peer-requests', botId] });
    },
  });

  const pending = (peerRequestsQuery.data ?? []).filter((r) => r.status === 'pending');

  return (
    <section data-testid="screen-approvals" className="space-y-4">
      <header className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h1 className="m-0 text-xl font-semibold">Approvals Inbox</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Pending action approvals and inbound agent peer requests.
          </p>
        </div>
        <StatusPill tone={online ? 'ok' : 'warn'} label={online ? 'Ready' : 'Offline'} />
      </header>

      {feedback && (
        <div role="status" className="border px-3 py-2 text-sm">
          {feedback}
        </div>
      )}

      {pending.length === 0 ? (
        <ScreenState
          state={online ? 'empty' : 'offline'}
          emptyTitle="No pending approvals"
          emptyDescription="Action approvals and peer message requests appear here."
        />
      ) : (
        <div className="space-y-3">
          {pending.map((req) => {
            const expanded = expandedId === req.id;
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
                        {req.from_address} wants to message {req.to_address ?? `@${botId}`}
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
