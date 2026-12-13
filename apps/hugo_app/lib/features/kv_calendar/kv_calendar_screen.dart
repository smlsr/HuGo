import 'dart:convert';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import '../../data/repos/collab_repositories.dart';

String kvNamespaceLabel(KVNamespace ns) {
  switch (ns) {
    case KVNamespace.bot:
      return 'Bot KV';
    case KVNamespace.task:
      return 'Task KV';
    case KVNamespace.account:
      return 'Account KV';
  }
}

/// S50 — Bot & Account KV and Calendar screen for Flutter.
class KvCalendarScreen extends ConsumerStatefulWidget {
  const KvCalendarScreen({
    super.key,
    required this.botId,
    this.initialNamespace = KVNamespace.bot,
    this.initialTaskSlug,
  });

  final String botId;
  final KVNamespace initialNamespace;
  final String? initialTaskSlug;

  @override
  ConsumerState<KvCalendarScreen> createState() => _KvCalendarScreenState();
}

class _KvCalendarScreenState extends ConsumerState<KvCalendarScreen> {
  bool _loading = true;
  String? _error;
  String? _statusMessage;

  late KVNamespace _namespace;
  String? _taskSlug;
  List<KVEntry> _entries = const <KVEntry>[];
  String? _selectedKey;
  String? _conflictMessage;
  KVEntry? _conflictLatest;

  CalendarNow? _calendarNow;
  List<CalendarEvent> _events = const <CalendarEvent>[];
  String _range = '7d';
  bool _showNewEvent = false;
  CalendarEvent? _editingEvent;

  final TextEditingController _kvKeyCtrl = TextEditingController();
  final TextEditingController _kvValueCtrl = TextEditingController();
  final TextEditingController _eventTitleCtrl = TextEditingController();
  final TextEditingController _eventStartsAtCtrl = TextEditingController();

  @override
  void initState() {
    super.initState();
    _namespace = widget.initialNamespace;
    _taskSlug = widget.initialTaskSlug;
    _load();
  }

  @override
  void dispose() {
    _kvKeyCtrl.dispose();
    _kvValueCtrl.dispose();
    _eventTitleCtrl.dispose();
    _eventStartsAtCtrl.dispose();
    super.dispose();
  }

  Future<void> _load() async {
    setState(() {
      _loading = true;
      _error = null;
    });
    ShellPermissions perms;
    try {
      perms = await ref.read(shellPermissionsProvider.future);
    } catch (_) {
      perms = ShellPermissions.empty();
    }
    try {
      List<KVEntry> entries = const <KVEntry>[];
      if (perms.can('kv', 'read')) {
        entries = await ref.read(kvRepositoryProvider).listKv(
              namespace: _namespace,
              botId: widget.botId,
              taskSlug: _taskSlug,
            );
      }

      CalendarNow? now;
      List<CalendarEvent> events = const <CalendarEvent>[];
      if (perms.can('calendar', 'read')) {
        final calRepo = ref.read(calendarRepositoryProvider);
        now = await calRepo.getCalendarNow(botId: widget.botId);
        final days = _range == 'today' ? 1 : (_range == '30d' ? 30 : 7);
        final from = now.now;
        final to = from.add(Duration(days: days));
        events = await calRepo.listEvents(
          botId: widget.botId,
          from: from,
          to: to,
        );
      }

      if (!mounted) return;
      setState(() {
        _entries = entries;
        _calendarNow = now;
        _events = events;
        _conflictMessage = null;
        _conflictLatest = null;
        _loading = false;
      });
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _error = e.toString();
        _loading = false;
      });
    }
  }

  void _selectEntry(KVEntry entry) {
    setState(() {
      _selectedKey = entry.key;
      _kvKeyCtrl.text = entry.key;
      _kvValueCtrl.text = entry.value is String
          ? entry.value as String
          : jsonEncode(entry.value);
      _conflictMessage = null;
      _conflictLatest = null;
    });
  }

  KVEntry? get _activeEntry {
    if (_selectedKey == null) return null;
    for (final e in _entries) {
      if (e.key == _selectedKey) return e;
    }
    return null;
  }

  Future<void> _saveKv({bool? pinnedOverride}) async {
    final key = _kvKeyCtrl.text.trim();
    if (key.isEmpty) return;
    final active = _activeEntry;
    final raw = _kvValueCtrl.text;
    Object parsed = raw;
    KVValueType type = KVValueType.string;
    if (raw == 'true' || raw == 'false') {
      parsed = raw == 'true';
      type = KVValueType.boolean;
    } else if (num.tryParse(raw) != null && raw.trim().isNotEmpty) {
      parsed = num.parse(raw);
      type = KVValueType.number;
    } else if (raw.trim().startsWith('{') || raw.trim().startsWith('[')) {
      try {
        parsed = jsonDecode(raw) as Object;
        type = KVValueType.json;
      } catch (_) {
        parsed = raw;
        type = KVValueType.string;
      }
    }

    try {
      final saved = await ref.read(kvRepositoryProvider).putKv(
            namespace: _namespace,
            botId: widget.botId,
            key: key,
            taskSlug: _taskSlug,
            request: KVPutRequest(
              value: parsed,
              valueType: type,
              expectedVersion: active?.version,
              pinned: pinnedOverride ?? active?.pinned,
            ),
          );
      if (!mounted) return;
      setState(() {
        _conflictMessage = null;
        _conflictLatest = null;
        _selectedKey = saved.key;
        _statusMessage = 'Saved ${saved.key} (v${saved.version}).';
      });
      await _load();
    } on KvConflictException catch (e) {
      if (!mounted) return;
      setState(() {
        _conflictMessage =
            'Version conflict: ${e.message}. Server has newer value.';
        _conflictLatest = e.latestEntry;
      });
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _confirmTainted(KVEntry entry) async {
    try {
      await ref.read(kvRepositoryProvider).putKv(
            namespace: _namespace,
            botId: widget.botId,
            key: entry.key,
            taskSlug: _taskSlug,
            request: KVPutRequest(
              value: entry.value,
              valueType: entry.valueType,
              expectedVersion: entry.version,
              pinned: entry.pinned,
            ),
          );
      if (!mounted) return;
      setState(() => _statusMessage = 'Confirmed tainted key ${entry.key}.');
      await _load();
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _deleteKv(KVEntry entry) async {
    try {
      await ref.read(kvRepositoryProvider).deleteKv(
            namespace: _namespace,
            botId: widget.botId,
            key: entry.key,
            taskSlug: _taskSlug,
          );
      if (!mounted) return;
      setState(() {
        if (_selectedKey == entry.key) {
          _selectedKey = null;
          _kvKeyCtrl.clear();
          _kvValueCtrl.clear();
        }
        _statusMessage = 'Deleted ${entry.key}.';
      });
      await _load();
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _saveEvent() async {
    final title = _eventTitleCtrl.text.trim();
    if (title.isEmpty) return;
    final startsAt = DateTime.tryParse(_eventStartsAtCtrl.text.trim()) ??
        (_calendarNow?.now ?? DateTime.now().toUtc())
            .add(const Duration(hours: 1));
    try {
      if (_editingEvent != null) {
        await ref.read(calendarRepositoryProvider).updateEvent(
              _editingEvent!.id,
              CalendarEventUpdateRequest(
                title: title,
                startsAt: startsAt,
                timezone: _calendarNow?.timezone,
                expectedVersion: _editingEvent!.version,
              ),
            );
      } else {
        await ref.read(calendarRepositoryProvider).createEvent(
              CalendarEventCreateRequest(
                kind: CalendarEventKind.reminder,
                title: title,
                botId: widget.botId,
                startsAt: startsAt,
                timezone: _calendarNow?.timezone,
                wake: true,
              ),
            );
      }
      if (!mounted) return;
      _eventTitleCtrl.clear();
      _eventStartsAtCtrl.clear();
      setState(() {
        _showNewEvent = false;
        _editingEvent = null;
        _statusMessage = 'Saved calendar event.';
      });
      await _load();
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _cancelEvent(CalendarEvent ev) async {
    try {
      await ref.read(calendarRepositoryProvider).cancelEvent(
            ev.id,
            expectedVersion: ev.version,
          );
      if (!mounted) return;
      setState(() => _statusMessage = 'Cancelled ${ev.title}.');
      await _load();
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  @override
  Widget build(BuildContext context) {
    ref.listen<AsyncValue<String>>(collabPushRefreshProvider, (_, next) {
      if (next.hasValue && mounted) {
        _load();
      }
    });

    final online = ref.watch(collabOnlineProvider);
    final perms = ref.watch(shellPermissionsProvider).maybeWhen(
          data: (p) => p,
          orElse: ShellPermissions.empty,
        );
    final canKvRead = perms.can('kv', 'read');
    final canKvWrite = perms.can('kv', 'write');
    final canCalRead = perms.can('calendar', 'read');
    final canCalWrite = perms.can('calendar', 'write');

    if (!canKvRead && !canCalRead) {
      return const KeyedSubtree(
        key: Key('screen-kv-calendar'),
        child: HugoScreenStateView(
          status: HugoScreenStatus.error,
          errorMessage: 'You do not have permission to view KV or Calendar.',
          readyChild: SizedBox.shrink(),
        ),
      );
    }

    final HugoScreenStatus status;
    if (!online) {
      status = HugoScreenStatus.offline;
    } else if (_loading) {
      status = HugoScreenStatus.loading;
    } else if (_error != null && _entries.isEmpty && _events.isEmpty && _calendarNow == null) {
      status = HugoScreenStatus.error;
    } else if (_entries.isEmpty && _events.isEmpty && _calendarNow == null) {
      status = HugoScreenStatus.empty;
    } else {
      status = HugoScreenStatus.ready;
    }

    final activeEntry = _activeEntry;

    return KeyedSubtree(
      key: const Key('screen-kv-calendar'),
      child: HugoScreenStateView(
        status: status,
        title: 'KV & Calendar',
        emptyMessage: 'No KV keys or calendar events yet.',
        errorMessage: _error ?? 'Unable to load KV and Calendar.',
        onRetry: _load,
        animateSkeleton: false,
        readyChild: SingleChildScrollView(
          padding: const EdgeInsets.all(16),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: <Widget>[
              Text(
                'KV & Calendar · @${widget.botId}',
                style: Theme.of(context).textTheme.headlineSmall,
              ),
              if (_statusMessage != null) ...<Widget>[
                const SizedBox(height: 8),
                HugoStatusPill(kind: HugoStatusKind.ok, label: _statusMessage!),
              ],
              if (_error != null) ...<Widget>[
                const SizedBox(height: 8),
                HugoStatusPill(kind: HugoStatusKind.error, label: _error!),
              ],
              if (canKvRead) ...<Widget>[
                const SizedBox(height: 14),
                Text(
                  'Key-Value Store',
                  style: Theme.of(context).textTheme.titleMedium,
                ),
                const SizedBox(height: 8),
                Wrap(
                  spacing: 6,
                  runSpacing: 6,
                  children: <Widget>[
                    for (final ns in KVNamespace.values)
                      KeyedSubtree(
                        key: ValueKey<String>('ns-${ns.value}'),
                        child: HugoChip(
                          key: const Key('kv-namespace-tab'),
                          label: kvNamespaceLabel(ns),
                          selected: _namespace == ns,
                          onTap: () {
                            setState(() {
                              _namespace = ns;
                              _selectedKey = null;
                            });
                            _load();
                          },
                        ),
                      ),
                  ],
                ),
                if (_conflictMessage != null) ...<Widget>[
                  const SizedBox(height: 10),
                  Column(
                    key: const Key('kv-conflict-alert'),
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: <Widget>[
                      HugoStatusPill(
                        kind: HugoStatusKind.error,
                        label: 'Conflict (409)',
                      ),
                      const SizedBox(height: 4),
                      Text(_conflictMessage!),
                      if (_conflictLatest != null)
                        Text(
                          'Latest value (v${_conflictLatest!.version}): ${_conflictLatest!.value}',
                        ),
                      const SizedBox(height: 6),
                      HugoButton(
                        key: const Key('kv-conflict-reload'),
                        label: 'Reload latest',
                        variant: HugoButtonVariant.secondary,
                        size: HugoButtonSize.sm,
                        onPressed: _load,
                      ),
                    ],
                  ),
                ],
                const SizedBox(height: 10),
                if (_entries.isEmpty)
                  HugoStatusPill(
                    kind: HugoStatusKind.idle,
                    label: 'No keys in ${kvNamespaceLabel(_namespace)}',
                  )
                else
                  for (final entry in _entries)
                    Padding(
                      key: ValueKey<String>('kv-item-${entry.key}'),
                      padding: const EdgeInsets.only(bottom: 8),
                      child: Column(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: <Widget>[
                          HugoListRow(
                            key: const Key('kv-row'),
                            title: entry.key,
                            subtitle:
                                '${entry.value} · v${entry.version}${entry.ttlSeconds != null ? ' · TTL ${entry.ttlSeconds}s' : ''}',
                            selected: _selectedKey == entry.key,
                            trailing: Wrap(
                              spacing: 4,
                              children: <Widget>[
                                if (entry.pinned ?? false)
                                  HugoStatusPill(
                                    kind: HugoStatusKind.info,
                                    label: 'Pinned',
                                  ),
                                if (entry.tainted ?? false)
                                  HugoStatusPill(
                                    kind: HugoStatusKind.warn,
                                    label: 'Tainted',
                                  ),
                              ],
                            ),
                            onTap: () => _selectEntry(entry),
                          ),
                          if (canKvWrite) ...<Widget>[
                            const SizedBox(height: 4),
                            Wrap(
                              spacing: 6,
                              children: <Widget>[
                                HugoButton(
                                  key: const Key('kv-pin-toggle'),
                                  label: (entry.pinned ?? false)
                                      ? 'Unpin'
                                      : 'Pin to prompt',
                                  variant: HugoButtonVariant.secondary,
                                  size: HugoButtonSize.sm,
                                  onPressed: () {
                                    _selectEntry(entry);
                                    _saveKv(
                                      pinnedOverride: !(entry.pinned ?? false),
                                    );
                                  },
                                ),
                                if (entry.tainted ?? false)
                                  HugoButton(
                                    key: const Key('kv-confirm-tainted'),
                                    label: 'Confirm value',
                                    variant: HugoButtonVariant.secondary,
                                    size: HugoButtonSize.sm,
                                    onPressed: () => _confirmTainted(entry),
                                  ),
                                HugoButton(
                                  key: const Key('kv-delete'),
                                  label: 'Delete',
                                  variant: HugoButtonVariant.danger,
                                  size: HugoButtonSize.sm,
                                  onPressed: () => _deleteKv(entry),
                                ),
                              ],
                            ),
                          ],
                        ],
                      ),
                    ),
                if (canKvWrite) ...<Widget>[
                  const SizedBox(height: 10),
                  HugoTextField(
                    key: const Key('kv-key-input'),
                    controller: _kvKeyCtrl,
                    label: 'Key',
                    hintText: 'release.freeze',
                  ),
                  const SizedBox(height: 8),
                  HugoTextField(
                    key: const Key('kv-value-input'),
                    controller: _kvValueCtrl,
                    label:
                        'Value${activeEntry != null ? ' (v${activeEntry.version})' : ''}',
                    hintText: 'true',
                  ),
                  const SizedBox(height: 8),
                  HugoButton(
                    key: const Key('kv-edit-save'),
                    label: 'Save KV',
                    size: HugoButtonSize.sm,
                    onPressed: _saveKv,
                  ),
                ],
              ],
              if (canCalRead) ...<Widget>[
                const SizedBox(height: 20),
                Wrap(
                  spacing: 8,
                  runSpacing: 8,
                  crossAxisAlignment: WrapCrossAlignment.center,
                  children: <Widget>[
                    Text(
                      'Calendar',
                      style: Theme.of(context).textTheme.titleMedium,
                    ),
                    if (_calendarNow != null)
                      HugoStatusPill(
                        key: const Key('calendar-tz-pill'),
                        kind: HugoStatusKind.info,
                        label:
                            '${_calendarNow!.timezone} (${_calendarNow!.timezoneSource?.value ?? 'default'}) · ${_calendarNow!.localTime ?? ''}',
                      ),
                    if (canCalWrite)
                      HugoButton(
                        key: const Key('calendar-event-new'),
                        label: 'New event',
                        size: HugoButtonSize.sm,
                        onPressed: () => setState(() {
                          _editingEvent = null;
                          _eventTitleCtrl.clear();
                          _showNewEvent = !_showNewEvent;
                        }),
                      ),
                  ],
                ),
                const SizedBox(height: 8),
                Wrap(
                  key: const Key('calendar-range'),
                  spacing: 6,
                  children: <Widget>[
                    for (final r in const <(String, String)>[
                      ('today', 'Today'),
                      ('7d', 'Next 7 days'),
                      ('30d', 'Next 30 days'),
                    ])
                      HugoChip(
                        label: r.$2,
                        selected: _range == r.$1,
                        onTap: () {
                          setState(() => _range = r.$1);
                          _load();
                        },
                      ),
                  ],
                ),
                if (canCalWrite && (_showNewEvent || _editingEvent != null)) ...<Widget>[
                  const SizedBox(height: 10),
                  HugoTextField(
                    key: const Key('calendar-event-title'),
                    controller: _eventTitleCtrl,
                    label: 'Event title',
                  ),
                  const SizedBox(height: 8),
                  HugoTextField(
                    key: const Key('calendar-event-starts'),
                    controller: _eventStartsAtCtrl,
                    label: 'Starts at (ISO-8601 UTC)',
                    hintText: '2026-12-13T14:00:00Z',
                  ),
                  const SizedBox(height: 8),
                  HugoButton(
                    key: const Key('calendar-event-save'),
                    label: 'Save event',
                    size: HugoButtonSize.sm,
                    onPressed: _saveEvent,
                  ),
                ],
                const SizedBox(height: 10),
                if (_events.isEmpty)
                  HugoStatusPill(
                    kind: HugoStatusKind.idle,
                    label: 'No calendar events in range',
                  )
                else
                  for (final ev in _events)
                    Padding(
                      key: ValueKey<String>('cal-ev-${ev.id}'),
                      padding: const EdgeInsets.only(bottom: 8),
                      child: Column(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: <Widget>[
                          HugoListRow(
                            key: const Key('calendar-event-row'),
                            title: ev.title,
                            subtitle:
                                '${ev.kind.value} · ${ev.startsAt.toIso8601String()}',
                            trailing: Wrap(
                              spacing: 4,
                              children: <Widget>[
                                HugoStatusPill(
                                  kind: HugoStatusKind.ok,
                                  label: ev.status.value,
                                ),
                                if (ev.projected ?? false)
                                  HugoStatusPill(
                                    kind: HugoStatusKind.idle,
                                    label: 'Projected (read-only)',
                                  ),
                              ],
                            ),
                            onTap: (canCalWrite && !(ev.projected ?? false))
                                ? () {
                                    setState(() {
                                      _editingEvent = ev;
                                      _eventTitleCtrl.text = ev.title;
                                      _eventStartsAtCtrl.text =
                                          ev.startsAt.toIso8601String();
                                    });
                                  }
                                : null,
                          ),
                          if (canCalWrite && !(ev.projected ?? false)) ...<Widget>[
                            const SizedBox(height: 4),
                            HugoButton(
                              key: const Key('calendar-event-cancel'),
                              label: 'Cancel event',
                              variant: HugoButtonVariant.danger,
                              size: HugoButtonSize.sm,
                              onPressed: () => _cancelEvent(ev),
                            ),
                          ],
                        ],
                      ),
                    ),
              ],
            ],
          ),
        ),
      ),
    );
  }
}
