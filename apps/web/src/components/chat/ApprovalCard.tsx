import type { ApprovalAnsweredData, ApprovalRequestedData } from '@hugo/api-client-ts';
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

export type ApprovalAnswer = ApprovalAnsweredData['answer'];

export interface ApprovalCardProps {
  approval: ApprovalRequestedData;
  onAnswer: (answer: ApprovalAnswer) => CardActionResult | Promise<CardActionResult>;
  canAnswer?: boolean;
  canAllowAlways?: boolean;
}

function answerLabel(answer: ApprovalAnswer): string {
  switch (answer) {
    case 'allow_once':
      return 'Allowed once';
    case 'allow_conversation':
      return 'Allowed for this conversation';
    case 'allow_always':
      return 'Always allowed (rule saved)';
    case 'deny':
      return 'Denied';
    default: {
      const _exhaustive: never = answer;
      return _exhaustive;
    }
  }
}

export function ApprovalCard({
  approval,
  onAnswer,
  canAnswer = true,
  canAllowAlways = true,
}: ApprovalCardProps) {
  const { submitting, outcome, error, disabled, run } = useCardAction<ApprovalAnswer>();
  const actionDisabled = disabled || !canAnswer;

  return (
    <Card data-testid="approval-card" data-approval-id={approval.id}>
      <CardHeader>
        <div>
          <CardTitle>Approval required</CardTitle>
          <CardDescription>{approval.summary}</CardDescription>
        </div>
        <StatusPill
          tone={outcome === null ? 'warn' : outcome === 'deny' ? 'error' : 'ok'}
          label={outcome === null ? `Action: ${approval.kind}` : answerLabel(outcome)}
        />
      </CardHeader>

      <CardContent>
        {approval.detail !== undefined && (
          <pre
            className="m-0 overflow-x-auto p-2.5"
            style={{
              backgroundColor: 'var(--hugo-fill-muted)',
              color: 'var(--hugo-ink-code)',
              borderRadius: 'var(--hugo-radius-sm)',
              fontFamily: 'var(--hugo-type-font-mono)',
              fontSize: 'var(--hugo-type-mono-size)',
            }}
          >
            {JSON.stringify(approval.detail, null, 2)}
          </pre>
        )}

        {outcome === 'allow_conversation' && (
          <div
            data-testid="approval-grant-banner"
            role="status"
            className="border px-3 py-2"
            style={{
              backgroundColor: 'var(--hugo-status-ok-surface)',
              borderColor: 'var(--hugo-status-ok)',
              color: 'var(--hugo-status-ok)',
              borderRadius: 'var(--hugo-radius-sm)',
              fontSize: 'var(--hugo-type-caption-size)',
            }}
          >
            Conversation grant active for {approval.kind}.
          </div>
        )}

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
        <Button
          data-testid="approval-allow-once"
          variant="primary"
          disabled={actionDisabled}
          onClick={() => {
            void run('allow_once', () => onAnswer('allow_once'));
          }}
        >
          {submitting ? 'Submitting…' : 'Allow once'}
        </Button>
        <Button
          data-testid="approval-allow-conversation"
          variant="default"
          disabled={actionDisabled}
          onClick={() => {
            void run('allow_conversation', () => onAnswer('allow_conversation'));
          }}
        >
          Allow this conversation
        </Button>
        {canAllowAlways && (
          <Button
            data-testid="approval-allow-always"
            variant="outline"
            disabled={actionDisabled}
            onClick={() => {
              void run('allow_always', () => onAnswer('allow_always'));
            }}
          >
            Always allow
          </Button>
        )}
        <Button
          data-testid="approval-deny"
          variant="danger"
          disabled={actionDisabled}
          onClick={() => {
            void run('deny', () => onAnswer('deny'));
          }}
        >
          Deny
        </Button>
      </CardFooter>
    </Card>
  );
}
