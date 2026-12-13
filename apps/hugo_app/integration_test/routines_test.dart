import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/app.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/router.dart';
import 'package:hugo_app/features/routines/controller.dart';
import 'package:material_ui/material_ui.dart';

class _SeededRoutinesGateway implements RoutinesGateway {
  final List<Routine> _items = <Routine>[
    Routine(
      id: 'rtn_morning',
      botId: 'bot_atlas',
      name: 'Morning Briefing',
      instruction: 'Compile daily summary',
      enabled: true,
      version: 1,
      workflowMode: RoutineWorkflowModeEnum.dag,
      briefingTemplate: 'morning-executive',
      triggers: <RoutineTrigger>[
        RoutineTrigger(
          id: 'trg_1',
          kind: RoutineTriggerKindEnum.schedule,
          spec: const <String, Object?>{'cron': '0 8 * * 1-5'},
        ),
      ],
      steps: <RoutineStep>[
        RoutineStep(stepKey: 'mail', title: 'Mail', stepOrder: 1),
        RoutineStep(
          stepKey: 'summary',
          title: 'Summary',
          stepOrder: 2,
          dependsOn: const <String>['mail'],
        ),
      ],
    ),
  ];

  final List<Routine> _runs = <Routine>[];

  @override
  Future<List<Bot>> listBots() async => <Bot>[
        Bot(id: 'bot_atlas', name: 'atlas'),
      ];

  @override
  Future<List<Routine>> listRoutines(String botId) async =>
      List<Routine>.unmodifiable(_items);

  @override
  Future<Routine> getRoutine(String routineId) async =>
      _items.firstWhere((r) => r.id == routineId);

  @override
  Future<Routine> createRoutine(
    String botId,
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) async {
    final created = Routine(
      id: 'rtn_created',
      botId: botId,
      name: (body['name'] as String?) ?? 'Created',
      enabled: true,
      version: 1,
    );
    _items.insert(0, created);
    return created;
  }

  @override
  Future<Routine> updateRoutine(
    String routineId,
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) async {
    final idx = _items.indexWhere((r) => r.id == routineId);
    _items[idx] = _items[idx].copyWith(
      enabled: (body['enabled'] as bool?) ?? _items[idx].enabled,
    );
    return _items[idx];
  }

  @override
  Future<void> deleteRoutine(String routineId, {String? idempotencyKey}) async {}

  @override
  Future<Routine> runRoutineNow(
    String routineId, {
    Map<String, Object?> body = const <String, Object?>{},
    String? idempotencyKey,
  }) async {
    final fire = Routine(
      id: 'run_int_1',
      fireId: 'fire_int_1',
      routineId: routineId,
      status: 'running',
    );
    _runs.insert(0, fire);
    return fire;
  }

  @override
  Future<List<Routine>> listRoutineRuns(String routineId) async =>
      List<Routine>.unmodifiable(_runs);

  @override
  Future<RoutineRunStepsPage> listRoutineRunSteps(
    String routineId,
    String fireId,
  ) async =>
      RoutineRunStepsPage(
        fireId: fireId,
        routineId: routineId,
        workflowMode: RoutineRunStepsPageWorkflowModeEnum.dag,
        items: const <RoutineStepRun>[],
      );

  @override
  Future<RoutineWebhookView> getRoutineWebhook(String routineId) async =>
      RoutineWebhookView(
        endpoint: WebhookEndpoint(id: 'wh_1'),
        url: 'https://hugo.localtest.me/api/v1/hooks/wh_1',
      );

  @override
  Future<RoutineWebhookView> rotateRoutineWebhook(
    String routineId, {
    String? idempotencyKey,
  }) async =>
      RoutineWebhookView(
        endpoint: WebhookEndpoint(id: 'wh_1'),
        url: 'https://hugo.localtest.me/api/v1/hooks/wh_1',
        oneTimeSecret: 'whsec_int_once',
      );
}

void main() {
  testWidgets(
    'FL-ROUTINES integration AC1: signed-in owner@acme.test routes to /routines and runs DAG routine',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(1280, 960));
      addTearDown(() => tester.binding.setSurfaceSize(null));

      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            initialRouteLocationProvider.overrideWithValue(HugoRoutes.routines),
            authStateProvider.overrideWith(() => _SignedInAuthController()),
            shellPermissionsProvider.overrideWith(
              (ref) async => ShellPermissions.fromPairs(
                const <PermissionRequirement>[
                  PermissionRequirement('routine', 'read'),
                  PermissionRequirement('routine', 'write'),
                ],
              ),
            ),
            routinesGatewayProvider.overrideWithValue(_SeededRoutinesGateway()),
          ],
          child: const HugoApp(),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('routines-page')), findsOneWidget);
      expect(find.byKey(const Key('routine-run-now')), findsOneWidget);

      await tester.tap(find.byKey(const Key('routine-run-now')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('routine-run-fire_int_1')), findsOneWidget);
    },
  );
}

class _SignedInAuthController extends AuthStateController {
  @override
  AuthState build() => const AuthState.signedIn(
        accountId: 'acme',
        userId: 'usr_owner',
        displayName: 'owner@acme.test',
      );
}
