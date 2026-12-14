import { useEffect, useMemo, useState, type FormEvent } from 'react';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  DialogContent,
  DialogRoot,
  EntityLabel,
  Input,
  ScreenState,
  StatusPill,
  type ScreenLifecycleState,
  type StatusTone,
} from '../../components/ui';
import { PermissionGate, useOnlineStatus, usePermissions } from '../../app/auth';
import {
  MANAGED_CACHE_CATEGORIES,
  formatBytes,
  useClearLocalCacheMutation,
  usePutStoragePolicyMutation,
  useStorageObjectsQuery,
  useStorageSummaryQuery,
  useToggleStoragePinMutation,
  type ClearLocalCacheResult,
  type StorageCategory,
  type StorageTier,
} from './queries';

const BYTES_PER_GB = 1024 * 1024 * 1024;

function categoryLabel(category: StorageCategory): string {
  switch (category) {
    case 'artifacts':
      return 'Artifacts';
    case 'recordings':
      return 'Recordings';
    case 'browser_cache':
      return 'Browser Cache';
    case 'skill_venvs':
      return 'Skill Venvs';
    case 'offline_db':
      return 'Offline DB';
    case 'logs_temp':
      return 'Logs & Temp';
    default: {
      const _exhaustive: never = category;
      return _exhaustive;
    }
  }
}

function tierDisplay(tier: StorageTier): { tone: StatusTone; label: string } {
  switch (tier) {
    case 'cloud':
      return { tone: 'info', label: 'Cloud tier' };
    case 'host':
      return { tone: 'ok', label: 'Host tier' };
    case 'local_cache':
      return { tone: 'idle', label: 'Local cache' };
    default: {
      const _exhaustive: never = tier;
      return _exhaustive;
    }
  }
}

export interface StorageScreenProps {
  deviceId?: string;
}

/**
 * S36 — Storage & Local Cache Manager (`/storage`).
 * Manages Cloud vs Host storage tiering, per-device local cache quota cap,
 * category breakdown, object pinning, and safe local cache clearing while
 * keeping `browser_auth_profiles` strictly protected.
 */
export function StorageScreen({ deviceId }: StorageScreenProps = {}) {
  const online = useOnlineStatus();
  const { permissionsLoaded, hasPermission } = usePermissions();

  const canRead = hasPermission('storage', 'read');
  const canWrite = hasPermission('storage', 'write');
  const canAdmin = hasPermission('storage', 'admin');

  const [selectedCategory, setSelectedCategory] = useState<'all' | StorageCategory>('all');
  const [defaultTierDraft, setDefaultTierDraft] = useState<StorageTier>('cloud');
  const [capGbDraft, setCapGbDraft] = useState<string>('10');
  const [clearDialogOpen, setClearDialogOpen] = useState(false);
  const [pendingClearCategories, setPendingClearCategories] = useState<StorageCategory[] | null>(
    null,
  );
  const [lastClearResult, setLastClearResult] = useState<ClearLocalCacheResult | null>(null);
  const [notice, setNotice] = useState<string | null>(null);

  const summaryQuery = useStorageSummaryQuery(deviceId, permissionsLoaded && canRead);
  const summary = summaryQuery.data;
  const resolvedDeviceId = deviceId ?? summary?.device_id;
  const objectsFilters = useMemo(
    () => ({
      deviceId: resolvedDeviceId,
      ...(selectedCategory !== 'all' ? { category: selectedCategory } : {}),
    }),
    [resolvedDeviceId, selectedCategory],
  );
  const objectsQuery = useStorageObjectsQuery(
    objectsFilters,
    permissionsLoaded && canRead && Boolean(resolvedDeviceId),
  );

  const savePolicyMutation = usePutStoragePolicyMutation();
  const togglePinMutation = useToggleStoragePinMutation();
  const clearCacheMutation = useClearLocalCacheMutation();

  useEffect(() => {
    const nextSummary = summaryQuery.data;
    if (!nextSummary) {
      return;
    }
    setDefaultTierDraft(nextSummary.default_tier);
    const gb = Math.max(0.01, nextSummary.cache_cap_bytes / BYTES_PER_GB);
    setCapGbDraft(Number(gb.toFixed(2)).toString());
  }, [summaryQuery.data]);

  if (permissionsLoaded && !canRead) {
    return (
      <section data-testid="screen-storage" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="You do not have permission to view storage settings."
          />
        </div>
      </section>
    );
  }

  const objects = objectsQuery.data?.items ?? [];
  const summaryHasNoItems =
    Boolean(summary) &&
    summary!.total_bytes === 0 &&
    summary!.categories.every((c) => c.object_count === 0);

  let lifecycle: ScreenLifecycleState = 'ready';
  if (!permissionsLoaded) {
    lifecycle = 'loading';
  } else if (!online && !summary) {
    lifecycle = 'offline';
  } else if (summaryQuery.isPending) {
    lifecycle = 'loading';
  } else if (!online) {
    lifecycle = 'offline';
  } else if (summaryQuery.isError) {
    lifecycle = 'error';
  } else if (!summary) {
    lifecycle = 'empty';
  }

  const usagePct =
    summary && summary.cache_cap_bytes > 0
      ? Math.min(100, Math.round((summary.local_cache_bytes / summary.cache_cap_bytes) * 100))
      : 0;

  const usageTone: StatusTone =
    usagePct >= 90 ? 'error' : usagePct >= 75 ? 'warn' : 'ok';

  const handleSavePolicy = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!summary) {
      return;
    }
    setNotice(null);
    const parsedGb = Number(capGbDraft);
    const cacheCapBytes = Math.round(parsedGb * BYTES_PER_GB);
    if (!Number.isFinite(parsedGb) || parsedGb <= 0 || cacheCapBytes <= 0) {
      setNotice('Enter a positive cache quota cap in GB.');
      return;
    }
    try {
      const saved = await savePolicyMutation.mutateAsync({
        device_id: summary.device_id,
        default_tier: defaultTierDraft,
        cache_cap_bytes: cacheCapBytes,
        eviction_policy: 'lru_unpinned',
        protect_auth_profiles: true,
      });
      setNotice(
        `Saved storage policy: ${tierDisplay(saved.default_tier).label}, ${formatBytes(saved.cache_cap_bytes)} cache cap.`,
      );
    } catch (err) {
      setNotice(err instanceof Error ? err.message : 'Unable to save storage policy.');
    }
  };

  const handleTogglePin = async (
    sha: string,
    currentlyPinned: boolean,
    objectDeviceId?: string,
  ) => {
    setNotice(null);
    try {
      const updated = await togglePinMutation.mutateAsync({
        sha,
        pin: !currentlyPinned,
        deviceId: objectDeviceId || summary?.device_id || deviceId,
      });
      setNotice(
        updated.pinned
          ? `Pinned ${sha.slice(0, 12)} — protected from LRU eviction.`
          : `Unpinned ${sha.slice(0, 12)} — eligible for LRU eviction once synced.`,
      );
    } catch (err) {
      setNotice(err instanceof Error ? err.message : 'Unable to update object pin.');
    }
  };

  const openClearDialog = (categories: StorageCategory[] | null) => {
    setPendingClearCategories(categories);
    setClearDialogOpen(true);
  };

  const handleConfirmClear = async () => {
    setNotice(null);
    try {
      const result = await clearCacheMutation.mutateAsync({
        device_id: summary?.device_id ?? deviceId,
        ...(pendingClearCategories && pendingClearCategories.length > 0
          ? { categories: pendingClearCategories }
          : {}),
      });
      setLastClearResult(result);
      setClearDialogOpen(false);
      setNotice(
        `Cleared ${result.evicted_count} cached object(s), freed ${formatBytes(result.freed_bytes)}. Auth profiles protected.`,
      );
    } catch (err) {
      setNotice(err instanceof Error ? err.message : 'Failed to clear local cache.');
    }
  };

  return (
    <section data-testid="screen-storage" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-4">
        <div>
          <h1 className="m-0 text-xl font-semibold">Storage &amp; Local Cache</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Manage default Cloud vs Host tiering, local cache quota caps, pinned artifacts, and
            one-click safe cache clearing.
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <StatusPill tone={online ? 'ok' : 'warn'} label={online ? 'Ready' : 'Offline'} />
          <PermissionGate require={{ obj: 'storage', act: 'write' }}>
            <Button
              variant="danger"
              data-testid="storage-clear-cache-btn"
              disabled={!online || !summary || clearCacheMutation.isPending}
              onClick={() => openClearDialog(null)}
            >
              Clear Cache
            </Button>
          </PermissionGate>
        </div>
      </header>

      {notice && (
        <div
          role="status"
          data-testid="storage-notice"
          className="border px-3 py-2 text-sm"
          style={{
            borderRadius: 'var(--hugo-radius-md)',
            borderColor: 'var(--hugo-fill-border-strong)',
            backgroundColor: 'var(--hugo-surface-card)',
          }}
        >
          {notice}
        </div>
      )}

      <ScreenState
        state={lifecycle}
        emptyTitle="No storage telemetry yet"
        emptyDescription="Connect a device or store artifacts to manage tiered storage quotas and local cache eviction."
        errorMessage={
          summaryQuery.error instanceof Error
            ? summaryQuery.error.message
            : 'Unable to load storage summary.'
        }
        onRetry={() => void summaryQuery.refetch()}
        retryTestId="storage-retry-btn"
      >
        {summary && (
          <div className="space-y-4">
            {/* Protected auth profiles banner — always excluded from Clear Cache */}
            <Card data-testid="storage-auth-profiles-protected">
              <CardHeader>
                <div>
                  <CardTitle>Browser Auth Profiles</CardTitle>
                  <CardDescription>
                    Persistent login sessions in <code>browser_auth_profiles</code> are strictly
                    isolated from LRU cache eviction and Clear Cache.
                  </CardDescription>
                </div>
                <StatusPill
                  tone="ok"
                  label={
                    summary.protect_auth_profiles
                      ? 'Protected · Never Evicted'
                      : 'Protected'
                  }
                />
              </CardHeader>
            </Card>

            <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
              {/* Quota & Meter */}
              <Card data-testid="storage-quota-card">
                <CardHeader>
                  <div>
                    <CardTitle>Local Cache Quota</CardTitle>
                    <CardDescription className="text-xs">
                      Device: <EntityLabel id={summary.device_id} />
                    </CardDescription>
                  </div>
                  <StatusPill
                    data-testid="storage-usage-status"
                    tone={usageTone}
                    label={`${usagePct}% of cap`}
                  />
                </CardHeader>
                <CardContent>
                  <div
                    className="h-3 w-full overflow-hidden border"
                    style={{
                      borderRadius: 'var(--hugo-radius-pill)',
                      backgroundColor: 'var(--hugo-fill-subtle)',
                      borderColor: 'var(--hugo-fill-border)',
                    }}
                    role="progressbar"
                    aria-valuenow={usagePct}
                    aria-valuemin={0}
                    aria-valuemax={100}
                    aria-label="Local cache usage"
                  >
                    <div
                      style={{
                        width: `${usagePct}%`,
                        height: '100%',
                        backgroundColor:
                          usageTone === 'error'
                            ? 'var(--hugo-status-error)'
                            : usageTone === 'warn'
                              ? 'var(--hugo-status-warn)'
                              : 'var(--hugo-identity-teal)',
                      }}
                    />
                  </div>
                  <div className="grid grid-cols-2 gap-2 pt-2 text-xs font-mono">
                    <div>
                      <span style={{ color: 'var(--hugo-ink-muted)' }}>Local cache: </span>
                      <span data-testid="storage-local-bytes">
                        {formatBytes(summary.local_cache_bytes)}
                      </span>
                    </div>
                    <div>
                      <span style={{ color: 'var(--hugo-ink-muted)' }}>Quota cap: </span>
                      <span data-testid="storage-cap-bytes">
                        {formatBytes(summary.cache_cap_bytes)}
                      </span>
                    </div>
                    <div>
                      <span style={{ color: 'var(--hugo-ink-muted)' }}>Pinned: </span>
                      <span>{formatBytes(summary.pinned_bytes)}</span>
                    </div>
                    <div>
                      <span style={{ color: 'var(--hugo-ink-muted)' }}>Evictable: </span>
                      <span>{formatBytes(summary.evictable_bytes)}</span>
                    </div>
                  </div>
                </CardContent>
              </Card>

              {/* Tier & Quota Policy Form (admin gated) */}
              <Card data-testid="storage-policy-card">
                <CardHeader>
                  <div>
                    <CardTitle>Tier &amp; Quota Policy</CardTitle>
                    <CardDescription>
                      Choose the default storage tier and LRU cache ceiling for this device.
                    </CardDescription>
                  </div>
                  <StatusPill {...tierDisplay(summary.default_tier)} />
                </CardHeader>
                <CardContent>
                  <form onSubmit={(e) => void handleSavePolicy(e)} className="space-y-3">
                    <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                      <div className="space-y-1">
                        <label htmlFor="storage-default-tier" className="block text-xs font-medium">
                          Default storage tier
                        </label>
                        <select
                          id="storage-default-tier"
                          data-testid="storage-tier-default-select"
                          disabled={!canAdmin || !online}
                          value={defaultTierDraft}
                          onChange={(e) => setDefaultTierDraft(e.target.value as StorageTier)}
                          className="w-full border px-3.5 py-2 text-sm disabled:opacity-50"
                          style={{
                            borderRadius: 'var(--hugo-radius-md)',
                            backgroundColor: 'var(--hugo-fill-subtle)',
                            borderColor: 'var(--hugo-fill-border-strong)',
                            color: 'var(--hugo-ink-primary)',
                          }}
                        >
                          <option value="cloud">Cloud (primary S3/R2 + local LRU cache)</option>
                          <option value="host">Host (keep primary files on local host)</option>
                        </select>
                      </div>

                      <div className="space-y-1">
                        <label htmlFor="storage-cache-cap" className="block text-xs font-medium">
                          Local cache cap (GB)
                        </label>
                        <Input
                          id="storage-cache-cap"
                          type="number"
                          step="any"
                          min="0.01"
                          data-testid="storage-cache-cap-input"
                          disabled={!canAdmin || !online}
                          value={capGbDraft}
                          onChange={(e) => setCapGbDraft(e.target.value)}
                        />
                      </div>
                    </div>

                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <span className="text-xs" style={{ color: 'var(--hugo-ink-muted)' }}>
                        Eviction policy: LRU unpinned (auth profiles locked)
                      </span>
                      <PermissionGate require={{ obj: 'storage', act: 'admin' }}>
                        <Button
                          type="submit"
                          variant="primary"
                          size="sm"
                          data-testid="storage-cache-save-btn"
                          disabled={!online || savePolicyMutation.isPending}
                        >
                          {savePolicyMutation.isPending ? 'Saving…' : 'Save policy'}
                        </Button>
                      </PermissionGate>
                    </div>
                  </form>
                </CardContent>
              </Card>
            </div>

            {lastClearResult && (
              <Card data-testid="storage-clear-result">
                <CardHeader>
                  <CardTitle>Last Clear Cache Summary</CardTitle>
                  <StatusPill
                    tone="ok"
                    label={
                      lastClearResult.protected_auth_profiles_kept
                        ? 'Auth profiles preserved'
                        : 'Completed'
                    }
                  />
                </CardHeader>
                <CardContent>
                  <div className="flex flex-wrap gap-4 font-mono text-xs">
                    <span>Evicted: {lastClearResult.evicted_count}</span>
                    <span>Freed: {formatBytes(lastClearResult.freed_bytes)}</span>
                    <span>Remaining: {formatBytes(lastClearResult.remaining_bytes)}</span>
                    <span>Skipped pinned: {lastClearResult.skipped_pinned}</span>
                    <span>Skipped unsynced: {lastClearResult.skipped_unsynced}</span>
                  </div>
                </CardContent>
              </Card>
            )}

            {/* Category Breakdown & Filters */}
            <Card data-testid="storage-categories-card">
              <CardHeader>
                <div>
                  <CardTitle>Cache Categories</CardTitle>
                  <CardDescription>
                    Filter cached objects by category or clear a single safe category.
                  </CardDescription>
                </div>
                {selectedCategory !== 'all' && (
                  <PermissionGate require={{ obj: 'storage', act: 'write' }}>
                    <Button
                      variant="outline"
                      size="sm"
                      data-testid="storage-clear-category"
                      disabled={!online || clearCacheMutation.isPending}
                      onClick={() => openClearDialog([selectedCategory])}
                    >
                      Clear {categoryLabel(selectedCategory)}
                    </Button>
                  </PermissionGate>
                )}
              </CardHeader>
              <CardContent>
                <div className="flex flex-wrap gap-2">
                  <Button
                    variant={selectedCategory === 'all' ? 'primary' : 'outline'}
                    size="sm"
                    data-testid="storage-category-filter-all"
                    onClick={() => setSelectedCategory('all')}
                  >
                    All ({formatBytes(summary.total_bytes)})
                  </Button>
                  {MANAGED_CACHE_CATEGORIES.map((cat) => {
                    const usage = summary.categories.find((c) => c.category === cat);
                    const active = selectedCategory === cat;
                    return (
                      <Button
                        key={cat}
                        variant={active ? 'primary' : 'outline'}
                        size="sm"
                        data-testid={`storage-category-filter-${cat}`}
                        onClick={() => setSelectedCategory(cat)}
                      >
                        {categoryLabel(cat)} ({formatBytes(usage?.total_bytes ?? 0)})
                      </Button>
                    );
                  })}
                </div>
                {summaryHasNoItems && (
                  <p
                    data-testid="storage-categories-empty"
                    className="mt-3 mb-0 text-xs"
                    style={{ color: 'var(--hugo-ink-secondary)' }}
                  >
                    No cached objects stored on this device yet. Storage tier and quota settings remain active.
                  </p>
                )}
              </CardContent>
            </Card>

            {/* Tiered Objects List with Pin / Unpin */}
            <Card data-testid="storage-objects-card">
              <CardHeader>
                <div>
                  <CardTitle>Tiered Storage Objects</CardTitle>
                  <CardDescription>
                    Pinned objects are excluded from automatic LRU eviction and Clear Cache.
                  </CardDescription>
                </div>
                <StatusPill tone="info" label={`${objects.length} objects`} />
              </CardHeader>
              <CardContent>
                {objectsQuery.isLoading ? (
                  <ScreenState state="loading" />
                ) : objectsQuery.isError ? (
                  <ScreenState
                    state="error"
                    errorMessage={
                      objectsQuery.error instanceof Error
                        ? objectsQuery.error.message
                        : 'Unable to list storage objects.'
                    }
                    onRetry={() => void objectsQuery.refetch()}
                  />
                ) : objects.length === 0 ? (
                  <ScreenState
                    state="empty"
                    emptyTitle="No objects in this category"
                    emptyDescription="Select another category filter or wait for new artifacts to sync."
                  />
                ) : (
                  <ul className="m-0 list-none space-y-2 p-0">
                    {objects.map((obj) => (
                      <li
                        key={obj.id}
                        data-testid={`storage-object-row-${obj.blob_sha}`}
                        className="flex flex-wrap items-center justify-between gap-2 border p-3"
                        style={{
                          borderRadius: 'var(--hugo-radius-md)',
                          borderColor: 'var(--hugo-fill-border)',
                        }}
                      >
                        <div className="min-w-0 flex-1 space-y-1">
                          <div className="flex flex-wrap items-center gap-2">
                            <span className="font-mono text-xs font-semibold">
                              {obj.blob_sha}
                            </span>
                            <StatusPill tone="info" label={categoryLabel(obj.category)} />
                            <StatusPill {...tierDisplay(obj.tier)} />
                            <StatusPill
                              tone={obj.pinned ? 'ok' : 'idle'}
                              label={obj.pinned ? 'Pinned' : 'Evictable'}
                            />
                            <StatusPill
                              tone={obj.cloud_synced ? 'ok' : 'warn'}
                              label={obj.cloud_synced ? 'Cloud synced' : 'Unsynced local'}
                            />
                          </div>
                          <div
                            className="font-mono text-xs"
                            style={{ color: 'var(--hugo-ink-muted)' }}
                          >
                            {formatBytes(obj.size_bytes)} · Device {obj.device_id}
                          </div>
                        </div>

                        <PermissionGate require={{ obj: 'storage', act: 'write' }}>
                          <Button
                            variant={obj.pinned ? 'outline' : 'default'}
                            size="sm"
                            data-testid={`storage-object-pin-${obj.blob_sha}`}
                            disabled={!online || togglePinMutation.isPending}
                            onClick={() =>
                              void handleTogglePin(obj.blob_sha, obj.pinned, obj.device_id)
                            }
                          >
                            {obj.pinned ? 'Unpin' : 'Pin'}
                          </Button>
                        </PermissionGate>
                      </li>
                    ))}
                  </ul>
                )}

                {!canWrite && (
                  <p className="mt-3 mb-0 text-xs" style={{ color: 'var(--hugo-ink-muted)' }}>
                    Read-only access: pinning objects and clearing cache require storage:write;
                    editing quota caps requires storage:admin.
                  </p>
                )}
              </CardContent>
            </Card>
          </div>
        )}
      </ScreenState>

      <DialogRoot open={clearDialogOpen} onOpenChange={setClearDialogOpen}>
        <DialogContent
          title={
            pendingClearCategories && pendingClearCategories.length === 1
              ? `Clear ${categoryLabel(pendingClearCategories[0]!)} cache`
              : 'Clear local cache'
          }
          description="Only unpinned, cloud-synced items in managed cache categories will be evicted. Pinned files, unsynced local files, and browser_auth_profiles are always protected."
          data-testid="storage-clear-dialog"
        >
          <div className="space-y-3 text-sm">
            <div className="space-y-1">
              <div className="text-xs font-medium">Categories targeted:</div>
              <div className="flex flex-wrap gap-1.5">
                {(pendingClearCategories ?? MANAGED_CACHE_CATEGORIES).map((cat) => (
                  <StatusPill key={cat} tone="info" label={categoryLabel(cat)} />
                ))}
              </div>
            </div>
            <div className="flex items-center gap-2">
              <StatusPill tone="ok" label="browser_auth_profiles excluded" />
              <StatusPill tone="ok" label="Pinned objects preserved" />
            </div>
            <div className="flex justify-end gap-2 pt-2">
              <Button variant="ghost" onClick={() => setClearDialogOpen(false)}>
                Cancel
              </Button>
              <Button
                variant="danger"
                data-testid="storage-clear-confirm"
                disabled={clearCacheMutation.isPending}
                onClick={() => void handleConfirmClear()}
              >
                {clearCacheMutation.isPending ? 'Clearing…' : 'Confirm Clear Cache'}
              </Button>
            </div>
          </div>
        </DialogContent>
      </DialogRoot>
    </section>
  );
}

export default StorageScreen;
