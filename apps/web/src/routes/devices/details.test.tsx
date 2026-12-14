import { afterEach, describe, expect, it } from 'vitest';
import { cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient } from '@tanstack/react-query';
import { createMemoryHistory } from '@tanstack/react-router';
import { WebAppShell } from '../../app/router';
import type { UiBuildInfo } from '../../lib/buildinfo';

const STUB_BUILD_INFO: UiBuildInfo = {
  version: '0.1.0.10.abc1234',
  baseVersion: '0.1.0',
  build: '10',
  commit: 'abc1234',
  shortHash: 'abc1234',
  buildDate: '2026-12-14T00:00:00Z',
};

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

const SAMPLE_DEVICE = {
  id: 'dev_01J00000000000000000000001',
  name: 'Acme Production Host',
  kind: 'server' as const,
  version: '0.1.0',
  created_at: '2026-12-01T10:00:00Z',
  last_seen_at: '2026-12-14T11:00:00Z',
  created_by_user_id: '01J00000000000000000ACME01',
  created_by_display_name: 'Alice Owner',
  created_by_email: 'owner@acme.test',
  run_by_user_id: '01J00000000000000000ACME02',
  run_by_display_name: 'Bob Operator',
  run_by_email: 'bob@acme.test',
  current_period_cost_cents: 1840,
  active_task_count: 2,
  latest_pipeline_prompt_version: 2,
};

function makeDetailsPayload(revokedAt?: string, days = 14) {
  return {
    device: {
      ...SAMPLE_DEVICE,
      ...(revokedAt ? { revoked_at: revokedAt } : {}),
    },
    current_period_start: '2026-12-01T00:00:00Z',
    current_period_end: '2027-01-01T00:00:00Z',
    current_cost_cents: 1840,
    current_cost_micros: 18_400_000,
    current_tokens: 420_000,
    active_task_count: 2,
    total_task_count: 5,
    current_tasks: [
      {
        id: 'tsk_01J00000000000000000000001',
        bot_id: 'bot_01J00000000000000000000001',
        bot_name: 'Atlas',
        task_name: 'Daily Fleet Audit',
        status: 'running',
        started_at: '2026-12-14T10:30:00Z',
        cost_cents: 620,
        tokens: 120_000,
      },
    ],
    daily_series: Array.from({ length: days }, (_, idx) => ({
      date: `2026-12-${String(idx + 1).padStart(2, '0')}`,
      cost_cents: (idx + 1) * 50,
      tokens: (idx + 1) * 10_000,
      task_count: idx % 3,
      error_count: 0,
    })),
    history: [
      {
        id: 'ev_1',
        at: '2026-12-14T10:30:00Z',
        kind: 'task_run',
        title: 'Atlas started Daily Fleet Audit',
        detail: 'Running on Acme Production Host',
        actor_name: 'Bob Operator',
        actor_email: 'bob@acme.test',
        status: 'running',
      },
    ],
  };
}

function renderApp(options: {
  initialPath: string;
  permissions: string[];
  fetchImpl: (input: Request) => Promise<Response>;
}) {
  const history = createMemoryHistory({ initialEntries: [options.initialPath] });
  const wrappedFetch = async (input: Request): Promise<Response> => {
    const url = new URL(input.url, 'http://localhost');
    if (url.pathname === '/api/v1/healthz') {
      return jsonResponse({ version: STUB_BUILD_INFO.version, status: 'ok', services: [] });
    }
    if (url.pathname === '/api/v1/me') {
      return jsonResponse({ id: '01J00000000000000000ACME01', email: 'owner@acme.test', name: 'Alice Owner' });
    }
    if (url.pathname === '/api/v1/me/permissions') {
      return jsonResponse({ permissions: options.permissions });
    }
    return options.fetchImpl(input);
  };

  return {
    history,
    ...render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={history}
        queryClient={
          new QueryClient({
            defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
          })
        }
        apiOptions={{ fetch: wrappedFetch, allowCookieRefresh: false }}
      />,
    ),
  };
}

afterEach(() => {
  cleanup();
});

describe('CR-035 AC1 S16 & S57 Bot Server Attribution and Details', () => {
  it('opens S57 details from S16 device row, renders attribution, cost, tasks, SVG chart, history, range switch, and revoke', async () => {
    const user = userEvent.setup();
    let revokedAt: string | undefined;
    const requestedDays: number[] = [];

    const { history } = renderApp({
      initialPath: '/devices',
      permissions: ['device:read', 'device:write', 'device:admin', 'self:read', 'self:write'],
      fetchImpl: async (req) => {
        const url = new URL(req.url, 'http://localhost');
        if (url.pathname === '/api/v1/devices' && req.method === 'GET') {
          return jsonResponse({
            items: [{ ...SAMPLE_DEVICE, ...(revokedAt ? { revoked_at: revokedAt } : {}) }],
          });
        }
        if (url.pathname === '/api/v1/auth/reauth/requests') {
          return jsonResponse({ items: [] });
        }
        if (url.pathname === `/api/v1/devices/${SAMPLE_DEVICE.id}/details` && req.method === 'GET') {
          const d = Number(url.searchParams.get('days') || '14');
          requestedDays.push(d);
          return jsonResponse(makeDetailsPayload(revokedAt, d));
        }
        if (url.pathname === `/api/v1/devices/${SAMPLE_DEVICE.id}/revoke` && req.method === 'POST') {
          revokedAt = '2026-12-14T12:00:00Z';
          return jsonResponse({ ...SAMPLE_DEVICE, revoked_at: revokedAt });
        }
        return jsonResponse({ title: 'Not Found' }, 404);
      },
    });

    await waitFor(() => {
      expect(screen.getByTestId(`device-open-${SAMPLE_DEVICE.id}`)).toBeInTheDocument();
    });
    expect(screen.getByTestId(`device-creator-${SAMPLE_DEVICE.id}`)).toHaveTextContent('Alice Owner');
    expect(screen.getByTestId(`device-runner-${SAMPLE_DEVICE.id}`)).toHaveTextContent('Bob Operator');

    await user.click(screen.getByTestId(`device-open-${SAMPLE_DEVICE.id}`));

    await waitFor(() => {
      expect(screen.getByTestId('screen-device-details')).toBeInTheDocument();
      expect(screen.getByTestId('device-details-cost')).toHaveTextContent('$18.40');
    });

    expect(screen.getByTestId('device-details-created-by')).toHaveTextContent('owner@acme.test');
    expect(screen.getByTestId('device-details-run-by')).toHaveTextContent('bob@acme.test');
    expect(screen.getByTestId('device-details-tasks-table')).toHaveTextContent('Daily Fleet Audit');
    expect(screen.getByTestId('device-details-tasks-table')).toHaveTextContent('Atlas');
    expect(screen.getByTestId('device-details-chart')).toBeInTheDocument();
    expect(screen.getByTestId('device-details-history-list')).toHaveTextContent('Atlas started Daily Fleet Audit');

    await user.click(screen.getByTestId('device-details-range-30'));
    await waitFor(() => {
      expect(requestedDays).toContain(30);
    });

    await user.click(screen.getByTestId('device-details-refresh'));
    await user.click(screen.getByTestId('device-details-revoke'));
    await waitFor(() => {
      expect(screen.getByTestId('device-details-status-pill')).toHaveTextContent('Revoked');
    });

    await user.click(screen.getByTestId('device-details-back'));
    await waitFor(() => {
      expect(history.location.pathname).toBe('/devices');
    });
  });

  it('hides revoke button without device:admin and shows forbidden without device:read', async () => {
    renderApp({
      initialPath: `/devices/${SAMPLE_DEVICE.id}`,
      permissions: ['device:read', 'self:read'],
      fetchImpl: async (req) => {
        const url = new URL(req.url, 'http://localhost');
        if (url.pathname === `/api/v1/devices/${SAMPLE_DEVICE.id}/details`) {
          return jsonResponse(makeDetailsPayload());
        }
        return jsonResponse({}, 404);
      },
    });

    await waitFor(() => {
      expect(screen.getByTestId('device-details-cost')).toHaveTextContent('$18.40');
    });
    expect(screen.queryByTestId('device-details-revoke')).not.toBeInTheDocument();

    cleanup();

    renderApp({
      initialPath: `/devices/${SAMPLE_DEVICE.id}`,
      permissions: ['self:read'],
      fetchImpl: async () => jsonResponse({}, 403),
    });

    await waitFor(() => {
      expect(screen.getByTestId('shell-forbidden')).toBeInTheDocument();
    });
  });
});
