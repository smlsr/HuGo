import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, cleanup, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { ApiClientProvider, createHugoApiClient, createMemoryTokenStore } from '../../app/api';
import { AuthProvider, createAuthController, type AuthUser } from '../../app/auth';
import { PoliciesRoute } from './route';

const OWNER_USER: AuthUser = {
  id: '01J00000000000000000ACME01',
  email: 'owner@acme.test',
  name: 'Acme Owner',
  accountId: '01J0000000000000000000ACME',
};

function renderPoliciesRoute(options: {
  fetch: typeof globalThis.fetch;
  permissions: readonly string[];
}) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  const bundle = createHugoApiClient({ fetch: options.fetch });
  const auth = createAuthController({
    apiClient: bundle.client,
    tokenStore: createMemoryTokenStore(),
    initialState: {
      status: 'authenticated',
      user: OWNER_USER,
      permissions: new Set(options.permissions),
      permissionsLoaded: true,
    },
  });

  return render(
    <QueryClientProvider client={queryClient}>
      <ApiClientProvider bundle={bundle}>
        <AuthProvider controller={auth}>
          <PoliciesRoute />
        </AuthProvider>
      </ApiClientProvider>
    </QueryClientProvider>,
  );
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  Object.defineProperty(navigator, 'onLine', { configurable: true, value: true });
});

describe('WEB-POLICIES (S27 /portal/policies)', () => {
  it('AC1: saves a CEL policy rule via policy-save with Idempotency-Key and shows saved version', async () => {
    const user = userEvent.setup();
    const rules: Array<Record<string, unknown>> = [];
    let putKey = '';

    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/policies' && input.method === 'GET') {
        return new Response(JSON.stringify({ items: rules }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.pathname === '/api/v1/policies' && input.method === 'PUT') {
        putKey = input.headers.get('Idempotency-Key') ?? '';
        const body = (await input.json()) as Record<string, unknown>;
        const saved = {
          id: '01J00000000000000000POL001',
          scope: body.scope,
          rule_id: body.rule_id,
          when_cel: body.when_cel,
          then: body.then,
          reason: body.reason,
          version: 1,
          queued: true,
        };
        rules.push(saved);
        return new Response(JSON.stringify({ ...saved, items: [saved] }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response('{}', { status: 404 });
    });

    renderPoliciesRoute({
      fetch: stubFetch as unknown as typeof globalThis.fetch,
      permissions: ['policy:read', 'policy:admin'],
    });

    expect(await screen.findByText('No policy rules configured')).toBeInTheDocument();

    await user.type(screen.getByTestId('policy-rule-id'), 'org.pay.cap500');
    const celInput = screen.getByTestId('policy-when-cel');
    await user.clear(celInput);
    await user.type(celInput, 'action.kind == "pay" && action.amount_usd > 500.0');
    await user.selectOptions(screen.getByTestId('policy-then'), 'deny');
    await user.type(screen.getByTestId('policy-reason'), 'Payments over $500 denied');
    await user.click(screen.getByTestId('policy-save'));

    expect(await screen.findByTestId('policy-save-banner')).toHaveTextContent('v1');
    const rulesTable = await screen.findByTestId('policy-rules-table');
    expect(within(rulesTable).getByText('org.pay.cap500')).toBeInTheDocument();
    expect(putKey).toMatch(/^policy-put-/);
  });

  it('AC2: dry-runs a sample action via policy-test and renders decision and matching rule', async () => {
    const user = userEvent.setup();
    let testKey = '';

    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/policies' && input.method === 'GET') {
        return new Response(
          JSON.stringify({
            items: [
              {
                id: '01J00000000000000000POL001',
                scope: 'org',
                rule_id: 'org.send.ask',
                when_cel: 'action.kind == "send"',
                then: 'ask',
                version: 2,
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === '/api/v1/policies/test' && input.method === 'POST') {
        testKey = input.headers.get('Idempotency-Key') ?? '';
        return new Response(
          JSON.stringify({
            outcome: 'ask',
            step: 'rule',
            matched_rule_id: 'org.send.ask',
            reason: 'External send requires approval',
            evaluated_rules: 3,
            tainted: false,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response('{}', { status: 404 });
    });

    renderPoliciesRoute({
      fetch: stubFetch as unknown as typeof globalThis.fetch,
      permissions: ['policy:read', 'policy:admin'],
    });

    expect(await screen.findByText('org.send.ask')).toBeInTheDocument();

    await user.selectOptions(screen.getByTestId('policy-test-kind'), 'send');
    await user.click(screen.getByTestId('policy-test'));

    const result = await screen.findByTestId('policy-test-result');
    expect(result).toHaveTextContent('Decision: Ask');
    expect(result).toHaveTextContent('Step: rule');
    expect(screen.getByTestId('policy-test-matched-rule')).toHaveTextContent('org.send.ask');
    expect(testKey).toMatch(/^policy-test-/);
  });

  it('AC3: surfaces invalid CEL 422 problem detail on save failure', async () => {
    const user = userEvent.setup();

    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/policies' && input.method === 'GET') {
        return new Response(JSON.stringify({ items: [] }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.pathname === '/api/v1/policies' && input.method === 'PUT') {
        return new Response(
          JSON.stringify({
            type: 'about:blank',
            title: 'Unprocessable Entity',
            status: 422,
            code: 'invalid_cel',
            detail: 'undeclared reference to unknown_var',
            pointer: '/when_cel',
          }),
          { status: 422, headers: { 'Content-Type': 'application/problem+json' } },
        );
      }
      return new Response('{}', { status: 404 });
    });

    renderPoliciesRoute({
      fetch: stubFetch as unknown as typeof globalThis.fetch,
      permissions: ['policy:read', 'policy:admin'],
    });

    await screen.findByText('No policy rules configured');
    await user.type(screen.getByTestId('policy-rule-id'), 'bad.rule');
    await user.click(screen.getByTestId('policy-save'));

    expect(await screen.findByTestId('policy-save-error')).toHaveTextContent(
      'undeclared reference to unknown_var (/when_cel)',
    );
  });

  it('AC4: hides policy-save and policy-test for read-only viewer and AC6: supports loading, 403 error+retry, ready, and offline states', async () => {
    const user = userEvent.setup();
    let resolveFirst!: (res: Response) => void;
    let calls = 0;

    const flakyFetch = vi.fn(async (): Promise<Response> => {
      calls += 1;
      if (calls === 1) {
        return new Promise<Response>((resolve) => {
          resolveFirst = resolve;
        });
      }
      return new Response(
        JSON.stringify({
          items: [
            {
              id: 'r1',
              scope: 'default',
              rule_id: 'default.pay.ask',
              when_cel: 'action.kind == "pay"',
              then: 'ask',
              version: 1,
            },
          ],
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    });

    renderPoliciesRoute({
      fetch: flakyFetch as unknown as typeof globalThis.fetch,
      permissions: ['policy:read'],
    });

    expect(screen.queryByTestId('policy-save')).not.toBeInTheDocument();
    expect(screen.queryByTestId('policy-test')).not.toBeInTheDocument();
    expect(document.querySelector('[data-state="loading"]')).toBeInTheDocument();
    await waitFor(() => {
      expect(resolveFirst).toBeTypeOf('function');
    });

    act(() => {
      resolveFirst(
        new Response(JSON.stringify({ detail: 'Forbidden by Casbin', status: 403 }), {
          status: 403,
          headers: { 'Content-Type': 'application/problem+json' },
        }),
      );
    });

    const retry = await screen.findByTestId('policies-retry');
    await user.click(retry);
    expect(await screen.findByText('default.pay.ask')).toBeInTheDocument();

    act(() => {
      Object.defineProperty(navigator, 'onLine', { configurable: true, value: false });
      window.dispatchEvent(new Event('offline'));
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
    });
  });
});
