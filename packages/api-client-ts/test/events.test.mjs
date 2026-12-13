import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import { createRequire } from 'node:module';
import path from 'node:path';
import test, { after } from 'node:test';
import { fileURLToPath, pathToFileURL } from 'node:url';

const pkgRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const cacheRoot = path.join(pkgRoot, 'node_modules', '.cache');
fs.mkdirSync(cacheRoot, { recursive: true });
const outDir = fs.mkdtempSync(path.join(cacheRoot, 'events-test-dist-'));

const cleanup = () => {
  fs.rmSync(outDir, { recursive: true, force: true });
};
after(cleanup);
process.on('exit', cleanup);

const require = createRequire(import.meta.url);
const tscBin = require.resolve('typescript/bin/tsc');
execFileSync(process.execPath, [tscBin, '-p', path.join(pkgRoot, 'tsconfig.json'), '--outDir', outDir], {
  cwd: pkgRoot,
  stdio: 'inherit',
});

const {
  EVENT_TYPES,
  UnknownEventError,
  isEventType,
  matchHugoEvent,
  parseHugoEvent,
} = await import(pathToFileURL(path.join(outDir, 'index.js')).href);

const baseEnvelope = {
  account_id: '01J000000000000000000000AA',
  device_id: '01J000000000000000000000BB',
  seq: 1,
  fence: 4,
  at: '2026-12-10T15:00:00Z',
  bot_id: '01J000000000000000000000CC',
};

test('EVENT_TYPES exposes all 67 sorted AsyncAPI event types', () => {
  assert.equal(EVENT_TYPES.length, 67);
  const sorted = [...EVENT_TYPES].sort();
  assert.deepEqual([...EVENT_TYPES], sorted);
  for (const t of EVENT_TYPES) {
    assert.equal(isEventType(t), true, `expected isEventType(${t}) === true`);
  }
  assert.equal(isEventType('unknown.event'), false);
  assert.equal(isEventType(''), false);
});

test('parseHugoEvent and matchHugoEvent dispatch every registered event type exhaustively', () => {
  const handlers = Object.fromEntries(
    EVENT_TYPES.map((t) => [t, (ev) => `${ev.type}:${ev.seq}`]),
  );

  for (let i = 0; i < EVENT_TYPES.length; i += 1) {
    const type = EVENT_TYPES[i];
    const parsed = parseHugoEvent({
      ...baseEnvelope,
      seq: i + 1,
      type,
      data: { sample: true },
    });
    assert.equal(parsed.type, type);
    assert.equal(matchHugoEvent(parsed, handlers), `${type}:${i + 1}`);
  }
});

test('parseHugoEvent throws UnknownEventError for unregistered event types', () => {
  for (const badType of ['bogus.unknown', '', 'MESSAGE.CREATED', 'run.unknown']) {
    assert.throws(
      () =>
        parseHugoEvent({
          ...baseEnvelope,
          type: badType,
          data: {},
        }),
      (err) => err instanceof UnknownEventError && err.eventType === badType,
    );
  }
});

test('parseHugoEvent rejects malformed envelopes', () => {
  assert.throws(() => parseHugoEvent(null), TypeError);
  assert.throws(() => parseHugoEvent([]), TypeError);
  assert.throws(
    () =>
      parseHugoEvent({
        ...baseEnvelope,
        type: 'bot.presence',
        data: null,
      }),
    TypeError,
  );
});

test('aligned ports enums parse cleanly across approval, message, computer, and routine events', () => {
  const samples = [
    {
      type: 'approval.requested',
      data: { id: 'a1', kind: 'exec', summary: 'Run shell command', expires_at: null },
    },
    {
      type: 'message.created',
      data: {
        id: 'm1',
        role: 'assistant',
        blocks: [
          { kind: 'tool_call', ref: 'c1' },
          { kind: 'tool_result', ref: 'c1' },
        ],
      },
    },
    {
      type: 'computer.state',
      data: { computer_id: 'cmp1', state: 'error', previous_state: 'running' },
    },
    {
      type: 'routine.fired',
      data: { fire_id: 'f1', routine_id: 'r1', status: 'dispatched' },
    },
    {
      type: 'routine.run.finished',
      data: { fire_id: 'f2', routine_id: 'r1', status: 'skipped_late' },
    },
    {
      type: 'run.delta',
      data: { run_id: 'run1', status: 'running', kind: 'text', text: 'Working...' },
    },
    {
      type: 'run.delta',
      data: {
        run_id: 'run1',
        status: 'running',
        kind: 'tool_call_args',
        block_index: 1,
        tool_call_id: 'call_1',
        tool_name: 'browser_click',
        arguments_delta: '{"selector":"button.export"}',
      },
    },
    {
      type: 'run.delta',
      data: {
        run_id: 'run1',
        status: 'running',
        kind: 'usage',
        usage: {
          model: 'claude-sonnet-4-5',
          input_tokens: 1840,
          output_tokens: 412,
          cost_micros: 14250,
        },
      },
    },
    {
      type: 'browser.route.selected',
      data: {
        bot_id: 'bot1',
        backend_kind: 'playwright-persistent-mcp',
        tier: 'tier2_local_portal',
        routing_mode: 'local_only',
        rule_id: 'rule-corp-locked',
        site_origin: 'https://intranet.corp.acme.test',
        locked: true,
      },
    },
    {
      type: 'browser.backend.failover',
      data: {
        bot_id: 'bot1',
        from_backend: 'browserbase-mcp',
        to_backend: 'kernel-mcp',
        reason: 'rate_limited',
        attempt: 1,
      },
    },
    {
      type: 'browser.backend.health',
      data: {
        backend_id: 'bb-1',
        backend_kind: 'browserbase-mcp',
        health: 'degraded',
        previous_health: 'healthy',
        latency_ms: 480,
      },
    },
    {
      type: 'assignment.created',
      data: {
        assignment_id: '01J00000000000000000000A01',
        root_id: '01J00000000000000000000R01',
        parent_id: null,
        depth: 1,
        requester_bot_id: '01J00000000000000000000B01',
        assignee_bot_id: '01J00000000000000000000B02',
        mode: 'work',
        status: 'open',
        artifact_count: 1,
      },
    },
    {
      type: 'model.selection.resolved',
      data: {
        selection_id: '01J00000000000000000000S10',
        conversation_id: '01J00000000000000000000C10',
        bot_id: '01J00000000000000000000B01',
        mode_requested: 'cloud',
        profile_id: null,
        resolved_target: 'cloud:anthropic/claude-sonnet-4-5',
        provider_scope: 'cloud',
        reasoning_effort: 'medium',
        decision_source: 'router_fast',
        complexity: 'medium',
        router_latency_ms: 28,
        staged: true,
      },
    },
    {
      type: 'model.profile.changed',
      data: {
        profile_id: '01J00000000000000000000M01',
        scope: 'account',
        bot_id: null,
        owner_user_id: null,
        slug: 'adaptive-neon',
        locked_by_org: false,
        version: 1,
        op: 'created',
      },
    },
    {
      type: 'model.policy.changed',
      data: {
        policy_id: '01J00000000000000000000P01',
        lock_mode: 'cloud_auto_only',
        bot_id: null,
        role_name: null,
        version: 2,
        op: 'upserted',
      },
    },
  ];
  for (const s of samples) {
    const ev = parseHugoEvent({ ...baseEnvelope, ...s });
    assert.equal(ev.type, s.type);
    assert.deepEqual(ev.data, s.data);
  }
});
