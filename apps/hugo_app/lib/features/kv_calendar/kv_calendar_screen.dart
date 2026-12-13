import 'dart:convert';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import '../../data/repos/bot_repository.dart';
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

String _defaultStartsAtIso() {
  final next = DateTime.now().toUtc().add(const Duration(hours: 1));
  final rounded = DateTime.utc(next.year, next.month, next.day, next.hour);
  return rounded.toIso8601String();
}

bool _isReadOnlyCalendarEvent(CalendarEvent ev) =>
    (ev.projected ?? false) || ev.source_ == CalendarEventSource.mcp;

/// S50 — Bot & Account KV and Calendar screen for Flutter.
class KvCalendarScreen extends ConsumerStatefulWidget {
  const KvCalendarScreen({
    super.key,
    this.botId,
    this.initialNamespace,
    this.initialTaskSlug,
  });

  /// Null on account-wide `/settings/kv` and `/calendar` routes.
  final String? botId;
  final KVNamespace? initialNamespace;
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
  KVValueType _kvValueType = KVValueType.string;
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

  bool get _hasBotScope => widget.botId != null && widget.botId!.isNotEmpty;

  KVNamespace get _effectiveNamespace =>
      _hasBotScope ? _namespace : KVNamespace.account;

  List<KVNamespace> get _availableNamespaces => _hasBotScope
      ? KVNamespace.values
      : const <KVNamespace>[KVNamespace.account];

  @override
  void initState() {
    super.initState();
    _namespace = _hasBotScope
        ? (widget.initialNamespace ?? KVNamespace.bot)
        : KVNamespace.account;
    _taskSlug = widget.initialTaskSlug;
    _eventStartsAtCtrl.text = _defaultStartsAtIso();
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

  Future<void> _load({bool background = false}) async {
    if (!background) {
      setState(() {
        _loading = true;
        _error = null;
      });
    }
    ShellPermissions perms;
    try {
      perms = await ref.read(shellPermissionsProvider.future);
    } catch (_) {
      perms = ShellPermissions.empty();
    }
    if (!mounted) return;
    final canKvRead = perms.can('kv', 'read');
    final canCalRead = perms.can('calendar', 'read');
    if (!canKvRead && !canCalRead) {
      if (!background) {
        setState(() => _loading = false);
      }
      return;
    }
    try {
      List<KVEntry> entries = const <KVEntry>[];
      if (canKvRead) {
        entries = await ref.read(kvRepositoryProvider).listKv(
              namespace: _effectiveNamespace,
              botId: widget.botId,
              taskSlug: _taskSlug,
            );
      }

      CalendarNow? now;
      List<CalendarEvent> events = const <CalendarEvent>[];
      if (canCalRead) {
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
      _kvValueType = entry.valueType;
      _kvValueCtrl.text = entry.value is String
          ? entry.value as String
          : jsonEncode(entry.value);
      _conflictMessage = null;
      _conflictLatest = null;
    });
  }

  void _startNewEntry() {
    setState(() {
      _selectedKey = null;
      _kvKeyCtrl.clear();
      _kvValueCtrl.clear();
      _kvValueType = KVValueType.string;
      _conflictMessage = null;
      _conflictLatest = null;
    });
  }

  KVEntry? _findEntryByKey(String key) {
    for (final e in _entries) {
      if (e.key == key) return e;
    }
    return null;
  }

  KVEntry? get _activeEntry =>
      _selectedKey == null ? null : _findEntryByKey(_selectedKey!);

  (Object?, String?) _parseKvValue(String raw, KVValueType valueType) {
    switch (valueType) {
      case KVValueType.string:
        return (raw, null);
      case KVValueType.number:
        final n = num.tryParse(raw.trim());
        if (n == null) {
          return (null, 'Enter a valid number.');
        }
        return (n, null);
      case KVValueType.boolean:
        final normalized = raw.trim().toLowerCase();
        if (normalized == 'true') return (true, null);
        if (normalized == 'false') return (false, null);
        return (null, 'Boolean value must be "true" or "false".');
      case KVValueType.json:
        try {
          return (jsonDecode(raw) as Object, null);
        } catch (_) {
          return (null, 'Enter valid JSON.');
        }
      case KVValueType.list:
        try {
          final decoded = jsonDecode(raw);
          if (decoded is! List) {
            return (null, 'List value must be a JSON array.');
          }
          return (decoded, null);
        } catch (_) {
          return (null, 'List value must be a JSON array.');
        }
      case KVValueType.datetime:
        final trimmed = raw.trim();
        if (DateTime.tryParse(trimmed) == null) {
          return (null, 'Enter a valid ISO-8601 datetime.');
        }
        return (trimmed, null);
    }
  }

  Future<void> _saveKv() async {
    final key = _kvKeyCtrl.text.trim();
    if (key.isEmpty) return;
    final existingByKey = _findEntryByKey(key);
    final (parsed, validationError) =
        _parseKvValue(_kvValueCtrl.text, _kvValueType);
    if (validationError != null) {
      setState(() => _error = validationError);
      return;
    }

    try {
      final saved = await ref.read(kvRepositoryProvider).putKv(
            namespace: _effectiveNamespace,
            botId: widget.botId,
            key: key,
            taskSlug: _taskSlug,
            request: KVPutRequest(
              value: parsed,
              valueType: _kvValueType,
              expectedVersion: existingByKey?.version,
              pinned: existingByKey?.pinned,
            ),
          );
      if (!mounted) return;
      setState(() {
        _error = null;
        _conflictMessage = null;
        _conflictLatest = null;
        _selectedKey = saved.key;
        _kvValueType = saved.valueType;
        _statusMessage = 'Saved ${saved.key} (v${saved.version}).';
      });
      await _load(background: true);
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

  Future<void> _togglePin(KVEntry entry) async {
    try {
      final saved = await ref.read(kvRepositoryProvider).putKv(
            namespace: _effectiveNamespace,
            botId: widget.botId,
            key: entry.key,
            taskSlug: _taskSlug,
            request: KVPutRequest(
              value: entry.value,
              valueType: entry.valueType,
              expectedVersion: entry.version,
              pinned: !(entry.pinned ?? false),
            ),
          );
      if (!mounted) return;
      setState(() {
        _error = null;
        _statusMessage = (saved.pinned ?? false)
            ? 'Pinned ${saved.key}.'
            : 'Unpinned ${saved.key}.';
      });
      await _load(background: true);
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
            namespace: _effectiveNamespace,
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
      setState(() {
        _error = null;
        _statusMessage = 'Confirmed tainted key ${entry.key}.';
      });
      await _load(background: true);
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _deleteKv(KVEntry entry) async {
    try {
      await ref.read(kvRepositoryProvider).deleteKv(
            namespace: _effectiveNamespace,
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
          _kvValueType = KVValueType.string;
        }
        _error = null;
        _statusMessage = 'Deleted ${entry.key}.';
      });
      await _load(background: true);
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
                kind: CalendarEventWritableKind.reminder,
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
      _eventStartsAtCtrl.text = _defaultStartsAtIso();
      setState(() {
        _showNewEvent = false;
        _editingEvent = null;
        _error = null;
        _statusMessage = 'Saved calendar event.';
      });
      await _load(background: true);
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  Future<void> _cancelEvent(CalendarEvent ev) async {
    if (_isReadOnlyCalendarEvent(ev)) return;
    try {
      await ref.read(calendarRepositoryProvider).cancelEvent(
            ev.id,
            expectedVersion: ev.version,
          );
      if (!mounted) return;
      setState(() {
        _error = null;
        _statusMessage = 'Cancelled ${ev.title}.';
      });
      await _load(background: true);
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    }
  }

  @override
  Widget build(BuildContext context) {
    ref.listen<AsyncValue<CollabPushEvent>>(collabPushRefreshProvider, (_, next) {
      if (next.hasValue && mounted) {
        _load(background: true);
      }
    });

    final online = ref.watch(collabOnlineProvider);
    final permsAsync = ref.watch(shellPermissionsProvider);
    if (permsAsync.isLoading) {
      return const KeyedSubtree(
        key: Key('screen-kv-calendar'),
        child: HugoScreenStateView(
          status: HugoScreenStatus.loading,
          title: 'KV & Calendar',
          animateSkeleton: false,
          readyChild: SizedBox.shrink(),
        ),
      );
    }
    final perms = permsAsync.maybeWhen(
      data: (p) => p,
      orElse: ShellPermissions.empty,
    );
    final canKvRead = perms.can('kv', 'read');
    final canKvModify = _effectiveNamespace == KVNamespace.account
        ? perms.can('kv', 'admin')
        : perms.can('kv', 'write');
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

    final bot = (_hasBotScope && perms.can('bot', 'read'))
        ? ref.watch(botSnapshotProvider(widget.botId!)).asData?.value.data
        : null;
    final scopeHeading = _hasBotScope
        ? (bot?.address ?? bot?.name ?? 'Bot')
        : 'Account';

    final HugoScreenStatus status;
    if (!online) {
      status = HugoScreenStatus.offline;
    } else if (_loading) {
      status = HugoScreenStatus.loading;
    } else if (_error != null &&
        _entries.isEmpty &&
        _events.isEmpty &&
        _calendarNow == null) {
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
                'KV & Calendar · $scopeHeading',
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
                Wrap(
                  spacing: 8,
                  runSpacing: 8,
                  crossAxisAlignment: WrapCrossAlignment.center,
                  children: <Widget>[
                    Text(
                      'Key-Value Store',
                      style: Theme.of(context).textTheme.titleMedium,
                    ),
                    if (canKvModify)
                      HugoButton(
                        key: const Key('kv-new'),
                        label: 'New entry',
                        variant: HugoButtonVariant.secondary,
                        size: HugoButtonSize.sm,
                        onPressed: _startNewEntry,
                      ),
                  ],
                ),
                const SizedBox(height: 8),
                Wrap(
                  spacing: 6,
                  runSpacing: 6,
                  children: <Widget>[
                    for (final ns in _availableNamespaces)
                      KeyedSubtree(
                        key: ValueKey<String>('ns-${ns.value}'),
                        child: HugoChip(
                          key: const Key('kv-namespace-tab'),
                          label: kvNamespaceLabel(ns),
                          selected: _effectiveNamespace == ns,
                          onTap: () {
                            setState(() {
                              _namespace = ns;
                              _selectedKey = null;
                              _kvKeyCtrl.clear();
                              _kvValueCtrl.clear();
                              _kvValueType = KVValueType.string;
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
                    label: 'No keys in ${kvNamespaceLabel(_effectiveNamespace)}',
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
                                '${entry.value} · ${entry.valueType.value} · v${entry.version}${entry.ttlSeconds != null ? ' · TTL ${entry.ttlSeconds}s' : ''}',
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
                          if (canKvModify) ...<Widget>[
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
                                  onPressed: () => _togglePin(entry),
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
                if (canKvModify) ...<Widget>[
                  const SizedBox(height: 10),
                  HugoTextField(
                    key: const Key('kv-key-input'),
                    controller: _kvKeyCtrl,
                    label: 'Key',
                    hintText: 'release.freeze',
                  ),
                  const SizedBox(height: 8),
                  Row(
                    children: <Widget>[
                      const Text('Value type: '),
                      const SizedBox(width: 8),
                      DropdownButton<KVValueType>(
                        key: const Key('kv-value-type'),
                        value: _kvValueType,
                        items: <DropdownMenuItem<KVValueType>>[
                          for (final vt in KVValueType.values)
                            DropdownMenuItem<KVValueType>(
                              value: vt,
                              child: Text(vt.value),
                            ),
                        ],
                        onChanged: (v) {
                          if (v != null) {
                            setState(() => _kvValueType = v);
                          }
                        },
                      ),
                    ],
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
                          _eventStartsAtCtrl.text = _defaultStartsAtIso();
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
                    hintText: _defaultStartsAtIso(),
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
                                if (ev.source_ == CalendarEventSource.mcp)
                                  HugoStatusPill(
                                    kind: HugoStatusKind.idle,
                                    label: 'External · read-only',
                                  )
                                else if (ev.projected ?? false)
                                  HugoStatusPill(
                                    kind: HugoStatusKind.idle,
                                    label: 'Projected (read-only)',
                                  ),
                              ],
                            ),
                            onTap: (canCalWrite && !_isReadOnlyCalendarEvent(ev))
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
                          if (canCalWrite && !_isReadOnlyCalendarEvent(ev)) ...<Widget>[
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
