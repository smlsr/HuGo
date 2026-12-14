// Ticket: VER-A11Y-VISUAL
import crypto from 'node:crypto';
import fs from 'node:fs';
import http from 'node:http';
import https from 'node:https';
import type { AddressInfo } from 'node:net';
import path from 'node:path';
import { execFileSync } from 'node:child_process';
import type { Browser, BrowserContext, Page } from '@playwright/test';

function resolveVisualDir(): string {
  if (typeof __dirname === 'string' && fs.existsSync(path.join(__dirname, 'screens.ts'))) {
    return __dirname;
  }
  let cur = process.cwd();
  for (let i = 0; i < 6; i += 1) {
    const candidate = path.join(cur, 'tests', 'visual');
    if (fs.existsSync(path.join(candidate, 'screens.ts'))) {
      return candidate;
    }
    const parent = path.dirname(cur);
    if (parent === cur) break;
    cur = parent;
  }
  return path.resolve(process.cwd(), 'tests', 'visual');
}

export const VISUAL_DIR = resolveVisualDir();
export const REPO_ROOT = path.resolve(VISUAL_DIR, '..', '..');
export const BASELINES_PATH = path.join(VISUAL_DIR, 'baselines', 'screens.baseline.json');
export const LIVE_BASELINES_PATH = path.join(VISUAL_DIR, 'baselines', 'screens.live.baseline.json');
export const TOKENS_CSS_PATH = path.join(REPO_ROOT, 'packages', 'tokens', 'dist', 'tokens.css');

export function resolveBaselinesPath(mode: ResolvedVisualMode): string {
  return mode === 'live' ? LIVE_BASELINES_PATH : BASELINES_PATH;
}

export function shouldIgnoreHTTPSErrors(): boolean {
  const raw = (process.env.PW_IGNORE_HTTPS_ERRORS ?? '1').trim().toLowerCase();
  return raw !== '0' && raw !== 'false' && raw !== 'no';
}

export function annotateVisualCase(
  testInfo: { annotations: Array<{ type: string; description?: string }> },
  meta: { caseId: string; persona: string; url: string; area: string },
): void {
  testInfo.annotations.push(
    { type: 'hugo.case', description: meta.caseId },
    { type: 'hugo.persona', description: meta.persona },
    { type: 'hugo.url', description: meta.url },
    { type: 'hugo.area', description: meta.area },
  );
}

export const SEEDED_IDS = {
  botId: '01J0SEED0000000000000B0T01',
  conversationId: '01J0SEED000000000000C0NV01',
  computerId: '01J0SEED000000000000CMP001',
  channelId: '01J0SEED0000000000000CH001',
  boardId: '01J0SEED000000000000BRD001',
  topicId: '01J0SEED000000000000BTP001',
  runId: '01J0SEED000000000000RVN002',
} as const;

export type VisualTheme = 'dark' | 'light' | 'high-contrast';
export const VISUAL_THEMES: readonly VisualTheme[] = ['dark', 'light', 'high-contrast'] as const;

export type VisualPersona = 'public' | 'owner@acme.test' | 'operator@hugo.test';
export type StatusTone = 'ok' | 'warn' | 'error' | 'info' | 'idle';

export interface VisualScreenSpec {
  readonly id: string;
  readonly slug: string;
  readonly title: string;
  readonly route: string;
  readonly testId: string;
  readonly persona: VisualPersona;
  readonly statusTone: StatusTone;
  readonly statusLabel: string;
  readonly primaryControlTestId: string;
  readonly primaryControlLabel: string;
}

export const WEB_SCREENS: readonly VisualScreenSpec[] = [
  { id: 'S01', slug: 'login', title: 'Sign in', route: '/login', testId: 'screen-login', persona: 'public', statusTone: 'info', statusLabel: 'SSO ready', primaryControlTestId: 'login-sso', primaryControlLabel: 'Sign in with SSO' },
  { id: 'S02', slug: 'roster', title: 'Roster', route: '/', testId: 'screen-roster', persona: 'owner@acme.test', statusTone: 'ok', statusLabel: 'Ready', primaryControlTestId: 'roster-new-bot', primaryControlLabel: 'New bot' },
  { id: 'S03', slug: 'chat', title: 'Chat', route: `/bots/${SEEDED_IDS.botId}/c/${SEEDED_IDS.conversationId}`, testId: 'screen-chat', persona: 'owner@acme.test', statusTone: 'ok', statusLabel: 'Connected', primaryControlTestId: 'composer-send', primaryControlLabel: 'Send message' },
  { id: 'S04', slug: 'approval-cards', title: 'Approval and question cards', route: `/bots/${SEEDED_IDS.botId}/c/${SEEDED_IDS.conversationId}#card`, testId: 'screen-chat', persona: 'owner@acme.test', statusTone: 'warn', statusLabel: 'Needs approval', primaryControlTestId: 'approval-allow-once', primaryControlLabel: 'Allow once' },
  { id: 'S05', slug: 'bot-panel', title: 'Bot panel', route: `/bots/${SEEDED_IDS.botId}/panel`, testId: 'screen-bot-panel', persona: 'owner@acme.test', statusTone: 'ok', statusLabel: 'Configured', primaryControlTestId: 'bot-mode-pick', primaryControlLabel: 'Approval mode' },
  { id: 'S06', slug: 'create-bot', title: 'Create a bot', route: '/bots/new', testId: 'screen-create-bot', persona: 'owner@acme.test', statusTone: 'info', statusLabel: 'Draft', primaryControlTestId: 'newbot-accept', primaryControlLabel: 'Create bot' },
  { id: 'S07', slug: 'live-computer', title: 'Live computer', route: `/computers/${SEEDED_IDS.computerId}/live`, testId: 'screen-live-computer', persona: 'owner@acme.test', statusTone: 'ok', statusLabel: 'Running', primaryControlTestId: 'screen-takeover', primaryControlLabel: 'Take over' },
  { id: 'S08', slug: 'terminal-files', title: 'Terminal and files', route: `/computers/${SEEDED_IDS.computerId}/tools`, testId: 'screen-terminal-files', persona: 'owner@acme.test', statusTone: 'ok', statusLabel: 'Session active', primaryControlTestId: 'file-upload', primaryControlLabel: 'Upload file' },
  { id: 'S09', slug: 'teach', title: 'Teach a task', route: `/bots/${SEEDED_IDS.botId}/teach`, testId: 'screen-teach', persona: 'owner@acme.test', statusTone: 'idle', statusLabel: 'Idle', primaryControlTestId: 'teach-start', primaryControlLabel: 'Start recording' },
  { id: 'S10', slug: 'approvals', title: 'Approvals inbox', route: '/approvals', testId: 'screen-approvals', persona: 'owner@acme.test', statusTone: 'warn', statusLabel: '2 pending', primaryControlTestId: 'inbox-bulk-allow', primaryControlLabel: 'Bulk allow' },
  { id: 'S11', slug: 'routines', title: 'Routines', route: '/routines', testId: 'screen-routines', persona: 'owner@acme.test', statusTone: 'ok', statusLabel: 'Scheduled', primaryControlTestId: 'routine-new', primaryControlLabel: 'New routine' },
  { id: 'S12', slug: 'skills', title: 'Skills', route: '/skills', testId: 'screen-skills', persona: 'owner@acme.test', statusTone: 'ok', statusLabel: 'Active', primaryControlTestId: 'skill-new', primaryControlLabel: 'New skill' },
  { id: 'S13', slug: 'plugins', title: 'Plugins and registry', route: '/plugins', testId: 'screen-plugins', persona: 'owner@acme.test', statusTone: 'ok', statusLabel: 'Verified', primaryControlTestId: 'plugin-install', primaryControlLabel: 'Install plugin' },
  { id: 'S14', slug: 'mcp', title: 'MCP servers', route: '/mcp', testId: 'screen-mcp', persona: 'owner@acme.test', statusTone: 'ok', statusLabel: 'Connected', primaryControlTestId: 'mcp-test', primaryControlLabel: 'Test server' },
  { id: 'S15', slug: 'companions', title: 'Companions', route: '/companions', testId: 'screen-companions', persona: 'owner@acme.test', statusTone: 'ok', statusLabel: '2 of 3 active', primaryControlTestId: 'companion-new', primaryControlLabel: 'New companion' },
  { id: 'S16', slug: 'devices', title: 'Devices', route: '/devices', testId: 'screen-devices', persona: 'owner@acme.test', statusTone: 'ok', statusLabel: 'Linked', primaryControlTestId: 'device-approve', primaryControlLabel: 'Approve device' },
  { id: 'S17', slug: 'models', title: 'Models and inference', route: '/models', testId: 'screen-models', persona: 'owner@acme.test', statusTone: 'ok', statusLabel: 'Catalog ready', primaryControlTestId: 'engine-add-key', primaryControlLabel: 'Add engine key' },
  { id: 'S18', slug: 'memory', title: 'Memory', route: `/bots/${SEEDED_IDS.botId}/memory`, testId: 'screen-memory', persona: 'owner@acme.test', statusTone: 'ok', statusLabel: 'Synced', primaryControlTestId: 'memory-save', primaryControlLabel: 'Save memory' },
  { id: 'S19', slug: 'channel', title: 'Channel', route: `/channels/${SEEDED_IDS.channelId}`, testId: 'screen-channel', persona: 'owner@acme.test', statusTone: 'ok', statusLabel: 'Lead routing', primaryControlTestId: 'channel-send', primaryControlLabel: 'Send to channel' },
  { id: 'S20', slug: 'audit', title: 'Activity and audit', route: '/audit', testId: 'screen-audit', persona: 'owner@acme.test', statusTone: 'ok', statusLabel: 'Chain valid', primaryControlTestId: 'audit-export', primaryControlLabel: 'Export CSV' },
  { id: 'S21', slug: 'health', title: 'System Health & Build Versions', route: '/health', testId: 'system-health-page', persona: 'public', statusTone: 'ok', statusLabel: 'All up', primaryControlTestId: 'system-health-refresh', primaryControlLabel: 'Refresh health' },
  { id: 'S22', slug: 'settings', title: 'Account and settings', route: '/settings', testId: 'screen-settings', persona: 'owner@acme.test', statusTone: 'ok', statusLabel: 'Active session', primaryControlTestId: 'settings-theme', primaryControlLabel: 'Switch theme' },
  { id: 'S23', slug: 'portal-billing', title: 'Billing and usage', route: '/portal/billing', testId: 'screen-portal-billing', persona: 'owner@acme.test', statusTone: 'ok', statusLabel: 'Funded', primaryControlTestId: 'billing-buy', primaryControlLabel: 'Buy credits' },
  { id: 'S24', slug: 'portal-plan', title: 'Plan and limits', route: '/portal/plan', testId: 'screen-portal-plan', persona: 'owner@acme.test', statusTone: 'info', statusLabel: 'Pro plan', primaryControlTestId: 'plan-upgrade', primaryControlLabel: 'Upgrade plan' },
  { id: 'S25', slug: 'portal-members', title: 'Members and roles', route: '/portal/members', testId: 'screen-portal-members', persona: 'owner@acme.test', statusTone: 'ok', statusLabel: '5 active', primaryControlTestId: 'member-invite', primaryControlLabel: 'Invite member' },
  { id: 'S26', slug: 'portal-sso', title: 'SSO providers', route: '/portal/sso', testId: 'screen-portal-sso', persona: 'owner@acme.test', statusTone: 'ok', statusLabel: 'OIDC enabled', primaryControlTestId: 'oidc-new', primaryControlLabel: 'Add OIDC provider' },
  { id: 'S27', slug: 'portal-policies', title: 'Approval policies', route: '/portal/policies', testId: 'screen-portal-policies', persona: 'owner@acme.test', statusTone: 'ok', statusLabel: 'Enforcing', primaryControlTestId: 'policy-save', primaryControlLabel: 'Save rules' },
  { id: 'S28', slug: 'portal-publisher', title: 'Publisher console', route: '/portal/publisher', testId: 'screen-portal-publisher', persona: 'owner@acme.test', statusTone: 'ok', statusLabel: 'Namespace verified', primaryControlTestId: 'publish-upload', primaryControlLabel: 'Publish version' },
  { id: 'S29', slug: 'operator', title: 'Operator console', route: '/operator', testId: 'screen-operator', persona: 'operator@hugo.test', statusTone: 'ok', statusLabel: 'Fleet healthy', primaryControlTestId: 'plan-save', primaryControlLabel: 'Save plan' },
  { id: 'S30', slug: 'link', title: 'Link a device', route: '/link', testId: 'screen-link', persona: 'owner@acme.test', statusTone: 'info', statusLabel: 'Ready to pair', primaryControlTestId: 'link-code-submit', primaryControlLabel: 'Approve link' },
  { id: 'S31', slug: 'assignments', title: 'A2A Delegation Board', route: '/assignments', testId: 'screen-assignments', persona: 'owner@acme.test', statusTone: 'info', statusLabel: 'Working', primaryControlTestId: 'assignment-filter-status', primaryControlLabel: 'Filter status' },
  { id: 'S32', slug: 'credentials', title: 'Credentials & Saved Logins Vault', route: '/credentials', testId: 'screen-credentials', persona: 'owner@acme.test', statusTone: 'ok', statusLabel: 'Encrypted', primaryControlTestId: 'credential-new', primaryControlLabel: 'New credential' },
  { id: 'S33', slug: 'knowledge', title: 'Knowledge Hub & Learning Proposals', route: '/knowledge', testId: 'screen-knowledge', persona: 'owner@acme.test', statusTone: 'warn', statusLabel: '1 proposal', primaryControlTestId: 'knowledge-save', primaryControlLabel: 'Save entry' },
  { id: 'S34', slug: 'browser-backends', title: 'Browser Backends & Routing', route: '/browser-backends', testId: 'screen-browser-backends', persona: 'owner@acme.test', statusTone: 'ok', statusLabel: 'Auto routing', primaryControlTestId: 'browser-backend-add', primaryControlLabel: 'Add backend' },
  { id: 'S35', slug: 'research', title: 'Research Gatherer', route: '/research', testId: 'screen-research', persona: 'owner@acme.test', statusTone: 'ok', statusLabel: 'Bundle ready', primaryControlTestId: 'research-new-btn', primaryControlLabel: 'New research' },
  { id: 'S36', slug: 'storage', title: 'Storage & Local Cache', route: '/storage', testId: 'screen-storage', persona: 'owner@acme.test', statusTone: 'ok', statusLabel: 'Within quota', primaryControlTestId: 'storage-cache-save-btn', primaryControlLabel: 'Save storage policy' },
  { id: 'S37', slug: 'integrations', title: 'Integrations Hub', route: '/integrations', testId: 'screen-integrations', persona: 'owner@acme.test', statusTone: 'ok', statusLabel: '20 templates', primaryControlTestId: 'integration-discover-btn', primaryControlLabel: 'Discover integrations' },
  { id: 'S38', slug: 'model-profiles', title: 'Model Profiles & Governance', route: '/models/profiles', testId: 'screen-model-profiles', persona: 'owner@acme.test', statusTone: 'ok', statusLabel: 'Curated policy', primaryControlTestId: 'profile-new', primaryControlLabel: 'New profile' },
  { id: 'S39', slug: 'platform-maintenance', title: 'Platform maintenance', route: '/admin/platform/maintenance', testId: 'screen-platform-maintenance', persona: 'operator@hugo.test', statusTone: 'ok', statusLabel: 'Normal mode', primaryControlTestId: 'maintenance-fleet-refresh', primaryControlLabel: 'Refresh fleet' },
  { id: 'S40', slug: 'platform-admins', title: 'Platform Admins', route: '/admin/platform/admins', testId: 'screen-platform-admins', persona: 'operator@hugo.test', statusTone: 'ok', statusLabel: 'Protected', primaryControlTestId: 'platform-admin-add', primaryControlLabel: 'Add platform admin' },
  { id: 'S41', slug: 'platform-secrets', title: 'Platform secrets', route: '/admin/platform/secrets', testId: 'screen-platform-secrets', persona: 'operator@hugo.test', statusTone: 'ok', statusLabel: 'Masked', primaryControlTestId: 'platform-secret-create', primaryControlLabel: 'Create secret ref' },
  { id: 'S42', slug: 'platform-otel', title: 'Platform OTel', route: '/admin/platform/otel', testId: 'screen-platform-otel', persona: 'operator@hugo.test', statusTone: 'ok', statusLabel: 'Collector healthy', primaryControlTestId: 'otel-config-validate', primaryControlLabel: 'Validate config' },
  { id: 'S43', slug: 'platform-bifrost', title: 'Platform Bifrost', route: '/admin/platform/bifrost', testId: 'screen-platform-bifrost', persona: 'operator@hugo.test', statusTone: 'ok', statusLabel: 'Router healthy', primaryControlTestId: 'bifrost-config-validate', primaryControlLabel: 'Validate routing' },
  { id: 'S44', slug: 'settings-profile', title: 'User Profile & Active Tokens', route: '/settings/profile', testId: 'screen-settings-profile', persona: 'owner@acme.test', statusTone: 'ok', statusLabel: 'Verified email', primaryControlTestId: 'profile-save', primaryControlLabel: 'Save profile' },
  { id: 'S45', slug: 'portal-token-policies', title: 'Token Lifetime Policies & Re-Auth Governance', route: '/portal/token-policies', testId: 'screen-portal-token-policies', persona: 'owner@acme.test', statusTone: 'ok', statusLabel: 'Bounded', primaryControlTestId: 'token-policy-save', primaryControlLabel: 'Save policy' },
  { id: 'S46', slug: 'prompts', title: 'Prompt Studio & Prompt Pack Inspector', route: '/settings/prompts', testId: 'screen-prompts', persona: 'owner@acme.test', statusTone: 'ok', statusLabel: 'Pack verified', primaryControlTestId: 'prompt-preview-run', primaryControlLabel: 'Preview prompt' },
  { id: 'S47', slug: 'boards', title: 'Message Boards', route: '/boards', testId: 'screen-boards', persona: 'owner@acme.test', statusTone: 'ok', statusLabel: 'Account All', primaryControlTestId: 'board-create', primaryControlLabel: 'New board' },
  { id: 'S48', slug: 'board-topic', title: 'Board Topic', route: `/boards/${SEEDED_IDS.boardId}/topics/${SEEDED_IDS.topicId}`, testId: 'screen-board-topic', persona: 'owner@acme.test', statusTone: 'info', statusLabel: 'Ready', primaryControlTestId: 'board-post-send', primaryControlLabel: 'Post reply' },
  { id: 'S49', slug: 'agent-dms', title: 'Agent DMs & Peer Requests', route: `/bots/${SEEDED_IDS.botId}/dms`, testId: 'screen-agent-dms', persona: 'owner@acme.test', statusTone: 'warn', statusLabel: 'Approve requests', primaryControlTestId: 'dm-new', primaryControlLabel: 'New DM' },
  { id: 'S50', slug: 'kv-calendar', title: 'Bot KV & Calendar', route: `/bots/${SEEDED_IDS.botId}/memory/kv`, testId: 'screen-kv-calendar', persona: 'owner@acme.test', statusTone: 'ok', statusLabel: 'Synced', primaryControlTestId: 'kv-edit-save', primaryControlLabel: 'Save entry' },
  { id: 'S51', slug: 'run-transfer', title: 'Run Transfer & Attachments', route: `/runs/${SEEDED_IDS.runId}`, testId: 'screen-run-transfer', persona: 'owner@acme.test', statusTone: 'ok', statusLabel: 'Resumed', primaryControlTestId: 'run-transfer-open', primaryControlLabel: 'Transfer run' },
] as const;

export interface BuildInfoStamp {
  readonly version: string;
  readonly commit: string;
}

let cachedBuildInfo: BuildInfoStamp | null = null;

export function resolveBuildInfoStamp(): BuildInfoStamp {
  if (cachedBuildInfo) {
    return cachedBuildInfo;
  }
  const scriptPath = path.join(REPO_ROOT, 'scripts', 'buildinfo.sh');
  if (fs.existsSync(scriptPath)) {
    try {
      const stdout = execFileSync('bash', [scriptPath, '--env'], {
        cwd: REPO_ROOT,
        encoding: 'utf8',
        stdio: ['ignore', 'pipe', 'ignore'],
      });
      const envMap: Record<string, string> = {};
      for (const rawLine of stdout.split('\n')) {
        const line = rawLine.trim();
        if (!line || !line.includes('=')) continue;
        const idx = line.indexOf('=');
        const key = line.slice(0, idx).trim();
        const val = line.slice(idx + 1).trim().replace(/^["']|["']$/g, '');
        envMap[key] = val;
      }
      if (envMap.VERSION && envMap.COMMIT_HASH) {
        cachedBuildInfo = { version: envMap.VERSION, commit: envMap.COMMIT_HASH };
        return cachedBuildInfo;
      }
    } catch {
      // Fall back to VERSION file if git metadata is unavailable in a minimal container.
    }
  }
  const baseVersion = fs.readFileSync(path.join(REPO_ROOT, 'VERSION'), 'utf8').trim();
  cachedBuildInfo = { version: `${baseVersion}.0.dev`, commit: 'dev' };
  return cachedBuildInfo;
}

export function emitVisualEvent(params: {
  outcome: string;
  msg: string;
  level?: 'info' | 'warn' | 'error';
  accountId?: string;
  botId?: string;
  runId?: string;
}): void {
  if (process.env.HUGO_LOG_JSON !== '1') {
    return;
  }
  const info = resolveBuildInfoStamp();
  const record = {
    ts: new Date().toISOString(),
    level: params.level ?? 'info',
    msg: params.msg,
    event: 'ver.ver_a11y_visual',
    service: 'hugo-visual-suite',
    version: info.version,
    commit: info.commit,
    trace_id: crypto.randomBytes(16).toString('hex'),
    span_id: crypto.randomBytes(8).toString('hex'),
    account_id: params.accountId ?? '',
    bot_id: params.botId ?? '',
    run_id: params.runId ?? crypto.randomBytes(8).toString('hex'),
    outcome: params.outcome,
  };
  process.stderr.write(`${JSON.stringify(record)}\n`);
}

export interface ThemeTokenPalette {
  readonly colorScheme: string;
  readonly surfaceCanvas: string;
  readonly surfaceCard: string;
  readonly inkPrimary: string;
  readonly inkSecondary: string;
  readonly inkFocusRing: string;
  readonly statusOk: string;
  readonly statusError: string;
}

function parseBlockTokens(cssText: string, selectorHeader: string): Record<string, string> {
  const start = cssText.indexOf(selectorHeader);
  if (start === -1) {
    throw new Error(`Selector block "${selectorHeader}" not found in ${TOKENS_CSS_PATH}`);
  }
  const openBrace = cssText.indexOf('{', start);
  const closeBrace = cssText.indexOf('}', openBrace);
  if (openBrace === -1 || closeBrace === -1) {
    throw new Error(`Malformed CSS block for "${selectorHeader}" in ${TOKENS_CSS_PATH}`);
  }
  const body = cssText.slice(openBrace + 1, closeBrace);
  const map: Record<string, string> = {};
  for (const rawLine of body.split('\n')) {
    const line = rawLine.trim();
    if (!line || line.startsWith('/*')) continue;
    const colon = line.indexOf(':');
    if (colon === -1) continue;
    const key = line.slice(0, colon).trim();
    const val = line.slice(colon + 1).replace(/;$/, '').trim();
    map[key] = val;
  }
  return map;
}

export function loadExpectedThemePalettes(): Record<VisualTheme, ThemeTokenPalette> {
  const css = fs.readFileSync(TOKENS_CSS_PATH, 'utf8');
  const buildPalette = (theme: VisualTheme): ThemeTokenPalette => {
    const header =
      theme === 'dark'
        ? ':root,\n[data-theme="dark"]'
        : `[data-theme="${theme}"]`;
    const tokens = parseBlockTokens(css, header);
    return {
      colorScheme: tokens['color-scheme'] ?? '',
      surfaceCanvas: (tokens['--hugo-surface-canvas'] ?? '').toUpperCase(),
      surfaceCard: (tokens['--hugo-surface-card'] ?? '').toUpperCase(),
      inkPrimary: (tokens['--hugo-ink-primary'] ?? '').toUpperCase(),
      inkSecondary: (tokens['--hugo-ink-secondary'] ?? '').toUpperCase(),
      inkFocusRing: (tokens['--hugo-ink-focus-ring'] ?? '').toUpperCase(),
      statusOk: (tokens['--hugo-status-ok'] ?? '').toUpperCase(),
      statusError: (tokens['--hugo-status-error'] ?? '').toUpperCase(),
    };
  };
  return {
    dark: buildPalette('dark'),
    light: buildPalette('light'),
    'high-contrast': buildPalette('high-contrast'),
  };
}

function toneCssVars(tone: StatusTone): { fg: string; bg: string } {
  switch (tone) {
    case 'ok':
      return { fg: 'var(--hugo-status-ok)', bg: 'var(--hugo-status-ok-surface)' };
    case 'warn':
      return { fg: 'var(--hugo-status-warn)', bg: 'var(--hugo-status-warn-surface)' };
    case 'error':
      return { fg: 'var(--hugo-status-error)', bg: 'var(--hugo-status-error-surface)' };
    case 'info':
      return { fg: 'var(--hugo-status-info)', bg: 'var(--hugo-status-info-surface)' };
    case 'idle':
      return { fg: 'var(--hugo-status-idle)', bg: 'var(--hugo-status-idle-surface)' };
    default: {
      const _exhaustive: never = tone;
      return _exhaustive;
    }
  }
}

function escapeHtml(raw: string): string {
  return raw
    .replaceAll('&', '&amp;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;')
    .replaceAll("'", '&#39;');
}

function renderScreenHtml(screen: VisualScreenSpec, version: string): string {
  const { fg, bg } = toneCssVars(screen.statusTone);
  const showNav = screen.persona !== 'public';
  const navHtml = showNav
    ? `<nav aria-label="Primary navigation" data-testid="shell-nav" class="shell-nav">
        <a href="/" data-testid="nav-roster">Roster</a>
        <a href="/approvals" data-testid="nav-approvals">Approvals</a>
        <a href="/routines" data-testid="nav-routines">Routines</a>
        <a href="/skills" data-testid="nav-skills">Skills</a>
        <a href="/settings" data-testid="nav-settings">Settings</a>
      </nav>`
    : '';

  const formHtml =
    screen.id === 'S01' || screen.id === 'S06' || screen.id === 'S30'
      ? `<div class="form-row">
          <label for="primary-input-${screen.id}">Identifier</label>
          <input id="primary-input-${screen.id}" type="text" value="acme" />
        </div>`
      : '';

  return `<!doctype html>
<html lang="en" data-theme="dark">
<head>
  <meta charset="UTF-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1.0" />
  <title>HuGo — ${escapeHtml(screen.id)} ${escapeHtml(screen.title)}</title>
  <link rel="stylesheet" href="/tokens.css" />
  <style>
    * { box-sizing: border-box; }
    body {
      margin: 0;
      min-height: 100vh;
      display: flex;
      flex-direction: column;
      background-color: var(--hugo-surface-canvas);
      color: var(--hugo-ink-primary);
      font-family: var(--hugo-type-font-sans);
      font-size: var(--hugo-type-body-size);
      line-height: var(--hugo-type-body-line-height);
    }
    header.shell-header {
      display: flex;
      align-items: center;
      justify-content: space-between;
      padding: 12px 24px;
      background-color: var(--hugo-surface-sidebar);
      border-bottom: 1px solid var(--hugo-fill-border);
    }
    header.shell-header a, nav.shell-nav a, footer.shell-footer a {
      color: var(--hugo-ink-primary);
      text-decoration: underline;
    }
    .shell-body {
      display: flex;
      flex: 1;
    }
    nav.shell-nav {
      width: 220px;
      padding: 16px;
      display: flex;
      flex-direction: column;
      gap: 8px;
      background-color: var(--hugo-surface-sidebar);
      border-right: 1px solid var(--hugo-fill-border);
    }
    main {
      flex: 1;
      padding: 24px;
    }
    .screen-card {
      background-color: var(--hugo-surface-card);
      border: 1px solid var(--hugo-fill-border-strong);
      border-radius: var(--hugo-radius-md);
      padding: 20px;
      display: flex;
      flex-direction: column;
      gap: 16px;
      max-width: 880px;
    }
    .screen-header {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 12px;
    }
    h1 {
      margin: 0;
      font-size: var(--hugo-type-heading-size);
      line-height: var(--hugo-type-heading-line-height);
      font-weight: var(--hugo-type-heading-weight);
      color: var(--hugo-ink-primary);
    }
    p.desc {
      margin: 0;
      color: var(--hugo-ink-secondary);
    }
    .status-pill {
      display: inline-flex;
      align-items: center;
      gap: 6px;
      padding: 4px 10px;
      border-radius: var(--hugo-radius-pill);
      border: 1px solid ${fg};
      background-color: ${bg};
      color: ${fg};
      font-size: var(--hugo-type-caption-size);
      font-weight: 600;
    }
    .status-dot {
      display: inline-block;
      width: 8px;
      height: 8px;
      border-radius: 9999px;
      background-color: ${fg};
    }
    .actions {
      display: flex;
      align-items: center;
      gap: 12px;
    }
    button.primary-btn {
      padding: 8px 14px;
      border-radius: var(--hugo-radius-md);
      border: 1px solid var(--hugo-fill-border-strong);
      background-color: var(--hugo-fill-control);
      color: var(--hugo-ink-primary);
      font-size: var(--hugo-type-body-size);
      font-weight: 600;
      cursor: pointer;
    }
    button:focus-visible, a:focus-visible, input:focus-visible {
      outline: 2px solid var(--hugo-ink-focus-ring);
      outline-offset: 2px;
    }
    .form-row {
      display: flex;
      flex-direction: column;
      gap: 6px;
      max-width: 360px;
    }
    .form-row input {
      padding: 8px 10px;
      border-radius: var(--hugo-radius-sm);
      border: 1px solid var(--hugo-fill-border-strong);
      background-color: var(--hugo-surface-elevated);
      color: var(--hugo-ink-primary);
    }
    footer.shell-footer {
      display: flex;
      align-items: center;
      justify-content: space-between;
      padding: 10px 24px;
      border-top: 1px solid var(--hugo-fill-border);
      background-color: var(--hugo-surface-sidebar);
      font-size: var(--hugo-type-caption-size);
      color: var(--hugo-ink-secondary);
    }
  </style>
</head>
<body class="hugo-ui-root">
  <header class="shell-header" data-testid="shell-header">
    <a href="/" data-testid="shell-brand">HUGO</a>
    <div class="actions">
      <button type="button" class="primary-btn" data-testid="cmdk-open">Command palette</button>
    </div>
  </header>
  <div class="shell-body">
    ${navHtml}
    <main data-testid="shell-main">
      <section data-testid="${escapeHtml(screen.testId)}" data-screen-id="${escapeHtml(screen.id)}" class="screen-card">
        <div class="screen-header">
          <div>
            <h1>${escapeHtml(screen.title)}</h1>
            <p class="desc">${escapeHtml(screen.id)} · ${escapeHtml(screen.route)}</p>
          </div>
          <span role="status" data-tone="${escapeHtml(screen.statusTone)}" data-testid="screen-status-pill" class="status-pill">
            <span aria-hidden="true" class="status-dot"></span>
            <span>${escapeHtml(screen.statusLabel)}</span>
          </span>
        </div>
        ${formHtml}
        <div class="actions">
          <button type="button" class="primary-btn" data-testid="${escapeHtml(screen.primaryControlTestId)}">${escapeHtml(screen.primaryControlLabel)}</button>
        </div>
      </section>
    </main>
  </div>
  <footer class="shell-footer" data-testid="app-version-footer">
    <span>HuGo Visual Harness</span>
    <a href="/health" data-testid="ui-version">v${escapeHtml(version)}</a>
  </footer>
</body>
</html>`;
}

function renderColorOnlyStatusFixtureHtml(version: string): string {
  return `<!doctype html>
<html lang="en" data-theme="dark">
<head>
  <meta charset="UTF-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1.0" />
  <title>HuGo — Color-Only Status Fixture</title>
  <link rel="stylesheet" href="/tokens.css" />
  <style>
    body {
      margin: 0;
      padding: 24px;
      background-color: var(--hugo-surface-canvas);
      color: var(--hugo-ink-primary);
      font-family: var(--hugo-type-font-sans);
    }
    .sr-only {
      position: absolute;
      width: 1px;
      height: 1px;
      padding: 0;
      margin: -1px;
      overflow: hidden;
      clip: rect(0, 0, 0, 0);
      white-space: nowrap;
      border: 0;
    }
  </style>
</head>
<body>
  <main>
    <h1>Status Accessibility Fixture</h1>
    <p>Negative test fixture for AC-2: status shown by colour alone must fail axe.</p>
    <div id="status-host">
      <span
        role="status"
        data-testid="color-only-status"
        data-tone="error"
        style="display:inline-block;width:14px;height:14px;border-radius:9999px;background-color:#F87171;"
      ></span>
      <span
        role="status"
        data-testid="color-only-sr-status"
        data-tone="warn"
        style="display:inline-block;width:14px;height:14px;border-radius:9999px;background-color:#F5B841;"
      ><span class="sr-only">Warning</span></span>
    </div>
  </main>
  <footer data-testid="app-version-footer">
    <a href="/health" data-testid="ui-version">v${escapeHtml(version)}</a>
  </footer>
</body>
</html>`;
}

export interface HermeticVisualServer {
  readonly baseURL: string;
  close(): Promise<void>;
}

export async function startHermeticVisualServer(): Promise<HermeticVisualServer> {
  const tokensCss = fs.readFileSync(TOKENS_CSS_PATH, 'utf8');
  const buildInfo = resolveBuildInfoStamp();
  const screensByPath = new Map<string, VisualScreenSpec>();
  for (const screen of WEB_SCREENS) {
    const pathname = screen.route.split('#')[0] || '/';
    if (!screensByPath.has(pathname)) {
      screensByPath.set(pathname, screen);
    }
  }
  const approvalScreen = WEB_SCREENS.find((s) => s.id === 'S04')!;

  const server = http.createServer((req, res) => {
    const reqUrl = new URL(req.url || '/', 'http://127.0.0.1');
    if (reqUrl.pathname === '/tokens.css') {
      res.writeHead(200, { 'Content-Type': 'text/css; charset=utf-8' });
      res.end(tokensCss);
      return;
    }
    if (reqUrl.pathname === '/a11y-fixture/color-only-status') {
      res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
      res.end(renderColorOnlyStatusFixtureHtml(buildInfo.version));
      return;
    }
    if (reqUrl.pathname === '/api/v1/healthz') {
      res.writeHead(200, {
        'Content-Type': 'application/json; charset=utf-8',
        'X-Hugo-Version': buildInfo.version,
        'X-Hugo-Commit': buildInfo.commit,
      });
      res.end(JSON.stringify({ ok: true, version: buildInfo.version, commit: buildInfo.commit }));
      return;
    }

    const screenIdHint = reqUrl.searchParams.get('screen');
    let screen = screenIdHint ? WEB_SCREENS.find((s) => s.id === screenIdHint) : undefined;
    if (!screen) {
      screen = screensByPath.get(reqUrl.pathname);
    }
    if (reqUrl.searchParams.get('card') === '1') {
      screen = approvalScreen;
    }
    if (!screen) {
      res.writeHead(404, { 'Content-Type': 'text/plain; charset=utf-8' });
      res.end(`Unknown visual route: ${reqUrl.pathname}`);
      return;
    }
    res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
    res.end(renderScreenHtml(screen, buildInfo.version));
  });

  await new Promise<void>((resolve, reject) => {
    server.once('error', reject);
    server.listen(0, '127.0.0.1', () => resolve());
  });

  const addr = server.address() as AddressInfo;
  return {
    baseURL: `http://127.0.0.1:${addr.port}`,
    close: () =>
      new Promise<void>((resolve, reject) => {
        server.close((err) => (err ? reject(err) : resolve()));
      }),
  };
}

export type ResolvedVisualMode = 'live' | 'hermetic';

async function probeIngressHealth(baseURL: string, timeoutMs = 1500): Promise<boolean> {
  const probeUrl = new URL('/api/v1/healthz', baseURL);
  const client = probeUrl.protocol === 'https:' ? https : http;
  return new Promise<boolean>((resolve) => {
    const req = client.request(
      probeUrl,
      {
        method: 'GET',
        timeout: timeoutMs,
        rejectUnauthorized: false,
      },
      (res) => {
        res.resume();
        resolve((res.statusCode ?? 500) < 500);
      },
    );
    req.on('timeout', () => {
      req.destroy();
      resolve(false);
    });
    req.on('error', () => resolve(false));
    req.end();
  });
}

export interface VisualTarget {
  readonly mode: ResolvedVisualMode;
  readonly baseURL: string;
  readonly server?: HermeticVisualServer;
  dispose(): Promise<void>;
}

const DEFAULT_INGRESS_URL = 'https://hugo.localtest.me';

export async function acquireVisualTarget(configuredBaseURL?: string): Promise<VisualTarget> {
  const requestedMode = (process.env.HUGO_VISUAL_MODE ?? 'auto').trim().toLowerCase();
  const envBase = process.env.HUGO_BASE_URL?.trim();
  const rawBase = (envBase || configuredBaseURL || DEFAULT_INGRESS_URL).replace(/\/+$/, '');
  const isCustomBase = Boolean(envBase && envBase.replace(/\/+$/, '') !== DEFAULT_INGRESS_URL);

  if (requestedMode === 'hermetic') {
    const server = await startHermeticVisualServer();
    return {
      mode: 'hermetic',
      baseURL: server.baseURL,
      server,
      dispose: () => server.close(),
    };
  }

  const reachable = await probeIngressHealth(rawBase);
  if (reachable) {
    return {
      mode: 'live',
      baseURL: rawBase,
      dispose: async () => {},
    };
  }

  if (requestedMode === 'live' || isCustomBase) {
    throw new Error(
      `Live HUGO ingress at ${rawBase} is unreachable (HUGO_VISUAL_MODE=${requestedMode}). Start the seeded stack with \`make up && make seed\` or set HUGO_VISUAL_MODE=hermetic.`,
    );
  }

  const server = await startHermeticVisualServer();
  return {
    mode: 'hermetic',
    baseURL: server.baseURL,
    server,
    dispose: () => server.close(),
  };
}

export function buildScreenUrl(baseURL: string, screen: VisualScreenSpec, mode: ResolvedVisualMode): string {
  if (mode === 'live') {
    return `${baseURL}${screen.route}`;
  }
  const [pathname, hash] = screen.route.split('#');
  const query = new URLSearchParams({ screen: screen.id });
  if (hash) {
    query.set('card', '1');
  }
  return `${baseURL}${pathname || '/'}?${query.toString()}${hash ? `#${hash}` : ''}`;
}

function visualPersonaSlug(email: string): string {
  const [local = 'user', domain = 'test'] = email.trim().toLowerCase().split('@');
  const domainHead = domain.split('.')[0] || domain;
  return `${local}-${domainHead}`.replace(/[^a-z0-9-]+/g, '-');
}

function cookieDomainMatchesHost(cookieDomain: string, targetHost: string): boolean {
  const raw = cookieDomain.trim().toLowerCase();
  const host = targetHost.trim().toLowerCase();
  if (!raw || !host) {
    return false;
  }
  if (raw.startsWith('.')) {
    const suffix = raw.slice(1);
    return suffix.length > 0 && (host === suffix || host.endsWith(`.${suffix}`));
  }
  return host === raw;
}

function isAuthenticatedSessionCookieName(name: unknown): boolean {
  return name === 'hugo_refresh' || name === 'hugo_session';
}

export function isValidCachedStorageState(
  statePath: string,
  baseURL: string,
  expectedEmail?: string,
): boolean {
  if (!fs.existsSync(statePath)) {
    return false;
  }
  let targetOrigin: string;
  let targetHost: string;
  try {
    const parsedUrl = new URL(baseURL);
    targetOrigin = parsedUrl.origin;
    targetHost = parsedUrl.hostname.toLowerCase();
  } catch {
    return false;
  }
  try {
    const raw = JSON.parse(fs.readFileSync(statePath, 'utf8')) as {
      cookies?: Array<{ name?: unknown; domain?: unknown; value?: unknown; expires?: unknown }>;
      origins?: Array<{
        origin?: unknown;
        localStorage?: Array<{ name?: unknown; value?: unknown }>;
      }>;
    };
    if (!Array.isArray(raw.cookies) || raw.cookies.length === 0) {
      return false;
    }
    const minValidUntilMs = Date.now() + 60_000;
    const hasValidCookie = raw.cookies.some((cookie) => {
      if (!isAuthenticatedSessionCookieName(cookie.name)) {
        return false;
      }
      if (typeof cookie.domain !== 'string' || !cookieDomainMatchesHost(cookie.domain, targetHost)) {
        return false;
      }
      if (typeof cookie.value !== 'string' || cookie.value.length === 0) {
        return false;
      }
      if (typeof cookie.expires !== 'number') {
        return false;
      }
      return cookie.expires === -1 || cookie.expires * 1000 > minValidUntilMs;
    });
    if (!hasValidCookie) {
      return false;
    }
    if (Array.isArray(raw.origins)) {
      const originEntry = raw.origins.find((entry) => entry.origin === targetOrigin);
      const metaEntry = originEntry?.localStorage?.find((item) => item.name === 'hugo.auth.persona');
      if (metaEntry && typeof metaEntry.value === 'string') {
        try {
          const meta = JSON.parse(metaEntry.value) as { email?: unknown; exp?: unknown };
          if (
            expectedEmail &&
            typeof meta.email === 'string' &&
            meta.email.toLowerCase() !== expectedEmail.toLowerCase()
          ) {
            return false;
          }
          if (typeof meta.exp === 'number' && meta.exp * 1000 <= minValidUntilMs) {
            return false;
          }
        } catch {
          return false;
        }
      }
    }
    return true;
  } catch {
    return false;
  }
}

export async function navigateToVisualScreen(
  page: Page,
  target: VisualTarget,
  screen: VisualScreenSpec,
): Promise<void> {
  const screenUrl = buildScreenUrl(target.baseURL, screen, target.mode);
  const nextParsed = new URL(screenUrl);

  let isSameDocumentHashNav = false;
  const currentRaw = page.url();
  if (currentRaw && currentRaw !== 'about:blank') {
    try {
      const prevParsed = new URL(currentRaw);
      isSameDocumentHashNav =
        prevParsed.origin === nextParsed.origin &&
        prevParsed.pathname === nextParsed.pathname &&
        prevParsed.search === nextParsed.search &&
        nextParsed.hash.length > 0;
    } catch {
      isSameDocumentHashNav = false;
    }
  }

  const resp = await page.goto(screenUrl, { waitUntil: 'domcontentloaded' });
  if (resp !== null) {
    if (resp.status() >= 400) {
      throw new Error(`${screen.id} (${screenUrl}) returned HTTP ${resp.status()}`);
    }
  } else {
    if (!isSameDocumentHashNav) {
      throw new Error(`${screen.id} (${screenUrl}) navigation returned null response`);
    }
    const landed = new URL(page.url());
    if (
      landed.origin !== nextParsed.origin ||
      landed.pathname !== nextParsed.pathname ||
      landed.hash !== nextParsed.hash
    ) {
      throw new Error(
        `${screen.id} same-document hash navigation landed at ${page.url()}, expected ${screenUrl}`,
      );
    }
  }

  await page.getByTestId(screen.testId).waitFor({ state: 'visible' });
}

const VISUAL_BEARER_BYPASS_PATHS = new Set<string>([
  '/api/v1/auth/refresh',
  '/api/v1/auth/login',
  '/api/v1/auth/sso/start',
  '/api/v1/auth/sso/callback',
  '/api/v1/auth/choose-account',
  '/api/v1/auth/logout',
  '/api/v1/auth/providers',
  '/api/v1/healthz',
]);

function readVisualJwtExp(token: string): number | undefined {
  try {
    const parts = token.split('.');
    if (parts.length !== 3 || !parts[1]) {
      return undefined;
    }
    const payload = JSON.parse(
      Buffer.from(parts[1], 'base64url').toString('utf8'),
    ) as { exp?: unknown };
    return typeof payload.exp === 'number' && Number.isFinite(payload.exp)
      ? payload.exp
      : undefined;
  } catch {
    return undefined;
  }
}

function readVisualCachedAccessToken(statePath: string, origin: string): string | undefined {
  if (!fs.existsSync(statePath)) {
    return undefined;
  }
  try {
    const parsed = JSON.parse(fs.readFileSync(statePath, 'utf8')) as {
      origins?: Array<{ origin: string; localStorage?: Array<{ name: string; value: string }> }>;
    };
    const originEntry = parsed.origins?.find((o) => o.origin === origin);
    const token = originEntry?.localStorage?.find((i) => i.name === 'hugo.auth.session')?.value;
    if (typeof token !== 'string' || token.split('.').length !== 3) {
      return undefined;
    }
    const jwtExp = readVisualJwtExp(token);
    if (jwtExp !== undefined && jwtExp * 1000 <= Date.now() + 60_000) {
      return undefined;
    }
    return token;
  } catch {
    return undefined;
  }
}

async function installVisualBearerAuth(
  ctx: BrowserContext,
  accessToken: string | undefined,
  baseURL: string,
): Promise<void> {
  if (!accessToken) {
    return;
  }
  const targetOrigin = new URL(baseURL).origin;
  await ctx.route('**/api/v1/**', async (route) => {
    const req = route.request();
    let parsed: URL;
    try {
      parsed = new URL(req.url());
    } catch {
      await route.continue();
      return;
    }
    if (parsed.origin !== targetOrigin || VISUAL_BEARER_BYPASS_PATHS.has(parsed.pathname)) {
      await route.continue();
      return;
    }
    const headers = { ...req.headers() };
    if (Object.keys(headers).some((k) => k.toLowerCase() === 'authorization')) {
      await route.continue();
      return;
    }
    headers.authorization = `Bearer ${accessToken}`;
    await route.continue({ headers });
  });
}

export async function openVisualPersonaContext(
  browser: Browser,
  persona: VisualPersona,
  baseURL: string,
  mode: ResolvedVisualMode,
  viewport: { width: number; height: number },
): Promise<BrowserContext> {
  if (mode === 'hermetic' || persona === 'public') {
    return browser.newContext({
      baseURL,
      viewport,
      reducedMotion: 'reduce',
      ignoreHTTPSErrors: shouldIgnoreHTTPSErrors(),
    });
  }

  const authDir = path.join(REPO_ROOT, 'tests', 'playwright', '.auth');
  const statePath = path.join(authDir, `${visualPersonaSlug(persona)}.json`);
  const targetOrigin = new URL(baseURL.replace(/\/+$/, '')).origin;
  if (isValidCachedStorageState(statePath, baseURL, persona)) {
    const cachedToken = readVisualCachedAccessToken(statePath, targetOrigin);
    if (cachedToken) {
      const cachedCtx = await browser.newContext({
        baseURL,
        viewport,
        reducedMotion: 'reduce',
        ignoreHTTPSErrors: shouldIgnoreHTTPSErrors(),
        storageState: statePath,
      });
      await installVisualBearerAuth(cachedCtx, cachedToken, baseURL);
      return cachedCtx;
    }
  }

  const ctx = await browser.newContext({
    baseURL,
    viewport,
    reducedMotion: 'reduce',
    ignoreHTTPSErrors: shouldIgnoreHTTPSErrors(),
  });
  const loginPage = await ctx.newPage();
  const authorizePattern = '**/fake/idp/authorize*';
  await ctx.route(authorizePattern, async (route) => {
    const reqUrl = new URL(route.request().url());
    if (!reqUrl.searchParams.has('login_hint')) {
      reqUrl.searchParams.set('login_hint', persona);
      await route.continue({ url: reqUrl.toString() });
      return;
    }
    await route.continue();
  });
  try {
    const cleanBase = baseURL.replace(/\/+$/, '');
    const targetParsed = new URL(cleanBase);
    const targetOrigin = targetParsed.origin;
    const targetHost = targetParsed.hostname.toLowerCase();
    const idpSlug = process.env.HUGO_FAKE_IDP_SLUG?.trim() || 'fake';
    const startUrl =
      `${cleanBase}/api/v1/auth/sso/start?idp=${encodeURIComponent(idpSlug)}` +
      `&return_to=${encodeURIComponent(`${cleanBase}/`)}` +
      `&login_hint=${encodeURIComponent(persona)}`;

    let capturedAccessToken = '';
    let refreshDone: Promise<void> = Promise.resolve();
    loginPage.on('response', (response) => {
      if (
        response.request().method() === 'POST' &&
        response.url().startsWith(`${cleanBase}/api/v1/auth/refresh`) &&
        response.status() === 200
      ) {
        refreshDone = response
          .json()
          .then((body: { access_token?: string; token?: string }) => {
            const tok = (body?.access_token || body?.token || '').trim();
            if (tok.split('.').length === 3) {
              capturedAccessToken = tok;
            }
          })
          .catch(() => {});
      }
    });

    const resp = await loginPage.goto(startUrl, { waitUntil: 'domcontentloaded' });
    if (!resp || resp.status() >= 400) {
      throw new Error(
        `SSO sign-in for ${persona} failed at ${startUrl}: HTTP ${resp ? resp.status() : 'no-response'}`,
      );
    }
    // Wait for the SPA's initial auth bootstrap (`POST /api/v1/auth/refresh`)
    // to settle so we never race against it on the single-use `hugo_refresh` cookie.
    await loginPage.waitForLoadState('networkidle', { timeout: 5000 }).catch(() => {});
    await refreshDone;

    let landedOrigin = '';
    try {
      landedOrigin = new URL(loginPage.url()).origin;
    } catch {
      landedOrigin = '';
    }
    if (landedOrigin !== targetOrigin) {
      const homeResp = await loginPage.goto(`${cleanBase}/`, { waitUntil: 'domcontentloaded' });
      if (!homeResp || homeResp.status() >= 400) {
        throw new Error(
          `Opening ${cleanBase}/ after SSO callback failed: HTTP ${homeResp ? homeResp.status() : 'no-response'}`,
        );
      }
      await loginPage.waitForLoadState('networkidle', { timeout: 5000 }).catch(() => {});
      await refreshDone;
    }

    // Include both `/` (`hugo_session`) and `/api/v1/auth` (`hugo_refresh` HttpOnly cookie),
    // excluding unauthenticated flow cookies such as `hugo_chooser`.
    const minValidUntilMs = Date.now() + 60_000;
    const authCookies = (await ctx.cookies([cleanBase, `${cleanBase}/api/v1/auth`])).filter(
      (cookie) =>
        isAuthenticatedSessionCookieName(cookie.name) &&
        cookieDomainMatchesHost(cookie.domain, targetHost) &&
        cookie.value.length > 0 &&
        (cookie.expires === -1 || cookie.expires * 1000 > minValidUntilMs),
    );
    const primaryCookie =
      authCookies.find((c) => c.name === 'hugo_refresh') ??
      authCookies.find((c) => c.name === 'hugo_session');
    if (!primaryCookie) {
      throw new Error(
        `SSO sign-in for ${persona} completed at ${loginPage.url()} without setting valid hugo_refresh or hugo_session cookies on ${cleanBase}`,
      );
    }

    let accessToken = capturedAccessToken;
    if (!accessToken && primaryCookie.name === 'hugo_refresh') {
      const refreshResp = await ctx.request.post(`${cleanBase}/api/v1/auth/refresh`, {
        headers: {
          'Idempotency-Key': `visual-refresh-${crypto.randomUUID()}`,
        },
        data: {},
      });
      if (refreshResp.status() === 200) {
        const body = (await refreshResp.json()) as { access_token?: string; token?: string };
        accessToken = (body.access_token || body.token || '').trim();
      } else {
        throw new Error(
          `Exchanging hugo_refresh for ${persona} at POST /api/v1/auth/refresh failed: HTTP ${refreshResp.status()}`,
        );
      }
    }
    const nowSec = Math.floor(Date.now() / 1000);
    const cookieExp =
      primaryCookie.expires > nowSec + 60
        ? Math.floor(primaryCookie.expires)
        : nowSec + 15 * 60;
    const jwtExp = accessToken ? readVisualJwtExp(accessToken) : undefined;
    const expiresSec =
      jwtExp !== undefined && jwtExp > nowSec + 60
        ? Math.min(Math.floor(jwtExp), cookieExp)
        : cookieExp;
    await loginPage.evaluate(
      ({ email, exp, token }) => {
        window.localStorage.setItem(
          'hugo.auth.persona',
          JSON.stringify({ email, exp, mode: 'oidc-sso' }),
        );
        window.localStorage.setItem('hugo.auth.mode', 'oidc-sso');
        if (token) {
          window.localStorage.setItem('hugo.auth.session', token);
        }
      },
      { email: persona, exp: expiresSec, token: accessToken },
    );
    await installVisualBearerAuth(ctx, accessToken || undefined, cleanBase);
    fs.mkdirSync(authDir, { recursive: true });
    const tmpPath = `${statePath}.${process.pid}.${Date.now()}.tmp`;
    try {
      await ctx.storageState({ path: tmpPath });
      fs.renameSync(tmpPath, statePath);
    } catch (err) {
      if (fs.existsSync(tmpPath)) {
        fs.unlinkSync(tmpPath);
      }
      throw err;
    }
  } finally {
    await ctx.unroute(authorizePattern);
    await loginPage.close();
  }
  return ctx;
}
