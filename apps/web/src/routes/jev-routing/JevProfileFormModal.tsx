import { useEffect, useState, type FormEvent } from 'react';
import { Button, DialogContent, DialogRoot } from '../../components/ui';
import type {
  CreateJevRoutingProfileRequest,
  JevMaxCostTier,
  JevRoutingProfile,
  UpdateJevRoutingProfileRequest,
} from './queries';

export interface JevProfileFormModalProps {
  readonly open: boolean;
  readonly onOpenChange: (open: boolean) => void;
  readonly scopeLabel: string;
  readonly initialProfile: JevRoutingProfile | null;
  readonly saving: boolean;
  readonly errorMessage: string | null;
  readonly testIdPrefix: string;
  readonly onSubmitCreate: (payload: CreateJevRoutingProfileRequest) => Promise<void>;
  readonly onSubmitUpdate: (
    profileId: string,
    payload: UpdateJevRoutingProfileRequest,
  ) => Promise<void>;
}

function slugifyName(raw: string): string {
  return raw
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 60);
}

export function JevProfileFormModal({
  open,
  onOpenChange,
  scopeLabel,
  initialProfile,
  saving,
  errorMessage,
  testIdPrefix,
  onSubmitCreate,
  onSubmitUpdate,
}: JevProfileFormModalProps) {
  const isEditing = initialProfile !== null;
  const [displayName, setDisplayName] = useState('');
  const [slug, setSlug] = useState('');
  const [slugTouched, setSlugTouched] = useState(false);
  const [description, setDescription] = useState('');
  const [maxCostTier, setMaxCostTier] = useState<JevMaxCostTier>('flagship');
  const [costWeight, setCostWeight] = useState(34);
  const [qualityWeight, setQualityWeight] = useState(33);
  const [latencyWeight, setLatencyWeight] = useState(33);
  const [simpleMaxChars, setSimpleMaxChars] = useState(400);
  const [complexMinChars, setComplexMinChars] = useState(1800);
  const [candidatesText, setCandidatesText] = useState('');
  const [preferByok, setPreferByok] = useState(false);
  const [preferTools, setPreferTools] = useState(true);
  const [preferReasoning, setPreferReasoning] = useState(false);
  const [systemHint, setSystemHint] = useState('');
  const [enabled, setEnabled] = useState(true);
  const [localError, setLocalError] = useState<string | null>(null);

  useEffect(() => {
    if (!open) return;
    setLocalError(null);
    if (initialProfile) {
      setDisplayName(initialProfile.display_name);
      setSlug(initialProfile.slug);
      setSlugTouched(true);
      setDescription(initialProfile.description ?? '');
      setMaxCostTier(initialProfile.max_cost_tier);
      setCostWeight(initialProfile.cost_weight);
      setQualityWeight(initialProfile.quality_weight);
      setLatencyWeight(initialProfile.latency_weight);
      setSimpleMaxChars(initialProfile.simple_max_chars);
      setComplexMinChars(initialProfile.complex_min_chars);
      setCandidatesText((initialProfile.candidate_models ?? []).join(', '));
      setPreferByok(initialProfile.routing_rules?.prefer_byok ?? false);
      setPreferTools(initialProfile.routing_rules?.prefer_tools_model ?? false);
      setPreferReasoning(initialProfile.routing_rules?.prefer_reasoning_model ?? false);
      setSystemHint(initialProfile.routing_rules?.system_hint ?? '');
      setEnabled(initialProfile.enabled);
    } else {
      setDisplayName('');
      setSlug('');
      setSlugTouched(false);
      setDescription('');
      setMaxCostTier('standard');
      setCostWeight(50);
      setQualityWeight(30);
      setLatencyWeight(20);
      setSimpleMaxChars(400);
      setComplexMinChars(1800);
      setCandidatesText('');
      setPreferByok(false);
      setPreferTools(true);
      setPreferReasoning(false);
      setSystemHint('');
      setEnabled(true);
    }
  }, [open, initialProfile]);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (saving) return;
    setLocalError(null);
    const trimmedName = displayName.trim();
    const resolvedSlug = (isEditing ? initialProfile.slug : slug.trim() || slugifyName(trimmedName))
      .trim()
      .toLowerCase();
    if (!trimmedName) {
      setLocalError('Display name is required.');
      return;
    }
    if (!isEditing && !/^[a-z0-9][a-z0-9-]{0,62}[a-z0-9]$/.test(resolvedSlug)) {
      setLocalError('Slug must be 2–64 characters using lowercase letters, digits, and hyphens.');
      return;
    }
    if (complexMinChars < simpleMaxChars) {
      setLocalError('Complex min chars must be greater than or equal to Simple max chars.');
      return;
    }
    const candidateModels = candidatesText
      .split(/[\n,]+/)
      .map((item) => item.trim())
      .filter((item) => item.length > 0);

    const routingRules = {
      prefer_byok: preferByok,
      prefer_tools_model: preferTools,
      prefer_reasoning_model: preferReasoning,
      ...(systemHint.trim() ? { system_hint: systemHint.trim() } : {}),
    };

    if (isEditing && initialProfile) {
      await onSubmitUpdate(initialProfile.id, {
        display_name: trimmedName,
        description: description.trim(),
        enabled,
        cost_weight: Number(costWeight),
        quality_weight: Number(qualityWeight),
        latency_weight: Number(latencyWeight),
        simple_max_chars: Number(simpleMaxChars),
        complex_min_chars: Number(complexMinChars),
        max_cost_tier: maxCostTier,
        candidate_models: candidateModels,
        routing_rules: routingRules,
        expected_version: initialProfile.version,
      });
    } else {
      await onSubmitCreate({
        slug: resolvedSlug,
        display_name: trimmedName,
        description: description.trim(),
        enabled,
        cost_weight: Number(costWeight),
        quality_weight: Number(qualityWeight),
        latency_weight: Number(latencyWeight),
        simple_max_chars: Number(simpleMaxChars),
        complex_min_chars: Number(complexMinChars),
        max_cost_tier: maxCostTier,
        candidate_models: candidateModels,
        routing_rules: routingRules,
      });
    }
  };

  return (
    <DialogRoot open={open} onOpenChange={onOpenChange}>
      <DialogContent
        title={isEditing ? `Edit ${scopeLabel} JEV Profile` : `New ${scopeLabel} JEV Profile`}
        description="Configure prompt-inspection weights, complexity thresholds, cost tier ceiling, and candidate models. Requests using this profile invoke JEV and bill the JEV decisioning dip."
        data-testid={`${testIdPrefix}-modal`}
        className="max-w-2xl"
      >
        <form onSubmit={(e) => void handleSubmit(e)} className="space-y-4">
          {(localError || errorMessage) && (
            <div
              role="alert"
              className="rounded-md border px-4 py-2.5 text-sm"
              style={{
                borderColor: 'var(--hugo-status-error)',
                backgroundColor: 'var(--hugo-status-error-surface)',
                color: 'var(--hugo-status-error)',
              }}
            >
              {localError ?? errorMessage}
            </div>
          )}

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <label className="space-y-1 text-sm">
              <span className="font-medium">Display Name</span>
              <input
                type="text"
                data-testid={`${testIdPrefix}-input-name`}
                value={displayName}
                onChange={(e) => {
                  const next = e.target.value;
                  setDisplayName(next);
                  if (!isEditing && !slugTouched) {
                    setSlug(slugifyName(next));
                  }
                }}
                placeholder="e.g. Cost Savings"
                required
                className="hugo-focus-ring w-full rounded-md border px-3.5 py-2 text-sm"
                style={{
                  backgroundColor: 'var(--hugo-fill-control)',
                  borderColor: 'var(--hugo-fill-border-strong)',
                  color: 'var(--hugo-ink-primary)',
                }}
              />
            </label>

            <label className="space-y-1 text-sm">
              <span className="font-medium">Profile Slug</span>
              <input
                type="text"
                data-testid={`${testIdPrefix}-input-slug`}
                value={slug}
                disabled={isEditing}
                onChange={(e) => {
                  setSlugTouched(true);
                  setSlug(e.target.value);
                }}
                placeholder="e.g. cost-savings"
                required
                className="hugo-focus-ring w-full rounded-md border px-3.5 py-2 text-sm disabled:opacity-60"
                style={{
                  backgroundColor: 'var(--hugo-fill-control)',
                  borderColor: 'var(--hugo-fill-border-strong)',
                  color: 'var(--hugo-ink-primary)',
                }}
              />
            </label>
          </div>

          <label className="block space-y-1 text-sm">
            <span className="font-medium">Description</span>
            <input
              type="text"
              data-testid={`${testIdPrefix}-input-description`}
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              placeholder="Explain how JEV should trade off cost, quality, and latency for this profile."
              className="hugo-focus-ring w-full rounded-md border px-3.5 py-2 text-sm"
              style={{
                backgroundColor: 'var(--hugo-fill-control)',
                borderColor: 'var(--hugo-fill-border-strong)',
                color: 'var(--hugo-ink-primary)',
              }}
            />
          </label>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
            <label className="space-y-1 text-sm">
              <span className="font-medium">Cost Weight (0–100)</span>
              <input
                type="number"
                min={0}
                max={100}
                data-testid={`${testIdPrefix}-input-cost-weight`}
                value={costWeight}
                onChange={(e) => setCostWeight(Number(e.target.value))}
                className="hugo-focus-ring w-full rounded-md border px-3.5 py-2 text-sm"
                style={{
                  backgroundColor: 'var(--hugo-fill-control)',
                  borderColor: 'var(--hugo-fill-border-strong)',
                  color: 'var(--hugo-ink-primary)',
                }}
              />
            </label>

            <label className="space-y-1 text-sm">
              <span className="font-medium">Quality Weight (0–100)</span>
              <input
                type="number"
                min={0}
                max={100}
                data-testid={`${testIdPrefix}-input-quality-weight`}
                value={qualityWeight}
                onChange={(e) => setQualityWeight(Number(e.target.value))}
                className="hugo-focus-ring w-full rounded-md border px-3.5 py-2 text-sm"
                style={{
                  backgroundColor: 'var(--hugo-fill-control)',
                  borderColor: 'var(--hugo-fill-border-strong)',
                  color: 'var(--hugo-ink-primary)',
                }}
              />
            </label>

            <label className="space-y-1 text-sm">
              <span className="font-medium">Latency Weight (0–100)</span>
              <input
                type="number"
                min={0}
                max={100}
                data-testid={`${testIdPrefix}-input-latency-weight`}
                value={latencyWeight}
                onChange={(e) => setLatencyWeight(Number(e.target.value))}
                className="hugo-focus-ring w-full rounded-md border px-3.5 py-2 text-sm"
                style={{
                  backgroundColor: 'var(--hugo-fill-control)',
                  borderColor: 'var(--hugo-fill-border-strong)',
                  color: 'var(--hugo-ink-primary)',
                }}
              />
            </label>
          </div>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
            <label className="space-y-1 text-sm">
              <span className="font-medium">Max Cost Tier</span>
              <select
                data-testid={`${testIdPrefix}-input-max-tier`}
                value={maxCostTier}
                onChange={(e) => setMaxCostTier(e.target.value as JevMaxCostTier)}
                className="hugo-focus-ring w-full rounded-md border px-3.5 py-2 text-sm"
                style={{
                  backgroundColor: 'var(--hugo-fill-control)',
                  borderColor: 'var(--hugo-fill-border-strong)',
                  color: 'var(--hugo-ink-primary)',
                }}
              >
                <option value="economy">Economy (Lowest Cost)</option>
                <option value="standard">Standard (Balanced)</option>
                <option value="flagship">Flagship (Unrestricted)</option>
              </select>
            </label>

            <label className="space-y-1 text-sm">
              <span className="font-medium">Simple Prompt Max Chars</span>
              <input
                type="number"
                min={0}
                max={50000}
                data-testid={`${testIdPrefix}-input-simple-max`}
                value={simpleMaxChars}
                onChange={(e) => setSimpleMaxChars(Number(e.target.value))}
                className="hugo-focus-ring w-full rounded-md border px-3.5 py-2 text-sm"
                style={{
                  backgroundColor: 'var(--hugo-fill-control)',
                  borderColor: 'var(--hugo-fill-border-strong)',
                  color: 'var(--hugo-ink-primary)',
                }}
              />
            </label>

            <label className="space-y-1 text-sm">
              <span className="font-medium">Complex Prompt Min Chars</span>
              <input
                type="number"
                min={0}
                max={100000}
                data-testid={`${testIdPrefix}-input-complex-min`}
                value={complexMinChars}
                onChange={(e) => setComplexMinChars(Number(e.target.value))}
                className="hugo-focus-ring w-full rounded-md border px-3.5 py-2 text-sm"
                style={{
                  backgroundColor: 'var(--hugo-fill-control)',
                  borderColor: 'var(--hugo-fill-border-strong)',
                  color: 'var(--hugo-ink-primary)',
                }}
              />
            </label>
          </div>

          <label className="block space-y-1 text-sm">
            <span className="font-medium">Candidate Model Priority List (comma-separated, optional)</span>
            <input
              type="text"
              data-testid={`${testIdPrefix}-input-candidates`}
              value={candidatesText}
              onChange={(e) => setCandidatesText(e.target.value)}
              placeholder="cloud:google/gemini-2.5-flash, team_byok:openai/gpt-4.1-mini, personal_byok:anthropic/claude-sonnet-4-6"
              className="hugo-focus-ring w-full rounded-md border px-3.5 py-2 text-sm"
              style={{
                backgroundColor: 'var(--hugo-fill-control)',
                borderColor: 'var(--hugo-fill-border-strong)',
                color: 'var(--hugo-ink-primary)',
              }}
            />
          </label>

          <label className="block space-y-1 text-sm">
            <span className="font-medium">Routing Guidance Hint (optional)</span>
            <input
              type="text"
              data-testid={`${testIdPrefix}-input-hint`}
              value={systemHint}
              onChange={(e) => setSystemHint(e.target.value)}
              placeholder="e.g. Prefer BYOK economy models for short triage prompts."
              className="hugo-focus-ring w-full rounded-md border px-3.5 py-2 text-sm"
              style={{
                backgroundColor: 'var(--hugo-fill-control)',
                borderColor: 'var(--hugo-fill-border-strong)',
                color: 'var(--hugo-ink-primary)',
              }}
            />
          </label>

          <div className="flex flex-wrap gap-4 text-sm">
            <label className="inline-flex items-center gap-2">
              <input
                type="checkbox"
                checked={preferByok}
                onChange={(e) => setPreferByok(e.target.checked)}
              />
              <span>Prefer eligible BYOK models on ties</span>
            </label>
            <label className="inline-flex items-center gap-2">
              <input
                type="checkbox"
                checked={preferTools}
                onChange={(e) => setPreferTools(e.target.checked)}
              />
              <span>Prefer tool-capable models</span>
            </label>
            <label className="inline-flex items-center gap-2">
              <input
                type="checkbox"
                checked={preferReasoning}
                onChange={(e) => setPreferReasoning(e.target.checked)}
              />
              <span>Boost reasoning models on complex cues</span>
            </label>
            <label className="inline-flex items-center gap-2">
              <input
                type="checkbox"
                checked={enabled}
                onChange={(e) => setEnabled(e.target.checked)}
              />
              <span>Enabled</span>
            </label>
          </div>

          <div className="flex flex-wrap items-center justify-end gap-3 pt-2">
            <Button
              type="button"
              variant="outline"
              className="px-5 py-2"
              data-testid={`${testIdPrefix}-cancel`}
              onClick={() => onOpenChange(false)}
            >
              Cancel
            </Button>
            <Button
              type="submit"
              variant="primary"
              className="px-5 py-2"
              disabled={saving}
              data-testid={`${testIdPrefix}-submit`}
            >
              {saving ? 'Saving…' : isEditing ? 'Save Changes' : 'Create Profile'}
            </Button>
          </div>
        </form>
      </DialogContent>
    </DialogRoot>
  );
}
