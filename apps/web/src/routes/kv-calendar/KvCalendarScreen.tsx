import { useMemo, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { components } from '@hugo/api-client-ts';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  DialogClose,
  DialogContent,
  DialogRoot,
  Input,
  ScreenState,
  StatusPill,
  type ScreenLifecycleState,
} from '../../components/ui';
import { createIdempotencyKey, useApiClient } from '../../app/api';
import { useOnlineStatus, usePermissions } from '../../app/auth';

type KVEntry = components['schemas']['KVEntry'];
type KVNamespace = components['schemas']['KVNamespace'];
type KVValueType = components['schemas']['KVValueType'];
type CalendarNow = components['schemas']['CalendarNow'];
type CalendarEvent = components['schemas']['CalendarEvent'];
type CalendarEventKind = components['schemas']['CalendarEventKind'];

type CalendarRange = 'day' | 'week' | 'month';

function formatInTimeZone(iso: string, timeZone: string): string {
  try {
    const dt = new Date(iso);
    if (Number.isNaN(dt.getTime())) return iso;
    const formatted = new Intl.DateTimeFormat('en-US', {
      timeZone,
      year: 'numeric',
      month: 'short',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
      hour12: false,
    }).format(dt);
    return `${formatted} (${timeZone})`;
  } catch {
    return `${iso} (${timeZone})`;
  }
}

function serializeValue(val: unknown): string {
  if (typeof val === 'string') return val;
  if (val === undefined) return '';
  try {
    return JSON.stringify(val);
  } catch {
    return String(val);
  }
}

function parseValueByType(raw: string, valueType: KVValueType): unknown {
  switch (valueType) {
    case 'number': {
      const n = Number(raw);
      return Number.isNaN(n) ? raw : n;
    }
    case 'boolean':
      return raw.trim().toLowerCase() === 'true';
    case 'json':
    case 'list':
      try {
        return JSON.parse(raw);
      } catch {
        return raw;
      }
    case 'string':
    case 'datetime':
      return raw;
    default: {
      const _exhaustive: never = valueType;
      return _exhaustive;
    }
  }
}

function rangeBounds(range: CalendarRange): { from: string; to: string } {
  const now = new Date();
  const start = new Date(now);
  const end = new Date(now);
  switch (range) {
    case 'day':
      end.setUTCDate(end.getUTCDate() + 1);
      break;
    case 'week':
      end.setUTCDate(end.getUTCDate() + 7);
      break;
    case 'month':
      end.setUTCDate(end.getUTCDate() + 30);
      break;
    default: {
      const _exhaustive: never = range;
      return _exhaustive;
    }
  }
  return { from: start.toISOString(), to: end.toISOString() };
}

function problemMessage(error: unknown, fallback: string): string {
  if (error && typeof error === 'object') {
    const rec = error as Record<string, unknown>;
    if (typeof rec.detail === 'string' && rec.detail.trim() !== '') return rec.detail;
    if (typeof rec.title === 'string' && rec.title.trim() !== '') return rec.title;
  }
  return fallback;
}

export interface KvCalendarScreenProps {
  botId?: string;
  initialNamespace?: KVNamespace;
  initialSection?: 'kv' | 'calendar';
}

export function KvCalendarScreen({
  botId = 'atlas',
  initialNamespace = 'bot',
  initialSection = 'kv',
}: KvCalendarScreenProps) {
  const api = useApiClient();
  const queryClient = useQueryClient();
  const online = useOnlineStatus();
  const { permissionsLoaded, hasPermission } = usePermissions();

  const canReadKv = hasPermission('kv', 'read');
  const canWriteKv = hasPermission('kv', 'write');
  const canAdminKv = hasPermission('kv', 'admin');
  const canReadCalendar = hasPermission('calendar', 'read');
  const canWriteCalendar = hasPermission('calendar', 'write');

  const [namespace, setNamespace] = useState<KVNamespace>(initialNamespace);
  const [taskSlug, setTaskSlug] = useState<string>('weekly-report');
  const [selectedKey, setSelectedKey] = useState<string | null>(null);
  const [editValue, setEditValue] = useState<string>('');
  const [editValueType, setEditValueType] = useState<KVValueType>('string');
  const [editTtl, setEditTtl] = useState<string>('');
  const [editPinned, setEditPinned] = useState<boolean>(false);
  const [editVersion, setEditVersion] = useState<number | undefined>(undefined);
  const [kvConflict, setKvConflict] = useState<{
    message: string;
    latestEntry?: KVEntry;
  } | null>(null);
  const [deleteKvTarget, setDeleteKvTarget] = useState<KVEntry | null>(null);

  const [calendarRange, setCalendarRange] = useState<CalendarRange>('week');
  const [newEventOpen, setNewEventOpen] = useState<boolean>(false);
  const [newEventKind, setNewEventKind] = useState<CalendarEventKind>('reminder');
  const [newEventTitle, setNewEventTitle] = useState<string>('');
  const [newEventStartsAt, setNewEventStartsAt] = useState<string>('2026-12-13T14:00:00Z');
  const [newEventNotes, setNewEventNotes] = useState<string>('');

  const [selectedEventId, setSelectedEventId] = useState<string | null>(null);
  const [editEventTitle, setEditEventTitle] = useState<string>('');
  const [editEventNotes, setEditEventNotes] = useState<string>('');
  const [cancelEventTarget, setCancelEventTarget] = useState<CalendarEvent | null>(null);

  const [statusBanner, setStatusBanner] = useState<string | null>(null);
  const [errorBanner, setErrorBanner] = useState<string | null>(null);

  const kvQuery = useQuery<KVEntry[]>({
    queryKey: ['kv-entries', namespace, botId, taskSlug],
    enabled: canReadKv,
    queryFn: async ({ signal }) => {
      if (namespace === 'account') {
        const { data, error, response } = await api.GET('/api/v1/kv', { signal });
        if (!response.ok || !data) {
          throw new Error(problemMessage(error, `Failed to load account KV (HTTP ${response.status}).`));
        }
        return data.items;
      }
      const { data, error, response } = await api.GET('/api/v1/bots/{botId}/kv', {
        params: {
          path: { botId },
          query: {
            namespace,
            task_slug: namespace === 'task' ? taskSlug : undefined,
          },
        },
        signal,
      });
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Failed to load bot KV (HTTP ${response.status}).`));
      }
      return data.items;
    },
  });

  const calendarNowQuery = useQuery<CalendarNow>({
    queryKey: ['calendar-now', botId],
    enabled: canReadCalendar,
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/calendar/now', {
        params: { query: { bot_id: botId } },
        signal,
      });
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Failed to load calendar clock (HTTP ${response.status}).`));
      }
      return data;
    },
  });

  const bounds = useMemo(() => rangeBounds(calendarRange), [calendarRange]);

  const calendarEventsQuery = useQuery<CalendarEvent[]>({
    queryKey: ['calendar-events', botId, calendarRange],
    enabled: canReadCalendar,
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET('/api/v1/calendar/events', {
        params: {
          query: {
            bot_id: botId,
            from: bounds.from,
            to: bounds.to,
            include_projected: true,
          },
        },
        signal,
      });
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Failed to load calendar events (HTTP ${response.status}).`));
      }
      return data.items;
    },
  });

  const entries = kvQuery.data ?? [];
  const selectedEntry = useMemo(
    () => entries.find((e) => e.key === selectedKey) ?? entries[0],
    [entries, selectedKey],
  );

  const selectEntryForEdit = (entry: KVEntry) => {
    setSelectedKey(entry.key);
    setEditValue(serializeValue(entry.value));
    setEditValueType(entry.value_type);
    setEditTtl(entry.ttl_seconds !== undefined ? String(entry.ttl_seconds) : '');
    setEditPinned(Boolean(entry.pinned));
    setEditVersion(entry.version);
    setKvConflict(null);
  };

  const putKvMutation = useMutation({
    mutationFn: async ({
      key,
      value,
      valueType,
      expectedVersion,
      pinned,
      ttlSeconds,
    }: {
      key: string;
      value: unknown;
      valueType: KVValueType;
      expectedVersion?: number;
      pinned?: boolean;
      ttlSeconds?: number;
    }) => {
      setErrorBanner(null);
      setKvConflict(null);

      const body: components['schemas']['KVPutRequest'] = {
        value,
        value_type: valueType,
        expected_version: expectedVersion,
        pinned,
        ttl_seconds: ttlSeconds,
      };

      const result =
        namespace === 'account'
          ? await api.PUT('/api/v1/kv/{key}', {
              params: {
                path: { key },
                header: { 'Idempotency-Key': createIdempotencyKey('kv-put') },
              },
              body,
            })
          : await api.PUT('/api/v1/bots/{botId}/kv/{key}', {
              params: {
                path: { botId, key },
                query: {
                  namespace,
                  task_slug: namespace === 'task' ? taskSlug : undefined,
                },
                header: { 'Idempotency-Key': createIdempotencyKey('kv-put') },
              },
              body,
            });

      if (result.response.status === 409) {
        let latestEntry: KVEntry | undefined;
        const latestRes =
          namespace === 'account'
            ? await api.GET('/api/v1/kv/{key}', { params: { path: { key } } })
            : await api.GET('/api/v1/bots/{botId}/kv/{key}', {
                params: {
                  path: { botId, key },
                  query: {
                    namespace,
                    task_slug: namespace === 'task' ? taskSlug : undefined,
                  },
                },
              });
        if (latestRes.response.ok && latestRes.data) {
          latestEntry = latestRes.data;
        }
        setKvConflict({
          message: problemMessage(
            result.error,
            `Version conflict (409) saving "${key}". Reload latest version before retrying.`,
          ),
          latestEntry,
        });
        throw new Error('KV_CONFLICT');
      }

      if (!result.response.ok || !result.data) {
        throw new Error(
          problemMessage(result.error, `Failed to save KV entry (HTTP ${result.response.status}).`),
        );
      }
      return result.data;
    },
    onSuccess: async (saved) => {
      setStatusBanner(`Saved KV key "${saved.key}" (v${saved.version}).`);
      selectEntryForEdit(saved);
      await queryClient.invalidateQueries({ queryKey: ['kv-entries', namespace, botId, taskSlug] });
    },
    onError: (err) => {
      if (err instanceof Error && err.message === 'KV_CONFLICT') {
        return;
      }
      setErrorBanner(err instanceof Error ? err.message : 'KV save failed.');
    },
  });

  const deleteKvMutation = useMutation({
    mutationFn: async (entry: KVEntry) => {
      setErrorBanner(null);
      const res =
        namespace === 'account'
          ? await api.DELETE('/api/v1/kv/{key}', {
              params: {
                path: { key: entry.key },
                header: { 'Idempotency-Key': createIdempotencyKey('kv-del') },
              },
            })
          : await api.DELETE('/api/v1/bots/{botId}/kv/{key}', {
              params: {
                path: { botId, key: entry.key },
                query: {
                  namespace,
                  task_slug: namespace === 'task' ? taskSlug : undefined,
                },
                header: { 'Idempotency-Key': createIdempotencyKey('kv-del') },
              },
            });
      if (!res.response.ok) {
        throw new Error(problemMessage(res.error, `Failed to delete KV key (HTTP ${res.response.status}).`));
      }
    },
    onSuccess: async () => {
      setDeleteKvTarget(null);
      setSelectedKey(null);
      setStatusBanner('Deleted KV entry.');
      await queryClient.invalidateQueries({ queryKey: ['kv-entries', namespace, botId, taskSlug] });
    },
    onError: (err) => setErrorBanner(err instanceof Error ? err.message : 'KV delete failed.'),
  });

  const createEventMutation = useMutation({
    mutationFn: async () => {
      setErrorBanner(null);
      const tz = calendarNowQuery.data?.timezone ?? 'UTC';
      const { data, error, response } = await api.POST('/api/v1/calendar/events', {
        params: { header: { 'Idempotency-Key': createIdempotencyKey('cal-create') } },
        body: {
          bot_id: botId,
          kind: newEventKind,
          title: newEventTitle.trim(),
          starts_at: newEventStartsAt.trim(),
          timezone: tz,
          notes: newEventNotes.trim() || undefined,
        },
      });
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Failed to create event (HTTP ${response.status}).`));
      }
      return data;
    },
    onSuccess: async (created) => {
      setNewEventOpen(false);
      setNewEventTitle('');
      setNewEventNotes('');
      setStatusBanner(`Created calendar event "${created.title}".`);
      await queryClient.invalidateQueries({ queryKey: ['calendar-events'] });
    },
    onError: (err) => setErrorBanner(err instanceof Error ? err.message : 'Event create failed.'),
  });

  const updateEventMutation = useMutation({
    mutationFn: async (event: CalendarEvent) => {
      setErrorBanner(null);
      const { data, error, response } = await api.PATCH('/api/v1/calendar/events/{eventId}', {
        params: {
          path: { eventId: event.id },
          header: { 'Idempotency-Key': createIdempotencyKey('cal-update') },
        },
        body: {
          title: editEventTitle.trim() || event.title,
          notes: editEventNotes.trim() || undefined,
          expected_version: event.version,
        },
      });
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Failed to save event (HTTP ${response.status}).`));
      }
      return data;
    },
    onSuccess: async (updated) => {
      setStatusBanner(`Saved event "${updated.title}".`);
      await queryClient.invalidateQueries({ queryKey: ['calendar-events'] });
    },
    onError: (err) => setErrorBanner(err instanceof Error ? err.message : 'Event update failed.'),
  });

  const cancelEventMutation = useMutation({
    mutationFn: async (event: CalendarEvent) => {
      setErrorBanner(null);
      const { data, error, response } = await api.POST('/api/v1/calendar/events/{eventId}/cancel', {
        params: {
          path: { eventId: event.id },
          header: { 'Idempotency-Key': createIdempotencyKey('cal-cancel') },
        },
        body: {
          expected_version: event.version,
        },
      });
      if (!response.ok || !data) {
        throw new Error(problemMessage(error, `Failed to cancel event (HTTP ${response.status}).`));
      }
      return data;
    },
    onSuccess: async () => {
      setCancelEventTarget(null);
      setStatusBanner('Cancelled calendar event.');
      await queryClient.invalidateQueries({ queryKey: ['calendar-events'] });
    },
    onError: (err) => setErrorBanner(err instanceof Error ? err.message : 'Event cancel failed.'),
  });

  if (permissionsLoaded && !canReadKv && !canReadCalendar) {
    return (
      <section data-testid="screen-kv-calendar" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="You do not have permission to view KV memory or calendar."
          />
        </div>
      </section>
    );
  }

  const events = calendarEventsQuery.data ?? [];
  const selectedEvent = events.find((e) => e.id === selectedEventId) ?? events[0];
  const displayTimezone = calendarNowQuery.data?.timezone ?? 'UTC';

  let lifecycle: ScreenLifecycleState = 'ready';
  if (!online && entries.length === 0 && events.length === 0) {
    lifecycle = 'offline';
  } else if (!permissionsLoaded || (canReadKv && kvQuery.isPending && canReadCalendar && calendarEventsQuery.isPending)) {
    lifecycle = 'loading';
  } else if ((canReadKv && kvQuery.isError) && (!canReadCalendar || calendarEventsQuery.isError)) {
    lifecycle = !online ? 'offline' : 'error';
  }

  const canModifyCurrentNamespace = namespace === 'account' ? canAdminKv : canWriteKv;

  return (
    <section
      data-testid="screen-kv-calendar"
      data-initial-section={initialSection}
      className="space-y-4"
    >
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">KV Memory &amp; Calendar</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Structured key-value memory and bot-timezone calendar for <code className="font-mono">@{botId}</code>.
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <StatusPill tone={online ? 'ok' : 'warn'} label={online ? 'Ready' : 'Offline'} />
          {calendarNowQuery.data && (
            <StatusPill
              data-testid="calendar-timezone-pill"
              tone="info"
              label={`${calendarNowQuery.data.timezone} (${calendarNowQuery.data.utc_offset}) · source: ${calendarNowQuery.data.timezone_source ?? 'default'}`}
            />
          )}
        </div>
      </header>

      {statusBanner && (
        <div role="status" className="border px-3 py-2 text-sm">
          {statusBanner}
        </div>
      )}
      {errorBanner && (
        <div role="alert" className="border px-3 py-2 text-sm" style={{ color: 'var(--hugo-status-error)' }}>
          {errorBanner}
        </div>
      )}

      <ScreenState
        state={lifecycle}
        errorMessage="Unable to load KV memory or calendar."
        onRetry={() => {
          void kvQuery.refetch();
          void calendarNowQuery.refetch();
          void calendarEventsQuery.refetch();
        }}
      >
        <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
          {/* KV Panel */}
          {canReadKv && (
            <Card>
              <CardHeader>
                <CardTitle>KV Memory</CardTitle>
                <CardDescription>Optimistic concurrency with version CAS, pinning, and taint review</CardDescription>
                <div className="mt-2 flex flex-wrap items-center gap-2">
                  {(['bot', 'task', 'account'] as const).map((ns) => (
                    <Button
                      key={ns}
                      data-testid="kv-namespace-tab"
                      data-namespace={ns}
                      variant={namespace === ns ? 'primary' : 'outline'}
                      size="sm"
                      onClick={() => {
                        setNamespace(ns);
                        setSelectedKey(null);
                        setKvConflict(null);
                      }}
                    >
                      {ns}
                    </Button>
                  ))}
                  {namespace === 'task' && (
                    <Input
                      aria-label="Task slug"
                      value={taskSlug}
                      onChange={(e) => setTaskSlug(e.target.value)}
                      className="w-40"
                    />
                  )}
                </div>
              </CardHeader>

              <CardContent className="space-y-4">
                {kvConflict && (
                  <div
                    role="alert"
                    data-testid="kv-conflict-alert"
                    className="space-y-2 border p-3 text-sm"
                    style={{
                      borderColor: 'var(--hugo-status-error)',
                      backgroundColor: 'var(--hugo-status-error-surface)',
                      color: 'var(--hugo-status-error)',
                      borderRadius: 'var(--hugo-radius-md)',
                    }}
                  >
                    <div>{kvConflict.message}</div>
                    {kvConflict.latestEntry && (
                      <div className="font-mono text-xs">
                        Latest v{kvConflict.latestEntry.version}:{' '}
                        {serializeValue(kvConflict.latestEntry.value)}
                      </div>
                    )}
                    <Button
                      data-testid="kv-conflict-reload"
                      variant="outline"
                      size="sm"
                      onClick={async () => {
                        if (kvConflict.latestEntry) {
                          selectEntryForEdit(kvConflict.latestEntry);
                        }
                        setKvConflict(null);
                        await kvQuery.refetch();
                      }}
                    >
                      Reload latest
                    </Button>
                  </div>
                )}

                {kvQuery.isPending ? (
                  <ScreenState state="loading" />
                ) : kvQuery.isError ? (
                  <ScreenState
                    state="error"
                    errorMessage={
                      kvQuery.error instanceof Error ? kvQuery.error.message : 'KV load failed.'
                    }
                    onRetry={() => void kvQuery.refetch()}
                  />
                ) : entries.length === 0 ? (
                  <ScreenState
                    state="empty"
                    emptyTitle={`No ${namespace} KV entries`}
                    emptyDescription="Entries written by people or bots appear here."
                  />
                ) : (
                  <ul className="m-0 list-none space-y-2 p-0">
                    {entries.map((entry) => {
                      const isSelected = selectedEntry?.key === entry.key;
                      return (
                        <li
                          key={entry.key}
                          className="space-y-2 border p-2.5 text-sm"
                          style={{
                            borderColor: isSelected
                              ? 'var(--hugo-identity-teal)'
                              : 'var(--hugo-fill-border)',
                            borderRadius: 'var(--hugo-radius-sm)',
                          }}
                        >
                          <div className="flex flex-wrap items-center justify-between gap-2">
                            <button
                              type="button"
                              data-testid="kv-row"
                              data-kv-key={entry.key}
                              onClick={() => selectEntryForEdit(entry)}
                              className="cursor-pointer border-0 bg-transparent p-0 text-left font-mono text-xs font-semibold"
                            >
                              {entry.key}
                            </button>
                            <div className="flex flex-wrap items-center gap-1.5">
                              <StatusPill tone="idle" label={`v${entry.version}`} />
                              <StatusPill tone="info" label={entry.value_type} />
                              {entry.pinned && <StatusPill tone="ok" label="Pinned" />}
                              {entry.tainted && <StatusPill tone="warn" label="Tainted" />}
                            </div>
                          </div>
                          <div className="font-mono text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                            {serializeValue(entry.value)}
                          </div>
                          {canModifyCurrentNamespace && (
                            <div className="flex flex-wrap gap-1.5">
                              <Button
                                data-testid="kv-pin-toggle"
                                variant="outline"
                                size="sm"
                                onClick={() =>
                                  putKvMutation.mutate({
                                    key: entry.key,
                                    value: entry.value,
                                    valueType: entry.value_type,
                                    expectedVersion: entry.version,
                                    pinned: !entry.pinned,
                                  })
                                }
                              >
                                {entry.pinned ? 'Unpin' : 'Pin'}
                              </Button>
                              {entry.tainted && (
                                <Button
                                  data-testid="kv-confirm-tainted"
                                  variant="primary"
                                  size="sm"
                                  onClick={() =>
                                    putKvMutation.mutate({
                                      key: entry.key,
                                      value: entry.value,
                                      valueType: entry.value_type,
                                      expectedVersion: entry.version,
                                      pinned: entry.pinned,
                                    })
                                  }
                                >
                                  Confirm tainted
                                </Button>
                              )}
                              <Button
                                data-testid="kv-delete"
                                variant="danger"
                                size="sm"
                                onClick={() => setDeleteKvTarget(entry)}
                              >
                                Delete
                              </Button>
                            </div>
                          )}
                        </li>
                      );
                    })}
                  </ul>
                )}

                {selectedEntry && canModifyCurrentNamespace && (
                  <div
                    data-testid="kv-editor"
                    className="space-y-2 border-t pt-3"
                  >
                    <div className="text-xs font-semibold">
                      Editing <code className="font-mono">{selectedEntry.key}</code> (expected v
                      {editVersion ?? selectedEntry.version})
                    </div>
                    <div className="flex flex-wrap gap-2">
                      <select
                        aria-label="KV value type"
                        value={editValueType}
                        onChange={(e) => setEditValueType(e.target.value as KVValueType)}
                        className="border px-2 py-1 text-xs"
                      >
                        <option value="string">string</option>
                        <option value="number">number</option>
                        <option value="boolean">boolean</option>
                        <option value="json">json</option>
                        <option value="datetime">datetime</option>
                        <option value="list">list</option>
                      </select>
                      <Input
                        aria-label="KV value"
                        data-testid="kv-edit-value"
                        value={editValue}
                        onChange={(e) => setEditValue(e.target.value)}
                        className="flex-1"
                      />
                      <Input
                        aria-label="TTL seconds"
                        placeholder="TTL (sec)"
                        value={editTtl}
                        onChange={(e) => setEditTtl(e.target.value)}
                        className="w-28"
                      />
                    </div>
                    <Button
                      data-testid="kv-edit-save"
                      variant="primary"
                      size="sm"
                      disabled={putKvMutation.isPending}
                      onClick={() =>
                        putKvMutation.mutate({
                          key: selectedEntry.key,
                          value: parseValueByType(editValue, editValueType),
                          valueType: editValueType,
                          expectedVersion: editVersion ?? selectedEntry.version,
                          pinned: editPinned,
                          ttlSeconds: editTtl.trim() ? Number(editTtl) : undefined,
                        })
                      }
                    >
                      Save entry
                    </Button>
                  </div>
                )}
              </CardContent>
            </Card>
          )}

          {/* Calendar Panel */}
          {canReadCalendar && (
            <Card>
              <CardHeader>
                <div className="flex flex-wrap items-start justify-between gap-2">
                  <div>
                    <CardTitle>Calendar &amp; Clock</CardTitle>
                    {calendarNowQuery.data ? (
                      <CardDescription data-testid="calendar-now-readout">
                        {calendarNowQuery.data.day_of_week} · {calendarNowQuery.data.local_date}{' '}
                        {calendarNowQuery.data.local_time ?? ''} ·{' '}
                        <strong>{calendarNowQuery.data.timezone}</strong> (source:{' '}
                        {calendarNowQuery.data.timezone_source ?? 'default'})
                      </CardDescription>
                    ) : (
                      <CardDescription>Bot-timezone agenda and reminders</CardDescription>
                    )}
                  </div>
                  <div className="flex flex-wrap items-center gap-2">
                    <div data-testid="calendar-range" className="inline-flex gap-1">
                      {(['day', 'week', 'month'] as const).map((r) => (
                        <Button
                          key={r}
                          variant={calendarRange === r ? 'primary' : 'outline'}
                          size="sm"
                          onClick={() => setCalendarRange(r)}
                        >
                          {r}
                        </Button>
                      ))}
                    </div>
                    {canWriteCalendar && (
                      <Button
                        data-testid="calendar-event-new"
                        variant="primary"
                        size="sm"
                        onClick={() => setNewEventOpen((prev) => !prev)}
                      >
                        New event
                      </Button>
                    )}
                  </div>
                </div>
              </CardHeader>

              <CardContent className="space-y-4">
                {canWriteCalendar && newEventOpen && (
                  <div
                    data-testid="calendar-event-form"
                    className="space-y-2 border p-3"
                    style={{
                      borderColor: 'var(--hugo-fill-border-strong)',
                      borderRadius: 'var(--hugo-radius-md)',
                    }}
                  >
                    <div className="flex flex-wrap gap-2">
                      <select
                        aria-label="Event kind"
                        value={newEventKind}
                        onChange={(e) => setNewEventKind(e.target.value as CalendarEventKind)}
                        className="border px-2 py-1 text-xs"
                      >
                        <option value="reminder">reminder</option>
                        <option value="deadline">deadline</option>
                        <option value="event">event</option>
                        <option value="window">window</option>
                        <option value="milestone">milestone</option>
                      </select>
                      <Input
                        aria-label="Event title"
                        placeholder="Title"
                        value={newEventTitle}
                        onChange={(e) => setNewEventTitle(e.target.value)}
                        className="flex-1"
                      />
                    </div>
                    <Input
                      aria-label="Starts at ISO"
                      placeholder="2026-12-13T14:00:00Z"
                      value={newEventStartsAt}
                      onChange={(e) => setNewEventStartsAt(e.target.value)}
                    />
                    <Input
                      aria-label="Event notes"
                      placeholder="Optional notes"
                      value={newEventNotes}
                      onChange={(e) => setNewEventNotes(e.target.value)}
                    />
                    <div className="flex gap-2">
                      <Button
                        data-testid="calendar-event-submit"
                        variant="primary"
                        size="sm"
                        disabled={!newEventTitle.trim() || createEventMutation.isPending}
                        onClick={() => createEventMutation.mutate()}
                      >
                        Create event
                      </Button>
                      <Button variant="ghost" size="sm" onClick={() => setNewEventOpen(false)}>
                        Cancel
                      </Button>
                    </div>
                  </div>
                )}

                {calendarEventsQuery.isPending ? (
                  <ScreenState state="loading" />
                ) : calendarEventsQuery.isError ? (
                  <ScreenState
                    state="error"
                    errorMessage={
                      calendarEventsQuery.error instanceof Error
                        ? calendarEventsQuery.error.message
                        : 'Calendar load failed.'
                    }
                    onRetry={() => void calendarEventsQuery.refetch()}
                  />
                ) : events.length === 0 ? (
                  <ScreenState
                    state="empty"
                    emptyTitle="No events in this range"
                    emptyDescription="Create an event or widen the range to week or month."
                  />
                ) : (
                  <ul className="m-0 list-none space-y-2 p-0">
                    {events.map((ev) => {
                      const isProjected = Boolean(ev.projected);
                      const tz = ev.timezone || displayTimezone;
                      return (
                        <li
                          key={ev.id}
                          className="space-y-1.5 border p-2.5 text-sm"
                          style={{
                            borderColor:
                              selectedEvent?.id === ev.id
                                ? 'var(--hugo-identity-teal)'
                                : 'var(--hugo-fill-border)',
                            borderRadius: 'var(--hugo-radius-sm)',
                          }}
                        >
                          <button
                            type="button"
                            data-testid="calendar-event-row"
                            data-event-id={ev.id}
                            onClick={() => {
                              setSelectedEventId(ev.id);
                              setEditEventTitle(ev.title);
                              setEditEventNotes(ev.notes ?? '');
                            }}
                            className="flex w-full cursor-pointer flex-wrap items-center justify-between gap-2 border-0 bg-transparent p-0 text-left"
                          >
                            <div>
                              <div className="font-medium">{ev.title}</div>
                              <div className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                                {formatInTimeZone(ev.starts_at, tz)}
                              </div>
                            </div>
                            <div className="flex flex-wrap items-center gap-1.5">
                              <StatusPill tone="info" label={ev.kind} />
                              <StatusPill
                                tone={ev.status === 'cancelled' ? 'error' : 'ok'}
                                label={ev.status}
                              />
                              {isProjected && <StatusPill tone="idle" label="Projected" />}
                            </div>
                          </button>
                        </li>
                      );
                    })}
                  </ul>
                )}

                {selectedEvent && canWriteCalendar && !selectedEvent.projected && (
                  <div data-testid="calendar-event-editor" className="space-y-2 border-t pt-3">
                    <div className="text-xs font-semibold">Edit Event</div>
                    <Input
                      aria-label="Edit event title"
                      value={editEventTitle || selectedEvent.title}
                      onChange={(e) => setEditEventTitle(e.target.value)}
                    />
                    <Input
                      aria-label="Edit event notes"
                      value={editEventNotes}
                      onChange={(e) => setEditEventNotes(e.target.value)}
                    />
                    <div className="flex gap-2">
                      <Button
                        data-testid="calendar-event-save"
                        variant="primary"
                        size="sm"
                        disabled={updateEventMutation.isPending}
                        onClick={() => updateEventMutation.mutate(selectedEvent)}
                      >
                        Save event
                      </Button>
                      <Button
                        data-testid="calendar-event-cancel"
                        variant="danger"
                        size="sm"
                        onClick={() => setCancelEventTarget(selectedEvent)}
                      >
                        Cancel event
                      </Button>
                    </div>
                  </div>
                )}
              </CardContent>
            </Card>
          )}
        </div>
      </ScreenState>

      {/* Delete KV confirm */}
      <DialogRoot
        open={deleteKvTarget !== null}
        onOpenChange={(open) => !open && setDeleteKvTarget(null)}
      >
        <DialogContent
          title="Delete KV entry?"
          description={deleteKvTarget ? `Delete key "${deleteKvTarget.key}"?` : undefined}
          data-testid="kv-delete-dialog"
        >
          <div className="flex justify-end gap-2">
            <DialogClose
              render={
                <Button variant="outline" size="sm">
                  Cancel
                </Button>
              }
            />
            <Button
              data-testid="kv-delete-confirm"
              variant="danger"
              size="sm"
              disabled={deleteKvMutation.isPending}
              onClick={() => {
                if (deleteKvTarget) deleteKvMutation.mutate(deleteKvTarget);
              }}
            >
              Confirm delete
            </Button>
          </div>
        </DialogContent>
      </DialogRoot>

      {/* Cancel event confirm */}
      <DialogRoot
        open={cancelEventTarget !== null}
        onOpenChange={(open) => !open && setCancelEventTarget(null)}
      >
        <DialogContent
          title="Cancel calendar event?"
          description={cancelEventTarget ? `Cancel "${cancelEventTarget.title}"?` : undefined}
          data-testid="calendar-cancel-dialog"
        >
          <div className="flex justify-end gap-2">
            <DialogClose
              render={
                <Button variant="outline" size="sm">
                  Keep event
                </Button>
              }
            />
            <Button
              data-testid="calendar-cancel-confirm"
              variant="danger"
              size="sm"
              disabled={cancelEventMutation.isPending}
              onClick={() => {
                if (cancelEventTarget) cancelEventMutation.mutate(cancelEventTarget);
              }}
            >
              Confirm cancel
            </Button>
          </div>
        </DialogContent>
      </DialogRoot>
    </section>
  );
}
