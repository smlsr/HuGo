// HUGO Tunnel Load Test (Ticket: VER-LOAD)
// Simulates 2,000 WebSocket-connected hugod devices and 200 HTTP forwards/sec
// through hugo-cloud's tunnel hub and forwarder, enforcing NFR thresholds.
import http from 'k6/http';
import ws from 'k6/ws';
import { check, sleep } from 'k6';
import { Rate, Trend } from 'k6/metrics';

const BASE_URL = (__ENV.HUGO_STACK_URL || __ENV.HUGO_BASE_URL || 'https://hugo.localtest.me').replace(/\/+$/, '');
const WS_URL = (__ENV.HUGO_TUNNEL_WS_URL || BASE_URL.replace(/^http/, 'ws') + '/api/v1/tunnel');
const AUTH_TOKEN = __ENV.HUGO_STACK_TOKEN || __ENV.HUGO_LOAD_TOKEN || '';
const HUGO_VERSION = __ENV.HUGO_VERSION || '0.1.0';
const DEVICE_VUS = Number(__ENV.HUGO_TUNNEL_DEVICES || 2000);
const FORWARD_RPS = Number(__ENV.HUGO_TUNNEL_RPS || 200);
const DURATION = __ENV.HUGO_LOAD_DURATION || '60s';
const TARGET_DEVICE_ID = __ENV.HUGO_TARGET_DEVICE_ID || '01J0SEED0000000000000DEV01';

const forwardLatency = new Trend('tunnel_forward_latency_ms', true);
const forwardErrors = new Rate('tunnel_forward_error_rate');
const wsConnectErrors = new Rate('tunnel_ws_error_rate');

export const options = {
  scenarios: {
    devices_ws: {
      executor: 'constant-vus',
      vus: DEVICE_VUS,
      duration: DURATION,
      exec: 'holdTunnel',
    },
    forwards_http: {
      executor: 'constant-arrival-rate',
      rate: FORWARD_RPS,
      timeUnit: '1s',
      duration: DURATION,
      preAllocatedVUs: Math.min(250, Math.max(20, FORWARD_RPS)),
      maxVUs: Math.max(50, FORWARD_RPS * 2),
      exec: 'forwardRequest',
    },
  },
  thresholds: {
    tunnel_forward_latency_ms: ['p(95)<250'],
    tunnel_forward_error_rate: ['rate<0.005'],
    tunnel_ws_error_rate: ['rate<0.005'],
    http_req_failed: ['rate<0.005'],
  },
};

function authHeaders() {
  const headers = { 'Content-Type': 'application/json' };
  if (AUTH_TOKEN) {
    headers['Authorization'] = `Bearer ${AUTH_TOKEN}`;
  }
  return headers;
}

export function holdTunnel() {
  const params = { headers: authHeaders() };
  const res = ws.connect(WS_URL, params, function (socket) {
    socket.on('open', function () {
      socket.send(JSON.stringify({ type: 'ping', vu: __VU, ts: Date.now() }));
    });
    socket.on('error', function () {
      wsConnectErrors.add(true);
    });
    socket.setTimeout(function () {
      socket.close();
    }, 5000);
  });
  const ok = check(res, {
    'tunnel ws handshake ok': (r) => r && (r.status === 101 || r.status === 200),
  });
  wsConnectErrors.add(!ok);
  sleep(0.5);
}

export function forwardRequest() {
  const url = `${BASE_URL}/api/v1/devices/${TARGET_DEVICE_ID}/bots`;
  const res = http.get(url, { headers: authHeaders(), tags: { scenario: 'tunnel_forward' } });
  forwardLatency.add(res.timings.duration);
  const ok = check(res, {
    'forward status 200': (r) => r.status === 200,
  });
  forwardErrors.add(!ok);
}

export function handleSummary(data) {
  const outPath = `${__ENV.HUGO_LOAD_RESULTS_DIR || `tests/plan/results/${HUGO_VERSION}/load`}/tunnel.json`;
  const payload = {
    suite: 'tunnel',
    ticket: 'VER-LOAD',
    version: HUGO_VERSION,
    target_devices: DEVICE_VUS,
    target_rps: FORWARD_RPS,
    metrics: data.metrics,
  };
  return {
    [outPath]: JSON.stringify(payload, null, 2),
  };
}
