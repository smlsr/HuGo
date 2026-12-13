// HUGO Event Stream Load Test (Ticket: VER-LOAD)
// Simulates 5,000 event-stream subscribers with cursor replay (?after=<seq>)
// verifying replay latency and zero dropped/failed streams.
import http from 'k6/http';
import { check, sleep } from 'k6';
import { Rate, Trend } from 'k6/metrics';

const BASE_URL = (__ENV.HUGO_STACK_URL || __ENV.HUGO_BASE_URL || 'https://hugo.localtest.me').replace(/\/+$/, '');
const AUTH_TOKEN = __ENV.HUGO_STACK_TOKEN || __ENV.HUGO_LOAD_TOKEN || '';
const HUGO_VERSION = __ENV.HUGO_VERSION || '0.1.0';
const SUBSCRIBERS = Number(__ENV.HUGO_STREAM_SUBSCRIBERS || 5000);
const DURATION = __ENV.HUGO_LOAD_DURATION || '60s';
const TARGET_CONV_ID = __ENV.HUGO_TARGET_CONVERSATION_ID || '01J0SEED000000000000C0NV01';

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

function authHeaders() {
  const headers = { Accept: 'text/event-stream' };
  if (AUTH_TOKEN) {
    headers['Authorization'] = `Bearer ${AUTH_TOKEN}`;
  }
  return headers;
}

export function subscribeWithReplay() {
  const afterSeq = (__ITER % 10);
  const url = `${BASE_URL}/api/v1/events/stream?conversation_id=${TARGET_CONV_ID}&after=${afterSeq}&limit=50`;
  const res = http.get(url, {
    headers: authHeaders(),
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
