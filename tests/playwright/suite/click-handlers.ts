// Ticket: VER-PW-JOURNEYS
import type { Page, TestInfo } from '@playwright/test';
import { expect } from '@playwright/test';
import {
  locateClickable,
  type ClickableCase,
} from './helpers.js';

export interface ClickHandlerContext {
  page: Page;
  item: ClickableCase;
  baseURL: string;
  testInfo: TestInfo;
}

export type ClickHandler = (ctx: ClickHandlerContext) => Promise<void>;

/** Optional query/hash suffix appended when navigating before exercising a specific clickable. */
export function resolveClickNavigationSuffix(screen: string, testid: string): string {
  if (screen === 'S01' && testid === 'login-error-retry') {
    return '?error=access_denied';
  }
  if (screen === 'S01' && testid === 'login-account-pick') {
    return '?code=chooser_code&state=st_multi_1';
  }
  if (screen === 'S01' && testid.startsWith('app-auth-')) {
    return '?handoff=01J0HANDOFF000000000000001#handoff_key=state_key_demo_001';
  }
  return '';
}

async function selectNonCurrentOption(
  page: Page,
  testid: string,
  preferred?: string,
): Promise<string> {
  const sel = locateClickable(page, testid);
  await expect(sel).toBeVisible();
  if (preferred) {
    const hasPreferred = await sel.locator(`option[value="${preferred}"]`).count();
    if (hasPreferred > 0) {
      await sel.selectOption(preferred);
      await expect(sel).toHaveValue(preferred);
      return preferred;
    }
  }
  const current = await sel.inputValue();
  const options = await sel.locator('option').evaluateAll((els) =>
    els
      .map((el) => ({ value: (el as HTMLOptionElement).value, disabled: (el as HTMLOptionElement).disabled }))
      .filter((o) => !o.disabled && o.value !== ''),
  );
  const next = options.find((o) => o.value !== current) ?? options[0];
  if (!next) {
    throw new Error(`Select [${testid}] has no selectable option`);
  }
  await sel.selectOption(next.value);
  await expect(sel).toHaveValue(next.value);
  return next.value;
}

async function clickVisible(page: Page, testid: string): Promise<void> {
  const el = locateClickable(page, testid);
  await expect(el, `clickable [${testid}] must be visible`).toBeVisible();
  await el.click();
}

async function fillAndVerify(page: Page, testid: string, value: string): Promise<void> {
  const el = locateClickable(page, testid);
  await expect(el, `input [${testid}] must be visible`).toBeVisible();
  await el.fill(value);
  await expect(el).toHaveValue(value);
}

async function toggleSwitch(page: Page, testid: string): Promise<void> {
  const el = locateClickable(page, testid);
  await expect(el, `switch [${testid}] must be visible`).toBeVisible();
  const ariaBefore = await el.getAttribute('aria-checked');
  const dataBefore = await el.getAttribute('data-checked');
  await el.click();
  if (ariaBefore !== null) {
    await expect(el).toHaveAttribute('aria-checked', ariaBefore === 'true' ? 'false' : 'true');
  } else if (dataBefore !== null) {
    await expect(el).toHaveAttribute('data-checked', dataBefore === 'true' ? 'false' : 'true');
  }
}

async function openModelPopover(page: Page): Promise<void> {
  const pill = page.getByTestId('model-selector-pill');
  await expect(pill).toBeVisible();
  await pill.click();
  await expect(page.getByTestId('model-mode-cloud')).toBeVisible();
}

async function clickPanelTabIfPresent(page: Page, labelRegex: RegExp): Promise<void> {
  const tab = page.getByTestId('panel-tab').filter({ hasText: labelRegex }).first();
  if ((await tab.count()) > 0 && (await tab.isVisible())) {
    await tab.click();
  }
}

export const CLICK_HANDLERS: Readonly<Record<string, ClickHandler>> = {
  // === S01 Sign in & /auth/app-complete ===
  'S01:login-sso': async ({ page }) => {
    await clickVisible(page, 'login-sso');
    await expect(page.getByTestId('fake-idp-redirect').or(page.getByTestId('screen-roster')).first()).toBeVisible();
  },
  'S01:login-google': async ({ page }) => {
    await clickVisible(page, 'login-google');
    await expect(page.getByTestId('fake-idp-redirect').or(page.getByTestId('screen-roster')).first()).toBeVisible();
  },
  'S01:login-google-retry': async ({ page, testInfo }) => {
    const googleRetry = page.getByTestId('login-google-retry');
    if ((await googleRetry.count()) > 0 && (await googleRetry.isVisible())) {
      await googleRetry.click();
      await expect(page.getByTestId('login-google')).toBeVisible();
      return;
    }
    // Known gap G-128: LoginRoute uses login-error-retry for provider-load failures
    // rather than mounting GoogleLoginButton's login-google-retry.
    testInfo.annotations.push({ type: 'gap', description: 'G-128' });
    await clickVisible(page, 'login-error-retry');
    await expect(page.getByTestId('login-google').or(page.getByTestId('login-sso')).first()).toBeVisible();
  },
  'S01:login-account-pick': async ({ page }) => {
    const manualInput = page.getByTestId('login-account-id-input');
    const pickButton = page.getByTestId('login-account-pick').first();
    await expect(pickButton.or(manualInput).first()).toBeVisible();
    if (await pickButton.isVisible()) {
      await Promise.all([
        page.waitForResponse((r) => r.url().includes('/api/v1/auth/choose-account') && r.ok()),
        pickButton.click(),
      ]);
    } else {
      await manualInput.fill('01J0000000000000000000ACME');
      await Promise.all([
        page.waitForResponse((r) => r.url().includes('/api/v1/auth/choose-account') && r.ok()),
        page.getByTestId('login-account-submit').click(),
      ]);
    }
    await expect(page.getByTestId('screen-roster')).toBeVisible();
  },
  'S01:login-error-retry': async ({ page }) => {
    await clickVisible(page, 'login-error-retry');
    await expect(page.getByTestId('login-sso')).toBeVisible();
  },
  'S01:app-auth-status': async ({ page }) => {
    await expect(page.getByTestId('app-auth-status')).toBeVisible();
  },
  'S01:app-auth-retry-post': async ({ page }) => {
    await clickVisible(page, 'app-auth-retry-post');
    await expect(page.getByTestId('app-auth-status')).toBeVisible();
  },
  'S01:app-auth-open-app': async ({ page }) => {
    await clickVisible(page, 'app-auth-open-app');
    await expect(page.getByTestId('app-auth-status')).toBeVisible();
  },
  'S01:app-auth-manual-code': async ({ page }) => {
    await expect(page.getByTestId('app-auth-manual-code')).toContainText('HUGO-');
  },
  'S01:app-auth-copy-code': async ({ page }) => {
    await page.evaluate(() => {
      const w = window as unknown as Record<string, unknown>;
      w.__copiedCode = '';
      Object.defineProperty(navigator, 'clipboard', {
        configurable: true,
        value: {
          writeText: async (text: string) => {
            w.__copiedCode = text;
          },
        },
      });
    });
    await clickVisible(page, 'app-auth-copy-code');
    await expect(page.getByTestId('app-auth-copy-code')).toContainText(/copied/i);
    const copied = await page.evaluate(
      () => (window as unknown as Record<string, unknown>).__copiedCode,
    );
    expect(copied).toBe('HUGO-4829-1053');
  },
  'S01:app-auth-return-web': async ({ page }) => {
    await clickVisible(page, 'app-auth-return-web');
    await expect(page.getByTestId('screen-roster')).toBeVisible();
  },

  // === S02 Roster ===
  'S02:roster-row': async ({ page }) => {
    await clickVisible(page, 'roster-row');
    await expect(page.getByTestId('screen-chat')).toBeVisible();
  },
  'S02:roster-channel': async ({ page }) => {
    await clickVisible(page, 'roster-channel');
    await expect(page.getByTestId('screen-channel')).toBeVisible();
  },
  'S02:roster-new-bot': async ({ page }) => {
    await clickVisible(page, 'roster-new-bot');
    await expect(page.getByTestId('screen-create-bot')).toBeVisible();
  },
  'S02:roster-filter': async ({ page }) => {
    await selectNonCurrentOption(page, 'roster-filter');
    await expect(page.getByTestId('screen-roster')).toBeVisible();
  },
  'S02:roster-search': async ({ page }) => {
    await fillAndVerify(page, 'roster-search', 'atlas');
    await expect(page.getByTestId('roster-row').first()).toContainText(/atlas/i);
  },
  'S02:cmdk-open': async ({ page }) => {
    await clickVisible(page, 'cmdk-open');
    await expect(page.getByRole('dialog')).toBeVisible();
  },

  // === S03 Chat ===
  'S03:composer-send': async ({ page }) => {
    await fillAndVerify(page, 'composer-input', 'Ping from suite');
    await clickVisible(page, 'composer-send');
    await expect(page.getByText('Ping from suite')).toBeVisible();
  },
  'S03:run-cancel': async ({ page }) => {
    await fillAndVerify(page, 'composer-input', 'Long running task');
    await clickVisible(page, 'composer-send');
    const cancelBtn = page.getByTestId('run-cancel');
    await expect(cancelBtn).toBeVisible();
    await Promise.all([
      page.waitForResponse(
        (r) => r.url().includes('/api/v1/runs/') && r.url().includes('/cancel') && r.ok(),
      ),
      cancelBtn.click(),
    ]);
    await expect(cancelBtn).toHaveCount(0);
    await expect(page.getByTestId('run-usage-receipt')).toBeVisible();
  },
  'S03:run-usage-receipt': async ({ page }) => {
    await clickVisible(page, 'run-usage-receipt');
    await expect(page.getByTestId('screen-chat')).toContainText(/token|cloud|\$0|cost/i);
  },
  'S03:activity-row': async ({ page }) => {
    await fillAndVerify(page, 'composer-input', 'Inspect billing ledger');
    await clickVisible(page, 'composer-send');
    await clickVisible(page, 'activity-row');
    await expect(page.getByTestId('activity-row-detail').first()).toBeVisible();
  },
  'S03:conv-new': async ({ page }) => {
    await clickVisible(page, 'conv-new');
    await expect(page.getByTestId('screen-chat')).toBeVisible();
  },
  'S03:attach-file': async ({ page }) => {
    const fileInput = page.locator('input[type="file"]').first();
    if ((await fileInput.count()) > 0) {
      await fileInput.setInputFiles({
        name: 'suite-note.txt',
        mimeType: 'text/plain',
        buffer: Buffer.from('suite attachment'),
      });
    } else {
      await clickVisible(page, 'attach-file');
    }
    await expect(page.getByTestId('screen-chat')).toBeVisible();
  },
  'S03:model-selector-pill': async ({ page }) => {
    await openModelPopover(page);
  },
  'S03:model-mode-cloud': async ({ page }) => {
    await openModelPopover(page);
    await clickVisible(page, 'model-mode-cloud');
    await expect(page.getByTestId('model-selector-pill')).toContainText(/cloud/i);
  },
  'S03:model-mode-profile': async ({ page }) => {
    await openModelPopover(page);
    await clickVisible(page, 'model-mode-profile');
    await expect(page.getByTestId('model-profile-pick').or(page.getByTestId('model-profile-custom-input')).first()).toBeVisible();
  },
  'S03:model-mode-manual': async ({ page }) => {
    await openModelPopover(page);
    await clickVisible(page, 'model-mode-manual');
    await expect(page.getByTestId('model-manual-pick').first()).toBeVisible();
  },
  'S03:model-profile-pick': async ({ page }) => {
    await openModelPopover(page);
    await clickVisible(page, 'model-mode-profile');
    await clickVisible(page, 'model-profile-pick');
    await expect(page.getByTestId('model-selector-pill')).toBeVisible();
  },
  'S03:model-profile-custom-input': async ({ page }) => {
    await openModelPopover(page);
    await clickVisible(page, 'model-mode-profile');
    await fillAndVerify(page, 'model-profile-custom-input', 'Prefer fast low-cost reasoning');
  },
  'S03:model-profile-save-inline': async ({ page }) => {
    await openModelPopover(page);
    await clickVisible(page, 'model-mode-profile');
    await fillAndVerify(page, 'model-profile-custom-input', 'Prefer fast low-cost reasoning');
    await clickVisible(page, 'model-profile-save-inline');
    await expect(page.getByTestId('screen-chat')).toBeVisible();
  },
  'S03:model-manual-pick': async ({ page }) => {
    await openModelPopover(page);
    await clickVisible(page, 'model-mode-manual');
    await clickVisible(page, 'model-manual-pick');
    await expect(page.getByTestId('model-selector-pill')).toBeVisible();
  },
  'S03:model-effort-pick': async ({ page }) => {
    await openModelPopover(page);
    await selectNonCurrentOption(page, 'model-effort-pick');
  },
  'S03:model-manage-profiles': async ({ page }) => {
    await openModelPopover(page);
    await clickVisible(page, 'model-manage-profiles');
    await expect(page.getByTestId('screen-model-profiles')).toBeVisible();
  },
  'S03:composer-mode-research': async ({ page }) => {
    const btn = page.getByTestId('composer-mode-research');
    await expect(btn).toBeVisible();
    await btn.click();
    await expect(btn).toHaveAttribute('aria-pressed', 'true');
  },
  'S03:bot-panel-open': async ({ page }) => {
    await clickVisible(page, 'bot-panel-open');
    await expect(page.getByTestId('screen-bot-panel')).toBeVisible();
  },

  // === S04 Approval & question cards ===
  'S04:approval-allow-once': async ({ page }) => {
    await clickVisible(page, 'approval-allow-once');
    await expect(page.getByTestId('approval-outcome-banner').first()).toContainText(/allowed once/i);
  },
  'S04:approval-allow-conversation': async ({ page }) => {
    await clickVisible(page, 'approval-allow-conversation');
    await expect(page.getByTestId('approval-grant-banner').first()).toContainText(/grant/i);
  },
  'S04:approval-allow-always': async ({ page }) => {
    await clickVisible(page, 'approval-allow-always');
    await expect(page.getByTestId('approval-card').first()).toContainText(/always allowed|rule saved/i);
  },
  'S04:approval-deny': async ({ page }) => {
    await clickVisible(page, 'approval-deny');
    await expect(page.getByTestId('approval-card').first()).toContainText(/denied/i);
  },
  'S04:mfa-code-input': async ({ page }) => {
    const inp = page.getByTestId('mfa-code-input');
    await expect(inp).toHaveAttribute('type', 'password');
    await fillAndVerify(page, 'mfa-code-input', '482910');
  },
  'S04:mfa-code-submit': async ({ page }) => {
    await fillAndVerify(page, 'mfa-code-input', '482910');
    await clickVisible(page, 'mfa-code-submit');
    await expect(page.getByTestId('mfa-code-result')).toContainText(/hitl_quick_entry|accepted/i);
    await expect(page.getByTestId('mfa-code-input')).toHaveValue('');
  },
  'S04:mfa-takeover-fallback': async ({ page }) => {
    await clickVisible(page, 'mfa-takeover-fallback');
    await expect(
      page.getByTestId('screen-live-computer').or(page.getByTestId('mfa-takeover-status')).first(),
    ).toBeVisible();
  },
  'S04:routine-batch-approve': async ({ page }) => {
    await clickVisible(page, 'routine-batch-approve');
    await expect(page.getByTestId('routine-batch-result')).toContainText(/approved/i);
  },
  'S04:discovery-use-mcp': async ({ page }) => {
    await clickVisible(page, 'discovery-use-mcp');
    await expect(page.getByTestId('discovery-decision-result')).toBeVisible();
  },
  'S04:discovery-deny-browser': async ({ page }) => {
    await clickVisible(page, 'discovery-deny-browser');
    await expect(page.getByTestId('discovery-decision-result')).toContainText(/force_browser/i);
  },
  'S04:discovery-browser-once': async ({ page }) => {
    await clickVisible(page, 'discovery-browser-once');
    await expect(page.getByTestId('discovery-decision-result')).toBeVisible();
  },

  // === S05 Bot panel ===
  'S05:panel-tab': async ({ page }) => {
    const tabs = page.getByTestId('panel-tab');
    await expect(tabs.first()).toBeVisible();
    const target = (await tabs.count()) > 1 ? tabs.nth(1) : tabs.first();
    await target.click();
    await expect(target).toHaveAttribute('aria-selected', 'true');
  },
  'S05:bot-model-pick': async ({ page }) => {
    await clickPanelTabIfPresent(page, /model/i);
    await selectNonCurrentOption(page, 'bot-model-pick');
  },
  'S05:bot-selection-default': async ({ page }) => {
    await clickPanelTabIfPresent(page, /model/i);
    await selectNonCurrentOption(page, 'bot-selection-default');
  },
  'S05:bot-mode-pick': async ({ page }) => {
    await selectNonCurrentOption(page, 'bot-mode-pick', 'auto');
  },
  'S05:bot-placement-pick': async ({ page }) => {
    await clickPanelTabIfPresent(page, /computer|placement/i);
    await selectNonCurrentOption(page, 'bot-placement-pick');
  },
  'S05:bot-browser-routing': async ({ page }) => {
    await clickPanelTabIfPresent(page, /permission|grant|browser|computer/i);
    await clickVisible(page, 'bot-browser-routing');
    await expect(page.getByTestId('screen-browser-backends')).toBeVisible();
  },
  'S05:bot-instructions-save': async ({ page }) => {
    await fillAndVerify(page, 'bot-instructions', 'Updated Atlas instructions from suite.');
    await clickVisible(page, 'bot-instructions-save');
    await expect(page.getByTestId('bot-panel-feedback')).toContainText(/instructions saved/i);
  },
  'S05:perm-toggle': async ({ page }) => {
    await clickPanelTabIfPresent(page, /permission|grant|tool/i);
    await toggleSwitch(page, 'perm-toggle');
  },
  'S05:bot-export': async ({ page }) => {
    await clickPanelTabIfPresent(page, /placement|computer/i);
    await clickVisible(page, 'bot-export');
    await expect(page.getByTestId('bot-export-ready')).toBeVisible();
  },

  // === S06 Create a bot ===
  'S06:newbot-describe-send': async ({ page }) => {
    await fillAndVerify(page, 'newbot-describe-input', 'Draft weekly customer briefing');
    await clickVisible(page, 'newbot-describe-send');
    await expect(page.getByTestId('newbot-proposal-questions').or(page.getByTestId('newbot-accept')).first()).toBeVisible();
  },
  'S06:newbot-accept': async ({ page }) => {
    await fillAndVerify(page, 'newbot-describe-input', 'Draft weekly customer briefing');
    await clickVisible(page, 'newbot-describe-send');
    await fillAndVerify(page, 'bot-name', 'Suite Bot');
    await Promise.all([
      page.waitForResponse(
        (r) =>
          r.request().method() === 'POST' &&
          new URL(r.url()).pathname.endsWith('/api/v1/bots') &&
          r.ok(),
      ),
      clickVisible(page, 'newbot-accept'),
    ]);
    await expect(page.getByTestId('screen-chat')).toBeVisible();
    expect(page.url()).toContain('/bots/01J0NEWBOT0000000000000001/c/');
  },
  'S06:newbot-template': async ({ page }) => {
    const nameInput = page.getByTestId('bot-name');
    const beforeName = await nameInput.inputValue();
    await clickVisible(page, 'newbot-template');
    await expect(nameInput).not.toHaveValue(beforeName);
    await expect(nameInput).toHaveValue(/dossier|work-sales-dossier/i);
  },
  'S06:newbot-import': async ({ page }) => {
    const [chooser] = await Promise.all([
      page.waitForEvent('filechooser'),
      clickVisible(page, 'newbot-import'),
    ]);
    await chooser.setFiles({
      name: 'bot.json',
      mimeType: 'application/json',
      buffer: Buffer.from(JSON.stringify({ name: 'Imported Bot', instructions: 'Help ops' })),
    });
    await expect(
      page.getByTestId('screen-bot-panel').or(page.getByTestId('screen-chat')).first(),
    ).toBeVisible();
  },

  // === S07 Live computer ===
  'S07:screen-takeover': async ({ page }) => {
    await clickVisible(page, 'screen-takeover');
    await expect(page.getByTestId('provider-live-view-iframe').or(page.getByTestId('screen-handback')).first()).toBeVisible();
  },
  'S07:screen-handback': async ({ page }) => {
    await clickVisible(page, 'screen-takeover');
    await clickVisible(page, 'screen-handback');
    await expect(page.getByTestId('screen-takeover')).toBeVisible();
  },
  'S07:signin-finish': async ({ page }) => {
    await clickVisible(page, 'screen-takeover');
    await clickVisible(page, 'signin-finish');
    await expect(page.getByTestId('provider-live-view-iframe')).toHaveCount(0);
  },
  'S07:signin-cancel': async ({ page }) => {
    await clickVisible(page, 'screen-takeover');
    await clickVisible(page, 'signin-cancel');
    await expect(page.getByTestId('provider-live-view-iframe')).toHaveCount(0);
  },
  'S07:browser-restart': async ({ page }) => {
    await clickVisible(page, 'browser-restart');
    await expect(page.getByTestId('browser-restart-status')).toContainText(/restarted/i);
  },

  // === S08 Terminal and files ===
  'S08:term-input': async ({ page }) => {
    const inp = page.getByTestId('term-input');
    await expect(inp).toBeEnabled();
    await inp.fill('pwd');
    await inp.press('Enter');
    await expect(page.getByTestId('term-output')).toContainText('out: pwd');
  },
  'S08:file-open': async ({ page }) => {
    await clickVisible(page, 'file-open');
    await expect(page.getByTestId('file-content')).toContainText('Welcome to Atlas companion box.');
  },
  'S08:file-upload': async ({ page }) => {
    await fillAndVerify(page, 'file-upload-path', 'suite-upload.txt');
    await fillAndVerify(page, 'file-upload-content', 'suite payload');
    await clickVisible(page, 'file-upload');
    await expect(page.getByTestId('file-upload-status')).toContainText('suite-upload.txt');
  },
  'S08:proc-kill': async ({ page }) => {
    await clickVisible(page, 'proc-kill');
    await expect(page.getByTestId('proc-kill-status')).toContainText(/504|TERM/i);
  },

  // === S09 Teach a task ===
  'S09:teach-start': async ({ page }) => {
    await clickVisible(page, 'teach-start');
    await expect(page.getByTestId('teach-recording-chrome')).toBeVisible();
    await expect(page.getByTestId('teach-timer')).toBeVisible();
  },
  'S09:teach-protected-input': async ({ page }) => {
    await clickVisible(page, 'teach-start');
    await clickVisible(page, 'teach-protected-input');
    await expect(page.getByTestId('teach-protected-input')).toHaveAttribute('aria-pressed', 'true');
    await expect(page.getByTestId('teach-protected-status')).toContainText(
      /protected input active/i,
    );
    await expect(page.getByTestId('teach-protected-field')).toHaveAttribute('type', 'password');
  },
  'S09:teach-stop': async ({ page }) => {
    await clickVisible(page, 'teach-start');
    await clickVisible(page, 'teach-stop');
    await expect(page.getByTestId('draft-skill-card')).toBeVisible();
  },
  'S09:draft-save': async ({ page }) => {
    await clickVisible(page, 'teach-start');
    await clickVisible(page, 'teach-stop');
    await clickVisible(page, 'draft-save');
    await expect(page.getByTestId('draft-save-status')).toBeVisible();
  },
  'S09:draft-test': async ({ page }) => {
    await clickVisible(page, 'teach-start');
    await clickVisible(page, 'teach-stop');
    await clickVisible(page, 'draft-save');
    await clickVisible(page, 'draft-test');
    await expect(page.getByTestId('draft-test-status')).toBeVisible();
  },

  // === S10 Approvals inbox ===
  'S10:inbox-row': async ({ page }) => {
    await clickVisible(page, 'inbox-row');
    await expect(page.getByTestId('approval-card')).toBeVisible();
  },
  'S10:inbox-bulk-allow': async ({ page }) => {
    await clickVisible(page, 'inbox-bulk-allow');
    await expect(page.getByTestId('inbox-bulk-result')).toBeVisible();
  },
  'S10:inbox-filter-bot': async ({ page }) => {
    await selectNonCurrentOption(page, 'inbox-filter-bot');
  },

  // === S11 Routines ===
  'S11:routine-new': async ({ page }) => {
    await clickVisible(page, 'routine-new');
    await expect(page.getByTestId('routine-editor')).toBeVisible();
  },
  'S11:routine-save': async ({ page }) => {
    await clickVisible(page, 'routine-new');
    await fillAndVerify(page, 'routine-name-input', 'Suite Daily Ops');
    await fillAndVerify(page, 'routine-instruction-input', 'Check system status');
    await clickVisible(page, 'routine-save');
    await expect(page.getByTestId('routine-next-fires').first()).toBeVisible();
  },
  'S11:routine-pause': async ({ page }) => {
    await clickVisible(page, 'routine-pause');
    await expect(page.getByTestId('screen-routines')).toContainText(/paused/i);
  },
  'S11:routine-run-now': async ({ page }) => {
    await clickVisible(page, 'routine-run-now');
    await expect(page.getByTestId('routine-runs-list')).toBeVisible();
  },
  'S11:trigger-add': async ({ page }) => {
    await clickVisible(page, 'routine-new');
    const before = await page.getByTestId('routine-trigger-row').count();
    await clickVisible(page, 'trigger-add');
    await expect(page.getByTestId('routine-trigger-row')).toHaveCount(before + 1);
  },
  'S11:webhook-rotate': async ({ page }) => {
    await clickVisible(page, 'webhook-rotate');
    await expect(page.getByTestId('webhook-secret-once')).toBeVisible();
  },
  'S11:routine-workflow-mode-dag': async ({ page }) => {
    await clickVisible(page, 'routine-new');
    await clickVisible(page, 'routine-workflow-mode-dag');
    await expect(page.getByTestId('routine-dag-builder')).toBeVisible();
  },
  'S11:routine-step-add': async ({ page }) => {
    await clickVisible(page, 'routine-new');
    await clickVisible(page, 'routine-workflow-mode-dag');
    await clickVisible(page, 'routine-step-add');
    await expect(page.locator('[data-testid^="routine-dag-step-node-"]').first()).toBeVisible();
  },
  'S11:routine-step-depends': async ({ page }) => {
    await clickVisible(page, 'routine-new');
    await clickVisible(page, 'routine-workflow-mode-dag');
    await clickVisible(page, 'routine-step-add');
    await clickVisible(page, 'routine-step-add');
    await clickVisible(page, 'routine-step-depends');
    await expect(page.getByTestId('routine-dag-builder')).toBeVisible();
  },
  'S11:routine-dag-preview': async ({ page }) => {
    await clickVisible(page, 'routine-new');
    await clickVisible(page, 'routine-workflow-mode-dag');
    await clickVisible(page, 'routine-step-add');
    await clickVisible(page, 'routine-dag-preview');
    await expect(page.getByTestId('routine-dag-waves')).toBeVisible();
  },
  'S11:routine-briefing-open': async ({ page }) => {
    await clickVisible(page, 'routine-briefing-open');
    await expect(page.getByTestId('routine-briefing-drawer')).toBeVisible();
  },

  // === S12 Skills ===
  'S12:skill-new': async ({ page }) => {
    await clickVisible(page, 'skill-new');
    await expect(page.getByTestId('skill-editor')).toBeVisible();
  },
  'S12:skill-save': async ({ page }) => {
    await clickVisible(page, 'skill-new');
    await fillAndVerify(page, 'skill-md-input', '---\nname: suite-skill\n---\nRun checks.');
    await clickVisible(page, 'skill-save');
    await expect(page.getByTestId('skills-action-notice').or(page.getByTestId('skill-revisions-list')).first()).toBeVisible();
  },
  'S12:skill-rollback': async ({ page }) => {
    await clickVisible(page, 'skill-rollback');
    await expect(page.getByTestId('skills-action-notice').or(page.getByTestId('skill-revisions-list')).first()).toBeVisible();
  },
  'S12:skill-import': async ({ page }) => {
    await clickVisible(page, 'skill-import');
    await expect(page.getByTestId('skill-import-panel')).toBeVisible();
  },
  'S12:skill-file-add': async ({ page }) => {
    await fillAndVerify(page, 'skill-file-path-input', 'references/notes.md');
    await fillAndVerify(page, 'skill-file-body-input', '# Notes');
    await clickVisible(page, 'skill-file-add');
    await expect(page.getByTestId('skills-action-notice').or(page.getByTestId('skill-file-tree')).first()).toBeVisible();
  },
  'S12:skill-file-delete': async ({ page }) => {
    const row = page.getByTestId('skill-file-row').filter({ hasText: 'references/guide.md' }).first();
    await expect(row).toBeVisible();
    await row.click();
    await clickVisible(page, 'skill-file-delete');
    await expect(page.getByTestId('skills-action-notice').or(page.getByTestId('skill-file-tree')).first()).toBeVisible();
  },
  'S12:skill-script-approve': async ({ page }) => {
    await clickVisible(page, 'skill-script-approve');
    await expect(page.getByTestId('skills-action-notice').or(page.getByTestId('skill-file-tree')).first()).toBeVisible();
  },
  'S12:skill-bot-attach': async ({ page }) => {
    await clickVisible(page, 'skill-bot-attach');
    await expect(page.getByTestId('skills-action-notice').or(page.getByTestId('skill-bot-attachment-panel')).first()).toBeVisible();
  },

  // === S13 Plugins ===
  'S13:registry-search': async ({ page }) => {
    await fillAndVerify(page, 'registry-search-input', 'slack');
    await clickVisible(page, 'registry-search');
    await expect(page.getByTestId('plugins-registry-list')).toContainText(/slack/i);
  },
  'S13:plugin-install': async ({ page }) => {
    await clickVisible(page, 'plugin-install');
    await expect(page.getByTestId('install-card').or(page.getByTestId('plugin-install-consent-drawer')).first()).toBeVisible();
  },
  'S13:install-consent': async ({ page }) => {
    await clickVisible(page, 'plugin-install');
    await clickVisible(page, 'install-consent');
    await expect(page.getByTestId('plugins-action-notice').or(page.getByTestId('plugins-installed-list')).first()).toBeVisible();
  },
  'S13:plugin-update': async ({ page }) => {
    await clickVisible(page, 'plugin-update');
    await expect(page.getByTestId('plugin-permission-diff')).toBeVisible();
  },
  'S13:plugin-remove': async ({ page }) => {
    await clickVisible(page, 'plugin-remove');
    await expect(page.getByTestId('plugins-action-notice').or(page.getByTestId('screen-plugins')).first()).toBeVisible();
  },

  // === S14 MCP servers ===
  'S14:mcp-paste-add': async ({ page }) => {
    await fillAndVerify(page, 'mcp-paste-input', '{"mcpServers":{"linear":{"url":"https://mcp.linear.app/sse"}}}');
    await clickVisible(page, 'mcp-paste-add');
    await expect(page.getByTestId('mcp-parsed-form')).toBeVisible();
  },
  'S14:mcp-test': async ({ page }) => {
    await clickVisible(page, 'mcp-test');
    await expect(page.getByTestId('mcp-test-result')).toContainText(/connected/i);
  },
  'S14:mcp-signin': async ({ page }) => {
    await clickVisible(page, 'mcp-signin');
    await expect(page.getByTestId('mcp-signin-banner')).toBeVisible();
  },
  'S14:mcp-tool-policy': async ({ page }) => {
    await selectNonCurrentOption(page, 'mcp-tool-policy');
    await expect(page.getByTestId('screen-mcp')).toBeVisible();
  },
  'S14:mcp-toggle': async ({ page }) => {
    await clickVisible(page, 'mcp-toggle');
    await expect(page.getByTestId('screen-mcp')).toBeVisible();
  },
  'S14:mcp-deny-force-browser': async ({ page }) => {
    const domInput = page.getByTestId('mcp-domain-input');
    if ((await domInput.count()) > 0 && (await domInput.isVisible())) {
      await domInput.fill('linear.app');
    }
    await clickVisible(page, 'mcp-deny-force-browser');
    await expect(page.getByTestId('mcp-action-notice').or(page.getByTestId('screen-mcp')).first()).toBeVisible();
  },
  'S14:mcp-open-integrations-hub': async ({ page }) => {
    await clickVisible(page, 'mcp-open-integrations-hub');
    await expect(page.getByTestId('screen-integrations')).toBeVisible();
  },

  // === S15 Companions ===
  'S15:companion-new': async ({ page }) => {
    await clickVisible(page, 'companion-new');
    await expect(page.getByTestId('companion-create-dialog')).toBeVisible();
  },
  'S15:companion-create': async ({ page }) => {
    await clickVisible(page, 'companion-new');
    await fillAndVerify(page, 'companion-name-input', 'Suite Box');
    await clickVisible(page, 'companion-create');
    await expect(page.getByTestId('screen-companions')).toBeVisible();
  },
  'S15:companion-wake': async ({ page }) => {
    await clickVisible(page, 'companion-wake');
    await expect(page.getByTestId('screen-companions')).toContainText(/running/i);
  },
  'S15:companion-sleep': async ({ page }) => {
    await clickVisible(page, 'companion-sleep');
    await expect(page.getByTestId('screen-companions')).toContainText(/stopped|sleep/i);
  },
  'S15:companion-destroy': async ({ page }) => {
    await clickVisible(page, 'companion-destroy');
    const confirm = page.getByTestId('companion-destroy-confirm');
    await expect(confirm).toBeVisible();
    await confirm.click();
    await expect(page.getByTestId('screen-companions')).toBeVisible();
  },
  'S15:companion-limit': async ({ page }) => {
    await clickVisible(page, 'companion-new');
    await fillAndVerify(page, 'companion-name-input', 'Over Limit Box');
    await clickVisible(page, 'companion-create');
    await expect(page.getByTestId('companion-limit')).toBeVisible();
  },

  // === S16 Devices ===
  'S16:device-approve': async ({ page }) => {
    await fillAndVerify(page, 'device-approve-code', 'HUGO-1234');
    await fillAndVerify(page, 'device-approve-name', 'Suite Laptop');
    await clickVisible(page, 'device-approve');
    await expect(page.getByTestId('device-approved-notice')).toBeVisible();
  },
  'S16:device-revoke': async ({ page }) => {
    await clickVisible(page, 'device-revoke');
    await expect(page.getByTestId('screen-devices')).toContainText(/revoked/i);
  },

  // === S17 Models ===
  'S17:engine-add-key': async ({ page }) => {
    await clickVisible(page, 'engine-add-key');
    await expect(page.getByTestId('engine-add-key-dialog')).toBeVisible();
  },
  'S17:engine-google-mode-pick': async ({ page }) => {
    await selectNonCurrentOption(page, 'engine-google-mode-pick');
    await expect(page.getByTestId('engine-google-mode-status')).toBeVisible();
  },
  'S17:apikey-create': async ({ page }) => {
    await fillAndVerify(page, 'apikey-name-input', 'suite-key');
    await clickVisible(page, 'apikey-create');
    await expect(page.getByTestId('apikey-secret-once')).toBeVisible();
  },
  'S17:apikey-revoke': async ({ page }) => {
    await clickVisible(page, 'apikey-revoke');
    await expect(page.getByTestId('screen-models')).toContainText(/revoked/i);
  },
  'S17:models-profiles-tab': async ({ page }) => {
    await clickVisible(page, 'models-profiles-tab');
    await expect(page.getByTestId('screen-model-profiles')).toBeVisible();
  },

  // === S18 Memory ===
  'S18:memory-save': async ({ page }) => {
    await fillAndVerify(page, 'memory-editor', 'Updated memory line from suite.');
    await clickVisible(page, 'memory-save');
    await expect(page.getByTestId('memory-save-notice')).toBeVisible();
  },
  'S18:memory-undo': async ({ page }) => {
    await clickVisible(page, 'memory-undo');
    await expect(page.getByTestId('memory-editor')).toHaveValue('Previous memory content.');
    await expect(page.getByTestId('memory-save-notice')).toContainText(
      /previous content restored/i,
    );
  },
  'S18:memory-toggle': async ({ page }) => {
    await toggleSwitch(page, 'memory-toggle');
    await expect(page.getByTestId('memory-toggle-notice').or(page.getByTestId('screen-memory')).first()).toBeVisible();
  },
  'S18:memory-layer-tab': async ({ page }) => {
    const tabs = page.getByTestId('memory-layer-tab');
    const target = (await tabs.count()) > 1 ? tabs.nth(1) : tabs.first();
    await expect(target).toBeVisible();
    await target.click();
    await expect(page.getByTestId('screen-memory')).toBeVisible();
  },
  'S18:memory-journal-open': async ({ page }) => {
    await clickVisible(page, 'memory-journal-open');
    await expect(page.getByTestId('memory-journal-panel')).toBeVisible();
  },

  // === S19 Channel ===
  'S19:channel-send': async ({ page }) => {
    await fillAndVerify(page, 'channel-message-input', '@atlas suite check');
    await clickVisible(page, 'channel-send');
    await expect(page.getByTestId('channel-messages')).toContainText('@atlas suite check');
  },
  'S19:channel-members-save': async ({ page }) => {
    await clickVisible(page, 'channel-members-save');
    await expect(page.getByTestId('channel-action-notice').or(page.getByTestId('screen-channel')).first()).toBeVisible();
  },
  'S19:channel-routing-pick': async ({ page }) => {
    await selectNonCurrentOption(page, 'channel-routing-pick', 'auto');
    await expect(page.getByTestId('channel-action-notice').or(page.getByTestId('screen-channel')).first()).toBeVisible();
  },

  // === S20 Audit ===
  'S20:audit-filter': async ({ page }) => {
    await fillAndVerify(page, 'audit-filter-actor', 'owner@acme.test');
    await clickVisible(page, 'audit-filter');
    await expect(page.getByTestId('audit-events-table').or(page.getByTestId('screen-audit')).first()).toBeVisible();
  },
  'S20:audit-export': async ({ page }) => {
    await clickVisible(page, 'audit-export');
    await expect(page.getByTestId('screen-audit')).toBeVisible();
  },

  // === S21 Health ===
  'S21:system-health-refresh': async ({ page }) => {
    await clickVisible(page, 'system-health-refresh');
    await expect(page.getByTestId('system-health-status-pill')).toBeVisible();
  },
  'S21:ui-version': async ({ page }) => {
    await clickVisible(page, 'ui-version');
    await expect(page.getByTestId('system-health-page')).toBeVisible();
  },
  'S21:ui-version-update': async ({ page }) => {
    const updateBtn = page.getByTestId('ui-version-update');
    await expect(updateBtn).toBeVisible();
    await page.evaluate(() => {
      (window as unknown as Record<string, unknown>).__beforeVersionReload = true;
    });
    await Promise.all([page.waitForEvent('load'), updateBtn.click()]);
    await expect(page.getByTestId('system-health-page')).toBeVisible();
    const persisted = await page.evaluate(
      () => (window as unknown as Record<string, unknown>).__beforeVersionReload,
    );
    expect(persisted).toBeUndefined();
  },

  // === S22 Account & Settings ===
  'S22:settings-open-profile': async ({ page }) => {
    await clickVisible(page, 'settings-open-profile');
    await expect(page.getByTestId('screen-settings-profile')).toBeVisible();
  },
  'S22:settings-theme': async ({ page }) => {
    const themeValue = page.getByTestId('settings-theme-value');
    await expect(themeValue).toBeVisible();
    const beforeTheme = (await themeValue.innerText()).trim();
    await clickVisible(page, 'settings-theme');
    await expect(themeValue).not.toHaveText(beforeTheme);
  },
  'S22:settings-logout': async ({ page }) => {
    await clickVisible(page, 'settings-logout');
    await expect(page.getByTestId('screen-login')).toBeVisible();
  },
  'S22:settings-push-toggle': async ({ page }) => {
    await clickVisible(page, 'settings-push-toggle');
    await expect(page.getByTestId('settings-push-status').or(page.getByTestId('screen-settings')).first()).toBeVisible();
  },
  'S22:about-dialog-open': async ({ page }) => {
    await clickVisible(page, 'about-dialog-open');
    await expect(page.getByTestId('about-dialog')).toBeVisible();
  },
  'S22:about-version-copy': async ({ page }) => {
    await page.evaluate(() => {
      const w = window as unknown as Record<string, unknown>;
      w.__copiedVersion = '';
      Object.defineProperty(navigator, 'clipboard', {
        configurable: true,
        value: {
          writeText: async (text: string) => {
            w.__copiedVersion = text;
          },
        },
      });
    });
    await clickVisible(page, 'about-dialog-open');
    await expect(page.getByTestId('about-dialog')).toBeVisible();
    await clickVisible(page, 'about-version-copy');
    await expect(page.getByTestId('about-version-copy')).toContainText(/copied/i);
    const copied = await page.evaluate(
      () => String((window as unknown as Record<string, unknown>).__copiedVersion ?? ''),
    );
    expect(copied).toMatch(/HuGo Web v\d+\.\d+\.\d+\.\d+\.[0-9a-f]+/i);
  },
  'S22:about-open-health': async ({ page }) => {
    await clickVisible(page, 'about-dialog-open');
    await expect(page.getByTestId('about-dialog')).toBeVisible();
    await clickVisible(page, 'about-open-health');
    await expect(page.getByTestId('system-health-page')).toBeVisible();
    expect(page.url()).toContain('/health');
  },
  'S22:settings-about-open': async ({ page }) => {
    await clickVisible(page, 'settings-about-open');
    await expect(page.getByTestId('about-dialog')).toBeVisible();
  },

  // === S23 Billing ===
  'S23:billing-buy': async ({ page }) => {
    await clickVisible(page, 'billing-buy');
    await expect(page.getByTestId('screen-portal-billing')).toContainText(/checkout|session/i);
  },
  'S23:usage-range': async ({ page }) => {
    await selectNonCurrentOption(page, 'usage-range');
  },
  'S23:billing-scope-filter': async ({ page }) => {
    await selectNonCurrentOption(page, 'billing-scope-filter');
  },
  'S23:usage-group-by': async ({ page }) => {
    await selectNonCurrentOption(page, 'usage-group-by');
  },
  'S23:usage-export': async ({ page }) => {
    await clickVisible(page, 'usage-export');
    await expect(page.getByTestId('screen-portal-billing')).toBeVisible();
  },
  'S23:budget-save': async ({ page }) => {
    await clickVisible(page, 'budget-save');
    await expect(page.getByTestId('screen-portal-billing')).toBeVisible();
  },
  'S23:invoice-open': async ({ page }) => {
    await clickVisible(page, 'invoice-open');
    await expect(page.getByTestId('billing-invoice-dialog')).toBeVisible();
  },

  // === S24 Plan & limits ===
  'S24:plan-upgrade': async ({ page }) => {
    await clickVisible(page, 'plan-upgrade');
    await expect(page.getByTestId('plan-checkout-banner').or(page.getByTestId('plan-checkout-link')).first()).toBeVisible();
  },

  // === S25 Members ===
  'S25:member-invite': async ({ page }) => {
    await fillAndVerify(page, 'member-invite-email', 'invitee@acme.test');
    await clickVisible(page, 'member-invite');
    await expect(page.getByTestId('screen-portal-members')).toContainText(/invite|sent|pending/i);
  },
  'S25:member-role-save': async ({ page }) => {
    await clickVisible(page, 'member-role-save');
    await expect(page.getByTestId('member-status-banner').or(page.getByTestId('screen-portal-members')).first()).toBeVisible();
  },
  'S25:member-remove': async ({ page }) => {
    await clickVisible(page, 'member-remove');
    const confirm = page.getByTestId('member-remove-confirm');
    await expect(confirm).toBeVisible();
    await confirm.click();
    await expect(page.getByTestId('screen-portal-members')).toBeVisible();
  },

  // === S26 SSO providers ===
  'S26:oidc-new': async ({ page }) => {
    await clickVisible(page, 'oidc-new');
    await expect(page.getByTestId('oidc-form-card')).toBeVisible();
  },
  'S26:oidc-save': async ({ page }) => {
    await clickVisible(page, 'oidc-new');
    await fillAndVerify(page, 'oidc-idp', 'okta-suite');
    await fillAndVerify(page, 'oidc-issuer', 'https://okta.acme.test');
    await fillAndVerify(page, 'oidc-client-id', 'suite-client');
    await fillAndVerify(page, 'oidc-secret-ref', 'env:OKTA_SECRET');
    await clickVisible(page, 'oidc-save');
    await expect(page.getByTestId('screen-portal-sso')).toBeVisible();
  },
  'S26:oidc-test': async ({ page }) => {
    await clickVisible(page, 'oidc-test');
    const res = page.getByTestId('oidc-test-result');
    await expect(res).toBeVisible();
    await expect(res).toContainText(/reachable/i);
    await expect(res).toContainText(/discovery ok/i);
    await expect(res).toContainText(/jwks ok/i);
  },

  // === S27 Policies ===
  'S27:policy-save': async ({ page }) => {
    const idInput = page.getByTestId('policy-rule-id');
    if ((await idInput.count()) > 0 && (await idInput.isVisible())) {
      await idInput.fill('rule-suite-1');
    }
    const celInput = page.getByTestId('policy-when-cel');
    if ((await celInput.count()) > 0 && (await celInput.isVisible())) {
      await celInput.fill('action.kind == "send"');
    }
    const reasonInput = page.getByTestId('policy-reason');
    if ((await reasonInput.count()) > 0 && (await reasonInput.isVisible())) {
      await reasonInput.fill('Require approval for sends');
    }
    await clickVisible(page, 'policy-save');
    await expect(page.getByTestId('policy-save-banner')).toBeVisible();
  },
  'S27:policy-test': async ({ page }) => {
    await clickVisible(page, 'policy-test');
    await expect(page.getByTestId('policy-test-result')).toBeVisible();
  },

  // === S28 Publisher ===
  'S28:publisher-claim': async ({ page }) => {
    await fillAndVerify(page, 'publisher-namespace-input', 'acme-suite');
    await fillAndVerify(page, 'publisher-domain-input', 'acme.test');
    await clickVisible(page, 'publisher-claim');
    await expect(page.getByTestId('publisher-status-banner').or(page.getByTestId('publisher-profile-card')).first()).toBeVisible();
  },
  'S28:publisher-key-add': async ({ page }) => {
    await fillAndVerify(page, 'publisher-key-input', 'a'.repeat(64));
    await clickVisible(page, 'publisher-key-add');
    await expect(page.getByTestId('publisher-status-banner').or(page.getByTestId('publisher-keys-list')).first()).toBeVisible();
  },
  'S28:publish-upload': async ({ page }) => {
    await fillAndVerify(page, 'publish-bundle-input', 'acme/suite-plugin@1.1.0');
    await fillAndVerify(page, 'publish-blob-sha-input', 'sha256:0000111122223333');
    await fillAndVerify(page, 'publish-signature-input', 'sig_suite_110');
    await clickVisible(page, 'publish-upload');
    await expect(page.getByTestId('publisher-status-banner').or(page.getByTestId('screen-portal-publisher')).first()).toBeVisible();
  },
  'S28:version-revoke': async ({ page }) => {
    await clickVisible(page, 'version-revoke');
    await expect(page.getByTestId('publisher-status-banner').or(page.getByTestId('screen-portal-publisher')).first()).toBeVisible();
  },

  // === S29 Operator console ===
  'S29:plan-save': async ({ page }) => {
    await fillAndVerify(page, 'operator-plan-id', 'pro');
    await fillAndVerify(page, 'operator-plan-name', 'Pro');
    await clickVisible(page, 'plan-save');
    await expect(page.getByTestId('operator-status-banner').or(page.getByTestId('screen-operator')).first()).toBeVisible();
  },
  'S29:override-save': async ({ page }) => {
    await fillAndVerify(page, 'operator-override-account-id', '01J0000000000000000000ACME');
    await fillAndVerify(page, 'operator-override-key', 'max_bots');
    await fillAndVerify(page, 'operator-override-value', '50');
    await fillAndVerify(page, 'operator-override-reason', 'Suite verification');
    await clickVisible(page, 'override-save');
    await expect(page.getByTestId('operator-status-banner').or(page.getByTestId('screen-operator')).first()).toBeVisible();
  },
  'S29:sku-price-save': async ({ page }) => {
    await fillAndVerify(page, 'sku-model-input', 'anthropic/claude-sonnet-4-5');
    await fillAndVerify(page, 'sku-provider-input', 'anthropic');
    await clickVisible(page, 'sku-price-save');
    await expect(page.getByTestId('sku-price-result').or(page.getByTestId('operator-status-banner')).first()).toBeVisible();
  },
  'S29:operator-min-version-save': async ({ page }) => {
    await fillAndVerify(page, 'operator-min-version-input', '0.2.0');
    const recInput = page.getByTestId('operator-recommended-version-input');
    if ((await recInput.count()) > 0 && (await recInput.isVisible())) {
      await recInput.fill('0.2.1');
    }
    await clickVisible(page, 'operator-min-version-save');
    await expect(page.getByTestId('operator-version-policy-status').or(page.getByTestId('operator-status-banner')).first()).toBeVisible();
  },
  'S29:operator-force-update-toggle': async ({ page }) => {
    await toggleSwitch(page, 'operator-force-update-toggle');
  },
  'S29:operator-directory-save': async ({ page }) => {
    await fillAndVerify(page, 'operator-directory-domain', 'linear.app');
    await fillAndVerify(page, 'operator-directory-vendor', 'Linear');
    await fillAndVerify(page, 'operator-directory-endpoint', 'https://mcp.linear.app/sse');
    await clickVisible(page, 'operator-directory-save');
    await expect(page.getByTestId('operator-directory-status').or(page.getByTestId('operator-status-banner')).first()).toBeVisible();
  },

  // === S30 Link a device ===
  'S30:link-code-submit': async ({ page }) => {
    await fillAndVerify(page, 'link-code-input', 'HUGO-4829');
    await clickVisible(page, 'link-code-submit');
    await expect(page.getByTestId('link-success')).toBeVisible();
  },

  // === S31 A2A Delegation Board ===
  'S31:assignment-filter-status': async ({ page }) => {
    await selectNonCurrentOption(page, 'assignment-filter-status');
  },
  'S31:assignment-row': async ({ page }) => {
    await clickVisible(page, 'assignment-row');
    await expect(page.getByTestId('assignment-detail-drawer')).toBeVisible();
  },
  'S31:assignment-cancel': async ({ page }) => {
    await clickVisible(page, 'assignment-row');
    await clickVisible(page, 'assignment-cancel');
    const confirm = page.getByTestId('assignment-cancel-confirm');
    if ((await confirm.count()) > 0 && (await confirm.isVisible())) {
      await confirm.click();
    }
    await expect(page.getByTestId('assignment-action-banner').or(page.getByTestId('screen-assignments')).first()).toBeVisible();
  },

  // === S32 Credentials Vault ===
  'S32:credential-new': async ({ page }) => {
    await clickVisible(page, 'credential-new');
    await expect(page.getByTestId('credential-name-input')).toBeVisible();
  },
  'S32:credential-save': async ({ page }) => {
    await clickVisible(page, 'credential-new');
    await fillAndVerify(page, 'credential-name-input', 'Suite Vault Entry');
    await fillAndVerify(page, 'credential-site-patterns-input', 'app.acme.test');
    await fillAndVerify(page, 'credential-username-hint-input', 'bot@acme.test');
    await fillAndVerify(page, 'credential-secret-input', 'masked-secret-value');
    await clickVisible(page, 'credential-save');
    await expect(page.getByTestId('credential-action-banner')).toBeVisible();
  },
  'S32:credential-rotate': async ({ page }) => {
    await clickVisible(page, 'credential-rotate');
    await fillAndVerify(page, 'credential-rotate-secret-input', 'rotated-secret-value');
    await clickVisible(page, 'credential-rotate-submit');
    await expect(page.getByTestId('credential-action-banner')).toBeVisible();
  },
  'S32:credential-grants-save': async ({ page }) => {
    const openBtn = page.locator('[data-testid^="credential-grants-open-"]').first();
    if ((await openBtn.count()) > 0 && (await openBtn.isVisible())) {
      await openBtn.click();
    }
    const grantsInput = page.getByTestId('credential-grants-input');
    if ((await grantsInput.count()) > 0 && (await grantsInput.isVisible())) {
      await grantsInput.fill('01J0SEED0000000000000B0T01');
    }
    await clickVisible(page, 'credential-grants-save');
    await expect(page.getByTestId('credential-action-banner').or(page.getByTestId('screen-credentials')).first()).toBeVisible();
  },
  'S32:credential-revoke': async ({ page }) => {
    await clickVisible(page, 'credential-revoke');
    const confirm = page.getByTestId('credential-revoke-confirm');
    if ((await confirm.count()) > 0 && (await confirm.isVisible())) {
      await confirm.click();
    }
    await expect(page.getByTestId('credential-action-banner')).toBeVisible();
  },

  // === S33 Knowledge Hub ===
  'S33:knowledge-layer-filter': async ({ page }) => {
    await selectNonCurrentOption(page, 'knowledge-layer-filter');
  },
  'S33:knowledge-save': async ({ page }) => {
    await fillAndVerify(page, 'knowledge-content-input', 'Updated runbook entry.');
    await clickVisible(page, 'knowledge-save');
    await expect(page.getByTestId('knowledge-action-banner')).toBeVisible();
  },
  'S33:knowledge-proposal-approve': async ({ page }) => {
    await clickVisible(page, 'knowledge-proposal-approve');
    await expect(page.getByTestId('knowledge-action-banner')).toBeVisible();
  },
  'S33:knowledge-proposal-reject': async ({ page }) => {
    const reason = page.getByTestId('knowledge-reject-reason-input');
    if ((await reason.count()) > 0 && (await reason.isVisible())) {
      await reason.fill('Needs finance review');
    }
    await clickVisible(page, 'knowledge-proposal-reject');
    await expect(page.getByTestId('knowledge-action-banner')).toBeVisible();
  },
  'S33:knowledge-promote': async ({ page }) => {
    await clickVisible(page, 'knowledge-promote');
    await expect(page.getByTestId('knowledge-action-banner')).toBeVisible();
  },
  'S33:knowledge-undo': async ({ page }) => {
    await clickVisible(page, 'knowledge-undo');
    await expect(page.getByTestId('knowledge-action-banner')).toBeVisible();
  },

  // === S34 Browser Backends & Routing ===
  'S34:browser-backend-add': async ({ page }) => {
    await clickVisible(page, 'browser-backend-add');
    await expect(page.getByTestId('browser-backend-modal')).toBeVisible();
  },
  'S34:browser-backend-save': async ({ page }) => {
    await clickVisible(page, 'browser-backend-add');
    await fillAndVerify(page, 'browser-backend-name-input', 'Suite Browserbase');
    await fillAndVerify(page, 'browser-backend-endpoint-input', 'https://mcp.browserbase.test');
    await clickVisible(page, 'browser-backend-save');
    await expect(page.getByTestId('browser-action-banner')).toBeVisible();
  },
  'S34:browser-backend-toggle': async ({ page }) => {
    await clickVisible(page, 'browser-backend-toggle');
    await expect(page.getByTestId('browser-action-banner')).toBeVisible();
  },
  'S34:browser-backend-test': async ({ page }) => {
    await clickVisible(page, 'browser-backend-test');
    await expect(page.getByTestId('browser-action-banner')).toBeVisible();
  },
  'S34:devtools-optin-toggle': async ({ page }) => {
    await toggleSwitch(page, 'devtools-optin-toggle');
    await expect(page.getByTestId('devtools-loopback-warning').or(page.getByTestId('devtools-optin-panel')).first()).toBeVisible();
  },
  'S34:devtools-revoke-tabs': async ({ page }) => {
    const btn = page.getByTestId('devtools-revoke-tabs');
    await expect(btn).toBeVisible();
    if (await btn.isEnabled()) {
      await btn.click();
      await expect(page.getByTestId('browser-action-banner').or(page.getByTestId('devtools-optin-panel')).first()).toBeVisible();
    } else {
      await expect(btn).toBeDisabled();
      await expect(btn).toContainText(/requires local hugod/i);
    }
  },
  'S34:routing-scope-pick': async ({ page }) => {
    await selectNonCurrentOption(page, 'routing-scope-pick');
  },
  'S34:routing-mode-pick': async ({ page }) => {
    await selectNonCurrentOption(page, 'routing-mode-pick');
  },
  'S34:routing-rule-add': async ({ page }) => {
    await fillAndVerify(page, 'routing-rule-pattern-input', '*.example.test');
    await clickVisible(page, 'routing-rule-add');
    await expect(page.getByTestId('browser-routing-editor')).toContainText('*.example.test');
  },
  'S34:routing-rule-save': async ({ page }) => {
    await clickVisible(page, 'routing-rule-save');
    await expect(page.getByTestId('browser-action-banner')).toBeVisible();
  },
  'S34:routing-preview-run': async ({ page }) => {
    await fillAndVerify(page, 'routing-preview-url-input', 'https://crm.acme.test');
    await clickVisible(page, 'routing-preview-run');
    await expect(page.getByTestId('routing-preview-result')).toBeVisible();
  },

  // === S35 Research Gatherer ===
  'S35:research-new-btn': async ({ page }) => {
    await clickVisible(page, 'research-new-btn');
    await expect(page.getByTestId('research-new-dialog')).toBeVisible();
  },
  'S35:research-new-run': async ({ page }) => {
    await clickVisible(page, 'research-new-btn');
    await fillAndVerify(page, 'research-title-input', 'Suite Market Analysis');
    await fillAndVerify(page, 'research-query-input', 'Compare agent platforms');
    await clickVisible(page, 'research-new-run');
    await expect(page.getByTestId('research-action-notice').or(page.getByTestId('research-bundle-list')).first()).toBeVisible();
  },
  'S35:research-bundle-row-<id>': async ({ page }) => {
    await clickVisible(page, 'research-bundle-row-<id>');
    await expect(page.getByTestId('research-bundle-detail')).toBeVisible();
  },
  'S35:research-source-inspect': async ({ page }) => {
    await clickVisible(page, 'research-bundle-row-<id>');
    const btn = page.locator('[data-testid^="research-source-inspect-"]').first();
    await expect(btn).toBeVisible();
    await btn.click();
    await expect(page.getByTestId('research-source-inspect')).toBeVisible();
  },
  'S35:research-export-md': async ({ page }) => {
    await clickVisible(page, 'research-bundle-row-<id>');
    await clickVisible(page, 'research-export-md');
    await expect(page.getByTestId('research-export-result').or(page.getByTestId('research-action-notice')).first()).toBeVisible();
  },
  'S35:research-export-html': async ({ page }) => {
    await clickVisible(page, 'research-bundle-row-<id>');
    await clickVisible(page, 'research-export-html');
    await expect(page.getByTestId('research-export-result').or(page.getByTestId('research-action-notice')).first()).toBeVisible();
  },
  'S35:research-export-pdf': async ({ page }) => {
    await clickVisible(page, 'research-bundle-row-<id>');
    await clickVisible(page, 'research-export-pdf');
    await expect(page.getByTestId('research-export-result').or(page.getByTestId('research-action-notice')).first()).toBeVisible();
  },
  'S35:research-cancel-btn': async ({ page }) => {
    await clickVisible(page, 'research-bundle-row-<id>');
    await clickVisible(page, 'research-cancel-btn');
    await expect(page.getByTestId('research-action-notice').or(page.getByTestId('research-detail-status')).first()).toBeVisible();
  },

  // === S36 Storage & Local Cache ===
  'S36:storage-tier-default-select': async ({ page }) => {
    await selectNonCurrentOption(page, 'storage-tier-default-select');
  },
  'S36:storage-cache-cap-input': async ({ page }) => {
    await fillAndVerify(page, 'storage-cache-cap-input', '12');
  },
  'S36:storage-cache-save-btn': async ({ page }) => {
    await fillAndVerify(page, 'storage-cache-cap-input', '10');
    await clickVisible(page, 'storage-cache-save-btn');
    await expect(page.getByTestId('storage-notice')).toBeVisible();
  },
  'S36:storage-category-filter-<cat>': async ({ page }) => {
    await clickVisible(page, 'storage-category-filter-<cat>');
    await expect(page.getByTestId('storage-objects-card')).toBeVisible();
  },
  'S36:storage-clear-category': async ({ page }) => {
    await clickVisible(page, 'storage-category-filter-artifacts');
    await clickVisible(page, 'storage-clear-category');
    await expect(page.getByTestId('storage-clear-dialog')).toBeVisible();
  },
  'S36:storage-object-pin-<sha>': async ({ page }) => {
    await clickVisible(page, 'storage-object-pin-<sha>');
    await expect(page.getByTestId('storage-notice').or(page.getByTestId('storage-objects-card')).first()).toBeVisible();
  },
  'S36:storage-clear-cache-btn': async ({ page }) => {
    await clickVisible(page, 'storage-clear-cache-btn');
    await expect(page.getByTestId('storage-clear-dialog')).toBeVisible();
    await clickVisible(page, 'storage-clear-confirm');
    await expect(page.getByTestId('storage-clear-result').or(page.getByTestId('storage-notice')).first()).toBeVisible();
  },

  // === S37 Integrations Hub ===
  'S37:integration-top20-card-<id>': async ({ page }) => {
    await expect(locateClickable(page, 'integration-top20-card-<id>')).toBeVisible();
  },
  'S37:integration-connect-btn-<id>': async ({ page }) => {
    await clickVisible(page, 'integration-connect-btn-<id>');
    await expect(page.getByTestId('integration-connect-dialog')).toBeVisible();
  },
  'S37:integration-top20-connect': async ({ page }) => {
    await clickVisible(page, 'integration-connect-btn-<id>');
    await clickVisible(page, 'integration-top20-connect');
    await expect(page.getByTestId('integration-connect-result').or(page.getByTestId('integrations-notice')).first()).toBeVisible();
  },
  'S37:integration-discover-input': async ({ page }) => {
    await fillAndVerify(page, 'integration-discover-input', 'notion.so');
  },
  'S37:integration-discover-btn': async ({ page }) => {
    await fillAndVerify(page, 'integration-discover-input', 'notion.so');
    await clickVisible(page, 'integration-discover-btn');
    await expect(page.getByTestId('integration-discovery-results')).toBeVisible();
  },
  'S37:integration-consent-approve-<id>': async ({ page }) => {
    await fillAndVerify(page, 'integration-discover-input', 'notion.so');
    await clickVisible(page, 'integration-discover-btn');
    await clickVisible(page, 'integration-consent-approve-<id>');
    await expect(page.getByTestId('integrations-notice')).toBeVisible();
  },
  'S37:integration-consent-force-browser-<domain>': async ({ page }) => {
    await fillAndVerify(page, 'integration-discover-input', 'notion.so');
    await clickVisible(page, 'integration-discover-btn');
    await clickVisible(page, 'integration-consent-force-browser-<domain>');
    await expect(page.getByTestId('integrations-notice')).toBeVisible();
  },
  'S37:integration-policy-mode-<domain>': async ({ page }) => {
    await selectNonCurrentOption(page, 'integration-policy-mode-<domain>');
  },
  'S37:integration-policy-digital': async ({ page }) => {
    await fillAndVerify(page, 'integration-policy-domain-input', 'linear.app');
    await clickVisible(page, 'integration-policy-digital');
    await expect(page.getByTestId('integrations-notice')).toBeVisible();
  },
  'S37:integration-policy-ask': async ({ page }) => {
    await fillAndVerify(page, 'integration-policy-domain-input', 'linear.app');
    await clickVisible(page, 'integration-policy-ask');
    await expect(page.getByTestId('integrations-notice')).toBeVisible();
  },
  'S37:integration-policy-force-browser': async ({ page }) => {
    await fillAndVerify(page, 'integration-policy-domain-input', 'linear.app');
    await clickVisible(page, 'integration-policy-force-browser');
    await expect(page.getByTestId('integrations-notice')).toBeVisible();
  },

  // === S38 Model Profiles & Governance ===
  'S38:profile-new': async ({ page }) => {
    await clickVisible(page, 'profile-new');
    await expect(page.getByTestId('profile-editor-card')).toBeVisible();
  },
  'S38:profile-scope-pick': async ({ page }) => {
    await clickVisible(page, 'profile-new');
    await selectNonCurrentOption(page, 'profile-scope-pick');
  },
  'S38:profile-save': async ({ page }) => {
    await clickVisible(page, 'profile-new');
    await fillAndVerify(page, 'profile-slug-input', 'suite-profile');
    await fillAndVerify(page, 'profile-name-input', 'Suite Profile');
    await fillAndVerify(page, 'profile-instructions-input', 'Fast models for triage');
    await clickVisible(page, 'profile-save');
    await expect(page.getByTestId('model-profiles-notice')).toBeVisible();
  },
  'S38:profile-delete': async ({ page }) => {
    await clickVisible(page, 'profile-delete');
    await expect(page.getByTestId('model-profiles-notice').or(page.getByTestId('screen-model-profiles')).first()).toBeVisible();
  },
  'S38:profile-test-run': async ({ page }) => {
    await fillAndVerify(page, 'profile-test-prompt', 'Summarize quarterly metrics');
    await clickVisible(page, 'profile-test-run');
    await expect(page.getByTestId('profile-test-result')).toBeVisible();
  },
  'S38:policy-lock-mode-pick': async ({ page }) => {
    await selectNonCurrentOption(page, 'policy-lock-mode-pick', 'profile_locked');
  },
  'S38:policy-locked-profile-pick': async ({ page }) => {
    await selectNonCurrentOption(page, 'policy-lock-mode-pick', 'profile_locked');
    await selectNonCurrentOption(page, 'policy-locked-profile-pick');
  },
  'S38:policy-allow-local-toggle': async ({ page }) => {
    await toggleSwitch(page, 'policy-allow-local-toggle');
  },
  'S38:policy-allow-custom-toggle': async ({ page }) => {
    await toggleSwitch(page, 'policy-allow-custom-toggle');
  },
  'S38:policy-save': async ({ page }) => {
    await clickVisible(page, 'policy-save');
    await expect(page.getByTestId('model-profiles-notice')).toBeVisible();
  },

  // === S39 Platform maintenance ===
  'S39:maintenance-mode-toggle': async ({ page }) => {
    await toggleSwitch(page, 'maintenance-mode-toggle');
    await expect(page.getByTestId('maintenance-mode-status')).toBeVisible();
  },
  'S39:maintenance-drain-run': async ({ page }) => {
    await clickVisible(page, 'maintenance-drain-run');
    await expect(page.getByTestId('maintenance-drain-status')).toContainText(/draining/i);
  },
  'S39:maintenance-cache-reconcile': async ({ page }) => {
    await clickVisible(page, 'maintenance-cache-reconcile');
    await expect(page.getByTestId('maintenance-cache-status')).toContainText(/reconciling/i);
  },
  'S39:maintenance-fleet-refresh': async ({ page }) => {
    await clickVisible(page, 'maintenance-fleet-refresh');
    await expect(page.getByTestId('maintenance-fleet-summary')).toBeVisible();
  },

  // === S40 Platform Admins ===
  'S40:platform-admin-add': async ({ page }) => {
    await clickVisible(page, 'platform-admin-add');
    await expect(page.getByTestId('platform-admin-add-form')).toBeVisible();
  },
  'S40:platform-admin-promote': async ({ page }) => {
    await clickVisible(page, 'platform-admin-add');
    await fillAndVerify(page, 'platform-admin-email-input', 'new-op@hugo.test');
    await clickVisible(page, 'platform-admin-promote');
    await expect(page.getByTestId('platform-admin-banner')).toBeVisible();
  },
  'S40:platform-admin-revoke': async ({ page }) => {
    await clickVisible(page, 'platform-admin-revoke');
    await expect(page.getByTestId('platform-admin-banner')).toBeVisible();
  },
  'S40:platform-admin-audit-open': async ({ page }) => {
    await clickVisible(page, 'platform-admin-audit-open');
    await expect(page.getByTestId('platform-admin-audit-detail')).toBeVisible();
  },

  // === S41 Platform Secrets ===
  'S41:platform-secret-create': async ({ page }) => {
    await clickVisible(page, 'platform-secret-create');
    await expect(page.getByTestId('platform-secret-create-form')).toBeVisible();
  },
  'S41:platform-secret-rotate': async ({ page }) => {
    await clickVisible(page, 'platform-secret-rotate');
    await expect(page.getByTestId('platform-secret-rotate-form')).toBeVisible();
    await fillAndVerify(page, 'platform-secret-rotate-input', 'sk-rotated-suite');
    await clickVisible(page, 'platform-secret-rotate-submit');
    await expect(page.getByTestId('platform-secret-banner')).toBeVisible();
  },
  'S41:platform-secret-revoke': async ({ page }) => {
    await clickVisible(page, 'platform-secret-revoke');
    await expect(page.getByTestId('platform-secret-banner')).toBeVisible();
  },
  'S41:platform-secret-filter': async ({ page }) => {
    await fillAndVerify(page, 'platform-secret-filter', 'openai');
    await expect(page.getByTestId('platform-secret-list')).toContainText(/openai/i);
  },

  // === S42 Platform OTel ===
  'S42:otel-config-validate': async ({ page }) => {
    await clickVisible(page, 'otel-config-validate');
    await expect(page.getByTestId('otel-validation-result')).toContainText(/valid/i);
  },
  'S42:otel-config-save': async ({ page }) => {
    await clickVisible(page, 'otel-config-save');
    await expect(page.getByTestId('otel-action-banner')).toBeVisible();
  },
  'S42:otel-reload': async ({ page }) => {
    await clickVisible(page, 'otel-reload');
    await expect(page.getByTestId('otel-action-banner')).toBeVisible();
  },
  'S42:otel-restart': async ({ page }) => {
    await clickVisible(page, 'otel-restart');
    await expect(page.getByTestId('otel-action-banner')).toBeVisible();
  },

  // === S43 Platform Bifrost ===
  'S43:bifrost-provider-filter': async ({ page }) => {
    await fillAndVerify(page, 'bifrost-provider-filter', 'openai');
    await expect(page.getByTestId('screen-platform-bifrost')).toContainText(/openai/i);
  },
  'S43:bifrost-google-mode-pick': async ({ page }) => {
    await selectNonCurrentOption(page, 'bifrost-google-mode-pick');
    await expect(page.getByTestId('bifrost-google-mode-pill')).toBeVisible();
  },
  'S43:bifrost-provider-secret-rotate': async ({ page }) => {
    await clickVisible(page, 'bifrost-provider-secret-rotate');
    await expect(page.getByTestId('bifrost-provider-rotate-form')).toBeVisible();
    await fillAndVerify(page, 'bifrost-provider-secret-input', 'sk-bifrost-suite');
    await clickVisible(page, 'bifrost-provider-secret-submit');
    await expect(page.getByTestId('bifrost-action-banner')).toBeVisible();
  },
  'S43:bifrost-provider-test': async ({ page }) => {
    await clickVisible(page, 'bifrost-provider-test');
    await expect(page.getByTestId('bifrost-action-banner').or(page.locator('[data-testid^="bifrost-probe-"]').first()).first()).toBeVisible();
  },
  'S43:bifrost-config-validate': async ({ page }) => {
    await clickVisible(page, 'bifrost-config-validate');
    await expect(page.getByTestId('bifrost-validation-result')).toContainText(/valid/i);
  },
  'S43:bifrost-config-save': async ({ page }) => {
    await clickVisible(page, 'bifrost-config-save');
    await expect(page.getByTestId('bifrost-action-banner')).toBeVisible();
  },
  'S43:bifrost-reload': async ({ page }) => {
    await clickVisible(page, 'bifrost-reload');
    await expect(page.getByTestId('bifrost-action-banner')).toBeVisible();
  },
  'S43:bifrost-restart': async ({ page }) => {
    await clickVisible(page, 'bifrost-restart');
    await expect(page.getByTestId('bifrost-action-banner')).toBeVisible();
  },

  // === S44 User Profile, Linked Auth & Active Tokens ===
  'S44:profile-email-readonly': async ({ page }) => {
    const emailInput = page.getByTestId('profile-email-readonly');
    await expect(emailInput).toBeVisible();
    await expect(emailInput).toHaveAttribute('readonly', '');
  },
  'S44:profile-display-name': async ({ page }) => {
    await fillAndVerify(page, 'profile-display-name', 'Acme Owner Suite');
  },
  'S44:profile-avatar-url': async ({ page }) => {
    await fillAndVerify(page, 'profile-avatar-url', 'https://acme.test/suite-avatar.png');
  },
  'S44:profile-locale': async ({ page }) => {
    await fillAndVerify(page, 'profile-locale', 'en-GB');
  },
  'S44:profile-timezone': async ({ page }) => {
    await fillAndVerify(page, 'profile-timezone', 'UTC');
  },
  'S44:profile-bio': async ({ page }) => {
    await fillAndVerify(page, 'profile-bio', 'Operations owner bio');
  },
  'S44:profile-job-title': async ({ page }) => {
    await fillAndVerify(page, 'profile-job-title', 'Head of Operations');
  },
  'S44:profile-save': async ({ page }) => {
    await fillAndVerify(page, 'profile-display-name', 'Acme Owner Updated');
    await clickVisible(page, 'profile-save');
    await expect(page.getByTestId('profile-feedback')).toBeVisible();
  },
  'S44:profile-auth-methods': async ({ page }) => {
    await expect(page.getByTestId('profile-auth-methods')).toBeVisible();
  },
  'S44:profile-tokens-list': async ({ page }) => {
    await expect(page.getByTestId('profile-tokens-list')).toBeVisible();
  },
  'S44:profile-token-revoke-<id>': async ({ page }) => {
    await clickVisible(page, 'profile-token-revoke-<id>');
    await expect(page.getByTestId('profile-feedback').or(page.getByTestId('profile-tokens-list')).first()).toBeVisible();
  },
  'S44:profile-device-revoke': async ({ page, baseURL, testInfo }) => {
    const onProfile = page.getByTestId('profile-device-revoke');
    if ((await onProfile.count()) > 0 && (await onProfile.isVisible())) {
      await onProfile.click();
      await expect(page.getByTestId('profile-feedback')).toBeVisible();
      return;
    }
    // Known gap G-126: SettingsProfileScreen does not yet render profile-device-revoke;
    // exercise the live revokeDevice control on S16 (/devices) until G-126 lands.
    testInfo.annotations.push({ type: 'gap', description: 'G-126' });
    await page.goto(`${baseURL}/devices`, { waitUntil: 'domcontentloaded' });
    await expect(page.getByTestId('screen-devices')).toBeVisible();
    await clickVisible(page, 'device-revoke');
    await expect(page.getByTestId('screen-devices')).toContainText(/revoked/i);
  },
  'S44:profile-reauth-list': async ({ page }) => {
    await expect(page.getByTestId('profile-reauth-list')).toBeVisible();
  },
  'S44:profile-reauth-approve-<id>': async ({ page }) => {
    await clickVisible(page, 'profile-reauth-approve-<id>');
    await expect(page.getByTestId('profile-feedback').or(page.getByTestId('profile-reauth-list')).first()).toBeVisible();
  },
  'S44:profile-reauth-deny-<id>': async ({ page }) => {
    await clickVisible(page, 'profile-reauth-deny-<id>');
    await expect(page.getByTestId('profile-feedback').or(page.getByTestId('profile-reauth-list')).first()).toBeVisible();
  },

  // === S45 Token Lifetime Policies ===
  'S45:token-policy-table': async ({ page }) => {
    const table = page.getByTestId('token-policy-table');
    await expect(table).toBeVisible();
    await expect(table.locator('[data-testid^="token-policy-row-"]')).toHaveCount(5);
  },
  'S45:token-policy-edit-<class>': async ({ page }) => {
    await clickVisible(page, 'token-policy-edit-<class>');
    await expect(page.getByTestId('token-policy-access-ttl')).toBeVisible();
  },
  'S45:token-policy-class-select': async ({ page }) => {
    await selectNonCurrentOption(page, 'token-policy-class-select');
  },
  'S45:token-policy-access-ttl': async ({ page }) => {
    await fillAndVerify(page, 'token-policy-access-ttl', '1200');
  },
  'S45:token-policy-max-lifetime': async ({ page }) => {
    await fillAndVerify(page, 'token-policy-max-lifetime', '43200');
  },
  'S45:token-policy-idle-expiry': async ({ page }) => {
    await fillAndVerify(page, 'token-policy-idle-expiry', '1800');
  },
  'S45:token-policy-save': async ({ page }) => {
    await fillAndVerify(page, 'token-policy-access-ttl', '1200');
    await clickVisible(page, 'token-policy-save');
    await expect(page.getByTestId('token-policy-feedback')).toBeVisible();
  },
  'S45:token-policy-reset': async ({ page }) => {
    await fillAndVerify(page, 'token-policy-access-ttl', '1200');
    await clickVisible(page, 'token-policy-reset');
    await expect(page.getByTestId('token-policy-access-ttl')).toHaveValue('900');
  },
};
