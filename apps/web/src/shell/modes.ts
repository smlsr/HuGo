import { useMemo } from 'react';
import { useQuery } from '@tanstack/react-query';
import { useApiClient, type ApiClient } from '../app/api';
import type { AuthUser, PermissionCheck } from '../app/auth';
import type { ScreenId } from '../app/routes';
import type {
  SettingsMenuItemCapability,
  WorkspaceCapabilities,
} from './workspaceCapabilities';
import type { StatusTone } from '../components/ui';

export type WorkspaceMode = 'platform-admin' | 'org-admin' | 'user';

export type AccountMembershipStatus = 'individual' | 'member';

export interface AccountContextSummary {
  readonly status: AccountMembershipStatus;
  readonly orgName?: string;
  readonly accountSlug?: string;
  readonly planId?: string;
  readonly platformAdminActiveCount?: number;
  readonly platformAdminVerified?: boolean;
}

export interface ModeNavItem {
  readonly id: string;
  readonly screenId?: ScreenId;
  readonly label: string;
  readonly to: string;
  readonly testId: string;
  readonly mode: WorkspaceMode;
  readonly requiredPermissions: readonly PermissionCheck[];
  /** Optional alternate destination when `primaryPermissions` are absent (e.g., pure operator opening Platform Audit Logs). */
  readonly primaryPermissions?: readonly PermissionCheck[];
  readonly fallbackTo?: string;
}

export interface WorkspaceModeMetadata {
  readonly mode: WorkspaceMode;
  readonly label: string;
  readonly badgeText: string;
  readonly subtitle: string;
  readonly description: string;
  readonly contextNotice: string | null;
  readonly accentVar: string;
  readonly surfaceTintVar: string;
  readonly statusTone: StatusTone;
}

export const WORKSPACE_MODE_ORDER: readonly WorkspaceMode[] = [
  'platform-admin',
  'org-admin',
  'user',
] as const;

export const PLATFORM_ADMIN_ELIGIBILITY_PERMS: readonly PermissionCheck[] = [
  { obj: 'platform', act: 'read' },
  { obj: 'platform', act: 'admin' },
  { obj: 'platform_maintenance', act: 'read' },
  { obj: 'platform_admin', act: 'read' },
  { obj: 'platform_org', act: 'read' },
  { obj: 'platform_audit', act: 'read' },
  { obj: 'platform_plan', act: 'read' },
  { obj: 'platform_pipeline', act: 'read' },
  { obj: 'platform_secret', act: 'read' },
  { obj: 'platform_otel', act: 'read' },
  { obj: 'platform_bifrost', act: 'read' },
  { obj: 'platform_jev', act: 'read' },
] as const;

export const ORG_ADMIN_ELIGIBILITY_PERMS: readonly PermissionCheck[] = [
  { obj: 'account', act: 'admin' },
  { obj: 'member', act: 'admin' },
  { obj: 'billing', act: 'read' },
  { obj: 'billing', act: 'admin' },
  { obj: 'audit', act: 'read' },
  { obj: 'policy', act: 'admin' },
  { obj: 'oidc_provider', act: 'admin' },
  { obj: 'token_policy', act: 'admin' },
  { obj: 'team_inference', act: 'admin' },
  { obj: 'team_permissions', act: 'admin' },
  { obj: 'team_jev', act: 'admin' },
  { obj: 'model_policy', act: 'admin' },
  { obj: 'knowledge', act: 'admin' },
  { obj: 'browser_backend', act: 'admin' },
  { obj: 'browser_routing', act: 'admin' },
  { obj: 'integration_policy', act: 'admin' },
  { obj: 'scim', act: 'admin' },
  { obj: 'api_key', act: 'admin' },
  { obj: 'plugin', act: 'admin' },
  { obj: 'device', act: 'admin' },
  { obj: 'computer', act: 'admin' },
  { obj: 'mfa_policy', act: 'admin' },
] as const;

export const USER_MODE_ELIGIBILITY_PERMS: readonly PermissionCheck[] = [
  { obj: 'bot', act: 'read' },
  { obj: 'approval', act: 'read' },
  { obj: 'board', act: 'read' },
  { obj: 'routine', act: 'read' },
  { obj: 'conversation', act: 'read' },
  { obj: 'channel', act: 'read' },
  { obj: 'skill', act: 'read' },
  { obj: 'knowledge', act: 'read' },
  { obj: 'research', act: 'read' },
  { obj: 'computer', act: 'read' },
  { obj: 'device', act: 'read' },
  { obj: 'assignment', act: 'read' },
  { obj: 'credential', act: 'read' },
  { obj: 'storage', act: 'read' },
  { obj: 'integration_policy', act: 'read' },
  { obj: 'model_profile', act: 'read' },
  { obj: 'user_byok', act: 'read' },
  { obj: 'user_jev', act: 'read' },
  { obj: 'prompt', act: 'read' },
  { obj: 'plugin', act: 'read' },
  { obj: 'mcp_server', act: 'read' },
  { obj: 'inference', act: 'use' },
  { obj: 'calendar', act: 'read' },
  { obj: 'kv', act: 'read' },
  { obj: 'dm', act: 'read' },
] as const;

export function getWorkspaceModeMetadata(mode: WorkspaceMode): WorkspaceModeMetadata {
  switch (mode) {
    case 'platform-admin':
      return {
        mode: 'platform-admin',
        label: 'Platform Admin',
        badgeText: 'PLATFORM ADMIN',
        subtitle: 'System Control Plane · Global Infrastructure',
        description:
          'Manage system health, teams/orgs, Platform Admins, secrets vault, HuGo Inference & Bifrost Router, OTel, and audit.',
        contextNotice:
          'Platform Admin Mode — System-wide controls affecting all organizations, secrets, routing, and platform health.',
        accentVar: 'var(--hugo-identity-amber)',
        surfaceTintVar: 'var(--hugo-status-warn-surface)',
        statusTone: 'warn',
      };
    case 'org-admin':
      return {
        mode: 'org-admin',
        label: 'Team / Org Admin',
        badgeText: 'TEAM / ORG ADMIN',
        subtitle: 'Organization Governance, Team & Fleet',
        description:
          'Manage team members, org resources, policies & rules, audit logs, billing, and governance.',
        contextNotice:
          'Team / Org Admin Mode — Manage members, org resources, policies, audit logs, budgets, and governance.',
        accentVar: 'var(--hugo-identity-indigo)',
        surfaceTintVar: 'var(--hugo-status-info-surface)',
        statusTone: 'info',
      };
    case 'user':
      return {
        mode: 'user',
        label: 'User',
        badgeText: 'USER WORKSPACE',
        subtitle: 'Bots, Tasks & Personal Workspace',
        description:
          'Access named bots and tasks, message boards, routines, approvals, knowledge, and companions.',
        contextNotice: null,
        accentVar: 'var(--hugo-identity-teal)',
        surfaceTintVar: 'var(--hugo-status-ok-surface)',
        statusTone: 'ok',
      };
    default: {
      const _exhaustive: never = mode;
      return _exhaustive;
    }
  }
}

export const MODE_NAV_ITEMS: Readonly<Record<WorkspaceMode, readonly ModeNavItem[]>> = {
  'platform-admin': [
    {
      id: 'operator',
      screenId: 'S29',
      label: 'Operator Console',
      to: '/operator',
      testId: 'nav-operator',
      mode: 'platform-admin',
      requiredPermissions: [{ obj: 'platform', act: 'read' }],
    },
    {
      id: 'platform-orgs',
      screenId: 'S52',
      label: 'Manage Organizations',
      to: '/admin/platform/orgs',
      testId: 'nav-platform-orgs',
      mode: 'platform-admin',
      requiredPermissions: [{ obj: 'platform_org', act: 'read' }],
    },
    {
      id: 'platform-users',
      screenId: 'S57',
      label: 'Manage Users',
      to: '/admin/platform/users',
      testId: 'nav-platform-users',
      mode: 'platform-admin',
      requiredPermissions: [{ obj: 'platform_org', act: 'read' }],
    },
    {
      id: 'platform-plans',
      screenId: 'S56',
      label: 'Platform Plans',
      to: '/admin/platform/plans',
      testId: 'nav-platform-plans',
      mode: 'platform-admin',
      requiredPermissions: [{ obj: 'platform_plan', act: 'read' }],
    },
    {
      id: 'platform-models',
      screenId: 'S58',
      label: 'Models & Keys',
      to: '/admin/platform/models',
      testId: 'nav-platform-models',
      mode: 'platform-admin',
      requiredPermissions: [{ obj: 'platform_bifrost', act: 'read' }],
    },
    {
      id: 'platform-bifrost',
      screenId: 'S43',
      label: 'Bifrost Manager',
      to: '/admin/platform/bifrost',
      testId: 'nav-platform-bifrost',
      mode: 'platform-admin',
      requiredPermissions: [{ obj: 'platform_bifrost', act: 'read' }],
    },
    {
      id: 'platform-pipeline-prompts',
      screenId: 'S60',
      label: 'Pipeline & Prompts',
      to: '/admin/platform/pipeline-prompts',
      testId: 'nav-platform-pipeline-prompts',
      mode: 'platform-admin',
      requiredPermissions: [{ obj: 'platform_pipeline', act: 'read' }],
    },
    {
      id: 'platform-jev-routing',
      screenId: 'S62',
      label: 'Auto & Routing (JEV)',
      to: '/admin/platform/model-routing',
      testId: 'nav-platform-jev-routing',
      mode: 'platform-admin',
      requiredPermissions: [{ obj: 'platform_jev', act: 'read' }],
    },
    {
      id: 'platform-health',
      screenId: 'S21',
      label: 'System Health',
      to: '/admin/system/health',
      testId: 'nav-platform-health',
      mode: 'platform-admin',
      requiredPermissions: [
        { obj: 'platform', act: 'read' },
        { obj: 'audit', act: 'read' },
      ],
    },
    {
      id: 'platform-maintenance',
      screenId: 'S39',
      label: 'Maintenance',
      to: '/admin/platform/maintenance',
      testId: 'nav-platform-maintenance',
      mode: 'platform-admin',
      requiredPermissions: [{ obj: 'platform_maintenance', act: 'read' }],
    },
    {
      id: 'platform-admins',
      screenId: 'S40',
      label: 'Platform Admins',
      to: '/admin/platform/admins',
      testId: 'nav-platform-admins',
      mode: 'platform-admin',
      requiredPermissions: [{ obj: 'platform_admin', act: 'read' }],
    },
    {
      id: 'platform-secrets',
      screenId: 'S41',
      label: 'Secrets Vault',
      to: '/admin/platform/secrets',
      testId: 'nav-platform-secrets',
      mode: 'platform-admin',
      requiredPermissions: [{ obj: 'platform_secret', act: 'read' }],
    },
    {
      id: 'platform-otel',
      screenId: 'S42',
      label: 'OTel Collector',
      to: '/admin/platform/otel',
      testId: 'nav-platform-otel',
      mode: 'platform-admin',
      requiredPermissions: [{ obj: 'platform_otel', act: 'read' }],
    },
    {
      id: 'platform-audit',
      screenId: 'S53',
      label: 'Platform Audit Logs',
      to: '/admin/platform/audit',
      fallbackTo: '/audit',
      primaryPermissions: [{ obj: 'platform_audit', act: 'read' }],
      testId: 'nav-platform-audit',
      mode: 'platform-admin',
      requiredPermissions: [
        { obj: 'platform_audit', act: 'read' },
        { obj: 'audit', act: 'read' },
        { obj: 'platform_admin', act: 'read' },
      ],
    },
  ],
  'org-admin': [
    {
      id: 'portal-members',
      screenId: 'S25',
      label: 'Team / Org Manager',
      to: '/portal/members',
      testId: 'nav-portal-members',
      mode: 'org-admin',
      requiredPermissions: [{ obj: 'member', act: 'read' }],
    },
    {
      id: 'audit',
      screenId: 'S20',
      label: 'Audit Logs',
      to: '/audit',
      testId: 'nav-audit',
      mode: 'org-admin',
      requiredPermissions: [{ obj: 'audit', act: 'read' }],
    },
    {
      id: 'portal-policies',
      screenId: 'S27',
      label: 'Org Rules & Policies',
      to: '/portal/policies',
      testId: 'nav-portal-policies',
      mode: 'org-admin',
      requiredPermissions: [{ obj: 'policy', act: 'read' }],
    },
    {
      id: 'portal-permissions',
      screenId: 'S61',
      label: 'Permissions',
      to: '/portal/permissions',
      testId: 'nav-portal-permissions',
      mode: 'org-admin',
      requiredPermissions: [{ obj: 'team_permissions', act: 'read' }],
    },
    {
      id: 'portal-storage',
      screenId: 'S36',
      label: 'Org Storage',
      to: '/portal/storage',
      testId: 'nav-portal-storage',
      mode: 'org-admin',
      requiredPermissions: [{ obj: 'storage', act: 'read' }],
    },
    {
      id: 'org-fleet',
      screenId: 'S16',
      label: 'Org Fleet & Bot Servers',
      to: '/devices',
      testId: 'nav-org-fleet',
      mode: 'org-admin',
      requiredPermissions: [{ obj: 'device', act: 'read' }],
    },
    {
      id: 'portal-billing',
      screenId: 'S23',
      label: 'Org Billing & Budgets',
      to: '/portal/billing',
      testId: 'nav-portal-billing',
      mode: 'org-admin',
      requiredPermissions: [{ obj: 'billing', act: 'read' }],
    },
    {
      id: 'portal-plan',
      screenId: 'S24',
      label: 'Plan & Limits',
      to: '/portal/plan',
      testId: 'nav-portal-plan',
      mode: 'org-admin',
      requiredPermissions: [{ obj: 'entitlement', act: 'read' }],
    },
    {
      id: 'portal-sso',
      screenId: 'S26',
      label: 'SSO & Identity',
      to: '/portal/sso',
      testId: 'nav-portal-sso',
      mode: 'org-admin',
      requiredPermissions: [{ obj: 'oidc_provider', act: 'admin' }],
    },
    {
      id: 'portal-token-policies',
      screenId: 'S45',
      label: 'Token Policies',
      to: '/portal/token-policies',
      testId: 'nav-portal-token-policies',
      mode: 'org-admin',
      requiredPermissions: [{ obj: 'token_policy', act: 'read' }],
    },
    {
      id: 'portal-team-inference',
      screenId: 'S54',
      label: 'Team Inference & BYOK',
      to: '/portal/team-inference',
      testId: 'nav-portal-team-inference',
      mode: 'org-admin',
      requiredPermissions: [{ obj: 'team_inference', act: 'read' }],
    },
    {
      id: 'portal-jev-routing',
      screenId: 'S63',
      label: 'Team Routing (JEV)',
      to: '/portal/model-routing',
      testId: 'nav-portal-jev-routing',
      mode: 'org-admin',
      requiredPermissions: [{ obj: 'team_jev', act: 'read' }],
    },
    {
      id: 'S38-gov',
      screenId: 'S38',
      label: 'Model Governance',
      to: '/portal/model-governance',
      testId: 'nav-model-governance',
      mode: 'org-admin',
      requiredPermissions: [{ obj: 'model_policy', act: 'admin' }],
    },
    {
      id: 'org-model-profiles',
      screenId: 'S38',
      label: 'Team BYOK & Enabled Models',
      to: '/model-profiles',
      testId: 'nav-model-profiles',
      mode: 'org-admin',
      requiredPermissions: [
        { obj: 'model_profile', act: 'read' },
        { obj: 'model_policy', act: 'read' },
      ],
    },
    {
      id: 'portal-knowledge',
      screenId: 'S33',
      label: 'Knowledge Governance',
      to: '/portal/knowledge',
      testId: 'nav-portal-knowledge',
      mode: 'org-admin',
      requiredPermissions: [{ obj: 'knowledge', act: 'admin' }],
    },
    {
      id: 'portal-browser-backends',
      screenId: 'S34',
      label: 'Browser Routing',
      to: '/portal/browser-backends',
      testId: 'nav-portal-browser-backends',
      mode: 'org-admin',
      requiredPermissions: [
        { obj: 'browser_backend', act: 'admin' },
        { obj: 'browser_routing', act: 'admin' },
      ],
    },
    {
      id: 'portal-publisher',
      screenId: 'S28',
      label: 'Connectors & Publisher',
      to: '/portal/publisher',
      testId: 'nav-portal-publisher',
      mode: 'org-admin',
      requiredPermissions: [{ obj: 'registry', act: 'read' }],
    },
  ],
  user: [
    {
      id: 'roster',
      screenId: 'S02',
      label: 'Bots & Roster',
      to: '/',
      testId: 'nav-roster',
      mode: 'user',
      requiredPermissions: [{ obj: 'bot', act: 'read' }],
    },
    {
      id: 'approvals',
      screenId: 'S10',
      label: 'Approvals Inbox',
      to: '/approvals',
      testId: 'nav-approvals',
      mode: 'user',
      requiredPermissions: [{ obj: 'approval', act: 'read' }],
    },
    {
      id: 'boards',
      screenId: 'S47',
      label: 'Message Boards',
      to: '/boards',
      testId: 'nav-boards',
      mode: 'user',
      requiredPermissions: [{ obj: 'board', act: 'read' }],
    },
    {
      id: 'routines',
      screenId: 'S11',
      label: 'Routines',
      to: '/routines',
      testId: 'nav-routines',
      mode: 'user',
      requiredPermissions: [{ obj: 'routine', act: 'read' }],
    },
    {
      id: 'calendar',
      screenId: 'S50',
      label: 'Calendar & KV',
      to: '/calendar',
      testId: 'nav-calendar',
      mode: 'user',
      requiredPermissions: [{ obj: 'calendar', act: 'read' }],
    },
    {
      id: 'assignments',
      screenId: 'S31',
      label: 'Assignments',
      to: '/assignments',
      testId: 'nav-assignments',
      mode: 'user',
      requiredPermissions: [{ obj: 'assignment', act: 'read' }],
    },
    {
      id: 'knowledge',
      screenId: 'S33',
      label: 'Knowledge',
      to: '/knowledge',
      testId: 'nav-knowledge',
      mode: 'user',
      requiredPermissions: [{ obj: 'knowledge', act: 'read' }],
    },
    {
      id: 'S35',
      screenId: 'S35',
      label: 'Research',
      to: '/research',
      testId: 'nav-research',
      mode: 'user',
      requiredPermissions: [{ obj: 'research', act: 'read' }],
    },
    {
      id: 'companions',
      screenId: 'S15',
      label: 'Companions',
      to: '/companions',
      testId: 'nav-companions',
      mode: 'user',
      requiredPermissions: [{ obj: 'computer', act: 'read' }],
    },
    {
      id: 'devices',
      screenId: 'S16',
      label: 'Devices',
      to: '/devices',
      testId: 'nav-devices',
      mode: 'user',
      requiredPermissions: [{ obj: 'device', act: 'read' }],
    },
    {
      id: 'skills',
      screenId: 'S12',
      label: 'Skills',
      to: '/skills',
      testId: 'nav-skills',
      mode: 'user',
      requiredPermissions: [{ obj: 'skill', act: 'read' }],
    },
    {
      id: 'plugins',
      screenId: 'S13',
      label: 'Plugins',
      to: '/plugins',
      testId: 'nav-plugins',
      mode: 'user',
      requiredPermissions: [{ obj: 'plugin', act: 'read' }],
    },
    {
      id: 'mcp',
      screenId: 'S14',
      label: 'MCP Servers',
      to: '/mcp',
      testId: 'nav-mcp',
      mode: 'user',
      requiredPermissions: [{ obj: 'mcp_server', act: 'read' }],
    },
    {
      id: 'S37',
      screenId: 'S37',
      label: 'Integrations',
      to: '/integrations',
      testId: 'nav-integrations',
      mode: 'user',
      requiredPermissions: [{ obj: 'integration_policy', act: 'read' }],
    },
    {
      id: 'browser-backends',
      screenId: 'S34',
      label: 'Browser Backends',
      to: '/browser-backends',
      testId: 'nav-browser-backends',
      mode: 'user',
      requiredPermissions: [{ obj: 'browser_backend', act: 'read' }],
    },
    {
      id: 'credentials',
      screenId: 'S32',
      label: 'Credentials',
      to: '/credentials',
      testId: 'nav-credentials',
      mode: 'user',
      requiredPermissions: [{ obj: 'credential', act: 'read' }],
    },
    {
      id: 'models',
      screenId: 'S17',
      label: 'Models & BYOK',
      to: '/models',
      testId: 'nav-models',
      mode: 'user',
      requiredPermissions: [
        { obj: 'inference', act: 'use' },
        { obj: 'api_key', act: 'admin' },
        { obj: 'billing', act: 'read' },
      ],
    },
    {
      id: 'my-byok-models',
      screenId: 'S55',
      label: 'Personal BYOK & Models',
      to: '/settings/models',
      testId: 'nav-my-byok-models',
      mode: 'user',
      requiredPermissions: [{ obj: 'user_byok', act: 'read' }],
    },
    {
      id: 'S38',
      screenId: 'S38',
      label: 'Model Profiles',
      to: '/models/profiles',
      testId: 'nav-model-profiles',
      mode: 'user',
      requiredPermissions: [{ obj: 'model_profile', act: 'read' }],
    },
    {
      id: 'prompts',
      screenId: 'S46',
      label: 'Prompts',
      to: '/settings/prompts',
      testId: 'nav-prompts',
      mode: 'user',
      requiredPermissions: [{ obj: 'prompt', act: 'read' }],
    },
    {
      id: 'S36',
      screenId: 'S36',
      label: 'Storage',
      to: '/storage',
      testId: 'nav-storage',
      mode: 'user',
      requiredPermissions: [{ obj: 'storage', act: 'read' }],
    },
    {
      id: 'settings',
      screenId: 'S22',
      label: 'Settings',
      to: '/settings',
      testId: 'nav-settings',
      mode: 'user',
      requiredPermissions: [{ obj: 'self', act: 'read' }],
    },
  ],
};

export function computeEligibleModes(
  hasAnyPermission: (checks: readonly PermissionCheck[]) => boolean,
  accountContext: AccountContextSummary,
): WorkspaceMode[] {
  const eligible: WorkspaceMode[] = [];

  if (
    hasAnyPermission(PLATFORM_ADMIN_ELIGIBILITY_PERMS) ||
    accountContext.platformAdminVerified === true
  ) {
    eligible.push('platform-admin');
  }

  // Individual (personal) accounts never receive Team / Org Admin Mode.
  if (
    accountContext.status === 'member' &&
    hasAnyPermission(ORG_ADMIN_ELIGIBILITY_PERMS)
  ) {
    eligible.push('org-admin');
  }

  if (hasAnyPermission(USER_MODE_ELIGIBILITY_PERMS)) {
    eligible.push('user');
  }

  if (eligible.length === 0 && hasAnyPermission([{ obj: 'self', act: 'read' }])) {
    eligible.push('user');
  }

  return eligible;
}

export function getModeNavItems(
  mode: WorkspaceMode,
  hasAnyPermission: (checks: readonly PermissionCheck[]) => boolean,
): ModeNavItem[] {
  const items = MODE_NAV_ITEMS[mode] ?? [];
  const resolved: ModeNavItem[] = [];
  for (const item of items) {
    if (!hasAnyPermission(item.requiredPermissions)) {
      continue;
    }
    if (
      item.fallbackTo &&
      item.primaryPermissions &&
      !hasAnyPermission(item.primaryPermissions)
    ) {
      let target = item.fallbackTo;
      if (
        item.id === 'platform-audit' &&
        !hasAnyPermission([{ obj: 'audit', act: 'read' }])
      ) {
        target = '/admin/platform/admins';
      }
      resolved.push({ ...item, to: target });
    } else {
      resolved.push(item);
    }
  }
  return resolved;
}

/**
 * CR-036: Everything from `Skills` downward belongs strictly to User Settings Mode.
 * When NOT in Settings Mode, these items are hidden from the User sidebar menu.
 * When IN Settings Mode, ONLY these items are shown below the `<- Back` button.
 */
export const USER_SETTINGS_NAV_IDS: ReadonlySet<string> = new Set([
  'skills',
  'plugins',
  'mcp',
  'S37',
  'browser-backends',
  'credentials',
  'models',
  'my-byok-models',
  'S38',
  'prompts',
  'S36',
  'settings',
]);

export function isUserSettingsPath(pathname: string): boolean {
  const clean = pathname.split('?')[0]?.split('#')[0] ?? '/';
  return (
    clean === '/skills' ||
    clean.startsWith('/skills/') ||
    clean === '/plugins' ||
    clean.startsWith('/plugins/') ||
    clean === '/mcp' ||
    clean.startsWith('/mcp/') ||
    clean === '/integrations' ||
    clean.startsWith('/integrations/') ||
    clean === '/browser-backends' ||
    clean.startsWith('/browser-backends/') ||
    clean === '/credentials' ||
    clean.startsWith('/credentials/') ||
    clean === '/models' ||
    clean.startsWith('/models/') ||
    clean === '/model-profiles' ||
    clean === '/storage' ||
    clean.startsWith('/storage/') ||
    clean === '/settings' ||
    clean.startsWith('/settings/')
  );
}

export interface ResolvedUserSettingsNavItem extends ModeNavItem {
  readonly enabled: boolean;
  readonly personalAllowed: boolean;
  readonly teamSharedCount: number;
  readonly policyBadge?: 'Team only' | 'Disabled';
  readonly policyReason?: string;
}

function capabilityForUserSettingsItem(
  itemId: string,
  capabilities: WorkspaceCapabilities | null | undefined,
): SettingsMenuItemCapability | null {
  const menu = capabilities?.settings_menu;
  if (!menu) return null;
  switch (itemId) {
    case 'skills':
      return menu.skills;
    case 'plugins':
      return menu.plugins;
    case 'mcp':
      return menu.mcp;
    case 'S37':
      return menu.integrations;
    case 'models':
    case 'S38':
      return menu.models;
    case 'my-byok-models':
      return menu.byok;
    case 'prompts':
      return menu.prompts;
    case 'S36':
      return menu.storage;
    default:
      return null;
  }
}

export function getUserPrimaryNavItems(
  hasAnyPermission: (checks: readonly PermissionCheck[]) => boolean,
): ModeNavItem[] {
  return getModeNavItems('user', hasAnyPermission).filter(
    (item) => !USER_SETTINGS_NAV_IDS.has(item.id),
  );
}

export function getUserSettingsNavItems(
  hasAnyPermission: (checks: readonly PermissionCheck[]) => boolean,
  accountContext: AccountContextSummary,
  capabilities?: WorkspaceCapabilities | null,
): ResolvedUserSettingsNavItem[] {
  const allSettingsItems = getModeNavItems('user', hasAnyPermission).filter((item) =>
    USER_SETTINGS_NAV_IDS.has(item.id),
  );

  const isIndividualFallback = accountContext.status === 'individual';
  const isAdminFallback =
    hasAnyPermission([
      { obj: 'team_permissions', act: 'admin' },
      { obj: 'account', act: 'admin' },
      { obj: 'platform_admin', act: 'read' },
      { obj: 'platform', act: 'admin' },
    ]) || accountContext.platformAdminVerified === true;

  const canAccessPrompts =
    capabilities != null
      ? capabilities.can_access_prompts
      : isIndividualFallback || isAdminFallback;
  const canAccessUserStorage =
    capabilities != null ? capabilities.can_access_user_storage : isIndividualFallback;

  const resolved: ResolvedUserSettingsNavItem[] = [];
  for (const item of allSettingsItems) {
    // CR-036 #7: Prompts is shown ONLY if user is an individual or an admin.
    if (item.id === 'prompts' && !canAccessPrompts) {
      continue;
    }
    // CR-036 #8: Storage is shown in User Settings ONLY if individual; Org members manage Storage on Team Org Portal.
    if (item.id === 'S36' && !canAccessUserStorage) {
      continue;
    }

    const cap = capabilityForUserSettingsItem(item.id, capabilities);
    const enabled = cap ? cap.enabled : true;
    const personalAllowed = cap ? cap.personal_allowed : true;
    const teamSharedCount = cap ? cap.team_shared_count : 0;

    let policyBadge: 'Team only' | 'Disabled' | undefined;
    if (!enabled) {
      policyBadge = 'Disabled';
    } else if (!personalAllowed && teamSharedCount > 0) {
      policyBadge = 'Team only';
    }

    resolved.push({
      ...item,
      label: item.id === 'settings' ? 'Account Settings' : item.label,
      enabled,
      personalAllowed,
      teamSharedCount,
      policyBadge,
      policyReason: cap?.reason,
    });
  }

  return resolved;
}

export function getModeLandingPath(
  mode: WorkspaceMode,
  hasAnyPermission: (checks: readonly PermissionCheck[]) => boolean,
): string {
  const items = getModeNavItems(mode, hasAnyPermission);
  switch (mode) {
    case 'platform-admin': {
      const maint = items.find((i) => i.to === '/admin/platform/maintenance');
      if (maint) return maint.to;
      const op = items.find((i) => i.to === '/operator');
      if (op) return op.to;
      return items[0]?.to ?? '/operator';
    }
    case 'org-admin': {
      const members = items.find((i) => i.to === '/portal/members');
      if (members) return members.to;
      const billing = items.find((i) => i.to === '/portal/billing');
      if (billing) return billing.to;
      return items[0]?.to ?? '/portal/members';
    }
    case 'user': {
      const roster = items.find((i) => i.to === '/');
      if (roster) return roster.to;
      return items[0]?.to ?? '/';
    }
    default: {
      const _exhaustive: never = mode;
      return _exhaustive;
    }
  }
}

/**
 * Infers which workspace mode owns a given route pathname so deep-links
 * automatically synchronize the active mode when the user is eligible.
 * Returns `null` for routes shared across modes so the caller's active mode stays sticky.
 */
export function inferModeForPath(
  pathname: string,
  eligibleModes: readonly WorkspaceMode[],
  currentMode?: WorkspaceMode,
): WorkspaceMode | null {
  const clean = pathname.split('?')[0]?.split('#')[0] ?? '/';

  // Platform Admin exclusive routes
  if (
    clean === '/operator' ||
    clean === '/admin/operator' ||
    clean.startsWith('/admin/platform/') ||
    clean.startsWith('/platform/') ||
    clean === '/admin/jev-routing' ||
    clean === '/admin/system/health' ||
    clean === '/admin/health'
  ) {
    return eligibleModes.includes('platform-admin') ? 'platform-admin' : null;
  }

  // Audit logs are shared between Platform Admin and Team / Org Admin when both are eligible.
  if (clean === '/audit') {
    if (
      currentMode &&
      (currentMode === 'platform-admin' || currentMode === 'org-admin') &&
      eligibleModes.includes(currentMode)
    ) {
      return currentMode;
    }
    if (eligibleModes.includes('org-admin')) return 'org-admin';
    if (eligibleModes.includes('platform-admin')) return 'platform-admin';
    return null;
  }

  // Team / Org Admin exclusive portal routes
  if (clean.startsWith('/portal/')) {
    return eligibleModes.includes('org-admin') ? 'org-admin' : null;
  }

  // Shared routes across User and Org Admin stay in the active mode when it
  // owns them, and transition out of Platform Admin (which does not include them).
  if (
    clean === '/devices' ||
    clean.startsWith('/devices/') ||
    clean === '/integrations' ||
    clean === '/models/profiles' ||
    clean === '/model-profiles'
  ) {
    if (
      currentMode &&
      (currentMode === 'user' || currentMode === 'org-admin') &&
      eligibleModes.includes(currentMode)
    ) {
      return null;
    }
    if (clean === '/model-profiles' && eligibleModes.includes('org-admin')) {
      return 'org-admin';
    }
    if (eligibleModes.includes('user')) return 'user';
    if (eligibleModes.includes('org-admin')) return 'org-admin';
    return null;
  }

  // User workspace routes
  if (
    clean === '/' ||
    clean.startsWith('/bots/') ||
    clean.startsWith('/channels/') ||
    clean.startsWith('/approvals') ||
    clean.startsWith('/routines') ||
    clean.startsWith('/boards') ||
    clean === '/calendar' ||
    clean.startsWith('/assignments') ||
    clean.startsWith('/knowledge') ||
    clean.startsWith('/research') ||
    clean.startsWith('/companions') ||
    clean.startsWith('/skills') ||
    clean.startsWith('/plugins') ||
    clean.startsWith('/mcp') ||
    clean.startsWith('/browser-backends') ||
    clean.startsWith('/credentials') ||
    clean === '/models' ||
    clean.startsWith('/settings') ||
    clean.startsWith('/storage') ||
    clean.startsWith('/runs/') ||
    clean.startsWith('/computers/') ||
    clean === '/link'
  ) {
    return eligibleModes.includes('user') ? 'user' : null;
  }

  return null;
}

const MODE_STORAGE_PREFIX = 'hugo.shell.workspace_mode';

function modeStorageKey(userId?: string): string {
  const clean = userId?.trim();
  return clean ? `${MODE_STORAGE_PREFIX}:${clean}` : MODE_STORAGE_PREFIX;
}

export function isWorkspaceMode(value: unknown): value is WorkspaceMode {
  return value === 'platform-admin' || value === 'org-admin' || value === 'user';
}

export function readStoredWorkspaceMode(userId?: string): WorkspaceMode | null {
  if (typeof window === 'undefined') return null;
  try {
    const raw = window.localStorage.getItem(modeStorageKey(userId));
    return isWorkspaceMode(raw) ? raw : null;
  } catch {
    return null;
  }
}

export function writeStoredWorkspaceMode(userId: string | undefined, mode: WorkspaceMode): void {
  if (typeof window === 'undefined') return;
  try {
    window.localStorage.setItem(modeStorageKey(userId), mode);
  } catch {
    // Ignore private-mode or storage quota restrictions.
  }
}

export function formatUserDisplayName(user: AuthUser | null): string {
  if (!user) return 'Signed-in user';
  if (user.name && user.name.trim() !== '') {
    return user.name.trim();
  }
  if (user.email && user.email.trim() !== '') {
    const at = user.email.indexOf('@');
    if (at > 0) {
      return user.email.slice(0, at);
    }
    return user.email.trim();
  }
  return user.id || 'Signed-in user';
}

export function formatUserInitials(name: string): string {
  const words = name
    .trim()
    .split(/[\s._-]+/)
    .filter((part) => part.length > 0);
  if (words.length >= 2) {
    return `${words[0]![0] ?? ''}${words[1]![0] ?? ''}`.toUpperCase();
  }
  return name.trim().slice(0, 2).toUpperCase() || 'HU';
}

function expectedPersonalWorkspaceSlug(email: string | undefined, accountId: string | undefined): string | null {
  const cleanEmail = (email ?? '').trim();
  const cleanId = (accountId ?? '').trim().toLowerCase();
  if (!cleanEmail || !cleanId) return null;
  const at = cleanEmail.indexOf('@');
  const local = (at > 0 ? cleanEmail.slice(0, at) : cleanEmail).toLowerCase();
  const sanitized = local
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 40)
    .replace(/-+$/g, '');
  const base = sanitized || 'user';
  const suffix = cleanId.length > 8 ? cleanId.slice(-8) : cleanId;
  return `${base}-${suffix}`;
}

export function deriveAccountContext(
  user: AuthUser | null,
  accountRecord?: Record<string, unknown> | null,
  platformAdminInfo?: { activeCount?: number; verified?: boolean } | null,
): AccountContextSummary {
  const rawMembership =
    (typeof accountRecord?.membership_status === 'string'
      ? accountRecord.membership_status
      : undefined) ??
    (typeof accountRecord?.membership_type === 'string'
      ? accountRecord.membership_type
      : undefined) ??
    user?.membershipStatus ??
    user?.membershipType;
  const normalizedMembership = rawMembership?.trim().toLowerCase();

  const rawKind =
    (typeof accountRecord?.kind === 'string' ? accountRecord.kind : undefined) ??
    (typeof accountRecord?.account_kind === 'string' ? accountRecord.account_kind : undefined) ??
    user?.accountKind;
  const normalizedKind = rawKind?.trim().toLowerCase();
  const isPersonalFlag = accountRecord?.is_personal === true;

  const rawPlan =
    typeof accountRecord?.plan_id === 'string' ? accountRecord.plan_id.trim().toLowerCase() : undefined;
  const rawSlug =
    (typeof accountRecord?.slug === 'string' && accountRecord.slug.trim() !== ''
      ? accountRecord.slug.trim()
      : undefined) ??
    user?.accountSlug ??
    user?.orgSlug;
  const rawName =
    (typeof accountRecord?.name === 'string' && accountRecord.name.trim() !== ''
      ? accountRecord.name.trim()
      : undefined) ??
    user?.accountName ??
    user?.orgName;

  const personalSlugMatch = expectedPersonalWorkspaceSlug(
    user?.email,
    (typeof accountRecord?.id === 'string' ? accountRecord.id : undefined) ?? user?.accountId,
  );
  const normalizedName = rawName?.trim() ?? '';
  const looksLikePersonalWorkspaceName =
    normalizedName === 'Personal Workspace' || normalizedName.endsWith("'s Workspace");
  const looksLikePersonalSlug =
    rawSlug !== undefined &&
    (rawSlug.toLowerCase().startsWith('personal-') ||
      (personalSlugMatch !== null && rawSlug.toLowerCase() === personalSlugMatch));

  let status: AccountMembershipStatus = 'member';
  if (
    normalizedMembership === 'individual' ||
    isPersonalFlag ||
    normalizedKind === 'personal' ||
    normalizedKind === 'individual' ||
    rawPlan === 'personal'
  ) {
    status = 'individual';
  } else if (
    normalizedMembership === 'member' ||
    normalizedKind === 'org' ||
    normalizedKind === 'team'
  ) {
    status = 'member';
  } else if (looksLikePersonalWorkspaceName || looksLikePersonalSlug) {
    status = 'individual';
  } else if (user && !user.accountId && !accountRecord && !rawName && !rawSlug) {
    status = 'individual';
  }

  return {
    status,
    orgName: status === 'member' ? rawName : undefined,
    accountSlug: rawSlug,
    planId: rawPlan,
    platformAdminActiveCount: platformAdminInfo?.activeCount,
    platformAdminVerified: platformAdminInfo?.verified,
  };
}

export function formatAccountMembershipLabel(
  context: AccountContextSummary,
  eligibleModes: readonly WorkspaceMode[],
): string {
  if (
    eligibleModes.length === 1 &&
    eligibleModes[0] === 'platform-admin' &&
    !context.orgName
  ) {
    return 'Platform Operator';
  }
  if (context.status === 'individual') {
    return 'Individual';
  }
  if (context.orgName) {
    return `${context.orgName} · Member`;
  }
  if (context.accountSlug) {
    return `${context.accountSlug} · Member`;
  }
  return 'Team / Org Member';
}

export const SHELL_ACCOUNT_CONTEXT_QUERY_KEY = ['shell', 'account-context'] as const;

async function fetchAccountRecordOptional(
  api: ApiClient,
  accountId: string,
  signal?: AbortSignal,
): Promise<Record<string, unknown> | null> {
  try {
    const { data, response } = await api.GET('/api/v1/accounts/{accountId}', {
      params: { path: { accountId } },
      signal,
    });
    if (!response.ok || !data || typeof data !== 'object') {
      return null;
    }
    return data as Record<string, unknown>;
  } catch (err) {
    if (signal?.aborted) {
      throw err;
    }
    return null;
  }
}

async function fetchPlatformAdminMembershipOptional(
  api: ApiClient,
  userEmail: string | undefined,
  signal?: AbortSignal,
): Promise<{ activeCount?: number; verified?: boolean } | null> {
  try {
    const { data, response } = await api.GET('/api/v1/platform/admins', { signal });
    if (!response.ok || !data || !Array.isArray(data.items)) {
      return null;
    }
    const items = data.items;
    const emailLower = userEmail?.trim().toLowerCase();
    const activeAdmins = items.filter((item) => item.status !== 'revoked');
    const verified =
      emailLower !== undefined && emailLower !== ''
        ? activeAdmins.some(
            (item) =>
              typeof item.email === 'string' &&
              item.email.trim().toLowerCase() === emailLower,
          )
        : activeAdmins.length > 0;
    return {
      activeCount: activeAdmins.length,
      verified,
    };
  } catch (err) {
    if (signal?.aborted) {
      throw err;
    }
    return null;
  }
}

export function useAccountContextQuery(options: {
  user: AuthUser | null;
  canReadAccount: boolean;
  canReadPlatformAdmins: boolean;
  online: boolean;
}): AccountContextSummary {
  const api = useApiClient();
  const userId = options.user?.id ?? '';
  const accountId = options.user?.accountId ?? '';
  const userEmail = options.user?.email;

  const accountQuery = useQuery({
    queryKey: [...SHELL_ACCOUNT_CONTEXT_QUERY_KEY, 'account', userId, accountId] as const,
    enabled: options.online && options.canReadAccount && accountId !== '',
    staleTime: 60_000,
    queryFn: ({ signal }) => fetchAccountRecordOptional(api, accountId, signal),
  });

  const platformAdminsQuery = useQuery({
    queryKey: [
      ...SHELL_ACCOUNT_CONTEXT_QUERY_KEY,
      'platform-admins',
      userId,
      accountId,
      userEmail ?? '',
    ] as const,
    enabled: options.online && options.canReadPlatformAdmins,
    staleTime: 60_000,
    queryFn: ({ signal }) => fetchPlatformAdminMembershipOptional(api, userEmail, signal),
  });

  return useMemo(
    () =>
      deriveAccountContext(
        options.user,
        accountQuery.data,
        platformAdminsQuery.data,
      ),
    [options.user, accountQuery.data, platformAdminsQuery.data],
  );
}
