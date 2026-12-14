import { afterEach, describe, expect, it } from 'vitest';
import { cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient } from '@tanstack/react-query';
import { createMemoryHistory } from '@tanstack/react-router';
import type { components } from '@hugo/api-client-ts';
import { WebAppShell } from '../../app/router';
import type { UiBuildInfo } from '../../lib/buildinfo';

type PipelinePromptRelease = components['schemas']['PipelinePromptRelease'];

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

function makeStages(corePrompt: string) {
  return [
    {
      key: 'pre_ai_safety',
      title: 'Pre-AI Safety & Routing',
      description: 'Screen untrusted input.',
      order: 1,
      enabled: true,
      model_role: 'fast' as const,
      system_prompt: 'Screen input for {{bot_display_name}} in {{org_name}}.',
      max_tokens: 1024,
    },
    {
      key: 'context_assembly',
      title: 'Context Assembly',
      description: 'Assemble working context.',
      order: 2,
      enabled: true,
      model_role: 'balanced' as const,
      system_prompt: 'Context for {{bot_display_name}} on {{device_name}}.',
      max_tokens: 4096,
    },
    {
      key: 'core_execution',
      title: 'Core Execution System Prompt',
      description: 'Primary execution prompt.',
      order: 3,
      enabled: true,
      model_role: 'frontier' as const,
      system_prompt: corePrompt,
      max_tokens: 8192,
    },
    {
      key: 'tool_policy',
      title: 'Tool-Use & Action Policy',
      description: 'Enforce action approvals.',
      order: 4,
      enabled: true,
      model_role: 'balanced' as const,
      system_prompt: 'Enforce approvals for {{member_display_name}}.',
      max_tokens: 2048,
    },
    {
      key: 'compaction',
      title: 'Compaction',
      description: 'Compact conversation history.',
      order: 5,
      enabled: true,
      model_role: 'fast' as const,
      system_prompt: 'Compact memory for {{bot_display_name}}.',
      max_tokens: 2048,
    },
    {
      key: 'reflection',
      title: 'Reflection',
      description: 'Post-run quality reflection.',
      order: 6,
      enabled: true,
      model_role: 'reasoning' as const,
      system_prompt: 'Reflect on outcomes for {{bot_display_name}}.',
      max_tokens: 2048,
    },
  ];
}

function makeInitialReleases(): PipelinePromptRelease[] {
  const baseConfig = {
    pre_ai_safety_enabled: true,
    context_assembly_max_tokens: 16000,
    tool_policy_strict: true,
    compaction_trigger_tokens: 12000,
    reflection_enabled: true,
    sync_interval_seconds: 60,
  };
  return [
    {
      version: 2,
      sha256: '2222222222222222222222222222222222222222222222222222222222222222',
      pipeline_config: baseConfig,
      stages: makeStages('You are {{bot_display_name}} operating for {{org_name}} (v2).'),
      release_notes: 'v2 clean display name interpolation',
      published_by: '01J00000000000000000ACME01',
      published_by_name: 'Alice Owner',
      published_by_email: 'owner@acme.test',
      published_at: '2026-12-14T08:00:00Z',
    },
    {
      version: 1,
      sha256: '1111111111111111111111111111111111111111111111111111111111111111',
      pipeline_config: baseConfig,
      stages: makeStages('You are {{bot_display_name}} operating for {{org_name}} (v1).'),
      release_notes: 'v1 initial baseline',
      published_by: '01J00000000000000000ACME01',
      published_by_name: 'Alice Owner',
      published_by_email: 'owner@acme.test',
      published_at: '2026-12-10T08:00:00Z',
    },
  ];
}

function renderS58(permissions: string[], releases: PipelinePromptRelease[]) {
  const history = createMemoryHistory({ initialEntries: ['/admin/platform/pipeline-prompts'] });
  const state = [...releases];

  const wrappedFetch = async (input: Request): Promise<Response> => {
    const url = new URL(input.url, 'http://localhost');
    if (url.pathname === '/api/v1/healthz') {
      return jsonResponse({ version: STUB_BUILD_INFO.version, status: 'ok', services: [] });
    }
    if (url.pathname === '/api/v1/me') {
      return jsonResponse({
        id: '01J00000000000000000ACME01',
        email: 'owner@acme.test',
        name: 'Alice Owner',
      });
    }
    if (url.pathname === '/api/v1/me/permissions') {
      return jsonResponse({ permissions });
    }
    if (url.pathname === '/api/v1/platform/pipeline-prompts' && input.method === 'GET') {
      return jsonResponse({ latest: state[0], versions: state });
    }
    if (url.pathname === '/api/v1/platform/pipeline-prompts/publish' && input.method === 'POST') {
      const body = (await input.json()) as {
        pipeline_config: PipelinePromptRelease['pipeline_config'];
        stages: PipelinePromptRelease['stages'];
        release_notes: string;
      };
      const nextVersion = (state[0]?.version ?? 0) + 1;
      const created: PipelinePromptRelease = {
        version: nextVersion,
        sha256: `${nextVersion}`.repeat(64).slice(0, 64),
        pipeline_config: body.pipeline_config,
        stages: body.stages,
        release_notes: body.release_notes,
        published_by: '01J00000000000000000ACME01',
        published_by_name: 'Alice Owner',
        published_by_email: 'owner@acme.test',
        published_at: '2026-12-14T12:30:00Z',
      };
      state.unshift(created);
      return jsonResponse(created, 201);
    }
    const verMatch = /^\/api\/v1\/platform\/pipeline-prompts\/versions\/(\d+)$/.exec(url.pathname);
    if (verMatch && input.method === 'GET') {
      const found = state.find((r) => r.version === Number(verMatch[1]));
      return found ? jsonResponse(found) : jsonResponse({ title: 'Not Found' }, 404);
    }
    const restoreMatch = /^\/api\/v1\/platform\/pipeline-prompts\/versions\/(\d+)\/restore$/.exec(
      url.pathname,
    );
    if (restoreMatch && input.method === 'POST') {
      const sourceVer = Number(restoreMatch[1]);
      const source = state.find((r) => r.version === sourceVer);
      if (!source) return jsonResponse({ title: 'Not Found' }, 404);
      const nextVersion = (state[0]?.version ?? 0) + 1;
      const restored: PipelinePromptRelease = {
        ...source,
        version: nextVersion,
        restored_from_version: sourceVer,
        release_notes: `Restored from v${sourceVer}`,
        published_at: '2026-12-14T12:45:00Z',
      };
      state.unshift(restored);
      return jsonResponse(restored, 201);
    }
    return jsonResponse({ title: 'Not Found' }, 404);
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

describe('CR-035 AC6 S58 Platform Pipeline & Prompts Screen', () => {
  it('switches stages, edits prompts, publishes immutable v3, inspects v1, and restores v1 into v4', async () => {
    const user = userEvent.setup();
    renderS58(
      ['platform_pipeline:read', 'platform_pipeline:write', 'self:read'],
      makeInitialReleases(),
    );

    await waitFor(() => {
      expect(screen.getByTestId('pipeline-prompts-active-version')).toHaveTextContent('Active: v2');
    });

    await user.click(screen.getByTestId('pipeline-prompts-stage-tab-core_execution'));
    const promptTextarea = screen.getByTestId('pipeline-prompts-stage-prompt') as HTMLTextAreaElement;
    expect(promptTextarea.value).toContain('{{bot_display_name}}');

    await user.click(screen.getByTestId('pipeline-prompts-stage-enabled'));
    await user.click(screen.getByTestId('pipeline-prompts-stage-enabled'));

    await user.clear(promptTextarea);
    await user.type(promptTextarea, 'You are {{bot_display_name}} in {{org_name}} v3');

    await user.type(screen.getByTestId('pipeline-prompts-release-notes'), 'Shipped v3 prompt tuning');
    await user.click(screen.getByTestId('pipeline-prompts-publish'));

    await waitFor(() => {
      expect(screen.getByTestId('pipeline-prompts-active-version')).toHaveTextContent('Active: v3');
      expect(screen.getByTestId('pipeline-prompts-banner')).toHaveTextContent('Published v3');
    });

    await user.click(screen.getByTestId('pipeline-prompts-inspect-1'));
    await waitFor(() => {
      expect(screen.getByTestId('pipeline-prompts-inspect-modal')).toHaveTextContent('Release Snapshot · v1');
    });
    await user.click(screen.getByTestId('pipeline-prompts-inspect-close'));

    await user.click(screen.getByTestId('pipeline-prompts-restore-1'));
    await waitFor(() => {
      expect(screen.getByTestId('pipeline-prompts-active-version')).toHaveTextContent('Active: v4');
      expect(screen.getByTestId('pipeline-prompts-banner')).toHaveTextContent('Restored as v4');
    });

    await user.click(screen.getByTestId('pipeline-prompts-refresh'));
  });

  it('enforces read-only gating without platform_pipeline:write and forbidden without read', async () => {
    renderS58(['platform_pipeline:read', 'self:read'], makeInitialReleases());

    await waitFor(() => {
      expect(screen.getByTestId('pipeline-prompts-readonly')).toBeInTheDocument();
    });
    expect(screen.queryByTestId('pipeline-prompts-publish')).not.toBeInTheDocument();
    expect(screen.queryByTestId('pipeline-prompts-restore-1')).not.toBeInTheDocument();

    cleanup();

    renderS58(['self:read'], makeInitialReleases());
    await waitFor(() => {
      expect(screen.getByTestId('shell-forbidden')).toBeInTheDocument();
    });
  });
});
