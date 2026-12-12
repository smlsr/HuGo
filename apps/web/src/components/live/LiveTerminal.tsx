import {
  forwardRef,
  useEffect,
  useImperativeHandle,
  useRef,
  useState,
} from 'react';
import { FitAddon } from '@xterm/addon-fit';
import { Terminal, type ITheme } from '@xterm/xterm';
import '@xterm/xterm/css/xterm.css';
import { Button, Input, StatusPill, type StatusTone } from '../ui';

export type TerminalConnectionState = 'connecting' | 'connected' | 'disconnected';

export interface LiveTerminalHandle {
  write: (data: string) => void;
  clear: () => void;
  fit: () => void;
}

export interface LiveTerminalProps {
  title?: string;
  connectionState?: TerminalConnectionState;
  initialOutput?: string;
  onInput?: (data: string) => void;
  onResize?: (cols: number, rows: number) => void;
  readOnly?: boolean;
}

function readTokenVar(name: string, fallback: string): string {
  if (typeof window === 'undefined' || typeof document === 'undefined') {
    return fallback;
  }
  const value = getComputedStyle(document.documentElement).getPropertyValue(name).trim();
  return value !== '' ? value : fallback;
}

function resolveXtermTheme(): ITheme {
  return {
    background: readTokenVar('--hugo-surface-canvas', '#0F1115'),
    foreground: readTokenVar('--hugo-ink-primary', '#E8EAF0'),
    cursor: readTokenVar('--hugo-identity-teal', '#18D4C2'),
    selectionBackground: readTokenVar('--hugo-fill-control-active', '#3D4660'),
    black: readTokenVar('--hugo-surface-canvas', '#0F1115'),
    red: readTokenVar('--hugo-status-error', '#F87171'),
    green: readTokenVar('--hugo-status-ok', '#2DD488'),
    yellow: readTokenVar('--hugo-status-warn', '#F5B841'),
    blue: readTokenVar('--hugo-status-info', '#60A5FA'),
    cyan: readTokenVar('--hugo-identity-teal', '#18D4C2'),
    white: readTokenVar('--hugo-ink-primary', '#E8EAF0'),
  };
}

function connectionPill(state: TerminalConnectionState): { tone: StatusTone; label: string } {
  switch (state) {
    case 'connecting':
      return { tone: 'info', label: 'Connecting' };
    case 'connected':
      return { tone: 'ok', label: 'Connected' };
    case 'disconnected':
      return { tone: 'error', label: 'Disconnected' };
    default: {
      const _exhaustive: never = state;
      return _exhaustive;
    }
  }
}

export const LiveTerminal = forwardRef<LiveTerminalHandle, LiveTerminalProps>(
  function LiveTerminal(
    {
      title = 'Terminal',
      connectionState = 'connected',
      initialOutput = '',
      onInput,
      onResize,
      readOnly = false,
    },
    ref,
  ) {
    const containerRef = useRef<HTMLDivElement | null>(null);
    const terminalRef = useRef<Terminal | null>(null);
    const fitAddonRef = useRef<FitAddon | null>(null);
    const onInputRef = useRef(onInput);
    const onResizeRef = useRef(onResize);
    const [fallbackBuffer, setFallbackBuffer] = useState(initialOutput);
    const [xtermReady, setXtermReady] = useState(false);
    const [commandLine, setCommandLine] = useState('');

    onInputRef.current = onInput;
    onResizeRef.current = onResize;

    useEffect(() => {
      const host = containerRef.current;
      if (host === null || typeof window === 'undefined' || typeof window.matchMedia !== 'function') {
        return;
      }

      let term: Terminal | null = null;
      let fitAddon: FitAddon | null = null;
      let resizeObserver: ResizeObserver | null = null;

      try {
        const fontSizeRaw = Number.parseFloat(readTokenVar('--hugo-type-mono-size', '13'));
        term = new Terminal({
          cursorBlink: !readOnly,
          disableStdin: readOnly,
          fontFamily: readTokenVar(
            '--hugo-type-font-mono',
            'JetBrains Mono, ui-monospace, monospace',
          ),
          fontSize: Number.isFinite(fontSizeRaw) ? fontSizeRaw : 13,
          theme: resolveXtermTheme(),
        });
        fitAddon = new FitAddon();
        term.loadAddon(fitAddon);
        term.open(host);
        fitAddon.fit();

        if (initialOutput !== '') {
          term.write(initialOutput);
        }

        term.onData((data) => {
          if (!readOnly) {
            onInputRef.current?.(data);
          }
        });
        term.onResize(({ cols, rows }) => {
          onResizeRef.current?.(cols, rows);
        });

        terminalRef.current = term;
        fitAddonRef.current = fitAddon;
        setXtermReady(true);

        if (typeof ResizeObserver !== 'undefined') {
          resizeObserver = new ResizeObserver(() => {
            try {
              fitAddon?.fit();
            } catch {
              // Ignore transient zero-dimension layout ticks during unmount/hidden tab.
            }
          });
          resizeObserver.observe(host);
        }
      } catch {
        term?.dispose();
        terminalRef.current = null;
        fitAddonRef.current = null;
        setXtermReady(false);
      }

      return () => {
        resizeObserver?.disconnect();
        term?.dispose();
        terminalRef.current = null;
        fitAddonRef.current = null;
      };
    }, [initialOutput, readOnly]);

    useImperativeHandle(
      ref,
      () => ({
        write: (data: string) => {
          terminalRef.current?.write(data);
          setFallbackBuffer((prev) => {
            const next = prev + data;
            return next.length > 65536 ? next.slice(next.length - 65536) : next;
          });
        },
        clear: () => {
          terminalRef.current?.clear();
          setFallbackBuffer('');
        },
        fit: () => {
          try {
            fitAddonRef.current?.fit();
          } catch {
            // Safe no-op when container is unmounted or headless.
          }
        },
      }),
      [],
    );

    const submitLine = () => {
      if (readOnly || commandLine === '') return;
      const line = `${commandLine}\n`;
      onInputRef.current?.(line);
      setCommandLine('');
    };

    const pill = connectionPill(connectionState);

    return (
      <section
        data-testid="live-terminal"
        className="border overflow-hidden"
        style={{
          backgroundColor: 'var(--hugo-surface-card)',
          borderColor: 'var(--hugo-fill-border)',
          borderRadius: 'var(--hugo-radius-lg)',
        }}
      >
        <div
          className="flex items-center justify-between gap-2 border-b px-3 py-2"
          style={{ borderColor: 'var(--hugo-fill-border)' }}
        >
          <span className="font-medium">{title}</span>
          <StatusPill tone={pill.tone} label={pill.label} />
        </div>

        <div
          ref={containerRef}
          data-testid="xterm-container"
          className="min-h-48 w-full p-2"
          style={{
            backgroundColor: 'var(--hugo-surface-canvas)',
            fontFamily: 'var(--hugo-type-font-mono)',
            fontSize: 'var(--hugo-type-mono-size)',
          }}
        />
        <pre
          data-testid="term-output"
          aria-live="polite"
          className={xtermReady ? 'sr-only' : 'm-0 whitespace-pre-wrap px-2 pb-2'}
          style={{
            color: 'var(--hugo-ink-primary)',
            fontFamily: 'var(--hugo-type-font-mono)',
            fontSize: 'var(--hugo-type-mono-size)',
          }}
        >
          {fallbackBuffer}
        </pre>

        <div
          className="flex items-center gap-2 border-t p-2"
          style={{ borderColor: 'var(--hugo-fill-border)' }}
        >
          <Input
            data-testid="term-input"
            aria-label="Terminal command input"
            placeholder="Run command…"
            value={commandLine}
            disabled={readOnly || connectionState !== 'connected'}
            onChange={(e) => setCommandLine(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter') {
                e.preventDefault();
                submitLine();
              }
            }}
            style={{ fontFamily: 'var(--hugo-type-font-mono)' }}
          />
          <Button
            data-testid="term-send"
            size="sm"
            variant="default"
            disabled={readOnly || connectionState !== 'connected' || commandLine === ''}
            onClick={submitLine}
          >
            Run
          </Button>
        </div>
      </section>
    );
  },
);
