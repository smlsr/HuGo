// HUGO Inference Proxy Streaming Load Test (Ticket: VER-LOAD)
// Drives 300 concurrent streaming completions through /api/v1/inference/chat/completions
// backed by the fake LLM upstream, asserting p95 first-chunk latency < 100ms.
import http from 'k6/http';
import { check, sleep } from 'k6';
import { Rate, Trend } from 'k6/metrics';

const BASE_URL = (__ENV.HUGO_STACK_URL || __ENV.HUGO_BASE_URL || 'https://hugo.localtest.me').replace(/\/+$/, '');
const AUTH_TOKEN = __ENV.HUGO_STACK_TOKEN || __ENV.HUGO_LOAD_TOKEN || '';
const HUGO_VERSION = __ENV.HUGO_VERSION || 'unknown';
const CONCURRENT_STREAMS = Number(__ENV.HUGO_INFERENCE_VUS || 300);
const DURATION = __ENV.HUGO_LOAD_DURATION || '60s';
const MODEL_ID = __ENV.HUGO_INFERENCE_MODEL || 'fake-fast';

const firstChunkLatency = new Trend('inference_first_chunk_ms', true);
const streamDuration = new Trend('inference_stream_duration_ms', true);
const inferenceErrors = new Rate('inference_error_rate');

export const options = {
  scenarios: {
    streaming_completions: {
      executor: 'constant-vus',
      vus: CONCURRENT_STREAMS,
      duration: DURATION,
      exec: 'streamCompletion',
    },
  },
  thresholds: {
    inference_first_chunk_ms: ['p(95)<100'],
    inference_stream_duration_ms: ['p(95)<1500'],
    inference_error_rate: ['rate<0.005'],
    http_req_failed: ['rate<0.005'],
  },
};

function authHeaders() {
  const headers = {
    'Content-Type': 'application/json',
    Accept: 'text/event-stream',
  };
  if (AUTH_TOKEN) {
    headers['Authorization'] = `Bearer ${AUTH_TOKEN}`;
  }
  return headers;
}

export function streamCompletion() {
  const url = `${BASE_URL}/api/v1/inference/chat/completions`;
  const payload = JSON.stringify({
    model: MODEL_ID,
    stream: true,
    messages: [{ role: 'user', content: `load-test-ping-${__VU}-${__ITER}` }],
  });
  const res = http.post(url, payload, {
    headers: authHeaders(),
    timeout: '10s',
    tags: { scenario: 'inference_streaming' },
  });
  firstChunkLatency.add(res.timings.waiting);
  streamDuration.add(res.timings.duration);
  const ok = check(res, {
    'inference status 200': (r) => r.status === 200,
    'inference SSE payload present': (r) => r.body && r.body.indexOf('data:') !== -1,
  });
  inferenceErrors.add(!ok);
  sleep(0.1);
}

export function handleSummary(data) {
  const outDir = __ENV.HUGO_LOAD_RESULTS_DIR || `tests/plan/results/${HUGO_VERSION}/load`;
  const outPath = `${outDir.replace(/\/+$/, '')}/inference.json`;
  const payload = {
    suite: 'inference',
    ticket: 'VER-LOAD',
    version: HUGO_VERSION,
    target_concurrent_streams: CONCURRENT_STREAMS,
    metrics: data.metrics,
  };
  return {
    [outPath]: JSON.stringify(payload, null, 2),
  };
}
