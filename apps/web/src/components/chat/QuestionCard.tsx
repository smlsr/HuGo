import { useState } from 'react';
import type { QuestionAnsweredData, QuestionAskedData } from '@hugo/api-client-ts';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
  Input,
  StatusPill,
} from '../ui';
import { useCardAction, type CardActionResult } from './cardAction';

export type QuestionAnswerPayload = Pick<QuestionAnsweredData, 'id' | 'kind' | 'selected'>;

export interface QuestionCardProps {
  question: QuestionAskedData;
  onAnswer: (answer: QuestionAnswerPayload) => CardActionResult | Promise<CardActionResult>;
  onDismiss?: (id: string) => CardActionResult | Promise<CardActionResult>;
  canAnswer?: boolean;
}

function questionHeading(kind: QuestionAskedData['kind']): string {
  switch (kind) {
    case 'ask_user':
      return 'Question from bot';
    case 'request_secret':
      return 'Protected secret required';
    case 'signin':
      return 'Sign-in required';
    default: {
      const _exhaustive: never = kind;
      return _exhaustive;
    }
  }
}

export function QuestionCard({
  question,
  onAnswer,
  onDismiss,
  canAnswer = true,
}: QuestionCardProps) {
  const [inputValue, setInputValue] = useState('');
  const { submitting, outcome, error, disabled, run } = useCardAction<'answered' | 'dismissed'>();
  const actionDisabled = disabled || !canAnswer;
  const choices = question.choices ?? [];

  const submitAnswer = (selected: string) => {
    void run('answered', () =>
      onAnswer({
        id: question.id,
        kind: question.kind,
        selected,
      }),
    );
  };

  return (
    <Card data-testid="question-card" data-question-id={question.id}>
      <CardHeader>
        <div>
          <CardTitle>{questionHeading(question.kind)}</CardTitle>
          {question.prompt !== undefined && <CardDescription>{question.prompt}</CardDescription>}
        </div>
        <StatusPill
          tone={outcome === null ? 'info' : outcome === 'answered' ? 'ok' : 'idle'}
          label={
            outcome === null ? 'Awaiting answer' : outcome === 'answered' ? 'Answered' : 'Dismissed'
          }
        />
      </CardHeader>

      <CardContent>
        {choices.length > 0 ? (
          <div className="flex flex-wrap gap-2">
            {choices.map((choice, index) => (
              <Button
                key={choice}
                data-testid={`question-choice-${index}`}
                variant={index === 0 ? 'primary' : 'default'}
                disabled={actionDisabled}
                onClick={() => submitAnswer(choice)}
              >
                {choice}
              </Button>
            ))}
          </div>
        ) : (
          <Input
            data-testid="question-input"
            type={question.kind === 'request_secret' ? 'password' : 'text'}
            autoComplete="off"
            placeholder={
              question.kind === 'request_secret' ? 'Enter secret value…' : 'Type your answer…'
            }
            value={inputValue}
            disabled={actionDisabled}
            onChange={(e) => setInputValue(e.target.value)}
          />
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

      {(choices.length === 0 || onDismiss !== undefined) && (
        <CardFooter>
          {choices.length === 0 && (
            <Button
              data-testid="question-submit"
              variant="primary"
              disabled={actionDisabled || inputValue.trim() === ''}
              onClick={() => submitAnswer(inputValue.trim())}
            >
              {submitting ? 'Sending…' : 'Submit answer'}
            </Button>
          )}
          {onDismiss !== undefined && (
            <Button
              data-testid="question-dismiss"
              variant="ghost"
              disabled={actionDisabled}
              onClick={() => {
                void run('dismissed', () => onDismiss(question.id));
              }}
            >
              Dismiss
            </Button>
          )}
        </CardFooter>
      )}
    </Card>
  );
}
