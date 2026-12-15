import { useEffect, useMemo, useRef, useState, type CSSProperties, type FormEvent } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { components } from '@hugo/api-client-ts';
import { useApiClient } from '../../app/api';
import { PermissionGate, useOnlineStatus, usePermissions } from '../../app/auth';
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
  type ScreenLifecycleState,
  type StatusTone,
} from '../../components/ui';

type PlatformPlan = components['schemas']['PlatformPlan'];
type PlatformPlanListResponse = components['schemas']['PlatformPlanListResponse'];
type PlatformPlanKind = components['schemas']['PlatformPlanKind'];
type PlatformPlanBillingInterval = components['schemas']['PlatformPlanBillingInterval'];
type PlatformPlanStatus = components['schemas']['PlatformPlanStatus'];
type PlatformOnboardingSettings = components['schemas']['PlatformOnboardingSettings'];
type PlatformOnboardingSettingsUpdateRequest =
  components['schemas']['PlatformOnboardingSettingsUpdateRequest'];
type PlatformBifrostModel = components['schemas']['PlatformBifrostModel'];
type PerMemberLimits = components['schemas']['PerMemberLimits'];
type AggregateTeamLimits = components['schemas']['AggregateTeamLimits'];
type CreatePlatformPlanRequest = components['schemas']['CreatePlatformPlanRequest'];
type UpdatePlatformPlanRequest = components['schemas']['UpdatePlatformPlanRequest'];
type AllowedSize = PlatformPlan['quotas']['allowed_sizes'][number];
type AllowedProvider = PlatformPlan['quotas']['allowed_providers'][number];

const PLANS_QUERY_KEY = ['platform', 'plans'] as const;
const ONBOARDING_QUERY_KEY = ['platform', 'settings', 'onboarding'] as const;
const BIFROST_MODELS_PICKER_QUERY_KEY = ['platform', 'bifrost', 'models', 'plans-picker'] as const;
const ALL_SIZES: readonly AllowedSize[] = ['small', 'standard', 'large'];
const ALL_PROVIDERS: readonly AllowedProvider[] = ['docker', 'e2b', 'fly'];
const SLUG_RE = /^[a-z0-9][a-z0-9_-]*$/;
const CURRENCY_RE = /^[A-Z]{3}$/;

// Explicit symmetric horizontal padding on all buttons, pills, inputs, and selects (CR-032/CR-033).
const BTN_STANDARD_STYLE: CSSProperties = {
  paddingInline: '16px',
  paddingLeft: '16px',
  paddingRight: '16px',
};

const BTN_ROW_STYLE: CSSProperties = {
  paddingInline: '14px',
  paddingLeft: '14px',
  paddingRight: '14px',
};

const PILL_STYLE: CSSProperties = {
  paddingInline: '12px',
  paddingLeft: '12px',
  paddingRight: '12px',
};

const INPUT_STYLE: CSSProperties = {
  paddingInline: '14px',
  paddingLeft: '14px',
  paddingRight: '14px',
};

const SELECT_STYLE: CSSProperties = {
  minHeight: 'var(--hugo-control-height-md)',
  paddingInline: '14px',
  paddingLeft: '14px',
  paddingRight: '14px',
  borderRadius: 'var(--hugo-radius-md)',
  backgroundColor: 'var(--hugo-fill-subtle)',
  color: 'var(--hugo-ink-primary)',
  borderColor: 'var(--hugo-fill-border-strong)',
  fontSize: 'var(--hugo-type-body-size)',
  fontFamily: 'var(--hugo-type-font-sans)',
};

class PlanApiError extends Error {
  readonly status: number;

  constructor(status: number, message: string) {
    super(message);
    this.status = status;
  }
}

interface PlanFormState {
  slug: string;
  displayName: string;
  description: string;
  kind: PlatformPlanKind;
  tier: string;
  priceDollars: string;
  priceMonthlyDollars: string;
  currency: string;
  billingInterval: PlatformPlanBillingInterval;
  status: PlatformPlanStatus;
  isDefault: boolean;
  isPublic: boolean;
  maxBots: string;
  maxSeats: string;
  maxCompanions: string;
  maxAlwaysOn: string;
  computerHoursPerMo: string;
  maxRoutinesPerBot: string;
  monthlyTokenLimit: string;
  monthlySpendLimitUsd: string;
  inferenceCreditUsd: string;
  storageGb: string;
  allowedSizes: AllowedSize[];
  allowedProviders: AllowedProvider[];
  hugoInferenceEnabled: boolean;
  cloudInferenceModels: string[];
  cloudInferenceModelsConfigured: boolean;
  perMemberEnabled: boolean;
  perMemberMonthlyTokens: string;
  perMemberMaxBots: string;
  perMemberMaxCompanions: string;
  perMemberMonthlyRuns: string;
  perMemberMonthlySpendUsd: string;
  teamLimitsEnabled: boolean;
  teamMonthlyTokens: string;
  teamMaxSeats: string;
  teamMaxBots: string;
  teamMaxCompanions: string;
  teamMaxConcurrentRuns: string;
  teamMonthlySpendUsd: string;
  reason: string;
}

function defaultCreateForm(defaultBifrostModels: readonly string[] = []): PlanFormState {
  return {
    slug: '',
    displayName: '',
    description: '',
    kind: 'org',
    tier: '',
    priceDollars: '0.00',
    priceMonthlyDollars: '0.00',
    currency: 'USD',
    billingInterval: 'month',
    status: 'active',
    isDefault: false,
    isPublic: true,
    maxBots: '10',
    maxSeats: '5',
    maxCompanions: '2',
    maxAlwaysOn: '0',
    computerHoursPerMo: '50',
    maxRoutinesPerBot: '25',
    monthlyTokenLimit: '5000000',
    monthlySpendLimitUsd: '50',
    inferenceCreditUsd: '50',
    storageGb: '50',
    allowedSizes: ['small', 'standard'],
    allowedProviders: ['docker', 'e2b'],
    hugoInferenceEnabled: true,
    cloudInferenceModels: [...defaultBifrostModels],
    cloudInferenceModelsConfigured: defaultBifrostModels.length > 0,
    perMemberEnabled: true,
    perMemberMonthlyTokens: '1000000',
    perMemberMaxBots: '5',
    perMemberMaxCompanions: '2',
    perMemberMonthlyRuns: '500',
    perMemberMonthlySpendUsd: '25.00',
    teamLimitsEnabled: true,
    teamMonthlyTokens: '5000000',
    teamMaxSeats: '5',
    teamMaxBots: '10',
    teamMaxCompanions: '4',
    teamMaxConcurrentRuns: '10',
    teamMonthlySpendUsd: '150.00',
    reason: '',
  };
}

function planToFormState(
  plan: PlatformPlan,
  defaultBifrostModels: readonly string[] = [],
): PlanFormState {
  const hasExplicit = Array.isArray(plan.quotas.cloud_inference_models);
  const initialModels = hasExplicit
    ? [...(plan.quotas.cloud_inference_models ?? [])]
    : plan.quotas.hugo_inference_enabled
      ? [...defaultBifrostModels]
      : [];
  const pm = plan.per_member_limits;
  const tl = plan.aggregate_team_limits;
  const monthlyCents = plan.price_monthly_cents ?? plan.price_cents;
  return {
    slug: plan.slug,
    displayName: plan.display_name,
    description: plan.description ?? '',
    kind: plan.kind,
    tier: plan.tier,
    priceDollars: (plan.price_cents / 100).toFixed(2),
    priceMonthlyDollars: (monthlyCents / 100).toFixed(2),
    currency: plan.currency,
    billingInterval: plan.billing_interval,
    status: plan.status,
    isDefault: plan.is_default,
    isPublic: plan.is_public,
    maxBots: String(plan.quotas.max_bots),
    maxSeats: String(plan.quotas.max_seats),
    maxCompanions: String(plan.quotas.max_companions),
    maxAlwaysOn: String(plan.quotas.max_always_on),
    computerHoursPerMo: String(plan.quotas.computer_hours_per_mo),
    maxRoutinesPerBot: String(plan.quotas.max_routines_per_bot),
    monthlyTokenLimit: String(plan.quotas.monthly_token_limit),
    monthlySpendLimitUsd: String(plan.quotas.monthly_spend_limit_usd),
    inferenceCreditUsd: String(plan.quotas.inference_credit_usd),
    storageGb: String(plan.quotas.storage_gb),
    allowedSizes: [...plan.quotas.allowed_sizes],
    allowedProviders: [...plan.quotas.allowed_providers],
    hugoInferenceEnabled: plan.quotas.hugo_inference_enabled,
    cloudInferenceModels: initialModels,
    cloudInferenceModelsConfigured: hasExplicit,
    perMemberEnabled: pm?.enabled ?? false,
    perMemberMonthlyTokens: String(pm?.monthly_tokens_limit ?? 0),
    perMemberMaxBots: String(pm?.max_bots_per_member ?? 0),
    perMemberMaxCompanions: String(pm?.max_companions_per_member ?? 0),
    perMemberMonthlyRuns: String(pm?.monthly_runs_limit ?? 0),
    perMemberMonthlySpendUsd: ((pm?.monthly_spend_cents_limit ?? 0) / 100).toFixed(2),
    teamLimitsEnabled: tl?.enabled ?? false,
    teamMonthlyTokens: String(tl?.monthly_tokens_limit ?? 0),
    teamMaxSeats: String(tl?.max_seats ?? plan.quotas.max_seats),
    teamMaxBots: String(tl?.max_bots ?? plan.quotas.max_bots),
    teamMaxCompanions: String(tl?.max_companions ?? plan.quotas.max_companions),
    teamMaxConcurrentRuns: String(tl?.max_concurrent_runs ?? 0),
    teamMonthlySpendUsd: ((tl?.monthly_spend_cents_limit ?? 0) / 100).toFixed(2),
    reason: '',
  };
}

function extractError(error: unknown, fallback: string): string {
  if (error && typeof error === 'object') {
    const rec = error as Record<string, unknown>;
    if (typeof rec.detail === 'string' && rec.detail.trim()) {
      return rec.detail;
    }
    if (typeof rec.title === 'string' && rec.title.trim()) {
      return rec.title;
    }
  }
  if (error instanceof Error && error.message) {
    return error.message;
  }
  return fallback;
}

function formatPrice(plan: PlatformPlan): string {
  if (plan.billing_interval === 'custom' && plan.price_cents === 0) {
    return 'Custom';
  }
  if (plan.price_cents === 0) {
    return 'Free';
  }
  const amount = (plan.price_cents / 100).toLocaleString('en-US', {
    minimumFractionDigits: plan.price_cents % 100 === 0 ? 0 : 2,
    maximumFractionDigits: 2,
  });
  const prefix = plan.currency === 'USD' ? '$' : `${plan.currency} `;
  switch (plan.billing_interval) {
    case 'month':
      return `${prefix}${amount}/mo`;
    case 'year':
      return `${prefix}${amount}/yr`;
    case 'custom':
      return `${prefix}${amount} (custom)`;
    default: {
      const _exhaustive: never = plan.billing_interval;
      return _exhaustive;
    }
  }
}

function formatKindLabel(kind: PlatformPlanKind): string {
  switch (kind) {
    case 'personal':
      return 'Personal';
    case 'org':
      return 'Organization';
    default: {
      const _exhaustive: never = kind;
      return _exhaustive;
    }
  }
}

function formatTokens(tokens: number): string {
  if (tokens >= 1_000_000_000) {
    return `${(tokens / 1_000_000_000).toFixed(1).replace(/\.0$/, '')}B`;
  }
  if (tokens >= 1_000_000) {
    return `${(tokens / 1_000_000).toFixed(1).replace(/\.0$/, '')}M`;
  }
  if (tokens >= 1_000) {
    return `${(tokens / 1_000).toFixed(1).replace(/\.0$/, '')}K`;
  }
  return String(tokens);
}

function parseNonNegInt(raw: string, label: string, min = 0): { value?: number; error?: string } {
  const trimmed = raw.trim();
  if (trimmed === '' || !/^\d+$/.test(trimmed)) {
    return { error: `${label} must be a whole number >= ${min}.` };
  }
  const parsed = Number.parseInt(trimmed, 10);
  if (!Number.isSafeInteger(parsed) || parsed < min) {
    return { error: `${label} must be >= ${min}.` };
  }
  return { value: parsed };
}

function parseNonNegFloat(raw: string, label: string): { value?: number; error?: string } {
  const trimmed = raw.trim();
  if (trimmed === '') {
    return { error: `${label} must be a number >= 0.` };
  }
  const parsed = Number(trimmed);
  if (!Number.isFinite(parsed) || parsed < 0) {
    return { error: `${label} must be a finite number >= 0.` };
  }
  return { value: parsed };
}

export function PlatformPlansPage() {
  const api = useApiClient();
  const perms = usePermissions();
  const online = useOnlineStatus();
  const queryClient = useQueryClient();

  const permissionsLoaded = perms.permissionsLoaded;
  const canRead = permissionsLoaded && perms.hasPermission('platform_plan', 'read');
  const canWrite = permissionsLoaded && perms.hasPermission('platform_plan', 'write');

  const [searchQuery, setSearchQuery] = useState('');
  const [statusFilter, setStatusFilter] = useState<'all' | PlatformPlanStatus>('all');
  const [pinnedIdPlanId, setPinnedIdPlanId] = useState<string | null>(null);
  const pinnedRowRef = useRef<HTMLDivElement | null>(null);

  const [modalMode, setModalMode] = useState<'closed' | 'create' | 'edit'>('closed');
  const [editingPlan, setEditingPlan] = useState<PlatformPlan | null>(null);
  const [formState, setFormState] = useState<PlanFormState>(defaultCreateForm);
  const [formError, setFormError] = useState<string | null>(null);

  const [banner, setBanner] = useState<{
    tone: StatusTone;
    statusLabel: string;
    text: string;
  } | null>(null);

  const [onboardingSignupPlanId, setOnboardingSignupPlanId] = useState('free');
  const [onboardingJitPlanId, setOnboardingJitPlanId] = useState('free');
  const [onboardingReason, setOnboardingReason] = useState('');
  const [onboardingHydrated, setOnboardingHydrated] = useState(false);

  // Revert pinned monospace ID on Escape or outside click (CR-032 invariant).
  useEffect(() => {
    if (!pinnedIdPlanId) {
      return;
    }
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        setPinnedIdPlanId(null);
      }
    };
    const handleMouseDown = (event: MouseEvent) => {
      if (
        pinnedRowRef.current &&
        event.target instanceof Node &&
        !pinnedRowRef.current.contains(event.target)
      ) {
        setPinnedIdPlanId(null);
      }
    };
    document.addEventListener('keydown', handleKeyDown);
    document.addEventListener('mousedown', handleMouseDown);
    return () => {
      document.removeEventListener('keydown', handleKeyDown);
      document.removeEventListener('mousedown', handleMouseDown);
    };
  }, [pinnedIdPlanId]);

  const listQuery = useQuery({
    queryKey: PLANS_QUERY_KEY,
    enabled: canRead && online,
    queryFn: async (): Promise<PlatformPlanListResponse> => {
      const { data, error, response } = await api.GET('/api/v1/platform/plans', {
        params: { query: { limit: 200 } },
      });
      if (error || !response.ok || !data) {
        throw new Error(extractError(error, 'Unable to load subscription plans.'));
      }
      return data;
    },
  });

  const onboardingQuery = useQuery({
    queryKey: ONBOARDING_QUERY_KEY,
    enabled: canRead && online,
    retry: false,
    queryFn: async (): Promise<PlatformOnboardingSettings | null> => {
      try {
        const { data, response } = await api.GET('/api/v1/platform/settings/onboarding');
        if (!response.ok || !data) {
          return null;
        }
        return data;
      } catch {
        return null;
      }
    },
  });

  useEffect(() => {
    if (onboardingQuery.data && !onboardingHydrated) {
      setOnboardingSignupPlanId(onboardingQuery.data.default_signup_plan_id);
      setOnboardingJitPlanId(onboardingQuery.data.default_jit_plan_id);
      setOnboardingHydrated(true);
    }
  }, [onboardingQuery.data, onboardingHydrated]);

  const onboardingMutation = useMutation({
    mutationFn: async (
      body: PlatformOnboardingSettingsUpdateRequest,
    ): Promise<PlatformOnboardingSettings> => {
      const { data, error, response } = await api.PUT('/api/v1/platform/settings/onboarding', {
        body,
      });
      if (error || !response.ok || !data) {
        throw new PlanApiError(
          response.status,
          extractError(error, 'Unable to update onboarding default plans.'),
        );
      }
      return data;
    },
    onSuccess: (updated) => {
      setOnboardingSignupPlanId(updated.default_signup_plan_id);
      setOnboardingJitPlanId(updated.default_jit_plan_id);
      setOnboardingReason('');
      setOnboardingHydrated(true);
      queryClient.setQueryData(ONBOARDING_QUERY_KEY, updated);
      setBanner({
        tone: 'ok',
        statusLabel: 'Onboarding updated',
        text: `Default signup plan set to "${updated.default_signup_plan_name ?? updated.default_signup_plan_id}" and default JIT plan set to "${updated.default_jit_plan_name ?? updated.default_jit_plan_id}".`,
      });
    },
    onError: (err) => {
      setBanner({
        tone: 'error',
        statusLabel: 'Save failed',
        text: extractError(err, 'Unable to save onboarding default plans.'),
      });
    },
  });

  const bifrostModelsQuery = useQuery({
    queryKey: BIFROST_MODELS_PICKER_QUERY_KEY,
    enabled: canRead && online,
    retry: false,
    queryFn: async (): Promise<PlatformBifrostModel[]> => {
      try {
        const { data, response } = await api.GET('/api/v1/platform/bifrost/models');
        if (!response.ok || !data || !Array.isArray(data.items)) {
          return [];
        }
        return data.items;
      } catch {
        return [];
      }
    },
  });

  const bifrostModels = useMemo(() => bifrostModelsQuery.data ?? [], [bifrostModelsQuery.data]);
  const enabledBifrostModels = useMemo(
    () => bifrostModels.filter((m) => m.enabled_in_router),
    [bifrostModels],
  );
  const enabledBifrostModelIds = useMemo(
    () => enabledBifrostModels.map((m) => m.model_id),
    [enabledBifrostModels],
  );
  const bifrostModelNameById = useMemo(() => {
    const map = new Map<string, string>();
    for (const m of bifrostModels) {
      map.set(m.model_id, m.display_name);
    }
    return map;
  }, [bifrostModels]);

  // Hydrate default enabled Bifrost models once bifrostModelsQuery finishes loading
  // if the operator opened Create Plan (or Edit Plan on an unconstrained plan whose
  // quotas.cloud_inference_models was null/omitted) before the query resolved.
  useEffect(() => {
    if (
      (modalMode === 'create' || modalMode === 'edit') &&
      !formState.cloudInferenceModelsConfigured &&
      formState.cloudInferenceModels.length === 0 &&
      enabledBifrostModelIds.length > 0
    ) {
      setFormState((prev) =>
        prev.cloudInferenceModelsConfigured || prev.cloudInferenceModels.length > 0
          ? prev
          : {
              ...prev,
              cloudInferenceModelsConfigured: modalMode === 'create',
              cloudInferenceModels: [...enabledBifrostModelIds],
            },
      );
    }
  }, [
    modalMode,
    formState.cloudInferenceModelsConfigured,
    formState.cloudInferenceModels.length,
    enabledBifrostModelIds,
  ]);

  // Include any persisted model that was later disabled on Bifrost Router so
  // operators can visibly inspect and uncheck stale entries instead of keeping
  // invisible ghost selections.
  const pickerModels = useMemo(() => {
    const seen = new Set(enabledBifrostModels.map((m) => m.model_id));
    const list: Array<PlatformBifrostModel & { disabledInRouter?: boolean }> = [
      ...enabledBifrostModels,
    ];
    const catalogById = new Map(bifrostModels.map((m) => [m.model_id, m]));
    for (const selectedId of formState.cloudInferenceModels) {
      if (seen.has(selectedId)) continue;
      seen.add(selectedId);
      const fromCatalog = catalogById.get(selectedId);
      list.push(
        fromCatalog
          ? { ...fromCatalog, disabledInRouter: true }
          : {
              model_id: selectedId,
              display_name: selectedId,
              provider: 'unknown',
              provider_display_name: 'Unknown',
              enabled_in_router: false,
              catalog_enabled: false,
              disabledInRouter: true,
            },
      );
    }
    return list;
  }, [enabledBifrostModels, bifrostModels, formState.cloudInferenceModels]);

  const createMutation = useMutation({
    mutationFn: async (payload: CreatePlatformPlanRequest): Promise<PlatformPlan> => {
      const { data, error, response } = await api.POST('/api/v1/platform/plans', {
        body: payload,
      });
      if (error || !response.ok || !data) {
        throw new PlanApiError(
          response.status,
          extractError(error, 'Unable to create subscription plan.'),
        );
      }
      return data;
    },
    onSuccess: (created) => {
      setModalMode('closed');
      setEditingPlan(null);
      setFormError(null);
      setBanner({
        tone: 'ok',
        statusLabel: 'Plan Created',
        text: `Created plan "${created.display_name}" (${formatPrice(created)}).`,
      });
      void queryClient.invalidateQueries({ queryKey: PLANS_QUERY_KEY });
    },
    onError: (err) => {
      setFormError(extractError(err, 'Unable to create subscription plan.'));
    },
  });

  const editMutation = useMutation({
    mutationFn: async ({
      planId,
      body,
    }: {
      planId: string;
      body: UpdatePlatformPlanRequest;
    }): Promise<PlatformPlan> => {
      const { data, error, response } = await api.PATCH('/api/v1/platform/plans/{planId}', {
        params: { path: { planId } },
        body,
      });
      if (error || !response.ok || !data) {
        throw new PlanApiError(
          response.status,
          extractError(error, 'Unable to update subscription plan.'),
        );
      }
      return data;
    },
    onSuccess: (updated) => {
      setModalMode('closed');
      setEditingPlan(null);
      setFormError(null);
      setBanner({
        tone: 'ok',
        statusLabel: updated.status === 'archived' ? 'Plan Archived' : 'Plan Updated',
        text: `Saved changes for "${updated.display_name}" (${updated.status}).`,
      });
      void queryClient.invalidateQueries({ queryKey: PLANS_QUERY_KEY });
    },
    onError: (err) => {
      setFormError(extractError(err, 'Unable to update subscription plan.'));
    },
  });

  const toggleStatusMutation = useMutation({
    mutationFn: async ({
      planId,
      body,
    }: {
      planId: string;
      body: UpdatePlatformPlanRequest;
    }): Promise<PlatformPlan> => {
      const { data, error, response } = await api.PATCH('/api/v1/platform/plans/{planId}', {
        params: { path: { planId } },
        body,
      });
      if (error || !response.ok || !data) {
        throw new PlanApiError(
          response.status,
          extractError(error, 'Unable to update plan status.'),
        );
      }
      return data;
    },
    onSuccess: (updated) => {
      setBanner({
        tone: 'ok',
        statusLabel: updated.status === 'archived' ? 'Plan Archived' : 'Plan Activated',
        text: `Updated "${updated.display_name}" to ${updated.status}.`,
      });
      void queryClient.invalidateQueries({ queryKey: PLANS_QUERY_KEY });
    },
    onError: (err) => {
      setBanner({
        tone: 'error',
        statusLabel: 'Update Failed',
        text: extractError(err, 'Unable to update plan status.'),
      });
    },
  });

  const isModalSaving = createMutation.isPending || editMutation.isPending;
  const isSaving = isModalSaving || toggleStatusMutation.isPending;

  // Close Create/Edit modal on Escape only when no modal mutation is in flight.
  useEffect(() => {
    if (modalMode === 'closed') {
      return;
    }
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape' && !isModalSaving) {
        setModalMode('closed');
        setEditingPlan(null);
        setFormError(null);
      }
    };
    document.addEventListener('keydown', handleKeyDown);
    return () => document.removeEventListener('keydown', handleKeyDown);
  }, [modalMode, isModalSaving]);

  const allPlans = canRead ? (listQuery.data?.items ?? []) : [];

  const summary = useMemo(() => {
    const total = listQuery.data?.total_count ?? allPlans.length;
    const active =
      listQuery.data?.active_count ?? allPlans.filter((p) => p.status === 'active').length;
    const archived =
      listQuery.data?.archived_count ?? allPlans.filter((p) => p.status === 'archived').length;
    const assignedAccounts = allPlans.reduce((sum, p) => sum + (p.account_count ?? 0), 0);
    return { total, active, archived, assignedAccounts };
  }, [allPlans, listQuery.data]);

  const filteredPlans = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    return allPlans.filter((plan) => {
      if (statusFilter !== 'all' && plan.status !== statusFilter) {
        return false;
      }
      if (!q) {
        return true;
      }
      return (
        plan.display_name.toLowerCase().includes(q) ||
        plan.slug.toLowerCase().includes(q) ||
        plan.tier.toLowerCase().includes(q) ||
        plan.kind.toLowerCase().includes(q) ||
        (plan.description ?? '').toLowerCase().includes(q)
      );
    });
  }, [allPlans, searchQuery, statusFilter]);

  const lifecycle: ScreenLifecycleState = useMemo(() => {
    if (!permissionsLoaded) {
      return 'loading';
    }
    if (!canRead) {
      return 'error';
    }
    if (!online) {
      return 'offline';
    }
    if (listQuery.isLoading) {
      return 'loading';
    }
    if (listQuery.isError) {
      return 'error';
    }
    if (allPlans.length === 0) {
      return 'empty';
    }
    return 'ready';
  }, [permissionsLoaded, canRead, online, listQuery.isLoading, listQuery.isError, allPlans.length]);

  const openCreateModal = () => {
    setEditingPlan(null);
    setFormState(defaultCreateForm(enabledBifrostModelIds));
    setFormError(null);
    setModalMode('create');
  };

  const openEditModal = (plan: PlatformPlan) => {
    setEditingPlan(plan);
    setFormState(planToFormState(plan, enabledBifrostModelIds));
    setFormError(null);
    setModalMode('edit');
  };

  const toggleCloudInferenceModel = (modelId: string) => {
    setFormState((prev) => {
      const exists = prev.cloudInferenceModels.includes(modelId);
      return {
        ...prev,
        cloudInferenceModelsConfigured: true,
        cloudInferenceModels: exists
          ? prev.cloudInferenceModels.filter((m) => m !== modelId)
          : [...prev.cloudInferenceModels, modelId],
      };
    });
  };

  const closeModal = () => {
    if (isModalSaving) {
      return;
    }
    setModalMode('closed');
    setEditingPlan(null);
    setFormError(null);
  };

  const toggleSize = (size: AllowedSize) => {
    setFormState((prev) => ({
      ...prev,
      allowedSizes: prev.allowedSizes.includes(size)
        ? prev.allowedSizes.filter((s) => s !== size)
        : [...prev.allowedSizes, size],
    }));
  };

  const toggleProvider = (provider: AllowedProvider) => {
    setFormState((prev) => ({
      ...prev,
      allowedProviders: prev.allowedProviders.includes(provider)
        ? prev.allowedProviders.filter((p) => p !== provider)
        : [...prev.allowedProviders, provider],
    }));
  };

  const handleToggleStatus = (plan: PlatformPlan) => {
    const nextStatus: PlatformPlanStatus = plan.status === 'archived' ? 'active' : 'archived';
    setBanner(null);
    toggleStatusMutation.mutate({
      planId: plan.id,
      body: {
        status: nextStatus,
        reason:
          nextStatus === 'archived'
            ? `Archived plan ${plan.display_name} from Platform Plans console`
            : `Reactivated plan ${plan.display_name} from Platform Plans console`,
      },
    });
  };

  const handleFormSubmit = (event: FormEvent) => {
    event.preventDefault();
    setFormError(null);

    const slug = formState.slug.trim().toLowerCase();
    if (modalMode === 'create' && !SLUG_RE.test(slug)) {
      setFormError('Plan slug must start with a lowercase letter or digit and contain only a-z, 0-9, -, _.');
      return;
    }

    const displayName = formState.displayName.trim();
    if (!displayName) {
      setFormError('Display name is required.');
      return;
    }

    const currency = formState.currency.trim().toUpperCase();
    if (!CURRENCY_RE.test(currency)) {
      setFormError('Currency must be a 3-letter ISO-4217 code (for example USD).');
      return;
    }

    const priceRes = parseNonNegFloat(formState.priceDollars, 'Price');
    if (priceRes.error || priceRes.value === undefined) {
      setFormError(priceRes.error ?? 'Invalid price.');
      return;
    }
    const priceCents = Math.round(priceRes.value * 100);

    const monthlyPriceRes = parseNonNegFloat(formState.priceMonthlyDollars, 'Monthly price');
    if (monthlyPriceRes.error || monthlyPriceRes.value === undefined) {
      setFormError(monthlyPriceRes.error ?? 'Invalid monthly price.');
      return;
    }
    const priceMonthlyCents = Math.round(monthlyPriceRes.value * 100);

    const pmTokens = parseNonNegInt(formState.perMemberMonthlyTokens, 'Per-member monthly tokens', 0);
    if (pmTokens.error || pmTokens.value === undefined) return setFormError(pmTokens.error ?? 'Invalid per-member tokens.');
    const pmBots = parseNonNegInt(formState.perMemberMaxBots, 'Per-member max bots', 0);
    if (pmBots.error || pmBots.value === undefined) return setFormError(pmBots.error ?? 'Invalid per-member max bots.');
    const pmCompanions = parseNonNegInt(formState.perMemberMaxCompanions, 'Per-member max companions', 0);
    if (pmCompanions.error || pmCompanions.value === undefined) return setFormError(pmCompanions.error ?? 'Invalid per-member max companions.');
    const pmRuns = parseNonNegInt(formState.perMemberMonthlyRuns, 'Per-member monthly runs', 0);
    if (pmRuns.error || pmRuns.value === undefined) return setFormError(pmRuns.error ?? 'Invalid per-member monthly runs.');
    const pmSpend = parseNonNegFloat(formState.perMemberMonthlySpendUsd, 'Per-member monthly spend (USD)');
    if (pmSpend.error || pmSpend.value === undefined) return setFormError(pmSpend.error ?? 'Invalid per-member monthly spend.');

    const tlTokens = parseNonNegInt(formState.teamMonthlyTokens, 'Aggregate team monthly tokens', 0);
    if (tlTokens.error || tlTokens.value === undefined) return setFormError(tlTokens.error ?? 'Invalid team monthly tokens.');
    const tlSeats = parseNonNegInt(formState.teamMaxSeats, 'Aggregate team max seats', 0);
    if (tlSeats.error || tlSeats.value === undefined) return setFormError(tlSeats.error ?? 'Invalid team max seats.');
    const tlBots = parseNonNegInt(formState.teamMaxBots, 'Aggregate team max bots', 0);
    if (tlBots.error || tlBots.value === undefined) return setFormError(tlBots.error ?? 'Invalid team max bots.');
    const tlCompanions = parseNonNegInt(formState.teamMaxCompanions, 'Aggregate team max companions', 0);
    if (tlCompanions.error || tlCompanions.value === undefined) return setFormError(tlCompanions.error ?? 'Invalid team max companions.');
    const tlRuns = parseNonNegInt(formState.teamMaxConcurrentRuns, 'Aggregate team concurrent runs', 0);
    if (tlRuns.error || tlRuns.value === undefined) return setFormError(tlRuns.error ?? 'Invalid team concurrent runs.');
    const tlSpend = parseNonNegFloat(formState.teamMonthlySpendUsd, 'Aggregate team monthly spend (USD)');
    if (tlSpend.error || tlSpend.value === undefined) return setFormError(tlSpend.error ?? 'Invalid team monthly spend.');

    const perMemberLimits: PerMemberLimits = {
      enabled: formState.perMemberEnabled,
      monthly_tokens_limit: pmTokens.value,
      max_bots_per_member: pmBots.value,
      max_companions_per_member: pmCompanions.value,
      monthly_runs_limit: pmRuns.value,
      monthly_spend_cents_limit: Math.round(pmSpend.value * 100),
    };

    const aggregateTeamLimits: AggregateTeamLimits = {
      enabled: formState.teamLimitsEnabled,
      monthly_tokens_limit: tlTokens.value,
      max_seats: tlSeats.value,
      max_bots: tlBots.value,
      max_companions: tlCompanions.value,
      max_concurrent_runs: tlRuns.value,
      monthly_spend_cents_limit: Math.round(tlSpend.value * 100),
    };

    const maxBots = parseNonNegInt(formState.maxBots, 'Max bots', 0);
    if (maxBots.error || maxBots.value === undefined) return setFormError(maxBots.error ?? 'Invalid max bots.');
    const maxSeats = parseNonNegInt(formState.maxSeats, 'Max seats', 1);
    if (maxSeats.error || maxSeats.value === undefined) return setFormError(maxSeats.error ?? 'Invalid max seats.');
    const maxCompanions = parseNonNegInt(formState.maxCompanions, 'Max companions', 0);
    if (maxCompanions.error || maxCompanions.value === undefined) return setFormError(maxCompanions.error ?? 'Invalid max companions.');
    const maxAlwaysOn = parseNonNegInt(formState.maxAlwaysOn, 'Max always-on', 0);
    if (maxAlwaysOn.error || maxAlwaysOn.value === undefined) return setFormError(maxAlwaysOn.error ?? 'Invalid max always-on.');
    if (maxAlwaysOn.value > maxCompanions.value) {
      setFormError('Max always-on companions cannot exceed max companions.');
      return;
    }
    const computerHours = parseNonNegInt(formState.computerHoursPerMo, 'Computer hours/mo', 0);
    if (computerHours.error || computerHours.value === undefined) return setFormError(computerHours.error ?? 'Invalid computer hours.');
    const maxRoutines = parseNonNegInt(formState.maxRoutinesPerBot, 'Max routines/bot', 0);
    if (maxRoutines.error || maxRoutines.value === undefined) return setFormError(maxRoutines.error ?? 'Invalid max routines.');
    const monthlyTokens = parseNonNegInt(formState.monthlyTokenLimit, 'Monthly token limit', 0);
    if (monthlyTokens.error || monthlyTokens.value === undefined) return setFormError(monthlyTokens.error ?? 'Invalid monthly token limit.');
    const monthlySpend = parseNonNegFloat(formState.monthlySpendLimitUsd, 'Monthly spend limit (USD)');
    if (monthlySpend.error || monthlySpend.value === undefined) return setFormError(monthlySpend.error ?? 'Invalid spend limit.');
    const inferenceCredit = parseNonNegFloat(formState.inferenceCreditUsd, 'Inference credit (USD)');
    if (inferenceCredit.error || inferenceCredit.value === undefined) return setFormError(inferenceCredit.error ?? 'Invalid inference credit.');
    const storageGb = parseNonNegInt(formState.storageGb, 'Storage (GB)', 0);
    if (storageGb.error || storageGb.value === undefined) return setFormError(storageGb.error ?? 'Invalid storage.');

    if (formState.status === 'archived' && formState.isDefault) {
      setFormError('An archived plan cannot be marked as the default plan.');
      return;
    }

    const quotas: PlatformPlan['quotas'] = {
      max_bots: maxBots.value,
      max_seats: maxSeats.value,
      max_companions: maxCompanions.value,
      max_always_on: maxAlwaysOn.value,
      computer_hours_per_mo: computerHours.value,
      max_routines_per_bot: maxRoutines.value,
      monthly_token_limit: monthlyTokens.value,
      monthly_spend_limit_usd: monthlySpend.value,
      inference_credit_usd: inferenceCredit.value,
      storage_gb: storageGb.value,
      allowed_sizes: formState.allowedSizes,
      allowed_providers: formState.allowedProviders,
      hugo_inference_enabled: formState.hugoInferenceEnabled,
      ...(formState.cloudInferenceModelsConfigured || !formState.hugoInferenceEnabled
        ? {
            cloud_inference_models: formState.hugoInferenceEnabled
              ? formState.cloudInferenceModels
              : [],
          }
        : {}),
    };

    const tier = formState.tier.trim() || (modalMode === 'create' ? slug : editingPlan?.tier ?? '');
    const description = formState.description.trim();
    const reason = formState.reason.trim();

    if (modalMode === 'create') {
      createMutation.mutate({
        slug,
        display_name: displayName,
        description: description || undefined,
        kind: formState.kind,
        tier,
        price_cents: priceCents,
        price_monthly_cents: priceMonthlyCents,
        currency,
        billing_interval: formState.billingInterval,
        status: formState.status,
        is_default: formState.isDefault,
        is_public: formState.isPublic,
        quotas,
        per_member_limits: perMemberLimits,
        aggregate_team_limits: aggregateTeamLimits,
        reason: reason || undefined,
      });
      return;
    }

    if (modalMode === 'edit' && editingPlan) {
      editMutation.mutate({
        planId: editingPlan.id,
        body: {
          display_name: displayName,
          description,
          kind: formState.kind,
          tier,
          price_cents: priceCents,
          price_monthly_cents: priceMonthlyCents,
          currency,
          billing_interval: formState.billingInterval,
          status: formState.status,
          is_default: formState.status === 'archived' ? false : formState.isDefault,
          is_public: formState.isPublic,
          quotas,
          per_member_limits: perMemberLimits,
          aggregate_team_limits: aggregateTeamLimits,
          reason: reason || undefined,
        },
      });
    }
  };

  return (
    <section
      data-testid="screen-platform-plans"
      aria-label="Platform Plans"
      className="mx-auto flex w-full max-w-6xl flex-col gap-6"
    >
      <header className="flex flex-wrap items-start justify-between gap-4">
        <div className="flex flex-col gap-1">
          <h1
            className="m-0"
            style={{
              fontSize: 'var(--hugo-type-title-size)',
              lineHeight: 'var(--hugo-type-title-line-height)',
              fontWeight: 'var(--hugo-type-title-weight)',
            }}
          >
            Platform Plans
          </h1>
          <p className="m-0 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Manage global subscription plans, pricing, resource quotas, HuGo Inference eligibility,
            and lifecycle status across all tenant accounts.
          </p>
        </div>

        <PermissionGate require={{ obj: 'platform_plan', act: 'write' }}>
          <Button
            variant="primary"
            data-testid="platform-plans-create"
            style={BTN_STANDARD_STYLE}
            disabled={!online || isSaving}
            onClick={openCreateModal}
          >
            Create Plan
          </Button>
        </PermissionGate>
      </header>

      {banner && (
        <Card role="status" data-testid="platform-plans-banner">
          <CardContent className="flex flex-wrap items-center gap-3 py-3">
            <StatusPill tone={banner.tone} label={banner.statusLabel} style={PILL_STYLE} />
            <span className="text-sm">{banner.text}</span>
          </CardContent>
        </Card>
      )}

      <ScreenState
        state={lifecycle}
        emptyTitle="No subscription plans found"
        emptyDescription="Create a subscription plan to configure pricing, resource quotas, and HuGo Inference access for tenant accounts."
        errorMessage={
          !canRead
            ? 'Forbidden: platform_plan:read capability is required to manage Platform Plans.'
            : extractError(listQuery.error, 'An error occurred while fetching subscription plans.')
        }
        onRetry={canRead ? () => void listQuery.refetch() : undefined}
      >
        {/* Summary Cards */}
        <div className="grid grid-cols-2 gap-4 sm:grid-cols-4" data-testid="platform-plans-summary">
          <Card>
            <CardContent className="flex flex-col gap-1 py-4">
              <span className="text-xs uppercase tracking-wide" style={{ color: 'var(--hugo-ink-muted)' }}>
                Total Plans
              </span>
              <span className="text-2xl font-semibold">{summary.total}</span>
            </CardContent>
          </Card>
          <Card>
            <CardContent className="flex flex-col gap-1 py-4">
              <span className="text-xs uppercase tracking-wide" style={{ color: 'var(--hugo-ink-muted)' }}>
                Active
              </span>
              <span className="text-2xl font-semibold">{summary.active}</span>
            </CardContent>
          </Card>
          <Card>
            <CardContent className="flex flex-col gap-1 py-4">
              <span className="text-xs uppercase tracking-wide" style={{ color: 'var(--hugo-ink-muted)' }}>
                Archived
              </span>
              <span className="text-2xl font-semibold">{summary.archived}</span>
            </CardContent>
          </Card>
          <Card>
            <CardContent className="flex flex-col gap-1 py-4">
              <span className="text-xs uppercase tracking-wide" style={{ color: 'var(--hugo-ink-muted)' }}>
                Assigned Accounts
              </span>
              <span className="text-2xl font-semibold">{summary.assignedAccounts}</span>
            </CardContent>
          </Card>
        </div>

        {/* CR-049 New-User Onboarding Default Plans */}
        <Card data-testid="platform-onboarding-card">
          <CardHeader>
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div>
                <CardTitle>New-User Onboarding Default Plans</CardTitle>
                <CardDescription>
                  Choose the default subscription plan assigned to new self-service sign-ups and
                  Google/OIDC JIT accounts. Invited users receive their per-invite plan instead.
                  Selecting <strong>Blocked / Deactivated</strong> places uninvited new accounts
                  into blocked status until approved.
                </CardDescription>
              </div>
              {onboardingQuery.data && (
                <StatusPill
                  tone={
                    onboardingQuery.data.default_signup_plan_id === 'blocked' ||
                    onboardingQuery.data.default_jit_plan_id === 'blocked'
                      ? 'warn'
                      : 'ok'
                  }
                  label={`Signup: ${onboardingQuery.data.default_signup_plan_name ?? onboardingQuery.data.default_signup_plan_id} · JIT: ${onboardingQuery.data.default_jit_plan_name ?? onboardingQuery.data.default_jit_plan_id}`}
                  style={PILL_STYLE}
                />
              )}
            </div>
          </CardHeader>
          <CardContent>
            <form
              className="grid grid-cols-1 gap-3 md:grid-cols-4 md:items-end"
              onSubmit={(e) => {
                e.preventDefault();
                if (!canWrite || !online) return;
                setBanner(null);
                onboardingMutation.mutate({
                  default_signup_plan_id: onboardingSignupPlanId,
                  default_jit_plan_id: onboardingJitPlanId,
                  ...(onboardingReason.trim() ? { reason: onboardingReason.trim() } : {}),
                });
              }}
            >
              <label className="space-y-1 text-xs font-medium">
                <span>Default Signup Plan</span>
                <select
                  aria-label="Default Signup Plan"
                  data-testid="platform-onboarding-signup-plan"
                  value={onboardingSignupPlanId}
                  disabled={!canWrite || !online || onboardingMutation.isPending}
                  onChange={(e) => setOnboardingSignupPlanId(e.target.value)}
                  className="hugo-focus-ring w-full border text-sm"
                  style={SELECT_STYLE}
                >
                  {allPlans
                    .filter((p) => p.status === 'active')
                    .map((p) => (
                      <option key={p.id} value={p.id}>
                        {p.display_name} ({p.slug})
                      </option>
                    ))}
                </select>
              </label>
              <label className="space-y-1 text-xs font-medium">
                <span>Default OIDC / Google JIT Plan</span>
                <select
                  aria-label="Default OIDC / Google JIT Plan"
                  data-testid="platform-onboarding-jit-plan"
                  value={onboardingJitPlanId}
                  disabled={!canWrite || !online || onboardingMutation.isPending}
                  onChange={(e) => setOnboardingJitPlanId(e.target.value)}
                  className="hugo-focus-ring w-full border text-sm"
                  style={SELECT_STYLE}
                >
                  {allPlans
                    .filter((p) => p.status === 'active')
                    .map((p) => (
                      <option key={p.id} value={p.id}>
                        {p.display_name} ({p.slug})
                      </option>
                    ))}
                </select>
              </label>
              <label className="space-y-1 text-xs font-medium">
                <span>Audit Reason (optional)</span>
                <Input
                  type="text"
                  placeholder="Require admin approval before activating"
                  data-testid="platform-onboarding-reason"
                  style={INPUT_STYLE}
                  disabled={!canWrite || !online || onboardingMutation.isPending}
                  value={onboardingReason}
                  onChange={(e) => setOnboardingReason(e.target.value)}
                />
              </label>
              <PermissionGate require={{ obj: 'platform_plan', act: 'write' }}>
                <Button
                  type="submit"
                  variant="primary"
                  data-testid="platform-onboarding-save"
                  style={BTN_STANDARD_STYLE}
                  disabled={!online || onboardingMutation.isPending}
                >
                  {onboardingMutation.isPending ? 'Saving…' : 'Save defaults'}
                </Button>
              </PermissionGate>
            </form>
          </CardContent>
        </Card>

        {/* Filter Bar */}
        <Card>
          <CardHeader>
            <CardTitle>Plan Catalog</CardTitle>
            <CardDescription>
              Click any plan display name to pin its canonical plan ID, or edit pricing, quotas, and lifecycle state.
            </CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col gap-4">
            <div className="flex flex-wrap items-center gap-3">
              <div className="min-w-[220px] flex-1">
                <Input
                  data-testid="platform-plans-filter"
                  aria-label="Filter plans"
                  placeholder="Search plans by name, tier, or kind…"
                  value={searchQuery}
                  onChange={(e) => setSearchQuery(e.target.value)}
                  style={INPUT_STYLE}
                />
              </div>
              <select
                data-testid="platform-plans-status-filter"
                aria-label="Filter plans by status"
                value={statusFilter}
                onChange={(e) =>
                  setStatusFilter(e.target.value as 'all' | PlatformPlanStatus)
                }
                className="hugo-focus-ring border"
                style={SELECT_STYLE}
              >
                <option value="all">All statuses</option>
                <option value="active">Active</option>
                <option value="archived">Archived</option>
              </select>
            </div>

            {filteredPlans.length === 0 ? (
              <p className="m-0 py-6 text-center text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
                No plans match the current search and status filters.
              </p>
            ) : (
              <div className="flex flex-col gap-3" data-testid="platform-plans-list">
                {filteredPlans.map((plan) => {
                  const isPinned = pinnedIdPlanId === plan.id;
                  const isArchived = plan.status === 'archived';
                  return (
                    <div
                      key={plan.id}
                      ref={isPinned ? pinnedRowRef : undefined}
                      data-testid={`platform-plan-row-${plan.id}`}
                      className="flex flex-col gap-3 rounded-lg border p-4"
                      style={{
                        borderColor: 'var(--hugo-fill-border)',
                        backgroundColor: 'var(--hugo-surface-elevated)',
                      }}
                    >
                      <div className="flex flex-wrap items-start justify-between gap-3">
                        <div className="flex flex-col gap-1">
                          <div className="flex flex-wrap items-center gap-2">
                            <button
                              type="button"
                              data-testid={`platform-plan-id-toggle-${plan.id}`}
                              title={`ID: ${plan.id}`}
                              aria-pressed={isPinned}
                              onClick={() =>
                                setPinnedIdPlanId((prev) => (prev === plan.id ? null : plan.id))
                              }
                              className="hugo-focus-ring cursor-pointer border-0 bg-transparent p-0 text-left text-base font-semibold underline-offset-4 hover:underline"
                              style={{ color: 'var(--hugo-ink-primary)' }}
                            >
                              {plan.display_name}
                            </button>

                            <StatusPill
                              tone={isArchived ? 'idle' : 'ok'}
                              label={isArchived ? 'Archived' : 'Active'}
                              style={PILL_STYLE}
                            />
                            {plan.system_protected && (
                              <StatusPill
                                tone="error"
                                label="System Protected"
                                data-testid={`platform-plan-protected-${plan.id}`}
                                style={PILL_STYLE}
                              />
                            )}
                            {plan.is_default && (
                              <StatusPill tone="info" label="Default" style={PILL_STYLE} />
                            )}
                            {!plan.is_public && (
                              <StatusPill tone="warn" label="Private" style={PILL_STYLE} />
                            )}
                            <span
                              className="inline-flex items-center rounded-full border py-0.5 text-xs font-medium"
                              style={{
                                ...PILL_STYLE,
                                borderColor: 'var(--hugo-fill-border-strong)',
                                color: 'var(--hugo-ink-secondary)',
                              }}
                            >
                              {formatKindLabel(plan.kind)} · {plan.tier}
                            </span>
                          </div>

                          {isPinned && (
                            <code
                              data-testid={`platform-plan-id-readout-${plan.id}`}
                              className="inline-block w-fit rounded border px-2 py-0.5 font-mono text-xs"
                              style={{
                                borderColor: 'var(--hugo-fill-border-strong)',
                                backgroundColor: 'var(--hugo-fill-subtle)',
                                color: 'var(--hugo-ink-primary)',
                              }}
                            >
                              ID: {plan.id}
                            </code>
                          )}

                          {plan.description && (
                            <p
                              className="m-0 text-sm"
                              style={{ color: 'var(--hugo-ink-secondary)' }}
                            >
                              {plan.description}
                            </p>
                          )}
                        </div>

                        <div className="flex flex-wrap items-center gap-2">
                          <span className="mr-2 text-base font-semibold">
                            {formatPrice(plan)}
                          </span>
                          <span
                            className="inline-flex items-center rounded-full border py-0.5 text-xs font-medium"
                            style={{
                              ...PILL_STYLE,
                              borderColor: 'var(--hugo-fill-border)',
                              color: 'var(--hugo-ink-secondary)',
                            }}
                          >
                            {plan.account_count}{' '}
                            {plan.account_count === 1 ? 'account' : 'accounts'}
                          </span>

                          <PermissionGate require={{ obj: 'platform_plan', act: 'write' }}>
                            <Button
                              variant="outline"
                              size="sm"
                              data-testid={`platform-plan-edit-${plan.id}`}
                              style={BTN_ROW_STYLE}
                              disabled={!online || isSaving}
                              onClick={() => openEditModal(plan)}
                            >
                              Edit
                            </Button>
                            <Button
                              variant={isArchived ? 'default' : 'danger'}
                              size="sm"
                              data-testid={`platform-plan-toggle-status-${plan.id}`}
                              style={BTN_ROW_STYLE}
                              disabled={!online || isSaving || Boolean(plan.system_protected)}
                              title={
                                plan.system_protected
                                  ? 'System-protected plans cannot be archived'
                                  : undefined
                              }
                              onClick={() => handleToggleStatus(plan)}
                            >
                              {isArchived ? 'Activate' : 'Archive'}
                            </Button>
                          </PermissionGate>
                        </div>
                      </div>

                      {/* Quotas & Capabilities Grid (clean, non-wrapping layout) */}
                      <div
                        className="grid grid-cols-1 gap-3 border-t pt-3 text-xs sm:grid-cols-2 lg:grid-cols-4"
                        style={{
                          borderColor: 'var(--hugo-fill-border)',
                          color: 'var(--hugo-ink-secondary)',
                        }}
                      >
                        <div className="space-y-0.5">
                          <div style={{ color: 'var(--hugo-ink-muted)' }}>Bots &amp; Seats</div>
                          <div className="font-medium" style={{ color: 'var(--hugo-ink-primary)' }}>
                            {plan.quotas.max_bots} bots · {plan.quotas.max_seats} seats
                          </div>
                        </div>
                        <div className="space-y-0.5">
                          <div style={{ color: 'var(--hugo-ink-muted)' }}>Companions</div>
                          <div className="font-medium" style={{ color: 'var(--hugo-ink-primary)' }}>
                            {plan.quotas.max_companions} total ({plan.quotas.max_always_on}{' '}
                            always-on)
                          </div>
                        </div>
                        <div className="space-y-0.5">
                          <div style={{ color: 'var(--hugo-ink-muted)' }}>Tokens &amp; Spend</div>
                          <div className="font-medium" style={{ color: 'var(--hugo-ink-primary)' }}>
                            {formatTokens(plan.quotas.monthly_token_limit)} / $
                            {plan.quotas.monthly_spend_limit_usd}
                          </div>
                        </div>
                        <div className="space-y-0.5">
                          <div style={{ color: 'var(--hugo-ink-muted)' }}>Storage &amp; Compute</div>
                          <div className="font-medium" style={{ color: 'var(--hugo-ink-primary)' }}>
                            {plan.quotas.storage_gb} GB · {plan.quotas.computer_hours_per_mo}h/mo
                          </div>
                        </div>
                      </div>

                      {/* Cloud Inference & Model Allowlist Footer */}
                      <div
                        className="flex flex-wrap items-center justify-between gap-2 border-t pt-2.5 text-xs"
                        style={{ borderColor: 'var(--hugo-fill-border)' }}
                      >
                        <div className="flex flex-wrap items-center gap-2">
                          <StatusPill
                            tone={plan.quotas.hugo_inference_enabled ? 'ok' : 'idle'}
                            label={
                              plan.quotas.hugo_inference_enabled
                                ? 'HuGo Inference On'
                                : 'HuGo Inference Off'
                            }
                            className="whitespace-nowrap shrink-0"
                            style={PILL_STYLE}
                          />
                          {plan.quotas.hugo_inference_enabled && (
                            <div
                              data-testid={`platform-plan-cloud-models-${plan.id}`}
                              className="flex flex-wrap items-center gap-1.5"
                            >
                              {Array.isArray(plan.quotas.cloud_inference_models) ? (
                                plan.quotas.cloud_inference_models.length === 0 ? (
                                  <span style={{ color: 'var(--hugo-ink-muted)' }}>
                                    No Cloud Inference models assigned
                                  </span>
                                ) : (
                                  plan.quotas.cloud_inference_models.map((mid) => (
                                    <span
                                      key={mid}
                                      className="inline-flex items-center rounded-full border px-2.5 py-0.5 text-xs font-medium whitespace-nowrap shrink-0"
                                      style={{
                                        borderColor: 'var(--hugo-fill-border)',
                                        backgroundColor: 'var(--hugo-fill-subtle)',
                                        color: 'var(--hugo-ink-primary)',
                                      }}
                                      title={`ID: ${mid}`}
                                    >
                                      {bifrostModelNameById.get(mid) ?? mid}
                                    </span>
                                  ))
                                )
                              ) : (
                                <span style={{ color: 'var(--hugo-ink-secondary)' }}>
                                  All Bifrost Router models
                                </span>
                              )}
                            </div>
                          )}
                        </div>
                      </div>

                      {/* CR-035 Per-Member & Aggregate Team Limits Summary */}
                      {(plan.per_member_limits || plan.aggregate_team_limits) && (
                        <div
                          className="flex flex-wrap items-center gap-2 border-t pt-2.5 text-xs"
                          style={{
                            borderColor: 'var(--hugo-fill-border)',
                            color: 'var(--hugo-ink-secondary)',
                          }}
                        >
                          {plan.per_member_limits && (
                            <StatusPill
                              tone={plan.per_member_limits.enabled ? 'info' : 'idle'}
                              label={
                                plan.per_member_limits.enabled
                                  ? `Per-Member Limits: On (${formatTokens(plan.per_member_limits.monthly_tokens_limit)} tok · $${(plan.per_member_limits.monthly_spend_cents_limit / 100).toFixed(0)}/mo)`
                                  : 'Per-Member Limits: Off'
                              }
                              style={PILL_STYLE}
                            />
                          )}
                          {plan.aggregate_team_limits && (
                            <StatusPill
                              tone={plan.aggregate_team_limits.enabled ? 'info' : 'idle'}
                              label={
                                plan.aggregate_team_limits.enabled
                                  ? `Team Limits: On (${formatTokens(plan.aggregate_team_limits.monthly_tokens_limit)} tok · $${(plan.aggregate_team_limits.monthly_spend_cents_limit / 100).toFixed(0)}/mo)`
                                  : 'Team Limits: Off'
                              }
                              style={PILL_STYLE}
                            />
                          )}
                        </div>
                      )}
                    </div>
                  );
                })}
              </div>
            )}
          </CardContent>
        </Card>
      </ScreenState>

      {/* Create / Edit Plan Modal */}
      {modalMode !== 'closed' && canWrite && (
        <div
          role="dialog"
          aria-modal="true"
          aria-labelledby="platform-plan-modal-title"
          data-testid="platform-plan-modal"
          className="fixed inset-0 z-50 flex items-center justify-center p-4"
          style={{ backgroundColor: 'var(--hugo-surface-overlay, rgba(0, 0, 0, 0.55))' }}
          onMouseDown={(e) => {
            if (e.target === e.currentTarget) {
              closeModal();
            }
          }}
        >
          <div
            className="max-h-[90vh] w-full max-w-2xl overflow-y-auto rounded-xl border p-6 shadow-xl"
            style={{
              backgroundColor: 'var(--hugo-surface-elevated)',
              borderColor: 'var(--hugo-fill-border-strong)',
              color: 'var(--hugo-ink-primary)',
            }}
          >
            <div className="mb-4 flex items-start justify-between gap-4">
              <div>
                <h2 id="platform-plan-modal-title" className="m-0 text-lg font-semibold">
                  {modalMode === 'create'
                    ? 'Create Subscription Plan'
                    : `Edit Plan: ${editingPlan?.display_name ?? ''}`}
                </h2>
                <p className="m-0 mt-1 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                  Changes take effect immediately for entitlements and record a tamper-evident audit entry.
                </p>
              </div>
              {modalMode === 'edit' && editingPlan && (
                <code
                  className="rounded border px-2 py-0.5 font-mono text-xs"
                  style={{
                    borderColor: 'var(--hugo-fill-border-strong)',
                    backgroundColor: 'var(--hugo-fill-subtle)',
                  }}
                >
                  ID: {editingPlan.id}
                </code>
              )}
            </div>

            {formError && (
              <div
                role="alert"
                data-testid="platform-plan-form-error"
                className="mb-4 flex items-center gap-2 rounded-md border p-3 text-sm"
                style={{
                  borderColor: 'var(--hugo-status-error)',
                  backgroundColor: 'var(--hugo-status-error-surface)',
                  color: 'var(--hugo-status-error)',
                }}
              >
                <StatusPill tone="error" label="Validation Error" style={PILL_STYLE} />
                <span>{formError}</span>
              </div>
            )}

            <form onSubmit={handleFormSubmit} className="flex flex-col gap-4">
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <label className="flex flex-col gap-1 text-xs font-medium">
                  <span>Display Name *</span>
                  <Input
                    data-testid="platform-plan-input-display-name"
                    value={formState.displayName}
                    onChange={(e) =>
                      setFormState((prev) => ({ ...prev, displayName: e.target.value }))
                    }
                    placeholder="Enterprise"
                    style={INPUT_STYLE}
                    required
                  />
                </label>

                <label className="flex flex-col gap-1 text-xs font-medium">
                  <span>Slug / Code {modalMode === 'create' ? '*' : '(immutable)'}</span>
                  <Input
                    data-testid="platform-plan-input-slug"
                    value={formState.slug}
                    disabled={modalMode === 'edit'}
                    onChange={(e) =>
                      setFormState((prev) => ({ ...prev, slug: e.target.value }))
                    }
                    placeholder="enterprise"
                    style={INPUT_STYLE}
                    required
                  />
                </label>

                <label className="flex flex-col gap-1 text-xs font-medium sm:col-span-2">
                  <span>Description</span>
                  <Input
                    data-testid="platform-plan-input-description"
                    value={formState.description}
                    onChange={(e) =>
                      setFormState((prev) => ({ ...prev, description: e.target.value }))
                    }
                    placeholder="High-volume organization plan with dedicated companion capacity"
                    style={INPUT_STYLE}
                  />
                </label>

                <label className="flex flex-col gap-1 text-xs font-medium">
                  <span>Plan Kind</span>
                  <select
                    data-testid="platform-plan-select-kind"
                    value={formState.kind}
                    onChange={(e) =>
                      setFormState((prev) => ({
                        ...prev,
                        kind: e.target.value as PlatformPlanKind,
                      }))
                    }
                    className="hugo-focus-ring border"
                    style={SELECT_STYLE}
                  >
                    <option value="personal">Personal</option>
                    <option value="org">Organization</option>
                  </select>
                </label>

                <label className="flex flex-col gap-1 text-xs font-medium">
                  <span>Tier Label</span>
                  <Input
                    data-testid="platform-plan-input-tier"
                    value={formState.tier}
                    onChange={(e) =>
                      setFormState((prev) => ({ ...prev, tier: e.target.value }))
                    }
                    placeholder="enterprise"
                    style={INPUT_STYLE}
                  />
                </label>

                <label className="flex flex-col gap-1 text-xs font-medium">
                  <span>Price ({formState.currency || 'USD'})</span>
                  <Input
                    data-testid="platform-plan-input-price"
                    value={formState.priceDollars}
                    onChange={(e) => {
                      const next = e.target.value;
                      setFormState((prev) => ({
                        ...prev,
                        priceDollars: next,
                        ...(prev.billingInterval === 'month' ? { priceMonthlyDollars: next } : {}),
                      }));
                    }}
                    placeholder="29.00"
                    style={INPUT_STYLE}
                  />
                </label>

                <label className="flex flex-col gap-1 text-xs font-medium">
                  <span>Monthly Price ($$/mo {formState.currency || 'USD'})</span>
                  <Input
                    data-testid="platform-plan-input-monthly-price"
                    value={formState.priceMonthlyDollars}
                    onChange={(e) => {
                      const next = e.target.value;
                      setFormState((prev) => ({
                        ...prev,
                        priceMonthlyDollars: next,
                        ...(prev.billingInterval === 'month' ? { priceDollars: next } : {}),
                      }));
                    }}
                    placeholder="29.00"
                    style={INPUT_STYLE}
                  />
                </label>

                <div className="grid grid-cols-2 gap-2">
                  <label className="flex flex-col gap-1 text-xs font-medium">
                    <span>Currency</span>
                    <Input
                      data-testid="platform-plan-input-currency"
                      value={formState.currency}
                      maxLength={3}
                      onChange={(e) =>
                        setFormState((prev) => ({
                          ...prev,
                          currency: e.target.value.toUpperCase(),
                        }))
                      }
                      style={INPUT_STYLE}
                    />
                  </label>
                  <label className="flex flex-col gap-1 text-xs font-medium">
                    <span>Interval</span>
                    <select
                      data-testid="platform-plan-select-interval"
                      value={formState.billingInterval}
                      onChange={(e) => {
                        const nextInterval = e.target.value as PlatformPlanBillingInterval;
                        setFormState((prev) => ({
                          ...prev,
                          billingInterval: nextInterval,
                          priceDollars:
                            nextInterval === 'month' && prev.priceMonthlyDollars.trim() !== ''
                              ? prev.priceMonthlyDollars
                              : prev.priceDollars,
                        }));
                      }}
                      className="hugo-focus-ring border"
                      style={SELECT_STYLE}
                    >
                      <option value="month">Monthly</option>
                      <option value="year">Yearly</option>
                      <option value="custom">Custom</option>
                    </select>
                  </label>
                </div>
              </div>

              <div
                className="border-t pt-3"
                style={{ borderColor: 'var(--hugo-fill-border)' }}
              >
                <h3 className="m-0 mb-2 text-sm font-semibold">Quotas &amp; Capabilities</h3>
                <div className="grid grid-cols-2 gap-3 sm:grid-cols-3">
                  <label className="flex flex-col gap-1 text-xs font-medium">
                    <span>Max Bots</span>
                    <Input
                      data-testid="platform-plan-input-max-bots"
                      value={formState.maxBots}
                      onChange={(e) =>
                        setFormState((prev) => ({ ...prev, maxBots: e.target.value }))
                      }
                      style={INPUT_STYLE}
                    />
                  </label>
                  <label className="flex flex-col gap-1 text-xs font-medium">
                    <span>Max Seats</span>
                    <Input
                      data-testid="platform-plan-input-max-seats"
                      value={formState.maxSeats}
                      onChange={(e) =>
                        setFormState((prev) => ({ ...prev, maxSeats: e.target.value }))
                      }
                      style={INPUT_STYLE}
                    />
                  </label>
                  <label className="flex flex-col gap-1 text-xs font-medium">
                    <span>Max Companions</span>
                    <Input
                      data-testid="platform-plan-input-max-companions"
                      value={formState.maxCompanions}
                      onChange={(e) =>
                        setFormState((prev) => ({ ...prev, maxCompanions: e.target.value }))
                      }
                      style={INPUT_STYLE}
                    />
                  </label>
                  <label className="flex flex-col gap-1 text-xs font-medium">
                    <span>Max Always-On</span>
                    <Input
                      data-testid="platform-plan-input-max-always-on"
                      value={formState.maxAlwaysOn}
                      onChange={(e) =>
                        setFormState((prev) => ({ ...prev, maxAlwaysOn: e.target.value }))
                      }
                      style={INPUT_STYLE}
                    />
                  </label>
                  <label className="flex flex-col gap-1 text-xs font-medium">
                    <span>Computer Hours / Mo</span>
                    <Input
                      data-testid="platform-plan-input-computer-hours"
                      value={formState.computerHoursPerMo}
                      onChange={(e) =>
                        setFormState((prev) => ({
                          ...prev,
                          computerHoursPerMo: e.target.value,
                        }))
                      }
                      style={INPUT_STYLE}
                    />
                  </label>
                  <label className="flex flex-col gap-1 text-xs font-medium">
                    <span>Max Routines / Bot</span>
                    <Input
                      data-testid="platform-plan-input-max-routines"
                      value={formState.maxRoutinesPerBot}
                      onChange={(e) =>
                        setFormState((prev) => ({
                          ...prev,
                          maxRoutinesPerBot: e.target.value,
                        }))
                      }
                      style={INPUT_STYLE}
                    />
                  </label>
                  <label className="flex flex-col gap-1 text-xs font-medium">
                    <span>Monthly Token Limit</span>
                    <Input
                      data-testid="platform-plan-input-monthly-tokens"
                      value={formState.monthlyTokenLimit}
                      onChange={(e) =>
                        setFormState((prev) => ({
                          ...prev,
                          monthlyTokenLimit: e.target.value,
                        }))
                      }
                      style={INPUT_STYLE}
                    />
                  </label>
                  <label className="flex flex-col gap-1 text-xs font-medium">
                    <span>Monthly Spend Cap (USD)</span>
                    <Input
                      data-testid="platform-plan-input-monthly-spend"
                      value={formState.monthlySpendLimitUsd}
                      onChange={(e) =>
                        setFormState((prev) => ({
                          ...prev,
                          monthlySpendLimitUsd: e.target.value,
                        }))
                      }
                      style={INPUT_STYLE}
                    />
                  </label>
                  <label className="flex flex-col gap-1 text-xs font-medium">
                    <span>Inference Credit (USD)</span>
                    <Input
                      data-testid="platform-plan-input-inference-credit"
                      value={formState.inferenceCreditUsd}
                      onChange={(e) =>
                        setFormState((prev) => ({
                          ...prev,
                          inferenceCreditUsd: e.target.value,
                        }))
                      }
                      style={INPUT_STYLE}
                    />
                  </label>
                  <label className="flex flex-col gap-1 text-xs font-medium">
                    <span>Storage (GB)</span>
                    <Input
                      data-testid="platform-plan-input-storage-gb"
                      value={formState.storageGb}
                      onChange={(e) =>
                        setFormState((prev) => ({ ...prev, storageGb: e.target.value }))
                      }
                      style={INPUT_STYLE}
                    />
                  </label>
                </div>

                <div className="mt-3 flex flex-wrap gap-6 text-xs">
                  <fieldset className="m-0 border-0 p-0">
                    <legend className="mb-1 font-medium">Allowed Companion Sizes</legend>
                    <div className="flex gap-3">
                      {ALL_SIZES.map((sz) => (
                        <label key={sz} className="inline-flex items-center gap-1.5">
                          <input
                            type="checkbox"
                            checked={formState.allowedSizes.includes(sz)}
                            onChange={() => toggleSize(sz)}
                          />
                          <span className="capitalize">{sz}</span>
                        </label>
                      ))}
                    </div>
                  </fieldset>

                  <fieldset className="m-0 border-0 p-0">
                    <legend className="mb-1 font-medium">Allowed Providers</legend>
                    <div className="flex gap-3">
                      {ALL_PROVIDERS.map((prov) => (
                        <label key={prov} className="inline-flex items-center gap-1.5">
                          <input
                            type="checkbox"
                            checked={formState.allowedProviders.includes(prov)}
                            onChange={() => toggleProvider(prov)}
                          />
                          <span>{prov}</span>
                        </label>
                      ))}
                    </div>
                  </fieldset>
                </div>
              </div>

              {/* CR-035 Configurable Per-Member & Aggregate Team Limits */}
              <div
                className="space-y-4 border-t pt-3"
                style={{ borderColor: 'var(--hugo-fill-border)' }}
              >
                <div className="space-y-2">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <h3 className="m-0 text-sm font-semibold">Per-Member Limits</h3>
                    <label className="inline-flex items-center gap-2 text-xs font-medium">
                      <input
                        type="checkbox"
                        data-testid="platform-plan-per-member-enabled"
                        checked={formState.perMemberEnabled}
                        onChange={(e) =>
                          setFormState((prev) => ({
                            ...prev,
                            perMemberEnabled: e.target.checked,
                          }))
                        }
                      />
                      <span>Enable Per-Member Limits</span>
                    </label>
                  </div>
                  <div className="grid grid-cols-2 gap-3 sm:grid-cols-3">
                    <label className="flex flex-col gap-1 text-xs font-medium">
                      <span>Tokens / Member / Mo</span>
                      <Input
                        data-testid="platform-plan-per-member-tokens"
                        disabled={!formState.perMemberEnabled}
                        value={formState.perMemberMonthlyTokens}
                        onChange={(e) =>
                          setFormState((prev) => ({
                            ...prev,
                            perMemberMonthlyTokens: e.target.value,
                          }))
                        }
                        style={INPUT_STYLE}
                      />
                    </label>
                    <label className="flex flex-col gap-1 text-xs font-medium">
                      <span>Max Bots / Member</span>
                      <Input
                        data-testid="platform-plan-per-member-bots"
                        disabled={!formState.perMemberEnabled}
                        value={formState.perMemberMaxBots}
                        onChange={(e) =>
                          setFormState((prev) => ({
                            ...prev,
                            perMemberMaxBots: e.target.value,
                          }))
                        }
                        style={INPUT_STYLE}
                      />
                    </label>
                    <label className="flex flex-col gap-1 text-xs font-medium">
                      <span>Max Companions / Member</span>
                      <Input
                        data-testid="platform-plan-per-member-companions"
                        disabled={!formState.perMemberEnabled}
                        value={formState.perMemberMaxCompanions}
                        onChange={(e) =>
                          setFormState((prev) => ({
                            ...prev,
                            perMemberMaxCompanions: e.target.value,
                          }))
                        }
                        style={INPUT_STYLE}
                      />
                    </label>
                    <label className="flex flex-col gap-1 text-xs font-medium">
                      <span>Runs / Member / Mo</span>
                      <Input
                        data-testid="platform-plan-per-member-runs"
                        disabled={!formState.perMemberEnabled}
                        value={formState.perMemberMonthlyRuns}
                        onChange={(e) =>
                          setFormState((prev) => ({
                            ...prev,
                            perMemberMonthlyRuns: e.target.value,
                          }))
                        }
                        style={INPUT_STYLE}
                      />
                    </label>
                    <label className="flex flex-col gap-1 text-xs font-medium">
                      <span>Spend Cap / Member (USD)</span>
                      <Input
                        data-testid="platform-plan-per-member-spend"
                        disabled={!formState.perMemberEnabled}
                        value={formState.perMemberMonthlySpendUsd}
                        onChange={(e) =>
                          setFormState((prev) => ({
                            ...prev,
                            perMemberMonthlySpendUsd: e.target.value,
                          }))
                        }
                        style={INPUT_STYLE}
                      />
                    </label>
                  </div>
                </div>

                <div className="space-y-2 border-t pt-3" style={{ borderColor: 'var(--hugo-fill-border)' }}>
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <h3 className="m-0 text-sm font-semibold">Aggregate Team Limits</h3>
                    <label className="inline-flex items-center gap-2 text-xs font-medium">
                      <input
                        type="checkbox"
                        data-testid="platform-plan-team-limits-enabled"
                        checked={formState.teamLimitsEnabled}
                        onChange={(e) =>
                          setFormState((prev) => ({
                            ...prev,
                            teamLimitsEnabled: e.target.checked,
                          }))
                        }
                      />
                      <span>Enable Aggregate Team Limits</span>
                    </label>
                  </div>
                  <div className="grid grid-cols-2 gap-3 sm:grid-cols-3">
                    <label className="flex flex-col gap-1 text-xs font-medium">
                      <span>Team Monthly Tokens</span>
                      <Input
                        data-testid="platform-plan-team-tokens"
                        disabled={!formState.teamLimitsEnabled}
                        value={formState.teamMonthlyTokens}
                        onChange={(e) =>
                          setFormState((prev) => ({
                            ...prev,
                            teamMonthlyTokens: e.target.value,
                          }))
                        }
                        style={INPUT_STYLE}
                      />
                    </label>
                    <label className="flex flex-col gap-1 text-xs font-medium">
                      <span>Team Max Seats</span>
                      <Input
                        data-testid="platform-plan-team-seats"
                        disabled={!formState.teamLimitsEnabled}
                        value={formState.teamMaxSeats}
                        onChange={(e) =>
                          setFormState((prev) => ({
                            ...prev,
                            teamMaxSeats: e.target.value,
                          }))
                        }
                        style={INPUT_STYLE}
                      />
                    </label>
                    <label className="flex flex-col gap-1 text-xs font-medium">
                      <span>Team Max Bots</span>
                      <Input
                        data-testid="platform-plan-team-bots"
                        disabled={!formState.teamLimitsEnabled}
                        value={formState.teamMaxBots}
                        onChange={(e) =>
                          setFormState((prev) => ({
                            ...prev,
                            teamMaxBots: e.target.value,
                          }))
                        }
                        style={INPUT_STYLE}
                      />
                    </label>
                    <label className="flex flex-col gap-1 text-xs font-medium">
                      <span>Team Max Companions</span>
                      <Input
                        data-testid="platform-plan-team-companions"
                        disabled={!formState.teamLimitsEnabled}
                        value={formState.teamMaxCompanions}
                        onChange={(e) =>
                          setFormState((prev) => ({
                            ...prev,
                            teamMaxCompanions: e.target.value,
                          }))
                        }
                        style={INPUT_STYLE}
                      />
                    </label>
                    <label className="flex flex-col gap-1 text-xs font-medium">
                      <span>Max Concurrent Runs</span>
                      <Input
                        data-testid="platform-plan-team-concurrent-runs"
                        disabled={!formState.teamLimitsEnabled}
                        value={formState.teamMaxConcurrentRuns}
                        onChange={(e) =>
                          setFormState((prev) => ({
                            ...prev,
                            teamMaxConcurrentRuns: e.target.value,
                          }))
                        }
                        style={INPUT_STYLE}
                      />
                    </label>
                    <label className="flex flex-col gap-1 text-xs font-medium">
                      <span>Team Monthly Spend (USD)</span>
                      <Input
                        data-testid="platform-plan-team-spend"
                        disabled={!formState.teamLimitsEnabled}
                        value={formState.teamMonthlySpendUsd}
                        onChange={(e) =>
                          setFormState((prev) => ({
                            ...prev,
                            teamMonthlySpendUsd: e.target.value,
                          }))
                        }
                        style={INPUT_STYLE}
                      />
                    </label>
                  </div>
                </div>
              </div>

              <div
                className="flex flex-wrap items-center gap-5 border-t pt-3 text-xs"
                style={{ borderColor: 'var(--hugo-fill-border)' }}
              >
                <label className="inline-flex items-center gap-2 font-medium">
                  <input
                    type="checkbox"
                    data-testid="platform-plan-checkbox-inference"
                    checked={formState.hugoInferenceEnabled}
                    onChange={(e) =>
                      setFormState((prev) => ({
                        ...prev,
                        hugoInferenceEnabled: e.target.checked,
                      }))
                    }
                  />
                  <span>HuGo Inference Enabled</span>
                </label>

                <label className="inline-flex items-center gap-2 font-medium">
                  <input
                    type="checkbox"
                    data-testid="platform-plan-checkbox-default"
                    disabled={formState.status === 'archived'}
                    checked={formState.status === 'archived' ? false : formState.isDefault}
                    onChange={(e) =>
                      setFormState((prev) => ({ ...prev, isDefault: e.target.checked }))
                    }
                  />
                  <span>Default plan for {formatKindLabel(formState.kind)} accounts</span>
                </label>

                <label className="inline-flex items-center gap-2 font-medium">
                  <input
                    type="checkbox"
                    data-testid="platform-plan-checkbox-public"
                    checked={formState.isPublic}
                    onChange={(e) =>
                      setFormState((prev) => ({ ...prev, isPublic: e.target.checked }))
                    }
                  />
                  <span>Publicly selectable</span>
                </label>

                <label className="flex items-center gap-2 font-medium">
                  <span>Status:</span>
                  <select
                    data-testid="platform-plan-select-status"
                    value={formState.status}
                    onChange={(e) => {
                      const nextStatus = e.target.value as PlatformPlanStatus;
                      setFormState((prev) => ({
                        ...prev,
                        status: nextStatus,
                        isDefault: nextStatus === 'archived' ? false : prev.isDefault,
                      }));
                    }}
                    className="hugo-focus-ring border"
                    style={SELECT_STYLE}
                  >
                    <option value="active">Active</option>
                    <option value="archived">Archived</option>
                  </select>
                </label>
              </div>

              {formState.hugoInferenceEnabled && (
                <fieldset
                  data-testid="platform-plan-models-picker"
                  className="space-y-2 rounded-lg border p-3 text-xs"
                  style={{ borderColor: 'var(--hugo-fill-border)' }}
                >
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div>
                      <legend className="font-semibold">
                        Cloud Inference Models for this Plan ({formState.cloudInferenceModels.length}{' '}
                        selected)
                      </legend>
                      <p className="m-0 mt-0.5" style={{ color: 'var(--hugo-ink-secondary)' }}>
                        Layer 2 governance: choose which Cloud Bifrost Router models organizations
                        on this plan can enable. Select none to grant zero Cloud Inference models.
                      </p>
                    </div>
                    {enabledBifrostModels.length > 0 && (
                      <div className="flex items-center gap-1.5">
                        <Button
                          type="button"
                          size="sm"
                          variant="outline"
                          data-testid="platform-plan-models-select-all"
                          onClick={() =>
                            setFormState((prev) => ({
                              ...prev,
                              cloudInferenceModelsConfigured: true,
                              cloudInferenceModels: [...enabledBifrostModelIds],
                            }))
                          }
                        >
                          Select all
                        </Button>
                        <Button
                          type="button"
                          size="sm"
                          variant="outline"
                          data-testid="platform-plan-models-clear-all"
                          onClick={() =>
                            setFormState((prev) => ({
                              ...prev,
                              cloudInferenceModelsConfigured: true,
                              cloudInferenceModels: [],
                            }))
                          }
                        >
                          Clear all
                        </Button>
                      </div>
                    )}
                  </div>

                  {pickerModels.length === 0 ? (
                    <p className="m-0" style={{ color: 'var(--hugo-ink-secondary)' }}>
                      No enabled Cloud Bifrost Router models found. Enable models under Bifrost
                      Manager first.
                    </p>
                  ) : (
                    <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                      {pickerModels.map((m) => {
                        const checked = formState.cloudInferenceModels.includes(m.model_id);
                        return (
                          <label
                            key={m.model_id}
                            className="flex cursor-pointer items-center justify-between gap-2 rounded border px-2.5 py-1.5"
                            style={{ borderColor: 'var(--hugo-fill-border)' }}
                          >
                            <span className="flex items-center gap-2">
                              <input
                                type="checkbox"
                                data-testid={`platform-plan-model-toggle-${m.model_id}`}
                                checked={checked}
                                onChange={() => toggleCloudInferenceModel(m.model_id)}
                              />
                              <span className="font-medium">{m.display_name}</span>
                              {m.disabledInRouter && (
                                <span
                                  className="rounded px-1.5 py-0.5 text-[10px] font-medium"
                                  style={{
                                    background: 'var(--hugo-fill-surface-alt)',
                                    color: 'var(--hugo-ink-muted)',
                                  }}
                                >
                                  Disabled on Bifrost
                                </span>
                              )}
                            </span>
                            <span
                              className="font-mono text-[11px]"
                              style={{ color: 'var(--hugo-ink-muted)' }}
                            >
                              {m.provider}
                            </span>
                          </label>
                        );
                      })}
                    </div>
                  )}
                </fieldset>
              )}

              <label className="flex flex-col gap-1 text-xs font-medium">
                <span>Audit Reason (optional)</span>
                <Input
                  data-testid="platform-plan-input-reason"
                  value={formState.reason}
                  onChange={(e) =>
                    setFormState((prev) => ({ ...prev, reason: e.target.value }))
                  }
                  placeholder="Describe why this plan is being created or updated"
                  style={INPUT_STYLE}
                />
              </label>

              <div className="mt-2 flex justify-end gap-2">
                <Button
                  type="button"
                  variant="outline"
                  data-testid="platform-plan-form-cancel"
                  style={BTN_STANDARD_STYLE}
                  disabled={isModalSaving}
                  onClick={closeModal}
                >
                  Cancel
                </Button>
                <Button
                  type="submit"
                  variant="primary"
                  data-testid="platform-plan-form-submit"
                  style={BTN_STANDARD_STYLE}
                  disabled={isModalSaving || !online}
                >
                  {isModalSaving
                    ? 'Saving…'
                    : modalMode === 'create'
                      ? 'Create Plan'
                      : 'Save Changes'}
                </Button>
              </div>
            </form>
          </div>
        </div>
      )}
    </section>
  );
}
