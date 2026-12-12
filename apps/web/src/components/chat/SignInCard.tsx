import { useCallback, useEffect, useRef, useState } from 'react';
import type { SigninRequestedData } from '@hugo/api-client-ts';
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
import {
  extractActionErrorFromResult,
  extractActionErrorFromThrown,
  type CardActionResult,
  type CardErrorInfo,
} from './cardAction';

export interface SignInCardProps {
  request: SigninRequestedData;
  onTakeOver: (request: SigninRequestedData) => CardActionResult | Promise<CardActionResult>;
  onFinish: (request: SigninRequestedData) => CardActionResult | Promise<CardActionResult>;
  canControl?: boolean;
}

export function SignInCard({
  request,
  onTakeOver,
  onFinish,
  canControl = true,
}: SignInCardProps) {
  const [submitting, setSubmitting] = useState<'takeover' | 'finish' | null>(null);
  const [takenOver, setTakenOver] = useState(false);
  const [finished, setFinished] = useState(false);
  const [error, setError] = useState<CardErrorInfo | null>(null);
  const inFlightRef = useRef(false);
  const mountedRef = useRef(true);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const runAction = useCallback(
    async (
      kind: 'takeover' | 'finish',
      fn: () => CardActionResult | Promise<CardActionResult>,
    ) => {
      if (inFlightRef.current || finished) return;
      if (kind === 'takeover' && takenOver) return;
      inFlightRef.current = true;
      setSubmitting(kind);
      setError(null);
      try {
        const res = await fn();
        const errInfo = extractActionErrorFromResult(res);
        if (errInfo !== null) {
          if (mountedRef.current) {
            setError(errInfo);
            setSubmitting(null);
          }
          inFlightRef.current = false;
          return;
        }
        if (mountedRef.current) {
          if (kind === 'takeover') {
            setTakenOver(true);
          } else {
            setFinished(true);
          }
          setSubmitting(null);
        }
        inFlightRef.current = false;
      } catch (err: unknown) {
        if (mountedRef.current) {
          setError(extractActionErrorFromThrown(err));
          setSubmitting(null);
        }
        inFlightRef.current = false;
      }
    },
    [finished, takenOver],
  );

  const busy = submitting !== null;

  return (
    <Card data-testid="signin-card" data-signin-id={request.request_id}>
      <CardHeader>
        <div>
          <CardTitle>Sign in to {request.site}</CardTitle>
          {request.reason !== undefined && <CardDescription>{request.reason}</CardDescription>}
        </div>
        <StatusPill
          tone={finished ? 'ok' : takenOver ? 'info' : 'warn'}
          label={
            finished
              ? 'Sign-in finished'
              : takenOver
                ? 'You are in control'
                : 'Waiting for sign-in'
          }
        />
      </CardHeader>

      <CardContent>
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
          data-testid="screen-takeover"
          variant="primary"
          disabled={!canControl || busy || takenOver || finished}
          onClick={() => {
            void runAction('takeover', () => onTakeOver(request));
          }}
        >
          {submitting === 'takeover' ? 'Connecting…' : 'Take over browser'}
        </Button>
        <Button
          data-testid="signin-finish"
          variant="default"
          disabled={!canControl || busy || finished}
          onClick={() => {
            void runAction('finish', () => onFinish(request));
          }}
        >
          {submitting === 'finish' ? 'Finishing…' : 'Finish sign-in'}
        </Button>
      </CardFooter>
    </Card>
  );
}
