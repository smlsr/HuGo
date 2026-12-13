// HUGO Event Stream Load Test (Ticket: VER-LOAD)
// Simulates 5,000 event-stream subscribers with cursor replay on
// GET /api/v1/runs/{runId}/events?cursor=<seq>&limit=50 verifying replay
// latency and zero dropped/failed streams.
import http from 'k6/http';
import { check, sleep } from 'k6';
import { Rate, Trend } from 'k6/metrics';

const BASE_URL = (__ENV.HUGO_STACK_URL || __ENV.HUGO_BASE_URL || 'https://hugo.localtest.me').replace(/\/+$/, '');
const AUTH_TOKEN = __ENV.HUGO_STACK_TOKEN || __ENV.HUGO_LOAD_TOKEN || '';
const HUGO_VERSION = __ENV.HUGO_VERSION || 'unknown';
const SUBSCRIBERS = Number(__ENV.HUGO_STREAM_SUBSCRIBERS || 5000);
const DURATION = __ENV.HUGO_LOAD_DURATION || '60s';
// Only terminal (status: done) runs replay directly from the cloud event log;
// active runs require a live tunnel and return 503 bot_offline when offline.
const SEEDED_TERMINAL_RUNS = [
  '01J0SEED000000000000RVN001',
  '01J0SEED000000000000RVN002',
  '01J0SEED000000000000RVN003',
  '01J0SEED000000000000RVN004',
];
const OVERRIDE_RUN_ID = __ENV.HUGO_TARGET_RUN_ID || '';

const replayLatency = new Trend('stream_replay_latency_ms', true);
const streamErrors = new Rate('stream_error_rate');

export const options = {
  scenarios: {
    subscribers_replay: {
      executor: 'constant-vus',
      vus: SUBSCRIBERS,
      duration: DURATION,
      exec: 'subscribeWithReplay',
    },
  },
  thresholds: {
    stream_replay_latency_ms: ['p(95)<250'],
    stream_error_rate: ['rate<0.005'],
    http_req_failed: ['rate<0.005'],
  },
};

function authHeaders(cursor) {
  const headers = {
    Accept: 'text/event-stream',
    'Last-Event-ID': String(cursor),
  };
  if (AUTH_TOKEN) {
    headers['Authorization'] = `Bearer ${AUTH_TOKEN}`;
  }
  return headers;
}

export function subscribeWithReplay() {
  const cursor = (__ITER % 10);
  const runId = OVERRIDE_RUN_ID || SEEDED_TERMINAL_RUNS[(__VU + __ITER) % SEEDED_TERMINAL_RUNS.length];
  const url = `${BASE_URL}/api/v1/runs/${runId}/events?cursor=${cursor}&limit=50`;
  const res = http.get(url, {
    headers: authHeaders(cursor),
    timeout: '5s',
    tags: { scenario: 'event_stream_replay' },
  });
  replayLatency.add(res.timings.waiting);
  const ok = check(res, {
    'stream status 200': (r) => r.status === 200,
    'stream body non-empty': (r) => r.body && r.body.length > 0,
  });
  streamErrors.add(!ok);
  sleep(0.25);
}

export function handleSummary(data) {
  const outPath = `${__ENV.HUGO_LOAD_RESULTS_DIR || `tests/plan/results/${HUGO_VERSION}/load`}/stream.json`;
  const payload = {
    suite: 'stream',
    ticket: 'VER-LOAD',
    version: HUGO_VERSION,
    target_subscribers: SUBSCRIBERS,
    metrics: data.metrics,
  };
  return {
    [outPath]: JSON.stringify(payload, null, 2),
  };
}
