import { useCallback, useEffect, useRef, useState } from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useParams } from '@tanstack/react-router';
import { useApiClient } from '../../app/api';
import { PermissionGate, useOnlineStatus, usePermissions } from '../../app/auth';
import {
  extractActionErrorFromResult,
  extractActionErrorFromThrown,
} from '../../components/chat';
import {
  LiveTerminal,
  type LiveTerminalHandle,
  type TerminalConnectionState,
} from '../../components/live';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  Input,
  ScreenState,
  StatusPill,
  type ScreenLifecycleState,
} from '../../components/ui';
import {
  TerminalFilesApiError,
  buildComputerTerminalWsUrl,
  decodeTerminalChunk,
  fetchComputerFileContent,
  fetchComputerFiles,
  fetchComputerProcesses,
  fetchToolsComputer,
  joinPosixPath,
  killComputerProcessAction,
  parentPosixPath,
  terminalFilesQueryKeys,
  writeComputerFileContent,
  type ComputerFileContent,
  type ComputerFileEntry,
} from './queries';

export interface TerminalFilesScreenProps {
  computerId: string;
  /** Optional WebSocket constructor override (used in tests). */
  webSocketFactory?: (url: string) => WebSocket;
}

interface TerminalServerMessage {
  type?: string;
  data?: string;
  encoding?: string;
  exit_code?: number;
  reason?: string;
  code?: string;
  message?: string;
}

function isComputerOfflineState(state: string | undefined): boolean {
  return state === 'stopped' || state === 'paused' || state === 'gone';
}

function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

export function TerminalFilesScreen({
  computerId,
  webSocketFactory,
}: TerminalFilesScreenProps) {
  const api = useApiClient();
  const queryClient = useQueryClient();
  const online = useOnlineStatus();
  const { permissionsLoaded, hasPermission } = usePermissions();

  const canControl = hasPermission('computer', 'control');

  const termRef = useRef<LiveTerminalHandle | null>(null);
  const wsRef = useRef<WebSocket | null>(null);

  const [termState, setTermState] = useState<TerminalConnectionState>('connecting');
  const [termError, setTermError] = useState<string | null>(null);
  const [currentDir, setCurrentDir] = useState<string>('.');
  const [openedFile, setOpenedFile] = useState<ComputerFileContent | null>(null);
  const [fileLoadingPath, setFileLoadingPath] = useState<string | null>(null);
  const [fileError, setFileError] = useState<string | null>(null);

  const [uploadName, setUploadName] = useState<string>('');
  const [uploadContent, setUploadContent] = useState<string>('');
  const [uploadPending, setUploadPending] = useState<boolean>(false);
  const [uploadStatus, setUploadStatus] = useState<string | null>(null);
  const [uploadError, setUploadError] = useState<string | null>(null);

  const [killingPid, setKillingPid] = useState<number | null>(null);
  const [killedPids, setKilledPids] = useState<ReadonlySet<number>>(() => new Set());
  const [procStatus, setProcStatus] = useState<string | null>(null);
  const [procError, setProcError] = useState<string | null>(null);

  const computerQuery = useQuery({
    queryKey: terminalFilesQueryKeys.computer(computerId),
    queryFn: ({ signal }) => fetchToolsComputer(api, computerId, signal),
    enabled: permissionsLoaded && canControl,
    retry: false,
  });

  const computer = computerQuery.data;
  const computerOffline = isComputerOfflineState(computer?.state);

  const filesQuery = useQuery({
    queryKey: terminalFilesQueryKeys.files(computerId, currentDir),
    queryFn: ({ signal }) => fetchComputerFiles(api, computerId, currentDir, signal),
    enabled: permissionsLoaded && canControl && Boolean(computer) && !computerOffline,
    retry: false,
  });

  const processesQuery = useQuery({
    queryKey: terminalFilesQueryKeys.processes(computerId),
    queryFn: ({ signal }) => fetchComputerProcesses(api, computerId, signal),
    enabled: permissionsLoaded && canControl && Boolean(computer) && !computerOffline,
    retry: false,
  });

  // Connect PTY WebSocket stream when computer is online and user has control permission.
  useEffect(() => {
    if (!permissionsLoaded || !canControl || !online || !computer || computerOffline) {
      if (wsRef.current) {
        wsRef.current.close();
        wsRef.current = null;
      }
      setTermState('disconnected');
      return;
    }

    const factory =
      webSocketFactory ??
      (typeof WebSocket !== 'undefined' ? (url: string) => new WebSocket(url) : null);
    if (!factory) {
      setTermState('disconnected');
      return;
    }

    let disposed = false;
    setTermState('connecting');
    setTermError(null);

    let socket: WebSocket;
    try {
      socket = factory(buildComputerTerminalWsUrl(computerId));
    } catch {
      setTermState('disconnected');
      return;
    }
    wsRef.current = socket;

    socket.onopen = () => {
      if (disposed) return;
      setTermState('connected');
    };

    socket.onmessage = (event: MessageEvent) => {
      if (disposed || typeof event.data !== 'string') return;
      let msg: TerminalServerMessage;
      try {
        msg = JSON.parse(event.data) as TerminalServerMessage;
      } catch {
        termRef.current?.write(event.data);
        return;
      }
      switch (msg.type) {
        case 'started':
          setTermState('connected');
          break;
        case 'output':
          if (msg.data) {
            termRef.current?.write(decodeTerminalChunk(msg.data, msg.encoding));
          }
          break;
        case 'exit':
          termRef.current?.write(
            `\r\n[session exited: code ${msg.exit_code ?? 0}${msg.reason ? ` (${msg.reason})` : ''}]\r\n`,
          );
          setTermState('disconnected');
          break;
        case 'error':
          setTermError(msg.message ?? `Terminal error (${msg.code ?? 'error'}).`);
          break;
        default:
          break;
      }
    };

    socket.onerror = () => {
      if (disposed) return;
      setTermState('disconnected');
      setTermError('Terminal stream connection lost.');
    };

    socket.onclose = () => {
      if (disposed) return;
      setTermState('disconnected');
    };

    return () => {
      disposed = true;
      wsRef.current = null;
      try {
        socket.close();
      } catch {
        // Ignore teardown errors.
      }
    };
  }, [permissionsLoaded, canControl, online, computer, computerOffline, computerId, webSocketFactory]);

  const handleTermInput = useCallback((data: string) => {
    const socket = wsRef.current;
    if (!socket || socket.readyState !== WebSocket.OPEN) {
      return;
    }
    socket.send(
      JSON.stringify({
        type: 'input',
        data,
        encoding: 'utf8',
      }),
    );
  }, []);

  const handleTermResize = useCallback((cols: number, rows: number) => {
    const socket = wsRef.current;
    if (!socket || socket.readyState !== WebSocket.OPEN) {
      return;
    }
    socket.send(JSON.stringify({ type: 'resize', cols, rows }));
  }, []);

  const handleOpenEntry = async (entry: ComputerFileEntry) => {
    setFileError(null);
    if (entry.is_dir) {
      setCurrentDir(entry.path || '.');
      setOpenedFile(null);
      return;
    }
    setFileLoadingPath(entry.path);
    try {
      const content = await fetchComputerFileContent(api, computerId, entry.path);
      setOpenedFile(content);
    } catch (err: unknown) {
      setFileError(extractActionErrorFromThrown(err).message);
    } finally {
      setFileLoadingPath(null);
    }
  };

  const handleFilePickerChange = async (event: React.ChangeEvent<HTMLInputElement>) => {
    const file = event.target.files?.[0];
    if (!file) return;
    setUploadName(file.name);
    setUploadError(null);
    setUploadStatus(null);
    try {
      const text = await file.text();
      setUploadContent(text);
    } catch {
      setUploadError('Unable to read selected file.');
    }
  };

  const handleUploadFile = async () => {
    if (!canControl || uploadPending) return;
    const trimmedName = uploadName.trim();
    if (!trimmedName) {
      setUploadError('Choose a file or enter a filename before uploading.');
      return;
    }
    const targetPath = joinPosixPath(currentDir, trimmedName);
    setUploadPending(true);
    setUploadError(null);
    setUploadStatus(null);
    try {
      const res = await writeComputerFileContent(api, computerId, {
        path: targetPath,
        content: uploadContent,
        encoding: 'utf8',
        create_parents: true,
      });
      if (res.status >= 400 || !res.data) {
        const errInfo = extractActionErrorFromResult({
          response: { status: res.status },
          error: res.error,
        });
        setUploadError(errInfo?.message ?? `Upload failed (HTTP ${res.status}).`);
      } else {
        setUploadStatus(`Uploaded ${res.data.path} (${formatBytes(res.data.bytes_written)}).`);
        setUploadName('');
        setUploadContent('');
        await queryClient.invalidateQueries({
          queryKey: terminalFilesQueryKeys.files(computerId, currentDir),
        });
      }
    } catch (err: unknown) {
      setUploadError(extractActionErrorFromThrown(err).message);
    } finally {
      setUploadPending(false);
    }
  };

  const handleKillProcess = async (pid: number) => {
    if (!canControl || killingPid !== null || pid === 1) return;
    setKillingPid(pid);
    setProcError(null);
    setProcStatus(null);
    try {
      const res = await killComputerProcessAction(api, computerId, pid, {
        signal: 'TERM',
        reason: 'Stopped from Terminal and files screen',
      });
      if (res.status >= 400) {
        const errInfo = extractActionErrorFromResult({
          response: { status: res.status },
          error: res.error,
        });
        setProcError(errInfo?.message ?? `Failed to kill PID ${pid} (HTTP ${res.status}).`);
      } else {
        setKilledPids((prev) => new Set([...prev, pid]));
        setProcStatus(`Sent ${res.data?.signal ?? 'TERM'} to process ${pid}.`);
        await queryClient.invalidateQueries({
          queryKey: terminalFilesQueryKeys.processes(computerId),
        });
      }
    } catch (err: unknown) {
      setProcError(extractActionErrorFromThrown(err).message);
    } finally {
      setKillingPid(null);
    }
  };

  const primaryError = computerQuery.error ?? filesQuery.error ?? processesQuery.error;
  const isApiOffline = primaryError instanceof TerminalFilesApiError && primaryError.offline;

  const files = filesQuery.data?.items ?? [];
  const visibleProcesses = (processesQuery.data ?? []).filter((p) => !killedPids.has(p.pid));

  let lifecycle: ScreenLifecycleState = 'ready';
  if (!permissionsLoaded || (canControl && computerQuery.isPending)) {
    lifecycle = 'loading';
  } else if (!canControl) {
    lifecycle = 'error';
  } else if ((!online || isApiOffline) && !computer) {
    lifecycle = 'offline';
  } else if (computerQuery.error && !computer) {
    lifecycle = 'error';
  } else if (!computer) {
    lifecycle = 'empty';
  } else if (computerOffline) {
    lifecycle = 'offline';
  }

  const errorMessage = !canControl
    ? 'Control permission (computer:control) is required to access terminal, files, and processes.'
    : computerQuery.error instanceof Error
      ? computerQuery.error.message
      : 'Unable to load computer tools.';

  return (
    <section
      data-testid="screen-terminal-files"
      className="mx-auto w-full max-w-6xl space-y-4"
    >
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">
            {computer?.name ? `Terminal & files · ${computer.name}` : 'Terminal & files'}
          </h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Computer <span className="font-mono">{computerId}</span> · Home root{' '}
            <span className="font-mono">/home/hugo</span>
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {computer?.state && (
            <StatusPill
              tone={computer.state === 'running' ? 'ok' : 'warn'}
              label={`State: ${computer.state}`}
            />
          )}
          {!online && <StatusPill tone="warn" label="Offline" />}
          {permissionsLoaded && !canControl && (
            <StatusPill
              data-testid="terminal-files-readonly-pill"
              tone="idle"
              label="Control required (computer:control)"
            />
          )}
        </div>
      </header>

      <ScreenState
        state={lifecycle}
        emptyTitle="Computer not found"
        emptyDescription="This computer is not registered or has been removed."
        errorMessage={errorMessage}
        onRetry={canControl ? () => void computerQuery.refetch() : undefined}
        retryTestId="terminal-files-retry"
      >
        <div className="space-y-4">
          <div className="space-y-2">
            {termError && (
              <div
                data-testid="term-error"
                role="alert"
                className="border px-3 py-2 text-xs"
                style={{
                  backgroundColor: 'var(--hugo-status-error-surface)',
                  borderColor: 'var(--hugo-status-error)',
                  color: 'var(--hugo-status-error)',
                  borderRadius: 'var(--hugo-radius-sm)',
                }}
              >
                {termError}
              </div>
            )}
            <LiveTerminal
              ref={termRef}
              title={`${computer?.name ?? computerId} shell`}
              connectionState={termState}
              onInput={handleTermInput}
              onResize={handleTermResize}
              readOnly={!canControl}
            />
          </div>

          <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
            <Card data-testid="files-panel">
              <CardHeader>
                <div>
                  <CardTitle>Files</CardTitle>
                  <CardDescription className="font-mono">
                    /home/hugo{currentDir === '.' ? '' : `/${currentDir}`}
                  </CardDescription>
                </div>
                <div className="flex items-center gap-2">
                  {currentDir !== '.' && (
                    <Button
                      data-testid="file-parent-dir"
                      size="sm"
                      variant="ghost"
                      onClick={() => setCurrentDir(parentPosixPath(currentDir))}
                    >
                      Up
                    </Button>
                  )}
                  <Button
                    data-testid="files-refresh"
                    size="sm"
                    variant="outline"
                    onClick={() => void filesQuery.refetch()}
                  >
                    Refresh
                  </Button>
                </div>
              </CardHeader>

              <CardContent>
                <div className="space-y-3">
                  <PermissionGate require={{ obj: 'computer', act: 'control' }} mode="disable">
                    <div
                      className="space-y-2 border p-3"
                      style={{
                        backgroundColor: 'var(--hugo-surface-panel)',
                        borderColor: 'var(--hugo-fill-border)',
                        borderRadius: 'var(--hugo-radius-sm)',
                      }}
                    >
                      <div className="flex flex-wrap items-center gap-2">
                        <input
                          type="file"
                          data-testid="file-upload-input"
                          aria-label="Choose file to upload"
                          disabled={!canControl || uploadPending}
                          onChange={(e) => void handleFilePickerChange(e)}
                          className="text-xs"
                        />
                      </div>
                      <div className="flex flex-wrap items-center gap-2">
                        <Input
                          data-testid="file-upload-path"
                          aria-label="Upload filename"
                          placeholder="notes.txt"
                          value={uploadName}
                          disabled={!canControl || uploadPending}
                          onChange={(e) => setUploadName(e.target.value)}
                        />
                        <Input
                          data-testid="file-upload-content"
                          aria-label="Upload file content"
                          placeholder="File content…"
                          value={uploadContent}
                          disabled={!canControl || uploadPending}
                          onChange={(e) => setUploadContent(e.target.value)}
                        />
                        <Button
                          data-testid="file-upload"
                          variant="primary"
                          size="sm"
                          disabled={!canControl || uploadPending}
                          onClick={() => void handleUploadFile()}
                        >
                          {uploadPending ? 'Uploading…' : 'Upload file'}
                        </Button>
                      </div>
                    </div>
                  </PermissionGate>

                  {uploadStatus && (
                    <div
                      data-testid="file-upload-status"
                      role="status"
                      className="border px-3 py-2 text-xs"
                      style={{
                        backgroundColor: 'var(--hugo-status-ok-surface)',
                        borderColor: 'var(--hugo-status-ok)',
                        color: 'var(--hugo-status-ok)',
                        borderRadius: 'var(--hugo-radius-sm)',
                      }}
                    >
                      {uploadStatus}
                    </div>
                  )}

                  {(uploadError || fileError) && (
                    <div
                      data-testid="file-error"
                      role="alert"
                      className="border px-3 py-2 text-xs"
                      style={{
                        backgroundColor: 'var(--hugo-status-error-surface)',
                        borderColor: 'var(--hugo-status-error)',
                        color: 'var(--hugo-status-error)',
                        borderRadius: 'var(--hugo-radius-sm)',
                      }}
                    >
                      {uploadError ?? fileError}
                    </div>
                  )}

                  {filesQuery.isPending ? (
                    <ScreenState state="loading" />
                  ) : filesQuery.error ? (
                    <ScreenState
                      state={
                        filesQuery.error instanceof TerminalFilesApiError &&
                        filesQuery.error.offline
                          ? 'offline'
                          : 'error'
                      }
                      errorMessage={filesQuery.error.message}
                      onRetry={() => void filesQuery.refetch()}
                      retryTestId="files-retry"
                    />
                  ) : files.length === 0 ? (
                    <ScreenState
                      state="empty"
                      emptyTitle="Directory is empty"
                      emptyDescription="Upload a file or run a terminal command to create files here."
                    />
                  ) : (
                    <ul data-testid="file-list" className="m-0 list-none space-y-1 p-0">
                      {files.map((entry) => (
                        <li key={entry.path}>
                          <button
                            type="button"
                            data-testid="file-open"
                            data-file-path={entry.path}
                            disabled={fileLoadingPath === entry.path}
                            onClick={() => void handleOpenEntry(entry)}
                            className="hugo-focus-ring hugo-transition flex w-full cursor-pointer items-center justify-between border px-3 py-2 text-left text-sm"
                            style={{
                              backgroundColor:
                                openedFile?.path === entry.path
                                  ? 'var(--hugo-fill-control)'
                                  : 'var(--hugo-surface-panel)',
                              borderColor: 'var(--hugo-fill-border)',
                              color: 'var(--hugo-ink-primary)',
                              borderRadius: 'var(--hugo-radius-sm)',
                            }}
                          >
                            <span className="font-mono">
                              {entry.is_dir ? `${entry.name}/` : entry.name}
                            </span>
                            <span
                              className="font-mono text-xs"
                              style={{ color: 'var(--hugo-ink-muted)' }}
                            >
                              {entry.is_dir ? 'DIR' : formatBytes(entry.size)}
                            </span>
                          </button>
                        </li>
                      ))}
                    </ul>
                  )}

                  {openedFile && (
                    <div
                      data-testid="file-viewer"
                      className="space-y-2 border p-3"
                      style={{
                        backgroundColor: 'var(--hugo-surface-canvas)',
                        borderColor: 'var(--hugo-fill-border)',
                        borderRadius: 'var(--hugo-radius-sm)',
                      }}
                    >
                      <div className="flex items-center justify-between gap-2 text-xs">
                        <span className="font-mono font-medium">{openedFile.path}</span>
                        <StatusPill
                          tone="info"
                          label={`${openedFile.encoding} · ${formatBytes(openedFile.size)}`}
                        />
                      </div>
                      <pre
                        data-testid="file-content"
                        className="m-0 max-h-60 overflow-auto whitespace-pre-wrap text-xs"
                        style={{
                          fontFamily: 'var(--hugo-type-font-mono)',
                          color: 'var(--hugo-ink-code)',
                        }}
                      >
                        {openedFile.content}
                      </pre>
                    </div>
                  )}
                </div>
              </CardContent>
            </Card>

            <Card data-testid="processes-panel">
              <CardHeader>
                <div>
                  <CardTitle>Processes</CardTitle>
                  <CardDescription>
                    Running processes inside the companion container (PID 1 is protected).
                  </CardDescription>
                </div>
                <Button
                  data-testid="processes-refresh"
                  size="sm"
                  variant="outline"
                  onClick={() => void processesQuery.refetch()}
                >
                  Refresh
                </Button>
              </CardHeader>

              <CardContent>
                <div className="space-y-3">
                  {procStatus && (
                    <div
                      data-testid="proc-kill-status"
                      role="status"
                      className="border px-3 py-2 text-xs"
                      style={{
                        backgroundColor: 'var(--hugo-status-ok-surface)',
                        borderColor: 'var(--hugo-status-ok)',
                        color: 'var(--hugo-status-ok)',
                        borderRadius: 'var(--hugo-radius-sm)',
                      }}
                    >
                      {procStatus}
                    </div>
                  )}

                  {procError && (
                    <div
                      data-testid="proc-error"
                      role="alert"
                      className="border px-3 py-2 text-xs"
                      style={{
                        backgroundColor: 'var(--hugo-status-error-surface)',
                        borderColor: 'var(--hugo-status-error)',
                        color: 'var(--hugo-status-error)',
                        borderRadius: 'var(--hugo-radius-sm)',
                      }}
                    >
                      {procError}
                    </div>
                  )}

                  {processesQuery.isPending ? (
                    <ScreenState state="loading" />
                  ) : processesQuery.error ? (
                    <ScreenState
                      state={
                        processesQuery.error instanceof TerminalFilesApiError &&
                        processesQuery.error.offline
                          ? 'offline'
                          : 'error'
                      }
                      errorMessage={processesQuery.error.message}
                      onRetry={() => void processesQuery.refetch()}
                      retryTestId="processes-retry"
                    />
                  ) : visibleProcesses.length === 0 ? (
                    <ScreenState
                      state="empty"
                      emptyTitle="No running processes reported"
                      emptyDescription="Refresh once a command or browser session starts."
                    />
                  ) : (
                    <ul data-testid="process-list" className="m-0 list-none space-y-2 p-0">
                      {visibleProcesses.map((proc) => (
                        <li
                          key={proc.pid}
                          data-testid="process-row"
                          data-pid={proc.pid}
                          className="flex flex-wrap items-center justify-between gap-2 border px-3 py-2"
                          style={{
                            backgroundColor: 'var(--hugo-surface-panel)',
                            borderColor: 'var(--hugo-fill-border)',
                            borderRadius: 'var(--hugo-radius-sm)',
                          }}
                        >
                          <div className="min-w-0 flex-1">
                            <div className="flex items-center gap-2 text-xs">
                              <span className="font-mono font-semibold">PID {proc.pid}</span>
                              <span style={{ color: 'var(--hugo-ink-muted)' }}>{proc.user}</span>
                              {proc.state && <StatusPill tone="info" label={`State: ${proc.state}`} />}
                            </div>
                            <div
                              className="truncate font-mono text-xs"
                              style={{ color: 'var(--hugo-ink-secondary)' }}
                            >
                              {proc.command}
                            </div>
                          </div>

                          {proc.pid === 1 ? (
                            <StatusPill tone="idle" label="Protected (PID 1)" />
                          ) : (
                            <PermissionGate
                              require={{ obj: 'computer', act: 'control' }}
                              mode="disable"
                            >
                              <Button
                                data-testid="proc-kill"
                                data-pid={proc.pid}
                                variant="danger"
                                size="sm"
                                disabled={!canControl || killingPid === proc.pid}
                                onClick={() => void handleKillProcess(proc.pid)}
                              >
                                {killingPid === proc.pid ? 'Stopping…' : 'Kill'}
                              </Button>
                            </PermissionGate>
                          )}
                        </li>
                      ))}
                    </ul>
                  )}
                </div>
              </CardContent>
            </Card>
          </div>
        </div>
      </ScreenState>
    </section>
  );
}

export function TerminalFilesRoute() {
  const params = useParams({ strict: false }) as { computerId?: string };
  const computerId = params.computerId ?? '01J0SEED000000000000CMP001';
  return <TerminalFilesScreen computerId={computerId} />;
}
