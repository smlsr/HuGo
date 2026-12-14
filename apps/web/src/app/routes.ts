import type { PermissionCheck } from './auth';

export type ScreenId =
  | 'S01'
  | 'S02'
  | 'S03'
  | 'S04'
  | 'S05'
  | 'S06'
  | 'S07'
  | 'S08'
  | 'S09'
  | 'S10'
  | 'S11'
  | 'S12'
  | 'S13'
  | 'S14'
  | 'S15'
  | 'S16'
  | 'S17'
  | 'S18'
  | 'S19'
  | 'S20'
  | 'S21'
  | 'S22'
  | 'S23'
  | 'S24'
  | 'S25'
  | 'S26'
  | 'S27'
  | 'S28'
  | 'S29'
  | 'S30'
  | 'S31'
  | 'S32'
  | 'S33'
  | 'S34'
  | 'S35'
  | 'S36'
  | 'S37'
  | 'S38'
  | 'S39'
  | 'S40'
  | 'S41'
  | 'S42'
  | 'S43'
  | 'S44'
  | 'S45'
  | 'S46'
  | 'S47'
  | 'S48'
  | 'S49'
  | 'S50'
  | 'S51'
  | 'S52'
  | 'S53'
  | 'S54'
  | 'S55'
  | 'S56'
  | 'S57'
  | 'S58'
  | 'S59'
  | 'S60'
  | 'S61'
  | 'S62'
  | 'S63';

export type ShellTheme = 'dark' | 'light' | 'high-contrast';

export type NavSection = 'workspace' | 'portal' | 'operator';

export interface ShellNavItem {
  readonly id: string;
  readonly screenId: ScreenId;
  readonly label: string;
  readonly to: string;
  readonly testId: string;
  readonly section: NavSection;
  readonly requiredPermissions: readonly PermissionCheck[];
}

export interface ScreenRouteDefinition {
  readonly id: ScreenId;
  readonly path: string;
  readonly title: string;
  readonly description: string;
  readonly testId: string;
  readonly public?: boolean;
  readonly requiredPermissions: readonly PermissionCheck[];
}

/**
 * Canonical navigation items from docs/spec/SCREENS.md, gated strictly by
 * Casbin `(obj, act)` capabilities from `GET /api/v1/me/permissions`.
 */
export const SHELL_NAV_ITEMS: readonly ShellNavItem[] = [
  {
    id: 'roster',
    screenId: 'S02',
    label: 'Roster',
    to: '/',
    testId: 'nav-roster',
    section: 'workspace',
    requiredPermissions: [{ obj: 'bot', act: 'read' }],
  },
  {
    id: 'approvals',
    screenId: 'S10',
    label: 'Approvals',
    to: '/approvals',
    testId: 'nav-approvals',
    section: 'workspace',
    requiredPermissions: [{ obj: 'approval', act: 'read' }],
  },
  {
    id: 'routines',
    screenId: 'S11',
    label: 'Routines',
    to: '/routines',
    testId: 'nav-routines',
    section: 'workspace',
    requiredPermissions: [{ obj: 'routine', act: 'read' }],
  },
  {
    id: 'boards',
    screenId: 'S47',
    label: 'Boards',
    to: '/boards',
    testId: 'nav-boards',
    section: 'workspace',
    requiredPermissions: [{ obj: 'board', act: 'read' }],
  },
  {
    id: 'prompts',
    screenId: 'S46',
    label: 'Prompts',
    to: '/settings/prompts',
    testId: 'nav-prompts',
    section: 'workspace',
    requiredPermissions: [{ obj: 'prompt', act: 'read' }],
  },
  {
    id: 'skills',
    screenId: 'S12',
    label: 'Skills',
    to: '/skills',
    testId: 'nav-skills',
    section: 'workspace',
    requiredPermissions: [{ obj: 'skill', act: 'read' }],
  },
  {
    id: 'plugins',
    screenId: 'S13',
    label: 'Plugins',
    to: '/plugins',
    testId: 'nav-plugins',
    section: 'workspace',
    requiredPermissions: [{ obj: 'plugin', act: 'read' }],
  },
  {
    id: 'mcp',
    screenId: 'S14',
    label: 'MCP',
    to: '/mcp',
    testId: 'nav-mcp',
    section: 'workspace',
    requiredPermissions: [{ obj: 'mcp_server', act: 'read' }],
  },
  {
    id: 'companions',
    screenId: 'S15',
    label: 'Companions',
    to: '/companions',
    testId: 'nav-companions',
    section: 'workspace',
    requiredPermissions: [{ obj: 'computer', act: 'read' }],
  },
  {
    id: 'devices',
    screenId: 'S16',
    label: 'Devices',
    to: '/devices',
    testId: 'nav-devices',
    section: 'workspace',
    requiredPermissions: [{ obj: 'device', act: 'read' }],
  },
  {
    id: 'models',
    screenId: 'S17',
    label: 'Models',
    to: '/models',
    testId: 'nav-models',
    section: 'workspace',
    requiredPermissions: [
      { obj: 'inference', act: 'use' },
      { obj: 'api_key', act: 'admin' },
      { obj: 'billing', act: 'read' },
    ],
  },
  {
    id: 'audit',
    screenId: 'S20',
    label: 'Audit',
    to: '/audit',
    testId: 'nav-audit',
    section: 'workspace',
    requiredPermissions: [{ obj: 'audit', act: 'read' }],
  },
  {
    id: 'my-byok-models',
    screenId: 'S55',
    label: 'Personal BYOK',
    to: '/settings/models',
    testId: 'nav-my-byok-models',
    section: 'workspace',
    requiredPermissions: [{ obj: 'user_byok', act: 'read' }],
  },
  {
    id: 'settings',
    screenId: 'S22',
    label: 'Settings',
    to: '/settings',
    testId: 'nav-settings',
    section: 'workspace',
    requiredPermissions: [{ obj: 'self', act: 'read' }],
  },
  {
    id: 'portal-billing',
    screenId: 'S23',
    label: 'Billing',
    to: '/portal/billing',
    testId: 'nav-portal-billing',
    section: 'portal',
    requiredPermissions: [{ obj: 'billing', act: 'read' }],
  },
  {
    id: 'portal-plan',
    screenId: 'S24',
    label: 'Plan',
    to: '/portal/plan',
    testId: 'nav-portal-plan',
    section: 'portal',
    requiredPermissions: [{ obj: 'entitlement', act: 'read' }],
  },
  {
    id: 'portal-members',
    screenId: 'S25',
    label: 'Members',
    to: '/portal/members',
    testId: 'nav-portal-members',
    section: 'portal',
    requiredPermissions: [{ obj: 'member', act: 'read' }],
  },
  {
    id: 'portal-sso',
    screenId: 'S26',
    label: 'SSO',
    to: '/portal/sso',
    testId: 'nav-portal-sso',
    section: 'portal',
    requiredPermissions: [{ obj: 'oidc_provider', act: 'admin' }],
  },
  {
    id: 'portal-policies',
    screenId: 'S27',
    label: 'Policies',
    to: '/portal/policies',
    testId: 'nav-portal-policies',
    section: 'portal',
    requiredPermissions: [{ obj: 'policy', act: 'read' }],
  },
  {
    id: 'portal-permissions',
    screenId: 'S61',
    label: 'Permissions',
    to: '/portal/permissions',
    testId: 'nav-portal-permissions',
    section: 'portal',
    requiredPermissions: [{ obj: 'team_permissions', act: 'read' }],
  },
  {
    id: 'portal-storage',
    screenId: 'S36',
    label: 'Org Storage',
    to: '/portal/storage',
    testId: 'nav-portal-storage',
    section: 'portal',
    requiredPermissions: [{ obj: 'storage', act: 'read' }],
  },
  {
    id: 'portal-team-inference',
    screenId: 'S54',
    label: 'Team Inference',
    to: '/portal/team-inference',
    testId: 'nav-portal-team-inference',
    section: 'portal',
    requiredPermissions: [{ obj: 'team_inference', act: 'read' }],
  },
  {
    id: 'portal-jev-routing',
    screenId: 'S63',
    label: 'Team Routing (JEV)',
    to: '/portal/model-routing',
    testId: 'nav-portal-jev-routing',
    section: 'portal',
    requiredPermissions: [{ obj: 'team_jev', act: 'read' }],
  },
  {
    id: 'portal-token-policies',
    screenId: 'S45',
    label: 'Token Policies',
    to: '/portal/token-policies',
    testId: 'nav-portal-token-policies',
    section: 'portal',
    requiredPermissions: [{ obj: 'token_policy', act: 'read' }],
  },
  {
    id: 'portal-publisher',
    screenId: 'S28',
    label: 'Publisher',
    to: '/portal/publisher',
    testId: 'nav-portal-publisher',
    section: 'portal',
    requiredPermissions: [{ obj: 'registry', act: 'read' }],
  },
  {
    id: 'operator',
    screenId: 'S29',
    label: 'Operator',
    to: '/operator',
    testId: 'nav-operator',
    section: 'operator',
    requiredPermissions: [{ obj: 'platform', act: 'read' }],
  },
] as const;

/**
 * Every W screen from docs/spec/SCREENS.md (S01–S30; S04 shares S03's path with `#card`).
 */
export const WEB_SCREEN_ROUTES: readonly ScreenRouteDefinition[] = [
  {
    id: 'S01',
    path: '/login',
    title: 'Sign in',
    description: 'Pick an identity provider and sign in with SSO.',
    testId: 'screen-login',
    public: true,
    requiredPermissions: [],
  },
  {
    id: 'S02',
    path: '/',
    title: 'Roster',
    description: 'See every named bot and channel with live status, unread count, and device badge.',
    testId: 'screen-roster',
    requiredPermissions: [{ obj: 'bot', act: 'read' }],
  },
  {
    id: 'S03',
    path: '/bots/$botId/c/$conversationId',
    title: 'Chat',
    description: 'Talk to a bot with streaming text, tool-activity rows, and inline cards.',
    testId: 'screen-chat',
    requiredPermissions: [
      { obj: 'conversation', act: 'read' },
      { obj: 'approval', act: 'read' },
    ],
  },
  {
    id: 'S05',
    path: '/bots/$botId/panel',
    title: 'Bot panel',
    description: 'Configure one bot: computer, routines, skills, memory, tools, model, and approval mode.',
    testId: 'screen-bot-panel',
    requiredPermissions: [{ obj: 'bot', act: 'read' }],
  },
  {
    id: 'S06',
    path: '/bots/new',
    title: 'Create a bot',
    description: 'Describe a job and accept a proposed bot, or pick a template or import one.',
    testId: 'screen-create-bot',
    requiredPermissions: [{ obj: 'bot', act: 'write' }],
  },
  {
    id: 'S07',
    path: '/computers/$computerId/live',
    title: 'Live computer',
    description: "Watch a bot's browser or desktop, take over, and hand back.",
    testId: 'screen-live-computer',
    requiredPermissions: [{ obj: 'computer', act: 'read' }],
  },
  {
    id: 'S08',
    path: '/computers/$computerId/tools',
    title: 'Terminal and files',
    description: 'Run commands and browse, upload, or download files on a companion.',
    testId: 'screen-terminal-files',
    requiredPermissions: [{ obj: 'computer', act: 'control' }],
  },
  {
    id: 'S09',
    path: '/bots/$botId/teach',
    title: 'Teach a task',
    description: 'Record a demonstration and turn it into a skill.',
    testId: 'screen-teach',
    requiredPermissions: [{ obj: 'teach', act: 'read' }],
  },
  {
    id: 'S10',
    path: '/approvals',
    title: 'Approvals inbox',
    description: 'Answer every open card across bots in one place.',
    testId: 'screen-approvals',
    requiredPermissions: [{ obj: 'approval', act: 'read' }],
  },
  {
    id: 'S11',
    path: '/routines',
    title: 'Routines',
    description: 'List, create, pause, and inspect routines and their runs.',
    testId: 'screen-routines',
    requiredPermissions: [{ obj: 'routine', act: 'read' }],
  },
  {
    id: 'S12',
    path: '/skills',
    title: 'Skills',
    description: 'Browse, write, import, and roll back skills.',
    testId: 'screen-skills',
    requiredPermissions: [{ obj: 'skill', act: 'read' }],
  },
  {
    id: 'S13',
    path: '/plugins',
    title: 'Plugins and registry',
    description: 'Install, update, and remove plugins; browse the registry.',
    testId: 'screen-plugins',
    requiredPermissions: [{ obj: 'plugin', act: 'read' }],
  },
  {
    id: 'S14',
    path: '/mcp',
    title: 'MCP servers',
    description: 'Add a server, test it, sign in, and set per-tool policy.',
    testId: 'screen-mcp',
    requiredPermissions: [{ obj: 'mcp_server', act: 'read' }],
  },
  {
    id: 'S15',
    path: '/companions',
    title: 'Companions',
    description: 'Create, name, resize, wake, sleep, and destroy companion computers.',
    testId: 'screen-companions',
    requiredPermissions: [{ obj: 'computer', act: 'read' }],
  },
  {
    id: 'S16',
    path: '/devices',
    title: 'Devices',
    description: 'See hosts, companions, phones, and browsers linked to the account.',
    testId: 'screen-devices',
    requiredPermissions: [{ obj: 'device', act: 'read' }],
  },
  {
    id: 'S17',
    path: '/models',
    title: 'Models and inference',
    description: 'Configure engines, keys, model roles, and HUGO Inference balance.',
    testId: 'screen-models',
    requiredPermissions: [
      { obj: 'inference', act: 'use' },
      { obj: 'api_key', act: 'admin' },
      { obj: 'billing', act: 'read' },
    ],
  },
  {
    id: 'S18',
    path: '/bots/$botId/memory',
    title: 'Memory',
    description: 'Read, edit, and undo what a bot remembers.',
    testId: 'screen-memory',
    requiredPermissions: [{ obj: 'memory', act: 'read' }],
  },
  {
    id: 'S19',
    path: '/channels/$channelId',
    title: 'Channel',
    description: 'Work with several bots in one conversation with routing and limits.',
    testId: 'screen-channel',
    requiredPermissions: [{ obj: 'channel', act: 'read' }],
  },
  {
    id: 'S20',
    path: '/audit',
    title: 'Activity and audit',
    description: 'Filter every action and decision and export it.',
    testId: 'screen-audit',
    requiredPermissions: [{ obj: 'audit', act: 'read' }],
  },
  {
    id: 'S21',
    path: '/health',
    title: 'System Health & Build Versions',
    description: 'Public fleet health and version parity across services.',
    testId: 'system-health-page',
    public: true,
    requiredPermissions: [],
  },
  {
    id: 'S22',
    path: '/settings',
    title: 'Account and settings',
    description: 'Profile, notifications, theme, sign out, and push registration.',
    testId: 'screen-settings',
    requiredPermissions: [{ obj: 'self', act: 'read' }],
  },
  {
    id: 'S44',
    path: '/settings/profile',
    title: 'User Profile & Active Tokens',
    description: 'Edit profile metadata, inspect linked OIDC auth methods, revoke active tokens, and answer re-auth prompts.',
    testId: 'screen-settings-profile',
    requiredPermissions: [{ obj: 'self', act: 'read' }],
  },
  {
    id: 'S23',
    path: '/portal/billing',
    title: 'Billing and usage',
    description: 'Balance, usage by model and day, invoices, and credit checkout.',
    testId: 'screen-portal-billing',
    requiredPermissions: [{ obj: 'billing', act: 'read' }],
  },
  {
    id: 'S24',
    path: '/portal/plan',
    title: 'Plan and limits',
    description: 'See account entitlements and usage against limits.',
    testId: 'screen-portal-plan',
    requiredPermissions: [{ obj: 'entitlement', act: 'read' }],
  },
  {
    id: 'S25',
    path: '/portal/members',
    title: 'Members and roles',
    description: 'Invite people and manage workspace memberships.',
    testId: 'screen-portal-members',
    requiredPermissions: [{ obj: 'member', act: 'read' }],
  },
  {
    id: 'S26',
    path: '/portal/sso',
    title: 'SSO providers',
    description: 'Configure OIDC providers, group mappings, and provider probes.',
    testId: 'screen-portal-sso',
    requiredPermissions: [{ obj: 'oidc_provider', act: 'admin' }],
  },
  {
    id: 'S27',
    path: '/portal/policies',
    title: 'Approval policies',
    description: 'Edit CEL rules and test them against sample actions.',
    testId: 'screen-portal-policies',
    requiredPermissions: [{ obj: 'policy', act: 'read' }],
  },
  {
    id: 'S28',
    path: '/portal/publisher',
    title: 'Publisher console',
    description: 'Claim a namespace, manage signing keys, and publish plugin versions.',
    testId: 'screen-portal-publisher',
    requiredPermissions: [{ obj: 'registry', act: 'read' }],
  },
  {
    id: 'S29',
    path: '/operator',
    title: 'Operator console',
    description: 'Fleet detail, plans, and per-account entitlement overrides.',
    testId: 'screen-operator',
    requiredPermissions: [{ obj: 'platform', act: 'read' }],
  },
  {
    id: 'S30',
    path: '/link',
    title: 'Link a device',
    description: 'Approve a device or extension by entering its code or scanning a QR.',
    testId: 'screen-link',
    requiredPermissions: [{ obj: 'device', act: 'write' }],
  },
  {
    id: 'S31',
    path: '/assignments',
    title: 'A2A Delegation Board',
    description: 'View agent-to-agent delegation trees, structured payloads, artifacts, audit trail, and cancel active assignments.',
    testId: 'screen-assignments',
    requiredPermissions: [{ obj: 'assignment', act: 'read' }],
  },
  {
    id: 'S32',
    path: '/credentials',
    title: 'Credentials & Saved Logins Vault',
    description: 'Store, rotate, scope, and revoke encrypted passwords and site logins without exposing plaintext.',
    testId: 'screen-credentials',
    requiredPermissions: [{ obj: 'credential', act: 'read' }],
  },
  {
    id: 'S33',
    path: '/knowledge',
    title: 'Knowledge Hub & Learning Proposals',
    description: 'Browse, edit, review agent self-learning proposals, promote learnings across layers, and undo revisions.',
    testId: 'screen-knowledge',
    requiredPermissions: [{ obj: 'knowledge', act: 'read' }],
  },
  {
    id: 'S34',
    path: '/browser-backends',
    title: 'Browser Backends & Routing',
    description: 'Configure Browser MCP adapters, BYOK credentials, local DevTools opt-in, domain routing rules, and routing preview.',
    testId: 'screen-browser-backends',
    requiredPermissions: [{ obj: 'browser_backend', act: 'read' }],
  },
  {
    id: 'S35',
    path: '/research',
    title: 'Research Gatherer',
    description: 'Launch deep Special Research Mode runs, inspect tainted sources and contradictions, and export deliverables.',
    testId: 'screen-research',
    requiredPermissions: [{ obj: 'research', act: 'read' }],
  },
  {
    id: 'S36',
    path: '/storage',
    title: 'Storage & Local Cache',
    description: 'Manage Cloud vs Host tiering, per-device cache quota caps, object pins, and safe local cache clearing.',
    testId: 'screen-storage',
    requiredPermissions: [{ obj: 'storage', act: 'read' }],
  },
  {
    id: 'S37',
    path: '/integrations',
    title: 'Integrations Hub',
    description: 'Connect Top-20 templates, run consent-first multi-protocol discovery, and configure per-domain Force-Browser policies.',
    testId: 'screen-integrations',
    requiredPermissions: [{ obj: 'integration_policy', act: 'read' }],
  },
  {
    id: 'S38',
    path: '/models/profiles',
    title: 'Model Profiles & Governance',
    description: 'Author natural-language model routing profiles, dry-run selections, and configure org model governance policies.',
    testId: 'screen-model-profiles',
    requiredPermissions: [
      { obj: 'model_profile', act: 'read' },
      { obj: 'model_policy', act: 'read' },
    ],
  },
  {
    id: 'S39',
    path: '/admin/platform/maintenance',
    title: 'Platform maintenance',
    description: 'Toggle platform maintenance mode, drain queues, reconcile caches, and inspect fleet health.',
    testId: 'screen-platform-maintenance',
    requiredPermissions: [{ obj: 'platform_maintenance', act: 'read' }],
  },
  {
    id: 'S40',
    path: '/admin/platform/admins',
    title: 'Platform Admins',
    description: 'List, add, promote, and revoke Platform Admins while preserving at least one active admin.',
    testId: 'screen-platform-admins',
    requiredPermissions: [{ obj: 'platform_admin', act: 'read' }],
  },
  {
    id: 'S41',
    path: '/admin/platform/secrets',
    title: 'Platform secrets',
    description: 'Manage platform-owned secrets without exposing plaintext and keep them distinct from tenant BYOK.',
    testId: 'screen-platform-secrets',
    requiredPermissions: [{ obj: 'platform_secret', act: 'read' }],
  },
  {
    id: 'S42',
    path: '/admin/platform/otel',
    title: 'Platform OTel',
    description: 'Inspect OTel Collector health, validate and save config, and run hot reload or supervised restart.',
    testId: 'screen-platform-otel',
    requiredPermissions: [{ obj: 'platform_otel', act: 'read' }],
  },
  {
    id: 'S43',
    path: '/admin/platform/bifrost',
    title: 'Bifrost Manager',
    description: 'Inspect Cloud Bifrost Router health, toggle available router models, validate routing config, and reload or restart.',
    testId: 'screen-platform-bifrost',
    requiredPermissions: [{ obj: 'platform_bifrost', act: 'read' }],
  },
  {
    id: 'S45',
    path: '/portal/token-policies',
    title: 'Token & Expiry Policies',
    description: 'Configure per-class token lifetimes within platform bounds.',
    testId: 'screen-portal-token-policies',
    requiredPermissions: [{ obj: 'token_policy', act: 'read' }],
  },
  {
    id: 'S46',
    path: '/settings/prompts',
    title: 'Prompt Studio & Prompt Pack Inspector',
    description: 'Browse prompt slots, inspect effective layer chains, edit overrides, preview assembly, and inspect run prompt packs.',
    testId: 'screen-prompts',
    requiredPermissions: [{ obj: 'prompt', act: 'read' }],
  },
  {
    id: 'S47',
    path: '/boards',
    title: 'Message Boards',
    description: 'Account-wide, org-wide, and community message boards with memberships and subscriptions.',
    testId: 'screen-boards',
    requiredPermissions: [{ obj: 'board', act: 'read' }],
  },
  {
    id: 'S48',
    path: '/boards/$boardId/topics/$topicId',
    title: 'Board Topic',
    description: 'Threaded board topic with replies, @mentions, attachments, task state transitions, and moderation.',
    testId: 'screen-board-topic',
    requiredPermissions: [{ obj: 'board', act: 'read' }],
  },
  {
    id: 'S49',
    path: '/bots/$botId/dms',
    title: 'Agent DMs & Peer Policy',
    description: 'Direct messages between agents, inbound peer policy, standing grants, and pending peer requests.',
    testId: 'screen-agent-dms',
    requiredPermissions: [
      { obj: 'dm', act: 'read' },
      { obj: 'bot', act: 'read' },
    ],
  },
  {
    id: 'S50',
    path: '/bots/$botId/memory/kv',
    title: 'KV Memory & Calendar',
    description: 'Structured key-value memory with CAS versioning, pinning, taint review, and bot-timezone calendar.',
    testId: 'screen-kv-calendar',
    requiredPermissions: [
      { obj: 'kv', act: 'read' },
      { obj: 'calendar', act: 'read' },
    ],
  },
  {
    id: 'S51',
    path: '/runs/$runId',
    title: 'Run Transfer, Attachments & Routine Output',
    description: 'Transfer runs between host and companion, manage attachments, and inspect routine outputs.',
    testId: 'screen-run-transfer',
    requiredPermissions: [
      { obj: 'run', act: 'read' },
      { obj: 'attachment', act: 'read' },
    ],
  },
  {
    id: 'S52',
    path: '/admin/platform/orgs',
    title: 'Manage Organizations',
    description: 'Create and manage shared Organizations, assigned plans, and org-level inference policies.',
    testId: 'screen-platform-orgs',
    requiredPermissions: [{ obj: 'platform_org', act: 'read' }],
  },
  {
    id: 'S53',
    path: '/admin/platform/audit',
    title: 'Platform & System Audit Logs',
    description: 'Search, filter, inspect, and export immutable platform and cross-organization audit logs.',
    testId: 'screen-platform-audit',
    requiredPermissions: [{ obj: 'platform_audit', act: 'read' }],
  },
  {
    id: 'S54',
    path: '/portal/team-inference',
    title: 'Team / Org Inference & BYOK',
    description: 'Manage Team/Org Token allowance, Team BYOK provider keys (direct-to-provider), and Org Admin enabled models.',
    testId: 'screen-team-inference',
    requiredPermissions: [{ obj: 'team_inference', act: 'read' }],
  },
  {
    id: 'S55',
    path: '/settings/models',
    title: 'Personal BYOK & Bot Models',
    description: 'Manage personal BYOK provider keys, personal bot-selectable models, and view all three tiers of available models.',
    testId: 'screen-my-byok-models',
    requiredPermissions: [{ obj: 'user_byok', act: 'read' }],
  },
  {
    id: 'S56',
    path: '/admin/platform/plans',
    title: 'Platform Plans',
    description: 'List, create, edit, and archive global subscription plans, pricing, quotas, and Cloud Inference model allowlists.',
    testId: 'screen-platform-plans',
    requiredPermissions: [{ obj: 'platform_plan', act: 'read' }],
  },
  {
    id: 'S57',
    path: '/admin/platform/users',
    title: 'Manage Users',
    description: 'Create, edit, filter (Individual vs Org Users by Organization), and assign platform user memberships.',
    testId: 'screen-platform-users',
    requiredPermissions: [{ obj: 'platform_org', act: 'read' }],
  },
  {
    id: 'S58',
    path: '/admin/platform/models',
    title: 'Models & Keys',
    description: 'Manage platform upstream LLM provider keys, Google Gemini backend mode, and the upstream model catalog.',
    testId: 'screen-platform-models',
    requiredPermissions: [{ obj: 'platform_bifrost', act: 'read' }],
  },
  {
    id: 'S59',
    path: '/devices/$deviceId',
    title: 'Bot Server & Fleet Node Details',
    description: 'Inspect attribution, current period cost, active tasks, daily usage graphs, and history for a bot server or fleet node.',
    testId: 'screen-device-details',
    requiredPermissions: [{ obj: 'device', act: 'read' }],
  },
  {
    id: 'S60',
    path: '/admin/platform/pipeline-prompts',
    title: 'Platform Pipeline & Prompts',
    description: 'Manage versioned platform-wide multi-stage agent pipeline configuration and prompt templates.',
    testId: 'screen-platform-pipeline-prompts',
    requiredPermissions: [{ obj: 'platform_pipeline', act: 'read' }],
  },
  {
    id: 'S61',
    path: '/portal/permissions',
    title: 'Team / Org Permissions',
    description: 'Manage Personal MCP & Allow List, Team-Enabled MCP Servers (per-member auth), Team Integrations, Skills, Plugins, Models/BYOK/Cloud Inference, and Prompts & Storage policies.',
    testId: 'screen-team-permissions',
    requiredPermissions: [{ obj: 'team_permissions', act: 'read' }],
  },
  {
    id: 'S62',
    path: '/admin/platform/model-routing',
    title: 'Auto & Routing Profiles (JEV)',
    description: 'Configure the Platform JEV decisioning engine, per-dip pricing, dip billing metrics, and Platform default profiles.',
    testId: 'screen-platform-jev-routing',
    requiredPermissions: [{ obj: 'platform_jev', act: 'read' }],
  },
  {
    id: 'S63',
    path: '/portal/model-routing',
    title: 'Team Routing Profiles (JEV)',
    description: 'Configure Team-specific JEV routing profiles, Platform profile availability, and individual member routing policy.',
    testId: 'screen-team-jev-routing',
    requiredPermissions: [{ obj: 'team_jev', act: 'read' }],
  },
] as const;
