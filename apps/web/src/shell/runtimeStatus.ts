import { useCallback, useEffect, useMemo, useState, useSyncExternalStore } from 'react';
import { useQuery } from '@tanstack/react-query';
import type { components } from '@hugo/api-client-ts';
import { useApiClient, type ApiClient } from '../app/api';
import { useOnlineStatus, usePermissions } from '../app/auth';
import type { StatusTone } from '../components/ui';

export type Device = components['schemas']['Device'];
export type Computer = components['schemas']['Computer'];
export type Bot = components['schemas']['Bot'];
export type FleetServiceRow = components['schemas']['FleetServiceRow'];

export type EventStreamState = 'live' | 'polling' | 'offline';

/**
 * Maximum age (5 minutes) for a paired device / computer heartbeat timestamp to
 * count as live-connected rather than paired-but-offline (prevents stale seeded
 * rows from falsely enabling New Bot or reporting a live Bot Server).
 */
export const HEARTBEAT_FRESHNESS_MS = 5 * 60 * 1000;

export const RUNTIME_DEVICES_QUERY_KEY = ['shell', 'runtime', 'devices'] as const;
export const RUNTIME_COMPUTERS_QUERY_KEY = ['shell', 'runtime', 'computers'] as const;
export const RUNTIME_HEALTH_QUERY_KEY = ['shell', 'runtime', 'healthz'] as const;
export const RUNTIME_BOTS_QUERY_KEY = ['shell', 'runtime', 'bots'] as const;

export interface RuntimeNamedBot {
  readonly id: string;
  readonly name: string;
  readonly placement: string;
}

export interface ConnectedBotServer {
  readonly id: string;
  readonly name: string;
  readonly source: 'device' | 'runnerd';
  readonly kindLabel: string;
  readonly version?: string;
  readonly lastSeenAt?: string;
  readonly connected: boolean;
  readonly reauthRequired?: boolean;
  readonly bots: readonly RuntimeNamedBot[];
}

export interface ConnectedCompanion {
  readonly id: string;
  readonly name: string;
  readonly platformLabel: string;
  readonly source: 'device' | 'computer' | 'runnerd';
  readonly stateLabel: string;
  readonly version?: string;
  readonly lastSeenAt?: string;
  readonly connected: boolean;
  readonly reauthRequired?: boolean;
  readonly bots: readonly RuntimeNamedBot[];
}

export interface RuntimeConnectivitySummary {
  readonly isLoading: boolean;
  readonly isError: boolean;
  readonly online: boolean;
  readonly connectedBotServers: number;
  readonly connectedCompanions: number;
  readonly botServers: readonly ConnectedBotServer[];
  readonly companions: readonly ConnectedCompanion[];
  readonly eventStreamState: EventStreamState;
  readonly summaryLabel: string;
  readonly summaryTone: StatusTone;
  readonly refetch: () => void;
}

// Lightweight reactive store so RosterRoute can publish WebSocket/polling stream state
// to the upper-right RuntimeConnectivityBar without opening duplicate sockets.
// Defaults to 'polling' so non-roster routes never falsely claim a live WebSocket.
let currentEventStreamState: EventStreamState = 'polling';
const streamListeners = new Set<() => void>();

export function setEventStreamState(next: EventStreamState): void {
  if (currentEventStreamState === next) return;
  currentEventStreamState = next;
  for (const listener of streamListeners) {
    listener();
  }
}

export function resetEventStreamState(): void {
  setEventStreamState('polling');
}

function subscribeEventStreamState(listener: () => void): () => void {
  streamListeners.add(listener);
  return () => {
    streamListeners.delete(listener);
  };
}

export function useEventStreamState(): EventStreamState {
  const online = useOnlineStatus();
  const state = useSyncExternalStore(
    subscribeEventStreamState,
    () => currentEventStreamState,
    () => 'polling' as EventStreamState,
  );
  return online ? state : 'offline';
}

export function isFreshTimestamp(
  iso: string | undefined,
  nowMs: number,
  windowMs = HEARTBEAT_FRESHNESS_MS,
): boolean {
  if (!iso || iso.trim() === '') return false;
  const parsed = Date.parse(iso);
  if (!Number.isFinite(parsed)) return false;
  // Allow small positive clock skew (<= 2 minutes) and require age within freshness window.
  const ageMs = nowMs - parsed;
  return ageMs >= -120_000 && ageMs <= windowMs;
}

function formatPlatformLabel(rawKind: string, endpointKind?: string): string {
  const ep = (endpointKind ?? '').trim().toLowerCase();
  const k = rawKind.trim().toLowerCase();
  const key = ep && ep !== 'companion' ? ep : k;
  switch (key) {
    case 'macos':
    case 'darwin':
      return 'macOS Companion';
    case 'windows':
    case 'win32':
      return 'Windows Companion';
    case 'linux':
      return 'Linux Companion';
    case 'ios':
      return 'iOS Companion';
    case 'android':
      return 'Android Companion';
    case 'cli':
      return 'CLI Companion';
    case 'companion':
      return 'Companion';
    case 'docker':
      return 'Local Docker Companion';
    case 'fly':
      return 'Fly.io Companion';
    case 'e2b':
      return 'E2B Sandbox Companion';
    default:
      return key ? `${key.toUpperCase()} Companion` : 'Companion';
  }
}

function formatHostKindLabel(rawKind: string): string {
  const k = rawKind.trim().toLowerCase();
  switch (k) {
    case 'desktop':
      return 'Local Host (hugod)';
    case 'server':
      return 'Host Bot Server (hugod)';
    case 'runnerd':
      return 'Bot Server Daemon (hugod)';
    default:
      return 'Local Bot Server (hugod)';
  }
}

const BOT_SERVER_DEVICE_KINDS = new Set([
  'hugod',
  'host',
  'server',
  'desktop',
  'bot_server',
  'bot-server',
  'runner',
  'runnerd',
]);

const COMPANION_DEVICE_KINDS = new Set([
  'companion',
  'box',
  'sandbox',
  'macos',
  'darwin',
  'windows',
  'win32',
  'linux',
  'ios',
  'android',
  'mobile',
  'cli',
  'extension',
  'hugo-boxd',
  'boxd',
  'web',
]);

function isCompanionDevice(device: Device): boolean {
  const kind = (device.kind ?? '').trim().toLowerCase();
  const endpointKind = (device.endpoint_kind ?? '').trim().toLowerCase();
  const tokenClass = (device.token_class ?? '').trim().toLowerCase();

  // Check explicit device kind BEFORE token_class because `devices.token_class`
  // defaults to `companion_daemon` in Postgres for all rows including `desktop`/`server` hosts.
  if (BOT_SERVER_DEVICE_KINDS.has(kind)) {
    return false;
  }
  if (COMPANION_DEVICE_KINDS.has(kind)) {
    return true;
  }
  if (
    endpointKind === 'companion' ||
    endpointKind === 'macos' ||
    endpointKind === 'windows' ||
    endpointKind === 'ios' ||
    endpointKind === 'android'
  ) {
    return true;
  }
  if (kind === '' && endpointKind === '' && tokenClass === 'companion_daemon') {
    return true;
  }
  return false;
}

function isRunnerdCompanionRow(row: FleetServiceRow): boolean {
  const hay = `${row.service ?? ''} ${row.module ?? ''} ${row.kind ?? ''}`.toLowerCase();
  return hay.includes('boxd') || hay.includes('companion');
}

function isRunnerdOnline(status: string | undefined): boolean {
  const s = (status ?? '').trim().toLowerCase();
  return s === 'ok' || s === 'up' || s === 'ready';
}

function isComputerRunning(state: string | undefined): boolean {
  const s = (state ?? '').trim().toLowerCase();
  return s === 'running' || s === 'ready';
}

export interface ClassifyRuntimeInput {
  devices: readonly Device[];
  computers: readonly Computer[];
  runnerd: readonly FleetServiceRow[];
  bots: readonly Bot[];
  online: boolean;
  eventStreamState: EventStreamState;
  nowMs?: number;
  freshnessWindowMs?: number;
}

export function classifyRuntimeConnectivity({
  devices,
  computers,
  runnerd,
  bots,
  online,
  eventStreamState,
  nowMs = Date.now(),
  freshnessWindowMs = HEARTBEAT_FRESHNESS_MS,
}: ClassifyRuntimeInput): Omit<RuntimeConnectivitySummary, 'isLoading' | 'isError' | 'refetch'> {
  const normalizedBots: RuntimeNamedBot[] = bots
    .filter((b) => typeof b.id === 'string' && b.id.trim() !== '')
    .map((b) => ({
      id: b.id!.trim(),
      name: (b.name && b.name.trim() !== '' ? b.name.trim() : b.id!.trim()),
      placement: (b.placement ?? 'local').trim().toLowerCase(),
    }));
  const localBots = normalizedBots.filter((b) => b.placement !== 'cloud');
  const botsByComputerId = new Map<string, RuntimeNamedBot[]>();
  for (const bot of bots) {
    const compId = typeof bot.computer_id === 'string' ? bot.computer_id.trim() : '';
    const botId = typeof bot.id === 'string' ? bot.id.trim() : '';
    if (!compId || !botId) continue;
    const entry: RuntimeNamedBot = {
      id: botId,
      name: bot.name && bot.name.trim() !== '' ? bot.name.trim() : botId,
      placement: (bot.placement ?? 'cloud').trim().toLowerCase(),
    };
    const list = botsByComputerId.get(compId);
    if (list) list.push(entry);
    else botsByComputerId.set(compId, [entry]);
  }

  const botServersByName = new Map<string, ConnectedBotServer>();
  const companionsByKey = new Map<string, ConnectedCompanion>();
  const companionKeyByDeviceId = new Map<string, string>();

  // 1. Active paired devices (revoked devices excluded).
  for (const dev of devices) {
    if (dev.revoked_at) continue;
    const id = dev.id?.trim() || dev.name?.trim() || '';
    const name = dev.name?.trim() || id || 'Unnamed device';
    if (!id) continue;

    const kind = (dev.kind ?? '').trim().toLowerCase();
    // Skip browser web-only endpoints; they are not Bot Servers or Companions.
    if (kind === 'web' || dev.endpoint_kind === 'web') continue;

    const reauthRequired = dev.reauth_required === true;
    const connected =
      online &&
      !reauthRequired &&
      isFreshTimestamp(dev.last_seen_at, nowMs, freshnessWindowMs);

    if (isCompanionDevice(dev)) {
      const key = `dev:${id}`;
      companionKeyByDeviceId.set(id, key);
      companionsByKey.set(key, {
        id,
        name,
        platformLabel: formatPlatformLabel(kind, dev.endpoint_kind),
        source: 'device',
        stateLabel: reauthRequired
          ? 'Re-auth required'
          : connected
            ? 'Connected'
            : 'Offline',
        version: dev.version,
        lastSeenAt: dev.last_seen_at,
        connected,
        reauthRequired,
        bots: [],
      });
    } else {
      const nameKey = name.toLowerCase();
      botServersByName.set(nameKey, {
        id,
        name,
        source: 'device',
        kindLabel: formatHostKindLabel(kind),
        version: dev.version,
        lastSeenAt: dev.last_seen_at,
        connected,
        reauthRequired,
        bots: connected ? localBots : [],
      });
    }
  }

  // 2. Live heartbeat agents from /api/v1/healthz (`report.runnerd`).
  for (const row of runnerd) {
    const svcName = (row.service ?? '').trim();
    if (!svcName) continue;
    const rowOnline = online && isRunnerdOnline(row.status);
    if (isRunnerdCompanionRow(row)) {
      const existingEntry = [...companionsByKey.entries()].find(
        ([, c]) => c.name.toLowerCase() === svcName.toLowerCase(),
      );
      if (existingEntry) {
        const [existingKey, existing] = existingEntry;
        if (rowOnline && !existing.connected) {
          companionsByKey.set(existingKey, {
            ...existing,
            connected: true,
            stateLabel: 'Connected',
            version: row.version || existing.version,
          });
        }
      } else {
        companionsByKey.set(`runnerd:${svcName.toLowerCase()}`, {
          id: `runnerd-${svcName}`,
          name: svcName,
          platformLabel: 'Companion Daemon (hugo-boxd)',
          source: 'runnerd',
          stateLabel: rowOnline ? 'Connected' : 'Offline',
          version: row.version,
          connected: rowOnline,
          bots: [],
        });
      }
    } else {
      const nameKey = svcName.toLowerCase();
      const existing = botServersByName.get(nameKey);
      if (existing) {
        const mergedConnected = existing.connected || rowOnline;
        botServersByName.set(nameKey, {
          ...existing,
          connected: mergedConnected,
          version: row.version || existing.version,
          bots: mergedConnected ? localBots : existing.bots,
        });
      } else {
        botServersByName.set(nameKey, {
          id: `runnerd-${svcName}`,
          name: svcName,
          source: 'runnerd',
          kindLabel: formatHostKindLabel(row.kind ?? 'runnerd'),
          version: row.version,
          connected: rowOnline,
          bots: rowOnline ? localBots : [],
        });
      }
    }
  }

  // 3. Companion computers from /api/v1/computers (deduplicated via device_id).
  for (const comp of computers) {
    const id = comp.id?.trim() || '';
    if (!id) continue;
    const name = comp.name?.trim() || id;
    const boundBots = botsByComputerId.get(id) ?? [];
    const running = isComputerRunning(comp.state);
    const fresh = comp.last_active_at
      ? isFreshTimestamp(comp.last_active_at, nowMs, freshnessWindowMs)
      : true;
    const connected = online && running && fresh;
    const stateLabel = connected
      ? 'Connected'
      : running && !fresh
        ? 'Idle / Offline'
        : comp.state
          ? comp.state.charAt(0).toUpperCase() + comp.state.slice(1)
          : 'Offline';

    const linkedDeviceId = comp.device_id?.trim() ?? '';
    const existingDeviceKey = linkedDeviceId
      ? companionKeyByDeviceId.get(linkedDeviceId)
      : undefined;

    if (existingDeviceKey) {
      const existing = companionsByKey.get(existingDeviceKey);
      if (existing) {
        const mergedConnected = existing.connected || connected;
        companionsByKey.set(existingDeviceKey, {
          ...existing,
          name,
          platformLabel: formatPlatformLabel(comp.provider ?? 'companion'),
          connected: mergedConnected,
          stateLabel: mergedConnected ? 'Connected' : stateLabel,
          lastSeenAt: comp.last_active_at ?? existing.lastSeenAt,
          bots: boundBots,
        });
        continue;
      }
    }

    companionsByKey.set(`comp:${id}`, {
      id,
      name,
      platformLabel: formatPlatformLabel(comp.provider ?? 'companion'),
      source: 'computer',
      stateLabel,
      lastSeenAt: comp.last_active_at,
      connected,
      bots: boundBots,
    });
  }

  const botServers = [...botServersByName.values()].sort((a, b) => {
    if (a.connected !== b.connected) return a.connected ? -1 : 1;
    return a.name.localeCompare(b.name);
  });

  const companions = [...companionsByKey.values()].sort((a, b) => {
    if (a.connected !== b.connected) return a.connected ? -1 : 1;
    return a.name.localeCompare(b.name);
  });

  const connectedBotServers = botServers.filter((s) => s.connected).length;
  const connectedCompanions = companions.filter((c) => c.connected).length;
  const companionWord = connectedCompanions === 1 ? 'Companion' : 'Companions';

  let summaryLabel: string;
  let summaryTone: StatusTone;
  if (!online) {
    summaryLabel = 'Offline · 0 Bot Servers';
    summaryTone = 'warn';
  } else if (connectedBotServers === 0) {
    summaryLabel = `No Bot Server · ${connectedCompanions} ${companionWord}`;
    summaryTone = 'warn';
  } else {
    const serverWord = connectedBotServers === 1 ? 'Bot Server' : 'Bot Servers';
    summaryLabel = `${connectedBotServers} Local ${serverWord} · ${connectedCompanions} ${companionWord}`;
    summaryTone = 'ok';
  }

  return {
    online,
    connectedBotServers,
    connectedCompanions,
    botServers,
    companions,
    eventStreamState: online ? eventStreamState : 'offline',
    summaryLabel,
    summaryTone,
  };
}

const RUNTIME_POLL_INTERVAL_MS = 30_000;

async function fetchRuntimeDevices(api: ApiClient, signal?: AbortSignal): Promise<Device[]> {
  const { data, response } = await api.GET('/api/v1/devices', {
    params: { query: { limit: 200 } },
    signal,
  });
  if (response.status === 403 || response.status === 404) {
    return [];
  }
  if (!response.ok) {
    throw new Error(`Failed to fetch devices (${response.status})`);
  }
  return data && Array.isArray(data.items) ? data.items : [];
}

async function fetchRuntimeComputers(api: ApiClient, signal?: AbortSignal): Promise<Computer[]> {
  const { data, response } = await api.GET('/api/v1/computers', { signal });
  if (response.status === 403 || response.status === 404) {
    return [];
  }
  if (!response.ok) {
    throw new Error(`Failed to fetch companions (${response.status})`);
  }
  return data && Array.isArray(data.items) ? data.items : [];
}

async function fetchRuntimeRunnerd(
  api: ApiClient,
  signal?: AbortSignal,
): Promise<FleetServiceRow[]> {
  const { data, response } = await api.GET('/api/v1/healthz', {
    params: { query: { all: true } },
    signal,
  });
  if (response.status === 403 || response.status === 404) {
    return [];
  }
  if (!response.ok) {
    throw new Error(`Failed to fetch fleet health (${response.status})`);
  }
  return data && Array.isArray(data.runnerd) ? data.runnerd : [];
}

async function fetchRuntimeBots(api: ApiClient, signal?: AbortSignal): Promise<Bot[]> {
  const { data, response } = await api.GET('/api/v1/bots', { signal });
  if (response.status === 403 || response.status === 404) {
    return [];
  }
  if (!response.ok) {
    throw new Error(`Failed to fetch bots (${response.status})`);
  }
  return data && Array.isArray(data.items) ? data.items : [];
}

export function useRuntimeConnectivity(): RuntimeConnectivitySummary {
  const api = useApiClient();
  const online = useOnlineStatus();
  const eventStreamState = useEventStreamState();
  const { permissionsLoaded, hasPermission } = usePermissions();
  const [clockNowMs, setClockNowMs] = useState(() => Date.now());

  useEffect(() => {
    if (!online) return;
    const timer = setInterval(() => {
      setClockNowMs(Date.now());
    }, RUNTIME_POLL_INTERVAL_MS);
    return () => clearInterval(timer);
  }, [online]);

  const canReadDevices = permissionsLoaded && hasPermission('device', 'read');
  const canReadComputers = permissionsLoaded && hasPermission('computer', 'read');
  const canReadBots = permissionsLoaded && hasPermission('bot', 'read');

  const devicesQuery = useQuery({
    queryKey: RUNTIME_DEVICES_QUERY_KEY,
    enabled: online && canReadDevices,
    staleTime: 15_000,
    refetchInterval: online ? RUNTIME_POLL_INTERVAL_MS : false,
    queryFn: ({ signal }) => fetchRuntimeDevices(api, signal),
  });

  const computersQuery = useQuery({
    queryKey: RUNTIME_COMPUTERS_QUERY_KEY,
    enabled: online && canReadComputers,
    staleTime: 15_000,
    refetchInterval: online ? RUNTIME_POLL_INTERVAL_MS : false,
    queryFn: ({ signal }) => fetchRuntimeComputers(api, signal),
  });

  const healthQuery = useQuery({
    queryKey: RUNTIME_HEALTH_QUERY_KEY,
    enabled: online && permissionsLoaded,
    staleTime: 15_000,
    refetchInterval: online ? RUNTIME_POLL_INTERVAL_MS : false,
    queryFn: ({ signal }) => fetchRuntimeRunnerd(api, signal),
  });

  const botsQuery = useQuery({
    queryKey: RUNTIME_BOTS_QUERY_KEY,
    enabled: online && canReadBots,
    staleTime: 15_000,
    queryFn: ({ signal }) => fetchRuntimeBots(api, signal),
  });

  const refetch = useCallback(() => {
    setClockNowMs(Date.now());
    if (canReadDevices) void devicesQuery.refetch();
    if (canReadComputers) void computersQuery.refetch();
    void healthQuery.refetch();
    if (canReadBots) void botsQuery.refetch();
  }, [canReadDevices, canReadComputers, canReadBots, devicesQuery, computersQuery, healthQuery, botsQuery]);

  const isLoading =
    online &&
    (!permissionsLoaded ||
      (canReadDevices && devicesQuery.isPending) ||
      (canReadComputers && computersQuery.isPending) ||
      healthQuery.isPending);

  const isError =
    devicesQuery.isError || computersQuery.isError || healthQuery.isError;

  const effectiveNowMs = Math.max(
    clockNowMs,
    devicesQuery.dataUpdatedAt,
    computersQuery.dataUpdatedAt,
    healthQuery.dataUpdatedAt,
  );

  const classified = useMemo(
    () =>
      classifyRuntimeConnectivity({
        devices: devicesQuery.data ?? [],
        computers: computersQuery.data ?? [],
        runnerd: healthQuery.data ?? [],
        bots: botsQuery.data ?? [],
        online,
        eventStreamState,
        nowMs: effectiveNowMs,
      }),
    [
      devicesQuery.data,
      computersQuery.data,
      healthQuery.data,
      botsQuery.data,
      online,
      eventStreamState,
      effectiveNowMs,
    ],
  );

  return {
    ...classified,
    isLoading,
    isError,
    refetch,
  };
}
