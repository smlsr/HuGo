import { describe, expect, it, vi, afterEach } from 'vitest';
import { cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createApiClient } from '@hugo/api-client-ts';
import { createMemoryHistory } from '@tanstack/react-router';
import { ApiClientProvider } from '../../app/api';
import { AuthProvider, createAuthController } from '../../app/auth';
import { WebAppShell } from '../../app/router';
import { ResearchScreen } from './route';
import {
  applyResearchBundleUpdatedEvent,
  type ResearchBundle,
  type ResearchBundleDetail,
  type ResearchBundleUpdatedEvent,
} from './queries';

const SEED_ATLAS_BOT = {
  id: '01J0SEED0000000000000B0T01',
  name: 'atlas',
  slug: 'atlas',
  status: 'online',
};

const SAMPLE_BUNDLE_DONE: ResearchBundle = {
  id: '01J0RBND000000000000000001',
  bot_id: SEED_ATLAS_BOT.id,
  title: 'Q4 Competitive Landscape',
  query: 'Compare enterprise agent platforms on revenue and compliance.',
  status: 'done',
  sub_questions: ['What are reported Q4 revenues?', 'What compliance certifications exist?'],
  contradictions: [
    {
      topic: 'Q4 Revenue',
      claim_a: 'Vendor Alpha reported $120M in Q4 press release.',
      source_a: 'Vendor Alpha Press Release',
      claim_b: 'Analyst filing estimates $85M.',
      source_b: 'Analyst Filing',
      resolution: 'Verify against audited annual report.',
    },
  ],
  artifact_format: 'md',
  storage_tier: 'cloud',
  source_count: 1,
  note_count: 1,
  created_at: '2026-12-10T14:00:00Z',
  updated_at: '2026-12-10T14:04:12Z',
};

const SAMPLE_BUNDLE_ACTIVE: ResearchBundle = {
  id: '01J0RBND000000000000000002',
  bot_id: SEED_ATLAS_BOT.id,
  title: 'EU AI Act Readiness',
  query: 'Audit high-risk workflow disclosures under EU AI Act.',
  status: 'gathering',
  sub_questions: ['Which transparency notices apply?'],
  contradictions: [],
  artifact_format: 'pdf',
  storage_tier: 'host',
  source_count: 2,
  note_count: 1,
  created_at: '2026-12-11T09:00:00Z',
  updated_at: '2026-12-11T09:05:00Z',
};

const SAMPLE_DETAIL_DONE: ResearchBundleDetail = {
  ...SAMPLE_BUNDLE_DONE,
  dispatch_mode: 'local',
  sources: [
    {
      id: '01J0GSRC000000000000000001',
      bundle_id: SAMPLE_BUNDLE_DONE.id,
      source_kind: 'web',
      uri: 'https://news.alpha.example/q4',
      title: 'Vendor Alpha Press Release',
      snapshot_blob_sha: 'sha256:1111',
      content_hash: 'aaaa',
      tainted: true,
      fetched_at: '2026-12-10T14:01:02Z',
    },
  ],
  notes: [
    {
      id: '01J0GNOT000000000000000001',
      bundle_id: SAMPLE_BUNDLE_DONE.id,
      source_id: '01J0GSRC000000000000000001',
      sub_question_idx: 0,
      claim: 'Vendor Alpha reported $120M in Q4 revenue.',
      excerpt: 'Press release states $120M quarterly revenue.',
      confidence: 'high',
      created_at: '2026-12-10T14:02:01Z',
    },
  ],
};

const SAMPLE_DETAIL_ACTIVE: ResearchBundleDetail = {
  ...SAMPLE_BUNDLE_ACTIVE,
  dispatch_mode: 'forwarded',
  sources: [],
  notes: [],
};

function jsonResponse(body: unknown, status = 200, headers: Record<string, string> = {}) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json', ...headers },
  });
}

function renderResearch({
  fetchImpl,
  permissions = ['research:read', 'research:write', 'bot:read'],
  subscribeToEvents,
}: {
  fetchImpl: (input: Request) => Promise<Response>;
  permissions?: readonly string[];
  subscribeToEvents?: (listener: (event: ResearchBundleUpdatedEvent) => void) => () => void;
}) {
  const apiClient = createApiClient({
    baseUrl: 'http://localhost',
    fetch: fetchImpl,
  });
  const auth = createAuthController({
    initialState: {
      status: 'authenticated',
      user: { id: 'u1', email: 'owner@acme.test', accountId: 'acme' },
      permissions: new Set(permissions),
      permissionsLoaded: true,
    },
  });
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });

  return render(
    <QueryClientProvider client={queryClient}>
      <ApiClientProvider client={apiClient}>
        <AuthProvider controller={auth} autoLoad={false}>
          <ResearchScreen subscribeToEvents={subscribeToEvents} />
        </AuthProvider>
      </ApiClientProvider>
    </QueryClientProvider>,
  );
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe('S35 Research Gatherer (CAP-RESEARCH-WEB)', () => {
  it('AC1: renders loading, empty, error, ready, and offline states', async () => {
    // Loading state
    let resolvePending!: (value: Response) => void;
    const pendingPromise = new Promise<Response>((resolve) => {
      resolvePending = resolve;
    });
    const { unmount } = renderResearch({ fetchImpl: () => pendingPromise });
    expect(document.querySelector('[data-state="loading"]')).toBeInTheDocument();
    resolvePending(jsonResponse({ items: [] }));
    await waitFor(() => {
      expect(document.querySelector('[data-state="empty"]')).toBeInTheDocument();
    });
    unmount();

    // Error state
    const errRender = renderResearch({
      fetchImpl: async () =>
        jsonResponse({ detail: 'Research store temporarily unavailable' }, 503),
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="error"]')).toBeInTheDocument();
    });
    expect(screen.getByText(/Research store temporarily unavailable/)).toBeInTheDocument();
    errRender.unmount();

    // Offline state
    vi.spyOn(window.navigator, 'onLine', 'get').mockReturnValue(false);
    const offlineRender = renderResearch({
      fetchImpl: async () => jsonResponse({ items: [SAMPLE_BUNDLE_DONE] }),
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
    });
    offlineRender.unmount();
  });

  it('AC2: supports every clickable — new research, row select, source inspect, exports, and cancel', async () => {
    const user = userEvent.setup();
    let createdTriggered = false;
    let cancelTriggered = false;
    const exportedFormats: string[] = [];
    let createdBotId = '';
    const bundles = [SAMPLE_BUNDLE_DONE, SAMPLE_BUNDLE_ACTIVE];

    renderResearch({
      fetchImpl: async (req) => {
        const url = new URL(req.url);
        if (req.method === 'GET' && url.pathname === '/api/v1/bots') {
          return jsonResponse({ items: [SEED_ATLAS_BOT] });
        }
        if (req.method === 'GET' && url.pathname === '/api/v1/research/bundles') {
          return jsonResponse({ items: bundles });
        }
        if (req.method === 'POST' && url.pathname === '/api/v1/research/bundles') {
          createdTriggered = true;
          const payload = (await req.json()) as { title: string; query: string; bot_id: string };
          createdBotId = payload.bot_id;
          const created: ResearchBundleDetail = {
            ...SAMPLE_DETAIL_ACTIVE,
            id: '01J0RBND000000000000000099',
            title: payload.title,
            query: payload.query,
            bot_id: payload.bot_id,
            status: 'decomposing',
          };
          bundles.unshift(created);
          return jsonResponse(created, 201);
        }
        if (req.method === 'GET' && url.pathname === `/api/v1/research/bundles/${SAMPLE_BUNDLE_DONE.id}`) {
          return jsonResponse(SAMPLE_DETAIL_DONE);
        }
        if (req.method === 'GET' && url.pathname === `/api/v1/research/bundles/${SAMPLE_BUNDLE_ACTIVE.id}`) {
          return jsonResponse(SAMPLE_DETAIL_ACTIVE);
        }
        if (req.method === 'GET' && url.pathname === '/api/v1/research/bundles/01J0RBND000000000000000099') {
          return jsonResponse(bundles[0]);
        }
        if (req.method === 'DELETE' && url.pathname === `/api/v1/research/bundles/${SAMPLE_BUNDLE_ACTIVE.id}`) {
          cancelTriggered = true;
          SAMPLE_BUNDLE_ACTIVE.status = 'failed';
          return jsonResponse({ ...SAMPLE_BUNDLE_ACTIVE, status: 'failed' });
        }
        if (req.method === 'GET' && url.pathname.endsWith('/export')) {
          const fmt = url.searchParams.get('format') ?? 'md';
          exportedFormats.push(fmt);
          return new Response(`# Exported ${fmt}`, {
            status: 200,
            headers: {
              'Content-Type': fmt === 'html' ? 'text/html' : fmt === 'pdf' ? 'application/pdf' : 'text/markdown',
              'Content-Disposition': `attachment; filename="bundle.${fmt}"`,
              'X-Hugo-Artifact-Sha256': 'deadbeef',
            },
          });
        }
        return jsonResponse({ detail: 'not found' }, 404);
      },
    });

    await waitFor(() => {
      expect(screen.getByTestId(`research-bundle-row-${SAMPLE_BUNDLE_DONE.id}`)).toBeInTheDocument();
    });

    // Contradiction and tainted badge rendered visibly
    expect(screen.getByTestId('research-contradiction-0')).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.getByText('Tainted')).toBeInTheDocument();
    });

    // Source inspect clickable
    await user.click(screen.getByTestId('research-source-inspect-01J0GSRC000000000000000001'));
    expect(screen.getByTestId('research-source-inspect')).toHaveTextContent('sha256:1111');

    // Export MD, HTML, PDF clickables
    await user.click(screen.getByTestId('research-export-md'));
    await waitFor(() => expect(exportedFormats).toContain('md'));
    await user.click(screen.getByTestId('research-export-html'));
    await waitFor(() => expect(exportedFormats).toContain('html'));
    await user.click(screen.getByTestId('research-export-pdf'));
    await waitFor(() => expect(exportedFormats).toContain('pdf'));
    expect(screen.getByTestId('research-export-result')).toHaveTextContent('deadbeef');

    // Select active row and click Cancel — switching rows clears stale inspected source panel
    await user.click(screen.getByTestId(`research-bundle-row-${SAMPLE_BUNDLE_ACTIVE.id}`));
    expect(screen.queryByTestId('research-source-inspect')).not.toBeInTheDocument();
    await waitFor(() => {
      expect(screen.getByTestId('research-cancel-btn')).toBeInTheDocument();
    });
    await user.click(screen.getByTestId('research-cancel-btn'));
    await waitFor(() => expect(cancelTriggered).toBe(true));

    // Create new research bundle using the real workspace bot fetched from /api/v1/bots
    await user.click(screen.getByTestId('research-new-btn'));
    await user.type(screen.getByTestId('research-title-input'), 'SOC2 Pricing Study');
    await user.type(screen.getByTestId('research-query-input'), 'Compare SOC2 audit pricing across providers');
    await user.click(screen.getByTestId('research-new-run'));
    await waitFor(() => expect(createdTriggered).toBe(true));
    expect(createdBotId).toBe(SEED_ATLAS_BOT.id);
    expect(screen.getByTestId('research-action-notice')).toHaveTextContent('SOC2 Pricing Study');

    // Restore fixture mutation
    SAMPLE_BUNDLE_ACTIVE.status = 'gathering';
  });

  it('AC3: gates write clickables by getMyPermissions (viewer can inspect/export but cannot start or cancel)', async () => {
    renderResearch({
      permissions: ['research:read'],
      fetchImpl: async (req) => {
        const url = new URL(req.url);
        if (url.pathname === '/api/v1/research/bundles') {
          return jsonResponse({ items: [SAMPLE_BUNDLE_ACTIVE] });
        }
        return jsonResponse(SAMPLE_DETAIL_ACTIVE);
      },
    });

    await waitFor(() => {
      expect(screen.getByTestId(`research-bundle-row-${SAMPLE_BUNDLE_ACTIVE.id}`)).toBeInTheDocument();
    });

    expect(screen.queryByTestId('research-new-btn')).not.toBeInTheDocument();
    expect(screen.queryByTestId('research-cancel-btn')).not.toBeInTheDocument();
    expect(screen.getByTestId('research-export-md')).toBeEnabled();
    expect(screen.getByTestId('research-export-html')).toBeEnabled();
    expect(screen.getByTestId('research-export-pdf')).toBeEnabled();
  });

  it('AC4: folds live research.bundle.updated events and invalidates detail query for full sources/notes', async () => {
    const listenerRef: { current: ((ev: ResearchBundleUpdatedEvent) => void) | null } = {
      current: null,
    };
    let eventArrived = false;
    let detailFetchCount = 0;
    renderResearch({
      subscribeToEvents: (listener) => {
        listenerRef.current = listener;
        return () => {
          listenerRef.current = null;
        };
      },
      fetchImpl: async (req) => {
        const url = new URL(req.url);
        if (url.pathname === '/api/v1/bots') {
          return jsonResponse({ items: [SEED_ATLAS_BOT] });
        }
        if (url.pathname === '/api/v1/research/bundles') {
          return jsonResponse({
            items: [
              eventArrived
                ? { ...SAMPLE_BUNDLE_ACTIVE, status: 'synthesizing', source_count: 6, note_count: 5 }
                : SAMPLE_BUNDLE_ACTIVE,
            ],
          });
        }
        detailFetchCount += 1;
        return jsonResponse(
          eventArrived
            ? {
                ...SAMPLE_DETAIL_ACTIVE,
                status: 'synthesizing',
                source_count: 6,
                note_count: 5,
                sources: [
                  {
                    id: '01J0GSRC000000000000000099',
                    bundle_id: SAMPLE_BUNDLE_ACTIVE.id,
                    source_kind: 'web',
                    uri: 'https://eur-lex.europa.eu/ai-act',
                    title: 'EU AI Act Official Text',
                    tainted: true,
                    fetched_at: '2026-12-11T09:11:00Z',
                  },
                ],
              }
            : SAMPLE_DETAIL_ACTIVE,
        );
      },
    });

    await waitFor(() => {
      expect(screen.getByTestId('research-detail-status')).toHaveTextContent('Gathering');
    });

    const liveEvent: ResearchBundleUpdatedEvent = {
      account_id: 'acme',
      device_id: 'dev1',
      seq: 42,
      fence: 1,
      at: '2026-12-11T09:12:00Z',
      type: 'research.bundle.updated',
      data: {
        bundle_id: SAMPLE_BUNDLE_ACTIVE.id,
        status: 'synthesizing',
        sources_count: 6,
        notes_count: 5,
        sub_questions_done: 1,
        sub_questions_total: 1,
        artifact_format: 'pdf',
        storage_tier: 'cloud',
      },
    };
    const folded = applyResearchBundleUpdatedEvent(
      { items: [SAMPLE_BUNDLE_ACTIVE] },
      SAMPLE_DETAIL_ACTIVE,
      liveEvent,
    );
    expect(folded.detail?.status).toBe('synthesizing');
    expect(folded.list?.items[0]?.source_count).toBe(6);

    eventArrived = true;
    listenerRef.current?.(liveEvent);
    await waitFor(() => {
      expect(screen.getByTestId('research-detail-status')).toHaveTextContent('Synthesizing');
      expect(screen.getByText('EU AI Act Official Text')).toBeInTheDocument();
    });
    expect(detailFetchCount).toBeGreaterThanOrEqual(2);
  });

  it('AC5: mounts cleanly at /research inside WebAppShell with nav-research link', async () => {
    const apiClient = createApiClient({
      baseUrl: 'http://localhost',
      fetch: async (req) => {
        const path = new URL(req.url).pathname;
        if (path === '/api/v1/research/bundles') return jsonResponse({ items: [SAMPLE_BUNDLE_DONE] });
        if (path === `/api/v1/research/bundles/${SAMPLE_BUNDLE_DONE.id}`) {
          return jsonResponse(SAMPLE_DETAIL_DONE);
        }
        return jsonResponse({ status: 'ok', version: '0.1.0', services: [] });
      },
    });
    const auth = createAuthController({
      initialState: {
        status: 'authenticated',
        user: { id: 'u1', email: 'owner@acme.test', accountId: 'acme' },
        permissions: new Set(['research:read', 'research:write']),
        permissionsLoaded: true,
      },
    });
    render(
      <WebAppShell
        apiClient={apiClient}
        authController={auth}
        history={createMemoryHistory({ initialEntries: ['/research'] })}
      />,
    );
    await waitFor(() => {
      expect(screen.getByTestId('screen-research')).toBeInTheDocument();
      expect(screen.getByTestId('nav-research')).toBeInTheDocument();
    });
  });

  it('AC6: disables submit without bot, downloads exports via Blob URL, and surfaces RFC 9457 export errors', async () => {
    const user = userEvent.setup();
    const createObjectUrlSpy = vi
      .spyOn(URL, 'createObjectURL')
      .mockReturnValue('blob:http://localhost/research-pdf');
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => undefined);

    renderResearch({
      fetchImpl: async (req) => {
        const url = new URL(req.url);
        if (url.pathname === '/api/v1/bots') {
          return jsonResponse({ items: [] });
        }
        if (url.pathname === '/api/v1/research/bundles') {
          return jsonResponse({ items: [SAMPLE_BUNDLE_DONE] });
        }
        if (url.pathname === `/api/v1/research/bundles/${SAMPLE_BUNDLE_DONE.id}`) {
          return jsonResponse(SAMPLE_DETAIL_DONE);
        }
        if (url.pathname.endsWith('/export')) {
          const fmt = url.searchParams.get('format');
          if (fmt === 'html') {
            return jsonResponse({ detail: 'Artifact still synthesizing' }, 409);
          }
          return new Response('%PDF-1.7 mock', {
            status: 200,
            headers: {
              'Content-Type': 'application/pdf',
              'Content-Disposition': 'attachment; filename="q4-report.pdf"',
              'X-Hugo-Artifact-Sha256': 'cafebabe',
            },
          });
        }
        return jsonResponse({ detail: 'not found' }, 404);
      },
    });

    await waitFor(() => {
      expect(screen.getByTestId('research-export-pdf')).toBeInTheDocument();
    });

    // Submit disabled until a bot is chosen
    await user.click(screen.getByTestId('research-new-btn'));
    expect(screen.getByTestId('research-new-run')).toBeDisabled();
    await user.click(screen.getByRole('button', { name: 'Close' }));

    // PDF export downloads via createObjectURL
    await user.click(screen.getByTestId('research-export-pdf'));
    await waitFor(() => expect(createObjectUrlSpy).toHaveBeenCalledTimes(1));
    expect(screen.getByTestId('research-export-result')).toHaveTextContent('q4-report.pdf');

    // Non-2xx export error surfaces RFC 9457 detail
    await user.click(screen.getByTestId('research-export-html'));
    await waitFor(() => {
      expect(screen.getByTestId('research-action-notice')).toHaveTextContent(
        'Artifact still synthesizing',
      );
    });
  });
});
