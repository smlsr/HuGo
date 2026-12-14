import { useMemo, useState, type FormEvent } from 'react';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
  Input,
  ScreenState,
  StatusPill,
  type ScreenLifecycleState,
} from '../../components/ui';
import { InstallCard, type InstallCardPlugin, type InstallConsentAnswer } from '../../components/chat';
import { PermissionGate, useOnlineStatus, usePermissions } from '../../app/auth';
import {
  TeamPolicyBanner,
  TeamSharedPluginsSection,
  useCurrentWorkspaceCapabilities,
} from '../team-permissions/MemberGovernanceWidgets';
import {
  isPluginOfflineError,
  useInstalledPluginsQuery,
  useInstallPluginMutation,
  useRegistryPluginDetailQuery,
  useRegistryVersionsQuery,
  useSearchRegistryQuery,
  useUninstallPluginMutation,
  useUpdatePluginMutation,
  type PluginInstall,
  type RegistryListing,
  type RegistryPlugin,
  type RegistryVersionSummary,
} from './queries';

type ListingFilter = 'all' | RegistryListing;

const LISTING_OPTIONS: readonly { value: ListingFilter; label: string }[] = [
  { value: 'all', label: 'All tiers' },
  { value: 'first_party', label: 'First-party' },
  { value: 'featured', label: 'Featured' },
  { value: 'community', label: 'Community' },
  { value: 'private', label: 'Private' },
] as const;

export function canonicalInstalledName(rawName: string | undefined): string {
  const trimmed = (rawName ?? '').trim();
  if (!trimmed) return '';
  const slashIdx = trimmed.lastIndexOf('/');
  return slashIdx >= 0 ? trimmed.slice(slashIdx + 1) : trimmed;
}

function normalizePublisherId(value: string | undefined): string {
  return (value ?? '').trim().toLowerCase();
}

function registryNamespaceFromEntry(entry: RegistryPlugin): string {
  const explicitNs = normalizePublisherId(entry.namespace);
  if (explicitNs) return explicitNs;
  const name = (entry.name ?? '').trim();
  const slashIdx = name.indexOf('/');
  if (slashIdx > 0) {
    return normalizePublisherId(name.slice(0, slashIdx));
  }
  return '';
}

export function matchesInstalledPublisher(
  installedPublisher: string | undefined,
  entry: RegistryPlugin,
): boolean {
  const expected = normalizePublisherId(installedPublisher);
  if (!expected) return true;

  const domain = normalizePublisherId(entry.verified_domain);
  const ns = registryNamespaceFromEntry(entry);
  const pubId = normalizePublisherId(entry.publisher_id);

  if (!domain && !ns && !pubId) {
    return false;
  }
  return expected === domain || expected === ns || expected === pubId;
}

function readStringArray(rec: Record<string, unknown>, key: string): string[] {
  const val = rec[key];
  if (!Array.isArray(val)) return [];
  return val.filter((v): v is string => typeof v === 'string' && v.trim() !== '').map((v) => v.trim());
}

export interface PluginSkillScriptConsent {
  skill: string;
  script: string;
  sha256: string;
}

export interface PluginPermissionSnapshot {
  sites: string[];
  action_kinds: string[];
  stdio_servers: string[];
  secrets: string[];
  skill_scripts: PluginSkillScriptConsent[];
}

function normalizeScriptSha256(raw: string): string {
  return raw.trim().replace(/^sha256:/i, '').toLowerCase();
}

function readNamedSpecList(rawVal: unknown, fallbackKey?: string): string[] {
  if (!Array.isArray(rawVal)) return [];
  const out: string[] = [];
  for (const item of rawVal) {
    if (typeof item === 'string' && item.trim() !== '') {
      out.push(item.trim());
    } else if (item && typeof item === 'object') {
      const obj = item as Record<string, unknown>;
      const name = typeof obj.name === 'string' && obj.name.trim() !== '' ? obj.name.trim() : '';
      const fallback =
        !name && fallbackKey && typeof obj[fallbackKey] === 'string'
          ? (obj[fallbackKey] as string).trim()
          : '';
      if (name || fallback) {
        out.push(name || fallback);
      }
    }
  }
  return out;
}

function readSkillScripts(rawVal: unknown): PluginSkillScriptConsent[] {
  if (!Array.isArray(rawVal)) return [];
  const out: PluginSkillScriptConsent[] = [];
  for (const item of rawVal) {
    if (!item || typeof item !== 'object') continue;
    const obj = item as Record<string, unknown>;
    const skill = typeof obj.skill === 'string' ? obj.skill.trim() : '';
    const script = typeof obj.script === 'string' ? obj.script.trim() : '';
    const sha256 = typeof obj.sha256 === 'string' ? normalizeScriptSha256(obj.sha256) : '';
    if (!script && !skill) continue;
    out.push({
      skill,
      script: script || 'script',
      sha256,
    });
  }
  return out;
}

/**
 * Extracts a structured snake_case permission snapshot matching the cloud
 * plugin API (`parsePermissionSnapshot` / `validateConsentSkillScripts`).
 */
export function buildPermissionSnapshot(raw: unknown): PluginPermissionSnapshot {
  const sites = new Set<string>();
  const actionKinds = new Set<string>();
  const stdioServers = new Set<string>();
  const secrets = new Set<string>();
  const scriptsByKey = new Map<string, PluginSkillScriptConsent>();

  const collect = (node: unknown) => {
    if (!node || typeof node !== 'object' || Array.isArray(node)) return;
    const rec = node as Record<string, unknown>;

    for (const site of readStringArray(rec, 'sites')) sites.add(site);
    for (const kind of [
      ...readStringArray(rec, 'actionKinds'),
      ...readStringArray(rec, 'action_kinds'),
    ]) {
      actionKinds.add(kind);
    }
    for (const srv of [
      ...readNamedSpecList(rec.stdioServers, 'command'),
      ...readNamedSpecList(rec.stdio_servers, 'command'),
    ]) {
      stdioServers.add(srv);
    }
    for (const secret of readNamedSpecList(rec.secrets)) {
      secrets.add(secret);
    }
    for (const sc of [
      ...readSkillScripts(rec.skillScripts),
      ...readSkillScripts(rec.skill_scripts),
    ]) {
      if (sc.skill && sc.script && sc.sha256) {
        scriptsByKey.set(`${sc.skill}::${sc.script}::${sc.sha256}`, sc);
      }
    }

    if (rec.permissions && typeof rec.permissions === 'object' && !Array.isArray(rec.permissions)) {
      collect(rec.permissions);
    }
  };

  collect(raw);

  const skill_scripts = Array.from(scriptsByKey.values()).sort((a, b) =>
    `${a.skill}/${a.script}:${a.sha256}`.localeCompare(`${b.skill}/${b.script}:${b.sha256}`),
  );

  return {
    sites: Array.from(sites).sort(),
    action_kinds: Array.from(actionKinds).sort(),
    stdio_servers: Array.from(stdioServers).sort(),
    secrets: Array.from(secrets).sort(),
    skill_scripts,
  };
}

/**
 * Compares two SemVer 2.0 version strings (returning >0 if a > b, <0 if a < b, 0 if equal).
 */
export function compareSemver(aRaw: string | undefined, bRaw: string | undefined): number {
  const parse = (raw: string | undefined) => {
    const cleaned = (raw ?? '').trim().replace(/^[vV]/, '').split('+')[0] ?? '';
    const dashIdx = cleaned.indexOf('-');
    const coreStr = dashIdx >= 0 ? cleaned.slice(0, dashIdx) : cleaned;
    const preStr = dashIdx >= 0 ? cleaned.slice(dashIdx + 1) : '';
    const coreParts = coreStr.split('.');
    if (coreParts.length === 0 || coreParts.length > 3) return null;
    const nums = coreParts.map((part) => (/^\d+$/.test(part) ? Number.parseInt(part, 10) : Number.NaN));
    if (nums.some((n) => Number.isNaN(n))) return null;
    return {
      major: nums[0] ?? 0,
      minor: nums[1] ?? 0,
      patch: nums[2] ?? 0,
      pre: preStr ? preStr.split('.') : [],
    };
  };

  const a = parse(aRaw);
  const b = parse(bRaw);
  if (!a || !b) {
    return (aRaw ?? '').localeCompare(bRaw ?? '');
  }
  if (a.major !== b.major) return a.major - b.major;
  if (a.minor !== b.minor) return a.minor - b.minor;
  if (a.patch !== b.patch) return a.patch - b.patch;

  if (a.pre.length === 0 && b.pre.length === 0) return 0;
  if (a.pre.length === 0) return 1;
  if (b.pre.length === 0) return -1;

  const len = Math.max(a.pre.length, b.pre.length);
  for (let i = 0; i < len; i += 1) {
    const ap = a.pre[i];
    const bp = b.pre[i];
    if (ap === undefined) return -1;
    if (bp === undefined) return 1;
    const aNum = /^\d+$/.test(ap);
    const bNum = /^\d+$/.test(bp);
    if (aNum && bNum) {
      const diff = Number.parseInt(ap, 10) - Number.parseInt(bp, 10);
      if (diff !== 0) return diff;
    } else if (aNum) {
      return -1;
    } else if (bNum) {
      return 1;
    } else if (ap !== bp) {
      return ap < bp ? -1 : 1;
    }
  }
  return 0;
}

/**
 * Normalizes a plugin's declared or consented permissions object into deterministic
 * human-readable permission labels for consent cards and permission diffs.
 */
export function extractPermissionList(raw: unknown): string[] {
  if (!raw) return [];
  if (Array.isArray(raw)) {
    return raw.filter((v): v is string => typeof v === 'string' && v.trim() !== '');
  }
  if (typeof raw !== 'object') return [];
  const rec = raw as Record<string, unknown>;
  const out = new Set<string>();

  for (const kind of [...readStringArray(rec, 'actionKinds'), ...readStringArray(rec, 'action_kinds')]) {
    out.add(`action:${kind}`);
  }
  for (const site of readStringArray(rec, 'sites')) {
    out.add(`site:${site}`);
  }
  for (const secret of readNamedSpecList(rec.secrets)) {
    out.add(`secret:${secret}`);
  }
  for (const srv of [
    ...readNamedSpecList(rec.stdioServers, 'command'),
    ...readNamedSpecList(rec.stdio_servers, 'command'),
  ]) {
    out.add(`stdio:${srv}`);
  }
  for (const perm of readStringArray(rec, 'permissions')) {
    out.add(perm);
  }
  for (const sc of [
    ...readSkillScripts(rec.skillScripts),
    ...readSkillScripts(rec.skill_scripts),
  ]) {
    const labelPath = sc.skill ? `${sc.skill}/${sc.script}` : sc.script;
    const digestSuffix = sc.sha256 ? `@${sc.sha256.slice(0, 12)}` : '';
    out.add(`script:${labelPath}${digestSuffix}`);
  }
  if (rec.permissions && typeof rec.permissions === 'object' && !Array.isArray(rec.permissions)) {
    for (const nested of extractPermissionList(rec.permissions)) {
      out.add(nested);
    }
  }
  return Array.from(out).sort();
}

export interface PermissionDiff {
  added: string[];
  removed: string[];
  unchanged: string[];
}

export function diffPermissions(
  currentPerms: readonly string[],
  targetPerms: readonly string[],
): PermissionDiff {
  const currentSet = new Set(currentPerms);
  const targetSet = new Set(targetPerms);
  const added = targetPerms.filter((p) => !currentSet.has(p));
  const removed = currentPerms.filter((p) => !targetSet.has(p));
  const unchanged = targetPerms.filter((p) => currentSet.has(p));
  return { added, removed, unchanged };
}

function formatListingLabel(listing: string | undefined): string {
  switch (listing) {
    case 'first_party':
      return 'First-party';
    case 'featured':
      return 'Featured';
    case 'private':
      return 'Private';
    case 'community':
    default:
      return 'Community';
  }
}

export function PluginsRoute() {
  const online = useOnlineStatus();
  const { hasPermission } = usePermissions();
  const capabilities = useCurrentWorkspaceCapabilities();
  const personalPluginsAllowed = capabilities ? capabilities.allow_personal_plugins : true;
  const teamApprovedPluginNames = useMemo(() => {
    const names = new Set<string>();
    for (const p of capabilities?.team_plugins ?? []) {
      if (p.enabled && p.plugin_name) {
        names.add(p.plugin_name.trim().toLowerCase());
      }
    }
    return names;
  }, [capabilities?.team_plugins]);
  const canAdmin = hasPermission('plugin', 'admin');

  const [searchInput, setSearchInput] = useState('');
  const [appliedQuery, setAppliedQuery] = useState('');
  const [listingFilter, setListingFilter] = useState<ListingFilter>('all');

  // Install consent modal/card selection
  const [installCandidate, setInstallCandidate] = useState<RegistryPlugin | null>(null);

  // Update permission diff selection
  const [updateTarget, setUpdateTarget] = useState<{
    installed: PluginInstall;
    registryName: string;
    bareSlugFallback: boolean;
  } | null>(null);

  const [actionError, setActionError] = useState<string | null>(null);
  const [actionNotice, setActionNotice] = useState<string | null>(null);

  const installedQuery = useInstalledPluginsQuery();
  const registryQuery = useSearchRegistryQuery(
    appliedQuery,
    listingFilter === 'all' ? undefined : listingFilter,
  );
  const registryDetailQuery = useRegistryPluginDetailQuery(updateTarget?.registryName);
  const publisherMismatch = Boolean(
    updateTarget &&
      registryDetailQuery.data &&
      !matchesInstalledPublisher(updateTarget.installed.publisher, registryDetailQuery.data),
  );
  const blockUnverifiedBareSlugVersions = Boolean(
    updateTarget?.bareSlugFallback &&
      Boolean(updateTarget.installed.publisher?.trim()) &&
      !registryDetailQuery.data,
  );
  const needVersionsFallback =
    Boolean(updateTarget?.registryName) &&
    !registryDetailQuery.isPending &&
    !registryDetailQuery.isError &&
    !publisherMismatch &&
    !blockUnverifiedBareSlugVersions &&
    (!registryDetailQuery.data || !(registryDetailQuery.data.versions?.length));
  const versionsQuery = useRegistryVersionsQuery(updateTarget?.registryName, needVersionsFallback);

  const installMutation = useInstallPluginMutation();
  const updateMutation = useUpdatePluginMutation();
  const uninstallMutation = useUninstallPluginMutation();

  const installed = installedQuery.data ?? [];
  const registryItems = registryQuery.data ?? [];

  const installedBySlug = useMemo(() => {
    const map = new Map<string, PluginInstall>();
    for (const item of installed) {
      if (item.name) {
        map.set(canonicalInstalledName(item.name), item);
      }
    }
    return map;
  }, [installed]);

  const primaryError = installedQuery.error ?? registryQuery.error;
  let screenState: ScreenLifecycleState = 'ready';
  if (!online && installed.length === 0 && registryItems.length === 0 && !installedQuery.data) {
    screenState = 'offline';
  } else if (installedQuery.isPending && registryQuery.isPending) {
    screenState = 'loading';
  } else if (primaryError) {
    screenState = isPluginOfflineError(primaryError) || !online ? 'offline' : 'error';
  } else if (installed.length === 0 && registryItems.length === 0) {
    screenState = 'empty';
  }

  const handleSearchSubmit = (event: FormEvent) => {
    event.preventDefault();
    setActionError(null);
    setAppliedQuery(searchInput.trim());
  };

  const installCardPlugin = useMemo<InstallCardPlugin | null>(() => {
    if (!installCandidate) return null;
    const activeVersionEntry = installCandidate.versions?.find(
      (v) => !v.revoked && (!installCandidate.latest_version || v.version === installCandidate.latest_version),
    );
    const version = (
      installCandidate.latest_version ??
      installCandidate.version ??
      activeVersionEntry?.version ??
      ''
    ).trim();
    const digest = (installCandidate.digest ?? activeVersionEntry?.digest ?? '').trim();
    const permissions = extractPermissionList(
      installCandidate.permissions ?? activeVersionEntry?.permissions,
    );
    return {
      name: canonicalInstalledName(installCandidate.name),
      version,
      digest,
      publisher: installCandidate.verified_domain ?? installCandidate.namespace ?? 'publisher',
      signature_ok: Boolean(installCandidate.signature || installCandidate.verified),
      description: installCandidate.description,
      permissions,
    };
  }, [installCandidate]);

  const handleInstallConsent = async (answer: InstallConsentAnswer) => {
    setActionError(null);
    setActionNotice(null);
    if (!installCandidate || !installCardPlugin) return;
    const rawPerms =
      installCandidate.permissions ??
      installCandidate.versions?.find((v) => v.version === answer.version && !v.revoked)?.permissions;
    const snapshot = buildPermissionSnapshot(rawPerms);
    const consentPayload: Record<string, unknown> = {
      granted: true,
      digest: answer.digest,
      sites: snapshot.sites,
      action_kinds: snapshot.action_kinds,
      stdio_servers: snapshot.stdio_servers,
      secrets: snapshot.secrets,
      ...(snapshot.skill_scripts.length > 0 ? { skill_scripts: snapshot.skill_scripts } : {}),
    };
    try {
      const installedPlugin = await installMutation.mutateAsync({
        name: answer.name,
        version: answer.version,
        digest: answer.digest,
        publisher: installCardPlugin.publisher,
        signature_ok: installCardPlugin.signature_ok,
        consent: consentPayload,
      });
      setInstallCandidate(null);
      setActionNotice(
        `Installed ${installedPlugin.name ?? answer.name}@${installedPlugin.version ?? answer.version}.`,
      );
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : 'Unable to install plugin.';
      setActionError(msg);
      throw err;
    }
  };

  const handleOpenUpdateDiff = (plugin: PluginInstall) => {
    if (!plugin.name) return;
    setActionError(null);
    setActionNotice(null);
    const targetSlug = canonicalInstalledName(plugin.name);
    const matchingRegistry = registryItems.find((item) => {
      if (!item.name || canonicalInstalledName(item.name) !== targetSlug) {
        return false;
      }
      return matchesInstalledPublisher(plugin.publisher, item);
    });
    const registryName = matchingRegistry?.name ?? plugin.name;
    setUpdateTarget({
      installed: plugin,
      registryName,
      bareSlugFallback: !matchingRegistry && !plugin.name.includes('/'),
    });
  };

  const updateVersionsLoading =
    Boolean(updateTarget) &&
    (registryDetailQuery.isPending || (needVersionsFallback && versionsQuery.isLoading));

  const updateVersionsError =
    registryDetailQuery.error ?? (needVersionsFallback ? versionsQuery.error : null);

  const fallbackVersions = useMemo<RegistryVersionSummary[]>(
    () =>
      needVersionsFallback && !blockUnverifiedBareSlugVersions
        ? (versionsQuery.data ?? [])
        : [],
    [needVersionsFallback, blockUnverifiedBareSlugVersions, versionsQuery.data],
  );

  const latestUpdateVersion = useMemo<RegistryVersionSummary | null>(() => {
    if (
      !updateTarget ||
      updateVersionsLoading ||
      updateVersionsError ||
      publisherMismatch ||
      blockUnverifiedBareSlugVersions
    ) {
      return null;
    }
    const installedVer = updateTarget.installed.version ?? '0.0.0';
    const detail = registryDetailQuery.data;
    const candidateList: RegistryVersionSummary[] =
      detail?.versions && detail.versions.length > 0
        ? (detail.versions as RegistryVersionSummary[])
        : fallbackVersions;

    const newerVersions = candidateList.filter(
      (v) =>
        !v.revoked &&
        Boolean(v.version?.trim()) &&
        Boolean(v.digest?.trim()) &&
        compareSemver(v.version, installedVer) > 0,
    );
    if (newerVersions.length > 0) {
      return newerVersions.reduce((best, cur) =>
        compareSemver(cur.version, best.version) > 0 ? cur : best,
      );
    }

    if (
      detail &&
      !detail.revoked &&
      detail.latest_version?.trim() &&
      detail.digest?.trim() &&
      compareSemver(detail.latest_version, installedVer) > 0
    ) {
      return {
        version: detail.latest_version.trim(),
        digest: detail.digest.trim(),
        blob_sha: detail.blob_sha ?? '',
        permissions: detail.permissions,
        price_micros: detail.price_micros ?? 0,
        revoked: false,
        published_at: detail.published_at ?? '',
      };
    }

    return null;
  }, [
    updateTarget,
    updateVersionsLoading,
    updateVersionsError,
    publisherMismatch,
    blockUnverifiedBareSlugVersions,
    registryDetailQuery.data,
    fallbackVersions,
  ]);

  const updateDiffState: 'loading' | 'error' | 'unlisted' | 'available' | 'up_to_date' =
    updateVersionsLoading
      ? 'loading'
      : updateVersionsError
        ? 'error'
        : publisherMismatch ||
            blockUnverifiedBareSlugVersions ||
            (!registryDetailQuery.data && fallbackVersions.length === 0)
          ? 'unlisted'
          : latestUpdateVersion
            ? 'available'
            : 'up_to_date';

  const updatePermissionDiff = useMemo<PermissionDiff | null>(() => {
    if (!updateTarget || !latestUpdateVersion) return null;
    const currentPerms = extractPermissionList(updateTarget.installed.consent);
    const nextPerms = extractPermissionList(latestUpdateVersion.permissions);
    return diffPermissions(currentPerms, nextPerms);
  }, [updateTarget, latestUpdateVersion]);

  const handleConfirmUpdate = async () => {
    if (!updateTarget?.installed.name || !latestUpdateVersion) return;
    setActionError(null);
    setActionNotice(null);
    const pluginName = canonicalInstalledName(updateTarget.installed.name);
    const snapshot = buildPermissionSnapshot(latestUpdateVersion.permissions);
    const structuredPerms: Record<string, unknown> = {
      sites: snapshot.sites,
      action_kinds: snapshot.action_kinds,
      stdio_servers: snapshot.stdio_servers,
      secrets: snapshot.secrets,
      ...(snapshot.skill_scripts.length > 0 ? { skill_scripts: snapshot.skill_scripts } : {}),
    };
    try {
      const updated = await updateMutation.mutateAsync({
        name: pluginName,
        body: {
          version: latestUpdateVersion.version,
          digest: latestUpdateVersion.digest,
          signature_ok: true,
          permissions: structuredPerms,
          consent: {
            granted: true,
            digest: latestUpdateVersion.digest,
            ...structuredPerms,
          },
        },
      });
      setUpdateTarget(null);
      setActionNotice(
        `Updated ${updated.name ?? pluginName} to ${updated.version ?? latestUpdateVersion.version}.`,
      );
    } catch (err: unknown) {
      setActionError(err instanceof Error ? err.message : 'Unable to update plugin.');
    }
  };

  const handleRemovePlugin = async (plugin: PluginInstall) => {
    if (!plugin.name) return;
    setActionError(null);
    setActionNotice(null);
    const pluginName = canonicalInstalledName(plugin.name);
    try {
      await uninstallMutation.mutateAsync(pluginName);
      if (updateTarget && canonicalInstalledName(updateTarget.installed.name) === pluginName) {
        setUpdateTarget(null);
      }
      setActionNotice(`Removed plugin "${pluginName}".`);
    } catch (err: unknown) {
      setActionError(err instanceof Error ? err.message : 'Unable to remove plugin.');
    }
  };

  const handleRetryAll = () => {
    setActionError(null);
    void installedQuery.refetch();
    void registryQuery.refetch();
  };

  return (
    <section data-testid="screen-plugins" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">Plugins &amp; Registry</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Inspect installed signed plugins, search the verified registry, review permission diffs, and manage updates.
          </p>
        </div>

        <StatusPill tone={online ? 'ok' : 'warn'} label={online ? 'Online' : 'Offline'} />
      </header>

      {!personalPluginsAllowed && (
        <TeamPolicyBanner
          testId="plugins-personal-disabled-banner"
          title="Personal Plugins are disabled by your Team"
          description="Only Team-approved plugins shared by your organization administrator can be installed."
        />
      )}

      {capabilities && (capabilities.team_plugins?.length ?? 0) > 0 && (
        <TeamSharedPluginsSection
          items={capabilities.team_plugins}
          accountName={capabilities.account_name || capabilities.account_slug}
        />
      )}

      {/* Registry search bar */}
      <form
        onSubmit={handleSearchSubmit}
        className="flex flex-wrap items-center gap-2 border p-3"
        style={{
          backgroundColor: 'var(--hugo-surface-card)',
          borderColor: 'var(--hugo-fill-border)',
          borderRadius: 'var(--hugo-radius-lg)',
        }}
      >
        <Input
          aria-label="Search plugin registry"
          data-testid="registry-search-input"
          placeholder="Search plugins by name, publisher, or keyword (e.g. acme-crm)…"
          value={searchInput}
          onChange={(e) => setSearchInput(e.target.value)}
          className="flex-1 min-w-[220px]"
        />
        <select
          aria-label="Filter registry by tier"
          data-testid="registry-listing-filter"
          value={listingFilter}
          onChange={(e) => setListingFilter(e.target.value as ListingFilter)}
          className="hugo-focus-ring border px-2.5 py-2 text-sm"
          style={{
            backgroundColor: 'var(--hugo-fill-subtle)',
            borderColor: 'var(--hugo-fill-border-strong)',
            color: 'var(--hugo-ink-primary)',
            borderRadius: 'var(--hugo-radius-md)',
          }}
        >
          {LISTING_OPTIONS.map((opt) => (
            <option key={opt.value} value={opt.value}>
              {opt.label}
            </option>
          ))}
        </select>
        <Button
          type="submit"
          variant="primary"
          data-testid="registry-search"
          disabled={!online || registryQuery.isFetching}
        >
          {registryQuery.isFetching ? 'Searching…' : 'Search registry'}
        </Button>
      </form>

      {actionError !== null && (
        <div
          data-testid="plugins-action-error"
          role="alert"
          className="flex flex-wrap items-center justify-between gap-2 border px-3 py-2 text-sm"
          style={{
            backgroundColor: 'var(--hugo-status-error-surface)',
            borderColor: 'var(--hugo-status-error)',
            color: 'var(--hugo-status-error)',
            borderRadius: 'var(--hugo-radius-md)',
          }}
        >
          <span>{actionError}</span>
          <Button size="sm" variant="outline" onClick={handleRetryAll}>
            Retry
          </Button>
        </div>
      )}

      {actionNotice !== null && (
        <div
          data-testid="plugins-action-notice"
          role="status"
          className="border px-3 py-2 text-sm"
          style={{
            backgroundColor: 'var(--hugo-status-ok-surface)',
            borderColor: 'var(--hugo-status-ok)',
            color: 'var(--hugo-status-ok)',
            borderRadius: 'var(--hugo-radius-md)',
          }}
        >
          {actionNotice}
        </div>
      )}

      {/* Install Consent Card (reuses InstallCard with data-testid="install-card" & "install-consent") */}
      {installCardPlugin && canAdmin && (
        <div data-testid="plugin-install-consent-drawer">
          <InstallCard
            plugin={installCardPlugin}
            canInstall={
              online &&
              canAdmin &&
              (personalPluginsAllowed ||
                teamApprovedPluginNames.has(installCardPlugin.name.toLowerCase())) &&
              Boolean(installCardPlugin.version) &&
              Boolean(installCardPlugin.digest)
            }
            onConsent={handleInstallConsent}
            onDecline={() => {
              setInstallCandidate(null);
              setActionNotice(`Install declined for ${installCardPlugin.name}.`);
            }}
          />
        </div>
      )}

      {/* Update Permission Diff Card */}
      {updateTarget && canAdmin && (
        <Card data-testid="plugin-permission-diff" data-update-state={updateDiffState}>
          <CardHeader>
            <div>
              <CardTitle>
                {updateDiffState === 'loading'
                  ? `Checking updates for ${updateTarget.installed.name} (${updateTarget.installed.version})…`
                  : updateDiffState === 'error'
                    ? `Unable to check updates for ${updateTarget.installed.name}`
                    : updateDiffState === 'unlisted'
                      ? `${updateTarget.installed.name} (${updateTarget.installed.version}) is not listed in the registry`
                      : updateDiffState === 'available' && latestUpdateVersion
                        ? `Update ${updateTarget.installed.name}: ${updateTarget.installed.version} → ${latestUpdateVersion.version}`
                        : `${updateTarget.installed.name} (${updateTarget.installed.version}) is up to date`}
              </CardTitle>
              <CardDescription>
                {updateDiffState === 'loading'
                  ? 'Fetching signed version metadata from the plugin registry.'
                  : updateDiffState === 'error'
                    ? 'Registry lookup failed; cannot verify whether a newer version is available.'
                    : updateDiffState === 'unlisted'
                      ? `No registry entry found for "${updateTarget.registryName}". Update availability cannot be verified.`
                      : updateDiffState === 'available'
                        ? 'Review permission changes before approving the new signed digest.'
                        : 'No newer non-revoked version is available in the registry.'}
              </CardDescription>
            </div>
            <StatusPill
              tone={
                updateDiffState === 'loading'
                  ? 'info'
                  : updateDiffState === 'error'
                    ? 'error'
                    : updateDiffState === 'unlisted'
                      ? 'warn'
                      : updateDiffState === 'available' &&
                          updatePermissionDiff &&
                          updatePermissionDiff.added.length > 0
                        ? 'warn'
                        : 'ok'
              }
              label={
                updateDiffState === 'loading'
                  ? 'Checking…'
                  : updateDiffState === 'error'
                    ? 'Lookup failed'
                    : updateDiffState === 'unlisted'
                      ? 'Not in registry'
                      : updateDiffState === 'up_to_date'
                        ? 'Up to date'
                        : updatePermissionDiff && updatePermissionDiff.added.length > 0
                          ? `${updatePermissionDiff.added.length} new permissions`
                          : 'No permission escalation'
              }
            />
          </CardHeader>

          <CardContent className="space-y-3 text-xs">
            {updateDiffState === 'loading' ? (
              <ScreenState state="loading" />
            ) : updateDiffState === 'error' ? (
              <ScreenState
                state="error"
                errorMessage={
                  updateVersionsError instanceof Error
                    ? updateVersionsError.message
                    : 'Unable to load registry plugin details.'
                }
                onRetry={() => {
                  void registryDetailQuery.refetch();
                  if (needVersionsFallback) {
                    void versionsQuery.refetch();
                  }
                }}
              />
            ) : updateDiffState === 'unlisted' ? (
              <p className="m-0" style={{ color: 'var(--hugo-ink-secondary)' }}>
                This installed plugin is not currently listed in the registry, so update availability could not be determined.
              </p>
            ) : updateDiffState === 'up_to_date' || !latestUpdateVersion ? (
              <p className="m-0" style={{ color: 'var(--hugo-ink-secondary)' }}>
                Already running the latest non-revoked version ({updateTarget.installed.version}). No update available.
              </p>
            ) : (
              <>
                <div className="font-mono" style={{ color: 'var(--hugo-ink-secondary)' }}>
                  Target digest: {latestUpdateVersion.digest}
                </div>

                {updatePermissionDiff && (
                  <div className="grid grid-cols-1 gap-2 md:grid-cols-3">
                    <div
                      className="border p-2"
                      style={{
                        borderColor: 'var(--hugo-status-warn)',
                        borderRadius: 'var(--hugo-radius-sm)',
                      }}
                    >
                      <div className="font-semibold">Added ({updatePermissionDiff.added.length})</div>
                      {updatePermissionDiff.added.length === 0 ? (
                        <div style={{ color: 'var(--hugo-ink-muted)' }}>None</div>
                      ) : (
                        <ul className="m-0 list-disc pl-4">
                          {updatePermissionDiff.added.map((p) => (
                            <li key={p}>+ {p}</li>
                          ))}
                        </ul>
                      )}
                    </div>

                    <div
                      className="border p-2"
                      style={{
                        borderColor: 'var(--hugo-fill-border)',
                        borderRadius: 'var(--hugo-radius-sm)',
                      }}
                    >
                      <div className="font-semibold">
                        Removed ({updatePermissionDiff.removed.length})
                      </div>
                      {updatePermissionDiff.removed.length === 0 ? (
                        <div style={{ color: 'var(--hugo-ink-muted)' }}>None</div>
                      ) : (
                        <ul className="m-0 list-disc pl-4">
                          {updatePermissionDiff.removed.map((p) => (
                            <li key={p}>- {p}</li>
                          ))}
                        </ul>
                      )}
                    </div>

                    <div
                      className="border p-2"
                      style={{
                        borderColor: 'var(--hugo-fill-border)',
                        borderRadius: 'var(--hugo-radius-sm)',
                      }}
                    >
                      <div className="font-semibold">
                        Unchanged ({updatePermissionDiff.unchanged.length})
                      </div>
                      {updatePermissionDiff.unchanged.length === 0 ? (
                        <div style={{ color: 'var(--hugo-ink-muted)' }}>None</div>
                      ) : (
                        <ul className="m-0 list-disc pl-4">
                          {updatePermissionDiff.unchanged.map((p) => (
                            <li key={p}>{p}</li>
                          ))}
                        </ul>
                      )}
                    </div>
                  </div>
                )}
              </>
            )}
          </CardContent>

          <CardFooter>
            <Button
              variant="primary"
              data-testid="plugin-update-confirm"
              disabled={updateVersionsLoading || !latestUpdateVersion || updateMutation.isPending}
              onClick={() => void handleConfirmUpdate()}
            >
              {updateMutation.isPending ? 'Updating…' : 'Approve & update'}
            </Button>
            <Button variant="ghost" onClick={() => setUpdateTarget(null)}>
              Cancel
            </Button>
          </CardFooter>
        </Card>
      )}

      <ScreenState
        state={screenState}
        emptyTitle="No installed plugins or registry results"
        emptyDescription="Search the plugin registry above to browse signed plugins."
        errorMessage={primaryError instanceof Error ? primaryError.message : 'Unable to load plugins.'}
        onRetry={handleRetryAll}
        retryTestId="plugins-retry"
      >
        <div className="grid grid-cols-1 gap-4 lg:grid-cols-12">
          {/* Installed Plugins */}
          <div className="space-y-3 lg:col-span-5" data-testid="plugins-installed-list">
            <h2 className="m-0 text-base font-semibold">Installed ({installed.length})</h2>
            {installed.length === 0 ? (
              <ScreenState
                state="empty"
                emptyTitle="No plugins installed"
                emptyDescription="Install a verified plugin from the registry."
              />
            ) : (
              installed.map((plugin) => {
                const perms = extractPermissionList(plugin.consent);
                const slug = canonicalInstalledName(plugin.name);
                return (
                  <Card key={plugin.name ?? plugin.digest} data-testid="installed-plugin-card">
                    <CardHeader>
                      <div>
                        <CardTitle>
                          {plugin.name}@{plugin.version}
                        </CardTitle>
                        <CardDescription>
                          Publisher: {plugin.publisher ?? 'unknown'}
                        </CardDescription>
                      </div>
                      <StatusPill
                        tone={plugin.signature_ok ? 'ok' : 'warn'}
                        label={plugin.signature_ok ? 'Signed' : 'Unverified'}
                      />
                    </CardHeader>

                    <CardContent className="space-y-2 text-xs">
                      {plugin.digest && (
                        <div className="font-mono break-all" style={{ color: 'var(--hugo-ink-muted)' }}>
                          {plugin.digest}
                        </div>
                      )}
                      {perms.length > 0 && (
                        <div className="flex flex-wrap gap-1">
                          {perms.map((p) => (
                            <span
                              key={p}
                              className="border px-1.5 py-0.5 font-mono"
                              style={{
                                borderColor: 'var(--hugo-fill-border)',
                                borderRadius: 'var(--hugo-radius-sm)',
                              }}
                            >
                              {p}
                            </span>
                          ))}
                        </div>
                      )}
                    </CardContent>

                    <CardFooter>
                      <PermissionGate require={{ obj: 'plugin', act: 'admin' }}>
                        <Button
                          size="sm"
                          variant="outline"
                          data-testid="plugin-update"
                          data-plugin-name={slug}
                          disabled={updateMutation.isPending}
                          onClick={() => handleOpenUpdateDiff(plugin)}
                        >
                          Check update
                        </Button>
                        <Button
                          size="sm"
                          variant="danger"
                          data-testid="plugin-remove"
                          data-plugin-name={slug}
                          disabled={uninstallMutation.isPending}
                          onClick={() => void handleRemovePlugin(plugin)}
                        >
                          {uninstallMutation.isPending ? 'Removing…' : 'Remove'}
                        </Button>
                      </PermissionGate>
                    </CardFooter>
                  </Card>
                );
              })
            )}
          </div>

          {/* Registry Results */}
          <div className="space-y-3 lg:col-span-7" data-testid="plugins-registry-list">
            <h2 className="m-0 text-base font-semibold">
              Registry ({registryItems.length})
            </h2>
            {registryQuery.isPending ? (
              <ScreenState state="loading" />
            ) : registryItems.length === 0 ? (
              <ScreenState
                state="empty"
                emptyTitle="No matching plugins in registry"
                emptyDescription="Try clearing the search query or choosing another tier."
              />
            ) : (
              registryItems.map((reg) => {
                const slug = canonicalInstalledName(reg.name);
                const alreadyInstalled = installedBySlug.has(slug);
                const isRevoked = reg.revoked === true;
                const version = reg.latest_version ?? reg.version ?? '1.0.0';
                return (
                  <Card key={reg.name ?? reg.digest} data-testid="registry-plugin-card">
                    <CardHeader>
                      <div>
                        <CardTitle>
                          {reg.name}@{version}
                        </CardTitle>
                        <CardDescription>
                          {reg.description ?? 'Signed HuGo plugin package.'}
                        </CardDescription>
                      </div>
                      <div className="flex flex-wrap items-center gap-1.5">
                        <StatusPill tone="info" label={formatListingLabel(reg.listing)} />
                        {reg.verified && (
                          <StatusPill
                            tone="ok"
                            label={
                              reg.verified_domain
                                ? `Verified (${reg.verified_domain})`
                                : 'Verified publisher'
                            }
                          />
                        )}
                        {isRevoked && <StatusPill tone="error" label="Revoked" />}
                        {alreadyInstalled && <StatusPill tone="ok" label="Installed" />}
                      </div>
                    </CardHeader>

                    <CardContent className="space-y-1 text-xs">
                      {reg.digest && (
                        <div className="font-mono break-all" style={{ color: 'var(--hugo-ink-muted)' }}>
                          Digest: {reg.digest}
                        </div>
                      )}
                      {isRevoked && reg.reason && (
                        <div style={{ color: 'var(--hugo-status-error)' }}>
                          Revocation reason: {reg.reason}
                        </div>
                      )}
                    </CardContent>

                    <CardFooter>
                      <PermissionGate require={{ obj: 'plugin', act: 'admin' }}>
                        {(() => {
                          const blockedByTeamPolicy =
                            !personalPluginsAllowed &&
                            !teamApprovedPluginNames.has(slug.toLowerCase());
                          return (
                            <Button
                              size="sm"
                              variant="primary"
                              data-testid="plugin-install"
                              data-plugin-name={slug}
                              disabled={isRevoked || alreadyInstalled || !online || blockedByTeamPolicy}
                              onClick={() => {
                                setActionError(null);
                                setInstallCandidate(reg);
                              }}
                            >
                              {alreadyInstalled
                                ? 'Installed'
                                : isRevoked
                                  ? 'Revoked'
                                  : blockedByTeamPolicy
                                    ? 'Disabled by Team'
                                    : 'Install'}
                            </Button>
                          );
                        })()}
                      </PermissionGate>
                    </CardFooter>
                  </Card>
                );
              })
            )}
          </div>
        </div>
      </ScreenState>
    </section>
  );
}

export default PluginsRoute;
