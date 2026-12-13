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
  EntityLabel,
  Input,
  ScreenState,
  StatusPill,
  type ScreenLifecycleState,
} from '../../components/ui';
import {
  TerminalFilesApiError,
  buildComputerTerminalWsUrl,
  decodeFilePreviewContent,
  decodeTerminalChunk,
  fetchComputerFileContent,
  fetchComputerFiles,
  fetchComputerProcesses,
  fetchToolsComputer,
  isComputerControllableState,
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

function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

function arrayBufferToBase64(buffer: ArrayBuffer): string {
  const bytes = new Uint8Array(buffer);
  const chunkSize = 0x8000;
  let binary = '';
  for (let i = 0; i < bytes.length; i += chunkSize) {
    const chunk = bytes.subarray(i, Math.min(i + chunkSize, bytes.length));
    binary += String.fromCharCode(...chunk);
  }
  return globalThis.btoa(binary);
}

interface PickedUploadFile {
  name: string;
  size: number;
  base64: string;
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
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const computerIdRef = useRef<string>(computerId);
  const openRequestSeqRef = useRef<number>(0);
  const pickRequestSeqRef = useRef<number>(0);

  useEffect(() => {
    computerIdRef.current = computerId;
  }, [computerId]);

  const [termState, setTermState] = useState<TerminalConnectionState>('connecting');
  const [termUnreachable, setTermUnreachable] = useState<boolean>(false);
  const [termReconnectNonce, setTermReconnectNonce] = useState<number>(0);
  const [termError, setTermError] = useState<string | null>(null);
  const [currentDir, setCurrentDir] = useState<string>('.');
  const [openedFile, setOpenedFile] = useState<ComputerFileContent | null>(null);
  const [fileLoadingPath, setFileLoadingPath] = useState<string | null>(null);
  const [fileError, setFileError] = useState<string | null>(null);

  const [uploadName, setUploadName] = useState<string>('');
  const [uploadContent, setUploadContent] = useState<string>('');
  const [pickedFile, setPickedFile] = useState<PickedUploadFile | null>(null);
  const [isReadingFile, setIsReadingFile] = useState<boolean>(false);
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
  const loadedComputerId = computer?.id ?? '';
  const loadedComputerState = computer?.state ?? '';
  const computerOffline = !isComputerControllableState(loadedComputerState);

  const filesQuery = useQuery({
    queryKey: terminalFilesQueryKeys.files(computerId, currentDir),
    queryFn: ({ signal }) => fetchComputerFiles(api, computerId, currentDir, signal),
    enabled: permissionsLoaded && canControl && online && Boolean(loadedComputerId) && !computerOffline,
    retry: false,
  });

  const processesQuery = useQuery({
    queryKey: terminalFilesQueryKeys.processes(computerId),
    queryFn: ({ signal }) => fetchComputerProcesses(api, computerId, signal),
    enabled: permissionsLoaded && canControl && online && Boolean(loadedComputerId) && !computerOffline,
    retry: false,
  });

  useEffect(() => {
    if (processesQuery.dataUpdatedAt > 0) {
      setKilledPids(new Set());
    }
  }, [processesQuery.dataUpdatedAt]);

  // Connect PTY WebSocket stream when computer is running and user has control permission.
  useEffect(() => {
    if (!permissionsLoaded || !canControl || !online || !loadedComputerId || computerOffline) {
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
    let receivedStarted = false;
    const utf8Decoder = new TextDecoder('utf-8');
    setTermState('connecting');
    setTermUnreachable(false);
    setTermError(null);

    let socket: WebSocket;
    try {
      socket = factory(buildComputerTerminalWsUrl(computerId));
    } catch {
      setTermState('disconnected');
      setTermUnreachable(true);
      setTermError('Unable to open terminal WebSocket stream.');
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
        return;
      }
      switch (msg.type) {
        case 'started':
          receivedStarted = true;
          setTermUnreachable(false);
          setTermError(null);
          setTermState('connected');
          break;
        case 'output':
          receivedStarted = true;
          if (msg.data) {
            termRef.current?.write(decodeTerminalChunk(msg.data, msg.encoding, utf8Decoder));
          }
          break;
        case 'exit': {
          const tail = utf8Decoder.decode();
          if (tail) {
            termRef.current?.write(tail);
          }
          termRef.current?.write(
            `\r\n[session exited: code ${msg.exit_code ?? 0}${msg.reason ? ` (${msg.reason})` : ''}]\r\n`,
          );
          setTermState('disconnected');
          break;
        }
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
      const tail = utf8Decoder.decode();
      if (tail) {
        termRef.current?.write(tail);
      }
      setTermState('disconnected');
      if (!receivedStarted) {
        setTermUnreachable(true);
        setTermError(
          (prev) =>
            prev ?? 'Terminal stream disconnected before starting. Retry to reconnect.',
        );
      }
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
  }, [
    permissionsLoaded,
    canControl,
    online,
    loadedComputerId,
    loadedComputerState,
    computerOffline,
    computerId,
    webSocketFactory,
    termReconnectNonce,
  ]);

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
  } else if (!online || computerOffline || isApiOffline) {
    lifecycle = 'offline';
  }

  const isOffline = lifecycle === 'offline';

  const handleOpenEntry = async (entry: ComputerFileEntry) => {
    if (isOffline) return;
    setFileError(null);
    if (entry.is_dir) {
      setCurrentDir(entry.path || '.');
      setOpenedFile(null);
      return;
    }
    const targetComputerId = computerId;
    const reqSeq = ++openRequestSeqRef.current;
    setFileLoadingPath(entry.path);
    try {
      const content = await fetchComputerFileContent(api, targetComputerId, entry.path);
      if (computerIdRef.current !== targetComputerId || openRequestSeqRef.current !== reqSeq) {
        return;
      }
      setOpenedFile(content);
    } catch (err: unknown) {
      if (computerIdRef.current !== targetComputerId || openRequestSeqRef.current !== reqSeq) {
        return;
      }
      setFileError(extractActionErrorFromThrown(err).message);
    } finally {
      if (computerIdRef.current === targetComputerId && openRequestSeqRef.current === reqSeq) {
        setFileLoadingPath(null);
      }
    }
  };

  const handleFilePickerChange = async (event: React.ChangeEvent<HTMLInputElement>) => {
    const seq = ++pickRequestSeqRef.current;
    const file = event.target.files?.[0];
    setPickedFile(null);
    setUploadError(null);
    setUploadStatus(null);
    if (!file) {
      setIsReadingFile(false);
      return;
    }
    setIsReadingFile(true);
    try {
      const buffer = await file.arrayBuffer();
      if (pickRequestSeqRef.current !== seq) return;
      setUploadName(file.name);
      setPickedFile({
        name: file.name,
        size: file.size,
        base64: arrayBufferToBase64(buffer),
      });
    } catch {
      if (pickRequestSeqRef.current !== seq) return;
      setUploadName('');
      setPickedFile(null);
      if (fileInputRef.current) {
        fileInputRef.current.value = '';
      }
      setUploadError('Unable to read selected file.');
    } finally {
      if (pickRequestSeqRef.current === seq) {
        setIsReadingFile(false);
      }
    }
  };

  const handleClearPickedFile = () => {
    pickRequestSeqRef.current += 1;
    setIsReadingFile(false);
    setPickedFile(null);
    if (fileInputRef.current) {
      fileInputRef.current.value = '';
    }
  };

  const handleUploadFile = async () => {
    if (!canControl || isOffline || uploadPending || isReadingFile) return;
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
        content: pickedFile ? pickedFile.base64 : uploadContent,
        encoding: pickedFile ? 'base64' : 'utf8',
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
        pickRequestSeqRef.current += 1;
        setIsReadingFile(false);
        setUploadName('');
        setUploadContent('');
        setPickedFile(null);
        if (fileInputRef.current) {
          fileInputRef.current.value = '';
        }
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
    if (!canControl || isOffline || killingPid !== null || pid === 1) return;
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

  const handleRetryTerminal = () => {
    setTermUnreachable(false);
    setTermError(null);
    setTermReconnectNonce((n) => n + 1);
  };

  const handleRetryAll = () => {
    setTermUnreachable(false);
    setTermError(null);
    setTermReconnectNonce((n) => n + 1);
    void computerQuery.refetch();
    if (online && Boolean(loadedComputerId) && !computerOffline) {
      void filesQuery.refetch();
      void processesQuery.refetch();
    }
  };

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
            Computer{' '}
            <EntityLabel
              id={computerId}
              displayName={computer?.name}
              fallbackLabel="Companion computer"
            />{' '}
            · Home root <span className="font-mono">/home/hugo</span>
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
        onRetry={canControl ? handleRetryAll : undefined}
        retryTestId="terminal-files-retry"
      >
        <div className="space-y-4">
          {isOffline && canControl && (
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                Companion is offline. Reconnect or wake the companion, then retry.
              </span>
              <Button
                data-testid="terminal-files-retry"
                size="sm"
                variant="outline"
                onClick={handleRetryAll}
              >
                Retry
              </Button>
            </div>
          )}

          <div className="space-y-2">
            {(termError || termUnreachable) && (
              <div
                data-testid="term-error"
                role="alert"
                className="flex flex-wrap items-center justify-between gap-2 border px-3 py-2 text-xs"
                style={{
                  backgroundColor: 'var(--hugo-status-error-surface)',
                  borderColor: 'var(--hugo-status-error)',
                  color: 'var(--hugo-status-error)',
                  borderRadius: 'var(--hugo-radius-sm)',
                }}
              >
                <span>
                  {termError ??
                    'Terminal stream disconnected before starting. Retry to reconnect.'}
                </span>
                {canControl && !isOffline && (
                  <Button
                    data-testid="term-retry"
                    size="sm"
                    variant="outline"
                    onClick={handleRetryTerminal}
                  >
                    Retry terminal
                  </Button>
                )}
              </div>
            )}
            <LiveTerminal
              ref={termRef}
              title={`${computer?.name ?? computerId} shell`}
              connectionState={termState}
              onInput={handleTermInput}
              onResize={handleTermResize}
              readOnly={!canControl || isOffline || termUnreachable}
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
                      disabled={isOffline}
                      onClick={() => setCurrentDir(parentPosixPath(currentDir))}
                    >
                      Up
                    </Button>
                  )}
                  <Button
                    data-testid="files-refresh"
                    size="sm"
                    variant="outline"
                    disabled={isOffline}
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
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <input
                          ref={fileInputRef}
                          type="file"
                          data-testid="file-upload-input"
                          aria-label="Choose file to upload"
                          disabled={!canControl || isOffline || uploadPending}
                          onChange={(e) => void handleFilePickerChange(e)}
                          className="text-xs"
                        />
                        {pickedFile && (
                          <StatusPill
                            data-testid="file-upload-encoding-pill"
                            tone="info"
                            label="Binary (base64)"
                          />
                        )}
                      </div>
                      <div className="space-y-2">
                        <div className="flex flex-wrap items-center gap-2">
                          <Input
                            data-testid="file-upload-path"
                            aria-label="Upload filename"
                            placeholder="notes.txt"
                            value={uploadName}
                            disabled={!canControl || isOffline || uploadPending || isReadingFile}
                            onChange={(e) => setUploadName(e.target.value)}
                          />
                          <Button
                            data-testid="file-upload"
                            variant="primary"
                            size="sm"
                            disabled={!canControl || isOffline || uploadPending || isReadingFile}
                            onClick={() => void handleUploadFile()}
                          >
                            {uploadPending
                              ? 'Uploading…'
                              : isReadingFile
                                ? 'Reading file…'
                                : 'Upload file'}
                          </Button>
                        </div>
                        {pickedFile ? (
                          <div
                            data-testid="file-upload-picked-summary"
                            className="flex flex-wrap items-center justify-between gap-2 border px-3 py-2 text-xs"
                            style={{
                              backgroundColor: 'var(--hugo-fill-control)',
                              borderColor: 'var(--hugo-fill-border)',
                              color: 'var(--hugo-ink-primary)',
                              borderRadius: 'var(--hugo-radius-sm)',
                            }}
                          >
                            <span className="font-mono">
                              {pickedFile.name} ({formatBytes(pickedFile.size)})
                            </span>
                            <Button
                              data-testid="file-upload-clear"
                              size="sm"
                              variant="ghost"
                              disabled={uploadPending}
                              onClick={handleClearPickedFile}
                            >
                              Clear picked file
                            </Button>
                          </div>
                        ) : (
                          <textarea
                            data-testid="file-upload-content"
                            aria-label="Upload file content"
                            placeholder="File content…"
                            rows={3}
                            value={uploadContent}
                            disabled={!canControl || isOffline || uploadPending || isReadingFile}
                            onChange={(e) => setUploadContent(e.target.value)}
                            className="hugo-focus-ring w-full border px-3 py-2 text-xs font-mono"
                            style={{
                              backgroundColor: 'var(--hugo-fill-control)',
                              borderColor: 'var(--hugo-fill-border)',
                              color: 'var(--hugo-ink-primary)',
                              borderRadius: 'var(--hugo-radius-sm)',
                            }}
                          />
                        )}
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

                  {isOffline ? (
                    <p
                      data-testid="files-offline-notice"
                      className="m-0 text-xs"
                      style={{ color: 'var(--hugo-ink-secondary)' }}
                    >
                      File listing unavailable while computer is offline.
                    </p>
                  ) : filesQuery.isPending && filesQuery.fetchStatus === 'fetching' ? (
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
                            disabled={isOffline || fileLoadingPath === entry.path}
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

                  {openedFile && (() => {
                    const preview = decodeFilePreviewContent(
                      openedFile.content,
                      openedFile.encoding,
                    );
                    return (
                      <div
                        data-testid="file-viewer"
                        className="space-y-2 border p-3"
                        style={{
                          backgroundColor: 'var(--hugo-surface-canvas)',
                          borderColor: 'var(--hugo-fill-border)',
                          borderRadius: 'var(--hugo-radius-sm)',
                        }}
                      >
                        <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                          <span className="font-mono font-medium">{openedFile.path}</span>
                          <StatusPill
                            tone="info"
                            label={`${openedFile.encoding} · ${formatBytes(openedFile.size)}`}
                          />
                        </div>
                        {openedFile.eof === false && (
                          <div
                            data-testid="file-truncated-notice"
                            role="status"
                            className="border px-2 py-1 text-xs"
                            style={{
                              backgroundColor: 'var(--hugo-status-warn-surface)',
                              borderColor: 'var(--hugo-status-warn)',
                              color: 'var(--hugo-status-warn)',
                              borderRadius: 'var(--hugo-radius-sm)',
                            }}
                          >
                            Preview truncated at 256.0 KB of {formatBytes(openedFile.size)}.
                          </div>
                        )}
                        {preview.isBinary ? (
                          <div
                            data-testid="file-binary-notice"
                            role="status"
                            className="text-xs"
                            style={{ color: 'var(--hugo-ink-secondary)' }}
                          >
                            Binary file preview unavailable ({formatBytes(openedFile.size)}).
                          </div>
                        ) : (
                          <pre
                            data-testid="file-content"
                            className="m-0 max-h-60 overflow-auto whitespace-pre-wrap text-xs"
                            style={{
                              fontFamily: 'var(--hugo-type-font-mono)',
                              color: 'var(--hugo-ink-code)',
                            }}
                          >
                            {preview.text}
                          </pre>
                        )}
                      </div>
                    );
                  })()}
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
                  disabled={isOffline}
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

                  {isOffline ? (
                    <p
                      data-testid="processes-offline-notice"
                      className="m-0 text-xs"
                      style={{ color: 'var(--hugo-ink-secondary)' }}
                    >
                      Process list unavailable while computer is offline.
                    </p>
                  ) : processesQuery.isPending && processesQuery.fetchStatus === 'fetching' ? (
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
                                disabled={!canControl || isOffline || killingPid === proc.pid}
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
  return <TerminalFilesScreen key={computerId} computerId={computerId} />;
}
