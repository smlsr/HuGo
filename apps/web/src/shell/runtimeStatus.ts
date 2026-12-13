import { useCallback, useEffect, useMemo, useState, useSyncExternalStore } from 'react';
import { useQuery } from '@tanstack/react-query';
import type { components } from '@hugo/api-client-ts';
import { useApiClient, type ApiClient } from '../app/api';
import { useAuth, useOnlineStatus, usePermissions } from '../app/auth';
import type { StatusTone } from '../components/ui';

type Device = components['schemas']['Device'];
type Computer = components['schemas']['Computer'];
type Bot = components['schemas']['Bot'];

export type EventStreamState = 'live' | 'polling' | 'offline';

/**
 * Maximum age of a device/computer heartbeat to be considered currently connected.
 * Prevents stale seeded rows (e.g. months-old `last_seen_at` in `210-devices.yaml`)
 * from falsely displaying as live connected Bot Servers or Companions.
 */
export const HEARTBEAT_FRESHNESS_MS = 5 * 60 * 1000;

const RUNTIME_POLL_INTERVAL_MS = 30_000;

export interface NamedBotSummary {
  readonly id: string;
  readonly name: string;
  readonly placement: string;
}

export interface BotServerItem {
  readonly id: string;
  readonly name: string;
  readonly source: 'device';
  readonly kindLabel: string;
  readonly version?: string;
  readonly lastSeenAt?: string;
  readonly connected: boolean;
  readonly reauthRequired?: boolean;
  readonly bots: readonly NamedBotSummary[];
}

export interface CompanionItem {
  readonly id: string;
  readonly name: string;
  readonly platformLabel: string;
  readonly source: 'device' | 'computer';
  readonly stateLabel: string;
  readonly version?: string;
  readonly lastSeenAt?: string;
  readonly connected: boolean;
  readonly reauthRequired?: boolean;
  readonly bots: readonly NamedBotSummary[];
}

export interface RuntimeConnectivitySummary {
  readonly online: boolean;
  readonly isLoading: boolean;
  readonly isError: boolean;
  readonly connectedBotServers: number;
  readonly connectedCompanions: number;
  readonly botServers: readonly BotServerItem[];
  readonly companions: readonly CompanionItem[];
  readonly eventStreamState: EventStreamState;
  readonly summaryLabel: string;
  readonly summaryTone: StatusTone;
  readonly refetch: () => void;
}

// Lightweight reactive store so RosterRoute can publish WebSocket/polling stream state
// to the upper-right RuntimeConnectivityBar without opening duplicate sockets.
// Defaults to 'polling' so non-roster routes never falsely claim a live WebSocket;
// offline state is always derived dynamically from `useOnlineStatus()`.
let currentEventStreamState: 'live' | 'polling' = 'polling';
const streamListeners = new Set<() => void>();

export function setEventStreamState(next: EventStreamState): void {
  const normalized: 'live' | 'polling' = next === 'live' ? 'live' : 'polling';
  if (currentEventStreamState === normalized) return;
  currentEventStreamState = normalized;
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
    () => 'polling' as const,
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
  const key = ep || k;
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
    case 'web':
      return 'Web Companion';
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

const COMPANION_ENDPOINT_KINDS = new Set([
  'ios',
  'android',
  'macos',
  'windows',
  'web',
  'companion',
]);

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

/**
 * Distinguishes Companion devices from Local/Host Bot Servers (`hugod`).
 * Checks `endpoint_kind` FIRST because paired human/mobile endpoints (`ios`,
 * `android`, `macos`, `windows`, `web`) are stored in Postgres with
 * `devices.kind = 'desktop'` and identified by `endpoint_kind`. Checks
 * explicit Bot Server `kind` BEFORE `token_class` because `devices.token_class`
 * defaults to `companion_daemon` for all rows including `desktop`/`server` hosts.
 */
function isCompanionDevice(device: Device): boolean {
  const kind = (device.kind ?? '').trim().toLowerCase();
  const endpointKind = (device.endpoint_kind ?? '').trim().toLowerCase();
  const tokenClass = (device.token_class ?? '').trim().toLowerCase();

  if (COMPANION_ENDPOINT_KINDS.has(endpointKind)) {
    return true;
  }
  if (COMPANION_DEVICE_KINDS.has(kind)) {
    return true;
  }
  if (BOT_SERVER_DEVICE_KINDS.has(kind)) {
    return false;
  }
  if (kind === '' && endpointKind === '' && tokenClass === 'companion_daemon') {
    return true;
  }
  return false;
}

function isComputerRunning(state: string | undefined): boolean {
  const normalized = (state ?? '').trim().toLowerCase();
  return normalized === 'running' || normalized === 'ready' || normalized === 'online';
}

export interface ClassifyRuntimeConnectivityInput {
  readonly devices: readonly Device[];
  readonly computers: readonly Computer[];
  readonly bots: readonly Bot[];
  readonly online: boolean;
  readonly eventStreamState: EventStreamState;
  readonly nowMs?: number;
  readonly freshnessWindowMs?: number;
}

/**
 * Classifies strictly tenant-scoped `/api/v1/devices`, `/api/v1/computers`, and
 * `/api/v1/bots` into Local/Host Bot Servers (`hugod`) and Companions with
 * heartbeat freshness filtering and named-bot attribution.
 * Never consumes global unauthenticated `/api/v1/healthz` rows so tenant
 * isolation is strictly preserved and redacted `agent-N` rows never double-count.
 */
export function classifyRuntimeConnectivity(
  input: ClassifyRuntimeConnectivityInput,
): Omit<RuntimeConnectivitySummary, 'isLoading' | 'isError' | 'refetch'> {
  const {
    devices,
    computers,
    bots,
    online,
    eventStreamState,
    nowMs = Date.now(),
    freshnessWindowMs = HEARTBEAT_FRESHNESS_MS,
  } = input;

  const localBots: NamedBotSummary[] = [];
  const botsByComputerId = new Map<string, NamedBotSummary[]>();

  for (const bot of bots) {
    const id = bot.id?.trim() || '';
    const name = bot.name?.trim() || id;
    if (!id && !name) continue;
    const summary: NamedBotSummary = {
      id: id || name,
      name,
      placement: bot.placement ?? 'local',
    };
    if ((bot.placement ?? 'local') === 'local') {
      localBots.push(summary);
    }
    const compId = bot.computer_id?.trim();
    if (compId) {
      const existing = botsByComputerId.get(compId);
      if (existing) {
        existing.push(summary);
      } else {
        botsByComputerId.set(compId, [summary]);
      }
    }
  }

  const botServersById = new Map<string, BotServerItem>();
  const companionsByKey = new Map<string, CompanionItem>();
  const companionKeyByDeviceId = new Map<string, string>();

  // 1. Tenant-scoped paired devices from GET /api/v1/devices (skip revoked).
  for (const dev of devices) {
    if (dev.revoked_at) continue;
    const id = dev.id?.trim() || '';
    if (!id) continue;
    const name = dev.name?.trim() || id;
    const reauthRequired = Boolean(dev.reauth_required);
    const fresh = isFreshTimestamp(dev.last_seen_at, nowMs, freshnessWindowMs);
    const connected = online && !reauthRequired && fresh;

    if (isCompanionDevice(dev)) {
      const key = `dev:${id}`;
      companionKeyByDeviceId.set(id, key);
      companionsByKey.set(key, {
        id,
        name,
        platformLabel: formatPlatformLabel(dev.kind ?? 'companion', dev.endpoint_kind),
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
      botServersById.set(`dev:${id}`, {
        id,
        name,
        source: 'device',
        kindLabel: formatHostKindLabel(dev.kind ?? 'desktop'),
        version: dev.version,
        lastSeenAt: dev.last_seen_at,
        connected,
        reauthRequired,
        bots: connected ? localBots : [],
      });
    }
  }

  // 2. Tenant-scoped companion computers from GET /api/v1/computers (deduplicated via device_id).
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
        // Never allow a linked computer row to override an active re-auth block.
        const isReauthBlocked = Boolean(existing.reauthRequired);
        const mergedConnected = !isReauthBlocked && (existing.connected || connected);
        const mergedStateLabel = isReauthBlocked
          ? 'Re-auth required'
          : mergedConnected
            ? 'Connected'
            : stateLabel;
        companionsByKey.set(existingDeviceKey, {
          ...existing,
          name,
          platformLabel: formatPlatformLabel(comp.provider ?? 'companion'),
          connected: mergedConnected,
          stateLabel: mergedStateLabel,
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

  const botServers = [...botServersById.values()].sort((a, b) => {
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

export const RUNTIME_DEVICES_QUERY_KEY = ['shell', 'runtime', 'devices'] as const;
export const RUNTIME_COMPUTERS_QUERY_KEY = ['shell', 'runtime', 'computers'] as const;
export const RUNTIME_BOTS_QUERY_KEY = ['shell', 'runtime', 'bots'] as const;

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
  const auth = useAuth();
  const online = useOnlineStatus();
  const eventStreamState = useEventStreamState();
  const { permissionsLoaded, hasPermission } = usePermissions();
  const [clockNowMs, setClockNowMs] = useState(() => Date.now());

  useEffect(() => {
    if (!online) return;
    // Immediately advance clock when returning online so expired heartbeats cannot linger.
    setClockNowMs(Date.now());
    const timer = setInterval(() => {
      setClockNowMs(Date.now());
    }, RUNTIME_POLL_INTERVAL_MS);
    return () => clearInterval(timer);
  }, [online]);

  const isAuthenticated = auth.status === 'authenticated';
  const userScope = auth.user?.id ?? 'anon';
  const accountScope = auth.user?.accountId ?? 'none';

  const canReadDevices = isAuthenticated && permissionsLoaded && hasPermission('device', 'read');
  const canReadComputers =
    isAuthenticated && permissionsLoaded && hasPermission('computer', 'read');
  const canReadBots = isAuthenticated && permissionsLoaded && hasPermission('bot', 'read');

  const devicesQuery = useQuery({
    queryKey: [...RUNTIME_DEVICES_QUERY_KEY, userScope, accountScope] as const,
    enabled: online && canReadDevices,
    staleTime: 15_000,
    refetchInterval: online ? RUNTIME_POLL_INTERVAL_MS : false,
    queryFn: ({ signal }) => fetchRuntimeDevices(api, signal),
  });

  const computersQuery = useQuery({
    queryKey: [...RUNTIME_COMPUTERS_QUERY_KEY, userScope, accountScope] as const,
    enabled: online && canReadComputers,
    staleTime: 15_000,
    refetchInterval: online ? RUNTIME_POLL_INTERVAL_MS : false,
    queryFn: ({ signal }) => fetchRuntimeComputers(api, signal),
  });

  const botsQuery = useQuery({
    queryKey: [...RUNTIME_BOTS_QUERY_KEY, userScope, accountScope] as const,
    enabled: online && canReadBots,
    staleTime: 15_000,
    queryFn: ({ signal }) => fetchRuntimeBots(api, signal),
  });

  const refetch = useCallback(() => {
    setClockNowMs(Date.now());
    if (canReadDevices) void devicesQuery.refetch();
    if (canReadComputers) void computersQuery.refetch();
    if (canReadBots) void botsQuery.refetch();
  }, [canReadDevices, canReadComputers, canReadBots, devicesQuery, computersQuery, botsQuery]);

  const isLoading =
    online &&
    (!permissionsLoaded ||
      (canReadDevices && devicesQuery.isPending) ||
      (canReadComputers && computersQuery.isPending));

  const isError = devicesQuery.isError || computersQuery.isError;

  const effectiveNowMs = Math.max(
    clockNowMs,
    devicesQuery.dataUpdatedAt,
    computersQuery.dataUpdatedAt,
  );

  const classified = useMemo(
    () =>
      classifyRuntimeConnectivity({
        devices: devicesQuery.data ?? [],
        computers: computersQuery.data ?? [],
        bots: botsQuery.data ?? [],
        online,
        eventStreamState,
        nowMs: effectiveNowMs,
      }),
    [
      devicesQuery.data,
      computersQuery.data,
      botsQuery.data,
      online,
      eventStreamState,
      effectiveNowMs,
    ],
  );

  const summaryLabel =
    !isLoading && isError && classified.connectedBotServers === 0
      ? 'Bot Server Status Unavailable'
      : classified.summaryLabel;
  const summaryTone: StatusTone =
    !isLoading && isError && classified.connectedBotServers === 0
      ? 'error'
      : classified.summaryTone;

  return {
    ...classified,
    summaryLabel,
    summaryTone,
    isLoading,
    isError,
    refetch,
  };
}
