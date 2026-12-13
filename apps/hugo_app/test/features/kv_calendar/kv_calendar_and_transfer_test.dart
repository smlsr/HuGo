// Ticket: CAP-COLLAB-UI-05
import 'dart:typed_data';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/data/repos/collab_repositories.dart';
import 'package:hugo_app/features/kv_calendar/kv_calendar.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

class _FakeKvRepository implements KvRepository {
  _FakeKvRepository({
    List<KVEntry>? entries,
    this.conflictOnPut = false,
  }) : entries = entries ?? <KVEntry>[];

  final List<KVEntry> entries;
  bool conflictOnPut;

  @override
  Future<List<KVEntry>> listKv({
    required KVNamespace namespace,
    required String botId,
    String? taskSlug,
  }) async {
    return entries
        .where((e) => e.namespace == namespace)
        .toList(growable: false);
  }

  @override
  Future<KVEntry> putKv({
    required KVNamespace namespace,
    required String botId,
    required String key,
    required KVPutRequest request,
    String? taskSlug,
  }) async {
    if (conflictOnPut) {
      throw KvConflictException(
        'stale version',
        latestEntry: KVEntry(
          namespace: namespace,
          key: key,
          value: 'server-v9',
          valueType: KVValueType.string,
          version: 9,
        ),
      );
    }
    final idx = entries.indexWhere((e) => e.key == key && e.namespace == namespace);
    final saved = KVEntry(
      namespace: namespace,
      key: key,
      value: request.value,
      valueType: request.valueType,
      version: idx >= 0 ? entries[idx].version + 1 : 1,
      pinned: request.pinned ?? false,
      tainted: false,
    );
    if (idx >= 0) {
      entries[idx] = saved;
    } else {
      entries.add(saved);
    }
    return saved;
  }

  @override
  Future<void> deleteKv({
    required KVNamespace namespace,
    required String botId,
    required String key,
    String? taskSlug,
  }) async {
    entries.removeWhere((e) => e.key == key && e.namespace == namespace);
  }
}

class _FakeCalendarRepository implements CalendarRepository {
  _FakeCalendarRepository({
    CalendarNow? now,
    List<CalendarEvent>? events,
  })  : now = now ??
            CalendarNow(
              now: DateTime.utc(2026, 12, 12, 14, 0),
              timezone: 'America/New_York',
              timezoneSource: CalendarNowTimezoneSourceEnum.bot,
              utcOffset: '-05:00',
              localDate: DateTime.utc(2026, 12, 12),
              localTime: '09:00',
              dayOfWeek: 'Saturday',
            ),
        events = events ?? <CalendarEvent>[];

  final CalendarNow now;
  final List<CalendarEvent> events;

  @override
  Future<CalendarNow> getCalendarNow({String? botId}) async {
    return now;
  }

  @override
  Future<List<CalendarEvent>> listEvents({
    String? botId,
    DateTime? from,
    DateTime? to,
  }) async {
    return List<CalendarEvent>.from(events);
  }

  @override
  Future<CalendarEvent> createEvent(CalendarEventCreateRequest request) async {
    final created = CalendarEvent(
      id: 'ev-new',
      kind: request.kind,
      title: request.title,
      startsAt: request.startsAt,
      timezone: request.timezone ?? now.timezone,
      status: CalendarEventStatus.scheduled,
      projected: false,
      version: 1,
    );
    events.add(created);
    return created;
  }

  @override
  Future<CalendarEvent> updateEvent(
    String eventId,
    CalendarEventUpdateRequest request,
  ) async {
    final idx = events.indexWhere((e) => e.id == eventId);
    final updated = events[idx].copyWith(title: request.title ?? events[idx].title);
    events[idx] = updated;
    return updated;
  }

  @override
  Future<CalendarEvent> cancelEvent(
    String eventId, {
    int? expectedVersion,
  }) async {
    final idx = events.indexWhere((e) => e.id == eventId);
    final cancelled = events[idx].copyWith(status: CalendarEventStatus.cancelled);
    events[idx] = cancelled;
    return cancelled;
  }
}

class _FakeTransfersRepository implements TransfersAndAttachmentsRepository {
  _FakeTransfersRepository({
    List<RunTransfer>? transfers,
    List<Attachment>? attachments,
    this.routineOutput,
  })  : transfers = transfers ?? <RunTransfer>[],
        attachments = attachments ?? <Attachment>[];

  final List<RunTransfer> transfers;
  final List<Attachment> attachments;
  final RoutineRunOutput? routineOutput;
  int createTransferCalls = 0;
  int downloadCalls = 0;

  @override
  Future<List<RunTransfer>> listRunTransfers(String runId) async =>
      List<RunTransfer>.from(transfers);

  @override
  Future<RunTransfer> createRunTransfer(
    String runId,
    CreateRunTransferRequest request,
  ) async {
    createTransferCalls += 1;
    final tr = RunTransfer(
      id: 'tr-1',
      runId: runId,
      sourceDeviceId: 'host-primary',
      targetDeviceId: request.targetDeviceId ?? 'companion-local',
      mode: request.mode,
      status: RunTransferStatus.resumed,
    );
    transfers.insert(0, tr);
    return tr;
  }

  @override
  Future<RunTransfer> cancelRunTransfer(String transferId) async {
    final idx = transfers.indexWhere((t) => t.id == transferId);
    final cancelled = transfers[idx].copyWith(status: RunTransferStatus.cancelled);
    transfers[idx] = cancelled;
    return cancelled;
  }

  @override
  Future<RunTransferBatch> transferBotTasks(
    String botId,
    TransferBotTasksRequest request,
  ) async {
    final item = RunTransfer(
      id: 'tr-batch-1',
      runId: 'run-2',
      sourceDeviceId: 'host-primary',
      targetDeviceId: request.targetDeviceId ?? 'companion-local',
      mode: request.mode,
      status: RunTransferStatus.resumed,
    );
    transfers.insert(0, item);
    return RunTransferBatch(batchId: 'batch-1', botId: botId, items: <RunTransfer>[item]);
  }

  @override
  Future<BotTask> setRunTaskName(String runId, String taskName) async {
    return BotTask(
      botId: 'atlas',
      taskSlug: taskName,
      address: '@atlas/$taskName',
      kind: BotTaskKind.run,
      latestRunId: runId,
      status: 'active',
    );
  }

  @override
  Future<List<Attachment>> listRunAttachments(String runId) async =>
      List<Attachment>.from(attachments);

  @override
  Future<Attachment> addRunAttachment(
    String runId,
    AddAttachmentRequest request,
  ) async {
    final att = Attachment(
      id: 'att-added-${attachments.length + 1}',
      runId: runId,
      direction: AttachmentDirection.input,
      role: request.role ?? AttachmentRole.input,
      source_: AttachmentSource.user,
      filename: request.filename,
      mimeType: request.mimeType,
      sizeBytes: request.sizeBytes,
      sha256: request.sha256,
    );
    attachments.insert(0, att);
    return att;
  }

  @override
  Future<Uint8List> downloadAttachment(String attachmentId) async {
    downloadCalls += 1;
    return Uint8List.fromList(<int>[7, 8, 9]);
  }

  @override
  Future<void> deleteAttachment(String attachmentId) async {
    attachments.removeWhere((a) => a.id == attachmentId);
  }

  @override
  Future<RoutineRunOutput> getRoutineRunOutput(
    String routineId,
    String fireId,
  ) async {
    return routineOutput ??
        RoutineRunOutput(
          routineId: routineId,
          fireId: fireId,
          sentinel: ReplySentinel.none,
          summary: 'Daily digest completed with 0 regressions.',
          attachments: <Attachment>[
            Attachment(
              id: 'att-rt-1',
              direction: AttachmentDirection.output,
              role: AttachmentRole.report,
              source_: AttachmentSource.routineOutput,
              filename: 'digest.pdf',
              mimeType: 'application/pdf',
              sizeBytes: 4096,
              sha256: 'd' * 64,
            ),
          ],
        );
  }

  @override
  Future<List<Attachment>> putRoutineAttachments(
    String routineId,
    List<AddAttachmentRequest> items,
  ) async =>
      const <Attachment>[];
}

ShellPermissions _perms(List<String> list) => ShellPermissions.fromPayload(
      <String, Object?>{'permissions': list},
    );

void main() {
  group('CAP-COLLAB-UI-05 — Flutter KV & Calendar (S50) and Transfers & Attachments (S51)', () {
    testWidgets(
      'CAP-COLLAB-UI-05 AC1 Move here calls createRunTransfer and updates status to Completed',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1000, 1400);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final repo = _FakeTransfersRepository();
        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              transfersAndAttachmentsRepositoryProvider.overrideWithValue(repo),
              shellPermissionsProvider.overrideWith(
                (ref) async => _perms(const <String>[
                  'run:read',
                  'run:transfer',
                  'attachment:read',
                  'attachment:write',
                  'routine:read',
                  'routine:write',
                ]),
              ),
              collabPushRefreshProvider.overrideWith(
                (ref) => const Stream<String>.empty(),
              ),
            ],
            child: MaterialApp(
              theme: HugoTheme.build(mode: HugoThemeMode.light),
              home: const Scaffold(
                body: RunTransferAttachmentsScreen(runId: 'run-42'),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('screen-run-transfer')), findsOneWidget);
        expect(find.byKey(const Key('run-transfer-open')), findsOneWidget);

        await tester.tap(find.byKey(const Key('run-transfer-open')));
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const Key('run-transfer-confirm')));
        await tester.pumpAndSettle();

        expect(repo.createTransferCalls, equals(1));
        expect(find.text('Completed'), findsWidgets);

        // File picker attachment add + download + delete.
        await tester.tap(find.byKey(const Key('run-attachment-add')));
        await tester.pumpAndSettle();
        expect(find.text('Download attached-file.txt'), findsOneWidget);
        await tester.tap(find.byKey(const Key('run-attachment-open')).first);
        await tester.pumpAndSettle();
        expect(repo.downloadCalls, equals(1));
        await tester.tap(find.byKey(const Key('run-attachment-delete')).first);
        await tester.pumpAndSettle();
        expect(find.text('Download attached-file.txt'), findsNothing);
      },
    );

    testWidgets(
      'CAP-COLLAB-UI-05 AC2 opening routine output renders summary, sentinel label, and downloadable files',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1000, 1400);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final repo = _FakeTransfersRepository(
          routineOutput: RoutineRunOutput(
            routineId: 'rt-daily',
            fireId: 'fire-9',
            sentinel: ReplySentinel.needsInput,
            summary: 'Needs approval on deployment window.',
            attachments: <Attachment>[
              Attachment(
                id: 'att-rt-9',
                direction: AttachmentDirection.output,
                role: AttachmentRole.report,
                source_: AttachmentSource.routineOutput,
                filename: 'release-checklist.md',
                mimeType: 'text/markdown',
                sizeBytes: 512,
                sha256: 'e' * 64,
              ),
            ],
          ),
        );

        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              transfersAndAttachmentsRepositoryProvider.overrideWithValue(repo),
              shellPermissionsProvider.overrideWith(
                (ref) async => _perms(
                  const <String>['run:read', 'attachment:read', 'routine:read'],
                ),
              ),
              collabPushRefreshProvider.overrideWith(
                (ref) => const Stream<String>.empty(),
              ),
            ],
            child: MaterialApp(
              theme: HugoTheme.build(mode: HugoThemeMode.light),
              home: const Scaffold(
                body: RunTransferAttachmentsScreen(
                  runId: 'run-9',
                  routineId: 'rt-daily',
                  fireId: 'fire-9',
                ),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('routine-output-panel')), findsOneWidget);
        expect(find.text('Needs approval on deployment window.'), findsOneWidget);
        expect(find.text('Needs input'), findsOneWidget);
        expect(find.text('Download release-checklist.md'), findsOneWidget);

        await tester.tap(find.byKey(const Key('run-attachment-open')).first);
        await tester.pumpAndSettle();
        expect(repo.downloadCalls, equals(1));
      },
    );

    testWidgets(
      'CAP-COLLAB-UI-05 AC3 user without run:transfer cannot see transfer controls',
      (WidgetTester tester) async {
        final repo = _FakeTransfersRepository();
        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              transfersAndAttachmentsRepositoryProvider.overrideWithValue(repo),
              shellPermissionsProvider.overrideWith(
                (ref) async => _perms(
                  const <String>['run:read', 'attachment:read'],
                ),
              ),
              collabPushRefreshProvider.overrideWith(
                (ref) => const Stream<String>.empty(),
              ),
            ],
            child: MaterialApp(
              theme: HugoTheme.build(mode: HugoThemeMode.light),
              home: const Scaffold(
                body: RunTransferAttachmentsScreen(runId: 'run-42'),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('run-transfer-open')), findsNothing);
        expect(find.byKey(const Key('bot-transfer-all')), findsNothing);
      },
    );

    testWidgets(
      'CAP-COLLAB-UI-05 S50 KV handles 409 CAS conflict, tainted confirm, Calendar timezone, and projected read-only items',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1000, 1600);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final kvRepo = _FakeKvRepository(
          entries: <KVEntry>[
            KVEntry(
              namespace: KVNamespace.bot,
              key: 'release.freeze',
              value: 'false',
              valueType: KVValueType.string,
              version: 2,
              pinned: false,
              tainted: true,
            ),
          ],
          conflictOnPut: true,
        );
        final calRepo = _FakeCalendarRepository(
          events: <CalendarEvent>[
            CalendarEvent(
              id: 'ev-projected',
              kind: CalendarEventKind.routineFire,
              title: 'Morning standup (projected)',
              startsAt: DateTime.utc(2026, 12, 12, 15, 0),
              timezone: 'America/New_York',
              status: CalendarEventStatus.scheduled,
              projected: true,
              version: 1,
            ),
            CalendarEvent(
              id: 'ev-own',
              kind: CalendarEventKind.reminder,
              title: 'Deploy checklist',
              startsAt: DateTime.utc(2026, 12, 12, 16, 0),
              timezone: 'America/New_York',
              status: CalendarEventStatus.scheduled,
              projected: false,
              version: 1,
            ),
          ],
        );

        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              kvRepositoryProvider.overrideWithValue(kvRepo),
              calendarRepositoryProvider.overrideWithValue(calRepo),
              shellPermissionsProvider.overrideWith(
                (ref) async => _perms(const <String>[
                  'kv:read',
                  'kv:write',
                  'calendar:read',
                  'calendar:write',
                ]),
              ),
              collabPushRefreshProvider.overrideWith(
                (ref) => const Stream<String>.empty(),
              ),
            ],
            child: MaterialApp(
              theme: HugoTheme.build(mode: HugoThemeMode.light),
              home: const Scaffold(body: KvCalendarScreen(botId: 'atlas')),
            ),
          ),
        );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('screen-kv-calendar')), findsOneWidget);
        expect(find.byKey(const Key('kv-namespace-tab')), findsNWidgets(3));
        expect(find.text('Tainted'), findsOneWidget);
        expect(find.textContaining('America/New_York (bot)'), findsOneWidget);
        expect(find.text('Projected (read-only)'), findsOneWidget);
        // Only the non-projected event gets a Cancel button.
        expect(find.byKey(const Key('calendar-event-cancel')), findsOneWidget);

        // Trigger 409 CAS conflict on save.
        await tester.tap(find.byKey(const Key('kv-row')));
        await tester.pumpAndSettle();
        await tester.enterText(
          find.byKey(const Key('kv-value-input')),
          'true',
        );
        await tester.tap(find.byKey(const Key('kv-edit-save')));
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('kv-conflict-alert')), findsOneWidget);
        expect(find.text('Conflict (409)'), findsOneWidget);
        expect(find.textContaining('server-v9'), findsOneWidget);

        // Reload clears conflict alert.
        await tester.tap(find.byKey(const Key('kv-conflict-reload')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('kv-conflict-alert')), findsNothing);
      },
    );
  });
}
