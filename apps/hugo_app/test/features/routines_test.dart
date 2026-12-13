import 'dart:async';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/logging.dart';
import 'package:hugo_app/app/screen_state.dart';
import 'package:hugo_app/data/repos/repo_result.dart';
import 'package:hugo_app/features/routines/controller.dart';
import 'package:hugo_app/features/routines/screen.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

class _FakeRoutinesGateway implements RoutinesGateway {
  _FakeRoutinesGateway({
    List<Bot>? bots,
    List<Routine>? routines,
    Map<String, List<Routine>>? runsByRoutine,
    Map<String, RoutineRunStepsPage>? stepsByFire,
    this.failLoad = false,
    this.loadOffline = false,
    this.loadCompleter,
  })  : bots = bots ?? <Bot>[Bot(id: 'bot_atlas', name: 'atlas')],
        routines = List<Routine>.from(routines ?? const <Routine>[]),
        runsByRoutine = Map<String, List<Routine>>.from(
          runsByRoutine ?? const <String, List<Routine>>{},
        ),
        stepsByFire = Map<String, RoutineRunStepsPage>.from(
          stepsByFire ?? const <String, RoutineRunStepsPage>{},
        );

  final List<Bot> bots;
  final List<Routine> routines;
  final Map<String, List<Routine>> runsByRoutine;
  final Map<String, RoutineRunStepsPage> stepsByFire;
  bool failLoad;
  bool loadOffline;
  Completer<void>? loadCompleter;

  int createCalls = 0;
  int updateCalls = 0;
  int runNowCalls = 0;
  int rotateCalls = 0;
  Map<String, Object?>? lastUpdateBody;
  bool webhook501 = false;
  Future<List<Routine>> Function(String routineId)? customListRoutineRuns;
  Future<RoutineRunStepsPage> Function(String routineId, String fireId)?
      customListRoutineRunSteps;

  @override
  Future<List<Bot>> listBots() async {
    if (loadCompleter != null && !loadCompleter!.isCompleted) {
      await loadCompleter!.future;
    }
    if (loadOffline) {
      throw const HugoApiException(
        message: 'Network unreachable',
        isOffline: true,
      );
    }
    if (failLoad) {
      throw const HugoApiException(
        message: 'Routines backend unavailable',
        statusCode: 500,
      );
    }
    return List<Bot>.unmodifiable(bots);
  }

  @override
  Future<List<Routine>> listRoutines(String botId) async {
    return List<Routine>.unmodifiable(
      routines.where((r) => r.botId == null || r.botId == botId),
    );
  }

  @override
  Future<Routine> getRoutine(String routineId) async {
    return routines.firstWhere((r) => r.id == routineId);
  }

  @override
  Future<Routine> createRoutine(
    String botId,
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) async {
    createCalls++;
    final created = Routine(
      id: 'rtn_new_$createCalls',
      botId: botId,
      name: (body['name'] as String?) ?? 'New routine',
      instruction: body['instruction'] as String?,
      enabled: (body['enabled'] as bool?) ?? true,
      version: 1,
      workflowMode: body['workflow_mode'] == 'dag'
          ? RoutineWorkflowModeEnum.dag
          : RoutineWorkflowModeEnum.single,
      briefingTemplate: body['briefing_template'] as String?,
      triggers: _decodeTriggers(body['triggers']),
      steps: _decodeSteps(body['steps']),
    );
    routines.insert(0, created);
    return created;
  }

  @override
  Future<Routine> updateRoutine(
    String routineId,
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) async {
    updateCalls++;
    lastUpdateBody = Map<String, Object?>.from(body);
    final idx = routines.indexWhere((r) => r.id == routineId);
    final existing = routines[idx];
    final updated = existing.copyWith(
      name: (body['name'] as String?) ?? existing.name,
      instruction: (body['instruction'] as String?) ?? existing.instruction,
      enabled: (body['enabled'] as bool?) ?? existing.enabled,
      version: (existing.version ?? 1) + 1,
      workflowMode: body.containsKey('workflow_mode')
          ? (body['workflow_mode'] == 'dag'
              ? RoutineWorkflowModeEnum.dag
              : RoutineWorkflowModeEnum.single)
          : existing.workflowMode,
      briefingTemplate: (body['briefing_template'] as String?) ??
          existing.briefingTemplate,
      triggers: body.containsKey('triggers')
          ? _decodeTriggers(body['triggers'])
          : existing.triggers,
      steps: body.containsKey('steps')
          ? _decodeSteps(body['steps'])
          : existing.steps,
    );
    routines[idx] = updated;
    return updated;
  }

  @override
  Future<void> deleteRoutine(String routineId, {String? idempotencyKey}) async {
    routines.removeWhere((r) => r.id == routineId);
  }

  @override
  Future<Routine> runRoutineNow(
    String routineId, {
    Map<String, Object?> body = const <String, Object?>{},
    String? idempotencyKey,
  }) async {
    runNowCalls++;
    final fire = Routine(
      id: 'run_now_$runNowCalls',
      fireId: 'fire_now_$runNowCalls',
      routineId: routineId,
      status: 'running',
      scheduledAt: DateTime.utc(2026, 12, 12, 9, 0),
    );
    runsByRoutine.putIfAbsent(routineId, () => <Routine>[]).insert(0, fire);
    return fire;
  }

  @override
  Future<List<Routine>> listRoutineRuns(String routineId) async {
    if (customListRoutineRuns != null) {
      return customListRoutineRuns!(routineId);
    }
    return List<Routine>.unmodifiable(
      runsByRoutine[routineId] ?? const <Routine>[],
    );
  }

  @override
  Future<RoutineRunStepsPage> listRoutineRunSteps(
    String routineId,
    String fireId,
  ) async {
    if (customListRoutineRunSteps != null) {
      return customListRoutineRunSteps!(routineId, fireId);
    }
    return stepsByFire[fireId] ??
        RoutineRunStepsPage(
          fireId: fireId,
          routineId: routineId,
          workflowMode: RoutineRunStepsPageWorkflowModeEnum.single,
          items: const <RoutineStepRun>[],
        );
  }

  @override
  Future<RoutineWebhookView> getRoutineWebhook(String routineId) async {
    if (webhook501) {
      throw const HugoApiException(
        message: 'Not implemented',
        statusCode: 501,
      );
    }
    return RoutineWebhookView(
      endpoint: WebhookEndpoint(id: 'wh_$routineId'),
      url: 'https://hugo.localtest.me/api/v1/hooks/wh_$routineId',
      signatureHeader: 'X-Hugo-Signature-256',
    );
  }

  @override
  Future<RoutineWebhookView> rotateRoutineWebhook(
    String routineId, {
    String? idempotencyKey,
  }) async {
    rotateCalls++;
    if (webhook501) {
      throw const HugoApiException(
        message: 'Not implemented',
        statusCode: 501,
      );
    }
    return RoutineWebhookView(
      endpoint: WebhookEndpoint(id: 'wh_$routineId'),
      url: 'https://hugo.localtest.me/api/v1/hooks/wh_$routineId',
      signatureHeader: 'X-Hugo-Signature-256',
      oneTimeSecret: 'whsec_test_once_secret_$rotateCalls',
    );
  }

  static List<RoutineTrigger>? _decodeTriggers(Object? raw) {
    if (raw is! List) return null;
    return raw
        .whereType<Map>()
        .map((m) => RoutineTrigger.fromJson(Map<String, dynamic>.from(m)))
        .toList(growable: false);
  }

  static List<RoutineStep>? _decodeSteps(Object? raw) {
    if (raw is! List) return null;
    return raw
        .whereType<Map>()
        .map((m) => RoutineStep.fromJson(Map<String, dynamic>.from(m)))
        .toList(growable: false);
  }
}

class _FixedConnectivityController extends ConnectivityStatusController {
  _FixedConnectivityController(this.initial);
  final ConnectivityStatus initial;
  @override
  ConnectivityStatus build() => initial;
}

Widget _wrapRoutines({
  required _FakeRoutinesGateway gateway,
  ShellPermissions? permissions,
  MemoryHugoShellLogger? logger,
  ConnectivityStatus connectivity = ConnectivityStatus.online,
}) {
  final effectivePerms = permissions ??
      ShellPermissions.fromPairs(const <PermissionRequirement>[
        PermissionRequirement('routine', 'read'),
        PermissionRequirement('routine', 'write'),
      ]);
  return ProviderScope(
    key: UniqueKey(),
    overrides: [
      routinesGatewayProvider.overrideWithValue(gateway),
      shellPermissionsProvider.overrideWith((ref) async => effectivePerms),
      connectivityStatusProvider.overrideWith(
        () => _FixedConnectivityController(connectivity),
      ),
      if (logger != null) hugoShellLoggerProvider.overrideWithValue(logger),
    ],
    child: MaterialApp(
      theme: HugoTheme.build(mode: HugoThemeMode.light),
      home: const Scaffold(
        body: SizedBox(
          width: 1280,
          height: 960,
          child: RoutinesScreen(),
        ),
      ),
    ),
  );
}

void main() {
  group('FL-ROUTINES (S11 + CR-009)', () {
    testWidgets(
      'FL-ROUTINES AC1: creates scheduled routine with next 3 fire times, adds trigger, and pauses/resumes',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        final gateway = _FakeRoutinesGateway(
          routines: <Routine>[
            Routine(
              id: 'rtn_existing',
              botId: 'bot_atlas',
              name: 'Daily triage',
              instruction: 'Check queue',
              enabled: true,
              version: 1,
              triggers: <RoutineTrigger>[
                RoutineTrigger(
                  id: 'trg_1',
                  kind: RoutineTriggerKindEnum.schedule,
                  spec: const <String, Object?>{'cron': '0 9 * * *'},
                ),
              ],
            ),
          ],
        );

        await tester.pumpWidget(_wrapRoutines(gateway: gateway));
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('routines-page')), findsOneWidget);
        expect(find.byKey(const Key('routine-next-fire-times')), findsOneWidget);
        expect(find.byKey(const Key('routine-fire-time-0')), findsOneWidget);
        expect(find.byKey(const Key('routine-fire-time-1')), findsOneWidget);
        expect(find.byKey(const Key('routine-fire-time-2')), findsOneWidget);

        // Create a new routine with an additional trigger
        await tester.tap(find.byKey(const Key('routine-new')));
        await tester.pumpAndSettle();

        await tester.enterText(
          find.byKey(const Key('routine-name-input')),
          'Weekly digest',
        );
        await tester.enterText(
          find.byKey(const Key('routine-instruction-input')),
          'Summarize weekly pipeline metrics.',
        );
        await tester.ensureVisible(find.byKey(const Key('trigger-add')));
        await tester.tap(find.byKey(const Key('trigger-add')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('trigger-row-1')), findsOneWidget);

        await tester.ensureVisible(find.byKey(const Key('routine-save')));
        await tester.tap(find.byKey(const Key('routine-save')));
        await tester.pumpAndSettle();

        expect(gateway.createCalls, 1);
        expect(find.text('Weekly digest'), findsAtLeastNWidgets(1));

        // Pause routine -> status pill switches to Paused
        await tester.ensureVisible(find.byKey(const Key('routine-pause')));
        await tester.tap(find.byKey(const Key('routine-pause')));
        await tester.pumpAndSettle();
        expect(gateway.updateCalls, 1);
        expect(find.text('Paused'), findsAtLeastNWidgets(1));
      },
    );

    testWidgets(
      'FL-ROUTINES AC2: run-now adds history row and webhook-rotate shows secret once without logging it',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        final logger = MemoryHugoShellLogger();
        final gateway = _FakeRoutinesGateway(
          routines: <Routine>[
            Routine(
              id: 'rtn_hook',
              botId: 'bot_atlas',
              name: 'PR Webhook',
              instruction: 'Inspect PR',
              enabled: true,
              version: 1,
              triggers: <RoutineTrigger>[
                RoutineTrigger(
                  id: 'trg_wh',
                  kind: RoutineTriggerKindEnum.webhook,
                ),
              ],
            ),
          ],
        );

        await tester.pumpWidget(_wrapRoutines(gateway: gateway, logger: logger));
        await tester.pumpAndSettle();

        await tester.tap(find.byKey(const Key('routine-run-now')));
        await tester.pumpAndSettle();
        expect(gateway.runNowCalls, 1);
        expect(find.byKey(const Key('routine-run-fire_now_1')), findsOneWidget);

        await tester.ensureVisible(find.byKey(const Key('webhook-rotate')));
        await tester.tap(find.byKey(const Key('webhook-rotate')));
        await tester.pumpAndSettle();

        expect(gateway.rotateCalls, 1);
        expect(find.byKey(const Key('webhook-secret-once')), findsOneWidget);
        expect(find.text('whsec_test_once_secret_1'), findsOneWidget);

        expect(
          logger.records.any((r) => r.event == kRoutinesLogEvent),
          isTrue,
        );
        for (final rec in logger.records) {
          expect(
            rec.toJson().toString().contains('whsec_test_once_secret_1'),
            isFalse,
          );
        }
      },
    );

    testWidgets(
      'FL-ROUTINES AC-CR009-1: DAG workflow mode builds parallel stages, shows step timeline, and opens Morning Briefing',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        final gateway = _FakeRoutinesGateway(
          routines: <Routine>[
            Routine(
              id: 'rtn_dag',
              botId: 'bot_atlas',
              name: 'Morning Briefing',
              instruction: 'Compile morning executive briefing',
              enabled: true,
              version: 1,
              workflowMode: RoutineWorkflowModeEnum.dag,
              briefingTemplate: 'morning-executive',
              triggers: <RoutineTrigger>[
                RoutineTrigger(
                  id: 'trg_m',
                  kind: RoutineTriggerKindEnum.schedule,
                  spec: const <String, Object?>{'cron': '0 7 * * 1-5'},
                ),
              ],
              steps: <RoutineStep>[
                RoutineStep(stepKey: 'email', title: 'Fetch email', stepOrder: 1),
                RoutineStep(
                  stepKey: 'calendar',
                  title: 'Fetch calendar',
                  stepOrder: 2,
                ),
                RoutineStep(
                  stepKey: 'digest',
                  title: 'Compile briefing',
                  stepOrder: 3,
                  dependsOn: const <String>['email', 'calendar'],
                ),
              ],
            ),
          ],
          runsByRoutine: <String, List<Routine>>{
            'rtn_dag': <Routine>[
              Routine(
                id: 'run_dag_1',
                fireId: 'fire_dag_1',
                routineId: 'rtn_dag',
                status: 'done',
                briefingUrl: 'https://hugo.localtest.me/briefings/fire_dag_1',
                scheduledAt: DateTime.utc(2026, 12, 12, 7, 0),
              ),
            ],
          },
          stepsByFire: <String, RoutineRunStepsPage>{
            'fire_dag_1': RoutineRunStepsPage(
              fireId: 'fire_dag_1',
              routineId: 'rtn_dag',
              workflowMode: RoutineRunStepsPageWorkflowModeEnum.dag,
              status: 'done',
              briefingUrl: 'https://hugo.localtest.me/briefings/fire_dag_1',
              briefingTemplate: 'morning-executive',
              items: <RoutineStepRun>[
                RoutineStepRun(
                  id: 'sr_1',
                  fireId: 'fire_dag_1',
                  routineId: 'rtn_dag',
                  stepId: 's_1',
                  stepKey: 'email',
                  title: 'Fetch email',
                  status: RoutineStepRunStatusEnum.done,
                  attempt: 1,
                  outputSummary: '3 priority threads summarized.',
                ),
                RoutineStepRun(
                  id: 'sr_2',
                  fireId: 'fire_dag_1',
                  routineId: 'rtn_dag',
                  stepId: 's_2',
                  stepKey: 'calendar',
                  title: 'Fetch calendar',
                  status: RoutineStepRunStatusEnum.done,
                  attempt: 1,
                  outputSummary: '2 customer calls at 10:00 and 14:00.',
                ),
                RoutineStepRun(
                  id: 'sr_3',
                  fireId: 'fire_dag_1',
                  routineId: 'rtn_dag',
                  stepId: 's_3',
                  stepKey: 'digest',
                  title: 'Compile briefing',
                  status: RoutineStepRunStatusEnum.done,
                  attempt: 1,
                  outputSummary: 'Executive Morning Briefing ready.',
                ),
              ],
            ),
          },
        );

        await tester.pumpWidget(_wrapRoutines(gateway: gateway));
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('routine-dag-run-timeline')), findsOneWidget);
        expect(find.byKey(const Key('step-run-email')), findsOneWidget);
        expect(find.byKey(const Key('step-run-digest')), findsOneWidget);

        // Open Morning Briefing
        await tester.ensureVisible(find.byKey(const Key('routine-briefing-open')));
        await tester.tap(find.byKey(const Key('routine-briefing-open')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('routine-briefing-view')), findsOneWidget);
        expect(
          find.textContaining('Executive Morning Briefing ready.'),
          findsAtLeastNWidgets(1),
        );

        // Open editor to verify DAG step builder & parallel preview
        await tester.ensureVisible(find.byKey(const Key('routine-edit')));
        await tester.tap(find.byKey(const Key('routine-edit')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('routine-workflow-mode-dag')), findsOneWidget);
        expect(find.byKey(const Key('routine-step-add')), findsOneWidget);
        expect(find.byKey(const Key('routine-step-depends')), findsOneWidget);
        expect(find.byKey(const Key('routine-dag-preview')), findsOneWidget);
        expect(find.byKey(const Key('routine-dag-step-node-email')), findsOneWidget);
        expect(find.byKey(const Key('routine-dag-step-node-digest')), findsOneWidget);

        await tester.ensureVisible(find.byKey(const Key('routine-step-add')));
        await tester.tap(find.byKey(const Key('routine-step-add')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('routine-dag-step-node-step_4')), findsOneWidget);
      },
    );

    testWidgets(
      'FL-ROUTINES AC3: supports all 5 UX states (loading, empty, error, ready, offline) and Casbin gating',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        final gate = Completer<void>();
        await tester.pumpWidget(
          _wrapRoutines(gateway: _FakeRoutinesGateway(loadCompleter: gate)),
        );
        await tester.pump();
        expect(find.byKey(const Key('screen-state-loading')), findsOneWidget);
        gate.complete();
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-empty')), findsOneWidget);

        final errGw = _FakeRoutinesGateway(failLoad: true);
        await tester.pumpWidget(_wrapRoutines(gateway: errGw));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-error')), findsOneWidget);

        errGw.failLoad = false;
        errGw.routines.add(
          Routine(
            id: 'rtn_rec',
            botId: 'bot_atlas',
            name: 'Recovered',
            enabled: true,
          ),
        );
        await tester.tap(find.byKey(const Key('screen-error-retry')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);

        await tester.pumpWidget(
          _wrapRoutines(
            gateway: _FakeRoutinesGateway(loadOffline: true),
            connectivity: ConnectivityStatus.offline,
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);
        expect(find.byKey(const Key('offline-banner')), findsOneWidget);
      },
    );

    testWidgets(
      'FL-ROUTINES AC4: viewer@acme.test with routine:read hides write actions',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        await tester.pumpWidget(
          _wrapRoutines(
            gateway: _FakeRoutinesGateway(
              routines: <Routine>[
                Routine(
                  id: 'rtn_ro',
                  botId: 'bot_atlas',
                  name: 'Read-only routine',
                  enabled: true,
                ),
              ],
            ),
            permissions: ShellPermissions.fromPairs(
              const <PermissionRequirement>[
                PermissionRequirement('routine', 'read'),
              ],
            ),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('routines-page')), findsOneWidget);
        expect(find.byKey(const Key('routine-new')), findsNothing);
        expect(find.byKey(const Key('routine-pause')), findsNothing);
        expect(find.byKey(const Key('routine-run-now')), findsNothing);
        expect(find.byKey(const Key('webhook-rotate')), findsNothing);
      },
    );

    testWidgets(
      'FL-ROUTINES AC5: owner@acme.test verifies all S11 clickables end-to-end',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        final gw = _FakeRoutinesGateway(
          routines: <Routine>[
            Routine(
              id: 'rtn_existing',
              botId: 'bot_atlas',
              name: 'Daily triage',
              instruction: 'Check queue',
              enabled: true,
              version: 1,
              triggers: <RoutineTrigger>[
                RoutineTrigger(
                  id: 'trg_1',
                  kind: RoutineTriggerKindEnum.schedule,
                  spec: const <String, Object?>{'cron': '0 9 * * *'},
                ),
              ],
            ),
          ],
        );
        await tester.pumpWidget(_wrapRoutines(gateway: gw));
        await tester.pumpAndSettle();

        await tester.tap(find.byKey(const Key('routine-new')));
        await tester.pumpAndSettle();
        await tester.enterText(
          find.byKey(const Key('routine-name-input')),
          'Verify Sweep',
        );
        await tester.ensureVisible(find.byKey(const Key('trigger-add')));
        await tester.tap(find.byKey(const Key('trigger-add')));
        await tester.pumpAndSettle();
        await tester.ensureVisible(find.byKey(const Key('routine-save')));
        await tester.tap(find.byKey(const Key('routine-save')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('routine-next-fire-times')), findsOneWidget);

        await tester.tap(find.byKey(const Key('routine-pause')));
        await tester.pumpAndSettle();
        expect(find.text('Paused'), findsAtLeastNWidgets(1));

        await tester.tap(find.byKey(const Key('routine-run-now')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('routine-run-fire_now_1')), findsOneWidget);

        await tester.ensureVisible(find.byKey(const Key('webhook-rotate')));
        await tester.tap(find.byKey(const Key('webhook-rotate')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('webhook-secret-once')), findsOneWidget);
      },
    );

    testWidgets(
      'FL-ROUTINES AC6: emits structured fl.fl_routines logs with version/commit and zero secrets',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        final logger = MemoryHugoShellLogger();
        final gw = _FakeRoutinesGateway(
          routines: <Routine>[
            Routine(
              id: 'rtn_nfr',
              botId: 'bot_atlas',
              name: 'NFR Routine',
              enabled: true,
              version: 1,
            ),
          ],
        );
        await tester.pumpWidget(_wrapRoutines(gateway: gw, logger: logger));
        await tester.pumpAndSettle();
        expect(logger.records, isNotEmpty);
        expect(
          logger.records.any((r) => r.toJson()['event'] == 'fl.fl_routines'),
          isTrue,
        );
        expect(
          logger.records.every(
            (r) => !r.toJson().toString().contains('whsec_'),
          ),
          isTrue,
        );
      },
    );

    testWidgets(
      'FL-ROUTINES R1 regressions (#13-#15, #25-#26 + Opus traps): preserves paused state & briefing clear, handles presets/tz/annual fire times, collision-free DAG keys, stable trigger cron controllers, and 501 webhook notice',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        // #14: presets, timezone offset, month/DOW names, and annual >60-day horizon.
        final presetRoutine = Routine(
          id: 'rtn_preset',
          triggers: <RoutineTrigger>[
            RoutineTrigger(
              kind: RoutineTriggerKindEnum.schedule,
              spec: const <String, Object?>{
                'preset': 'last_day',
                'hour': 9,
                'minute': 30,
                'tz': 'America/New_York',
              },
            ),
          ],
        );
        final presetFires = computeNextFireTimes(
          presetRoutine,
          now: DateTime.utc(2026, 1, 15, 0, 0),
        );
        expect(presetFires.length, 3);
        expect(presetFires[0], DateTime.utc(2026, 1, 31, 14, 30)); // EST UTC-5
        expect(presetFires[1], DateTime.utc(2026, 2, 28, 14, 30));
        expect(presetFires[2], DateTime.utc(2026, 3, 31, 13, 30)); // EDT UTC-4

        final annualRoutine = Routine(
          id: 'rtn_annual',
          triggers: <RoutineTrigger>[
            RoutineTrigger(
              kind: RoutineTriggerKindEnum.schedule,
              spec: const <String, Object?>{
                'cron': 'CRON_TZ=UTC 0 8 1 JAN *',
              },
            ),
          ],
        );
        final annualFires = computeNextFireTimes(
          annualRoutine,
          now: DateTime.utc(2026, 2, 1, 0, 0),
        );
        expect(annualFires.length, 3);
        expect(annualFires[0], DateTime.utc(2027, 1, 1, 8, 0));
        expect(annualFires[2], DateTime.utc(2029, 1, 1, 8, 0));

        // #13 + #15 + #25 + #26 + 501 webhook trap.
        final gw = _FakeRoutinesGateway(
          routines: <Routine>[
            Routine(
              id: 'rtn_paused',
              botId: 'bot_atlas',
              name: 'Paused DAG',
              instruction: 'Check metrics',
              enabled: false,
              version: 4,
              workflowMode: RoutineWorkflowModeEnum.dag,
              briefingTemplate: '# Old Briefing',
              triggers: <RoutineTrigger>[
                RoutineTrigger(
                  id: '01ARZ3NDEKTSV4RRFFQ69G5FAV',
                  kind: RoutineTriggerKindEnum.schedule,
                  spec: const <String, Object?>{
                    'preset': 'daily',
                    'hour': 8,
                    'cron': '0 8 * * *',
                  },
                ),
                RoutineTrigger(
                  id: '01ARZ3NDEKTSV4RRFFQ69G5FAW',
                  kind: RoutineTriggerKindEnum.schedule,
                  spec: const <String, Object?>{'cron': '15 17 * * MON-FRI'},
                ),
                RoutineTrigger(
                  id: '01ARZ3NDEKTSV4RRFFQ69G5FAX',
                  kind: RoutineTriggerKindEnum.webhook,
                  spec: const <String, Object?>{},
                ),
              ],
              steps: <RoutineStep>[
                RoutineStep(stepKey: 'step_1', title: 'First', stepOrder: 1),
                RoutineStep(stepKey: 'step_3', title: 'Sparse', stepOrder: 2),
              ],
            ),
          ],
        )..webhook501 = true;

        await tester.pumpWidget(_wrapRoutines(gateway: gw));
        await tester.pumpAndSettle();

        // 501 hides rotate button and displays unavailable text.
        expect(find.byKey(const Key('webhook-rotate')), findsNothing);
        expect(
          find.byKey(const Key('routine-webhooks-unavailable')),
          findsOneWidget,
        );

        await tester.tap(find.byKey(const Key('routine-edit')));
        await tester.pumpAndSettle();

        // #25: existing cron values populate controllers, and removing row 0 keeps row 1's cron.
        expect(find.text('15 17 * * MON-FRI'), findsOneWidget);
        await tester.ensureVisible(find.byKey(const Key('trigger-remove-0')));
        await tester.tap(find.byKey(const Key('trigger-remove-0')));
        await tester.pumpAndSettle();
        expect(find.text('15 17 * * MON-FRI'), findsOneWidget);

        // #15 + #26: adding step on sparse ['step_1', 'step_3'] creates 'step_4', step_1 has no dep button.
        expect(find.byKey(const Key('routine-step-depends-step_1')), findsNothing);
        await tester.ensureVisible(find.byKey(const Key('routine-step-add')));
        await tester.tap(find.byKey(const Key('routine-step-add')));
        await tester.pumpAndSettle();
        expect(
          find.byKey(const Key('routine-dag-step-node-step_4')),
          findsOneWidget,
        );

        // #13: clear briefing_template, save paused routine -> omits enabled, sends version & empty briefing_template.
        await tester.enterText(
          find.byKey(const Key('routine-briefing-template-input')),
          '',
        );
        await tester.ensureVisible(find.byKey(const Key('routine-save')));
        await tester.tap(find.byKey(const Key('routine-save')));
        await tester.pumpAndSettle();

        expect(gw.lastUpdateBody?.containsKey('enabled'), isFalse);
        expect(gw.lastUpdateBody?['version'], 4);
        expect(gw.lastUpdateBody?['base_version'], 4);
        expect(gw.lastUpdateBody?['briefing_template'], '');
        final savedTriggers =
            gw.lastUpdateBody?['triggers'] as List<dynamic>? ?? const <dynamic>[];
        expect((savedTriggers.first as Map)['id'], '01ARZ3NDEKTSV4RRFFQ69G5FAW');
      },
    );

    testWidgets(
      'FL-ROUTINES R2 regressions (F1, F7, F8): trigger removal never disposes active controller, switching routines never shows previous step timeline, and offline-to-online reloads',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        // F1: removing a trigger row while its TextField has been edited does not throw a disposed-controller error.
        final trigGw = _FakeRoutinesGateway(
          routines: <Routine>[
            Routine(
              id: 'rtn_trig',
              botId: 'bot_atlas',
              name: 'Multi Trigger',
              instruction: 'Check',
              enabled: true,
              triggers: <RoutineTrigger>[
                RoutineTrigger(
                  id: 'trg_a',
                  kind: RoutineTriggerKindEnum.schedule,
                  spec: const <String, Object?>{'cron': '0 8 * * *'},
                ),
                RoutineTrigger(
                  id: 'trg_b',
                  kind: RoutineTriggerKindEnum.schedule,
                  spec: const <String, Object?>{'cron': '0 18 * * *'},
                ),
              ],
            ),
          ],
        );
        await tester.pumpWidget(_wrapRoutines(gateway: trigGw));
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const Key('routine-edit')));
        await tester.pumpAndSettle();
        await tester.enterText(
          find.byKey(const Key('trigger-cron-0')),
          '30 9 * * *',
        );
        await tester.ensureVisible(find.byKey(const Key('trigger-remove-0')));
        await tester.tap(find.byKey(const Key('trigger-remove-0')));
        await tester.pumpAndSettle();
        expect(tester.takeException(), isNull);
        expect(find.text('0 18 * * *'), findsOneWidget);

        // F7: switching from DAG routine A (with fire_a steps) to routine B (with Completer-delayed runs/steps)
        // clears selectedFireId and never leaks routine A's step timeline into routine B.
        final slowStepsA = Completer<RoutineRunStepsPage>();
        final raceGw = _FakeRoutinesGateway(
          routines: <Routine>[
            Routine(
              id: 'rtn_a',
              botId: 'bot_atlas',
              name: 'DAG A',
              enabled: true,
              workflowMode: RoutineWorkflowModeEnum.dag,
            ),
            Routine(
              id: 'rtn_b',
              botId: 'bot_atlas',
              name: 'Single B',
              enabled: true,
              workflowMode: RoutineWorkflowModeEnum.single,
            ),
          ],
          runsByRoutine: <String, List<Routine>>{
            'rtn_a': <Routine>[
              Routine(id: 'run_a1', fireId: 'fire_a1', routineId: 'rtn_a'),
            ],
            'rtn_b': const <Routine>[],
          },
        )..customListRoutineRunSteps = (String routineId, String fireId) {
            if (routineId == 'rtn_a') return slowStepsA.future;
            return Future<RoutineRunStepsPage>.value(
              RoutineRunStepsPage(
                fireId: fireId,
                routineId: routineId,
                workflowMode: RoutineRunStepsPageWorkflowModeEnum.single,
                items: const <RoutineStepRun>[],
              ),
            );
          };

        final raceContainer = ProviderContainer(
          overrides: [
            routinesGatewayProvider.overrideWithValue(raceGw),
            connectivityStatusProvider.overrideWith(
              () => _FixedConnectivityController(ConnectivityStatus.online),
            ),
          ],
        );
        addTearDown(raceContainer.dispose);
        final raceSub =
            raceContainer.listen(routinesControllerProvider, (_, _) {});
        addTearDown(raceSub.close);

        final raceCtrl =
            raceContainer.read(routinesControllerProvider.notifier);
        final loadFut = raceCtrl.load();
        await tester.pump();
        // Switch to rtn_b while rtn_a's listRoutineRunSteps is still in flight.
        await raceCtrl.selectRoutine('rtn_b');
        expect(
          raceContainer.read(routinesControllerProvider).selectedFireId,
          isNull,
        );
        expect(
          raceContainer.read(routinesControllerProvider).selectedStepRuns,
          isNull,
        );

        // Now complete rtn_a's slow steps: must NOT set selectedFireId or leak into rtn_b's selectedStepRuns.
        slowStepsA.complete(
          RoutineRunStepsPage(
            fireId: 'fire_a1',
            routineId: 'rtn_a',
            workflowMode: RoutineRunStepsPageWorkflowModeEnum.dag,
            items: <RoutineStepRun>[
              RoutineStepRun(
                id: 'sr_a1',
                fireId: 'fire_a1',
                routineId: 'rtn_a',
                stepId: 's_a1',
                stepKey: 'step_1',
                title: 'Routine A Step',
                status: RoutineStepRunStatusEnum.done,
                attempt: 1,
              ),
            ],
          ),
        );
        await loadFut;
        final afterState = raceContainer.read(routinesControllerProvider);
        expect(afterState.selectedRoutine?.id, 'rtn_b');
        expect(afterState.selectedFireId, isNull);
        expect(afterState.selectedStepRuns, isNull);

        // F8: offline at open then online reloads bots & routines instead of stranding on empty.
        final offlineGw = _FakeRoutinesGateway(
          loadOffline: true,
          routines: <Routine>[
            Routine(
              id: 'rtn_reloaded',
              botId: 'bot_atlas',
              name: 'Reloaded Routine',
              enabled: true,
            ),
          ],
        );
        final offContainer = ProviderContainer(
          overrides: [
            routinesGatewayProvider.overrideWithValue(offlineGw),
          ],
        );
        addTearDown(offContainer.dispose);
        final offSub =
            offContainer.listen(routinesControllerProvider, (_, _) {});
        addTearDown(offSub.close);

        offContainer
            .read(connectivityStatusProvider.notifier)
            .setStatus(ConnectivityStatus.offline);
        await offContainer.read(routinesControllerProvider.notifier).load();
        expect(
          offContainer.read(routinesControllerProvider).status,
          HugoScreenStatus.offline,
        );

        offlineGw.loadOffline = false;
        offContainer
            .read(connectivityStatusProvider.notifier)
            .setStatus(ConnectivityStatus.online);
        await tester.pump();
        await tester.pump();
        expect(
          offContainer.read(routinesControllerProvider).status,
          HugoScreenStatus.ready,
        );
        expect(
          offContainer
              .read(routinesControllerProvider)
              .routines
              .map((r) => r.id),
          contains('rtn_reloaded'),
        );
      },
    );
  });
}
