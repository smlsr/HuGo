import { useQuery } from '@tanstack/react-query';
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
  type ScreenLifecycleState,
} from '../../components/ui';
import { useApiClient } from '../../app/api';
import { useOnlineStatus, usePermissions } from '../../app/auth';
import { isUlid } from '../../lib/ids';

type RunPromptPack = components['schemas']['RunPromptPack'];
type PipelineOutcome = components['schemas']['PipelineOutcome'];

function outcomeTone(outcome: PipelineOutcome): 'ok' | 'warn' | 'error' | 'info' | 'idle' {
  switch (outcome) {
    case 'ok':
      return 'ok';
    case 'skipped':
      return 'idle';
    case 'fallback':
    case 'repaired':
      return 'warn';
    case 'failed':
    case 'circuit_open':
    case 'budget_exhausted':
      return 'error';
    default: {
      const _exhaustive: never = outcome;
      return _exhaustive;
    }
  }
}

export interface PromptPackInspectorProps {
  runId: string;
  onClose?: () => void;
}

export function PromptPackInspector({ runId, onClose }: PromptPackInspectorProps) {
  const api = useApiClient();
  const online = useOnlineStatus();
  const { permissionsLoaded, hasPermission } = usePermissions();
  const canRead = hasPermission('run', 'read');
  const validRunId = isUlid(runId);

  const packQuery = useQuery<RunPromptPack>({
    queryKey: ['run-prompt-pack', runId],
    enabled: permissionsLoaded && canRead && validRunId,
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/runs/{runId}/prompt-pack', {
        params: { path: { runId } },
        signal,
      });
      if (!response.ok || !data) {
        const msg =
          error && typeof error === 'object' && 'detail' in error && typeof error.detail === 'string'
            ? error.detail
            : `Failed to load prompt pack (HTTP ${response.status}).`;
        throw new Error(msg);
      }
      return data;
    },
  });

  if (!permissionsLoaded) {
    return (
      <section data-testid="screen-prompt-pack" className="space-y-4">
        <ScreenState state="loading" />
      </section>
    );
  }

  if (!canRead) {
    return (
      <section data-testid="screen-prompt-pack" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="You do not have permission to inspect prompt packs."
          />
        </div>
      </section>
    );
  }

  if (!validRunId) {
    return (
      <section data-testid="screen-prompt-pack" className="space-y-4">
        <ScreenState
          state="error"
          errorMessage="Invalid run ULID."
        />
      </section>
    );
  }

  let lifecycle: ScreenLifecycleState = 'ready';
  if (!online && !packQuery.data) {
    lifecycle = 'offline';
  } else if (packQuery.isPending) {
    lifecycle = 'loading';
  } else if (packQuery.isError) {
    lifecycle = !online ? 'offline' : 'error';
  } else if (!packQuery.data || packQuery.data.blocks.length === 0) {
    lifecycle = 'empty';
  }

  const pack = packQuery.data;

  return (
    <section data-testid="screen-prompt-pack" className="space-y-4">
      <header className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 className="m-0 text-lg font-semibold">Run Prompt Pack</h2>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Redacted prompt assembly for run <code className="font-mono">{runId}</code>
          </p>
        </div>
        <div className="flex items-center gap-2">
          {pack && (
            <StatusPill
              data-testid="prompt-pack-sha"
              tone="info"
              label={`SHA ${pack.pack_sha.slice(0, 12)}`}
            />
          )}
          {onClose && (
            <Button variant="outline" size="sm" onClick={onClose}>
              Close
            </Button>
          )}
        </div>
      </header>

      <ScreenState
        state={lifecycle}
        emptyTitle="No rendered prompt blocks"
        emptyDescription="This run does not have any recorded prompt blocks yet."
        errorMessage={packQuery.error instanceof Error ? packQuery.error.message : 'Unable to load prompt pack.'}
        onRetry={() => void packQuery.refetch()}
      >
        {pack && (
          <div className="space-y-4">
            <Card>
              <CardHeader>
                <CardTitle>Pack Metadata</CardTitle>
                <CardDescription className="font-mono text-xs">
                  prompt_pack_sha: {pack.pack_sha}
                  {pack.scenario ? ` · scenario: ${pack.scenario}` : ''}
                  {pack.timezone ? ` · timezone: ${pack.timezone}` : ''}
                </CardDescription>
              </CardHeader>
            </Card>

            {pack.stages && pack.stages.length > 0 && (
              <Card>
                <CardHeader>
                  <CardTitle>Pipeline Stages</CardTitle>
                </CardHeader>
                <CardContent>
                  <div className="flex flex-wrap gap-2">
                    {pack.stages.map((stage, idx) => (
                      <StatusPill
                        key={`${stage.stage}-${idx}`}
                        tone={outcomeTone(stage.outcome)}
                        label={`${stage.stage}: ${stage.outcome}${
                          stage.latency_ms !== undefined ? ` (${stage.latency_ms}ms)` : ''
                        }`}
                      />
                    ))}
                  </div>
                </CardContent>
              </Card>
            )}

            {pack.side_calls && pack.side_calls.length > 0 && (
              <Card>
                <CardHeader>
                  <CardTitle>Side Calls</CardTitle>
                </CardHeader>
                <CardContent>
                  <ul className="m-0 list-none space-y-2 p-0">
                    {pack.side_calls.map((sc, idx) => (
                      <li
                        key={`${sc.slot_id}-${idx}`}
                        className="flex flex-wrap items-center justify-between gap-2 border p-2 text-sm"
                        style={{
                          borderColor: 'var(--hugo-fill-border)',
                          borderRadius: 'var(--hugo-radius-sm)',
                        }}
                      >
                        <span className="font-mono">{sc.slot_id}</span>
                        <div className="flex items-center gap-2">
                          {sc.model_ref && (
                            <span className="font-mono text-xs" style={{ color: 'var(--hugo-ink-muted)' }}>
                              {sc.model_ref}
                            </span>
                          )}
                          <StatusPill tone={outcomeTone(sc.outcome)} label={sc.outcome} />
                        </div>
                      </li>
                    ))}
                  </ul>
                </CardContent>
              </Card>
            )}

            <Card>
              <CardHeader>
                <CardTitle>Rendered Slots ({pack.blocks.length})</CardTitle>
              </CardHeader>
              <CardContent className="space-y-3">
                {pack.blocks.map((block) => (
                  <div
                    key={block.slot_id}
                    data-testid="prompt-pack-block"
                    className="space-y-1.5 border p-3"
                    style={{
                      borderColor: 'var(--hugo-fill-border)',
                      borderRadius: 'var(--hugo-radius-md)',
                    }}
                  >
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <span className="font-mono text-sm font-medium">{block.slot_id}</span>
                      <div className="flex flex-wrap items-center gap-1.5">
                        <StatusPill tone="info" label={block.placement} />
                        {block.bytes !== undefined && (
                          <StatusPill tone="idle" label={`${block.bytes} B`} />
                        )}
                        {block.estimated_tokens !== undefined && (
                          <StatusPill tone="idle" label={`~${block.estimated_tokens} tok`} />
                        )}
                        {block.truncated && <StatusPill tone="warn" label="Truncated" />}
                        {block.redactions !== undefined && block.redactions > 0 && (
                          <StatusPill tone="warn" label={`${block.redactions} redacted`} />
                        )}
                      </div>
                    </div>
                    {block.layers && block.layers.length > 0 && (
                      <div className="flex flex-wrap gap-1.5 text-xs">
                        {block.layers.map((layer, idx) => (
                          <span
                            key={`${layer.override_id}-${idx}`}
                            className="font-mono px-1.5 py-0.5"
                            style={{
                              backgroundColor: 'var(--hugo-fill-subtle)',
                              borderRadius: 'var(--hugo-radius-sm)',
                            }}
                          >
                            {layer.level} · {layer.mode}
                            {layer.version !== undefined ? ` v${layer.version}` : ''}
                          </span>
                        ))}
                      </div>
                    )}
                    {block.text !== undefined && (
                      <pre
                        className="m-0 overflow-x-auto whitespace-pre-wrap p-2 font-mono text-xs"
                        style={{
                          backgroundColor: 'var(--hugo-fill-subtle)',
                          borderRadius: 'var(--hugo-radius-sm)',
                        }}
                      >
                        {block.text}
                      </pre>
                    )}
                  </div>
                ))}
              </CardContent>
            </Card>
          </div>
        )}
      </ScreenState>
    </section>
  );
}
