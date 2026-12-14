import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useParams } from '@tanstack/react-router';
import { useApiClient } from '../../app/api';
import { useOnlineStatus, usePermissions } from '../../app/auth';
import {
  extractActionErrorFromResult,
  extractActionErrorFromThrown,
} from '../../components/chat';
import {
  ComputerScreenCanvas,
  type ComputerInputEvent,
  type ComputerStreamState,
} from '../../components/live';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
  EntityLabel,
  ScreenState,
  StatusPill,
  type ScreenLifecycleState,
} from '../../components/ui';
import { ProviderLiveViewFrame } from './ProviderLiveViewFrame';
import {
  LiveComputerApiError,
  buildComputerScreenWsUrl,
  buildScreenModifiers,
  cancelSignInAction,
  fetchComputer,
  fetchComputerSignInRequests,
  finishSignInAction,
  isComputerControllableState,
  isPrintableSingleChar,
  liveComputerQueryKeys,
  mapDomKeyToXKeysym,
  mouseButtonName,
  normalizeWheelNotches,
  restartComputerBrowserAction,
  takeOverSignInAction,
  type SignInRequestRecord,
} from './queries';

export interface LiveComputerScreenProps {
  computerId: string;
  /** Optional WebSocket constructor override (used in tests). */
  webSocketFactory?: (url: string) => WebSocket;
}

interface ScreenServerMessage {
  type?: string;
  capability?: string;
  holder?: string;
  fence?: number;
  code?: string;
  message?: string;
  frame?: {
    data?: string;
    format?: string;
    mime_type?: string;
    width?: number;
    height?: number;
  };
}

function computerStateTone(state: string | undefined): 'ok' | 'warn' | 'error' | 'info' {
  switch (state) {
    case 'running':
      return 'ok';
    case 'creating':
      return 'info';
    case 'paused':
    case 'stopped':
      return 'warn';
    case 'gone':
      return 'error';
    default:
      return 'info';
  }
}

export function LiveComputerScreen({
  computerId,
  webSocketFactory,
}: LiveComputerScreenProps) {
  const api = useApiClient();
  const queryClient = useQueryClient();
  const online = useOnlineStatus();
  const { permissionsLoaded, hasPermission } = usePermissions();

  const canRead = hasPermission('computer', 'read');
  const canControl = hasPermission('computer', 'control');
  const canReadSignIn = hasPermission('sign_in', 'read');
  const canWriteSignIn = hasPermission('sign_in', 'write');

  const [streamState, setStreamState] = useState<ComputerStreamState>('connecting');
  const [streamUnreachable, setStreamUnreachable] = useState(false);
  const [takenOver, setTakenOver] = useState(false);
  const [frameSrc, setFrameSrc] = useState<string | undefined>(undefined);
  const [frameSize, setFrameSize] = useState<{ width: number; height: number }>({
    width: 1280,
    height: 720,
  });
  const [leaseFence, setLeaseFence] = useState<number | null>(null);
  const [liveViewUrl, setLiveViewUrl] = useState<string | null>(null);
  const [liveViewExpiresAt, setLiveViewExpiresAt] = useState<string | null>(null);
  const [actionBusy, setActionBusy] = useState(false);
  const [actionError, setActionError] = useState<string | null>(null);
  const [statusNotice, setStatusNotice] = useState<string | null>(null);
  const [restartNotice, setRestartNotice] = useState<string | null>(null);
  const [wsReconnectNonce, setWsReconnectNonce] = useState(0);

  const wsRef = useRef<WebSocket | null>(null);
  const lastPointerPosRef = useRef<{ x: number; y: number }>({ x: 0, y: 0 });
  const pressedKeysymsRef = useRef<Set<string>>(new Set());

  const computerQuery = useQuery({
    queryKey: liveComputerQueryKeys.computer(computerId),
    queryFn: ({ signal }) => fetchComputer(api, computerId, signal),
    enabled: permissionsLoaded && canRead,
    retry: false,
  });

  const signInQuery = useQuery({
    queryKey: liveComputerQueryKeys.signInRequests(computerId),
    queryFn: ({ signal }) => fetchComputerSignInRequests(api, computerId, signal),
    enabled: permissionsLoaded && canRead && canReadSignIn,
    retry: false,
  });

  const computer = computerQuery.data;
  const loadedComputerId = computer?.id ?? '';
  const loadedComputerState = computer?.state ?? '';
  const signInRequests = signInQuery.data ?? [];
  const activeSignIn: SignInRequestRecord | null = useMemo(
    () =>
      signInRequests.find(
        (req) => req.status === 'taken_over' || req.status === 'pending' || req.status === undefined,
      ) ?? null,
    [signInRequests],
  );

  const effectiveActiveSignIn: SignInRequestRecord | null = useMemo(() => {
    if (!activeSignIn) return null;
    if (!liveViewExpiresAt) return activeSignIn;
    return {
      ...activeSignIn,
      live_view_expires_at: liveViewExpiresAt,
    };
  }, [activeSignIn, liveViewExpiresAt]);

  const isProviderLiveView = activeSignIn?.handoff_mode === 'provider_live_view';
  const computerOffline = !isComputerControllableState(loadedComputerState);

  // Clear sensitive in-memory live_view_url on unmount or when sign-in request changes.
  useEffect(() => {
    return () => {
      setLiveViewUrl(null);
      setLiveViewExpiresAt(null);
    };
  }, [activeSignIn?.id]);

  // Connect to the live computer screen WebSocket in view mode when using box screencast.
  useEffect(() => {
    if (
      !permissionsLoaded ||
      !canRead ||
      !online ||
      !loadedComputerId ||
      computerOffline ||
      isProviderLiveView
    ) {
      if (wsRef.current) {
        wsRef.current.close();
        wsRef.current = null;
      }
      setStreamState('disconnected');
      setTakenOver(false);
      pressedKeysymsRef.current.clear();
      return;
    }

    const factory =
      webSocketFactory ??
      (typeof WebSocket !== 'undefined' ? (url: string) => new WebSocket(url) : null);
    if (!factory) {
      setStreamState('disconnected');
      return;
    }

    let disposed = false;
    let receivedReady = false;
    setStreamState('connecting');
    setStreamUnreachable(false);

    let socket: WebSocket;
    try {
      socket = factory(buildComputerScreenWsUrl(computerId));
    } catch {
      setStreamState('disconnected');
      setStreamUnreachable(true);
      return;
    }
    wsRef.current = socket;

    socket.onopen = () => {
      if (disposed) return;
      setStreamState('live');
    };

    socket.onmessage = (event: MessageEvent) => {
      if (disposed || typeof event.data !== 'string') return;
      let msg: ScreenServerMessage;
      try {
        msg = JSON.parse(event.data) as ScreenServerMessage;
      } catch {
        return;
      }
      switch (msg.type) {
        case 'ready':
          receivedReady = true;
          setStreamUnreachable(false);
          setStreamState('live');
          if (msg.capability === 'control') {
            setTakenOver(true);
          }
          if (typeof msg.fence === 'number') {
            setLeaseFence(msg.fence);
          }
          break;
        case 'frame':
          receivedReady = true;
          setStreamUnreachable(false);
          setStreamState('live');
          if (msg.frame?.width && msg.frame.width > 0 && msg.frame.height && msg.frame.height > 0) {
            setFrameSize({ width: msg.frame.width, height: msg.frame.height });
          }
          if (msg.frame?.data) {
            const mime = msg.frame.format
              ? `image/${msg.frame.format}`
              : (msg.frame.mime_type ?? 'image/png');
            setFrameSrc(`data:${mime};base64,${msg.frame.data}`);
          }
          break;
        case 'takeover_ack':
          receivedReady = true;
          setTakenOver(true);
          if (typeof msg.fence === 'number') {
            setLeaseFence(msg.fence);
          }
          setStatusNotice('Human takeover active — pointer and keyboard input are forwarded.');
          setActionError(null);
          break;
        case 'handback_ack':
          setTakenOver(false);
          pressedKeysymsRef.current.clear();
          setStatusNotice('Control handed back — bot resumed.');
          break;
        case 'error':
          setActionError(msg.message ?? `Screen control error (${msg.code ?? 'error'}).`);
          if (msg.code === 'lease_lost' || msg.code === 'forbidden') {
            setTakenOver(false);
            pressedKeysymsRef.current.clear();
          }
          break;
        default:
          break;
      }
    };

    socket.onerror = () => {
      if (disposed) return;
      setStreamState('disconnected');
    };

    socket.onclose = () => {
      if (disposed) return;
      setStreamState('disconnected');
      setTakenOver(false);
      pressedKeysymsRef.current.clear();
      if (!receivedReady) {
        setStreamUnreachable(true);
      }
    };

    return () => {
      disposed = true;
      wsRef.current = null;
      pressedKeysymsRef.current.clear();
      try {
        socket.close();
      } catch {
        // Ignore close errors during teardown.
      }
    };
  }, [
    permissionsLoaded,
    canRead,
    online,
    loadedComputerId,
    loadedComputerState,
    computerOffline,
    isProviderLiveView,
    computerId,
    webSocketFactory,
    wsReconnectNonce,
  ]);

  const sendWsPayload = useCallback((payload: Record<string, unknown>): boolean => {
    const socket = wsRef.current;
    if (!socket || socket.readyState !== WebSocket.OPEN) {
      return false;
    }
    try {
      socket.send(JSON.stringify(payload));
      return true;
    } catch {
      return false;
    }
  }, []);

  const handleCanvasInput = useCallback(
    (event: ComputerInputEvent) => {
      if (!takenOver || !canControl) return;
      switch (event.kind) {
        case 'pointermove': {
          const x = Math.max(0, Math.round(event.x));
          const y = Math.max(0, Math.round(event.y));
          lastPointerPosRef.current = { x, y };
          sendWsPayload({
            type: 'input',
            kind: 'mouse_move',
            x,
            y,
          });
          break;
        }
        case 'pointerdown': {
          const x = Math.max(0, Math.round(event.x));
          const y = Math.max(0, Math.round(event.y));
          lastPointerPosRef.current = { x, y };
          sendWsPayload({
            type: 'input',
            kind: 'mouse_down',
            x,
            y,
            button: mouseButtonName(event.button),
          });
          break;
        }
        case 'pointerup': {
          const x = Math.max(0, Math.round(event.x));
          const y = Math.max(0, Math.round(event.y));
          lastPointerPosRef.current = { x, y };
          sendWsPayload({
            type: 'input',
            kind: 'mouse_up',
            x,
            y,
            button: mouseButtonName(event.button),
          });
          break;
        }
        case 'wheel': {
          const delta_x = normalizeWheelNotches(event.deltaX);
          const delta_y = normalizeWheelNotches(event.deltaY);
          if (delta_x === 0 && delta_y === 0) break;
          sendWsPayload({
            type: 'input',
            kind: 'wheel',
            x: lastPointerPosRef.current.x,
            y: lastPointerPosRef.current.y,
            delta_x,
            delta_y,
          });
          break;
        }
        case 'keydown': {
          if (
            isPrintableSingleChar(event.key) &&
            !event.ctrlKey &&
            !event.metaKey &&
            !event.altKey
          ) {
            sendWsPayload({
              type: 'input',
              kind: 'type',
              text: event.key,
            });
            break;
          }
          const keysym = mapDomKeyToXKeysym(event.key);
          if (!keysym) break;
          pressedKeysymsRef.current.add(keysym);
          sendWsPayload({
            type: 'input',
            kind: 'key_down',
            key: keysym,
            modifiers: buildScreenModifiers(event),
          });
          break;
        }
        case 'keyup': {
          const keysym = mapDomKeyToXKeysym(event.key);
          if (!keysym || !pressedKeysymsRef.current.has(keysym)) break;
          pressedKeysymsRef.current.delete(keysym);
          sendWsPayload({
            type: 'input',
            kind: 'key_up',
            key: keysym,
          });
          break;
        }
        default: {
          const _exhaustive: never = event;
          return _exhaustive;
        }
      }
    },
    [takenOver, canControl, sendWsPayload],
  );

  const handleTakeOverBox = useCallback(async () => {
    if (!canControl) {
      return {
        response: { status: 403 },
        error: { detail: 'Control permission required to take over this computer.' },
      };
    }
    setActionError(null);
    if (activeSignIn?.id && canWriteSignIn) {
      const res = await takeOverSignInAction(api, activeSignIn.id, {
        handoff_mode: activeSignIn.handoff_mode ?? 'box_screencast',
      });
      if (res.response.status >= 400) {
        return res;
      }
      void queryClient.invalidateQueries({
        queryKey: liveComputerQueryKeys.signInRequests(computerId),
      });
    }
    const sent = sendWsPayload({ type: 'takeover', force: false });
    if (!sent) {
      return {
        response: { status: 503 },
        error: { detail: 'Live screen stream is not connected.' },
      };
    }
    // Wait for server `takeover_ack` before flipping `takenOver` to true.
    return { response: { status: 200 } };
  }, [api, activeSignIn, canControl, canWriteSignIn, computerId, queryClient, sendWsPayload]);

  const handleHandBackBox = useCallback(async () => {
    if (!canControl) {
      return {
        response: { status: 403 },
        error: { detail: 'Control permission required.' },
      };
    }
    const sent = sendWsPayload({ type: 'handback' });
    setLiveViewUrl(null);
    setLiveViewExpiresAt(null);
    if (!sent) {
      setTakenOver(false);
      pressedKeysymsRef.current.clear();
      setStatusNotice('Control handed back — bot resumed.');
    }
    return { response: { status: 200 } };
  }, [canControl, sendWsPayload]);

  const handleTakeOverProvider = useCallback(async () => {
    if (!activeSignIn?.id || !canWriteSignIn) {
      setActionError('Sign-in write permission (sign_in:write) is required to take over this sign-in session.');
      return;
    }
    setActionBusy(true);
    setActionError(null);
    setStatusNotice(null);
    try {
      const res = await takeOverSignInAction(api, activeSignIn.id, {
        handoff_mode: 'provider_live_view',
      });
      if (res.response.status >= 400 || !res.data) {
        const errInfo = extractActionErrorFromResult(res);
        setActionError(errInfo?.message ?? `Takeover failed (HTTP ${res.response.status}).`);
      } else {
        setLiveViewUrl(res.data.live_view_url ?? null);
        setLiveViewExpiresAt(res.data.live_view_expires_at ?? null);
        setTakenOver(true);
        setStatusNotice('Managed browser Live View connected.');
        void queryClient.invalidateQueries({
          queryKey: liveComputerQueryKeys.signInRequests(computerId),
        });
      }
    } catch (err: unknown) {
      setActionError(extractActionErrorFromThrown(err).message);
    } finally {
      setActionBusy(false);
    }
  }, [api, activeSignIn, canWriteSignIn, computerId, queryClient]);

  const handleHandBackProvider = useCallback(async () => {
    setLiveViewUrl(null);
    setLiveViewExpiresAt(null);
    setTakenOver(false);
    setStatusNotice('Control handed back — Live View disconnected.');
  }, []);

  const handleFinishSignIn = useCallback(async () => {
    if (activeSignIn?.id) {
      if (!canWriteSignIn) {
        setActionError('Sign-in write permission (sign_in:write) is required to finish sign-in.');
        return;
      }
    } else if (!canControl) {
      setActionError('Control permission (computer:control) is required to hand back control.');
      return;
    }
    setActionBusy(true);
    setActionError(null);
    try {
      if (activeSignIn?.id) {
        const res = await finishSignInAction(api, activeSignIn.id, {
          note: 'Completed sign-in from Live computer view',
        });
        if (res.response.status >= 400) {
          const errInfo = extractActionErrorFromResult(res);
          setActionError(errInfo?.message ?? `Finish sign-in failed (HTTP ${res.response.status}).`);
          return;
        }
        setLiveViewUrl(null);
        setLiveViewExpiresAt(null);
        setTakenOver(false);
        sendWsPayload({ type: 'handback' });
        setStatusNotice(
          res.queued
            ? 'Sign-in finished — queued for bot reconnect.'
            : 'Sign-in finished — bot resumed.',
        );
        void queryClient.invalidateQueries({
          queryKey: liveComputerQueryKeys.signInRequests(computerId),
        });
      } else {
        sendWsPayload({ type: 'handback' });
        setTakenOver(false);
        setStatusNotice('Sign-in finished — control handed back to bot.');
      }
    } catch (err: unknown) {
      setActionError(extractActionErrorFromThrown(err).message);
    } finally {
      setActionBusy(false);
    }
  }, [api, activeSignIn, canControl, canWriteSignIn, computerId, queryClient, sendWsPayload]);

  const handleCancelSignIn = useCallback(async () => {
    if (!activeSignIn?.id || !canWriteSignIn) {
      setActionError('Sign-in write permission (sign_in:write) is required to cancel sign-in.');
      return;
    }
    setActionBusy(true);
    setActionError(null);
    try {
      const res = await cancelSignInAction(api, activeSignIn.id, {
        reason: 'Cancelled by user from Live computer view',
      });
      if (res.response.status >= 400) {
        const errInfo = extractActionErrorFromResult(res);
        setActionError(errInfo?.message ?? `Cancel sign-in failed (HTTP ${res.response.status}).`);
        return;
      }
      setLiveViewUrl(null);
      setLiveViewExpiresAt(null);
      setTakenOver(false);
      sendWsPayload({ type: 'handback' });
      setStatusNotice('Sign-in cancelled — bot notified.');
      void queryClient.invalidateQueries({
        queryKey: liveComputerQueryKeys.signInRequests(computerId),
      });
    } catch (err: unknown) {
      setActionError(extractActionErrorFromThrown(err).message);
    } finally {
      setActionBusy(false);
    }
  }, [api, activeSignIn, canWriteSignIn, computerId, queryClient, sendWsPayload]);

  const handleRestartBrowser = useCallback(async () => {
    if (!canControl) {
      const msg = 'Control permission required to restart the browser.';
      setActionError(msg);
      return {
        response: { status: 403 },
        error: { detail: msg },
      };
    }
    setActionBusy(true);
    setRestartNotice(null);
    setActionError(null);
    try {
      const res = await restartComputerBrowserAction(api, computerId, {
        reason: 'Manual restart from Live computer screen',
      });
      if (res.response.status >= 400) {
        const errInfo = extractActionErrorFromResult(res);
        setActionError(
          errInfo?.message ?? `Failed to restart browser (HTTP ${res.response.status}).`,
        );
      } else if (res.data) {
        setRestartNotice(
          res.data.throttled
            ? `Browser restart throttled${res.data.next_allowed_at ? ` until ${res.data.next_allowed_at}` : ''}.`
            : 'Chrome restarted on the same persistent profile.',
        );
      }
      return res;
    } catch (err: unknown) {
      const errInfo = extractActionErrorFromThrown(err);
      setActionError(errInfo.message);
      return {
        response: { status: 500 },
        error: { detail: errInfo.message },
      };
    } finally {
      setActionBusy(false);
    }
  }, [api, canControl, computerId]);

  const queryError = computerQuery.error;
  const isApiOffline = queryError instanceof LiveComputerApiError && queryError.offline;

  let lifecycle: ScreenLifecycleState = 'ready';
  if (!permissionsLoaded || computerQuery.isPending) {
    lifecycle = 'loading';
  } else if (!canRead) {
    lifecycle = 'error';
  } else if ((!online || isApiOffline) && !computer) {
    lifecycle = 'offline';
  } else if (queryError && !computer) {
    lifecycle = 'error';
  } else if (!computer) {
    lifecycle = 'empty';
  } else if ((computerOffline || streamUnreachable) && !isProviderLiveView) {
    lifecycle = 'offline';
  }

  const errorMessage = !canRead
    ? 'You do not have permission to view this live computer.'
    : queryError instanceof Error
      ? queryError.message
      : 'Unable to load computer.';

  return (
    <section
      data-testid="screen-live-computer"
      className="mx-auto w-full max-w-5xl space-y-4"
    >
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">
            {computer?.name ? `Live computer · ${computer.name}` : 'Live computer'}
          </h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Computer{' '}
            <EntityLabel
              id={computerId}
              displayName={computer?.name}
              fallbackLabel="Companion computer"
            />
            {computer?.provider ? ` · Provider: ${computer.provider}` : ''}
            {leaseFence !== null ? ` · Fence #${leaseFence}` : ''}
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {computer?.state && (
            <StatusPill
              data-testid="computer-state-pill"
              tone={computerStateTone(computer.state)}
              label={`State: ${computer.state}`}
            />
          )}
          {!online && <StatusPill tone="warn" label="Offline" />}
          {permissionsLoaded && !canControl && (
            <StatusPill
              data-testid="live-readonly-pill"
              tone="idle"
              label="View-only (computer:control required)"
            />
          )}
          {isProviderLiveView && canControl && (
            <Button
              data-testid="browser-restart"
              variant="outline"
              size="sm"
              disabled={actionBusy}
              onClick={() => void handleRestartBrowser()}
            >
              Restart browser
            </Button>
          )}
        </div>
      </header>

      {restartNotice && (
        <div
          data-testid="browser-restart-status"
          role="status"
          className="border px-3 py-2 text-xs"
          style={{
            backgroundColor: 'var(--hugo-status-ok-surface)',
            borderColor: 'var(--hugo-status-ok)',
            color: 'var(--hugo-status-ok)',
            borderRadius: 'var(--hugo-radius-sm)',
          }}
        >
          {restartNotice}
        </div>
      )}

      <ScreenState
        state={lifecycle}
        emptyTitle="Computer not found"
        emptyDescription="This computer is not registered or has been removed."
        errorMessage={errorMessage}
        onRetry={canRead ? () => void computerQuery.refetch() : undefined}
        retryTestId="live-computer-retry"
      >
        <div className="space-y-4">
          {lifecycle === 'offline' && canRead && (
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                {streamUnreachable
                  ? 'Companion screen stream is unreachable.'
                  : 'Computer is not running. Start or wake the companion, then retry.'}
              </span>
              <Button
                data-testid="live-computer-retry"
                size="sm"
                variant="outline"
                onClick={() => {
                  setStreamUnreachable(false);
                  setWsReconnectNonce((n) => n + 1);
                  void computerQuery.refetch();
                }}
              >
                Retry
              </Button>
            </div>
          )}
          {isProviderLiveView && effectiveActiveSignIn ? (
            <ProviderLiveViewFrame
              request={effectiveActiveSignIn}
              liveViewUrl={liveViewUrl}
              takenOver={takenOver}
              busy={actionBusy}
              canControl={canWriteSignIn}
              errorMessage={actionError}
              statusNotice={statusNotice}
              onTakeOver={handleTakeOverProvider}
              onHandBack={handleHandBackProvider}
              onFinish={handleFinishSignIn}
              onCancel={handleCancelSignIn}
            />
          ) : (
            <>
              {(activeSignIn || takenOver) && (
                <Card data-testid="signin-handoff-panel">
                  <CardHeader>
                    <div>
                      <CardTitle>
                        {activeSignIn
                          ? `Sign-in requested for ${activeSignIn.site ?? 'site'}`
                          : 'Manual takeover session'}
                      </CardTitle>
                      <CardDescription>
                        {activeSignIn?.reason ??
                          'Complete any interactive sign-in on the live screen below, then click Finish sign-in to resume the bot.'}
                      </CardDescription>
                    </div>
                    <StatusPill
                      tone={takenOver ? 'warn' : 'info'}
                      label={takenOver ? 'Human driving' : 'Waiting for sign-in'}
                    />
                  </CardHeader>
                  {actionError && (
                    <CardContent>
                      <div
                        data-testid="signin-error"
                        role="alert"
                        className="border px-3 py-2 text-xs"
                        style={{
                          backgroundColor: 'var(--hugo-status-error-surface)',
                          borderColor: 'var(--hugo-status-error)',
                          color: 'var(--hugo-status-error)',
                          borderRadius: 'var(--hugo-radius-sm)',
                        }}
                      >
                        {actionError}
                      </div>
                    </CardContent>
                  )}
                  <CardFooter>
                    <Button
                      data-testid="signin-finish"
                      variant="primary"
                      size="sm"
                      disabled={
                        (activeSignIn?.id ? !canWriteSignIn : !canControl) || actionBusy
                      }
                      onClick={() => void handleFinishSignIn()}
                    >
                      {actionBusy ? 'Finishing…' : 'Finish sign-in'}
                    </Button>
                    {activeSignIn?.id && (
                      <Button
                        data-testid="signin-cancel"
                        variant="ghost"
                        size="sm"
                        disabled={!canWriteSignIn || actionBusy}
                        onClick={() => void handleCancelSignIn()}
                      >
                        Cancel sign-in
                      </Button>
                    )}
                  </CardFooter>
                </Card>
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

              <ComputerScreenCanvas
                computerName={computer?.name ?? computerId}
                streamState={streamState}
                takenOver={takenOver}
                width={frameSize.width}
                height={frameSize.height}
                frameSrc={frameSrc}
                canControl={canControl}
                onInput={handleCanvasInput}
                onTakeOver={handleTakeOverBox}
                onHandBack={handleHandBackBox}
                onRestartBrowser={handleRestartBrowser}
              />

              {streamState === 'disconnected' && online && !computerOffline && (
                <div className="flex items-center justify-between gap-2 text-xs">
                  <span style={{ color: 'var(--hugo-ink-secondary)' }}>
                    {streamUnreachable
                      ? 'Companion live screen is currently unreachable.'
                      : 'Live screen stream disconnected.'}
                  </span>
                  <Button
                    data-testid="screen-reconnect"
                    size="sm"
                    variant="outline"
                    onClick={() => setWsReconnectNonce((n) => n + 1)}
                  >
                    Reconnect stream
                  </Button>
                </div>
              )}
            </>
          )}
        </div>
      </ScreenState>
    </section>
  );
}

export function LiveComputerRoute() {
  const params = useParams({ strict: false }) as { computerId?: string };
  const computerId = params.computerId ?? '01J0SEED000000000000CMP001';
  return <LiveComputerScreen key={computerId} computerId={computerId} />;
}
