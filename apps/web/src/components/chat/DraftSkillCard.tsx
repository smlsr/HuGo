import type { SkillProposedData } from '@hugo/api-client-ts';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
  StatusPill,
} from '../ui';
import { useCardAction, type CardActionResult } from './cardAction';

export interface DraftSkillCardProps {
  draft: SkillProposedData;
  onSave: (draft: SkillProposedData) => CardActionResult | Promise<CardActionResult>;
  onTest: (draft: SkillProposedData) => CardActionResult | Promise<CardActionResult>;
  canSave?: boolean;
  canTest?: boolean;
}

export function DraftSkillCard({
  draft,
  onSave,
  onTest,
  canSave = true,
  canTest = true,
}: DraftSkillCardProps) {
  const { submitting, outcome, error, disabled, run } = useCardAction<'saved' | 'tested'>();

  return (
    <Card data-testid="draft-skill-card" data-skill-id={draft.id}>
      <CardHeader>
        <div>
          <CardTitle>{draft.name ?? draft.id}</CardTitle>
          {draft.summary !== undefined && <CardDescription>{draft.summary}</CardDescription>}
        </div>
        <StatusPill
          tone={outcome === null ? 'info' : 'ok'}
          label={
            outcome === null
              ? `Draft rev ${draft.revision}`
              : outcome === 'saved'
                ? 'Skill saved'
                : 'Test run started'
          }
        />
      </CardHeader>

      <CardContent>
        <div
          className="font-mono"
          style={{
            color: 'var(--hugo-ink-muted)',
            fontSize: 'var(--hugo-type-caption-size)',
          }}
        >
          Digest: {draft.digest}
        </div>

        {error !== null && (
          <div
            data-testid="card-error"
            role="alert"
            className="border px-3 py-2"
            style={{
              backgroundColor: 'var(--hugo-status-error-surface)',
              borderColor: 'var(--hugo-status-error)',
              color: 'var(--hugo-status-error)',
              borderRadius: 'var(--hugo-radius-sm)',
              fontSize: 'var(--hugo-type-caption-size)',
            }}
          >
            {error.message}
          </div>
        )}
      </CardContent>

      <CardFooter>
        {canSave && (
          <Button
            data-testid="draft-save"
            variant="primary"
            disabled={disabled}
            onClick={() => {
              void run('saved', () => onSave(draft));
            }}
          >
            {submitting ? 'Working…' : 'Save skill'}
          </Button>
        )}
        {canTest && (
          <Button
            data-testid="draft-test"
            variant="default"
            disabled={disabled}
            onClick={() => {
              void run('tested', () => onTest(draft));
            }}
          >
            Test skill
          </Button>
        )}
      </CardFooter>
    </Card>
  );
}
