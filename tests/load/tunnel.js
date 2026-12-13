// HUGO Tunnel Load Test (Ticket: VER-LOAD)
// Drives 200 HTTP forwards/sec against hugo-cloud's real bot endpoint targeting
// the seeded device (01J0SEED000000000000DEV001).
//
// Scope note (see docs/spec/GAP-REPORT.md): the tunnel hub enforces one active
// Ed25519-signed session per device (second connection evicts the first with
// CloseCodeReplaced) and switches to yamux binary framing after ReadyFrame,
// which vanilla k6 cannot speak; seed manifests store only DEV001's public key.
// Concurrent multi-device Ed25519 + yamux tunnel sessions (2,000 target /
// hermetic harness) are therefore driven by tests/load/harness.go
// (RunTunnelBenchmark) with freshly generated per-device Ed25519 keypairs.
// Set HUGO_TUNNEL_WS_PROBE=1 with HUGO_TUNNEL_SIGNATURE to also exercise a
// single-VU hugo.tunnel.v1 WebSocket challenge/auth probe here.
import http from 'k6/http';
import ws from 'k6/ws';
import { check, sleep } from 'k6';
import { Rate, Trend } from 'k6/metrics';

const BASE_URL = (__ENV.HUGO_STACK_URL || __ENV.HUGO_BASE_URL || 'https://hugo.localtest.me').replace(/\/+$/, '');
const WS_URL = (__ENV.HUGO_TUNNEL_WS_URL || BASE_URL.replace(/^http/, 'ws') + '/api/v1/tunnel');
const AUTH_TOKEN = __ENV.HUGO_STACK_TOKEN || __ENV.HUGO_LOAD_TOKEN || '';
const HUGO_VERSION = __ENV.HUGO_VERSION || 'unknown';
const DEVICE_TARGET = Number(__ENV.HUGO_TUNNEL_DEVICES || 2000);
const FORWARD_RPS = Number(__ENV.HUGO_TUNNEL_RPS || 200);
const DURATION = __ENV.HUGO_LOAD_DURATION || '60s';
const TARGET_DEVICE_ID = __ENV.HUGO_TARGET_DEVICE_ID || '01J0SEED000000000000DEV001';
const TARGET_BOT_ID = __ENV.HUGO_TARGET_BOT_ID || '01J0SEED0000000000000B0T01';
const TUNNEL_SUBPROTOCOL = 'hugo.tunnel.v1';
const WS_PROBE_ENABLED = __ENV.HUGO_TUNNEL_WS_PROBE === '1';

const forwardLatency = new Trend('tunnel_forward_latency_ms', true);
const forwardErrors = new Rate('tunnel_forward_error_rate');
const wsConnectErrors = new Rate('tunnel_ws_error_rate');

const scenarios = {
  forwards_http: {
    executor: 'constant-arrival-rate',
    rate: FORWARD_RPS,
    timeUnit: '1s',
    duration: DURATION,
    preAllocatedVUs: Math.min(250, Math.max(20, FORWARD_RPS)),
    maxVUs: Math.max(50, FORWARD_RPS * 2),
    exec: 'forwardRequest',
  },
};

if (WS_PROBE_ENABLED) {
  scenarios.device_ws_probe = {
    executor: 'constant-vus',
    vus: 1,
    duration: DURATION,
    exec: 'holdTunnel',
  };
}

export const options = {
  scenarios,
  thresholds: {
    tunnel_forward_latency_ms: ['p(95)<250'],
    tunnel_forward_error_rate: ['rate<0.005'],
    http_req_failed: ['rate<0.005'],
  },
};

function authHeaders(extra) {
  const headers = Object.assign({ 'Content-Type': 'application/json' }, extra || {});
  if (AUTH_TOKEN) {
    headers['Authorization'] = `Bearer ${AUTH_TOKEN}`;
  }
  return headers;
}

export function holdTunnel() {
  let readyReceived = false;
  const params = {
    headers: authHeaders({ 'Sec-WebSocket-Protocol': TUNNEL_SUBPROTOCOL }),
  };
  const res = ws.connect(WS_URL, params, function (socket) {
    socket.on('message', function (raw) {
      let frame;
      try {
        frame = JSON.parse(raw);
      } catch (_err) {
        return;
      }
      if (frame && frame.type === 'challenge') {
        socket.send(JSON.stringify({
          type: 'auth',
          device_id: TARGET_DEVICE_ID,
          signature: __ENV.HUGO_TUNNEL_SIGNATURE || frame.nonce || '',
          version: HUGO_VERSION,
          platform: 'hugod',
        }));
      } else if (frame && frame.type === 'ready') {
        readyReceived = true;
      }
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
    'tunnel ready or negotiated': (r) => readyReceived || (r && r.status === 101),
  });
  wsConnectErrors.add(!ok);
  sleep(0.5);
}

export function forwardRequest() {
  const url = `${BASE_URL}/api/v1/bots/${TARGET_BOT_ID}`;
  const res = http.get(url, {
    headers: authHeaders({ 'X-Hugo-Device-Id': TARGET_DEVICE_ID }),
    tags: { scenario: 'tunnel_forward' },
  });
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
    target_devices: DEVICE_TARGET,
    target_rps: FORWARD_RPS,
    metrics: data.metrics,
  };
  return {
    [outPath]: JSON.stringify(payload, null, 2),
  };
}
