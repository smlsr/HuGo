import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent } from 'react';
import { useQueryClient } from '@tanstack/react-query';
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
  Switch,
  TabsList,
  TabsPanel,
  TabsRoot,
  TabsTab,
  type ScreenLifecycleState,
  type StatusTone,
} from '../../components/ui';
import { PermissionGate, useOnlineStatus, usePermissions } from '../../app/auth';
import {
  VersionConflictError,
  modelProfilesKeys,
  useAccountModelPolicyQuery,
  useCreateModelProfileMutation,
  useDeleteModelProfileMutation,
  useDeletePolicyOverrideMutation,
  useEffectiveModelPolicyQuery,
  useModelProfilesQuery,
  usePutAccountModelPolicyMutation,
  useSelectableModelCatalogQuery,
  useTestModelProfileMutation,
  useUpdateModelProfileMutation,
  type AccountModelPolicy,
  type AccountModelPolicyBundle,
  type ModelCostTier,
  type ModelGovernanceLiveEvent,
  type ModelLockMode,
  type ModelProfile,
  type ModelProfileScope,
  type ModelReasoningEffort,
  type ModelRoutingMode,
  type SelectDecision,
} from './queries';

const DEFAULT_FALLBACK_MODEL = 'cloud:anthropic/claude-sonnet-4-5';
const REASONING_EFFORTS: readonly ModelReasoningEffort[] = [
  'auto',
  'none',
  'low',
  'medium',
  'high',
  'max',
] as const;
const COST_TIERS: readonly ModelCostTier[] = [
  'economy',
  'standard',
  'flagship',
  'unlimited',
] as const;

function lockModeDisplay(mode: ModelLockMode): { tone: StatusTone; label: string } {
  switch (mode) {
    case 'unrestricted':
      return { tone: 'ok', label: 'Unrestricted' };
    case 'curated':
      return { tone: 'info', label: 'Curated Allowlist' };
    case 'profile_locked':
      return { tone: 'warn', label: 'Locked to Org Profile' };
    case 'cloud_auto_only':
      return { tone: 'warn', label: 'Cloud Auto Only' };
    default: {
      const _exhaustive: never = mode;
      return _exhaustive;
    }
  }
}

function scopeDisplay(scope: ModelProfileScope): { tone: StatusTone; label: string } {
  switch (scope) {
    case 'user':
      return { tone: 'idle', label: 'User scope' };
    case 'bot':
      return { tone: 'info', label: 'Bot scope' };
    case 'account':
      return { tone: 'warn', label: 'Account scope' };
    default: {
      const _exhaustive: never = scope;
      return _exhaustive;
    }
  }
}

function decisionSourceLabel(source: SelectDecision['decision_source']): string {
  switch (source) {
    case 'direct':
      return 'Direct';
    case 'router_fast':
      return 'Fast Router';
    case 'fallback_heuristic':
      return 'Fallback Heuristic';
    default: {
      const _exhaustive: never = source;
      return _exhaustive;
    }
  }
}

function isValidCloudModelRef(ref: string): boolean {
  return /^cloud:[^/\s]+\/\S+$/.test(ref);
}

function resolveCompatibleAllowedModes(
  lockMode: ModelLockMode,
  existingPolicy?: AccountModelPolicy,
): ModelRoutingMode[] {
  const existing = existingPolicy?.allowed_modes;
  switch (lockMode) {
    case 'cloud_auto_only':
      return ['cloud'];
    case 'profile_locked':
      if (
        existingPolicy?.lock_mode === 'profile_locked' &&
        existing &&
        existing.length > 0 &&
        existing.includes('profile')
      ) {
        return [...existing];
      }
      return ['profile'];
    case 'curated':
    case 'unrestricted':
      if (
        existing &&
        existing.length > 0 &&
        (existingPolicy?.lock_mode === 'curated' ||
          existingPolicy?.lock_mode === 'unrestricted')
      ) {
        return [...existing];
      }
      return ['cloud', 'profile', 'manual'];
    default: {
      const _exhaustive: never = lockMode;
      return _exhaustive;
    }
  }
}

function findPolicyForScope(
  bundle: AccountModelPolicyBundle | undefined,
  botId: string,
  roleName: string,
): AccountModelPolicy | undefined {
  if (!bundle) {
    return undefined;
  }
  const cleanBot = botId.trim();
  const cleanRole = roleName.trim().toLowerCase();
  if (!cleanBot && !cleanRole) {
    return bundle.default_policy ?? undefined;
  }
  return (bundle.items ?? []).find(
    (item) =>
      (Boolean(item.bot_id) || Boolean(item.role_name)) &&
      (item.bot_id ?? '') === cleanBot &&
      (item.role_name ?? '').toLowerCase() === cleanRole,
  );
}

function upsertPolicyInBundle(
  prev: AccountModelPolicyBundle | undefined,
  saved: AccountModelPolicy,
): AccountModelPolicyBundle {
  const prevItems = prev?.items ?? [];
  const matchesSavedScope = (item: AccountModelPolicy) =>
    item.id === saved.id ||
    ((item.bot_id ?? '') === (saved.bot_id ?? '') &&
      (item.role_name ?? '').toLowerCase() === (saved.role_name ?? '').toLowerCase());
  const nextItems = prevItems.some(matchesSavedScope)
    ? prevItems.map((item) => (matchesSavedScope(item) ? saved : item))
    : [...prevItems, saved];
  const isSavedDefault = !saved.bot_id && !saved.role_name;
  return {
    default_policy: isSavedDefault ? saved : prev?.default_policy,
    items: nextItems,
  };
}

export interface ModelProfilesScreenProps {
  /** Select initial active tab (`profiles` for `/models/profiles`, `governance` for `/portal/model-governance`). */
  initialTab?: 'profiles' | 'governance';
  /** Optional live AsyncAPI subscription for `model.profile.changed` / `model.policy.changed`. */
  subscribeToEvents?: (listener: (event: ModelGovernanceLiveEvent) => void) => () => void;
}

/**
 * S38 — Model Profiles & Governance (`/models/profiles` & `/portal/model-governance`).
 * Natural-language model profile editor with dry-run simulator (`:test`),
 * version-conflict safety, and enterprise model governance lock modes.
 */
export function ModelProfilesScreen({
  initialTab = 'profiles',
  subscribeToEvents,
}: ModelProfilesScreenProps = {}) {
  const online = useOnlineStatus();
  const queryClient = useQueryClient();
  const { permissionsLoaded, hasPermission } = usePermissions();

  const canReadProfiles = hasPermission('model_profile', 'read');
  const canWriteProfiles = hasPermission('model_profile', 'write');
  const canAdminProfiles = hasPermission('model_profile', 'admin');
  const canReadPolicy = hasPermission('model_policy', 'read');
  const canAdminPolicy = hasPermission('model_policy', 'admin');
  const canViewScreen = canReadProfiles || canReadPolicy;

  const [activeTab, setActiveTab] = useState<'profiles' | 'governance'>(initialTab);
  const [selectedProfileId, setSelectedProfileId] = useState<string | null>(null);
  const [isCreatingNew, setIsCreatingNew] = useState<boolean>(false);

  // Profile editor state
  const [scopeDraft, setScopeDraft] = useState<ModelProfileScope>('user');
  const [slugDraft, setSlugDraft] = useState<string>('');
  const [nameDraft, setNameDraft] = useState<string>('');
  const [descriptionDraft, setDescriptionDraft] = useState<string>('');
  const [instructionsDraft, setInstructionsDraft] = useState<string>('');
  const [fallbackDraft, setFallbackDraft] = useState<string>(DEFAULT_FALLBACK_MODEL);
  const [effortDraft, setEffortDraft] = useState<ModelReasoningEffort>('auto');
  const [botIdDraft, setBotIdDraft] = useState<string>('');
  const [isDefaultDraft, setIsDefaultDraft] = useState<boolean>(false);
  const [lockedByOrgDraft, setLockedByOrgDraft] = useState<boolean>(false);

  // Dry-run simulator state
  const [samplePrompt, setSamplePrompt] = useState<string>(
    'Refactor the multi-tenant authz middleware and verify edge cases.',
  );
  const [testResult, setTestResult] = useState<SelectDecision | null>(null);

  // Governance policy editor state
  const [lockModeDraft, setLockModeDraft] = useState<ModelLockMode>('unrestricted');
  const [lockedProfileIdDraft, setLockedProfileIdDraft] = useState<string>('');
  const [allowLocalDraft, setAllowLocalDraft] = useState<boolean>(true);
  const [allowCustomTextDraft, setAllowCustomTextDraft] = useState<boolean>(true);
  const [maxEffortDraft, setMaxEffortDraft] = useState<ModelReasoningEffort>('max');
  const [maxCostTierDraft, setMaxCostTierDraft] = useState<ModelCostTier>('unlimited');
  const [defaultCloudModelDraft, setDefaultCloudModelDraft] = useState<string>('');
  const [allowedCloudModelsDraft, setAllowedCloudModelsDraft] = useState<string>('');
  const [overrideBotIdDraft, setOverrideBotIdDraft] = useState<string>('');
  const [overrideRoleDraft, setOverrideRoleDraft] = useState<string>('');
  const [policyDraftDirty, setPolicyDraftDirty] = useState<boolean>(false);
  const [frozenPolicyBundle, setFrozenPolicyBundle] = useState<AccountModelPolicyBundle | null>(
    null,
  );
  const hydratedPolicyKeyRef = useRef<string | null>(null);

  const [notice, setNotice] = useState<string | null>(null);
  const [conflictMessage, setConflictMessage] = useState<string | null>(null);

  const profilesQuery = useModelProfilesQuery(undefined, permissionsLoaded && canReadProfiles);
  const catalogQuery = useSelectableModelCatalogQuery(permissionsLoaded && canReadProfiles);
  const policyBundleQuery = useAccountModelPolicyQuery(permissionsLoaded && canReadPolicy);
  const effectivePolicyQuery = useEffectiveModelPolicyQuery(permissionsLoaded && canReadPolicy);

  const createProfileMutation = useCreateModelProfileMutation();
  const updateProfileMutation = useUpdateModelProfileMutation();
  const deleteProfileMutation = useDeleteModelProfileMutation();
  const testProfileMutation = useTestModelProfileMutation();
  const putPolicyMutation = usePutAccountModelPolicyMutation();
  const deleteOverrideMutation = useDeletePolicyOverrideMutation();

  const profiles = profilesQuery.data?.items ?? [];
  const catalogItems = catalogQuery.data?.items ?? [];
  const policyOverrides = useMemo(
    () =>
      (policyBundleQuery.data?.items ?? []).filter(
        (item) => Boolean(item.bot_id) || Boolean(item.role_name),
      ),
    [policyBundleQuery.data],
  );
  const effectivePolicy = effectivePolicyQuery.data ?? catalogQuery.data?.effective_policy;

  const lockableProfiles = useMemo(() => {
    const scopedBotId = overrideBotIdDraft.trim();
    return profiles.filter(
      (p) =>
        p.scope === 'account' ||
        (p.scope === 'bot' && scopedBotId !== '' && p.bot_id === scopedBotId),
    );
  }, [profiles, overrideBotIdDraft]);

  const selectedProfile: ModelProfile | null = useMemo(() => {
    if (isCreatingNew) {
      return null;
    }
    if (selectedProfileId) {
      return profiles.find((p) => p.id === selectedProfileId) ?? profiles[0] ?? null;
    }
    return profiles[0] ?? null;
  }, [isCreatingNew, profiles, selectedProfileId]);

  useEffect(() => {
    if (!selectedProfile || isCreatingNew) {
      return;
    }
    setScopeDraft(selectedProfile.scope);
    setSlugDraft(selectedProfile.slug);
    setNameDraft(selectedProfile.name);
    setDescriptionDraft(selectedProfile.description ?? '');
    setInstructionsDraft(selectedProfile.instructions);
    setFallbackDraft(selectedProfile.fallback_model_ref);
    setEffortDraft(selectedProfile.default_reasoning_effort);
    setBotIdDraft(selectedProfile.bot_id ?? '');
    setIsDefaultDraft(selectedProfile.is_default);
    setLockedByOrgDraft(selectedProfile.locked_by_org);
  }, [selectedProfile, isCreatingNew]);

  const cleanOverrideBotId = overrideBotIdDraft.trim();
  const cleanOverrideRole = overrideRoleDraft.trim();
  const isDefaultPolicyScope = !cleanOverrideBotId && !cleanOverrideRole;

  const targetExisting: AccountModelPolicy | undefined = useMemo(
    () => findPolicyForScope(policyBundleQuery.data, cleanOverrideBotId, cleanOverrideRole),
    [policyBundleQuery.data, cleanOverrideBotId, cleanOverrideRole],
  );

  const targetPolicyScopeKey = `${cleanOverrideBotId}::${cleanOverrideRole.toLowerCase()}`;
  const targetPolicyHydrationKey = targetExisting
    ? `${targetPolicyScopeKey}::${targetExisting.id}@${targetExisting.version}:${targetExisting.updated_at}`
    : `${targetPolicyScopeKey}::new`;

  const applyPolicyDraft = useCallback((policy: AccountModelPolicy | undefined) => {
    if (!policy) {
      setLockModeDraft('unrestricted');
      setLockedProfileIdDraft('');
      setAllowLocalDraft(true);
      setAllowCustomTextDraft(true);
      setMaxEffortDraft('max');
      setMaxCostTierDraft('unlimited');
      setDefaultCloudModelDraft('');
      setAllowedCloudModelsDraft('');
      return;
    }
    setLockModeDraft(policy.lock_mode);
    setLockedProfileIdDraft(policy.locked_profile_id ?? '');
    setAllowLocalDraft(policy.allow_local_byok);
    setAllowCustomTextDraft(policy.allow_custom_profile_text);
    setMaxEffortDraft(policy.max_reasoning_effort);
    setMaxCostTierDraft(policy.max_cost_tier);
    setDefaultCloudModelDraft(policy.default_cloud_model ?? '');
    setAllowedCloudModelsDraft((policy.allowed_cloud_models ?? []).join(', '));
  }, []);

  const markPolicyDraftDirty = useCallback(() => {
    if (!policyDraftDirty && policyBundleQuery.data) {
      setFrozenPolicyBundle(policyBundleQuery.data);
    }
    setPolicyDraftDirty(true);
  }, [policyDraftDirty, policyBundleQuery.data]);

  useEffect(() => {
    if (!policyBundleQuery.data || policyDraftDirty) {
      return;
    }
    setFrozenPolicyBundle(policyBundleQuery.data);
    if (hydratedPolicyKeyRef.current === targetPolicyHydrationKey) {
      return;
    }
    hydratedPolicyKeyRef.current = targetPolicyHydrationKey;
    applyPolicyDraft(targetExisting);
  }, [
    policyBundleQuery.data,
    policyDraftDirty,
    targetExisting,
    targetPolicyHydrationKey,
    applyPolicyDraft,
  ]);

  const baselinePolicyBundle: AccountModelPolicyBundle | undefined = policyDraftDirty
    ? (frozenPolicyBundle ?? undefined)
    : (policyBundleQuery.data ?? frozenPolicyBundle ?? undefined);
  const effectiveBasePolicy: AccountModelPolicy | undefined = useMemo(
    () => findPolicyForScope(baselinePolicyBundle, cleanOverrideBotId, cleanOverrideRole),
    [baselinePolicyBundle, cleanOverrideBotId, cleanOverrideRole],
  );
  const expectedPolicyVersion: number | undefined = baselinePolicyBundle
    ? (effectiveBasePolicy?.version ?? 0)
    : undefined;

  const resolvedActiveTab: 'profiles' | 'governance' = useMemo(() => {
    if (activeTab === 'profiles' && !canReadProfiles && canReadPolicy) {
      return 'governance';
    }
    if (activeTab === 'governance' && !canReadPolicy && canReadProfiles) {
      return 'profiles';
    }
    return activeTab;
  }, [activeTab, canReadProfiles, canReadPolicy]);

  useEffect(() => {
    if (!permissionsLoaded) {
      return;
    }
    if (activeTab !== resolvedActiveTab) {
      setActiveTab(resolvedActiveTab);
    }
  }, [permissionsLoaded, activeTab, resolvedActiveTab]);

  useEffect(() => {
    if (!subscribeToEvents) {
      return undefined;
    }
    return subscribeToEvents(() => {
      void queryClient.invalidateQueries({ queryKey: modelProfilesKeys.all });
    });
  }, [subscribeToEvents, queryClient]);

  if (!permissionsLoaded) {
    return (
      <section data-testid="screen-model-profiles" className="space-y-4">
        <ScreenState state="loading" />
      </section>
    );
  }

  if (!canViewScreen) {
    return (
      <section data-testid="screen-model-profiles" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="You do not have permission to view model profiles or model governance."
          />
        </div>
      </section>
    );
  }

  const primaryHasData =
    resolvedActiveTab === 'profiles'
      ? profilesQuery.data !== undefined
      : policyBundleQuery.data !== undefined;
  const primaryLoading =
    resolvedActiveTab === 'profiles'
      ? canReadProfiles && profilesQuery.isPending
      : canReadPolicy && policyBundleQuery.isPending;
  const primaryError =
    resolvedActiveTab === 'profiles' ? profilesQuery.isError : policyBundleQuery.isError;
  const primaryErrorObj =
    resolvedActiveTab === 'profiles' ? profilesQuery.error : policyBundleQuery.error;

  let lifecycle: ScreenLifecycleState = 'ready';
  if (!online && !primaryHasData) {
    lifecycle = 'offline';
  } else if (primaryLoading) {
    lifecycle = 'loading';
  } else if (!online) {
    lifecycle = 'offline';
  } else if (primaryError) {
    lifecycle = 'error';
  } else if (
    resolvedActiveTab === 'profiles' &&
    profiles.length === 0 &&
    !isCreatingNew
  ) {
    lifecycle = 'empty';
  }

  const orgLocksCustomProfiles =
    !canAdminPolicy &&
    effectivePolicy !== undefined &&
    (!effectivePolicy.allow_custom_profile_text ||
      effectivePolicy.lock_mode === 'profile_locked' ||
      effectivePolicy.lock_mode === 'cloud_auto_only');

  const canEditSelectedProfile =
    canWriteProfiles &&
    !orgLocksCustomProfiles &&
    (!selectedProfile ||
      selectedProfile.scope !== 'account' ||
      canAdminProfiles) &&
    (!selectedProfile?.locked_by_org || canAdminProfiles);

  const startNewProfile = () => {
    setIsCreatingNew(true);
    setSelectedProfileId(null);
    setScopeDraft('user');
    setSlugDraft('');
    setNameDraft('');
    setDescriptionDraft('');
    setInstructionsDraft('');
    setFallbackDraft(catalogItems[0]?.model_ref ?? DEFAULT_FALLBACK_MODEL);
    setEffortDraft('auto');
    setBotIdDraft('');
    setIsDefaultDraft(false);
    setLockedByOrgDraft(false);
    setTestResult(null);
    setConflictMessage(null);
    setNotice(null);
  };

  const handleSaveProfile = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    setNotice(null);
    setConflictMessage(null);

    const slug = slugDraft.trim();
    const name = nameDraft.trim();
    const instructions = instructionsDraft.trim();
    const fallbackRef = fallbackDraft.trim() || DEFAULT_FALLBACK_MODEL;

    if (!slug || !name || !instructions) {
      setNotice('Slug, name, and routing instructions are required.');
      return;
    }

    try {
      if (isCreatingNew || !selectedProfile) {
        const created = await createProfileMutation.mutateAsync({
          scope: scopeDraft,
          ...(scopeDraft === 'bot' && botIdDraft.trim() ? { bot_id: botIdDraft.trim() } : {}),
          slug,
          name,
          ...(descriptionDraft.trim() ? { description: descriptionDraft.trim() } : {}),
          instructions,
          fallback_model_ref: fallbackRef,
          default_reasoning_effort: effortDraft,
          is_default: isDefaultDraft,
          ...(canAdminProfiles ? { locked_by_org: lockedByOrgDraft } : {}),
        });
        setIsCreatingNew(false);
        setSelectedProfileId(created.id);
        setNotice(`Created model profile "${created.name}" (v${created.version}).`);
      } else {
        const updated = await updateProfileMutation.mutateAsync({
          profileId: selectedProfile.id,
          body: {
            version: selectedProfile.version,
            slug,
            name,
            description: descriptionDraft.trim() || undefined,
            instructions,
            fallback_model_ref: fallbackRef,
            default_reasoning_effort: effortDraft,
            is_default: isDefaultDraft,
            ...(canAdminProfiles ? { locked_by_org: lockedByOrgDraft } : {}),
          },
        });
        setSelectedProfileId(updated.id);
        setNotice(`Saved model profile "${updated.name}" (v${updated.version}).`);
      }
    } catch (err) {
      if (err instanceof VersionConflictError) {
        setConflictMessage(err.message);
      } else {
        setNotice(err instanceof Error ? err.message : 'Unable to save model profile.');
      }
    }
  };

  const handleDeleteProfile = async () => {
    if (!selectedProfile) {
      return;
    }
    setNotice(null);
    setConflictMessage(null);
    try {
      await deleteProfileMutation.mutateAsync(selectedProfile.id);
      setSelectedProfileId(null);
      setIsCreatingNew(false);
      setNotice(`Deleted model profile "${selectedProfile.name}".`);
    } catch (err) {
      setNotice(err instanceof Error ? err.message : 'Unable to delete model profile.');
    }
  };

  const handleRunTest = async () => {
    const prompt = samplePrompt.trim();
    if (!prompt) {
      setNotice('Enter a sample prompt to dry-run the profile.');
      return;
    }
    const trimmedInstructions = instructionsDraft.trim();
    const useSavedProfile = Boolean(
      selectedProfile &&
        !isCreatingNew &&
        trimmedInstructions === selectedProfile.instructions.trim(),
    );

    if (!useSavedProfile && !trimmedInstructions) {
      setNotice('Enter routing instructions before running a dry-run test.');
      return;
    }

    setNotice(null);
    try {
      const payload =
        useSavedProfile && selectedProfile
          ? {
              profile_id: selectedProfile.id,
              ...(selectedProfile.bot_id ? { bot_id: selectedProfile.bot_id } : {}),
              ...(fallbackDraft.trim() ? { fallback_model_ref: fallbackDraft.trim() } : {}),
              sample_prompt: prompt,
            }
          : {
              profile_text: trimmedInstructions,
              ...(scopeDraft === 'bot' && botIdDraft.trim() ? { bot_id: botIdDraft.trim() } : {}),
              ...(fallbackDraft.trim() ? { fallback_model_ref: fallbackDraft.trim() } : {}),
              sample_prompt: prompt,
            };
      const decision = await testProfileMutation.mutateAsync(payload);
      setTestResult(decision);
    } catch (err) {
      setNotice(err instanceof Error ? err.message : 'Profile dry-run failed.');
    }
  };

  const handleSavePolicy = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    setNotice(null);
    setConflictMessage(null);

    const parsedAllowlist = allowedCloudModelsDraft
      .split(',')
      .map((s) => s.trim())
      .filter((s) => s.length > 0);

    const cleanBotId = cleanOverrideBotId;
    const cleanRole = cleanOverrideRole;
    const effectiveDefaultCloudModel = defaultCloudModelDraft.trim();

    if (effectiveDefaultCloudModel && !isValidCloudModelRef(effectiveDefaultCloudModel)) {
      setNotice(
        "Default cloud model must use the 'cloud:' prefix (for example cloud:anthropic/claude-sonnet-4-5).",
      );
      return;
    }

    if (lockModeDraft === 'profile_locked') {
      if (!lockedProfileIdDraft) {
        setNotice('Select a locked account or bot profile when lock mode is Profile Locked.');
        return;
      }
      const chosenProfile = profiles.find((p) => p.id === lockedProfileIdDraft);
      if (
        chosenProfile &&
        (chosenProfile.scope === 'user' ||
          (chosenProfile.scope === 'bot' && chosenProfile.bot_id !== cleanBotId))
      ) {
        setNotice(
          'Locked profile must be an account profile or a bot profile matching the override bot ID.',
        );
        return;
      }
    }

    const effectiveLockedProfileId =
      lockModeDraft === 'profile_locked' ? lockedProfileIdDraft : undefined;
    const effectiveAllowLocal =
      lockModeDraft === 'cloud_auto_only' ? false : allowLocalDraft;
    const effectiveAllowCustomText =
      lockModeDraft === 'cloud_auto_only' || lockModeDraft === 'profile_locked'
        ? false
        : allowCustomTextDraft;

    try {
      const saved = await putPolicyMutation.mutateAsync({
        ...(cleanBotId ? { bot_id: cleanBotId } : {}),
        ...(cleanRole ? { role_name: cleanRole } : {}),
        lock_mode: lockModeDraft,
        allowed_modes: resolveCompatibleAllowedModes(lockModeDraft, effectiveBasePolicy),
        ...(effectiveLockedProfileId ? { locked_profile_id: effectiveLockedProfileId } : {}),
        ...(effectiveDefaultCloudModel ? { default_cloud_model: effectiveDefaultCloudModel } : {}),
        ...(parsedAllowlist.length > 0 ? { allowed_cloud_models: parsedAllowlist } : {}),
        ...(effectiveBasePolicy?.allowed_local_providers &&
        effectiveBasePolicy.allowed_local_providers.length > 0
          ? { allowed_local_providers: [...effectiveBasePolicy.allowed_local_providers] }
          : {}),
        allow_local_byok: effectiveAllowLocal,
        allow_custom_profile_text: effectiveAllowCustomText,
        max_reasoning_effort: maxEffortDraft,
        max_cost_tier: maxCostTierDraft,
        ...(expectedPolicyVersion !== undefined ? { version: expectedPolicyVersion } : {}),
      });
      const updatedBundle = queryClient.setQueryData<AccountModelPolicyBundle>(
        modelProfilesKeys.policyBundle(),
        (prev) => upsertPolicyInBundle(prev, saved),
      );
      setOverrideBotIdDraft('');
      setOverrideRoleDraft('');
      setPolicyDraftDirty(false);
      setFrozenPolicyBundle(updatedBundle ?? null);
      if (isDefaultPolicyScope) {
        const defaultScopeKey = '::';
        hydratedPolicyKeyRef.current = `${defaultScopeKey}::${saved.id}@${saved.version}:${saved.updated_at}`;
        applyPolicyDraft(saved);
      } else {
        hydratedPolicyKeyRef.current = null;
      }
      setNotice(
        `Saved governance policy (${lockModeDisplay(saved.lock_mode).label}, v${saved.version}).`,
      );
    } catch (err) {
      if (err instanceof VersionConflictError) {
        setConflictMessage(err.message);
      } else {
        setNotice(err instanceof Error ? err.message : 'Unable to save governance policy.');
      }
    }
  };

  const handleDeleteOverride = async (overrideId: string) => {
    setNotice(null);
    try {
      await deleteOverrideMutation.mutateAsync(overrideId);
      setNotice('Removed scoped governance override.');
    } catch (err) {
      setNotice(err instanceof Error ? err.message : 'Unable to remove override.');
    }
  };

  return (
    <section data-testid="screen-model-profiles" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-4">
        <div>
          <h1 className="m-0 text-xl font-semibold">Model Profiles &amp; Governance</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Author natural-language model routing profiles, simulate routing decisions before
            dispatch, and enforce account-wide model governance lock modes.
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <StatusPill tone={online ? 'ok' : 'warn'} label={online ? 'Ready' : 'Offline'} />
          {effectivePolicy && (
            <StatusPill
              data-testid="model-effective-lock-badge"
              {...lockModeDisplay(effectivePolicy.lock_mode)}
            />
          )}
          <PermissionGate require={{ obj: 'model_profile', act: 'write' }}>
            <Button
              variant="primary"
              data-testid="profile-new"
              disabled={!online || orgLocksCustomProfiles}
              onClick={() => {
                setActiveTab('profiles');
                startNewProfile();
              }}
            >
              New Profile
            </Button>
          </PermissionGate>
        </div>
      </header>

      {orgLocksCustomProfiles && (
        <div
          role="status"
          data-testid="model-org-locked-banner"
          className="border p-3 text-sm flex flex-wrap items-center justify-between gap-2"
          style={{
            borderRadius: 'var(--hugo-radius-md)',
            borderColor: 'var(--hugo-status-warn)',
            backgroundColor: 'var(--hugo-status-warn-surface)',
          }}
        >
          <span>
            Custom profile edits are currently restricted by your organization&apos;s effective
            model governance policy.
          </span>
          <StatusPill tone="warn" label="Locked by Org Policy" />
        </div>
      )}

      {conflictMessage && (
        <div
          role="alert"
          data-testid="model-version-conflict"
          className="border p-3 text-sm flex flex-wrap items-center justify-between gap-2"
          style={{
            borderRadius: 'var(--hugo-radius-md)',
            borderColor: 'var(--hugo-status-error)',
            backgroundColor: 'var(--hugo-status-error-surface)',
          }}
        >
          <span>{conflictMessage}</span>
          <Button
            variant="outline"
            size="sm"
            onClick={() => {
              setConflictMessage(null);
              setPolicyDraftDirty(false);
              setFrozenPolicyBundle(policyBundleQuery.data ?? null);
              hydratedPolicyKeyRef.current = null;
              void queryClient.invalidateQueries({ queryKey: modelProfilesKeys.all });
            }}
          >
            Reload latest
          </Button>
        </div>
      )}

      {notice && (
        <div
          role="status"
          data-testid="model-profiles-notice"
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

      <TabsRoot
        value={resolvedActiveTab}
        onValueChange={(value) => setActiveTab(value as 'profiles' | 'governance')}
      >
        <TabsList>
          {canReadProfiles && (
            <TabsTab value="profiles" data-testid="model-tab-profiles">
              Model Profiles
            </TabsTab>
          )}
          {canReadPolicy && (
            <TabsTab value="governance" data-testid="model-tab-governance">
              Org Governance
            </TabsTab>
          )}
        </TabsList>

        {canReadProfiles && (
          <TabsPanel value="profiles" className="pt-4">
            <ScreenState
              state={lifecycle}
              emptyTitle="No model profiles yet"
              emptyDescription="Create a natural-language routing profile to map easy, medium, and expert prompts to cloud or local models."
              errorMessage={
                primaryErrorObj instanceof Error
                  ? primaryErrorObj.message
                  : 'Unable to load model profiles.'
              }
              onRetry={() => void profilesQuery.refetch()}
              retryTestId="model-profiles-retry"
            >
              <div className="grid grid-cols-1 gap-4 lg:grid-cols-12">
                {/* Profiles List */}
                <div className="space-y-2 lg:col-span-4" data-testid="model-profiles-list">
                  {profiles.map((profile) => {
                    const selected = !isCreatingNew && selectedProfile?.id === profile.id;
                    return (
                      <button
                        key={profile.id}
                        type="button"
                        data-testid={`profile-row-${profile.slug}`}
                        data-selected={selected ? 'true' : 'false'}
                        onClick={() => {
                          setIsCreatingNew(false);
                          setSelectedProfileId(profile.id);
                          setTestResult(null);
                          setConflictMessage(null);
                        }}
                        className="hugo-focus-ring hugo-transition block w-full cursor-pointer border p-3 text-left"
                        style={{
                          borderRadius: 'var(--hugo-radius-lg)',
                          backgroundColor: selected
                            ? 'var(--hugo-fill-control)'
                            : 'var(--hugo-surface-card)',
                          borderColor: selected
                            ? 'var(--hugo-identity-teal)'
                            : 'var(--hugo-fill-border)',
                          color: 'var(--hugo-ink-primary)',
                        }}
                      >
                        <div className="flex flex-wrap items-center justify-between gap-1.5">
                          <span className="font-medium text-sm">{profile.name}</span>
                          <StatusPill {...scopeDisplay(profile.scope)} />
                        </div>
                        <div
                          className="mt-1 font-mono text-xs"
                          style={{ color: 'var(--hugo-ink-muted)' }}
                        >
                          {profile.slug} · v{profile.version}
                        </div>
                        <div className="mt-1.5 flex flex-wrap gap-1">
                          {profile.is_default && <StatusPill tone="ok" label="Default" />}
                          {profile.locked_by_org && (
                            <StatusPill tone="warn" label="Locked by Org" />
                          )}
                        </div>
                      </button>
                    );
                  })}
                </div>

                {/* Profile Editor + Dry-run Simulator */}
                <div className="space-y-4 lg:col-span-8">
                  <Card data-testid="profile-editor-card">
                    <CardHeader>
                      <div>
                        <CardTitle>
                          {isCreatingNew || !selectedProfile
                            ? 'Create Model Profile'
                            : `Edit Profile: ${selectedProfile.name}`}
                        </CardTitle>
                        <CardDescription>
                          Write natural-language routing instructions and choose a fallback model
                          from your policy-filtered catalog.
                        </CardDescription>
                      </div>
                      {selectedProfile && !isCreatingNew && (
                        <StatusPill tone="info" label={`Version ${selectedProfile.version}`} />
                      )}
                    </CardHeader>
                    <CardContent>
                      <form onSubmit={(e) => void handleSaveProfile(e)} className="space-y-3">
                        <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                          <div className="space-y-1">
                            <label htmlFor="profile-scope" className="block text-xs font-medium">
                              Scope
                            </label>
                            <select
                              id="profile-scope"
                              data-testid="profile-scope-pick"
                              disabled={!isCreatingNew || !canWriteProfiles || !online}
                              value={scopeDraft}
                              onChange={(e) => setScopeDraft(e.target.value as ModelProfileScope)}
                              className="w-full border px-2 py-2 text-sm disabled:opacity-50"
                              style={{
                                borderRadius: 'var(--hugo-radius-md)',
                                backgroundColor: 'var(--hugo-fill-subtle)',
                                borderColor: 'var(--hugo-fill-border-strong)',
                                color: 'var(--hugo-ink-primary)',
                              }}
                            >
                              <option value="user">User</option>
                              <option value="bot">Bot</option>
                              <option value="account" disabled={!canAdminProfiles}>
                                Account (Org Admin)
                              </option>
                            </select>
                          </div>

                          <div className="space-y-1">
                            <label htmlFor="profile-slug" className="block text-xs font-medium">
                              Slug
                            </label>
                            <Input
                              id="profile-slug"
                              data-testid="profile-slug-input"
                              placeholder="coding-fast-hard"
                              disabled={!canEditSelectedProfile || !online}
                              value={slugDraft}
                              onChange={(e) => setSlugDraft(e.target.value)}
                              required
                            />
                          </div>

                          <div className="space-y-1">
                            <label htmlFor="profile-name" className="block text-xs font-medium">
                              Display name
                            </label>
                            <Input
                              id="profile-name"
                              data-testid="profile-name-input"
                              placeholder="Fast & Hard Coding"
                              disabled={!canEditSelectedProfile || !online}
                              value={nameDraft}
                              onChange={(e) => setNameDraft(e.target.value)}
                              required
                            />
                          </div>
                        </div>

                        {scopeDraft === 'bot' && (
                          <div className="space-y-1">
                            <label htmlFor="profile-bot-id" className="block text-xs font-medium">
                              Target Bot ID
                            </label>
                            <Input
                              id="profile-bot-id"
                              data-testid="profile-bot-input"
                              placeholder="01J0ATLS000000000000000001"
                              disabled={!isCreatingNew || !canEditSelectedProfile || !online}
                              value={botIdDraft}
                              onChange={(e) => setBotIdDraft(e.target.value)}
                            />
                          </div>
                        )}

                        <div className="space-y-1">
                          <label htmlFor="profile-instructions" className="block text-xs font-medium">
                            Natural-language routing instructions
                          </label>
                          <textarea
                            id="profile-instructions"
                            data-testid="profile-instructions-input"
                            rows={4}
                            disabled={!canEditSelectedProfile || !online}
                            placeholder="Use a fast economy model for quick edits and summaries; escalate to flagship reasoning models for architecture and debugging."
                            value={instructionsDraft}
                            onChange={(e) => setInstructionsDraft(e.target.value)}
                            required
                            className="w-full border p-2 text-sm disabled:opacity-50"
                            style={{
                              borderRadius: 'var(--hugo-radius-md)',
                              backgroundColor: 'var(--hugo-fill-subtle)',
                              borderColor: 'var(--hugo-fill-border-strong)',
                              color: 'var(--hugo-ink-primary)',
                            }}
                          />
                        </div>

                        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                          <div className="space-y-1">
                            <label htmlFor="profile-fallback" className="block text-xs font-medium">
                              Fallback model
                            </label>
                            <select
                              id="profile-fallback"
                              data-testid="profile-fallback-select"
                              disabled={!canEditSelectedProfile || !online}
                              value={fallbackDraft}
                              onChange={(e) => setFallbackDraft(e.target.value)}
                              className="w-full border px-2 py-2 text-sm disabled:opacity-50"
                              style={{
                                borderRadius: 'var(--hugo-radius-md)',
                                backgroundColor: 'var(--hugo-fill-subtle)',
                                borderColor: 'var(--hugo-fill-border-strong)',
                                color: 'var(--hugo-ink-primary)',
                              }}
                            >
                              {catalogItems.length === 0 && (
                                <option value={fallbackDraft || DEFAULT_FALLBACK_MODEL}>
                                  {fallbackDraft || DEFAULT_FALLBACK_MODEL}
                                </option>
                              )}
                              {catalogItems.map((candidate) => (
                                <option key={candidate.model_ref} value={candidate.model_ref}>
                                  {candidate.display_name || candidate.model_id} (
                                  {candidate.provider_scope} · {candidate.cost_tier})
                                </option>
                              ))}
                              {catalogItems.length > 0 &&
                                fallbackDraft &&
                                !catalogItems.some((c) => c.model_ref === fallbackDraft) && (
                                  <option value={fallbackDraft}>{fallbackDraft}</option>
                                )}
                            </select>
                          </div>

                          <div className="space-y-1">
                            <label htmlFor="profile-effort" className="block text-xs font-medium">
                              Default reasoning effort
                            </label>
                            <select
                              id="profile-effort"
                              data-testid="profile-effort-select"
                              disabled={!canEditSelectedProfile || !online}
                              value={effortDraft}
                              onChange={(e) =>
                                setEffortDraft(e.target.value as ModelReasoningEffort)
                              }
                              className="w-full border px-2 py-2 text-sm disabled:opacity-50"
                              style={{
                                borderRadius: 'var(--hugo-radius-md)',
                                backgroundColor: 'var(--hugo-fill-subtle)',
                                borderColor: 'var(--hugo-fill-border-strong)',
                                color: 'var(--hugo-ink-primary)',
                              }}
                            >
                              {REASONING_EFFORTS.map((effort) => (
                                <option key={effort} value={effort}>
                                  {effort}
                                </option>
                              ))}
                            </select>
                          </div>
                        </div>

                        <div className="flex flex-wrap items-center gap-4 pt-1">
                          <Switch
                            label="Default profile"
                            checked={isDefaultDraft}
                            disabled={!canEditSelectedProfile || !online}
                            onCheckedChange={setIsDefaultDraft}
                          />
                          {canAdminProfiles && (
                            <Switch
                              label="Lock by Org"
                              checked={lockedByOrgDraft}
                              disabled={!canEditSelectedProfile || !online}
                              onCheckedChange={setLockedByOrgDraft}
                            />
                          )}
                        </div>

                        <div className="flex flex-wrap items-center justify-between gap-2 pt-2">
                          <div className="flex items-center gap-2">
                            <PermissionGate require={{ obj: 'model_profile', act: 'write' }}>
                              <Button
                                type="submit"
                                variant="primary"
                                data-testid="profile-save"
                                disabled={
                                  !canEditSelectedProfile ||
                                  !online ||
                                  createProfileMutation.isPending ||
                                  updateProfileMutation.isPending
                                }
                              >
                                {createProfileMutation.isPending || updateProfileMutation.isPending
                                  ? 'Saving…'
                                  : 'Save Profile'}
                              </Button>
                            </PermissionGate>

                            {selectedProfile && !isCreatingNew && (
                              <PermissionGate require={{ obj: 'model_profile', act: 'write' }}>
                                <Button
                                  variant="danger"
                                  data-testid="profile-delete"
                                  disabled={
                                    !canEditSelectedProfile ||
                                    !online ||
                                    deleteProfileMutation.isPending
                                  }
                                  onClick={() => void handleDeleteProfile()}
                                >
                                  Delete Profile
                                </Button>
                              </PermissionGate>
                            )}
                          </div>
                        </div>
                      </form>
                    </CardContent>
                  </Card>

                  {/* Dry-run Simulator */}
                  <Card data-testid="profile-simulator-card">
                    <CardHeader>
                      <div>
                        <CardTitle>Dry-Run Routing Simulator</CardTitle>
                        <CardDescription>
                          Evaluate how the fast router resolves a sample prompt against this profile
                          and effective account policy without dispatching a run.
                        </CardDescription>
                      </div>
                      <StatusPill tone="info" label="No side effects" />
                    </CardHeader>
                    <CardContent className="space-y-3">
                      <div className="space-y-1">
                        <label htmlFor="profile-sample-prompt" className="block text-xs font-medium">
                          Sample prompt
                        </label>
                        <Input
                          id="profile-sample-prompt"
                          data-testid="profile-test-prompt"
                          value={samplePrompt}
                          disabled={!online}
                          onChange={(e) => setSamplePrompt(e.target.value)}
                        />
                      </div>
                      <Button
                        variant="outline"
                        data-testid="profile-test-run"
                        disabled={!online || testProfileMutation.isPending}
                        onClick={() => void handleRunTest()}
                      >
                        {testProfileMutation.isPending ? 'Simulating…' : 'Test Profile'}
                      </Button>

                      {testResult && (
                        <div
                          data-testid="profile-test-result"
                          className="border p-3 text-xs space-y-1.5"
                          style={{
                            borderRadius: 'var(--hugo-radius-md)',
                            borderColor: 'var(--hugo-fill-border-strong)',
                            backgroundColor: 'var(--hugo-fill-subtle)',
                          }}
                        >
                          <div className="flex flex-wrap items-center gap-2">
                            <strong className="font-mono">{testResult.resolved_target}</strong>
                            <StatusPill tone="ok" label={testResult.provider_scope} />
                            <StatusPill
                              tone="info"
                              label={`Effort: ${testResult.reasoning_effort}`}
                            />
                            {testResult.complexity && (
                              <StatusPill
                                tone="info"
                                label={`Complexity: ${testResult.complexity}`}
                              />
                            )}
                            <StatusPill
                              tone="idle"
                              label={decisionSourceLabel(testResult.decision_source)}
                            />
                          </div>
                          {testResult.rationale_short && (
                            <p className="m-0" style={{ color: 'var(--hugo-ink-secondary)' }}>
                              {testResult.rationale_short}
                            </p>
                          )}
                          {testResult.router_latency_ms !== undefined && (
                            <div className="font-mono" style={{ color: 'var(--hugo-ink-muted)' }}>
                              Router latency: {testResult.router_latency_ms} ms
                            </div>
                          )}
                        </div>
                      )}
                    </CardContent>
                  </Card>
                </div>
              </div>
            </ScreenState>
          </TabsPanel>
        )}

        {canReadPolicy && (
          <TabsPanel value="governance" className="pt-4">
            <ScreenState
              state={
                !online && policyBundleQuery.data === undefined
                  ? 'offline'
                  : policyBundleQuery.isPending
                    ? 'loading'
                    : !online
                      ? 'offline'
                      : policyBundleQuery.isError
                        ? 'error'
                        : 'ready'
              }
              errorMessage={
                policyBundleQuery.error instanceof Error
                  ? policyBundleQuery.error.message
                  : 'Unable to load model governance policy.'
              }
              onRetry={() => void policyBundleQuery.refetch()}
              retryTestId="model-policy-retry"
            >
              <div className="space-y-4">
                <Card data-testid="policy-editor-card">
                  <CardHeader>
                    <div>
                      <CardTitle>Account Model Governance Policy</CardTitle>
                      <CardDescription>
                        Configure lock mode, locked org profile, local/BYOK permissions, custom
                        profile text policy, and cost/effort ceilings.
                      </CardDescription>
                    </div>
                    <StatusPill {...lockModeDisplay(lockModeDraft)} />
                  </CardHeader>
                  <CardContent>
                    <form onSubmit={(e) => void handleSavePolicy(e)} className="space-y-4">
                      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                        <div className="space-y-1">
                          <label htmlFor="policy-override-bot" className="block text-xs font-medium">
                            Optional Bot ID override
                          </label>
                          <Input
                            id="policy-override-bot"
                            data-testid="policy-override-bot-input"
                            placeholder="Leave blank for account default"
                            disabled={!canAdminPolicy || !online}
                            value={overrideBotIdDraft}
                            onChange={(e) => setOverrideBotIdDraft(e.target.value)}
                          />
                        </div>
                        <div className="space-y-1">
                          <label htmlFor="policy-override-role" className="block text-xs font-medium">
                            Optional Role override
                          </label>
                          <Input
                            id="policy-override-role"
                            data-testid="policy-override-role-input"
                            placeholder="e.g. member or viewer"
                            disabled={!canAdminPolicy || !online}
                            value={overrideRoleDraft}
                            onChange={(e) => setOverrideRoleDraft(e.target.value)}
                          />
                        </div>
                      </div>

                      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                        <div className="space-y-1">
                          <label htmlFor="policy-lock-mode" className="block text-xs font-medium">
                            Lock mode
                          </label>
                          <select
                            id="policy-lock-mode"
                            data-testid="policy-lock-mode-pick"
                            disabled={!canAdminPolicy || !online}
                            value={lockModeDraft}
                            onChange={(e) => {
                              setLockModeDraft(e.target.value as ModelLockMode);
                              markPolicyDraftDirty();
                            }}
                            className="w-full border px-2 py-2 text-sm disabled:opacity-50"
                            style={{
                              borderRadius: 'var(--hugo-radius-md)',
                              backgroundColor: 'var(--hugo-fill-subtle)',
                              borderColor: 'var(--hugo-fill-border-strong)',
                              color: 'var(--hugo-ink-primary)',
                            }}
                          >
                            <option value="unrestricted">Unrestricted</option>
                            <option value="curated">Curated Allowlist</option>
                            <option value="profile_locked">Profile Locked</option>
                            <option value="cloud_auto_only">Cloud Auto Only</option>
                          </select>
                        </div>

                        <div className="space-y-1">
                          <label
                            htmlFor="policy-locked-profile"
                            className="block text-xs font-medium"
                          >
                            Locked account profile
                          </label>
                          <select
                            id="policy-locked-profile"
                            data-testid="policy-locked-profile-pick"
                            disabled={
                              !canAdminPolicy || !online || lockModeDraft !== 'profile_locked'
                            }
                            value={lockedProfileIdDraft}
                            onChange={(e) => {
                              setLockedProfileIdDraft(e.target.value);
                              markPolicyDraftDirty();
                            }}
                            className="w-full border px-2 py-2 text-sm disabled:opacity-50"
                            style={{
                              borderRadius: 'var(--hugo-radius-md)',
                              backgroundColor: 'var(--hugo-fill-subtle)',
                              borderColor: 'var(--hugo-fill-border-strong)',
                              color: 'var(--hugo-ink-primary)',
                            }}
                          >
                            <option value="">Select account profile…</option>
                            {lockableProfiles.map((prof) => (
                              <option key={prof.id} value={prof.id}>
                                {prof.name} ({prof.slug})
                              </option>
                            ))}
                          </select>
                        </div>
                      </div>

                      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                        <div className="space-y-1">
                          <label htmlFor="policy-max-effort" className="block text-xs font-medium">
                            Max reasoning effort
                          </label>
                          <select
                            id="policy-max-effort"
                            data-testid="policy-max-effort-select"
                            disabled={!canAdminPolicy || !online}
                            value={maxEffortDraft}
                            onChange={(e) => {
                              setMaxEffortDraft(e.target.value as ModelReasoningEffort);
                              markPolicyDraftDirty();
                            }}
                            className="w-full border px-2 py-2 text-sm disabled:opacity-50"
                            style={{
                              borderRadius: 'var(--hugo-radius-md)',
                              backgroundColor: 'var(--hugo-fill-subtle)',
                              borderColor: 'var(--hugo-fill-border-strong)',
                              color: 'var(--hugo-ink-primary)',
                            }}
                          >
                            {REASONING_EFFORTS.map((effort) => (
                              <option key={effort} value={effort}>
                                {effort}
                              </option>
                            ))}
                          </select>
                        </div>

                        <div className="space-y-1">
                          <label htmlFor="policy-max-cost" className="block text-xs font-medium">
                            Max cost tier
                          </label>
                          <select
                            id="policy-max-cost"
                            data-testid="policy-max-cost-select"
                            disabled={!canAdminPolicy || !online}
                            value={maxCostTierDraft}
                            onChange={(e) => {
                              setMaxCostTierDraft(e.target.value as ModelCostTier);
                              markPolicyDraftDirty();
                            }}
                            className="w-full border px-2 py-2 text-sm disabled:opacity-50"
                            style={{
                              borderRadius: 'var(--hugo-radius-md)',
                              backgroundColor: 'var(--hugo-fill-subtle)',
                              borderColor: 'var(--hugo-fill-border-strong)',
                              color: 'var(--hugo-ink-primary)',
                            }}
                          >
                            {COST_TIERS.map((tier) => (
                              <option key={tier} value={tier}>
                                {tier}
                              </option>
                            ))}
                          </select>
                        </div>
                      </div>

                      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                        <div className="space-y-1">
                          <label htmlFor="policy-default-cloud-model" className="block text-xs font-medium">
                            Default cloud model (cloud:&lt;provider&gt;/&lt;model&gt;, optional)
                          </label>
                          <Input
                            id="policy-default-cloud-model"
                            data-testid="policy-default-cloud-model-input"
                            placeholder="cloud:anthropic/claude-sonnet-4-5"
                            disabled={!canAdminPolicy || !online}
                            value={defaultCloudModelDraft}
                            onChange={(e) => {
                              setDefaultCloudModelDraft(e.target.value);
                              markPolicyDraftDirty();
                            }}
                          />
                        </div>

                        <div className="space-y-1">
                          <label htmlFor="policy-cloud-allowlist" className="block text-xs font-medium">
                            Allowed cloud models (comma-separated refs, optional)
                          </label>
                          <Input
                            id="policy-cloud-allowlist"
                            data-testid="policy-cloud-allowlist-input"
                            placeholder="cloud:anthropic/claude-sonnet-4-5, cloud:openai/gpt-5-mini"
                            disabled={!canAdminPolicy || !online}
                            value={allowedCloudModelsDraft}
                            onChange={(e) => {
                              setAllowedCloudModelsDraft(e.target.value);
                              markPolicyDraftDirty();
                            }}
                          />
                        </div>
                      </div>

                      <div className="flex flex-wrap items-center gap-6">
                        <Switch
                          data-testid="policy-allow-local-toggle"
                          label="Allow local / BYOK models"
                          checked={allowLocalDraft}
                          disabled={!canAdminPolicy || !online}
                          onCheckedChange={(checked) => {
                            setAllowLocalDraft(checked);
                            markPolicyDraftDirty();
                          }}
                        />
                        <Switch
                          data-testid="policy-allow-custom-toggle"
                          label="Allow custom user profile text"
                          checked={allowCustomTextDraft}
                          disabled={!canAdminPolicy || !online}
                          onCheckedChange={(checked) => {
                            setAllowCustomTextDraft(checked);
                            markPolicyDraftDirty();
                          }}
                        />
                      </div>

                      <CardFooter className="px-0 pb-0 justify-between">
                        <span className="text-xs" style={{ color: 'var(--hugo-ink-muted)' }}>
                          {effectiveBasePolicy
                            ? isDefaultPolicyScope
                              ? `Current default version: v${effectiveBasePolicy.version}`
                              : `Editing override version: v${effectiveBasePolicy.version}`
                            : isDefaultPolicyScope
                              ? 'No default policy persisted yet'
                              : 'New scoped override (not persisted yet)'}
                        </span>
                        <PermissionGate require={{ obj: 'model_policy', act: 'admin' }}>
                          <Button
                            type="submit"
                            variant="primary"
                            data-testid="policy-save"
                            disabled={!online || putPolicyMutation.isPending}
                          >
                            {putPolicyMutation.isPending ? 'Saving…' : 'Save Governance Policy'}
                          </Button>
                        </PermissionGate>
                      </CardFooter>
                    </form>
                  </CardContent>
                </Card>

                {/* Scoped Overrides Table */}
                <Card data-testid="policy-overrides-card">
                  <CardHeader>
                    <CardTitle>Per-Bot &amp; Per-Role Governance Overrides</CardTitle>
                    <StatusPill tone="info" label={`${policyOverrides.length} overrides`} />
                  </CardHeader>
                  <CardContent>
                    {policyOverrides.length === 0 ? (
                      <p className="m-0 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
                        No scoped overrides configured. Account default policy applies to all bots
                        and roles.
                      </p>
                    ) : (
                      <ul className="m-0 list-none space-y-2 p-0">
                        {policyOverrides.map((ov) => (
                          <li
                            key={ov.id}
                            data-testid={`policy-override-${ov.id}`}
                            className="flex flex-wrap items-center justify-between gap-2 border p-3 text-xs"
                            style={{
                              borderRadius: 'var(--hugo-radius-md)',
                              borderColor: 'var(--hugo-fill-border)',
                            }}
                          >
                            <div className="flex flex-wrap items-center gap-2">
                              <StatusPill {...lockModeDisplay(ov.lock_mode)} />
                              {ov.bot_id && <span className="font-mono">Bot: {ov.bot_id}</span>}
                              {ov.role_name && <span className="font-mono">Role: {ov.role_name}</span>}
                              <StatusPill
                                tone={ov.allow_local_byok ? 'ok' : 'warn'}
                                label={ov.allow_local_byok ? 'Local OK' : 'Local Blocked'}
                              />
                            </div>
                            <PermissionGate require={{ obj: 'model_policy', act: 'admin' }}>
                              <div className="flex items-center gap-2">
                                <Button
                                  variant="outline"
                                  size="sm"
                                  data-testid={`policy-override-edit-${ov.id}`}
                                  disabled={!online}
                                  onClick={() => {
                                    const nextBotId = ov.bot_id ?? '';
                                    const nextRole = ov.role_name ?? '';
                                    const nextScopeKey = `${nextBotId.trim()}::${nextRole.trim().toLowerCase()}`;
                                    const nextKey = `${nextScopeKey}::${ov.id}@${ov.version}:${ov.updated_at}`;
                                    setOverrideBotIdDraft(nextBotId);
                                    setOverrideRoleDraft(nextRole);
                                    setPolicyDraftDirty(false);
                                    if (policyBundleQuery.data) {
                                      setFrozenPolicyBundle(policyBundleQuery.data);
                                    }
                                    hydratedPolicyKeyRef.current = nextKey;
                                    applyPolicyDraft(ov);
                                  }}
                                >
                                  Edit
                                </Button>
                                <Button
                                  variant="danger"
                                  size="sm"
                                  disabled={!online || deleteOverrideMutation.isPending}
                                  onClick={() => void handleDeleteOverride(ov.id)}
                                >
                                  Remove
                                </Button>
                              </div>
                            </PermissionGate>
                          </li>
                        ))}
                      </ul>
                    )}
                  </CardContent>
                </Card>
              </div>
            </ScreenState>
          </TabsPanel>
        )}
      </TabsRoot>
    </section>
  );
}

export default ModelProfilesScreen;
