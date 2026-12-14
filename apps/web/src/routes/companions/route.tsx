import { useMemo, useState, type FormEvent } from 'react';
import { Link } from '@tanstack/react-router';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
  DialogContent,
  DialogRoot,
  EntityLabel,
  Input,
  ScreenState,
  StatusPill,
  Switch,
  type ScreenLifecycleState,
  type StatusTone,
} from '../../components/ui';
import { PermissionGate, useOnlineStatus, usePermissions } from '../../app/auth';
import {
  isPlanLimitError,
  useComputersQuery,
  useCreateCompanionMutation,
  useDeleteCompanionMutation,
  useEntitlementsQuery,
  useSleepCompanionMutation,
  useWakeCompanionMutation,
  type Computer,
  type CreateCompanionInput,
} from './queries';

const DEFAULT_PROVIDERS: readonly CreateCompanionInput['provider'][] = ['e2b', 'fly', 'docker'];
const DEFAULT_SIZES: readonly CreateCompanionInput['size'][] = ['small', 'standard', 'large'];
const REGIONS = [
  { id: 'us-east', label: 'US East (us-east)' },
  { id: 'us-west', label: 'US West (us-west)' },
  { id: 'eu-central', label: 'EU Central (eu-central)' },
  { id: 'ap-south', label: 'AP South (ap-south)' },
] as const;

function companionStatusBadge(state: string | undefined): { tone: StatusTone; label: string } {
  const normalized = (state ?? '').trim().toLowerCase();
  switch (normalized) {
    case 'running':
    case 'ready':
      return { tone: 'ok', label: 'Running' };
    case 'creating':
    case 'starting':
    case 'waking':
      return { tone: 'info', label: 'Creating' };
    case 'stopping':
    case 'sleeping':
      return { tone: 'warn', label: 'Stopping' };
    case 'stopped':
    case 'asleep':
    case 'idle':
      return { tone: 'idle', label: 'Stopped' };
    case 'error':
    case 'failed':
      return { tone: 'error', label: 'Error' };
    case 'gone':
    case 'destroyed':
      return { tone: 'idle', label: 'Destroyed' };
    default:
      return { tone: 'idle', label: normalized ? normalized : 'Unknown' };
  }
}

function providerLabel(provider: string | undefined): string {
  switch ((provider ?? '').toLowerCase()) {
    case 'e2b':
      return 'E2B Cloud Sandbox';
    case 'fly':
      return 'Fly.io Machine';
    case 'docker':
      return 'Local Docker';
    default:
      return provider || 'Unknown provider';
  }
}

function sizeLabel(size: string | undefined): string {
  switch ((size ?? '').toLowerCase()) {
    case 'small':
      return 'Small (2 vCPU · 2 GB)';
    case 'standard':
      return 'Standard (4 vCPU · 8 GB)';
    case 'large':
      return 'Large (8 vCPU · 16 GB)';
    default:
      return size || 'Standard';
  }
}

function isRunningState(state: string | undefined): boolean {
  const normalized = (state ?? '').trim().toLowerCase();
  return normalized === 'running' || normalized === 'ready';
}

function isTransitionalState(state: string | undefined): boolean {
  const normalized = (state ?? '').trim().toLowerCase();
  return normalized === 'creating' || normalized === 'starting' || normalized === 'waking' || normalized === 'stopping';
}

export function CompanionsRoute() {
  const online = useOnlineStatus();
  const { permissionsLoaded, hasPermission } = usePermissions();

  const canRead = hasPermission('computer', 'read');
  const canWrite = hasPermission('computer', 'write');
  const canAdmin = hasPermission('computer', 'admin');
  const canReadEntitlements = hasPermission('entitlement', 'read');

  const computersQuery = useComputersQuery(permissionsLoaded && canRead);
  const entitlementsQuery = useEntitlementsQuery(permissionsLoaded && canRead && canReadEntitlements);

  const createMutation = useCreateCompanionMutation();
  const wakeMutation = useWakeCompanionMutation();
  const sleepMutation = useSleepCompanionMutation();
  const deleteMutation = useDeleteCompanionMutation();

  const [createOpen, setCreateOpen] = useState(false);
  const [name, setName] = useState('');
  const [provider, setProvider] = useState<CreateCompanionInput['provider']>('e2b');
  const [size, setSize] = useState<CreateCompanionInput['size']>('standard');
  const [region, setRegion] = useState<string>('us-east');
  const [alwaysOn, setAlwaysOn] = useState(false);
  const [formError, setFormError] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);
  const [limitNotice, setLimitNotice] = useState<string | null>(null);
  const [destroyTarget, setDestroyTarget] = useState<Computer | null>(null);
  const [pendingId, setPendingId] = useState<string | null>(null);

  const entitlements = entitlementsQuery.data ?? null;
  const allowedProviders = useMemo(() => {
    const fromPlan = entitlements?.limits.allowed_providers;
    return fromPlan && fromPlan.length > 0 ? fromPlan : DEFAULT_PROVIDERS;
  }, [entitlements]);

  const allowedSizes = useMemo(() => {
    const fromPlan = entitlements?.limits.allowed_sizes;
    return fromPlan && fromPlan.length > 0 ? fromPlan : DEFAULT_SIZES;
  }, [entitlements]);

  const computers = useMemo(
    () => (computersQuery.data ?? []).filter((c) => (c.state ?? '').toLowerCase() !== 'gone'),
    [computersQuery.data],
  );

  const atCompanionLimit =
    entitlements !== null &&
    entitlements.limits.max_companions >= 0 &&
    entitlements.usage.companions >= entitlements.limits.max_companions;

  const showLimitBanner = atCompanionLimit || limitNotice !== null;

  if (permissionsLoaded && !canRead) {
    return (
      <section data-testid="screen-companions" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="You do not have permission to view companion computers."
          />
        </div>
      </section>
    );
  }

  let lifecycle: ScreenLifecycleState = 'ready';
  if (!permissionsLoaded || computersQuery.isPending) {
    lifecycle = 'loading';
  } else if (!online) {
    lifecycle = 'offline';
  } else if (computersQuery.isError) {
    lifecycle = 'error';
  } else if (computers.length === 0) {
    lifecycle = 'empty';
  }

  const handleOpenCreate = () => {
    setFormError(null);
    setActionError(null);
    if (!allowedProviders.includes(provider) && allowedProviders[0]) {
      setProvider(allowedProviders[0]);
    }
    if (!allowedSizes.includes(size) && allowedSizes[0]) {
      setSize(allowedSizes[0]);
    }
    setCreateOpen(true);
  };

  const handleCreateSubmit = async (event: FormEvent) => {
    event.preventDefault();
    setFormError(null);
    setActionError(null);

    const trimmedName = name.trim();
    if (!trimmedName) {
      setFormError('Enter a name for this companion computer.');
      return;
    }

    try {
      await createMutation.mutateAsync({
        name: trimmedName,
        provider,
        size,
        region,
        always_on: alwaysOn,
      });
      setName('');
      setAlwaysOn(false);
      setLimitNotice(null);
      setCreateOpen(false);
    } catch (err) {
      if (isPlanLimitError(err)) {
        const message =
          err instanceof Error ? err.message : 'Companion limit reached for your current plan.';
        setLimitNotice(message);
        setCreateOpen(false);
      } else {
        setFormError(err instanceof Error ? err.message : 'Unable to create companion.');
      }
    }
  };

  const handleWake = async (computerId: string) => {
    setActionError(null);
    setPendingId(computerId);
    try {
      await wakeMutation.mutateAsync(computerId);
    } catch (err) {
      setActionError(err instanceof Error ? err.message : 'Unable to wake companion.');
    } finally {
      setPendingId(null);
    }
  };

  const handleSleep = async (computerId: string) => {
    setActionError(null);
    setPendingId(computerId);
    try {
      await sleepMutation.mutateAsync(computerId);
    } catch (err) {
      setActionError(err instanceof Error ? err.message : 'Unable to sleep companion.');
    } finally {
      setPendingId(null);
    }
  };

  const handleConfirmDestroy = async () => {
    if (!destroyTarget?.id) return;
    setActionError(null);
    setPendingId(destroyTarget.id);
    try {
      await deleteMutation.mutateAsync(destroyTarget.id);
      setDestroyTarget(null);
    } catch (err) {
      setActionError(err instanceof Error ? err.message : 'Unable to destroy companion.');
    } finally {
      setPendingId(null);
    }
  };

  const renderCompanionsList = () => (
    <div className="space-y-4">
      {entitlements && (
        <Card data-testid="companions-quota-card">
          <CardHeader>
            <div>
              <CardTitle>Plan capacity · {entitlements.plan_name}</CardTitle>
              <CardDescription>
                {entitlements.usage.companions} of {entitlements.limits.max_companions} cloud
                companions used · {entitlements.usage.always_on} of{' '}
                {entitlements.limits.max_always_on} always-on ·{' '}
                {entitlements.limits.computer_hours_per_mo} included hours/mo
              </CardDescription>
            </div>
            <StatusPill
              tone={atCompanionLimit ? 'warn' : 'ok'}
              label={atCompanionLimit ? 'At limit' : 'Within limit'}
            />
          </CardHeader>
        </Card>
      )}

      <div className="grid grid-cols-1 gap-4 md:grid-cols-2" data-testid="companions-list">
        {computers.map((computer) => {
          const id = computer.id ?? computer.name ?? 'unknown';
          const badge = companionStatusBadge(computer.state);
          const running = isRunningState(computer.state);
          const transitional = isTransitionalState(computer.state);
          const busy = pendingId === id || !online;

          return (
            <Card key={id} data-testid="companion-card" data-computer-id={id}>
              <CardHeader>
                <div>
                  <CardTitle>
                    <EntityLabel
                      id={id}
                      displayName={computer.name}
                      fallbackLabel="Companion"
                    />
                  </CardTitle>
                  <CardDescription>
                    {providerLabel(computer.provider)} · {sizeLabel(computer.size)} ·{' '}
                    {computer.region || 'default region'}
                  </CardDescription>
                </div>
                <StatusPill
                  data-testid="companion-status-pill"
                  tone={badge.tone}
                  label={badge.label}
                />
              </CardHeader>
              <CardContent>
                <div
                  className="flex flex-wrap items-center gap-3 text-xs"
                  style={{ color: 'var(--hugo-ink-secondary)' }}
                >
                  <span>Mode: {computer.always_on ? 'Always-on' : 'On-demand'}</span>
                  {computer.role && <span>Role: {computer.role}</span>}
                  {computer.last_active_at && (
                    <span>Last active: {computer.last_active_at}</span>
                  )}
                </div>
              </CardContent>
              <CardFooter className="justify-between">
                <div className="flex flex-wrap items-center gap-2">
                  <PermissionGate require={{ obj: 'computer', act: 'write' }}>
                    {running ? (
                      <Button
                        variant="outline"
                        size="sm"
                        data-testid="companion-sleep"
                        data-computer-id={id}
                        disabled={busy || transitional}
                        onClick={() => void handleSleep(id)}
                      >
                        Sleep
                      </Button>
                    ) : (
                      <Button
                        variant="primary"
                        size="sm"
                        data-testid="companion-wake"
                        data-computer-id={id}
                        disabled={busy || transitional}
                        onClick={() => void handleWake(id)}
                      >
                        Wake
                      </Button>
                    )}
                  </PermissionGate>

                  <PermissionGate require={{ obj: 'computer', act: 'admin' }}>
                    <Button
                      variant="danger"
                      size="sm"
                      data-testid="companion-destroy"
                      data-computer-id={id}
                      disabled={busy}
                      onClick={() => setDestroyTarget(computer)}
                    >
                      Destroy
                    </Button>
                  </PermissionGate>
                </div>

                {running && computer.id && (
                  <div className="flex items-center gap-2 text-xs">
                    <Link
                      to="/computers/$computerId/live"
                      params={{ computerId: computer.id }}
                      className="hugo-focus-ring underline"
                      style={{ color: 'var(--hugo-identity-teal)' }}
                    >
                      Live screen
                    </Link>
                    <PermissionGate require={{ obj: 'computer', act: 'control' }}>
                      <Link
                        to="/computers/$computerId/tools"
                        params={{ computerId: computer.id }}
                        data-testid="companion-tools-link"
                        className="hugo-focus-ring underline"
                        style={{ color: 'var(--hugo-ink-secondary)' }}
                      >
                        Terminal &amp; files
                      </Link>
                    </PermissionGate>
                  </div>
                )}
              </CardFooter>
            </Card>
          );
        })}
      </div>
    </div>
  );

  return (
    <section data-testid="screen-companions" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">Companions</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Manage cloud companion sandboxes, wake or sleep compute, and monitor plan capacity.
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <StatusPill tone={online ? 'ok' : 'warn'} label={online ? 'Online' : 'Offline'} />
          <PermissionGate require={{ obj: 'computer', act: 'write' }}>
            <Button
              variant="primary"
              data-testid="companion-new"
              disabled={!online}
              onClick={handleOpenCreate}
            >
              New companion
            </Button>
          </PermissionGate>
        </div>
      </header>

      {showLimitBanner && (
        <Card
          data-testid="companion-limit"
          role="status"
          style={{ borderColor: 'var(--hugo-status-warn)' }}
        >
          <CardHeader>
            <div>
              <CardTitle>Companion plan limit reached</CardTitle>
              <CardDescription>
                {limitNotice ??
                  `Your ${entitlements?.plan_name ?? 'current'} plan includes up to ${entitlements?.limits.max_companions ?? 0} cloud companions (${entitlements?.usage.companions ?? 0} active). Upgrade your plan to add more companions.`}
              </CardDescription>
            </div>
            <div className="flex items-center gap-2">
              <StatusPill tone="warn" label="Limit reached" />
              <Link
                to="/portal/plan"
                data-testid="companion-plan-link"
                className="hugo-focus-ring hugo-transition inline-flex items-center border px-3 py-1.5 text-sm font-medium"
                style={{
                  borderColor: 'var(--hugo-identity-teal)',
                  backgroundColor: 'var(--hugo-identity-teal)',
                  color: 'var(--hugo-ink-inverse)',
                  borderRadius: 'var(--hugo-radius-md)',
                }}
              >
                View plan &amp; limits
              </Link>
            </div>
          </CardHeader>
        </Card>
      )}

      {actionError && (
        <Card data-testid="companions-action-error" role="alert">
          <CardHeader>
            <div className="flex items-center gap-2">
              <StatusPill tone="error" label="Action failed" />
              <span className="text-sm">{actionError}</span>
            </div>
            <Button
              variant="outline"
              size="sm"
              data-testid="companions-error-retry"
              onClick={() => {
                setActionError(null);
                void computersQuery.refetch();
              }}
            >
              Retry
            </Button>
          </CardHeader>
        </Card>
      )}

      <ScreenState
        state={lifecycle}
        emptyTitle="No companion computers yet"
        emptyDescription={
          canWrite
            ? 'Launch a cloud companion sandbox so your bots can browse, run code, and stay ready.'
            : 'No companion computers are configured for this workspace.'
        }
        errorMessage={computersQuery.error?.message ?? 'Unable to load companion computers.'}
        onRetry={() => void computersQuery.refetch()}
        retryTestId="companions-retry"
      >
        {renderCompanionsList()}
      </ScreenState>

      {canWrite && (
        <DialogRoot open={createOpen} onOpenChange={setCreateOpen}>
          <DialogContent
            title="New companion computer"
            description="Choose a compute provider, size, and region for your new companion."
            data-testid="companion-create-dialog"
          >
            <form onSubmit={(e) => void handleCreateSubmit(e)} className="space-y-4">
              <div className="space-y-1">
                <label htmlFor="companion-name" className="block text-sm font-medium">
                  Name
                </label>
                <Input
                  id="companion-name"
                  data-testid="companion-name-input"
                  placeholder="e.g. atlas-sandbox"
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  required
                />
              </div>

              <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                <div className="space-y-1">
                  <label htmlFor="companion-provider" className="block text-sm font-medium">
                    Provider
                  </label>
                  <select
                    id="companion-provider"
                    data-testid="companion-provider-select"
                    value={provider}
                    onChange={(e) =>
                      setProvider(e.target.value as CreateCompanionInput['provider'])
                    }
                    className="hugo-focus-ring w-full border px-3.5 py-2 text-sm"
                    style={{
                      borderRadius: 'var(--hugo-radius-md)',
                      backgroundColor: 'var(--hugo-fill-subtle)',
                      borderColor: 'var(--hugo-fill-border-strong)',
                      color: 'var(--hugo-ink-primary)',
                    }}
                  >
                    {allowedProviders.map((prov) => (
                      <option key={prov} value={prov}>
                        {providerLabel(prov)}
                      </option>
                    ))}
                  </select>
                </div>

                <div className="space-y-1">
                  <label htmlFor="companion-size" className="block text-sm font-medium">
                    Size
                  </label>
                  <select
                    id="companion-size"
                    data-testid="companion-size-select"
                    value={size}
                    onChange={(e) => setSize(e.target.value as CreateCompanionInput['size'])}
                    className="hugo-focus-ring w-full border px-3.5 py-2 text-sm"
                    style={{
                      borderRadius: 'var(--hugo-radius-md)',
                      backgroundColor: 'var(--hugo-fill-subtle)',
                      borderColor: 'var(--hugo-fill-border-strong)',
                      color: 'var(--hugo-ink-primary)',
                    }}
                  >
                    {allowedSizes.map((sz) => (
                      <option key={sz} value={sz}>
                        {sizeLabel(sz)}
                      </option>
                    ))}
                  </select>
                </div>

                <div className="space-y-1">
                  <label htmlFor="companion-region" className="block text-sm font-medium">
                    Region
                  </label>
                  <select
                    id="companion-region"
                    data-testid="companion-region-select"
                    value={region}
                    onChange={(e) => setRegion(e.target.value)}
                    className="hugo-focus-ring w-full border px-3.5 py-2 text-sm"
                    style={{
                      borderRadius: 'var(--hugo-radius-md)',
                      backgroundColor: 'var(--hugo-fill-subtle)',
                      borderColor: 'var(--hugo-fill-border-strong)',
                      color: 'var(--hugo-ink-primary)',
                    }}
                  >
                    {REGIONS.map((reg) => (
                      <option key={reg.id} value={reg.id}>
                        {reg.label}
                      </option>
                    ))}
                  </select>
                </div>
              </div>

              <div className="pt-1">
                <Switch
                  data-testid="companion-always-on-switch"
                  checked={alwaysOn}
                  onCheckedChange={setAlwaysOn}
                  label="Keep always-on (skips auto-sleep)"
                />
              </div>

              {formError && (
                <p
                  data-testid="companion-form-error"
                  role="alert"
                  className="m-0 text-sm"
                  style={{ color: 'var(--hugo-status-error)' }}
                >
                  {formError}
                </p>
              )}

              <div className="flex items-center justify-end gap-2 pt-2">
                <Button
                  variant="ghost"
                  data-testid="companion-create-cancel"
                  onClick={() => setCreateOpen(false)}
                >
                  Cancel
                </Button>
                <Button
                  type="submit"
                  variant="primary"
                  data-testid="companion-create"
                  disabled={createMutation.isPending || !online}
                >
                  {createMutation.isPending ? 'Creating…' : 'Create companion'}
                </Button>
              </div>
            </form>
          </DialogContent>
        </DialogRoot>
      )}

      {canAdmin && (
        <DialogRoot
          open={destroyTarget !== null}
          onOpenChange={(open) => {
            if (!open) setDestroyTarget(null);
          }}
        >
          <DialogContent
            title="Destroy companion computer?"
            description={`This permanently removes "${destroyTarget?.name ?? destroyTarget?.id ?? ''}" and any unsaved local sandbox state.`}
            data-testid="companion-destroy-dialog"
          >
            <div className="flex items-center justify-end gap-2 pt-3">
              <Button
                variant="ghost"
                data-testid="companion-destroy-cancel"
                onClick={() => setDestroyTarget(null)}
              >
                Cancel
              </Button>
              <Button
                variant="danger"
                data-testid="companion-destroy-confirm"
                disabled={deleteMutation.isPending || !online}
                onClick={() => void handleConfirmDestroy()}
              >
                {deleteMutation.isPending ? 'Destroying…' : 'Confirm destroy'}
              </Button>
            </div>
          </DialogContent>
        </DialogRoot>
      )}
    </section>
  );
}

export default CompanionsRoute;
