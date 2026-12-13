import { useEffect, useMemo, useState } from 'react';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
  StatusPill,
} from '../../components/ui';
import {
  backendKindLabel,
  isSafeLiveViewUrl,
  resolveLiveViewSandbox,
  type SignInRequestRecord,
} from './queries';

export interface ProviderLiveViewFrameProps {
  request: SignInRequestRecord;
  /** Short-lived signed Live View URL populated ONLY from authenticated `takeOverSignIn`. */
  liveViewUrl: string | null;
  takenOver: boolean;
  busy: boolean;
  canControl: boolean;
  errorMessage?: string | null;
  statusNotice?: string | null;
  onTakeOver: () => void | Promise<void>;
  onHandBack: () => void | Promise<void>;
  onFinish: () => void | Promise<void>;
  onCancel: () => void | Promise<void>;
}

function formatCountdown(remainingSeconds: number): string {
  if (remainingSeconds <= 0) {
    return 'Expired';
  }
  const mins = Math.floor(remainingSeconds / 60);
  const secs = remainingSeconds % 60;
  return `${mins}:${secs.toString().padStart(2, '0')}`;
}

export function ProviderLiveViewFrame({
  request,
  liveViewUrl,
  takenOver,
  busy,
  canControl,
  errorMessage,
  statusNotice,
  onTakeOver,
  onHandBack,
  onFinish,
  onCancel,
}: ProviderLiveViewFrameProps) {
  const [nowMs, setNowMs] = useState<number>(() => Date.now());

  const expiresAtMs = useMemo(() => {
    if (!request.live_view_expires_at) return null;
    const parsed = Date.parse(request.live_view_expires_at);
    return Number.isFinite(parsed) ? parsed : null;
  }, [request.live_view_expires_at]);

  useEffect(() => {
    if (expiresAtMs === null) return;
    const timer = window.setInterval(() => {
      setNowMs(Date.now());
    }, 1000);
    return () => {
      window.clearInterval(timer);
    };
  }, [expiresAtMs]);

  const remainingSeconds =
    expiresAtMs !== null ? Math.max(0, Math.ceil((expiresAtMs - nowMs) / 1000)) : null;
  const expired = remainingSeconds !== null && remainingSeconds <= 0;
  const safeUrl = liveViewUrl && !expired && isSafeLiveViewUrl(liveViewUrl) ? liveViewUrl : null;
  const backendLabel = backendKindLabel(request.backend_kind);

  return (
    <Card
      data-testid="provider-live-view"
      data-signin-id={request.id ?? ''}
      data-backend-kind={request.backend_kind ?? ''}
    >
      <CardHeader>
        <div>
          <CardTitle>Managed Browser Live View · {request.site ?? 'Sign-in handoff'}</CardTitle>
          <CardDescription>
            {request.reason ??
              'Take over the remote cloud browser session to complete sign-in or verification, then finish to hand control back to the bot.'}
          </CardDescription>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <StatusPill
            data-testid="provider-live-view-backend"
            tone="info"
            label={`Backend: ${backendLabel}`}
          />
          {remainingSeconds !== null && (
            <StatusPill
              data-testid="provider-live-view-expiry"
              tone={expired ? 'error' : remainingSeconds < 60 ? 'warn' : 'ok'}
              label={expired ? 'Link expired' : `Expires in ${formatCountdown(remainingSeconds)}`}
            />
          )}
          <StatusPill
            tone={takenOver ? 'warn' : 'info'}
            label={takenOver ? 'You are in control' : 'Awaiting human takeover'}
          />
        </div>
      </CardHeader>

      <CardContent>
        <div className="space-y-3">
          {errorMessage && (
            <div
              data-testid="live-error"
              role="alert"
              className="border px-3 py-2 text-xs"
              style={{
                backgroundColor: 'var(--hugo-status-error-surface)',
                borderColor: 'var(--hugo-status-error)',
                color: 'var(--hugo-status-error)',
                borderRadius: 'var(--hugo-radius-sm)',
              }}
            >
              {errorMessage}
            </div>
          )}

          {statusNotice && (
            <div
              data-testid="signin-status-notice"
              role="status"
              className="border px-3 py-2 text-xs"
              style={{
                backgroundColor: 'var(--hugo-status-ok-surface)',
                borderColor: 'var(--hugo-status-ok)',
                color: 'var(--hugo-status-ok)',
                borderRadius: 'var(--hugo-radius-sm)',
              }}
            >
              {statusNotice}
            </div>
          )}

          {safeUrl && takenOver ? (
            <div
              className="overflow-hidden border"
              style={{
                borderColor: 'var(--hugo-fill-border)',
                borderRadius: 'var(--hugo-radius-md)',
                backgroundColor: 'var(--hugo-surface-canvas)',
              }}
            >
              <iframe
                data-testid="provider-live-view-iframe"
                title={`Managed ${backendLabel} live view for ${request.site ?? 'sign-in'}`}
                src={safeUrl}
                sandbox={resolveLiveViewSandbox(safeUrl)}
                referrerPolicy="no-referrer"
                tabIndex={takenOver ? 0 : -1}
                style={{ pointerEvents: takenOver ? 'auto' : 'none' }}
                className="block h-[480px] w-full border-0"
              />
            </div>
          ) : (
            <div
              data-testid="provider-live-view-standby"
              className="flex min-h-48 flex-col items-center justify-center gap-2 border p-6 text-center"
              style={{
                borderColor: 'var(--hugo-fill-border)',
                borderRadius: 'var(--hugo-radius-md)',
                backgroundColor: 'var(--hugo-surface-canvas)',
              }}
            >
              <p className="m-0 text-sm font-medium">
                {expired
                  ? 'Live View handoff link expired — click Take over to request a fresh link.'
                  : 'Short-lived Live View URL is fetched only after you take over.'}
              </p>
              <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                The signed URL stays strictly in memory and is cleared as soon as you finish or hand back.
              </p>
            </div>
          )}
        </div>
      </CardContent>

      <CardFooter>
        {!takenOver || expired ? (
          <Button
            data-testid="screen-takeover"
            variant="primary"
            disabled={!canControl || busy}
            onClick={() => void onTakeOver()}
          >
            {busy ? 'Opening Live View…' : 'Take over'}
          </Button>
        ) : (
          <Button
            data-testid="screen-handback"
            variant="default"
            disabled={!canControl || busy}
            onClick={() => void onHandBack()}
          >
            Hand back
          </Button>
        )}
        <Button
          data-testid="signin-finish"
          variant="primary"
          disabled={!canControl || busy}
          onClick={() => void onFinish()}
        >
          Finish sign-in
        </Button>
        <Button
          data-testid="signin-cancel"
          variant="ghost"
          disabled={!canControl || busy}
          onClick={() => void onCancel()}
        >
          Cancel sign-in
        </Button>
      </CardFooter>
    </Card>
  );
}
