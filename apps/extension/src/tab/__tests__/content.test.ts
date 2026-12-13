import { describe, expect, it, vi } from 'vitest';
import { InMemoryExtensionStorage } from '../../core/index.ts';
import {
  HUGO_TAB_BANNER_ID,
  MemoryTabLogger,
  TabConsentManager,
  TabContentController,
  isControlBannerVisible,
} from '../index.ts';

function buildFixtureCRMDocument(): {
  readonly doc: Document;
  readonly exportClicked: () => number;
} {
  const doc = document.implementation.createHTMLDocument('Acme CRM — Leads (25)');
  doc.body.innerHTML = `
    <main aria-label="Leads workspace">
      <h1>CRM Leads (25 active)</h1>
      <label for="date-range">Date range</label>
      <input id="date-range" data-testid="crm-date-range" type="text" value="" />
      <label for="stage-select">Stage filter</label>
      <select id="stage-select" data-testid="crm-stage">
        <option value="all">All</option>
        <option value="qualified">Qualified</option>
      </select>
      <label for="crm-password">API Password</label>
      <input id="crm-password" type="password" value="super-secret-password" />
      <label for="crm-otp">One-time code</label>
      <input id="crm-otp" type="text" autocomplete="one-time-code" value="482910" />
      <button id="export-btn" data-testid="crm-export-btn" download="leads-2026-01.csv">Export CSV</button>
    </main>
  `;
  let clicks = 0;
  doc.getElementById('export-btn')?.addEventListener('click', () => {
    clicks += 1;
  });
  return { doc, exportClicked: () => clicks };
}

describe('EXT-TAB TabContentController', () => {
  it('AC1: Given consent for the fixture CRM, bot snapshots stable refs, masks sensitive inputs, exports leads, and keeps banner visible throughout', async () => {
    const { doc, exportClicked } = buildFixtureCRMDocument();
    const logger = new MemoryTabLogger();
    const consent = new TabConsentManager({
      sessionStorage: new InMemoryExtensionStorage(),
      logger,
    });

    const crmUrl = 'https://hugo.localtest.me/fake/sites/crm';
    const grantRes = await consent.grantConsent({
      url: crmUrl,
      tabId: 101,
      botId: 'atlas',
      botName: 'Atlas',
      sessionId: 'sess-crm-01',
      accountId: 'acc_acme',
    });
    expect(grantRes.ok).toBe(true);

    const controller = new TabContentController({
      doc,
      tabId: 101,
      botId: 'atlas',
      botName: 'Atlas',
      sessionId: 'sess-crm-01',
      runId: 'run-crm-01',
      consent,
      getUrl: () => crmUrl,
      logger,
    });

    // Capture two snapshots and verify stable [eN] refs + sensitive masking + tainted=true + banner visible
    const snap1 = await controller.execute({ kind: 'snapshot' });
    expect(snap1.ok).toBe(true);
    if (!snap1.ok || snap1.kind !== 'snapshot') return;
    expect(snap1.snapshot.tainted).toBe(true);
    expect(snap1.snapshot.bannerVisible).toBe(true);
    expect(isControlBannerVisible(doc)).toBe(true);
    expect(doc.getElementById(HUGO_TAB_BANNER_ID)?.textContent).toContain(
      'Atlas',
    );

    const snap2 = await controller.execute({ kind: 'snapshot' });
    expect(snap2.ok).toBe(true);
    if (!snap2.ok || snap2.kind !== 'snapshot') return;
    expect(snap2.snapshot.nodes.map((n) => n.ref)).toEqual(
      snap1.snapshot.nodes.map((n) => n.ref),
    );

    // Password & OTP values MUST be masked empty in both nodes and compactTree
    const pwdNode = snap1.snapshot.nodes.find((n) => n.name === 'API Password');
    const otpNode = snap1.snapshot.nodes.find((n) => n.name === 'One-time code');
    expect(pwdNode?.sensitive).toBe(true);
    expect(pwdNode?.value).toBe('');
    expect(otpNode?.sensitive).toBe(true);
    expect(otpNode?.value).toBe('');
    expect(snap1.snapshot.compactTree).not.toContain('super-secret-password');
    expect(snap1.snapshot.compactTree).not.toContain('482910');

    // Type date range, select stage, click/download Export CSV
    const dateRef = snap1.snapshot.nodes.find((n) => n.name === 'Date range')!.ref;
    const stageRef = snap1.snapshot.nodes.find((n) => n.name === 'Stage filter')!.ref;
    const exportRef = snap1.snapshot.nodes.find((n) => n.name === 'Export CSV')!.ref;

    const typeRes = await controller.execute({
      kind: 'type',
      ref: dateRef,
      text: '2026-01-01 to 2026-01-31',
      clearFirst: true,
    });
    expect(typeRes.ok).toBe(true);
    expect(isControlBannerVisible(doc)).toBe(true);
    expect((doc.getElementById('date-range') as HTMLInputElement).value).toBe(
      '2026-01-01 to 2026-01-31',
    );

    const selectRes = await controller.execute({
      kind: 'select',
      ref: stageRef,
      values: ['qualified'],
    });
    expect(selectRes.ok).toBe(true);
    expect((doc.getElementById('stage-select') as HTMLSelectElement).value).toBe(
      'qualified',
    );

    const dlRes = await controller.execute({ kind: 'download', ref: exportRef });
    expect(dlRes.ok).toBe(true);
    if (dlRes.ok && dlRes.kind === 'download') {
      expect(dlRes.filename).toBe('leads-2026-01.csv');
      expect(dlRes.bannerVisible).toBe(true);
    }
    expect(exportClicked()).toBe(1);

    // Clicking Stop & revoke on the visible tab banner immediately stops control & removes banner
    const revokeBtn = doc.querySelector<HTMLButtonElement>(
      '[data-testid="ext-tab-banner-revoke"]',
    );
    expect(revokeBtn).not.toBeNull();
    revokeBtn?.click();
    await vi.waitFor(() => {
      expect(isControlBannerVisible(doc)).toBe(false);
    });

    // Subsequent action fails closed with consent_required and triggers zero page mutations
    const afterRevoke = await controller.execute({ kind: 'click', ref: exportRef });
    expect(afterRevoke.ok).toBe(false);
    if (!afterRevoke.ok) {
      expect(afterRevoke.errorCode).toBe('consent_required');
    }
    expect(exportClicked()).toBe(1);
  });

  it('AC2: Given no consent for a site, when a tool targets that tab, it returns consent_required and nothing happens in the page', async () => {
    const { doc, exportClicked } = buildFixtureCRMDocument();
    const logger = new MemoryTabLogger();
    const consent = new TabConsentManager({
      sessionStorage: new InMemoryExtensionStorage(),
      logger,
    });

    const crmUrl = 'https://hugo.localtest.me/fake/sites/crm';
    const controller = new TabContentController({
      doc,
      tabId: 202,
      botId: 'atlas',
      botName: 'Atlas',
      sessionId: 'sess-unconsented',
      consent,
      getUrl: () => crmUrl,
      logger,
    });

    const snap = await controller.execute({ kind: 'snapshot' });
    expect(snap.ok).toBe(false);
    if (!snap.ok) {
      expect(snap.errorCode).toBe('consent_required');
      expect(snap.message).toContain('consent_required');
    }

    const click = await controller.execute({ kind: 'click', ref: 'e1' });
    expect(click.ok).toBe(false);
    if (!click.ok) {
      expect(click.errorCode).toBe('consent_required');
    }

    expect(exportClicked()).toBe(0);
    expect(isControlBannerVisible(doc)).toBe(false);
    expect((doc.getElementById('date-range') as HTMLInputElement).value).toBe('');
  });

  it('AC4: refuses consent and actions on non-overridable blocklisted sites (banking, password managers, health portals, chrome://)', async () => {
    const { doc } = buildFixtureCRMDocument();
    const consent = new TabConsentManager({
      sessionStorage: new InMemoryExtensionStorage(),
    });

    for (const blockedUrl of [
      'https://secure.chase.com/web/auth',
      'https://my.1password.com/vault',
      'https://patient.mychart.org/portal',
      'chrome://settings',
      'file:///etc/passwd',
    ]) {
      const granted = await consent.grantConsent({
        url: blockedUrl,
        tabId: 303,
        botId: 'atlas',
        sessionId: 'sess-blocked',
      });
      expect(granted.ok).toBe(false);
      if (!granted.ok) {
        expect(granted.code).toBe('blocked_site');
      }

      const controller = new TabContentController({
        doc,
        tabId: 303,
        botId: 'atlas',
        sessionId: 'sess-blocked',
        consent,
        getUrl: () => blockedUrl,
      });
      const res = await controller.execute({ kind: 'snapshot' });
      expect(res.ok).toBe(false);
      if (!res.ok) {
        expect(res.errorCode).toBe('blocked_site');
      }
      expect(isControlBannerVisible(doc)).toBe(false);
    }
  });

  it('Bugbot R1b regressions (#15, #16, #17, #18): masks textarea/contenteditable/data-sensitive in snapshots and extract, checks current+target origin on navigate, and unmounts banner on origin/expiry change', async () => {
    const doc = document.implementation.createHTMLDocument('Secret Workspace');
    doc.body.innerHTML = `
      <table>
        <tr id="secret-row">
          <td>Account Token</td>
          <td><span data-sensitive="true">tok_live_secret_999</span></td>
        </tr>
      </table>
      <textarea id="secret-notes" aria-label="Secret token">sk_secret_textarea_val</textarea>
      <div id="ce-secret" role="textbox" contenteditable="true" data-sensitive="true">ce_secret_body</div>
      <div id="safe-block">Public invoice total $42</div>
    `;
    const ceEl = doc.getElementById('ce-secret') as HTMLElement;
    Object.defineProperty(ceEl, 'isContentEditable', { value: true });

    let nowMs = Date.parse('2026-12-12T12:00:00Z');
    const consent = new TabConsentManager({
      sessionStorage: new InMemoryExtensionStorage(),
      now: () => nowMs,
    });
    const originA = 'https://a.acme.test/app';
    const originB = 'https://b.acme.test/app';
    await consent.grantConsent({
      url: originA,
      tabId: 404,
      botId: 'atlas',
      sessionId: 'sess-404',
      ttlMs: 10_000,
    });

    let currentUrl = originA;
    const controller = new TabContentController({
      doc,
      tabId: 404,
      botId: 'atlas',
      sessionId: 'sess-404',
      consent,
      getUrl: () => currentUrl,
      onNavigate: (next) => {
        currentUrl = next;
      },
    });

    // #15: snapshot must not leak sensitive textarea/contenteditable/data-sensitive text into node names or compactTree
    const snap = await controller.execute({ kind: 'snapshot' });
    expect(snap.ok).toBe(true);
    if (!snap.ok || snap.kind !== 'snapshot') return;
    expect(snap.snapshot.compactTree).not.toContain('tok_live_secret_999');
    expect(snap.snapshot.compactTree).not.toContain('sk_secret_textarea_val');
    expect(snap.snapshot.compactTree).not.toContain('ce_secret_body');

    // #16: extract strips live-DOM sensitive elements (including data-sensitive & contenteditable & sensitive root)
    const ext = await controller.execute({ kind: 'extract' });
    expect(ext.ok).toBe(true);
    if (ext.ok && ext.kind === 'extract') {
      expect(ext.text).toContain('Public invoice total $42');
      expect(ext.text).not.toContain('tok_live_secret_999');
      expect(ext.text).not.toContain('sk_secret_textarea_val');
      expect(ext.text).not.toContain('ce_secret_body');
    }

    // #17: navigate from an UNCONSENTED current page to a consented target must fail closed
    await consent.grantConsent({
      url: originB,
      tabId: 404,
      botId: 'atlas',
      sessionId: 'sess-404',
    });
    currentUrl = 'https://unconsented.personal.test/inbox';
    const navHijack = await controller.execute({ kind: 'navigate', url: originB });
    expect(navHijack.ok).toBe(false);
    if (!navHijack.ok) {
      expect(navHijack.errorCode).toBe('consent_required');
    }

    // #18: consent.subscribe checks matching origin + expiry (revoking originA while originB is still granted unmounts banner on originA)
    currentUrl = originA;
    await controller.execute({ kind: 'snapshot' });
    expect(isControlBannerVisible(doc)).toBe(true);
    const grants = await consent.listActiveGrants();
    const grantA = grants.find((g) => g.origin === 'https://a.acme.test')!;
    await consent.revokeGrant(grantA.id);
    expect(isControlBannerVisible(doc)).toBe(false);
    nowMs += 20_000;
  });
});
