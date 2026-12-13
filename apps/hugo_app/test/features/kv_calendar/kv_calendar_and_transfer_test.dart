// Ticket: CAP-COLLAB-UI-05
import 'dart:convert';
import 'dart:typed_data';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/data/repos/bot_repository.dart';
import 'package:hugo_app/data/repos/collab_repositories.dart';
import 'package:hugo_app/data/repos/repo_result.dart';
import 'package:hugo_app/features/kv_calendar/kv_calendar.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../collab_ids.dart';

class _FakeKvRepository implements KvRepository {
  _FakeKvRepository({
    List<KVEntry>? entries,
    this.conflictOnPut = false,
  }) : entries = entries ?? <KVEntry>[];

  final List<KVEntry> entries;
  bool conflictOnPut;
  final List<(KVNamespace, String?, String, KVPutRequest)> putCalls =
      <(KVNamespace, String?, String, KVPutRequest)>[];

  @override
  Future<List<KVEntry>> listKv({
    required KVNamespace namespace,
    String? botId,
    String? taskSlug,
  }) async {
    return entries
        .where((e) => e.namespace == namespace)
        .toList(growable: false);
  }

  @override
  Future<KVEntry> putKv({
    required KVNamespace namespace,
    String? botId,
    required String key,
    required KVPutRequest request,
    String? taskSlug,
  }) async {
    putCalls.add((namespace, botId, key, request));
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
    final idx =
        entries.indexWhere((e) => e.key == key && e.namespace == namespace);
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
    String? botId,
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
  final List<String?> nowBotIds = <String?>[];
  final List<String?> listBotIds = <String?>[];

  @override
  Future<CalendarNow> getCalendarNow({String? botId}) async {
    nowBotIds.add(botId);
    return now;
  }

  @override
  Future<List<CalendarEvent>> listEvents({
    String? botId,
    DateTime? from,
    DateTime? to,
  }) async {
    listBotIds.add(botId);
    return List<CalendarEvent>.from(events);
  }

  @override
  Future<CalendarEvent> createEvent(CalendarEventCreateRequest request) async {
    final created = CalendarEvent(
      id: '01J0SEED000000000000EVT099',
      kind: CalendarEventKind.values.firstWhere(
        (k) => k.value == request.kind.value,
      ),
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
    final updated =
        events[idx].copyWith(title: request.title ?? events[idx].title);
    events[idx] = updated;
    return updated;
  }

  @override
  Future<CalendarEvent> cancelEvent(
    String eventId, {
    int? expectedVersion,
  }) async {
    final idx = events.indexWhere((e) => e.id == eventId);
    final cancelled =
        events[idx].copyWith(status: CalendarEventStatus.cancelled);
    events[idx] = cancelled;
    return cancelled;
  }
}

class _FakeTransfersRepository implements TransfersAndAttachmentsRepository {
  _FakeTransfersRepository({
    List<RunTransfer>? transfers,
    List<Attachment>? attachments,
    List<Attachment>? standingAttachments,
    this.routineOutput,
    Map<String, RoutineRunOutput>? routineOutputsByFire,
  })  : transfers = transfers ?? <RunTransfer>[],
        attachments = attachments ?? <Attachment>[],
        standingAttachments = standingAttachments ?? <Attachment>[],
        routineOutputsByFire =
            routineOutputsByFire ?? const <String, RoutineRunOutput>{};

  final List<RunTransfer> transfers;
  final List<Attachment> attachments;
  final List<Attachment> standingAttachments;
  final RoutineRunOutput? routineOutput;
  final Map<String, RoutineRunOutput> routineOutputsByFire;
  final String runBotId = CollabIds.botAtlas;
  int getRunCalls = 0;
  int listRunTransfersCalls = 0;
  int listRunAttachmentsCalls = 0;
  int createTransferCalls = 0;
  int transferBotCalls = 0;
  int downloadCalls = 0;
  final List<TransferBotTasksRequest> transferBotRequests =
      <TransferBotTasksRequest>[];
  final List<String> fetchedFireIds = <String>[];
  final List<List<AddAttachmentRequest>> putStandingPayloads =
      <List<AddAttachmentRequest>>[];

  @override
  Future<Run> getRun(String runId) async {
    getRunCalls += 1;
    return Run(id: runId, botId: runBotId, status: 'running');
  }

  @override
  Future<List<RunTransfer>> listRunTransfers(String runId) async {
    listRunTransfersCalls += 1;
    return List<RunTransfer>.from(transfers);
  }

  @override
  Future<RunTransfer> createRunTransfer(
    String runId,
    CreateRunTransferRequest request,
  ) async {
    createTransferCalls += 1;
    final tr = RunTransfer(
      id: CollabIds.transfer1,
      runId: runId,
      sourceDeviceId: 'host',
      targetDeviceId: request.targetDeviceId ?? 'host',
      mode: request.mode,
      status: RunTransferStatus.resumed,
    );
    transfers.insert(0, tr);
    return tr;
  }

  @override
  Future<RunTransfer> cancelRunTransfer(String transferId) async {
    final idx = transfers.indexWhere((t) => t.id == transferId);
    final cancelled =
        transfers[idx].copyWith(status: RunTransferStatus.cancelled);
    transfers[idx] = cancelled;
    return cancelled;
  }

  @override
  Future<RunTransferBatch> transferBotTasks(
    String botId,
    TransferBotTasksRequest request,
  ) async {
    transferBotCalls += 1;
    transferBotRequests.add(request);
    final item = RunTransfer(
      id: '01J0SEED000000000000TRF002',
      runId: CollabIds.run2,
      sourceDeviceId: 'host',
      targetDeviceId: request.targetDeviceId ?? 'host',
      mode: request.mode,
      status: RunTransferStatus.resumed,
    );
    transfers.insert(0, item);
    return RunTransferBatch(
      batchId: '01J0SEED000000000000BAT001',
      botId: botId,
      items: <RunTransfer>[item],
    );
  }

  @override
  Future<BotTask> setRunTaskName(String runId, String taskName) async {
    return BotTask(
      botId: runBotId,
      taskSlug: taskName,
      address: '@atlas/$taskName',
      kind: BotTaskKind.run,
      latestRunId: runId,
      status: 'active',
    );
  }

  @override
  Future<List<Attachment>> listRunAttachments(String runId) async {
    listRunAttachmentsCalls += 1;
    return List<Attachment>.from(attachments);
  }

  @override
  Future<Attachment> addRunAttachment(
    String runId,
    AddAttachmentRequest request,
  ) async {
    final att = Attachment(
      id: CollabIds.attachment2,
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
    fetchedFireIds.add(fireId);
    final mapped = routineOutputsByFire[fireId];
    if (mapped != null) return mapped;
    return routineOutput ??
        RoutineRunOutput(
          routineId: routineId,
          fireId: fireId,
          runId: CollabIds.run2,
          sentinel: ReplySentinel.none,
          summary: 'Daily digest completed with 0 regressions.',
          attachments: <Attachment>[
            Attachment(
              id: CollabIds.attachment1,
              direction: AttachmentDirection.output,
              role: AttachmentRole.report,
              source_: AttachmentSource.routineOutput,
              filename: 'digest.pdf',
              mimeType: 'application/pdf',
              sizeBytes: 4096,
              sha256:
                  'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855',
            ),
          ],
        );
  }

  @override
  Future<List<Attachment>> listRoutineAttachments(
    String routineId, {
    AttachmentDirection? direction,
  }) async =>
      List<Attachment>.from(standingAttachments);

  @override
  Future<List<Attachment>> putRoutineAttachments(
    String routineId,
    List<AddAttachmentRequest> items,
  ) async {
    putStandingPayloads.add(items);
    standingAttachments
      ..clear()
      ..addAll(
        items.asMap().entries.map(
              (entry) => Attachment(
                id: '01J0SEED000000000000ATT02${entry.key}',
                routineId: routineId,
                direction: AttachmentDirection.input,
                role: entry.value.role ?? AttachmentRole.input,
                source_: AttachmentSource.routineContext,
                filename: entry.value.filename,
                mimeType: entry.value.mimeType,
                sizeBytes: entry.value.sizeBytes,
                sha256: entry.value.sha256,
                standing: true,
              ),
            ),
      );
    return List<Attachment>.from(standingAttachments);
  }
}

class _FakeBlobsRepository implements CollabBlobsRepository {
  @override
  Future<UploadedBlobDescriptor> uploadPickedFile(CollabPickedFile file) async {
    return UploadedBlobDescriptor(
      sha256:
          'b94d27b9934d3e08a52e52d7da7dabfac484efe37a5380ee9088f7ace2efcde9',
      filename: file.filename,
      mimeType: file.mimeType,
      sizeBytes: file.bytes.length,
    );
  }

  @override
  void close() {}
}

ShellPermissions _perms(List<String> list) => ShellPermissions.fromPayload(
      <String, Object?>{'permissions': list},
    );

void main() {
  group(
    'CAP-COLLAB-UI-05 — Flutter KV & Calendar (S50) and Transfers & Attachments (S51)',
    () {
      testWidgets(
        'CAP-COLLAB-UI-05 AC1 (A14, A15, A19, A20, X3, X4, X12): Derives botId from getRun, validates targetDeviceId ULID, labels Resumed, shows Cancel only for requested/parked, uses real blob upload & standing merge',
        (WidgetTester tester) async {
          tester.view.physicalSize = const Size(1000, 1600);
          tester.view.devicePixelRatio = 1.0;
          addTearDown(() {
            tester.view.resetPhysicalSize();
            tester.view.resetDevicePixelRatio();
          });

          final repo = _FakeTransfersRepository(
            transfers: <RunTransfer>[
              RunTransfer(
                id: '01J0SEED000000000000TRF010',
                runId: CollabIds.run2,
                sourceDeviceId: 'host',
                targetDeviceId: CollabIds.device1,
                mode: RunTransferMode.checkpoint,
                status: RunTransferStatus.granted,
              ),
              RunTransfer(
                id: '01J0SEED000000000000TRF011',
                runId: CollabIds.run2,
                sourceDeviceId: 'host',
                targetDeviceId: CollabIds.device1,
                mode: RunTransferMode.checkpoint,
                status: RunTransferStatus.parked,
              ),
            ],
            standingAttachments: <Attachment>[
              Attachment(
                id: CollabIds.attachment1,
                routineId: CollabIds.routine1,
                direction: AttachmentDirection.input,
                role: AttachmentRole.input,
                source_: AttachmentSource.routineContext,
                filename: 'existing-brief.pdf',
                mimeType: 'application/pdf',
                sizeBytes: 1024,
                sha256:
                    'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855',
                standing: true,
              ),
            ],
          );

          await tester.pumpWidget(
            ProviderScope(
              overrides: [
                transfersAndAttachmentsRepositoryProvider.overrideWithValue(repo),
                collabBlobsRepositoryProvider.overrideWithValue(
                  _FakeBlobsRepository(),
                ),
                collabFilePickerProvider.overrideWithValue(
                  (_) async => CollabPickedFile(
                    filename: 'attached-file.txt',
                    mimeType: 'text/plain',
                    bytes: Uint8List.fromList(utf8.encode('hello world')),
                  ),
                ),
                collabFileSaverProvider.overrideWithValue((_, _, _) async {}),
                shellPermissionsProvider.overrideWith(
                  (ref) async => _perms(const <String>[
                    'run:read',
                    'run:write',
                    'run:transfer',
                    'attachment:read',
                    'attachment:write',
                    'blob:write',
                  ]),
                ),
                collabPushRefreshProvider.overrideWith(
                  (ref) => const Stream<CollabPushEvent>.empty(),
                ),
              ],
              child: MaterialApp(
                theme: HugoTheme.build(mode: HugoThemeMode.light),
                home: const Scaffold(
                  body: RunTransferAttachmentsScreen(
                    runId: CollabIds.run2,
                    routineId: CollabIds.routine1,
                    fireId: CollabIds.fireWithRun,
                  ),
                ),
              ),
            ),
          );
          await tester.pumpAndSettle();

          // X4: botId derived from getRun -> bot-transfer-all appears
          expect(repo.getRunCalls, equals(1));
          expect(find.byKey(const Key('bot-transfer-all')), findsOneWidget);

          // A19: Cancel button shown ONLY for parked (NOT granted) -> 1 button
          expect(find.byKey(const Key('run-transfer-cancel')), findsOneWidget);

          // A14/X3: Confirm disabled until valid device ULID entered
          await tester.tap(find.byKey(const Key('run-transfer-open')));
          await tester.pumpAndSettle();
          final confirmBefore = tester.widget<HugoButton>(
            find.byKey(const Key('run-transfer-confirm')),
          );
          expect(confirmBefore.onPressed, isNull);

          await tester.enterText(
            find.byKey(const Key('run-transfer-device-id')),
            CollabIds.device1,
          );
          await tester.pumpAndSettle();
          await tester.tap(find.byKey(const Key('run-transfer-confirm')));
          await tester.pumpAndSettle();

          expect(repo.createTransferCalls, equals(1));
          // X12: Resumed status labeled "Resumed" (never "Completed")
          expect(find.text('Resumed'), findsWidgets);
          expect(find.text('Completed'), findsNothing);

          // R2-3: bot-transfer-all opens transfer sheet in bot scope and dispatches batch transfer
          await tester.tap(find.byKey(const Key('bot-transfer-all')));
          await tester.pumpAndSettle();
          expect(find.text('Confirm move all tasks'), findsOneWidget);
          await tester.tap(find.byKey(const Key('run-transfer-confirm')));
          await tester.pumpAndSettle();
          expect(repo.transferBotCalls, equals(1));
          expect(
            repo.transferBotRequests.first.targetDeviceId,
            equals(CollabIds.device1),
          );

          // A15: Run attachment real upload + download + delete
          await tester.tap(find.byKey(const Key('run-attachment-add')));
          await tester.pumpAndSettle();
          expect(find.text('Download attached-file.txt'), findsOneWidget);
          await tester.tap(find.byKey(const Key('run-attachment-open')).first);
          await tester.pumpAndSettle();
          expect(repo.downloadCalls, equals(1));
          await tester.tap(find.byKey(const Key('run-attachment-delete')).first);
          await tester.pumpAndSettle();
          expect(find.text('Download attached-file.txt'), findsNothing);

          // A15: Standing routine files merge existing + uploaded (never wipes existing!)
          await tester.ensureVisible(
            find.byKey(const Key('routine-attachments-save')),
          );
          await tester.tap(find.byKey(const Key('routine-attachments-save')));
          await tester.pumpAndSettle();
          expect(repo.putStandingPayloads, hasLength(1));
          expect(
            repo.putStandingPayloads.first.map((i) => i.filename).toList(),
            equals(<String>['existing-brief.pdf', 'attached-file.txt']),
          );
        },
      );

      testWidgets(
        'CAP-COLLAB-UI-05 AC2 (A1, X2): Routine-output route with null runId renders "No run for this fire" and makes ZERO /runs/ calls',
        (WidgetTester tester) async {
          tester.view.physicalSize = const Size(1000, 1400);
          tester.view.devicePixelRatio = 1.0;
          addTearDown(() {
            tester.view.resetPhysicalSize();
            tester.view.resetDevicePixelRatio();
          });

          final repo = _FakeTransfersRepository(
            routineOutput: RoutineRunOutput(
              routineId: CollabIds.routine1,
              fireId: CollabIds.fireWithoutRun,
              runId: null,
              sentinel: ReplySentinel.needsInput,
              summary: 'Needs approval on deployment window.',
              attachments: <Attachment>[
                Attachment(
                  id: CollabIds.attachment1,
                  direction: AttachmentDirection.output,
                  role: AttachmentRole.report,
                  source_: AttachmentSource.routineOutput,
                  filename: 'release-checklist.md',
                  mimeType: 'text/markdown',
                  sizeBytes: 512,
                  sha256:
                      'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855',
                ),
              ],
            ),
          );

          await tester.pumpWidget(
            ProviderScope(
              overrides: [
                transfersAndAttachmentsRepositoryProvider.overrideWithValue(repo),
                collabFileSaverProvider.overrideWithValue((_, _, _) async {}),
                shellPermissionsProvider.overrideWith(
                  (ref) async => _perms(
                    const <String>['run:read', 'attachment:read'],
                  ),
                ),
                collabPushRefreshProvider.overrideWith(
                  (ref) => const Stream<CollabPushEvent>.empty(),
                ),
              ],
              child: MaterialApp(
                theme: HugoTheme.build(mode: HugoThemeMode.light),
                home: const Scaffold(
                  body: RunTransferAttachmentsScreen(
                    routineId: CollabIds.routine1,
                    fireId: CollabIds.fireWithoutRun,
                  ),
                ),
              ),
            ),
          );
          await tester.pumpAndSettle();

          expect(find.byKey(const Key('routine-output-panel')), findsOneWidget);
          expect(find.byKey(const Key('routine-output-no-run')), findsOneWidget);
          expect(find.text('No run for this fire'), findsOneWidget);
          expect(repo.getRunCalls, equals(0));
          expect(repo.listRunTransfersCalls, equals(0));
          expect(repo.listRunAttachmentsCalls, equals(0));

          await tester.tap(
            find.byKey(
              const Key('routine-output-attachment-${CollabIds.attachment1}'),
            ),
          );
          await tester.pumpAndSettle();
          expect(repo.downloadCalls, equals(1));
        },
      );

      testWidgets(
        'CAP-COLLAB-UI-05 AC3 (A20): User without run:transfer or run:write cannot see transfer or task-name controls',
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
                  (ref) => const Stream<CollabPushEvent>.empty(),
                ),
              ],
              child: MaterialApp(
                theme: HugoTheme.build(mode: HugoThemeMode.light),
                home: const Scaffold(
                  body: RunTransferAttachmentsScreen(runId: CollabIds.run2),
                ),
              ),
            ),
          );
          await tester.pumpAndSettle();

          expect(find.byKey(const Key('run-transfer-open')), findsNothing);
          expect(find.byKey(const Key('bot-transfer-all')), findsNothing);
          expect(find.byKey(const Key('run-task-name')), findsNothing);
        },
      );

      testWidgets(
        'CAP-COLLAB-UI-05 S50 (A2, A13, A16, A17, A18, X1, X7): Account-only mode, kv:admin gate, kv-new & kv-value-type validation, pin preserves valueType, 409 CAS conflict, projected & MCP read-only calendar events',
        (WidgetTester tester) async {
          tester.view.physicalSize = const Size(1000, 1700);
          tester.view.devicePixelRatio = 1.0;
          addTearDown(() {
            tester.view.resetPhysicalSize();
            tester.view.resetDevicePixelRatio();
          });

          // A2/X1 & A16: Account-scoped KvCalendarScreen (botId == null) shows only account tab, omits botId on calendar, and hides writes without kv:admin
          final acctKvRepo = _FakeKvRepository();
          final acctCalRepo = _FakeCalendarRepository();
          await tester.pumpWidget(
            ProviderScope(
              overrides: [
                kvRepositoryProvider.overrideWithValue(acctKvRepo),
                calendarRepositoryProvider.overrideWithValue(acctCalRepo),
                shellPermissionsProvider.overrideWith(
                  (ref) async => _perms(
                    const <String>['kv:read', 'kv:write', 'calendar:read'],
                  ),
                ),
                collabPushRefreshProvider.overrideWith(
                  (ref) => const Stream<CollabPushEvent>.empty(),
                ),
              ],
              child: MaterialApp(
                theme: HugoTheme.build(mode: HugoThemeMode.light),
                home: const Scaffold(body: KvCalendarScreen()),
              ),
            ),
          );
          await tester.pumpAndSettle();

          expect(find.text('KV & Calendar · Account'), findsOneWidget);
          expect(find.byKey(const Key('kv-namespace-tab')), findsOneWidget);
          expect(find.byKey(const Key('kv-edit-save')), findsNothing);
          expect(acctCalRepo.nowBotIds, equals(<String?>[null]));
          expect(acctCalRepo.listBotIds, equals(<String?>[null]));

          // Bot-scoped S50: A13, A17, A18, X7
          final kvRepo = _FakeKvRepository(
            entries: <KVEntry>[
              KVEntry(
                namespace: KVNamespace.bot,
                key: 'release.tags',
                value: <String>['v1', 'rc'],
                valueType: KVValueType.list,
                version: 2,
                pinned: false,
                tainted: true,
              ),
            ],
            conflictOnPut: false,
          );
          final calRepo = _FakeCalendarRepository(
            events: <CalendarEvent>[
              CalendarEvent(
                id: CollabIds.eventProjected,
                kind: CalendarEventKind.routineFire,
                title: 'Morning standup (projected)',
                startsAt: DateTime.utc(2026, 12, 12, 15, 0),
                timezone: 'America/New_York',
                status: CalendarEventStatus.scheduled,
                projected: true,
                version: 1,
              ),
              CalendarEvent(
                id: CollabIds.eventMcp,
                kind: CalendarEventKind.event,
                title: 'External Google Calendar',
                startsAt: DateTime.utc(2026, 12, 12, 15, 30),
                timezone: 'America/New_York',
                status: CalendarEventStatus.scheduled,
                projected: false,
                source_: CalendarEventSource.mcp,
                version: 1,
              ),
              CalendarEvent(
                id: CollabIds.event1,
                kind: CalendarEventKind.reminder,
                title: 'Deploy checklist',
                startsAt: DateTime.utc(2026, 12, 12, 16, 0),
                timezone: 'America/New_York',
                status: CalendarEventStatus.scheduled,
                projected: false,
                source_: CalendarEventSource.native_,
                version: 1,
              ),
            ],
          );

          await tester.pumpWidget(
            ProviderScope(
              key: UniqueKey(),
              overrides: [
                kvRepositoryProvider.overrideWithValue(kvRepo),
                calendarRepositoryProvider.overrideWithValue(calRepo),
                botSnapshotProvider(CollabIds.botAtlas).overrideWith(
                  (ref) => Stream<CachedSnapshot<Bot?>>.value(
                    CachedSnapshot<Bot?>(
                      data: Bot(
                        id: CollabIds.botAtlas,
                        name: 'Atlas',
                        address: '@atlas',
                      ),
                      source: DataSource.network,
                    ),
                  ),
                ),
                shellPermissionsProvider.overrideWith(
                  (ref) async => _perms(const <String>[
                    'bot:read',
                    'kv:read',
                    'kv:write',
                    'calendar:read',
                    'calendar:write',
                  ]),
                ),
                collabPushRefreshProvider.overrideWith(
                  (ref) => const Stream<CollabPushEvent>.empty(),
                ),
              ],
              child: MaterialApp(
                theme: HugoTheme.build(mode: HugoThemeMode.light),
                home: const Scaffold(
                  body: KvCalendarScreen(botId: CollabIds.botAtlas),
                ),
              ),
            ),
          );
          await tester.pumpAndSettle();

          expect(find.text('KV & Calendar · @atlas'), findsOneWidget);
          expect(find.byKey(const Key('kv-namespace-tab')), findsNWidgets(3));
          expect(find.byKey(const Key('kv-new')), findsOneWidget);
          expect(find.byKey(const Key('kv-value-type')), findsOneWidget);
          // A18/X7: Both projected and MCP events are read-only -> only 1 Cancel button
          expect(find.text('Projected (read-only)'), findsOneWidget);
          expect(find.text('External · read-only'), findsOneWidget);
          expect(find.byKey(const Key('calendar-event-cancel')), findsOneWidget);

          // A17: kv-pin-toggle preserves KVValueType.list without reparsing
          await tester.tap(find.byKey(const Key('kv-pin-toggle')));
          await tester.pumpAndSettle();
          expect(kvRepo.putCalls.first.$4.valueType, equals(KVValueType.list));
          expect(kvRepo.putCalls.first.$4.pinned, isTrue);

          // Trigger 409 CAS conflict on save
          kvRepo.conflictOnPut = true;
          await tester.tap(find.byKey(const Key('kv-row')));
          await tester.pumpAndSettle();
          await tester.enterText(
            find.byKey(const Key('kv-value-input')),
            '["v2"]',
          );
          await tester.tap(find.byKey(const Key('kv-edit-save')));
          await tester.pumpAndSettle();

          expect(find.byKey(const Key('kv-conflict-alert')), findsOneWidget);
          expect(find.text('Conflict (409)'), findsOneWidget);
          expect(find.textContaining('server-v9'), findsOneWidget);

          await tester.tap(find.byKey(const Key('kv-conflict-reload')));
          await tester.pumpAndSettle();
          expect(find.byKey(const Key('kv-conflict-alert')), findsNothing);
        },
      );

      testWidgets(
        'CAP-COLLAB-UI-05 R2-3 & R2-12: bot-transfer-all works without runId (Host server placement) and didUpdateWidget reloads when fireId changes',
        (WidgetTester tester) async {
          tester.view.physicalSize = const Size(1000, 1400);
          tester.view.devicePixelRatio = 1.0;
          addTearDown(() {
            tester.view.resetPhysicalSize();
            tester.view.resetDevicePixelRatio();
          });

          final repo = _FakeTransfersRepository(
            routineOutputsByFire: <String, RoutineRunOutput>{
              CollabIds.fireWithRun: RoutineRunOutput(
                routineId: CollabIds.routine1,
                fireId: CollabIds.fireWithRun,
                runId: CollabIds.run2,
                sentinel: ReplySentinel.none,
                summary: 'First fire completed.',
                attachments: const <Attachment>[],
              ),
              CollabIds.fireWithoutRun: RoutineRunOutput(
                routineId: CollabIds.routine1,
                fireId: CollabIds.fireWithoutRun,
                runId: null,
                sentinel: ReplySentinel.silent,
                summary: 'Second fire has no run.',
                attachments: const <Attachment>[],
              ),
            },
          );

          Widget buildHost({String? routineId, String? fireId}) {
            return ProviderScope(
              overrides: [
                transfersAndAttachmentsRepositoryProvider.overrideWithValue(repo),
                shellPermissionsProvider.overrideWith(
                  (ref) async => _perms(
                    const <String>[
                      'run:read',
                      'run:transfer',
                      'attachment:read',
                    ],
                  ),
                ),
                collabPushRefreshProvider.overrideWith(
                  (ref) => const Stream<CollabPushEvent>.empty(),
                ),
              ],
              child: MaterialApp(
                theme: HugoTheme.build(mode: HugoThemeMode.light),
                home: Scaffold(
                  body: RunTransferAttachmentsScreen(
                    botId: CollabIds.botAtlas,
                    routineId: routineId,
                    fireId: fireId,
                  ),
                ),
              ),
            );
          }

          // R2-3: botId-only screen enables bot-transfer-all immediately on load
          await tester.pumpWidget(
            buildHost(
              routineId: CollabIds.routine1,
              fireId: CollabIds.fireWithRun,
            ),
          );
          await tester.pumpAndSettle();

          final botBtn = tester.widget<HugoButton>(
            find.byKey(const Key('bot-transfer-all')),
          );
          expect(botBtn.onPressed, isNotNull);
          await tester.tap(find.byKey(const Key('bot-transfer-all')));
          await tester.pumpAndSettle();
          await tester.tap(find.text('Host server'));
          await tester.pumpAndSettle();
          await tester.tap(find.byKey(const Key('run-transfer-confirm')));
          await tester.pumpAndSettle();
          expect(repo.transferBotCalls, equals(1));
          expect(
            repo.transferBotRequests.first.targetPlacement,
            equals(RunTransferPlacement.host),
          );
          expect(repo.transferBotRequests.first.targetDeviceId, isNull);

          // R2-12: Re-pumping same widget tree with new fireId reloads routine output cleanly
          expect(repo.fetchedFireIds, equals(<String>[CollabIds.fireWithRun]));
          await tester.pumpWidget(
            buildHost(
              routineId: CollabIds.routine1,
              fireId: CollabIds.fireWithoutRun,
            ),
          );
          await tester.pumpAndSettle();
          expect(
            repo.fetchedFireIds,
            equals(<String>[CollabIds.fireWithRun, CollabIds.fireWithoutRun]),
          );
          expect(find.byKey(const Key('routine-output-no-run')), findsOneWidget);
        },
      );
    },
  );
}
