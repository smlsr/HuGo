// HUGO Tunnel Load Test (Ticket: VER-LOAD)
// Drives 200 HTTP forwards/sec against hugo-cloud's real bot endpoint targeting
// the seeded device (01J0SEED000000000000DEV001).
//
// Scope note (see docs/spec/GAP-REPORT.md G-055): the tunnel hub enforces one
// active Ed25519-signed session per device (second connection evicts the first
// with CloseCodeReplaced) and switches to yamux binary framing after ReadyFrame,
// which vanilla k6 cannot speak; seed manifests store only DEV001's public key.
// Concurrent multi-device Ed25519 + yamux tunnel sessions are therefore driven
// by tests/load/harness.go (RunTunnelBenchmark) with freshly generated per-device
// Ed25519 keypairs.
//
// Set HUGO_TUNNEL_WS_PROBE=1 together with HUGO_TUNNEL_SIGNER_URL (a local
// loopback signer endpoint that signs `nonce || device_id || server_name` with
// the linked device's Ed25519 private key and returns `{"signature":"<b64>"}`)
// to also run a strict single-VU hugo.tunnel.v1 WebSocket challenge/auth probe
// that requires `ready` and fails deterministically on `4401` auth rejections.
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
const SIGNER_URL = (__ENV.HUGO_TUNNEL_SIGNER_URL || '').trim();
const HTTP_ENABLED = __ENV.HUGO_TUNNEL_HTTP !== '0';

const forwardLatency = new Trend('tunnel_forward_latency_ms', true);
const forwardErrors = new Rate('tunnel_forward_error_rate');
const wsConnectErrors = new Rate('tunnel_ws_error_rate');

const scenarios = {};

if (HTTP_ENABLED) {
  scenarios.forwards_http = {
    executor: 'constant-arrival-rate',
    rate: FORWARD_RPS,
    timeUnit: '1s',
    duration: DURATION,
    preAllocatedVUs: Math.min(250, Math.max(20, FORWARD_RPS)),
    maxVUs: Math.max(50, FORWARD_RPS * 2),
    exec: 'forwardRequest',
  };
}

if (WS_PROBE_ENABLED) {
  scenarios.device_ws_probe = {
    executor: 'constant-vus',
    vus: 1,
    duration: DURATION,
    exec: 'holdTunnel',
  };
}

const thresholds = {};
if (HTTP_ENABLED) {
  thresholds.tunnel_forward_latency_ms = ['p(95)<250'];
  thresholds.tunnel_forward_error_rate = ['rate<0.005'];
  thresholds.http_req_failed = ['rate<0.005'];
}
if (WS_PROBE_ENABLED) {
  thresholds.tunnel_ws_error_rate = ['rate<0.005'];
}

export const options = {
  scenarios,
  thresholds,
};

function authHeaders(extra) {
  const headers = Object.assign({ 'Content-Type': 'application/json' }, extra || {});
  if (AUTH_TOKEN) {
    headers['Authorization'] = `Bearer ${AUTH_TOKEN}`;
  }
  return headers;
}

function signChallengeLive(nonce, deviceId, serverName) {
  if (!SIGNER_URL) {
    return '';
  }
  const resp = http.post(
    SIGNER_URL,
    JSON.stringify({
      nonce,
      device_id: deviceId,
      server_name: serverName,
    }),
    {
      headers: { 'Content-Type': 'application/json' },
      timeout: '2s',
      tags: { scenario: 'tunnel_ws_signer' },
    },
  );
  if (!resp || resp.status !== 200) {
    return '';
  }
  try {
    const parsed = JSON.parse(resp.body);
    return typeof parsed.signature === 'string' ? parsed.signature : '';
  } catch (_err) {
    return '';
  }
}

export function holdTunnel() {
  let challengeReceived = false;
  let readyReceived = false;
  let closeCode = 0;
  let transportErr = false;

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
        challengeReceived = true;
        const signature = signChallengeLive(
          frame.nonce || '',
          TARGET_DEVICE_ID,
          frame.server_name || '',
        );
        socket.send(JSON.stringify({
          type: 'auth',
          device_id: TARGET_DEVICE_ID,
          signature,
          version: HUGO_VERSION,
          platform: 'hugod',
        }));
      } else if (frame && frame.type === 'ready') {
        readyReceived = true;
        // Close cleanly once hub accepts Ed25519 auth and emits ReadyFrame;
        // subsequent wire bytes are binary yamux frames tested in Go harness.
        socket.close(1000);
      }
    });
    socket.on('close', function (code) {
      closeCode = Number(code) || 0;
    });
    socket.on('error', function () {
      if (!readyReceived) {
        transportErr = true;
      }
    });
    socket.setTimeout(function () {
      socket.close();
    }, 3000);
  });

  // Require real ReadyFrame acceptance and explicitly fail on 4401 auth rejection
  // (never mask auth failure behind HTTP 101 WebSocket upgrade status).
  const ok = check(res, {
    'tunnel ws upgrade 101': (r) => Boolean(r && r.status === 101),
    'tunnel challenge received': () => challengeReceived === true,
    'tunnel auth ready received (not 4401)': () => readyReceived === true && closeCode !== 4401 && !transportErr,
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
  const outDir = __ENV.HUGO_LOAD_RESULTS_DIR || `tests/plan/results/${HUGO_VERSION}/load`;
  const outPath = `${outDir.replace(/\/+$/, '')}/tunnel.json`;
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
