import {
  forwardRef,
  useCallback,
  useEffect,
  useImperativeHandle,
  useRef,
  useState,
} from 'react';
import {
  extractActionErrorFromResult,
  extractActionErrorFromThrown,
  type CardActionResult,
  type CardErrorInfo,
} from '../chat/cardAction';
import { Button, StatusPill, type StatusTone } from '../ui';

export type ComputerInputEvent =
  | { kind: 'pointermove'; x: number; y: number }
  | { kind: 'pointerdown'; x: number; y: number; button: number }
  | { kind: 'pointerup'; x: number; y: number; button: number }
  | { kind: 'wheel'; deltaX: number; deltaY: number }
  | { kind: 'keydown'; key: string; code: string; ctrlKey: boolean; metaKey: boolean; shiftKey: boolean; altKey: boolean }
  | { kind: 'keyup'; key: string; code: string };

export type ComputerStreamState = 'connecting' | 'live' | 'disconnected';

export interface ComputerScreenHandle {
  drawFrame: (source: CanvasImageSource) => void;
}

export interface ComputerScreenCanvasProps {
  computerName: string;
  streamState: ComputerStreamState;
  takenOver: boolean;
  width?: number;
  height?: number;
  frameSrc?: string;
  onInput?: (event: ComputerInputEvent) => void;
  onTakeOver?: () => CardActionResult | Promise<CardActionResult>;
  onHandBack?: () => CardActionResult | Promise<CardActionResult>;
  onRestartBrowser?: () => CardActionResult | Promise<CardActionResult>;
  canControl?: boolean;
}

function streamStatus(
  streamState: ComputerStreamState,
  takenOver: boolean,
): { tone: StatusTone; label: string } {
  switch (streamState) {
    case 'connecting':
      return { tone: 'info', label: 'Connecting' };
    case 'disconnected':
      return { tone: 'error', label: 'Disconnected' };
    case 'live':
      return takenOver
        ? { tone: 'warn', label: 'You are in control' }
        : { tone: 'ok', label: 'Bot driving' };
    default: {
      const _exhaustive: never = streamState;
      return _exhaustive;
    }
  }
}

export const ComputerScreenCanvas = forwardRef<ComputerScreenHandle, ComputerScreenCanvasProps>(
  function ComputerScreenCanvas(
    {
      computerName,
      streamState,
      takenOver,
      width = 1280,
      height = 720,
      frameSrc,
      onInput,
      onTakeOver,
      onHandBack,
      onRestartBrowser,
      canControl = true,
    },
    ref,
  ) {
    const canvasRef = useRef<HTMLCanvasElement | null>(null);
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState<CardErrorInfo | null>(null);
    const mountedRef = useRef(true);

    useEffect(() => {
      mountedRef.current = true;
      return () => {
        mountedRef.current = false;
      };
    }, []);

    const drawFrame = useCallback(
      (source: CanvasImageSource) => {
        const canvas = canvasRef.current;
        if (canvas === null) return;
        let ctx: CanvasRenderingContext2D | null = null;
        try {
          ctx = canvas.getContext('2d');
        } catch {
          ctx = null;
        }
        if (ctx === null) return;
        ctx.clearRect(0, 0, canvas.width, canvas.height);
        ctx.drawImage(source, 0, 0, canvas.width, canvas.height);
      },
      [],
    );

    useImperativeHandle(ref, () => ({ drawFrame }), [drawFrame]);

    useEffect(() => {
      if (frameSrc === undefined || frameSrc === '') return;
      let cancelled = false;
      const img = new Image();
      img.onload = () => {
        if (!cancelled) {
          drawFrame(img);
        }
      };
      img.src = frameSrc;
      return () => {
        cancelled = true;
      };
    }, [frameSrc, drawFrame]);

    const runToolbarAction = async (
      fn: (() => CardActionResult | Promise<CardActionResult>) | undefined,
    ) => {
      if (fn === undefined || busy) return;
      setBusy(true);
      setError(null);
      try {
        const result = await fn();
        const errInfo = extractActionErrorFromResult(result);
        if (errInfo !== null && mountedRef.current) {
          setError(errInfo);
        }
      } catch (err: unknown) {
        if (mountedRef.current) {
          setError(extractActionErrorFromThrown(err));
        }
      } finally {
        if (mountedRef.current) {
          setBusy(false);
        }
      }
    };

    const toScaledCoords = (e: React.PointerEvent<HTMLCanvasElement>) => {
      const rect = e.currentTarget.getBoundingClientRect();
      const scaleX = rect.width > 0 ? width / rect.width : 1;
      const scaleY = rect.height > 0 ? height / rect.height : 1;
      return {
        x: Math.round((e.clientX - rect.left) * scaleX),
        y: Math.round((e.clientY - rect.top) * scaleY),
      };
    };

    const { tone, label } = streamStatus(streamState, takenOver);

    return (
      <section
        data-testid="computer-screen"
        className="border overflow-hidden"
        style={{
          backgroundColor: 'var(--hugo-surface-card)',
          borderColor: 'var(--hugo-fill-border)',
          borderRadius: 'var(--hugo-radius-lg)',
        }}
      >
        <div
          className="flex flex-wrap items-center justify-between gap-2 border-b px-3 py-2"
          style={{ borderColor: 'var(--hugo-fill-border)' }}
        >
          <div className="flex items-center gap-2">
            <span className="font-medium">{computerName}</span>
            <StatusPill tone={tone} label={label} />
          </div>

          <div className="flex flex-wrap items-center gap-2">
            {!takenOver && onTakeOver !== undefined && (
              <Button
                data-testid="screen-takeover"
                variant="primary"
                size="sm"
                disabled={!canControl || busy || streamState !== 'live'}
                onClick={() => {
                  void runToolbarAction(onTakeOver);
                }}
              >
                Take over
              </Button>
            )}
            {takenOver && onHandBack !== undefined && (
              <Button
                data-testid="screen-handback"
                variant="default"
                size="sm"
                disabled={!canControl || busy}
                onClick={() => {
                  void runToolbarAction(onHandBack);
                }}
              >
                Hand back
              </Button>
            )}
            {onRestartBrowser !== undefined && (
              <Button
                data-testid="browser-restart"
                variant="outline"
                size="sm"
                disabled={!canControl || busy}
                onClick={() => {
                  void runToolbarAction(onRestartBrowser);
                }}
              >
                Restart browser
              </Button>
            )}
          </div>
        </div>

        {error !== null && (
          <div
            data-testid="live-error"
            role="alert"
            className="border-b px-3 py-2"
            style={{
              backgroundColor: 'var(--hugo-status-error-surface)',
              borderColor: 'var(--hugo-status-error)',
              color: 'var(--hugo-status-error)',
              fontSize: 'var(--hugo-type-caption-size)',
            }}
          >
            {error.message}
          </div>
        )}

        <div
          className="relative flex items-center justify-center p-2"
          style={{ backgroundColor: 'var(--hugo-surface-canvas)' }}
        >
          <canvas
            ref={canvasRef}
            data-testid="computer-screen-canvas"
            width={width}
            height={height}
            tabIndex={takenOver ? 0 : -1}
            aria-label={`${computerName} live screen`}
            className="hugo-focus-ring max-w-full h-auto block"
            style={{
              cursor: takenOver ? 'crosshair' : 'default',
              borderRadius: 'var(--hugo-radius-sm)',
            }}
            onPointerMove={(e) => {
              if (!takenOver || onInput === undefined) return;
              const { x, y } = toScaledCoords(e);
              onInput({ kind: 'pointermove', x, y });
            }}
            onPointerDown={(e) => {
              if (!takenOver || onInput === undefined) return;
              e.currentTarget.focus();
              const { x, y } = toScaledCoords(e);
              onInput({ kind: 'pointerdown', x, y, button: e.button });
            }}
            onPointerUp={(e) => {
              if (!takenOver || onInput === undefined) return;
              const { x, y } = toScaledCoords(e);
              onInput({ kind: 'pointerup', x, y, button: e.button });
            }}
            onWheel={(e) => {
              if (!takenOver || onInput === undefined) return;
              onInput({ kind: 'wheel', deltaX: e.deltaX, deltaY: e.deltaY });
            }}
            onKeyDown={(e) => {
              if (!takenOver || onInput === undefined) return;
              e.preventDefault();
              onInput({
                kind: 'keydown',
                key: e.key,
                code: e.code,
                ctrlKey: e.ctrlKey,
                metaKey: e.metaKey,
                shiftKey: e.shiftKey,
                altKey: e.altKey,
              });
            }}
            onKeyUp={(e) => {
              if (!takenOver || onInput === undefined) return;
              onInput({ kind: 'keyup', key: e.key, code: e.code });
            }}
          />
        </div>
      </section>
    );
  },
);
