import { useEffect, useState, type FormEvent } from 'react';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  Input,
  ScreenState,
  StatusPill,
  Switch,
  type ScreenLifecycleState,
  type StatusTone,
} from '../../components/ui';
import { PermissionGate, useOnlineStatus, usePermissions } from '../../app/auth';
import {
  CLIENT_PLATFORMS,
  CONNECTOR_AUTH_METHODS,
  CONNECTOR_KINDS,
  CONNECTOR_TRANSPORTS,
  CONNECTOR_TRUST_TIERS,
  SKU_KINDS,
  UNIT_KINDS,
  useClientVersionPolicyQuery,
  useKnownDirectoryQuery,
  useOperatorCoreQuery,
  useOperatorPriceListQuery,
  usePutClientVersionPolicyMutation,
  usePutEntitlementOverridesMutation,
  usePutKnownDirectoryEntryMutation,
  usePutPlanMutation,
  usePutPriceListEntryMutation,
  type ClientPlatform,
  type ClientVersionPolicy,
  type EntitlementOverrideEntry,
  type InferenceModel,
  type KnownConnectorDirectoryEntry,
  type KnownDirectoryEntry,
  type Plan,
  type PriceListEntry,
} from './queries';

function serviceTone(status: string): { tone: StatusTone; label: string } {
  const s = status.toLowerCase();
  if (s === 'ok' || s === 'up' || s === 'ready') {
    return { tone: 'ok', label: 'UP' };
  }
  if (s === 'down') {
    return { tone: 'error', label: 'DOWN' };
  }
  return { tone: 'warn', label: status.toUpperCase() || 'DEGRADED' };
}

function parseNonNegInt(raw: string): number {
  const trimmed = raw.trim();
  if (!trimmed) {
    return 0;
  }
  const n = Number(trimmed);
  return Number.isFinite(n) && n >= 0 ? Math.trunc(n) : 0;
}

export function OperatorRoute() {
  const online = useOnlineStatus();
  const { permissionsLoaded, hasPermission } = usePermissions();

  const canRead = hasPermission('platform', 'read');
  const canAdmin = hasPermission('platform', 'admin');
  const canReadPriceList = hasPermission('inference', 'use');
  const canReadDirectory = hasPermission('integration_policy', 'read');

  const coreQuery = useOperatorCoreQuery(permissionsLoaded && canRead);
  const priceListQuery = useOperatorPriceListQuery(
    permissionsLoaded && canRead && canReadPriceList,
  );
  const directoryQuery = useKnownDirectoryQuery(
    permissionsLoaded && canRead && canReadDirectory,
  );

  // Selected client platform for CR-009 version policy
  const [selectedPlatform, setSelectedPlatform] = useState<ClientPlatform>('web');
  const versionPolicyQuery = useClientVersionPolicyQuery(
    selectedPlatform,
    permissionsLoaded && canRead,
  );

  const putPlanMutation = usePutPlanMutation();
  const putOverrideMutation = usePutEntitlementOverridesMutation();
  const putPriceMutation = usePutPriceListEntryMutation();
  const putVersionPolicyMutation = usePutClientVersionPolicyMutation();
  const putDirectoryMutation = usePutKnownDirectoryEntryMutation();

  // Plan form state
  const [planId, setPlanId] = useState('pro');
  const [planName, setPlanName] = useState('Pro');
  const [planEntitlementsJson, setPlanEntitlementsJson] = useState(
    JSON.stringify(
      {
        max_bots: 10,
        max_companions: 3,
        max_always_on: 1,
        computer_hours_per_mo: 100,
        inference_credit_usd: 50,
      },
      null,
      2,
    ),
  );

  // Entitlement override form state
  const [overrideAccountId, setOverrideAccountId] = useState('01J0000000000000000000ACME');
  const [overrideKey, setOverrideKey] = useState('max_companions');
  const [overrideValueRaw, setOverrideValueRaw] = useState('12');
  const [overrideReason, setOverrideReason] = useState('');
  const [savedOverrides, setSavedOverrides] = useState<EntitlementOverrideEntry[]>([]);

  // CR-012 SKU price list form state
  const [skuModel, setSkuModel] = useState('gpt-5');
  const [skuKind, setSkuKind] = useState<string>('llm');
  const [skuProvider, setSkuProvider] = useState('openai');
  const [skuUpstream, setSkuUpstream] = useState('openai/gpt-5');
  const [skuUnitKind, setSkuUnitKind] = useState<string>('token');
  const [skuInputMicros, setSkuInputMicros] = useState('2500000');
  const [skuOutputMicros, setSkuOutputMicros] = useState('10000000');
  const [skuCacheReadMicros, setSkuCacheReadMicros] = useState('625000');
  const [skuCacheWriteMicros, setSkuCacheWriteMicros] = useState('3125000');
  const [skuReasoningMicros, setSkuReasoningMicros] = useState('10000000');
  const [skuEmbeddingMicros, setSkuEmbeddingMicros] = useState('0');
  const [skuAudioInMicros, setSkuAudioInMicros] = useState('0');
  const [skuAudioOutMicros, setSkuAudioOutMicros] = useState('0');
  const [skuImageMicros, setSkuImageMicros] = useState('0');
  const [skuUnitPriceMicros, setSkuUnitPriceMicros] = useState('0');
  const [skuMarkupBps, setSkuMarkupBps] = useState('1500');
  const [skuRateVersion, setSkuRateVersion] = useState('v2');
  const [skuEffectiveFrom, setSkuEffectiveFrom] = useState('');
  const [skuEnabled, setSkuEnabled] = useState(true);
  const [skuLoadedFromCatalog, setSkuLoadedFromCatalog] = useState(false);
  const [savedPriceEntry, setSavedPriceEntry] = useState<PriceListEntry | null>(null);

  // CR-009 Client version policy form state
  const [minVersion, setMinVersion] = useState('0.1.0');
  const [recommendedVersion, setRecommendedVersion] = useState('0.1.0');
  const [forceUpdate, setForceUpdate] = useState(false);
  const [updateUrl, setUpdateUrl] = useState('https://hugo.localtest.me/update/web');
  const [releaseNotesUrl, setReleaseNotesUrl] = useState(
    'https://hugo.localtest.me/releases/0.1.0',
  );
  const [versionMessage, setVersionMessage] = useState('');
  const [savedVersionPolicy, setSavedVersionPolicy] = useState<ClientVersionPolicy | null>(null);

  // CR-009 Known connector directory form state
  const [dirEntryId, setDirEntryId] = useState('github-mcp');
  const [dirDomain, setDirDomain] = useState('github.com');
  const [dirVendor, setDirVendor] = useState('GitHub');
  const [dirKind, setDirKind] = useState<string>('mcp');
  const [dirEndpoint, setDirEndpoint] = useState('https://api.githubcopilot.com/mcp/');
  const [dirTransport, setDirTransport] = useState<string>('streamable_http');
  const [dirAuth, setDirAuth] = useState<string>('oauth21');
  const [dirTrust, setDirTrust] = useState<string>('verified_vendor');
  const [dirCapabilities, setDirCapabilities] = useState('issues, pull_requests');
  const [dirSignature, setDirSignature] = useState('ed25519:operator-signed');
  const [dirRedactedPreviewUrl, setDirRedactedPreviewUrl] = useState<string | null>(null);
  const [savedDirectoryEntry, setSavedDirectoryEntry] = useState<KnownDirectoryEntry | null>(null);

  // Unified feedback banners
  const [statusNotice, setStatusNotice] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);

  useEffect(() => {
    const pol = versionPolicyQuery.data;
    if (!pol) {
      return;
    }
    setMinVersion(pol.min_supported_version);
    setRecommendedVersion(pol.recommended_version);
    setForceUpdate(Boolean(pol.force_update));
    setUpdateUrl(pol.update_url);
    setReleaseNotesUrl(pol.release_notes_url ?? '');
    setVersionMessage(pol.message ?? '');
  }, [versionPolicyQuery.data]);

  if (permissionsLoaded && !canRead) {
    return (
      <section data-testid="screen-operator" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="You do not have permission to access the Operator console."
          />
        </div>
      </section>
    );
  }

  const fleet = coreQuery.data?.fleet;
  const plans = coreQuery.data?.plans ?? [];
  const priceItems = priceListQuery.data?.items ?? [];
  const directoryItems = directoryQuery.data?.items ?? [];

  let lifecycle: ScreenLifecycleState = 'ready';
  if (!online && !coreQuery.data) {
    lifecycle = 'offline';
  } else if (!permissionsLoaded || (coreQuery.isPending && !coreQuery.data)) {
    lifecycle = 'loading';
  } else if (coreQuery.isError && !coreQuery.data) {
    lifecycle = 'error';
  } else if (!online) {
    lifecycle = 'offline';
  } else if (!fleet || (fleet.services.length === 0 && plans.length === 0)) {
    lifecycle = 'empty';
  }

  function loadPlanForEdit(plan: Plan) {
    setPlanId(plan.id);
    setPlanName(plan.name);
    setPlanEntitlementsJson(JSON.stringify(plan.entitlements, null, 2));
  }

  function loadSkuForEdit(model: InferenceModel) {
    setActionError(null);
    setSkuModel(model.id);
    setSkuKind(model.sku_kind ?? 'llm');
    setSkuProvider(model.provider);
    setSkuUpstream(model.upstream_model ?? model.id);
    setSkuInputMicros(String(model.input_per_mtok_micros ?? 0));
    setSkuOutputMicros(String(model.output_per_mtok_micros ?? 0));
    setSkuCacheReadMicros(String(model.cache_read_per_mtok_micros ?? 0));
    setSkuCacheWriteMicros(String(model.cache_write_per_mtok_micros ?? 0));
    setSkuReasoningMicros(String(model.reasoning_per_mtok_micros ?? 0));
    setSkuEmbeddingMicros(String(model.embedding_per_mtok_micros ?? 0));
    // GET /api/v1/inference/models omits unit_kind, unit_price_micros, markup_bps,
    // audio/image rates, and effective_from; clear them so full-replacement PUT
    // cannot silently overwrite stored values with stale defaults (G-049).
    setSkuUnitKind('');
    setSkuUnitPriceMicros('');
    setSkuAudioInMicros('');
    setSkuAudioOutMicros('');
    setSkuImageMicros('');
    setSkuMarkupBps('');
    setSkuRateVersion('');
    setSkuEffectiveFrom('');
    setSkuEnabled(model.enabled ?? true);
    setSkuLoadedFromCatalog(true);
  }

  function loadDirectoryForEdit(entry: KnownConnectorDirectoryEntry) {
    setActionError(null);
    setDirEntryId(entry.id);
    setDirDomain(entry.domain);
    setDirVendor(entry.vendor_name);
    setDirKind(entry.connector_kind);
    // GET /api/v1/integrations/directory strips query/fragment/userinfo from endpoint_url
    // and omits transport and signature; require explicit re-entry before PUT (G-049).
    setDirEndpoint('');
    setDirRedactedPreviewUrl(entry.endpoint_url ?? '');
    setDirTransport('');
    setDirSignature('');
    const hydratedAuth = entry.auth_methods?.find((method) =>
      (CONNECTOR_AUTH_METHODS as readonly string[]).includes(method),
    );
    setDirAuth(hydratedAuth ?? '');
    setDirTrust(entry.trust_tier);
    setDirCapabilities((entry.capabilities ?? []).join(', '));
  }

  async function handlePlanSave(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setActionError(null);
    setStatusNotice(null);

    const id = planId.trim();
    const name = planName.trim();
    if (!id || !name) {
      setActionError('Plan ID and plan name are required.');
      return;
    }

    let parsedEntitlements: Record<string, unknown>;
    try {
      const parsed = JSON.parse(planEntitlementsJson) as unknown;
      if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
        throw new Error('Entitlements must be a JSON object.');
      }
      parsedEntitlements = parsed as Record<string, unknown>;
    } catch (err) {
      setActionError(err instanceof Error ? err.message : 'Invalid entitlements JSON.');
      return;
    }

    try {
      const saved = await putPlanMutation.mutateAsync({
        planId: id,
        body: { name, entitlements: parsedEntitlements },
      });
      setStatusNotice(`Saved plan "${saved.name}" (${saved.id}).`);
    } catch (err) {
      setActionError(err instanceof Error ? err.message : 'Could not save plan.');
    }
  }

  async function handleOverrideSave(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setActionError(null);
    setStatusNotice(null);

    const acctId = overrideAccountId.trim();
    const key = overrideKey.trim();
    const reason = overrideReason.trim();
    if (!acctId || !key || !reason) {
      setActionError('Account ID, override key, and audit reason are required.');
      return;
    }

    let parsedValue: unknown;
    try {
      parsedValue = JSON.parse(overrideValueRaw);
    } catch {
      parsedValue = overrideValueRaw.trim();
    }

    try {
      const result = await putOverrideMutation.mutateAsync({
        accountId: acctId,
        body: {
          reason,
          overrides: { [key]: parsedValue },
        },
      });
      setSavedOverrides(result.overrides ?? []);
      setOverrideReason('');
      setStatusNotice(`Saved entitlement override "${key}" for account ${result.account_id}.`);
    } catch (err) {
      setActionError(err instanceof Error ? err.message : 'Could not save entitlement override.');
    }
  }

  async function handleSkuPriceSave(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setActionError(null);
    setStatusNotice(null);

    const model = skuModel.trim();
    if (!model) {
      setActionError('SKU model key is required.');
      return;
    }
    if (
      !skuUnitKind.trim() ||
      !skuUnitPriceMicros.trim() ||
      !skuAudioInMicros.trim() ||
      !skuAudioOutMicros.trim() ||
      !skuImageMicros.trim() ||
      !skuMarkupBps.trim()
    ) {
      setActionError(
        'Confirm unit kind, unit price, audio/image rates, and markup (bps) explicitly before publishing a full-replacement rate card.',
      );
      return;
    }

    try {
      const entry = await putPriceMutation.mutateAsync({
        model,
        sku_kind: skuKind,
        provider: skuProvider.trim() || 'hugo-cloud',
        upstream_model: skuUpstream.trim() || model,
        unit_kind: skuUnitKind,
        unit_price_micros: parseNonNegInt(skuUnitPriceMicros),
        input_per_mtok_micros: parseNonNegInt(skuInputMicros),
        output_per_mtok_micros: parseNonNegInt(skuOutputMicros),
        cache_read_per_mtok_micros: parseNonNegInt(skuCacheReadMicros),
        cache_write_per_mtok_micros: parseNonNegInt(skuCacheWriteMicros),
        reasoning_per_mtok_micros: parseNonNegInt(skuReasoningMicros),
        embedding_per_mtok_micros: parseNonNegInt(skuEmbeddingMicros),
        audio_in_per_min_micros: parseNonNegInt(skuAudioInMicros),
        audio_out_per_min_micros: parseNonNegInt(skuAudioOutMicros),
        image_per_unit_micros: parseNonNegInt(skuImageMicros),
        markup_bps: parseNonNegInt(skuMarkupBps),
        ...(skuRateVersion.trim() ? { rate_card_version: skuRateVersion.trim() } : {}),
        ...(skuEffectiveFrom.trim() ? { effective_from: skuEffectiveFrom.trim() } : {}),
        enabled: skuEnabled,
      });
      setSkuLoadedFromCatalog(false);
      setSavedPriceEntry(entry);
      setStatusNotice(
        `Saved rate card ${entry.model}@${entry.rate_card_version} effective ${entry.effective_from}.`,
      );
    } catch (err) {
      setActionError(err instanceof Error ? err.message : 'Could not save SKU price list entry.');
    }
  }

  async function handleVersionPolicySave(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setActionError(null);
    setStatusNotice(null);

    if (!minVersion.trim() || !recommendedVersion.trim() || !updateUrl.trim()) {
      setActionError('Minimum version, recommended version, and update URL are required.');
      return;
    }

    try {
      const saved = await putVersionPolicyMutation.mutateAsync({
        platform: selectedPlatform,
        body: {
          min_supported_version: minVersion.trim(),
          recommended_version: recommendedVersion.trim(),
          force_update: forceUpdate,
          update_url: updateUrl.trim(),
          ...(releaseNotesUrl.trim() ? { release_notes_url: releaseNotesUrl.trim() } : {}),
          ...(versionMessage.trim() ? { message: versionMessage.trim() } : {}),
        },
      });
      setSavedVersionPolicy(saved);
      setStatusNotice(
        `Updated ${saved.platform} version policy (min ${saved.min_supported_version}, force update: ${saved.force_update ? 'On' : 'Off'}).`,
      );
    } catch (err) {
      setActionError(err instanceof Error ? err.message : 'Could not save client version policy.');
    }
  }

  async function handleDirectorySave(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setActionError(null);
    setStatusNotice(null);

    const entryId = dirEntryId.trim();
    if (
      !entryId ||
      !dirDomain.trim() ||
      !dirVendor.trim() ||
      !dirEndpoint.trim() ||
      !dirTransport.trim() ||
      !dirAuth.trim() ||
      !dirSignature.trim()
    ) {
      setActionError(
        'Entry ID, domain pattern, vendor name, full unredacted endpoint URL, transport, auth method, and signature are required.',
      );
      return;
    }

    const capabilities = dirCapabilities
      .split(',')
      .map((s) => s.trim())
      .filter(Boolean);

    try {
      const saved = await putDirectoryMutation.mutateAsync({
        entryId,
        body: {
          domain_pattern: dirDomain.trim().toLowerCase(),
          vendor_name: dirVendor.trim(),
          connector_kind: dirKind,
          endpoint_url: dirEndpoint.trim(),
          transport: dirTransport,
          auth_method: dirAuth,
          trust_tier: dirTrust,
          capabilities,
          signature: dirSignature.trim(),
        },
      });
      setDirRedactedPreviewUrl(null);
      setSavedDirectoryEntry(saved);
      setStatusNotice(
        `Saved known connector directory entry "${saved.vendor_name}" (${saved.id}).`,
      );
    } catch (err) {
      setActionError(
        err instanceof Error ? err.message : 'Could not save connector directory entry.',
      );
    }
  }

  const consoleContent = fleet ? (
    <div className="space-y-6">
      {/* 1. Fleet Detail */}
      <Card data-testid="operator-fleet-card">
        <CardHeader>
          <div>
            <CardTitle>Fleet health &amp; build parity</CardTitle>
            <CardDescription className="font-mono text-xs">
              Reference version: {fleet.version} · {fleet.upServices}/{fleet.totalServices} up ·{' '}
              {fleet.matchedServices}/{fleet.totalServices} aligned
            </CardDescription>
          </div>
          <div className="flex items-center gap-2">
            <StatusPill
              tone={fleet.allUp ? 'ok' : 'error'}
              label={fleet.allUp ? 'All UP' : 'Degraded'}
            />
            <StatusPill
              tone={fleet.allVersionMatch ? 'ok' : 'warn'}
              label={fleet.allVersionMatch ? 'Parity OK' : 'Version drift'}
            />
          </div>
        </CardHeader>
        <CardContent>
          <div className="overflow-x-auto">
            <table className="w-full border-collapse text-left text-xs" data-testid="operator-fleet-table">
              <thead>
                <tr
                  className="border-b uppercase tracking-wide"
                  style={{
                    borderColor: 'var(--hugo-fill-border)',
                    color: 'var(--hugo-ink-muted)',
                  }}
                >
                  <th className="py-1.5 pr-3 font-medium">Service</th>
                  <th className="py-1.5 pr-3 font-medium">Kind</th>
                  <th className="py-1.5 pr-3 font-medium">Version</th>
                  <th className="py-1.5 pr-3 font-medium">Status</th>
                  <th className="py-1.5 font-medium">Parity</th>
                </tr>
              </thead>
              <tbody>
                {[...fleet.services, ...fleet.runnerd].map((row) => {
                  const pill = serviceTone(row.status);
                  return (
                    <tr
                      key={`${row.kind}-${row.service}`}
                      data-testid="operator-fleet-row"
                      className="border-b"
                      style={{ borderColor: 'var(--hugo-fill-border)' }}
                    >
                      <td className="py-2 pr-3 font-mono font-medium">{row.service}</td>
                      <td className="py-2 pr-3">{row.kind}</td>
                      <td className="py-2 pr-3 font-mono">{row.version}</td>
                      <td className="py-2 pr-3">
                        <StatusPill tone={pill.tone} label={pill.label} />
                      </td>
                      <td className="py-2">
                        <StatusPill
                          tone={row.versionMatch ? 'ok' : 'warn'}
                          label={row.versionMatch ? 'Aligned' : 'Drift'}
                        />
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </CardContent>
      </Card>

      {/* 2. Plans & Account Entitlement Overrides */}
      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
        <Card data-testid="operator-plans-card">
          <CardHeader>
            <div>
              <CardTitle>Subscription plans</CardTitle>
              <CardDescription>
                Manage platform plan catalog defaults and entitlement ceilings.
              </CardDescription>
            </div>
          </CardHeader>
          <CardContent className="space-y-3">
            <ul className="m-0 list-none space-y-2 p-0" data-testid="operator-plans-list">
              {plans.map((plan) => (
                <li
                  key={plan.id}
                  data-testid="operator-plan-row"
                  className="flex flex-wrap items-center justify-between gap-2 border p-2 text-xs"
                  style={{
                    borderRadius: 'var(--hugo-radius-sm)',
                    borderColor: 'var(--hugo-fill-border)',
                  }}
                >
                  <div>
                    <div className="font-medium">
                      {plan.name}{' '}
                      <span className="font-mono" style={{ color: 'var(--hugo-ink-muted)' }}>
                        ({plan.id})
                      </span>
                    </div>
                  </div>
                  {canAdmin && (
                    <Button
                      variant="ghost"
                      size="sm"
                      data-testid="operator-plan-edit"
                      onClick={() => loadPlanForEdit(plan)}
                    >
                      Edit
                    </Button>
                  )}
                </li>
              ))}
            </ul>

            <PermissionGate require={{ obj: 'platform', act: 'admin' }}>
              <form onSubmit={(e) => void handlePlanSave(e)} className="space-y-2.5 pt-2">
                <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                  <label className="space-y-1 text-xs font-medium">
                    <span>Plan ID</span>
                    <Input
                      required
                      data-testid="operator-plan-id"
                      value={planId}
                      disabled={!online || putPlanMutation.isPending}
                      onChange={(e) => setPlanId(e.target.value)}
                    />
                  </label>
                  <label className="space-y-1 text-xs font-medium">
                    <span>Plan name</span>
                    <Input
                      required
                      data-testid="operator-plan-name"
                      value={planName}
                      disabled={!online || putPlanMutation.isPending}
                      onChange={(e) => setPlanName(e.target.value)}
                    />
                  </label>
                </div>
                <label className="block space-y-1 text-xs font-medium">
                  <span>Entitlements JSON</span>
                  <textarea
                    rows={4}
                    data-testid="operator-plan-entitlements"
                    value={planEntitlementsJson}
                    disabled={!online || putPlanMutation.isPending}
                    onChange={(e) => setPlanEntitlementsJson(e.target.value)}
                    className="hugo-focus-ring w-full border p-2 font-mono text-xs"
                    style={{
                      borderRadius: 'var(--hugo-radius-md)',
                      borderColor: 'var(--hugo-fill-border-strong)',
                      backgroundColor: 'var(--hugo-fill-subtle)',
                      color: 'var(--hugo-ink-primary)',
                    }}
                  />
                </label>
                <Button
                  type="submit"
                  variant="primary"
                  data-testid="plan-save"
                  disabled={!online || putPlanMutation.isPending}
                >
                  {putPlanMutation.isPending ? 'Saving plan…' : 'Save plan'}
                </Button>
              </form>
            </PermissionGate>
          </CardContent>
        </Card>

        <Card data-testid="operator-overrides-card">
          <CardHeader>
            <div>
              <CardTitle>Account entitlement overrides</CardTitle>
              <CardDescription>
                Apply audited per-account entitlement overrides with a mandatory reason.
              </CardDescription>
            </div>
          </CardHeader>
          <CardContent className="space-y-3">
            <PermissionGate require={{ obj: 'platform', act: 'admin' }}>
              <form onSubmit={(e) => void handleOverrideSave(e)} className="space-y-2.5">
                <label className="block space-y-1 text-xs font-medium">
                  <span>Account ID</span>
                  <Input
                    required
                    data-testid="operator-override-account-id"
                    value={overrideAccountId}
                    disabled={!online || putOverrideMutation.isPending}
                    onChange={(e) => setOverrideAccountId(e.target.value)}
                  />
                </label>
                <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                  <label className="space-y-1 text-xs font-medium">
                    <span>Override key</span>
                    <Input
                      required
                      placeholder="max_companions"
                      data-testid="operator-override-key"
                      value={overrideKey}
                      disabled={!online || putOverrideMutation.isPending}
                      onChange={(e) => setOverrideKey(e.target.value)}
                    />
                  </label>
                  <label className="space-y-1 text-xs font-medium">
                    <span>Value (JSON)</span>
                    <Input
                      required
                      placeholder="12"
                      data-testid="operator-override-value"
                      value={overrideValueRaw}
                      disabled={!online || putOverrideMutation.isPending}
                      onChange={(e) => setOverrideValueRaw(e.target.value)}
                    />
                  </label>
                </div>
                <label className="block space-y-1 text-xs font-medium">
                  <span>Audit reason</span>
                  <Input
                    required
                    placeholder="Enterprise pilot capacity boost"
                    data-testid="operator-override-reason"
                    value={overrideReason}
                    disabled={!online || putOverrideMutation.isPending}
                    onChange={(e) => setOverrideReason(e.target.value)}
                  />
                </label>
                <Button
                  type="submit"
                  variant="primary"
                  data-testid="override-save"
                  disabled={!online || putOverrideMutation.isPending}
                >
                  {putOverrideMutation.isPending ? 'Saving override…' : 'Save override'}
                </Button>
              </form>
            </PermissionGate>

            {savedOverrides.length > 0 && (
              <ul className="m-0 list-none space-y-1.5 pt-2 p-0" data-testid="operator-overrides-list">
                {savedOverrides.map((ov) => (
                  <li
                    key={ov.key}
                    data-testid="operator-override-row"
                    className="border p-2 text-xs"
                    style={{
                      borderRadius: 'var(--hugo-radius-sm)',
                      borderColor: 'var(--hugo-fill-border)',
                    }}
                  >
                    <div className="flex items-center justify-between gap-2">
                      <span className="font-mono font-medium">
                        {ov.key} = {JSON.stringify(ov.value)}
                      </span>
                      <StatusPill tone="info" label="Active override" />
                    </div>
                    <div style={{ color: 'var(--hugo-ink-secondary)' }}>
                      Reason: {ov.reason} · By: {ov.set_by}
                    </div>
                  </li>
                ))}
              </ul>
            )}
          </CardContent>
        </Card>
      </div>

      {/* 3. CR-012 Versioned SKU Price List */}
      <Card data-testid="operator-price-list-card">
        <CardHeader>
          <div>
            <CardTitle>Versioned SKU rate cards (`price_list`)</CardTitle>
            <CardDescription>
              Publish new versioned effective-dated micro-dollar rate cards without mutating historical ledger rows.
            </CardDescription>
          </div>
          {!canReadPriceList ? (
            <StatusPill tone="idle" label="Catalog unavailable" />
          ) : priceListQuery.isError ? (
            <StatusPill tone="error" label="Load failed" />
          ) : priceListQuery.isPending ? (
            <StatusPill tone="idle" label="Loading…" />
          ) : (
            <StatusPill tone="info" label={`${priceItems.length} active SKUs`} />
          )}
        </CardHeader>
        <CardContent className="space-y-4">
          {!canReadPriceList && (
            <p
              data-testid="operator-price-list-unavailable"
              className="m-0 text-xs"
              style={{ color: 'var(--hugo-ink-secondary)' }}
            >
              Active catalog preview requires <span className="font-mono">inference:use</span>. You can still publish new versioned SKU rate cards below.
            </p>
          )}

          {canReadPriceList && priceListQuery.isError && (
            <div
              role="alert"
              data-testid="operator-price-list-error"
              className="flex flex-wrap items-center justify-between gap-2 border px-3 py-2 text-xs"
              style={{
                borderRadius: 'var(--hugo-radius-sm)',
                borderColor: 'var(--hugo-status-error)',
                backgroundColor: 'var(--hugo-status-error-surface)',
                color: 'var(--hugo-status-error)',
              }}
            >
              <span>
                {priceListQuery.error instanceof Error
                  ? priceListQuery.error.message
                  : 'Could not load SKU price list.'}
              </span>
              <Button
                variant="outline"
                size="sm"
                data-testid="operator-price-list-retry"
                onClick={() => void priceListQuery.refetch()}
              >
                Retry
              </Button>
            </div>
          )}

          {canReadPriceList && !priceListQuery.isError && priceItems.length > 0 && (
            <div className="overflow-x-auto">
              <table className="w-full border-collapse text-left text-xs" data-testid="operator-price-list-table">
                <thead>
                  <tr
                    className="border-b uppercase tracking-wide"
                    style={{
                      borderColor: 'var(--hugo-fill-border)',
                      color: 'var(--hugo-ink-muted)',
                    }}
                  >
                    <th className="py-1.5 pr-3 font-medium">Model / SKU</th>
                    <th className="py-1.5 pr-3 font-medium">Provider</th>
                    <th className="py-1.5 pr-3 font-medium">Rate card</th>
                    <th className="py-1.5 pr-3 font-medium">In / Out (µ$/1M)</th>
                    <th className="py-1.5 pr-3 font-medium">Status</th>
                    {canAdmin && <th className="py-1.5 text-right font-medium">Edit</th>}
                  </tr>
                </thead>
                <tbody>
                  {priceItems.map((m) => (
                    <tr
                      key={m.id}
                      className="border-b"
                      style={{ borderColor: 'var(--hugo-fill-border)' }}
                    >
                      <td className="py-2 pr-3 font-mono font-medium">{m.id}</td>
                      <td className="py-2 pr-3">{m.provider}</td>
                      <td className="py-2 pr-3 font-mono">{m.rate_card_version ?? 'v1'}</td>
                      <td className="py-2 pr-3 font-mono">
                        {m.input_per_mtok_micros ?? 0} / {m.output_per_mtok_micros ?? 0}
                      </td>
                      <td className="py-2 pr-3">
                        <StatusPill
                          tone={m.enabled === false ? 'idle' : 'ok'}
                          label={m.enabled === false ? 'Disabled' : 'Enabled'}
                        />
                      </td>
                      {canAdmin && (
                        <td className="py-2 text-right">
                          <Button variant="ghost" size="sm" onClick={() => loadSkuForEdit(m)}>
                            Load
                          </Button>
                        </td>
                      )}
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}

          <PermissionGate require={{ obj: 'platform', act: 'admin' }}>
            <form onSubmit={(e) => void handleSkuPriceSave(e)} className="space-y-3">
              {skuLoadedFromCatalog && (
                <div
                  role="note"
                  data-testid="sku-catalog-omissions-notice"
                  className="border px-3 py-2 text-xs"
                  style={{
                    borderRadius: 'var(--hugo-radius-sm)',
                    borderColor: 'var(--hugo-fill-border-strong)',
                    backgroundColor: 'var(--hugo-fill-subtle)',
                    color: 'var(--hugo-ink-secondary)',
                  }}
                >
                  Loaded from <span className="font-mono">GET /api/v1/inference/models</span> preview.{' '}
                  <span className="font-mono">unit_kind</span>, <span className="font-mono">unit_price_micros</span>,{' '}
                  <span className="font-mono">markup_bps</span>, audio/image rates, and zero token rates are omitted by the preview endpoint and were cleared so publishing a full-replacement rate card cannot overwrite stored values with stale defaults (G-049).
                </div>
              )}
              <div className="grid grid-cols-1 gap-2.5 md:grid-cols-4">
                <label className="space-y-1 text-xs font-medium">
                  <span>Model / SKU key</span>
                  <Input
                    required
                    data-testid="sku-model-input"
                    value={skuModel}
                    disabled={!online || putPriceMutation.isPending}
                    onChange={(e) => setSkuModel(e.target.value)}
                  />
                </label>
                <label className="space-y-1 text-xs font-medium">
                  <span>SKU kind</span>
                  <select
                    data-testid="sku-kind-select"
                    value={skuKind}
                    disabled={!online || putPriceMutation.isPending}
                    onChange={(e) => setSkuKind(e.target.value)}
                    className="hugo-focus-ring w-full border px-2 py-2 text-xs"
                    style={{
                      minHeight: 'var(--hugo-control-height-md)',
                      borderRadius: 'var(--hugo-radius-md)',
                      borderColor: 'var(--hugo-fill-border-strong)',
                      backgroundColor: 'var(--hugo-fill-subtle)',
                      color: 'var(--hugo-ink-primary)',
                    }}
                  >
                    {SKU_KINDS.map((k) => (
                      <option key={k} value={k}>
                        {k}
                      </option>
                    ))}
                  </select>
                </label>
                <label className="space-y-1 text-xs font-medium">
                  <span>Provider</span>
                  <Input
                    data-testid="sku-provider-input"
                    value={skuProvider}
                    disabled={!online || putPriceMutation.isPending}
                    onChange={(e) => setSkuProvider(e.target.value)}
                  />
                </label>
                <label className="space-y-1 text-xs font-medium">
                  <span>Upstream model</span>
                  <Input
                    data-testid="sku-upstream-input"
                    value={skuUpstream}
                    disabled={!online || putPriceMutation.isPending}
                    onChange={(e) => setSkuUpstream(e.target.value)}
                  />
                </label>
                <label className="space-y-1 text-xs font-medium">
                  <span>Unit kind</span>
                  <select
                    required
                    data-testid="sku-unit-kind-select"
                    value={skuUnitKind}
                    disabled={!online || putPriceMutation.isPending}
                    onChange={(e) => setSkuUnitKind(e.target.value)}
                    className="hugo-focus-ring w-full border px-2 py-2 text-xs"
                    style={{
                      minHeight: 'var(--hugo-control-height-md)',
                      borderRadius: 'var(--hugo-radius-md)',
                      borderColor: 'var(--hugo-fill-border-strong)',
                      backgroundColor: 'var(--hugo-fill-subtle)',
                      color: 'var(--hugo-ink-primary)',
                    }}
                  >
                    <option value="">Select unit kind…</option>
                    {UNIT_KINDS.map((u) => (
                      <option key={u} value={u}>
                        {u}
                      </option>
                    ))}
                  </select>
                </label>
                <label className="space-y-1 text-xs font-medium">
                  <span>Input (µ$/1M tok)</span>
                  <Input
                    type="number"
                    min={0}
                    data-testid="sku-input-micros"
                    value={skuInputMicros}
                    disabled={!online || putPriceMutation.isPending}
                    onChange={(e) => setSkuInputMicros(e.target.value)}
                  />
                </label>
                <label className="space-y-1 text-xs font-medium">
                  <span>Output (µ$/1M tok)</span>
                  <Input
                    type="number"
                    min={0}
                    data-testid="sku-output-micros"
                    value={skuOutputMicros}
                    disabled={!online || putPriceMutation.isPending}
                    onChange={(e) => setSkuOutputMicros(e.target.value)}
                  />
                </label>
                <label className="space-y-1 text-xs font-medium">
                  <span>Cache read (µ$/1M)</span>
                  <Input
                    type="number"
                    min={0}
                    data-testid="sku-cache-read-micros"
                    value={skuCacheReadMicros}
                    disabled={!online || putPriceMutation.isPending}
                    onChange={(e) => setSkuCacheReadMicros(e.target.value)}
                  />
                </label>
                <label className="space-y-1 text-xs font-medium">
                  <span>Cache write (µ$/1M)</span>
                  <Input
                    type="number"
                    min={0}
                    data-testid="sku-cache-write-micros"
                    value={skuCacheWriteMicros}
                    disabled={!online || putPriceMutation.isPending}
                    onChange={(e) => setSkuCacheWriteMicros(e.target.value)}
                  />
                </label>
                <label className="space-y-1 text-xs font-medium">
                  <span>Reasoning (µ$/1M)</span>
                  <Input
                    type="number"
                    min={0}
                    data-testid="sku-reasoning-micros"
                    value={skuReasoningMicros}
                    disabled={!online || putPriceMutation.isPending}
                    onChange={(e) => setSkuReasoningMicros(e.target.value)}
                  />
                </label>
                <label className="space-y-1 text-xs font-medium">
                  <span>Embedding (µ$/1M)</span>
                  <Input
                    type="number"
                    min={0}
                    data-testid="sku-embedding-micros"
                    value={skuEmbeddingMicros}
                    disabled={!online || putPriceMutation.isPending}
                    onChange={(e) => setSkuEmbeddingMicros(e.target.value)}
                  />
                </label>
                <label className="space-y-1 text-xs font-medium">
                  <span>Audio in (µ$/min)</span>
                  <Input
                    required
                    type="number"
                    min={0}
                    data-testid="sku-audio-in-micros"
                    value={skuAudioInMicros}
                    disabled={!online || putPriceMutation.isPending}
                    onChange={(e) => setSkuAudioInMicros(e.target.value)}
                  />
                </label>
                <label className="space-y-1 text-xs font-medium">
                  <span>Audio out (µ$/min)</span>
                  <Input
                    required
                    type="number"
                    min={0}
                    data-testid="sku-audio-out-micros"
                    value={skuAudioOutMicros}
                    disabled={!online || putPriceMutation.isPending}
                    onChange={(e) => setSkuAudioOutMicros(e.target.value)}
                  />
                </label>
                <label className="space-y-1 text-xs font-medium">
                  <span>Image (µ$/unit)</span>
                  <Input
                    required
                    type="number"
                    min={0}
                    data-testid="sku-image-micros"
                    value={skuImageMicros}
                    disabled={!online || putPriceMutation.isPending}
                    onChange={(e) => setSkuImageMicros(e.target.value)}
                  />
                </label>
                <label className="space-y-1 text-xs font-medium">
                  <span>Unit price (µ$)</span>
                  <Input
                    required
                    type="number"
                    min={0}
                    data-testid="sku-unit-micros"
                    value={skuUnitPriceMicros}
                    disabled={!online || putPriceMutation.isPending}
                    onChange={(e) => setSkuUnitPriceMicros(e.target.value)}
                  />
                </label>
                <label className="space-y-1 text-xs font-medium">
                  <span>Markup (bps)</span>
                  <Input
                    required
                    type="number"
                    min={0}
                    data-testid="sku-markup-bps"
                    value={skuMarkupBps}
                    disabled={!online || putPriceMutation.isPending}
                    onChange={(e) => setSkuMarkupBps(e.target.value)}
                  />
                </label>
                <label className="space-y-1 text-xs font-medium">
                  <span>Rate card version</span>
                  <Input
                    placeholder="2026-12-v2"
                    data-testid="sku-rate-version"
                    value={skuRateVersion}
                    disabled={!online || putPriceMutation.isPending}
                    onChange={(e) => setSkuRateVersion(e.target.value)}
                  />
                </label>
                <label className="space-y-1 text-xs font-medium md:col-span-2">
                  <span>Effective from (RFC 3339, blank for immediate)</span>
                  <Input
                    placeholder="2026-12-15T00:00:00Z"
                    data-testid="sku-effective-from"
                    value={skuEffectiveFrom}
                    disabled={!online || putPriceMutation.isPending}
                    onChange={(e) => setSkuEffectiveFrom(e.target.value)}
                  />
                </label>
              </div>

              <div className="flex flex-wrap items-center justify-between gap-2">
                <Switch
                  data-testid="sku-enabled-toggle"
                  label="SKU enabled"
                  checked={skuEnabled}
                  disabled={!online || putPriceMutation.isPending}
                  onCheckedChange={setSkuEnabled}
                />
                <Button
                  type="submit"
                  variant="primary"
                  data-testid="sku-price-save"
                  disabled={!online || putPriceMutation.isPending}
                >
                  {putPriceMutation.isPending ? 'Publishing rate card…' : 'Save SKU price'}
                </Button>
              </div>
            </form>
          </PermissionGate>

          {savedPriceEntry && (
            <div
              role="status"
              data-testid="sku-price-result"
              className="flex flex-wrap items-center gap-2 border p-2.5 text-xs"
              style={{
                borderRadius: 'var(--hugo-radius-sm)',
                borderColor: 'var(--hugo-fill-border)',
                backgroundColor: 'var(--hugo-fill-subtle)',
              }}
            >
              <StatusPill tone="ok" label={`Active ${savedPriceEntry.rate_card_version}`} />
              <span className="font-mono">
                {savedPriceEntry.model} · effective {savedPriceEntry.effective_from}
                {savedPriceEntry.previous_rate_card_version
                  ? ` · archived ${savedPriceEntry.previous_rate_card_version}`
                  : ''}
              </span>
            </div>
          )}
        </CardContent>
      </Card>

      {/* 4. CR-009 Client Version Policy & Known Connector Directory */}
      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
        <Card data-testid="operator-version-policy-card">
          <CardHeader>
            <div>
              <CardTitle>Client version &amp; force-update policy</CardTitle>
              <CardDescription>
                Control minimum supported client versions and HTTP 426 / WS 4426 force-update locks per platform.
              </CardDescription>
            </div>
            <StatusPill
              tone={forceUpdate ? 'warn' : 'ok'}
              label={forceUpdate ? 'Force update ON' : 'Force update OFF'}
            />
          </CardHeader>
          <CardContent className="space-y-3">
            <label className="block space-y-1 text-xs font-medium">
              <span>Platform</span>
              <select
                data-testid="operator-platform-select"
                value={selectedPlatform}
                disabled={!online}
                onChange={(e) => setSelectedPlatform(e.target.value as ClientPlatform)}
                className="hugo-focus-ring w-full border px-3 py-2 text-sm"
                style={{
                  minHeight: 'var(--hugo-control-height-md)',
                  borderRadius: 'var(--hugo-radius-md)',
                  borderColor: 'var(--hugo-fill-border-strong)',
                  backgroundColor: 'var(--hugo-fill-subtle)',
                  color: 'var(--hugo-ink-primary)',
                }}
              >
                {CLIENT_PLATFORMS.map((plat) => (
                  <option key={plat} value={plat}>
                    {plat}
                  </option>
                ))}
              </select>
            </label>

            <PermissionGate require={{ obj: 'platform', act: 'admin' }}>
              <form onSubmit={(e) => void handleVersionPolicySave(e)} className="space-y-2.5">
                <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                  <label className="space-y-1 text-xs font-medium">
                    <span>Min supported version</span>
                    <Input
                      required
                      data-testid="operator-min-version-input"
                      value={minVersion}
                      disabled={!online || putVersionPolicyMutation.isPending}
                      onChange={(e) => setMinVersion(e.target.value)}
                    />
                  </label>
                  <label className="space-y-1 text-xs font-medium">
                    <span>Recommended version</span>
                    <Input
                      required
                      data-testid="operator-recommended-version-input"
                      value={recommendedVersion}
                      disabled={!online || putVersionPolicyMutation.isPending}
                      onChange={(e) => setRecommendedVersion(e.target.value)}
                    />
                  </label>
                </div>
                <label className="block space-y-1 text-xs font-medium">
                  <span>Update URL</span>
                  <Input
                    required
                    type="url"
                    data-testid="operator-update-url-input"
                    value={updateUrl}
                    disabled={!online || putVersionPolicyMutation.isPending}
                    onChange={(e) => setUpdateUrl(e.target.value)}
                  />
                </label>
                <label className="block space-y-1 text-xs font-medium">
                  <span>Release notes URL (optional)</span>
                  <Input
                    type="url"
                    data-testid="operator-release-notes-url-input"
                    value={releaseNotesUrl}
                    disabled={!online || putVersionPolicyMutation.isPending}
                    onChange={(e) => setReleaseNotesUrl(e.target.value)}
                  />
                </label>
                <label className="block space-y-1 text-xs font-medium">
                  <span>Lock screen message (optional)</span>
                  <Input
                    placeholder="Security update required before continuing."
                    data-testid="operator-version-message-input"
                    value={versionMessage}
                    disabled={!online || putVersionPolicyMutation.isPending}
                    onChange={(e) => setVersionMessage(e.target.value)}
                  />
                </label>
                <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
                  <Switch
                    data-testid="operator-force-update-toggle"
                    label="Force update lock"
                    checked={forceUpdate}
                    disabled={!online || putVersionPolicyMutation.isPending}
                    onCheckedChange={setForceUpdate}
                  />
                  <Button
                    type="submit"
                    variant="primary"
                    data-testid="operator-min-version-save"
                    disabled={!online || putVersionPolicyMutation.isPending}
                  >
                    {putVersionPolicyMutation.isPending ? 'Saving policy…' : 'Save version policy'}
                  </Button>
                </div>
              </form>
            </PermissionGate>

            {savedVersionPolicy && (
              <div
                role="status"
                data-testid="operator-version-policy-status"
                className="flex flex-wrap items-center gap-2 border p-2 text-xs"
                style={{
                  borderRadius: 'var(--hugo-radius-sm)',
                  borderColor: 'var(--hugo-fill-border)',
                }}
              >
                <StatusPill
                  tone={savedVersionPolicy.force_update ? 'warn' : 'ok'}
                  label={savedVersionPolicy.force_update ? 'Forced' : 'Optional'}
                />
                <span className="font-mono">
                  {savedVersionPolicy.platform}: min {savedVersionPolicy.min_supported_version} / rec{' '}
                  {savedVersionPolicy.recommended_version}
                </span>
              </div>
            )}
          </CardContent>
        </Card>

        <Card data-testid="operator-directory-card">
          <CardHeader>
            <div>
              <CardTitle>Known connector directory</CardTitle>
              <CardDescription>
                Curate signed connector entries used by zero-touch service discovery.
              </CardDescription>
            </div>
            {!canReadDirectory ? (
              <StatusPill tone="idle" label="Listing unavailable" />
            ) : directoryQuery.isError ? (
              <StatusPill tone="error" label="Load failed" />
            ) : directoryQuery.isPending ? (
              <StatusPill tone="idle" label="Loading…" />
            ) : (
              <StatusPill tone="info" label={`${directoryItems.length} entries`} />
            )}
          </CardHeader>
          <CardContent className="space-y-3">
            {!canReadDirectory && (
              <p
                data-testid="operator-directory-unavailable"
                className="m-0 text-xs"
                style={{ color: 'var(--hugo-ink-secondary)' }}
              >
                Directory listing requires{' '}
                <span className="font-mono">integration_policy:read</span>. You can still publish signed directory entries below.
              </p>
            )}

            {canReadDirectory && directoryQuery.isError && (
              <div
                role="alert"
                data-testid="operator-directory-error"
                className="flex flex-wrap items-center justify-between gap-2 border px-3 py-2 text-xs"
                style={{
                  borderRadius: 'var(--hugo-radius-sm)',
                  borderColor: 'var(--hugo-status-error)',
                  backgroundColor: 'var(--hugo-status-error-surface)',
                  color: 'var(--hugo-status-error)',
                }}
              >
                <span>
                  {directoryQuery.error instanceof Error
                    ? directoryQuery.error.message
                    : 'Could not load known connector directory.'}
                </span>
                <Button
                  variant="outline"
                  size="sm"
                  data-testid="operator-directory-retry"
                  onClick={() => void directoryQuery.refetch()}
                >
                  Retry
                </Button>
              </div>
            )}

            {canReadDirectory && !directoryQuery.isError && directoryItems.length > 0 && (
              <ul className="m-0 list-none space-y-1.5 p-0" data-testid="operator-directory-table">
                {directoryItems.map((entry) => (
                  <li
                    key={entry.id}
                    data-testid="operator-directory-row"
                    className="flex flex-wrap items-center justify-between gap-2 border p-2 text-xs"
                    style={{
                      borderRadius: 'var(--hugo-radius-sm)',
                      borderColor: 'var(--hugo-fill-border)',
                    }}
                  >
                    <div>
                      <span className="font-medium">{entry.vendor_name}</span>{' '}
                      <span className="font-mono" style={{ color: 'var(--hugo-ink-muted)' }}>
                        ({entry.domain} · {entry.connector_kind})
                      </span>
                    </div>
                    <div className="flex items-center gap-2">
                      <StatusPill tone="ok" label={entry.trust_tier} />
                      {canAdmin && (
                        <Button
                          variant="ghost"
                          size="sm"
                          onClick={() => loadDirectoryForEdit(entry)}
                        >
                          Edit
                        </Button>
                      )}
                    </div>
                  </li>
                ))}
              </ul>
            )}

            <PermissionGate require={{ obj: 'platform', act: 'admin' }}>
              <form onSubmit={(e) => void handleDirectorySave(e)} className="space-y-2">
                {dirRedactedPreviewUrl !== null && (
                  <div
                    role="note"
                    data-testid="operator-directory-redacted-notice"
                    className="border px-3 py-2 text-xs"
                    style={{
                      borderRadius: 'var(--hugo-radius-sm)',
                      borderColor: 'var(--hugo-fill-border-strong)',
                      backgroundColor: 'var(--hugo-fill-subtle)',
                      color: 'var(--hugo-ink-secondary)',
                    }}
                  >
                    Catalog preview redacted endpoint:{' '}
                    <span className="font-mono">{dirRedactedPreviewUrl || '—'}</span> (query string, fragment, and userinfo stripped by{' '}
                    <span className="font-mono">GET /api/v1/integrations/directory</span>;{' '}
                    <span className="font-mono">transport</span> and <span className="font-mono">signature</span> omitted). Re-enter the full unredacted endpoint URL, transport, and a fresh Ed25519 signature before saving (G-049).
                  </div>
                )}
                <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                  <label className="space-y-1 text-xs font-medium">
                    <span>Entry ID</span>
                    <Input
                      required
                      data-testid="operator-directory-id"
                      value={dirEntryId}
                      disabled={!online || putDirectoryMutation.isPending}
                      onChange={(e) => setDirEntryId(e.target.value)}
                    />
                  </label>
                  <label className="space-y-1 text-xs font-medium">
                    <span>Domain pattern</span>
                    <Input
                      required
                      data-testid="operator-directory-domain"
                      value={dirDomain}
                      disabled={!online || putDirectoryMutation.isPending}
                      onChange={(e) => setDirDomain(e.target.value)}
                    />
                  </label>
                  <label className="space-y-1 text-xs font-medium">
                    <span>Vendor name</span>
                    <Input
                      required
                      data-testid="operator-directory-vendor"
                      value={dirVendor}
                      disabled={!online || putDirectoryMutation.isPending}
                      onChange={(e) => setDirVendor(e.target.value)}
                    />
                  </label>
                  <label className="space-y-1 text-xs font-medium">
                    <span>Connector kind</span>
                    <select
                      data-testid="operator-directory-kind"
                      value={dirKind}
                      disabled={!online || putDirectoryMutation.isPending}
                      onChange={(e) => setDirKind(e.target.value)}
                      className="hugo-focus-ring w-full border px-2 py-2 text-xs"
                      style={{
                        minHeight: 'var(--hugo-control-height-md)',
                        borderRadius: 'var(--hugo-radius-md)',
                        borderColor: 'var(--hugo-fill-border-strong)',
                        backgroundColor: 'var(--hugo-fill-subtle)',
                        color: 'var(--hugo-ink-primary)',
                      }}
                    >
                      {CONNECTOR_KINDS.map((k) => (
                        <option key={k} value={k}>
                          {k}
                        </option>
                      ))}
                    </select>
                  </label>
                  <label className="space-y-1 text-xs font-medium sm:col-span-2">
                    <span>Endpoint URL</span>
                    <Input
                      required
                      data-testid="operator-directory-endpoint"
                      value={dirEndpoint}
                      disabled={!online || putDirectoryMutation.isPending}
                      onChange={(e) => setDirEndpoint(e.target.value)}
                    />
                  </label>
                  <label className="space-y-1 text-xs font-medium">
                    <span>Transport</span>
                    <select
                      required
                      data-testid="operator-directory-transport"
                      value={dirTransport}
                      disabled={!online || putDirectoryMutation.isPending}
                      onChange={(e) => setDirTransport(e.target.value)}
                      className="hugo-focus-ring w-full border px-2 py-2 text-xs"
                      style={{
                        minHeight: 'var(--hugo-control-height-md)',
                        borderRadius: 'var(--hugo-radius-md)',
                        borderColor: 'var(--hugo-fill-border-strong)',
                        backgroundColor: 'var(--hugo-fill-subtle)',
                        color: 'var(--hugo-ink-primary)',
                      }}
                    >
                      <option value="">Select transport…</option>
                      {CONNECTOR_TRANSPORTS.map((t) => (
                        <option key={t} value={t}>
                          {t}
                        </option>
                      ))}
                    </select>
                  </label>
                  <label className="space-y-1 text-xs font-medium">
                    <span>Auth method</span>
                    <select
                      required
                      data-testid="operator-directory-auth"
                      value={dirAuth}
                      disabled={!online || putDirectoryMutation.isPending}
                      onChange={(e) => setDirAuth(e.target.value)}
                      className="hugo-focus-ring w-full border px-2 py-2 text-xs"
                      style={{
                        minHeight: 'var(--hugo-control-height-md)',
                        borderRadius: 'var(--hugo-radius-md)',
                        borderColor: 'var(--hugo-fill-border-strong)',
                        backgroundColor: 'var(--hugo-fill-subtle)',
                        color: 'var(--hugo-ink-primary)',
                      }}
                    >
                      <option value="">Select auth method…</option>
                      {CONNECTOR_AUTH_METHODS.map((a) => (
                        <option key={a} value={a}>
                          {a}
                        </option>
                      ))}
                    </select>
                  </label>
                  <label className="space-y-1 text-xs font-medium">
                    <span>Trust tier</span>
                    <select
                      data-testid="operator-directory-trust"
                      value={dirTrust}
                      disabled={!online || putDirectoryMutation.isPending}
                      onChange={(e) => setDirTrust(e.target.value)}
                      className="hugo-focus-ring w-full border px-2 py-2 text-xs"
                      style={{
                        minHeight: 'var(--hugo-control-height-md)',
                        borderRadius: 'var(--hugo-radius-md)',
                        borderColor: 'var(--hugo-fill-border-strong)',
                        backgroundColor: 'var(--hugo-fill-subtle)',
                        color: 'var(--hugo-ink-primary)',
                      }}
                    >
                      {CONNECTOR_TRUST_TIERS.map((tier) => (
                        <option key={tier} value={tier}>
                          {tier}
                        </option>
                      ))}
                    </select>
                  </label>
                  <label className="space-y-1 text-xs font-medium">
                    <span>Capabilities (comma-separated)</span>
                    <Input
                      data-testid="operator-directory-capabilities"
                      value={dirCapabilities}
                      disabled={!online || putDirectoryMutation.isPending}
                      onChange={(e) => setDirCapabilities(e.target.value)}
                    />
                  </label>
                  <label className="space-y-1 text-xs font-medium sm:col-span-2">
                    <span>Signature</span>
                    <Input
                      required
                      data-testid="operator-directory-signature"
                      value={dirSignature}
                      disabled={!online || putDirectoryMutation.isPending}
                      onChange={(e) => setDirSignature(e.target.value)}
                    />
                  </label>
                </div>

                <Button
                  type="submit"
                  variant="primary"
                  data-testid="operator-directory-save"
                  disabled={!online || putDirectoryMutation.isPending}
                >
                  {putDirectoryMutation.isPending ? 'Saving entry…' : 'Save directory entry'}
                </Button>
              </form>
            </PermissionGate>

            {savedDirectoryEntry && (
              <div
                role="status"
                data-testid="operator-directory-status"
                className="flex flex-wrap items-center gap-2 border p-2 text-xs"
                style={{
                  borderRadius: 'var(--hugo-radius-sm)',
                  borderColor: 'var(--hugo-fill-border)',
                }}
              >
                <StatusPill tone="ok" label={savedDirectoryEntry.trust_tier} />
                <span className="font-mono">
                  {savedDirectoryEntry.id} · {savedDirectoryEntry.domain_pattern}
                </span>
              </div>
            )}
          </CardContent>
        </Card>
      </div>
    </div>
  ) : null;

  return (
    <section data-testid="screen-operator" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">Operator console</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Platform fleet detail, subscription plans, entitlement overrides, versioned SKU rate cards, client version gates, and connector directory curation.
          </p>
        </div>
        <div className="flex items-center gap-2">
          <StatusPill
            tone={online ? 'ok' : 'warn'}
            label={online ? 'Connected' : 'Offline'}
          />
          {!canAdmin && permissionsLoaded && (
            <StatusPill tone="info" label="Read-only" />
          )}
        </div>
      </header>

      {statusNotice && (
        <div
          role="status"
          data-testid="operator-status-banner"
          className="flex items-center gap-2 border px-3 py-2 text-sm"
          style={{
            borderRadius: 'var(--hugo-radius-md)',
            borderColor: 'var(--hugo-fill-border)',
            backgroundColor: 'var(--hugo-surface-card)',
          }}
        >
          <StatusPill tone="ok" label="Saved" />
          <span>{statusNotice}</span>
        </div>
      )}

      {actionError && (
        <div
          role="alert"
          data-testid="operator-error-banner"
          className="flex items-center gap-2 border px-3 py-2 text-sm"
          style={{
            borderRadius: 'var(--hugo-radius-md)',
            borderColor: 'var(--hugo-status-error)',
            backgroundColor: 'var(--hugo-status-error-surface)',
            color: 'var(--hugo-status-error)',
          }}
        >
          <StatusPill tone="error" label="Action failed" />
          <span>{actionError}</span>
        </div>
      )}

      <ScreenState
        state={lifecycle}
        emptyTitle="No fleet or plan records available"
        emptyDescription="Verify platform API connectivity or retry once services register."
        errorMessage={
          coreQuery.error instanceof Error
            ? coreQuery.error.message
            : 'Could not load operator console.'
        }
        onRetry={() => void coreQuery.refetch()}
        retryTestId="operator-retry"
      >
        {consoleContent}
      </ScreenState>
    </section>
  );
}
