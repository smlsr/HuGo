import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { describe, expect, it, vi } from 'vitest';
import {
  ExtensionConnection,
  InMemoryExtensionStorage,
  MemoryOriginPermissionManager,
  UnavailableNativeMessagingTransport,
  writeCloudBaseUrl,
  writePairedDevice,
} from '../../core/index.ts';
import { ExtensionApiClient } from '../../send/client.ts';
import {
  ExtensionTeachClient,
  ExtensionTeachRecorder,
  TEACH_EVENT_KINDS,
  TEACH_MAX_DURATION_MS,
  buildTargetDescriptor,
  normalizeEventsToReplay,
  redactTeachEvent,
  redactTeachUrl,
  sanitizeTeachStartUrl,
  serializeEventsJsonl,
  toCloudStopEvents,
  type TeachRecorderEvent,
} from '../teach.ts';
import type { ExtrasLogEntry } from '../logging.ts';

const ALLOWED_GO_EVENT_KEYS = new Set([
  'at',
  'kind',
  'url',
  'target',
  'value',
  'key',
  'sensitive',
  'frame',
  'note',
  'x',
  'y',
]);

const ALLOWED_GO_TARGET_KEYS = new Set([
  'role',
  'name',
  'text',
  'test_id',
  'css',
  'ancestors',
  'label',
]);

describe('EXT-EXTRAS teach recorder and compiler schema parity', () => {
  it('AC1: fixture CRM demo recorded in extension matches Go recorder.Event schema and compiles identically to bot recorder golden replay.yaml', () => {
    const crmUrl = 'https://hugo.localtest.me/fake/sites/crm';
    const leadsUrl = 'https://hugo.localtest.me/fake/sites/crm/leads';
    let currentUrl = crmUrl;

    document.body.innerHTML = `
      <nav aria-label="CRM navigation">
        <a id="nav-leads" data-testid="nav-leads" href="${leadsUrl}">Leads</a>
      </nav>
      <main aria-label="Leads workspace">
        <label for="date-range">Date range</label>
        <input id="date-range" data-testid="crm-date-range" type="text" />
        <label for="api-pass">API Password</label>
        <input id="api-pass" type="password" autocomplete="current-password" />
        <button id="export-btn" data-testid="crm-export-btn" type="button">Export</button>
      </main>
    `;

    let tick = Date.parse('2026-12-12T10:00:00.000Z');
    const advance = (ms: number) => {
      tick += ms;
    };

    const logs: ExtrasLogEntry[] = [];
    const recorder = new ExtensionTeachRecorder({
      document,
      getUrl: () => currentUrl,
      now: () => new Date(tick),
      accountId: 'acct_acme',
      botId: 'bot_atlas',
      logger: (entry) => logs.push(entry),
    });

    expect(recorder.start()).toEqual({ ok: true });

    // Step 1: Click Leads + accidental bounce click 80ms later.
    const leadsLink = document.getElementById('nav-leads')!;
    advance(4000);
    leadsLink.dispatchEvent(new MouseEvent('click', { bubbles: true }));
    advance(80);
    leadsLink.dispatchEvent(new MouseEvent('click', { bubbles: true }));

    // Navigate to /leads.
    advance(920);
    currentUrl = leadsUrl;
    expect(recorder.recordNavigate(leadsUrl)).toBe(true);

    // Narration note.
    advance(1000);
    expect(recorder.addNote('Filter leads by the date range before exporting.')).toBe(true);

    // Focus click + incremental inputs on Date range.
    const dateInput = document.getElementById('date-range') as HTMLInputElement;
    advance(1000);
    dateInput.dispatchEvent(new MouseEvent('click', { bubbles: true }));
    advance(200);
    dateInput.value = '2026-01';
    dateInput.dispatchEvent(new Event('input', { bubbles: true }));
    advance(800);
    dateInput.value = '2026-01-01 to 2026-01-31';
    dateInput.dispatchEvent(new Event('input', { bubbles: true }));

    // Password typing must NEVER record value!
    const passInput = document.getElementById('api-pass') as HTMLInputElement;
    advance(500);
    passInput.value = 'SuperSecretPassword!99';
    passInput.dispatchEvent(new Event('input', { bubbles: true }));

    // Protected Input mode must suppress recording completely.
    recorder.setProtectedMode(true);
    advance(500);
    dateInput.value = 'protected-secret-value';
    dateInput.dispatchEvent(new Event('input', { bubbles: true }));
    recorder.setProtectedMode(false);

    // Step 3: Click Export button + download.
    const exportBtn = document.getElementById('export-btn')!;
    advance(1000);
    exportBtn.dispatchEvent(new MouseEvent('click', { bubbles: true }));
    advance(1000);
    expect(recorder.recordDownload('leads-2026-01.csv')).toBe(true);

    const events = recorder.stop('completed');
    const jsonl = serializeEventsJsonl(events);

    // 1. Zero secret leakage in JSONL or logs.
    expect(jsonl).not.toContain('SuperSecretPassword!99');
    expect(jsonl).not.toContain('protected-secret-value');
    expect(JSON.stringify(logs)).not.toContain('SuperSecretPassword!99');

    // 2. Every JSONL line conforms strictly to Go `internal/teach/recorder.Event` schema.
    const parsedLines = jsonl
      .trim()
      .split('\n')
      .map((line) => JSON.parse(line) as TeachRecorderEvent);
    expect(parsedLines.length).toBeGreaterThanOrEqual(8);

    for (const ev of parsedLines) {
      expect(typeof ev.at).toBe('string');
      expect(Number.isNaN(Date.parse(ev.at))).toBe(false);
      expect(TEACH_EVENT_KINDS).toContain(ev.kind);
      for (const key of Object.keys(ev)) {
        expect(ALLOWED_GO_EVENT_KEYS.has(key)).toBe(true);
      }
      if (ev.target) {
        expect(typeof ev.target.role).toBe('string');
        expect(typeof ev.target.name).toBe('string');
        for (const tKey of Object.keys(ev.target)) {
          expect(ALLOWED_GO_TARGET_KEYS.has(tKey)).toBe(true);
        }
      }
      if (ev.sensitive) {
        expect(ev.value).toBeUndefined();
      }
    }

    // 3. Compiled replay.yaml equals the exact Go bot-recorder golden file byte-for-byte!
    const { yaml: actualReplayYaml } = normalizeEventsToReplay(parsedLines);
    const goldenPath = resolve(
      process.cwd(),
      '../../internal/teach/compile/testdata/crm_leads.replay.golden.yaml',
    );
    const goldenYaml = readFileSync(goldenPath, 'utf8');
    expect(actualReplayYaml).toBe(goldenYaml);
  });

  it('refuses blocked sites, redacts URL credentials/tokens, and enforces 10-minute hard cap', () => {
    vi.useFakeTimers();
    try {
      const blockedRecorder = new ExtensionTeachRecorder({
        document,
        getUrl: () => 'https://secure.chase.com/web/auth/dashboard',
      });
      const blockedResult = blockedRecorder.start();
      expect(blockedResult.ok).toBe(false);
      if (!blockedResult.ok) {
        expect(blockedResult.reason).toBe('blocked_site');
      }

      expect(
        redactTeachUrl('https://alice:hunter2@app.acme.test/leads?token=tok_secret&stage=open'),
      ).toBe('https://[REDACTED]@app.acme.test/leads?token=[REDACTED]&stage=open');

      const onTimeout = vi.fn();
      const timedRecorder = new ExtensionTeachRecorder({
        document,
        getUrl: () => 'https://hugo.localtest.me/fake/sites/crm',
        maxDurationMs: TEACH_MAX_DURATION_MS + 60_000, // Clamped to 10 min
        onTimeout,
      });
      expect(timedRecorder.start()).toEqual({ ok: true });
      vi.advanceTimersByTime(TEACH_MAX_DURATION_MS + 10);
      expect(onTimeout).toHaveBeenCalledTimes(1);
      expect(timedRecorder.getStatus()).toBe('stopped');
    } finally {
      vi.useRealTimers();
    }
  });

  it('AC3: start -> stop/compile -> save draft -> run saved skill by name sends target_mode=extension and Idempotency-Key', async () => {
    const storage = new InMemoryExtensionStorage();
    await writeCloudBaseUrl(storage, 'https://hugo.localtest.me');
    await writePairedDevice(storage, {
      device_id: 'dev_ext_1',
      account_id: 'acct_acme',
      token_type: 'Bearer',
      credential: 'tok_ext_1',
      cloud_base_url: 'https://hugo.localtest.me',
      expires_at: '2099-01-01T00:00:00Z',
      linked_at: '2026-12-12T00:00:00Z',
    });

    const requests: Array<{ method: string; url: string; headers: Record<string, string>; body?: unknown }> = [];
    const fakeFetch: typeof fetch = async (input, init) => {
      const url = typeof input === 'string' ? input : input.toString();
      const method = init?.method ?? 'GET';
      const headers = Object.fromEntries(new Headers(init?.headers).entries());
      const body = typeof init?.body === 'string' ? JSON.parse(init.body) : undefined;
      requests.push({ method, url, headers, body });

      if (url.endsWith('/teach/sessions') && method === 'POST') {
        return new Response(
          JSON.stringify({
            id: 'tch_01',
            bot_id: 'bot_atlas',
            goal: 'Export CRM leads',
            status: 'recording',
            target_mode: 'extension',
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.endsWith('/teach/sessions/tch_01/stop') && method === 'POST') {
        return new Response(
          JSON.stringify({
            id: 'tch_01',
            bot_id: 'bot_atlas',
            status: 'drafted',
            draft: {
              name: 'export-crm-leads',
              description: 'Export CRM leads filtered by date range.',
              steps_count: 3,
              replay_yaml: 'version: 1\nstart_url: https://hugo.localtest.me/fake/sites/crm\nsteps: []\n',
            },
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.endsWith('/teach/sessions/tch_01/save') && method === 'POST') {
        return new Response(
          JSON.stringify({
            id: 'tch_01',
            bot_id: 'bot_atlas',
            status: 'saved',
            skill_id: 'skl_crm_01',
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.endsWith('/bots/bot_atlas/conversations') && method === 'POST') {
        return new Response(
          JSON.stringify({ id: 'conv_skill_1', bot_id: 'bot_atlas', title: 'Run export-crm-leads' }),
          { status: 201, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.endsWith('/conversations/conv_skill_1/messages') && method === 'POST') {
        return new Response(
          JSON.stringify({ id: 'msg_skill_1', role: 'user', content: 'Run skill "export-crm-leads"' }),
          { status: 201, headers: { 'Content-Type': 'application/json', 'X-Hugo-Message-Id': 'msg_skill_1', 'X-Hugo-Run-Id': 'run_skill_1' } },
        );
      }
      return new Response('not found', { status: 404 });
    };

    const permissions = new MemoryOriginPermissionManager({ initiallyGranted: ['https://hugo.localtest.me'] });
    const nativeTransport = new UnavailableNativeMessagingTransport();
    const connection = new ExtensionConnection({
      storage,
      permissions,
      fetchFn: fakeFetch,
      nativeTransport,
    });
    const api = new ExtensionApiClient({
      storage,
      connection,
      permissions,
      fetchFn: fakeFetch,
      nativeTransport,
    });
    const client = new ExtensionTeachClient({ api });

    const started = await client.startSession({
      botId: 'bot_atlas',
      goal: 'Export CRM leads',
      startUrl: 'https://hugo.localtest.me/fake/sites/crm',
      accountId: 'acct_acme',
    });
    expect(started.status).toBe('recording');
    expect(started.target_mode).toBe('extension');

    const stopped = await client.stopSession({
      sessionId: started.id!,
      events: [
        {
          at: '2026-12-12T10:00:00.000Z',
          kind: 'click',
          url: 'https://hugo.localtest.me/fake/sites/crm',
          target: { role: 'link', name: 'Leads', test_id: 'nav-leads', css: '#nav-leads' },
        },
      ],
      accountId: 'acct_acme',
      botId: 'bot_atlas',
    });
    expect(stopped.status).toBe('drafted');
    expect(stopped.draft?.name).toBe('export-crm-leads');

    const saved = await client.saveDraft({
      sessionId: started.id!,
      name: stopped.draft!.name!,
      replayYaml: stopped.draft?.replay_yaml,
      accountId: 'acct_acme',
      botId: 'bot_atlas',
    });
    expect(saved.status).toBe('saved');
    expect(saved.skill_id).toBe('skl_crm_01');

    const run = await client.runSavedSkill({
      botId: 'bot_atlas',
      skillName: 'export-crm-leads',
      accountId: 'acct_acme',
    });
    expect(run.conversationId).toBe('conv_skill_1');
    expect(run.messageId).toBe('msg_skill_1');

    // Every mutating call includes Idempotency-Key and target_mode: 'extension'.
    const postReqs = requests.filter((r) => r.method === 'POST');
    expect(postReqs.length).toBe(5);
    for (const r of postReqs) {
      expect(r.headers['idempotency-key']).toBeTruthy();
    }
    expect((postReqs[0].body as Record<string, unknown>).target_mode).toBe('extension');
  });

  it('Bugbot R1c regressions (#30, #31, #32): protectedMode suppresses clicks & taints elements via WeakSet, editable controls never leak textContent into target.name/text, and start_url strips credentials without [REDACTED]@', () => {
    // #32: sanitizeTeachStartUrl strips embedded userinfo completely (never emitting [REDACTED]@)
    expect(
      sanitizeTeachStartUrl('https://alice:hunter2@app.acme.test/leads?token=abc&ok=1#frag'),
    ).toBe('https://app.acme.test/leads?token=[REDACTED]&ok=1');

    // #31: textarea / contenteditable / role=textbox never fall back to textContent for target.name or target.text
    document.body.innerHTML = `
      <textarea id="ta-note">typed secret textarea content</textarea>
      <div id="ce-box" role="textbox" contenteditable="true">typed contenteditable secret</div>
      <input id="protected-field" type="text" />
      <button id="protected-btn" type="button">Protected Submit</button>
    `;
    const ta = document.getElementById('ta-note')!;
    const ce = document.getElementById('ce-box') as HTMLElement;
    Object.defineProperty(ce, 'isContentEditable', { value: true });
    const taTarget = buildTargetDescriptor(ta, document);
    expect(taTarget.name).not.toContain('typed secret');
    expect(taTarget.text).toBeUndefined();
    const ceTarget = buildTargetDescriptor(ce, document);
    expect(ceTarget.name).not.toContain('typed contenteditable');
    expect(ceTarget.text).toBeUndefined();

    const redactedEv = redactTeachEvent({
      at: '2026-12-12T10:00:00Z',
      kind: 'input',
      sensitive: true,
      target: {
        role: 'textbox',
        name: 'my-secret-value',
        text: 'my-secret-value',
      },
      value: 'my-secret-value',
    });
    expect(redactedEv.value).toBeUndefined();
    expect(redactedEv.target?.text).toBeUndefined();
    expect(redactedEv.target?.name).toBe('');

    // #30: protectedMode suppresses onClick AND taints touched element so subsequent edits after exiting protectedMode remain redacted
    const recorder = new ExtensionTeachRecorder({
      document,
      getUrl: () => 'https://hugo.localtest.me/fake/sites/crm',
    });
    expect(recorder.start()).toEqual({ ok: true });

    const field = document.getElementById('protected-field') as HTMLInputElement;
    const btn = document.getElementById('protected-btn')!;

    recorder.setProtectedMode(true);
    btn.dispatchEvent(new MouseEvent('click', { bubbles: true }));
    field.dispatchEvent(new FocusEvent('focusin', { bubbles: true }));
    field.value = 'secret-during-protected';
    field.dispatchEvent(new Event('input', { bubbles: true }));
    recorder.setProtectedMode(false);

    // Editing the same field after exiting protected mode stays sensitive & redacted
    field.value = 'secret-after-protected';
    field.dispatchEvent(new Event('input', { bubbles: true }));

    const events = recorder.stop('completed');
    const jsonl = serializeEventsJsonl(events);
    expect(events.some((e) => e.kind === 'click')).toBe(false);
    expect(jsonl).not.toContain('secret-during-protected');
    expect(jsonl).not.toContain('secret-after-protected');
    expect(events.some((e) => e.kind === 'input' && e.sensitive === true)).toBe(true);
  });

  it('Bugbot R2 regression (#7): scrubs/clamps meta.aria_label & meta.placeholder on sensitive fields and preserves safe target.name across re-redaction without meta', () => {
    const longAria = `Account Password Bearer sk-123456789012345678901234 ${'x'.repeat(400)}`;
    const firstPass = redactTeachEvent(
      {
        at: '2026-12-13T00:00:00Z',
        kind: 'input',
        target: {
          role: 'textbox',
          name: 'hunter2-secret',
        },
        value: 'hunter2-secret',
      },
      {
        input_type: 'password',
        aria_label: longAria,
      },
    );
    expect(firstPass.sensitive).toBe(true);
    expect(firstPass.value).toBeUndefined();
    expect(firstPass.target?.name).toContain('Account Password');
    expect(firstPass.target?.name).not.toContain('sk-123456789012345678901234');
    expect(firstPass.target?.name).not.toContain('hunter2-secret');
    expect(firstPass.target?.name.length).toBeLessThanOrEqual(256);

    // Re-invoking redactTeachEvent without meta (via serializeEventsJsonl & toCloudStopEvents)
    // must preserve the already-safe target.name instead of wiping it to ''.
    const jsonl = serializeEventsJsonl([firstPass]);
    const parsedLine = JSON.parse(jsonl.trim()) as { target?: { name?: string } };
    expect(parsedLine.target?.name).toBe(firstPass.target?.name);

    const stopEvents = toCloudStopEvents([firstPass]);
    expect(stopEvents[0]?.target).toBe(firstPass.target?.name);
  });
});
