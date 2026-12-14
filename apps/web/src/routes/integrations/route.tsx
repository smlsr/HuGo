import { useMemo, useState, type FormEvent } from 'react';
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
  Input,
  ScreenState,
  StatusPill,
  type ScreenLifecycleState,
  type StatusTone,
} from '../../components/ui';
import { PermissionGate, useOnlineStatus, usePermissions } from '../../app/auth';
import {
  TeamPolicyBanner,
  TeamSharedIntegrationsSection,
  useCurrentWorkspaceCapabilities,
} from '../team-permissions/MemberGovernanceWidgets';
import {
  useConnectTemplateMutation,
  useDecideDiscoveredIntegrationMutation,
  useDiscoverDomainIntegrationsMutation,
  useDomainPoliciesQuery,
  useKnownDirectoryQuery,
  usePutDomainRoutingPolicyMutation,
  useStartServerOAuthMutation,
  useTop20IntegrationsQuery,
  type ConnectTemplateResult,
  type IntegrationCandidateStatus,
  type IntegrationDiscoverResponse,
  type IntegrationDomainPolicy,
  type IntegrationRoutingMode,
  type IntegrationTemplate,
} from './queries';

/**
 * Formats a tenant-safe default vault secret reference accepted by backend
 * `validateTenantSecretRef` (`vault:<name>` is automatically scoped to the
 * authenticated caller's tenant account without colliding with account_id).
 */
function defaultVaultSecretRef(templateId: string, key: string): string {
  const cleanTemplate = templateId.trim().toLowerCase().replace(/[^a-z0-9_-]+/g, '_');
  const cleanKey = key.trim().toLowerCase().replace(/[^a-z0-9_-]+/g, '_');
  return `vault:${cleanTemplate}_${cleanKey}`;
}

function routingModeDisplay(mode: IntegrationRoutingMode): { tone: StatusTone; label: string } {
  switch (mode) {
    case 'digital_preferred':
      return { tone: 'ok', label: 'Digital Preferred' };
    case 'ask_on_discover':
      return { tone: 'info', label: 'Ask on Discover' };
    case 'force_browser':
      return { tone: 'warn', label: 'Force Browser' };
    case 'digital_only':
      return { tone: 'info', label: 'Digital Only' };
    default: {
      const _exhaustive: never = mode;
      return _exhaustive;
    }
  }
}

function candidateStatusDisplay(
  status: IntegrationCandidateStatus,
): { tone: StatusTone; label: string } {
  switch (status) {
    case 'discovered':
      return { tone: 'info', label: 'Discovered (Consent Required)' };
    case 'approved':
      return { tone: 'ok', label: 'Approved' };
    case 'denied':
      return { tone: 'error', label: 'Denied' };
    case 'installed':
      return { tone: 'ok', label: 'Installed' };
    default: {
      const _exhaustive: never = status;
      return _exhaustive;
    }
  }
}

function trustTierDisplay(tier: string): { tone: StatusTone; label: string } {
  const normalized = tier.trim().toLowerCase();
  if (normalized === 'official') {
    return { tone: 'ok', label: 'Official' };
  }
  if (normalized === 'verified') {
    return { tone: 'info', label: 'Verified' };
  }
  return { tone: 'warn', label: tier || 'Community' };
}

function protocolKindLabel(kind: string): string {
  const normalized = kind.trim().toLowerCase();
  if (normalized === 'mcp') return 'MCP';
  if (normalized === 'plugin') return 'Plugin';
  if (normalized === 'rest' || normalized === 'openapi') return 'REST / OpenAPI';
  if (normalized === 'graphql') return 'GraphQL';
  if (normalized === 'cli') return 'CLI';
  return kind.toUpperCase();
}

/**
 * S37 — Integrations Hub (`/integrations`).
 * Unified Top-20 Connector Catalog, Multi-Protocol Domain Discovery & Consent
 * (never auto-installing), Known Connector Directory, and Per-Domain Force-Browser Policies.
 */
export function IntegrationsScreen() {
  const online = useOnlineStatus();
  const capabilities = useCurrentWorkspaceCapabilities();
  const personalIntegrationsAllowed = capabilities ? capabilities.allow_personal_integrations : true;
  const { permissionsLoaded, hasPermission } = usePermissions();

  const canRead = hasPermission('integration_policy', 'read');
  const canDiscover = hasPermission('integration_policy', 'write');
  const canManagePolicy = hasPermission('integration_policy', 'admin');
  const canConnect = hasPermission('mcp_server', 'write');

  const [categoryFilter, setCategoryFilter] = useState<string>('');
  const [searchQuery, setSearchQuery] = useState<string>('');
  const [discoverDomainInput, setDiscoverDomainInput] = useState<string>('');
  const [discoveryResult, setDiscoveryResult] = useState<IntegrationDiscoverResponse | null>(null);

  const [policyDomainInput, setPolicyDomainInput] = useState<string>('');
  const [policyReasonInput, setPolicyReasonInput] = useState<string>('');

  const [connectingTemplate, setConnectingTemplate] = useState<IntegrationTemplate | null>(null);
  const [connectServerName, setConnectServerName] = useState<string>('');
  const [connectEndpointUrl, setConnectEndpointUrl] = useState<string>('');
  const [connectEnvRefs, setConnectEnvRefs] = useState<Record<string, string>>({});
  const [connectHeaderRefs, setConnectHeaderRefs] = useState<Record<string, string>>({});
  const [connectResult, setConnectResult] = useState<ConnectTemplateResult | null>(null);
  const [notice, setNotice] = useState<string | null>(null);

  const top20Query = useTop20IntegrationsQuery({}, permissionsLoaded && canRead);
  const directoryQuery = useKnownDirectoryQuery(undefined, permissionsLoaded && canRead);
  const policiesQuery = useDomainPoliciesQuery(undefined, permissionsLoaded && canRead);

  const discoverMutation = useDiscoverDomainIntegrationsMutation();
  const decideMutation = useDecideDiscoveredIntegrationMutation();
  const putPolicyMutation = usePutDomainRoutingPolicyMutation();
  const connectMutation = useConnectTemplateMutation();
  const retryOAuthMutation = useStartServerOAuthMutation();

  const templates = top20Query.data ?? [];
  const directoryEntries = directoryQuery.data ?? [];
  const domainPolicies = policiesQuery.data ?? [];

  const categories = useMemo(() => {
    const unique = new Set<string>();
    for (const item of templates) {
      if (item.category) {
        unique.add(item.category);
      }
    }
    return Array.from(unique).sort();
  }, [templates]);

  const filteredTemplates = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    return templates.filter((item) => {
      if (categoryFilter && item.category !== categoryFilter) {
        return false;
      }
      if (!q) {
        return true;
      }
      return (
        item.vendor_name.toLowerCase().includes(q) ||
        item.id.toLowerCase().includes(q) ||
        item.category.toLowerCase().includes(q) ||
        item.connector_kind.toLowerCase().includes(q) ||
        item.domains.some((d) => d.toLowerCase().includes(q))
      );
    });
  }, [templates, categoryFilter, searchQuery]);

  if (permissionsLoaded && !canRead) {
    return (
      <section data-testid="screen-integrations" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="You do not have permission to view the Integrations Hub."
          />
        </div>
      </section>
    );
  }

  let lifecycle: ScreenLifecycleState = 'ready';
  if (!permissionsLoaded) {
    lifecycle = 'loading';
  } else if (!online && !top20Query.data) {
    lifecycle = 'offline';
  } else if (top20Query.isPending) {
    lifecycle = 'loading';
  } else if (!online) {
    lifecycle = 'offline';
  } else if (top20Query.isError) {
    lifecycle = 'error';
  } else if (templates.length === 0 && domainPolicies.length === 0 && directoryEntries.length === 0) {
    lifecycle = 'empty';
  }

  const openConnectDrawer = (template: IntegrationTemplate) => {
    setConnectingTemplate(template);
    setConnectServerName(template.id);
    setConnectEndpointUrl(template.default_url ?? '');
    const initialEnv: Record<string, string> = {};
    for (const key of template.required_env_keys ?? []) {
      initialEnv[key] = defaultVaultSecretRef(template.id, key);
    }
    const initialHeaders: Record<string, string> = {};
    for (const key of template.required_header_keys ?? []) {
      initialHeaders[key] = defaultVaultSecretRef(template.id, key);
    }
    setConnectEnvRefs(initialEnv);
    setConnectHeaderRefs(initialHeaders);
    setConnectResult(null);
  };

  const handleConnectSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!connectingTemplate) {
      return;
    }
    setNotice(null);
    try {
      const outcome = await connectMutation.mutateAsync({
        template: connectingTemplate,
        serverName: connectServerName.trim() || connectingTemplate.id,
        endpointUrl: connectEndpointUrl.trim() || undefined,
        envRefs: connectEnvRefs,
        headerRefs: connectHeaderRefs,
        startOAuth: connectingTemplate.auth_method.toLowerCase().includes('oauth'),
      });
      setConnectResult(outcome);
      if (outcome.oauthError) {
        setNotice(
          `Registered ${connectingTemplate.vendor_name} (${outcome.serverName}), but OAuth setup failed: ${outcome.oauthError}`,
        );
      } else {
        setNotice(
          `Connected ${connectingTemplate.vendor_name} (${outcome.serverName}).`,
        );
      }
    } catch (err) {
      setNotice(err instanceof Error ? err.message : 'Unable to connect integration.');
    }
  };

  const handleRetryOAuth = async () => {
    if (!connectingTemplate || !connectResult?.serverId) {
      return;
    }
    setNotice(null);
    try {
      const oauthOutcome = await retryOAuthMutation.mutateAsync({
        serverId: connectResult.serverId,
        scopes: connectingTemplate.oauth_scopes,
      });
      setConnectResult((prev) =>
        prev
          ? {
              ...prev,
              oauthAuthorizeUrl: oauthOutcome.oauthAuthorizeUrl,
              oauthError: oauthOutcome.oauthError,
            }
          : prev,
      );
      if (oauthOutcome.oauthError) {
        setNotice(`OAuth retry failed for ${connectResult.serverName}: ${oauthOutcome.oauthError}`);
      } else {
        setNotice(`OAuth PKCE ready for ${connectingTemplate.vendor_name} (${connectResult.serverName}).`);
      }
    } catch (err) {
      setNotice(err instanceof Error ? err.message : 'Unable to restart OAuth authorization.');
    }
  };

  const handleDiscoverSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const domain = discoverDomainInput.trim().toLowerCase();
    if (!domain) {
      return;
    }
    setNotice(null);
    try {
      const result = await discoverMutation.mutateAsync({ domain });
      setDiscoveryResult(result);
      setNotice(
        `Discovered ${result.items.length} digital candidate(s) for ${result.domain} (auto-install disabled).`,
      );
    } catch (err) {
      setNotice(err instanceof Error ? err.message : 'Domain discovery failed.');
    }
  };

  const handleDecision = async (
    candidateId: string,
    decision: 'approve' | 'deny' | 'deny_and_force_browser',
    reason: string,
  ) => {
    setNotice(null);
    try {
      const resp = await decideMutation.mutateAsync({
        id: candidateId,
        body: { decision, reason },
      });
      setDiscoveryResult((prev) =>
        prev
          ? {
              ...prev,
              routing_mode: resp.policy?.routing_mode ?? prev.routing_mode,
              items: prev.items.map((item) =>
                item.id === resp.integration.id ? resp.integration : item,
              ),
            }
          : prev,
      );
      setNotice(
        `Recorded "${decision}" decision for ${resp.integration.domain}.`,
      );
    } catch (err) {
      setNotice(err instanceof Error ? err.message : 'Failed to record integration decision.');
    }
  };

  const handleSaveDomainPolicy = async (
    domain: string,
    routingMode: IntegrationRoutingMode,
    reason?: string,
    existingPolicy?: IntegrationDomainPolicy,
  ) => {
    const cleanDomain = domain.trim().toLowerCase();
    if (!cleanDomain) {
      return;
    }
    const targetExisting =
      existingPolicy ??
      domainPolicies.find(
        (p) => !p.bot_id && p.domain.trim().toLowerCase() === cleanDomain,
      );
    const effectiveReason =
      reason !== undefined && reason.trim() !== ''
        ? reason.trim()
        : targetExisting?.reason?.trim();

    setNotice(null);
    try {
      const saved = await putPolicyMutation.mutateAsync({
        ...(targetExisting?.id ? { id: targetExisting.id } : {}),
        ...(targetExisting?.bot_id ? { bot_id: targetExisting.bot_id } : {}),
        domain: cleanDomain,
        routing_mode: routingMode,
        ...(targetExisting?.denied_connectors && targetExisting.denied_connectors.length > 0
          ? { denied_connectors: [...targetExisting.denied_connectors] }
          : {}),
        ...(routingMode === 'force_browser'
          ? { approved_connectors: [] }
          : targetExisting?.approved_connectors && targetExisting.approved_connectors.length > 0
            ? { approved_connectors: [...targetExisting.approved_connectors] }
            : {}),
        ...(effectiveReason ? { reason: effectiveReason } : {}),
      });
      setPolicyDomainInput('');
      setPolicyReasonInput('');
      setNotice(
        `Updated policy for ${saved.domain} → ${routingModeDisplay(saved.routing_mode).label}.`,
      );
    } catch (err) {
      setNotice(err instanceof Error ? err.message : 'Unable to save domain routing policy.');
    }
  };

  return (
    <section data-testid="screen-integrations" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-4">
        <div>
          <h1 className="m-0 text-xl font-semibold">Integrations Hub</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Top-20 Connector Catalog, Multi-Protocol MCP/Plugin/API discovery with explicit consent,
            and per-domain Force-Browser routing policies.
          </p>
        </div>

        <div className="flex items-center gap-2">
          <StatusPill tone={online ? 'ok' : 'warn'} label={online ? 'Ready' : 'Offline'} />
          <StatusPill tone="info" label="Consent-first · No auto-install" />
        </div>
      </header>

      {notice && (
        <div
          role="status"
          data-testid="integrations-notice"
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

      {!personalIntegrationsAllowed && (
        <TeamPolicyBanner
          testId="integrations-personal-disabled-banner"
          title="Personal Integrations are disabled by your Team"
          description="Your organization administrator allows only Team-Enabled Integrations. Personal integration connections and approvals are disabled."
        />
      )}
      {capabilities && (capabilities.team_integrations?.length ?? 0) > 0 && (
        <TeamSharedIntegrationsSection
          items={capabilities.team_integrations}
          accountName={capabilities.account_name || capabilities.account_slug}
        />
      )}

      <ScreenState
        state={lifecycle}
        emptyTitle="No integration templates available"
        emptyDescription="Seed the Top-20 connector catalog or add a domain policy to get started."
        errorMessage={
          top20Query.error instanceof Error
            ? top20Query.error.message
            : 'Unable to load the Integrations Hub.'
        }
        onRetry={() => void top20Query.refetch()}
        retryTestId="integrations-retry-btn"
      >
        <div className="space-y-6">
          {/* 1. Multi-Protocol Domain Discovery & Consent */}
          <Card data-testid="integrations-discovery-card">
            <CardHeader>
              <div>
                <CardTitle>Discover Digital Integrations</CardTitle>
                <CardDescription>
                  Probe a domain for MCP endpoints, plugins, or verified API connectors. Discovery
                  never auto-installs without explicit human approval.
                </CardDescription>
              </div>
              <StatusPill tone="info" label="Zero auto-install" />
            </CardHeader>
            <CardContent className="space-y-3">
              <form
                onSubmit={(e) => void handleDiscoverSubmit(e)}
                className="flex flex-wrap items-center gap-2"
              >
                <div className="min-w-[220px] flex-1">
                  <Input
                    data-testid="integration-discover-input"
                    aria-label="Domain to discover integrations for"
                    placeholder="github.com or portal.acme.test"
                    disabled={!canDiscover || !online}
                    value={discoverDomainInput}
                    onChange={(e) => setDiscoverDomainInput(e.target.value)}
                  />
                </div>
                <PermissionGate require={{ obj: 'integration_policy', act: 'write' }}>
                  <Button
                    type="submit"
                    variant="primary"
                    data-testid="integration-discover-btn"
                    disabled={!online || discoverMutation.isPending}
                  >
                    {discoverMutation.isPending ? 'Probing…' : 'Discover'}
                  </Button>
                </PermissionGate>
              </form>

              {discoveryResult && (
                <div
                  data-testid="integration-discovery-results"
                  className="space-y-3 border p-3"
                  style={{
                    borderRadius: 'var(--hugo-radius-md)',
                    borderColor: 'var(--hugo-fill-border-strong)',
                    backgroundColor: 'var(--hugo-fill-subtle)',
                  }}
                >
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="font-mono text-sm font-semibold">
                        {discoveryResult.domain}
                      </span>
                      <StatusPill {...routingModeDisplay(discoveryResult.routing_mode)} />
                      <StatusPill
                        tone={discoveryResult.auto_install ? 'warn' : 'ok'}
                        label={
                          discoveryResult.auto_install ? 'Auto-install on' : 'Consent required'
                        }
                      />
                    </div>
                    {discoveryResult.policy_reason && (
                      <span className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                        {discoveryResult.policy_reason}
                      </span>
                    )}
                  </div>

                  {discoveryResult.items.length === 0 ? (
                    <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                      No digital connector candidates found for {discoveryResult.domain}.
                    </p>
                  ) : (
                    <ul className="m-0 list-none space-y-2 p-0">
                      {discoveryResult.items.map((candidate) => (
                        <li
                          key={candidate.id}
                          data-testid={`integration-candidate-${candidate.id}`}
                          className="flex flex-wrap items-center justify-between gap-2 border p-2.5"
                          style={{
                            borderRadius: 'var(--hugo-radius-sm)',
                            borderColor: 'var(--hugo-fill-border)',
                            backgroundColor: 'var(--hugo-surface-card)',
                          }}
                        >
                          <div className="space-y-1">
                            <div className="flex flex-wrap items-center gap-2">
                              <span className="font-medium text-sm">
                                {protocolKindLabel(candidate.connector_kind)}
                              </span>
                              <StatusPill {...trustTierDisplay(candidate.trust_tier)} />
                              <StatusPill {...candidateStatusDisplay(candidate.status)} />
                            </div>
                            {candidate.endpoint_url && (
                              <div
                                className="font-mono text-xs"
                                style={{ color: 'var(--hugo-ink-muted)' }}
                              >
                                {candidate.endpoint_url}
                              </div>
                            )}
                          </div>

                          <PermissionGate require={{ obj: 'integration_policy', act: 'write' }}>
                            <div className="flex flex-wrap items-center gap-1.5">
                              <Button
                                variant="primary"
                                size="sm"
                                data-testid={`integration-consent-approve-${candidate.id}`}
                                disabled={!online || decideMutation.isPending || !personalIntegrationsAllowed}
                                onClick={() =>
                                  void handleDecision(
                                    candidate.id,
                                    'approve',
                                    'Approved from Integrations Hub',
                                  )
                                }
                              >
                                Approve
                              </Button>
                              <Button
                                variant="outline"
                                size="sm"
                                data-testid={`integration-consent-deny-${candidate.id}`}
                                disabled={!online || decideMutation.isPending}
                                onClick={() =>
                                  void handleDecision(
                                    candidate.id,
                                    'deny',
                                    'Denied from Integrations Hub',
                                  )
                                }
                              >
                                Deny
                              </Button>
                              <Button
                                variant="danger"
                                size="sm"
                                data-testid={`integration-consent-force-browser-${candidate.domain}`}
                                disabled={!online || decideMutation.isPending}
                                onClick={() =>
                                  void handleDecision(
                                    candidate.id,
                                    'deny_and_force_browser',
                                    'Enforce browser-only routing for this domain',
                                  )
                                }
                              >
                                Force Browser
                              </Button>
                            </div>
                          </PermissionGate>
                        </li>
                      ))}
                    </ul>
                  )}
                </div>
              )}
            </CardContent>
          </Card>

          {/* 2. Top-20 Connector Catalog */}
          <Card data-testid="integrations-top20-section">
            <CardHeader>
              <div>
                <CardTitle>Top-20 Integration Catalog</CardTitle>
                <CardDescription>
                  Verified one-click templates for MCP, Plugin, OAuth2, and API connectors. Secret
                  values are referenced via vault pointers — never stored in plaintext.
                </CardDescription>
              </div>
              <StatusPill tone="info" label={`${filteredTemplates.length} templates`} />
            </CardHeader>
            <CardContent className="space-y-3">
              <div className="flex flex-wrap items-center gap-2">
                <div className="min-w-[200px] flex-1">
                  <Input
                    data-testid="integration-search-input"
                    aria-label="Search Top-20 integrations"
                    placeholder="Filter by vendor, domain, or protocol…"
                    value={searchQuery}
                    onChange={(e) => setSearchQuery(e.target.value)}
                  />
                </div>
                <div className="flex flex-wrap gap-1.5">
                  <Button
                    variant={categoryFilter === '' ? 'primary' : 'outline'}
                    size="sm"
                    onClick={() => setCategoryFilter('')}
                  >
                    All
                  </Button>
                  {categories.map((cat) => (
                    <Button
                      key={cat}
                      variant={categoryFilter === cat ? 'primary' : 'outline'}
                      size="sm"
                      onClick={() => setCategoryFilter(cat)}
                    >
                      {cat}
                    </Button>
                  ))}
                </div>
              </div>

              {filteredTemplates.length === 0 ? (
                <ScreenState
                  state="empty"
                  emptyTitle="No matching connector templates"
                  emptyDescription="Try clearing the category or search filter."
                />
              ) : (
                <div className="grid grid-cols-1 gap-3 md:grid-cols-2 xl:grid-cols-3">
                  {filteredTemplates.map((tpl) => (
                    <Card
                      key={tpl.id}
                      data-testid={`integration-top20-card-${tpl.id}`}
                      className="flex flex-col justify-between"
                    >
                      <div className="space-y-2">
                        <div className="flex flex-wrap items-start justify-between gap-2">
                          <div>
                            <h4 className="m-0 text-sm font-semibold">{tpl.vendor_name}</h4>
                            <div
                              className="font-mono text-xs"
                              style={{ color: 'var(--hugo-ink-muted)' }}
                            >
                              {tpl.domains.join(', ')}
                            </div>
                          </div>
                          <StatusPill {...trustTierDisplay(tpl.trust_tier)} />
                        </div>

                        <div className="flex flex-wrap gap-1.5">
                          <StatusPill tone="info" label={protocolKindLabel(tpl.connector_kind)} />
                          <StatusPill tone="idle" label={tpl.auth_method} />
                        </div>

                        {tpl.summary && (
                          <p
                            className="m-0 text-xs"
                            style={{ color: 'var(--hugo-ink-secondary)' }}
                          >
                            {tpl.summary}
                          </p>
                        )}
                      </div>

                      <CardFooter className="justify-between">
                        <span className="text-xs" style={{ color: 'var(--hugo-ink-muted)' }}>
                          {tpl.category}
                        </span>
                        <PermissionGate require={{ obj: 'mcp_server', act: 'write' }}>
                          <Button
                            variant="primary"
                            size="sm"
                            data-testid={`integration-connect-btn-${tpl.id}`}
                            disabled={!online || !personalIntegrationsAllowed}
                            onClick={() => openConnectDrawer(tpl)}
                          >
                            {!personalIntegrationsAllowed ? 'Disabled by Team' : 'Connect'}
                          </Button>
                        </PermissionGate>
                      </CardFooter>
                    </Card>
                  ))}
                </div>
              )}
            </CardContent>
          </Card>

          {/* 3. Per-Domain Routing & Force-Browser Policies */}
          <Card data-testid="integrations-policies-card">
            <CardHeader>
              <div>
                <CardTitle>Per-Domain Routing &amp; Force-Browser Policies</CardTitle>
                <CardDescription>
                  Override whether HUGO prefers digital connectors, prompts on discovery, or forces
                  browser-only interaction per domain.
                </CardDescription>
              </div>
              <StatusPill tone="info" label={`${domainPolicies.length} policies`} />
            </CardHeader>
            <CardContent className="space-y-4">
              <PermissionGate require={{ obj: 'integration_policy', act: 'admin' }}>
                <div
                  className="space-y-2 border p-3"
                  style={{
                    borderRadius: 'var(--hugo-radius-md)',
                    borderColor: 'var(--hugo-fill-border)',
                    backgroundColor: 'var(--hugo-fill-subtle)',
                  }}
                >
                  <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                    <Input
                      data-testid="integration-policy-domain-input"
                      aria-label="Policy domain"
                      placeholder="portal.acme.test"
                      disabled={!online}
                      value={policyDomainInput}
                      onChange={(e) => setPolicyDomainInput(e.target.value)}
                    />
                    <Input
                      data-testid="integration-policy-reason-input"
                      aria-label="Policy reason"
                      placeholder="Optional compliance reason"
                      disabled={!online}
                      value={policyReasonInput}
                      onChange={(e) => setPolicyReasonInput(e.target.value)}
                    />
                  </div>
                  <div className="flex flex-wrap gap-2">
                    <Button
                      variant="outline"
                      size="sm"
                      data-testid="integration-policy-digital"
                      disabled={
                        !online ||
                        !personalIntegrationsAllowed ||
                        !policyDomainInput.trim() ||
                        putPolicyMutation.isPending
                      }
                      onClick={() =>
                        void handleSaveDomainPolicy(
                          policyDomainInput,
                          'digital_preferred',
                          policyReasonInput,
                        )
                      }
                    >
                      Set Digital Preferred
                    </Button>
                    <Button
                      variant="outline"
                      size="sm"
                      data-testid="integration-policy-ask"
                      disabled={
                        !online ||
                        !personalIntegrationsAllowed ||
                        !policyDomainInput.trim() ||
                        putPolicyMutation.isPending
                      }
                      onClick={() =>
                        void handleSaveDomainPolicy(
                          policyDomainInput,
                          'ask_on_discover',
                          policyReasonInput,
                        )
                      }
                    >
                      Set Ask on Discover
                    </Button>
                    <Button
                      variant="danger"
                      size="sm"
                      data-testid="integration-policy-force-browser"
                      disabled={!online || !policyDomainInput.trim() || putPolicyMutation.isPending}
                      onClick={() =>
                        void handleSaveDomainPolicy(
                          policyDomainInput,
                          'force_browser',
                          policyReasonInput,
                        )
                      }
                    >
                      Set Force Browser
                    </Button>
                  </div>
                </div>
              </PermissionGate>

              {domainPolicies.length === 0 ? (
                <p className="m-0 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
                  No explicit per-domain routing policies configured yet. Default behavior is Ask on
                  Discover.
                </p>
              ) : (
                <ul className="m-0 list-none space-y-2 p-0">
                  {domainPolicies.map((policy) => (
                    <li
                      key={policy.id}
                      data-testid={`integration-policy-row-${policy.domain}`}
                      className="flex flex-wrap items-center justify-between gap-2 border p-3"
                      style={{
                        borderRadius: 'var(--hugo-radius-md)',
                        borderColor: 'var(--hugo-fill-border)',
                      }}
                    >
                      <div className="space-y-1">
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="font-mono text-sm font-semibold">{policy.domain}</span>
                          <StatusPill {...routingModeDisplay(policy.routing_mode)} />
                        </div>
                        {policy.reason && (
                          <div className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                            {policy.reason}
                          </div>
                        )}
                      </div>

                      <select
                        aria-label={`Routing mode for ${policy.domain}`}
                        data-testid={`integration-policy-mode-${policy.domain}`}
                        disabled={!canManagePolicy || !online || putPolicyMutation.isPending}
                        value={policy.routing_mode}
                        onChange={(e) =>
                          void handleSaveDomainPolicy(
                            policy.domain,
                            e.target.value as IntegrationRoutingMode,
                            policy.reason,
                            policy,
                          )
                        }
                        className="border px-2 py-1.5 text-sm disabled:opacity-50"
                        style={{
                          borderRadius: 'var(--hugo-radius-md)',
                          backgroundColor: 'var(--hugo-fill-subtle)',
                          borderColor: 'var(--hugo-fill-border-strong)',
                          color: 'var(--hugo-ink-primary)',
                        }}
                      >
                        <option value="digital_preferred" disabled={!personalIntegrationsAllowed}>
                          Digital Preferred
                        </option>
                        <option value="ask_on_discover" disabled={!personalIntegrationsAllowed}>
                          Ask on Discover
                        </option>
                        <option value="force_browser">Force Browser</option>
                        <option value="digital_only" disabled={!personalIntegrationsAllowed}>
                          Digital Only
                        </option>
                      </select>
                    </li>
                  ))}
                </ul>
              )}

              {!canManagePolicy && !canConnect && (
                <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-muted)' }}>
                  Read-only access: connecting templates requires mcp_server:write; editing routing
                  policies requires integration_policy:admin.
                </p>
              )}
            </CardContent>
          </Card>

          {/* 4. Signed Known Connector Directory */}
          {directoryEntries.length > 0 && (
            <Card data-testid="integrations-directory-card">
              <CardHeader>
                <CardTitle>Signed Known Connector Directory</CardTitle>
                <StatusPill tone="ok" label={`${directoryEntries.length} verified entries`} />
              </CardHeader>
              <CardContent>
                <ul className="m-0 list-none space-y-2 p-0">
                  {directoryEntries.map((entry) => (
                    <li
                      key={entry.id}
                      className="flex flex-wrap items-center justify-between gap-2 border p-2.5 text-xs"
                      style={{
                        borderRadius: 'var(--hugo-radius-md)',
                        borderColor: 'var(--hugo-fill-border)',
                      }}
                    >
                      <div className="space-y-0.5">
                        <div className="font-medium text-sm">
                          {entry.vendor_name}{' '}
                          <span className="font-mono text-xs" style={{ color: 'var(--hugo-ink-muted)' }}>
                            ({entry.domain})
                          </span>
                        </div>
                        {entry.endpoint_url && (
                          <div className="font-mono" style={{ color: 'var(--hugo-ink-muted)' }}>
                            {entry.endpoint_url}
                          </div>
                        )}
                      </div>
                      <div className="flex items-center gap-1.5">
                        <StatusPill tone="info" label={protocolKindLabel(entry.connector_kind)} />
                        <StatusPill {...trustTierDisplay(entry.trust_tier)} />
                      </div>
                    </li>
                  ))}
                </ul>
              </CardContent>
            </Card>
          )}
        </div>
      </ScreenState>

      {/* Guided Connector Onboarding Dialog */}
      <DialogRoot
        open={connectingTemplate !== null}
        onOpenChange={(open) => {
          if (!open) {
            setConnectingTemplate(null);
            setConnectResult(null);
          }
        }}
      >
        <DialogContent
          title={
            connectingTemplate
              ? `Connect ${connectingTemplate.vendor_name}`
              : 'Connect Integration'
          }
          description="Register this connector with vault secret references or OAuth PKCE. Raw secret values are never sent or stored."
          data-testid="integration-connect-dialog"
        >
          {connectingTemplate && (
            <form onSubmit={(e) => void handleConnectSubmit(e)} className="space-y-3">
              <div className="flex flex-wrap gap-1.5">
                <StatusPill
                  tone="info"
                  label={protocolKindLabel(connectingTemplate.connector_kind)}
                />
                <StatusPill {...trustTierDisplay(connectingTemplate.trust_tier)} />
                <StatusPill tone="idle" label={`Auth: ${connectingTemplate.auth_method}`} />
              </div>

              <div className="space-y-1">
                <label htmlFor="connect-server-name" className="block text-xs font-medium">
                  Connector name
                </label>
                <Input
                  id="connect-server-name"
                  data-testid="integration-connect-name"
                  value={connectServerName}
                  onChange={(e) => {
                    setConnectServerName(e.target.value);
                    setConnectResult(null);
                  }}
                  required
                />
              </div>

              {(connectingTemplate.default_transport || 'http') !== 'stdio' && (
                <div className="space-y-1">
                  <label htmlFor="connect-endpoint-url" className="block text-xs font-medium">
                    Endpoint URL
                  </label>
                  <Input
                    id="connect-endpoint-url"
                    data-testid="integration-connect-url"
                    value={connectEndpointUrl}
                    onChange={(e) => {
                      setConnectEndpointUrl(e.target.value);
                      setConnectResult(null);
                    }}
                    required
                  />
                </div>
              )}

              {(connectingTemplate.required_env_keys ?? []).map((key) => (
                <div key={key} className="space-y-1">
                  <label className="block text-xs font-medium">
                    Vault reference for <code>{key}</code>
                  </label>
                  <Input
                    value={connectEnvRefs[key] ?? ''}
                    onChange={(e) => {
                      setConnectEnvRefs((prev) => ({ ...prev, [key]: e.target.value }));
                      setConnectResult(null);
                    }}
                    placeholder={defaultVaultSecretRef(connectingTemplate.id, key)}
                  />
                </div>
              ))}

              {(connectingTemplate.required_header_keys ?? []).map((key) => (
                <div key={key} className="space-y-1">
                  <label className="block text-xs font-medium">
                    Header vault reference for <code>{key}</code>
                  </label>
                  <Input
                    value={connectHeaderRefs[key] ?? ''}
                    onChange={(e) => {
                      setConnectHeaderRefs((prev) => ({ ...prev, [key]: e.target.value }));
                      setConnectResult(null);
                    }}
                    placeholder={defaultVaultSecretRef(connectingTemplate.id, key)}
                  />
                </div>
              ))}

              {connectResult && (
                <div
                  data-testid="integration-connect-result"
                  className="border p-2.5 text-xs space-y-1"
                  style={{
                    borderRadius: 'var(--hugo-radius-md)',
                    borderColor: connectResult.oauthError
                      ? 'var(--hugo-status-warn)'
                      : 'var(--hugo-status-ok)',
                    backgroundColor: connectResult.oauthError
                      ? 'var(--hugo-status-warn-surface)'
                      : 'var(--hugo-status-ok-surface)',
                  }}
                >
                  <div>
                    Registered connector <strong>{connectResult.serverName}</strong> (ID:{' '}
                    <code>{connectResult.serverId}</code>).
                  </div>
                  {connectResult.oauthAuthorizeUrl && (
                    <div>
                      OAuth PKCE ready:{' '}
                      <a
                        data-testid="integration-connect-oauth-link"
                        href={connectResult.oauthAuthorizeUrl}
                        target="_blank"
                        rel="noreferrer"
                        className="underline"
                      >
                        Authorize with {connectingTemplate.vendor_name}
                      </a>
                    </div>
                  )}
                  {connectResult.oauthError && (
                    <div
                      role="alert"
                      data-testid="integration-connect-oauth-error"
                      className="flex flex-wrap items-center justify-between gap-2 pt-1"
                    >
                      <div className="flex flex-wrap items-center gap-1.5">
                        <StatusPill tone="warn" label="OAuth failed" />
                        <span>{connectResult.oauthError}</span>
                      </div>
                      <Button
                        type="button"
                        variant="outline"
                        size="sm"
                        data-testid="integration-connect-oauth-retry"
                        disabled={!online || retryOAuthMutation.isPending}
                        onClick={() => void handleRetryOAuth()}
                      >
                        {retryOAuthMutation.isPending ? 'Retrying…' : 'Authorize'}
                      </Button>
                    </div>
                  )}
                </div>
              )}

              <div className="flex justify-end gap-2 pt-2">
                <Button variant="ghost" onClick={() => setConnectingTemplate(null)}>
                  Close
                </Button>
                <Button
                  type="submit"
                  variant="primary"
                  data-testid="integration-top20-connect"
                  disabled={connectMutation.isPending || !personalIntegrationsAllowed}
                >
                  {!personalIntegrationsAllowed
                    ? 'Disabled by Team Policy'
                    : connectMutation.isPending
                      ? 'Connecting…'
                      : 'Confirm Connect'}
                </Button>
              </div>
            </form>
          )}
        </DialogContent>
      </DialogRoot>
    </section>
  );
}

export default IntegrationsScreen;
