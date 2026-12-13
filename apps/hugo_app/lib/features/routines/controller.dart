import 'dart:async';
import 'dart:math';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:meta/meta.dart';

import '../../app/auth_state.dart';
import '../../app/logging.dart';
import '../../app/screen_state.dart';
import '../../data/api_provider.dart';
import '../../data/repos/repo_result.dart';
import '../../platform/build_info.dart';

/// Structured telemetry event name for `FL-ROUTINES`.
const String kRoutinesLogEvent = 'fl.fl_routines';

/// Presentation wrapper around generated [WebhookEndpoint] capturing optional
/// webhook metadata returned by `getRoutineWebhook` / `rotateRoutineWebhook`.
///
/// Reads extended fields (`url`, `secret`, `signature_header`) through the
/// generated [WebhookEndpoint.toJson] map so it compiles cleanly before and
/// after `RTN-WEBHOOK` lands while never hand-writing DTO deserializers.
@immutable
class RoutineWebhookView {
  const RoutineWebhookView({
    required this.endpoint,
    required this.url,
    this.signatureHeader = 'X-Hugo-Signature',
    this.oneTimeSecret,
  });

  final WebhookEndpoint endpoint;
  final String url;
  final String signatureHeader;
  final String? oneTimeSecret;

  String get endpointId => endpoint.id ?? '';
}

/// Parallel execution stage computed from a DAG routine's `steps`.
@immutable
class RoutineDagStage {
  const RoutineDagStage({
    required this.stageIndex,
    required this.steps,
  });

  final int stageIndex;
  final List<RoutineStep> steps;
}

/// Computes the next [count] scheduled UTC fire times for [routine] from its
/// first `schedule` trigger (5-field cron `min hour dom month dow`).
List<DateTime> computeNextFireTimes(
  Routine routine, {
  DateTime? now,
  int count = 3,
}) {
  final triggers = routine.triggers ?? const <RoutineTrigger>[];
  RoutineTrigger? scheduleTrigger;
  for (final trigger in triggers) {
    if (trigger.kind == RoutineTriggerKindEnum.schedule) {
      scheduleTrigger = trigger;
      break;
    }
  }
  final cronExpr = scheduleTrigger?.spec?['cron']?.toString().trim();
  if (cronExpr == null || cronExpr.isEmpty) {
    return const <DateTime>[];
  }

  final parts = cronExpr.split(RegExp(r'\s+'));
  if (parts.length < 5) {
    return const <DateTime>[];
  }

  final minutes = _parseCronField(parts[0], 0, 59);
  final hours = _parseCronField(parts[1], 0, 23);
  final daysOfMonth = _parseCronField(parts[2], 1, 31);
  final months = _parseCronField(parts[3], 1, 12);
  final daysOfWeek = _parseCronDowField(parts[4]);

  if (minutes.isEmpty ||
      hours.isEmpty ||
      daysOfMonth.isEmpty ||
      months.isEmpty ||
      daysOfWeek.isEmpty) {
    return const <DateTime>[];
  }

  final base = (now ?? DateTime.now()).toUtc();
  var cursor = DateTime.utc(
    base.year,
    base.month,
    base.day,
    base.hour,
    base.minute,
  ).add(const Duration(minutes: 1));

  final results = <DateTime>[];
  final domWildcard = parts[2].trim() == '*';
  final dowWildcard = parts[4].trim() == '*';

  // Walk up to 60 days ahead in minute/day jumps so computation stays <1ms.
  final limit = cursor.add(const Duration(days: 60));
  while (results.length < count && cursor.isBefore(limit)) {
    if (!months.contains(cursor.month)) {
      cursor = DateTime.utc(cursor.year, cursor.month + 1, 1, 0, 0);
      continue;
    }
    final domMatches = daysOfMonth.contains(cursor.day);
    final cronDow = cursor.weekday % 7; // Sunday = 0, Monday = 1 .. Saturday = 6
    final dowMatches = daysOfWeek.contains(cronDow);
    final dayMatches = (domWildcard && dowWildcard)
        ? true
        : domWildcard
            ? dowMatches
            : dowWildcard
                ? domMatches
                : (domMatches || dowMatches);
    if (!dayMatches) {
      cursor = DateTime.utc(cursor.year, cursor.month, cursor.day + 1, 0, 0);
      continue;
    }
    if (!hours.contains(cursor.hour)) {
      cursor = DateTime.utc(
        cursor.year,
        cursor.month,
        cursor.day,
        cursor.hour + 1,
        0,
      );
      continue;
    }
    if (!minutes.contains(cursor.minute)) {
      cursor = cursor.add(const Duration(minutes: 1));
      continue;
    }
    results.add(cursor);
    cursor = cursor.add(const Duration(minutes: 1));
  }
  return List<DateTime>.unmodifiable(results);
}

Set<int> _parseCronDowField(String field) {
  final raw = _parseCronField(field, 0, 7);
  final normalized = <int>{};
  for (final val in raw) {
    normalized.add(val == 7 ? 0 : val);
  }
  return normalized;
}

Set<int> _parseCronField(String field, int min, int max) {
  final out = <int>{};
  for (final token in field.split(',')) {
    final trimmed = token.trim();
    if (trimmed.isEmpty) continue;
    final stepSplit = trimmed.split('/');
    final step = stepSplit.length == 2 ? (int.tryParse(stepSplit[1]) ?? 1) : 1;
    if (step <= 0) continue;
    final rangePart = stepSplit[0];
    if (rangePart == '*') {
      for (var v = min; v <= max; v += step) {
        out.add(v);
      }
      continue;
    }
    final bounds = rangePart.split('-');
    if (bounds.length == 2) {
      final start = int.tryParse(bounds[0]);
      final end = int.tryParse(bounds[1]);
      if (start == null || end == null) continue;
      for (var v = start.clamp(min, max); v <= end.clamp(min, max); v += step) {
        out.add(v);
      }
    } else {
      final single = int.tryParse(rangePart);
      if (single != null && single >= min && single <= max) {
        out.add(single);
      }
    }
  }
  return out;
}

/// Groups [steps] into topological parallel execution stages based on
/// `dependsOn`. Any cyclic or unresolved steps are appended in a final stage.
List<RoutineDagStage> computeDagStages(List<RoutineStep> steps) {
  if (steps.isEmpty) return const <RoutineDagStage>[];

  final byKey = <String, RoutineStep>{};
  final orderedKeys = <String>[];
  for (var i = 0; i < steps.length; i++) {
    final key = (steps[i].stepKey != null && steps[i].stepKey!.trim().isNotEmpty)
        ? steps[i].stepKey!.trim()
        : 'step_${i + 1}';
    if (!byKey.containsKey(key)) {
      byKey[key] = steps[i];
      orderedKeys.add(key);
    }
  }

  final remaining = List<String>.from(orderedKeys);
  final completed = <String>{};
  final stages = <RoutineDagStage>[];
  var stageIndex = 1;

  while (remaining.isNotEmpty) {
    final ready = <String>[];
    for (final key in remaining) {
      final deps = byKey[key]?.dependsOn ?? const <String>[];
      final satisfied = deps.every(
        (dep) => !byKey.containsKey(dep) || completed.contains(dep),
      );
      if (satisfied) {
        ready.add(key);
      }
    }
    if (ready.isEmpty) {
      // Break cycle deterministically so preview never infinite-loops.
      stages.add(
        RoutineDagStage(
          stageIndex: stageIndex,
          steps: remaining.map((k) => byKey[k]!).toList(growable: false),
        ),
      );
      break;
    }
    stages.add(
      RoutineDagStage(
        stageIndex: stageIndex,
        steps: ready.map((k) => byKey[k]!).toList(growable: false),
      ),
    );
    completed.addAll(ready);
    remaining.removeWhere(ready.contains);
    stageIndex += 1;
  }

  return List<RoutineDagStage>.unmodifiable(stages);
}

/// Typed feature gateway wrapping generated [BotsApi], [RoutinesApi], and
/// [HooksApi] without raw HTTP or hand-written DTOs.
abstract interface class RoutinesGateway {
  Future<List<Bot>> listBots();
  Future<List<Routine>> listRoutines(String botId);
  Future<Routine> getRoutine(String routineId);
  Future<Routine> createRoutine(
    String botId,
    Map<String, Object?> body, {
    String? idempotencyKey,
  });
  Future<Routine> updateRoutine(
    String routineId,
    Map<String, Object?> body, {
    String? idempotencyKey,
  });
  Future<void> deleteRoutine(String routineId, {String? idempotencyKey});
  Future<Routine> runRoutineNow(
    String routineId, {
    Map<String, Object?> body = const <String, Object?>{},
    String? idempotencyKey,
  });
  Future<List<Routine>> listRoutineRuns(String routineId);
  Future<RoutineRunStepsPage> listRoutineRunSteps(
    String routineId,
    String fireId,
  );
  Future<RoutineWebhookView> getRoutineWebhook(String routineId);
  Future<RoutineWebhookView> rotateRoutineWebhook(
    String routineId, {
    String? idempotencyKey,
  });
}

class ApiRoutinesGateway implements RoutinesGateway {
  ApiRoutinesGateway({
    required HugoApi api,
    required this.endpoint,
  })  : _botsApi = api.getBotsApi(),
        _routinesApi = api.getRoutinesApi(),
        _hooksApi = api.getHooksApi();

  final BotsApi _botsApi;
  final RoutinesApi _routinesApi;
  final HooksApi _hooksApi;
  final HugoEndpoint endpoint;

  @override
  Future<List<Bot>> listBots() async {
    try {
      final resp = await _botsApi.listBots();
      return List<Bot>.unmodifiable(resp.data?.items ?? const <Bot>[]);
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<List<Routine>> listRoutines(String botId) async {
    try {
      final resp = await _routinesApi.listRoutines(botId: botId);
      return List<Routine>.unmodifiable(resp.data?.items ?? const <Routine>[]);
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<Routine> getRoutine(String routineId) async {
    try {
      final resp = await _routinesApi.getRoutine(routineId: routineId);
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<Routine> createRoutine(
    String botId,
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _routinesApi.createRoutine(
        botId: botId,
        requestBody: body,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<Routine> updateRoutine(
    String routineId,
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _routinesApi.updateRoutine(
        routineId: routineId,
        requestBody: body,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<void> deleteRoutine(
    String routineId, {
    String? idempotencyKey,
  }) async {
    try {
      await _routinesApi.deleteRoutine(
        routineId: routineId,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<Routine> runRoutineNow(
    String routineId, {
    Map<String, Object?> body = const <String, Object?>{},
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _routinesApi.runRoutineNow(
        routineId: routineId,
        requestBody: body,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<List<Routine>> listRoutineRuns(String routineId) async {
    try {
      final resp = await _routinesApi.listRoutineRuns(routineId: routineId);
      return List<Routine>.unmodifiable(resp.data?.items ?? const <Routine>[]);
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<RoutineRunStepsPage> listRoutineRunSteps(
    String routineId,
    String fireId,
  ) async {
    try {
      final resp = await _routinesApi.listRoutineRunSteps(
        routineId: routineId,
        fireId: fireId,
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<RoutineWebhookView> getRoutineWebhook(String routineId) async {
    try {
      final resp = await _hooksApi.getRoutineWebhook(routineId: routineId);
      final endpoint = resp.data ?? WebhookEndpoint(routineId: routineId);
      return _toWebhookView(endpoint, resp);
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<RoutineWebhookView> rotateRoutineWebhook(
    String routineId, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _hooksApi.rotateRoutineWebhook(
        routineId: routineId,
        requestBody: const <String, Object?>{},
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      final endpoint = resp.data ?? WebhookEndpoint(routineId: routineId);
      return _toWebhookView(endpoint, resp, rotated: true);
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  RoutineWebhookView _toWebhookView(
    WebhookEndpoint endpoint,
    Response<WebhookEndpoint> resp, {
    bool rotated = false,
  }) {
    final json = endpoint.toJson();
    final endpointId = endpoint.id ?? '';
    final rawUrl = json['url']?.toString();
    final resolvedUrl = (rawUrl != null && rawUrl.isNotEmpty)
        ? rawUrl
        : '${this.endpoint.baseUri.origin}/api/v1/hooks/$endpointId';
    final sigHeader =
        json['signature_header']?.toString() ?? 'X-Hugo-Signature';
    final rawSecret = json['secret']?.toString() ??
        resp.headers.value('x-hugo-webhook-secret') ??
        resp.extra['webhook_secret']?.toString();
    return RoutineWebhookView(
      endpoint: endpoint,
      url: resolvedUrl,
      signatureHeader: sigHeader,
      oneTimeSecret: rotated ? rawSecret : null,
    );
  }
}

final routinesGatewayProvider = Provider<RoutinesGateway>(
  (ref) => ApiRoutinesGateway(
    api: ref.watch(hugoApiProvider),
    endpoint: ref.watch(hugoEndpointProvider),
  ),
);

/// Immutable view state for `S11` Routines (`FL-ROUTINES`).
@immutable
class RoutinesState {
  const RoutinesState({
    this.status = HugoScreenStatus.loading,
    this.bots = const <Bot>[],
    this.selectedBotId = '',
    this.routines = const <Routine>[],
    this.selectedRoutineId,
    this.runsByRoutineId = const <String, List<Routine>>{},
    this.stepRunsByFireId = const <String, RoutineRunStepsPage>{},
    this.selectedFireId,
    this.webhooksByRoutineId = const <String, RoutineWebhookView>{},
    this.oneTimeSecret,
    this.oneTimeSecretRoutineId,
    this.editorOpen = false,
    this.editingRoutineId,
    this.draftName = '',
    this.draftInstruction = '',
    this.draftTriggers = const <RoutineTrigger>[],
    this.draftWorkflowMode = RoutineWorkflowModeEnum.single,
    this.draftSteps = const <RoutineStep>[],
    this.draftBriefingTemplate = '',
    this.dagPreviewOpen = false,
    this.briefingOpen = false,
    this.busyAction,
    this.feedbackMessage,
    this.errorMessage,
  });

  final HugoScreenStatus status;
  final List<Bot> bots;
  final String selectedBotId;
  final List<Routine> routines;
  final String? selectedRoutineId;
  final Map<String, List<Routine>> runsByRoutineId;
  final Map<String, RoutineRunStepsPage> stepRunsByFireId;
  final String? selectedFireId;
  final Map<String, RoutineWebhookView> webhooksByRoutineId;
  final String? oneTimeSecret;
  final String? oneTimeSecretRoutineId;
  final bool editorOpen;
  final String? editingRoutineId;
  final String draftName;
  final String draftInstruction;
  final List<RoutineTrigger> draftTriggers;
  final RoutineWorkflowModeEnum draftWorkflowMode;
  final List<RoutineStep> draftSteps;
  final String draftBriefingTemplate;
  final bool dagPreviewOpen;
  final bool briefingOpen;
  final String? busyAction;
  final String? feedbackMessage;
  final String? errorMessage;

  bool get isBusy => busyAction != null;

  Routine? get selectedRoutine {
    final id = selectedRoutineId;
    if (id == null || id.isEmpty) {
      return routines.isNotEmpty ? routines.first : null;
    }
    for (final routine in routines) {
      if (routine.id == id) return routine;
    }
    return routines.isNotEmpty ? routines.first : null;
  }

  List<Routine> get selectedRuns {
    final id = selectedRoutine?.id;
    if (id == null) return const <Routine>[];
    return runsByRoutineId[id] ?? const <Routine>[];
  }

  RoutineWebhookView? get selectedWebhook {
    final id = selectedRoutine?.id;
    if (id == null) return null;
    return webhooksByRoutineId[id];
  }

  RoutineRunStepsPage? get selectedStepRuns {
    final fireId = selectedFireId;
    if (fireId != null && stepRunsByFireId.containsKey(fireId)) {
      return stepRunsByFireId[fireId];
    }
    for (final run in selectedRuns) {
      final fid = run.fireId;
      if (fid != null && stepRunsByFireId.containsKey(fid)) {
        return stepRunsByFireId[fid];
      }
    }
    return null;
  }

  RoutinesState copyWith({
    HugoScreenStatus? status,
    List<Bot>? bots,
    String? selectedBotId,
    List<Routine>? routines,
    String? selectedRoutineId,
    bool clearSelectedRoutine = false,
    Map<String, List<Routine>>? runsByRoutineId,
    Map<String, RoutineRunStepsPage>? stepRunsByFireId,
    String? selectedFireId,
    bool clearSelectedFire = false,
    Map<String, RoutineWebhookView>? webhooksByRoutineId,
    String? oneTimeSecret,
    String? oneTimeSecretRoutineId,
    bool clearOneTimeSecret = false,
    bool? editorOpen,
    String? editingRoutineId,
    bool clearEditingRoutine = false,
    String? draftName,
    String? draftInstruction,
    List<RoutineTrigger>? draftTriggers,
    RoutineWorkflowModeEnum? draftWorkflowMode,
    List<RoutineStep>? draftSteps,
    String? draftBriefingTemplate,
    bool? dagPreviewOpen,
    bool? briefingOpen,
    String? busyAction,
    bool clearBusy = false,
    String? feedbackMessage,
    bool clearFeedback = false,
    String? errorMessage,
    bool clearError = false,
  }) {
    return RoutinesState(
      status: status ?? this.status,
      bots: bots ?? this.bots,
      selectedBotId: selectedBotId ?? this.selectedBotId,
      routines: routines ?? this.routines,
      selectedRoutineId: clearSelectedRoutine
          ? null
          : (selectedRoutineId ?? this.selectedRoutineId),
      runsByRoutineId: runsByRoutineId ?? this.runsByRoutineId,
      stepRunsByFireId: stepRunsByFireId ?? this.stepRunsByFireId,
      selectedFireId:
          clearSelectedFire ? null : (selectedFireId ?? this.selectedFireId),
      webhooksByRoutineId: webhooksByRoutineId ?? this.webhooksByRoutineId,
      oneTimeSecret: clearOneTimeSecret
          ? null
          : (oneTimeSecret ?? this.oneTimeSecret),
      oneTimeSecretRoutineId: clearOneTimeSecret
          ? null
          : (oneTimeSecretRoutineId ?? this.oneTimeSecretRoutineId),
      editorOpen: editorOpen ?? this.editorOpen,
      editingRoutineId: clearEditingRoutine
          ? null
          : (editingRoutineId ?? this.editingRoutineId),
      draftName: draftName ?? this.draftName,
      draftInstruction: draftInstruction ?? this.draftInstruction,
      draftTriggers: draftTriggers ?? this.draftTriggers,
      draftWorkflowMode: draftWorkflowMode ?? this.draftWorkflowMode,
      draftSteps: draftSteps ?? this.draftSteps,
      draftBriefingTemplate:
          draftBriefingTemplate ?? this.draftBriefingTemplate,
      dagPreviewOpen: dagPreviewOpen ?? this.dagPreviewOpen,
      briefingOpen: briefingOpen ?? this.briefingOpen,
      busyAction: clearBusy ? null : (busyAction ?? this.busyAction),
      feedbackMessage: clearFeedback
          ? null
          : (feedbackMessage ?? this.feedbackMessage),
      errorMessage:
          clearError ? null : (errorMessage ?? this.errorMessage),
    );
  }
}

/// Riverpod controller backing `S11` Routines (`FL-ROUTINES`).
class RoutinesController extends Notifier<RoutinesState> {
  final Random _random = Random.secure();

  @override
  RoutinesState build() {
    ref.listen<ConnectivityStatus>(
      connectivityStatusProvider,
      (ConnectivityStatus? prev, ConnectivityStatus next) {
        if (!ref.mounted) return;
        if (next == ConnectivityStatus.offline &&
            state.status == HugoScreenStatus.ready) {
          state = state.copyWith(status: HugoScreenStatus.offline);
        } else if (next == ConnectivityStatus.online &&
            state.status == HugoScreenStatus.offline) {
          state = state.copyWith(
            status: state.routines.isEmpty
                ? HugoScreenStatus.empty
                : HugoScreenStatus.ready,
          );
        }
      },
    );

    Future<void>.microtask(() {
      if (ref.mounted) {
        unawaited(load());
      }
    });
    return const RoutinesState(status: HugoScreenStatus.loading);
  }

  Future<void> load({String? botId}) async {
    state = state.copyWith(
      status: HugoScreenStatus.loading,
      clearError: true,
    );
    final gateway = ref.read(routinesGatewayProvider);
    final connectivity = ref.read(connectivityStatusProvider);

    try {
      final bots = await gateway.listBots();
      if (!ref.mounted) return;
      final resolvedBotId = (botId != null && botId.isNotEmpty)
          ? botId
          : (state.selectedBotId.isNotEmpty
              ? state.selectedBotId
              : (bots.isNotEmpty ? (bots.first.id ?? '') : ''));

      if (resolvedBotId.isEmpty) {
        state = state.copyWith(
          status: connectivity == ConnectivityStatus.offline
              ? HugoScreenStatus.offline
              : HugoScreenStatus.empty,
          bots: bots,
          routines: const <Routine>[],
          clearSelectedRoutine: true,
        );
        _log('routines_loaded_empty', msg: 'no bots available for routines');
        return;
      }

      final routines = await gateway.listRoutines(resolvedBotId);
      if (!ref.mounted) return;

      final selectedId = routines.isNotEmpty
          ? (routines.any((r) => r.id == state.selectedRoutineId)
              ? state.selectedRoutineId
              : routines.first.id)
          : null;

      final nextStatus = connectivity == ConnectivityStatus.offline
          ? HugoScreenStatus.offline
          : (routines.isEmpty
              ? HugoScreenStatus.empty
              : HugoScreenStatus.ready);

      state = state.copyWith(
        status: nextStatus,
        bots: bots,
        selectedBotId: resolvedBotId,
        routines: routines,
        selectedRoutineId: selectedId,
        clearSelectedRoutine: selectedId == null,
      );

      _log(
        'routines_loaded',
        msg: 'routines loaded for bot',
        botId: resolvedBotId,
      );

      if (selectedId != null && selectedId.isNotEmpty) {
        await _loadRoutineDetails(selectedId);
      }
    } catch (err) {
      if (!ref.mounted) return;
      final offline = isNetworkOfflineError(err) ||
          ref.read(connectivityStatusProvider) == ConnectivityStatus.offline;
      state = state.copyWith(
        status: offline ? HugoScreenStatus.offline : HugoScreenStatus.error,
        errorMessage: _formatError(err),
      );
      _log(
        offline ? 'routines_load_offline' : 'routines_load_error',
        level: 'warn',
        msg: 'failed to load routines',
        botId: state.selectedBotId,
      );
    }
  }

  Future<void> selectBot(String botId) async {
    if (botId.isEmpty || botId == state.selectedBotId) return;
    state = state.copyWith(
      selectedBotId: botId,
      clearOneTimeSecret: true,
      briefingOpen: false,
    );
    await load(botId: botId);
  }

  Future<void> selectRoutine(String routineId) async {
    if (routineId.isEmpty) return;
    final clearSecret = state.oneTimeSecretRoutineId != routineId;
    state = state.copyWith(
      selectedRoutineId: routineId,
      clearOneTimeSecret: clearSecret,
      briefingOpen: false,
      clearError: true,
    );
    await _loadRoutineDetails(routineId);
  }

  Future<void> _loadRoutineDetails(String routineId) async {
    final gateway = ref.read(routinesGatewayProvider);
    try {
      final runs = await gateway.listRoutineRuns(routineId);
      if (!ref.mounted) return;
      final nextRuns = Map<String, List<Routine>>.from(state.runsByRoutineId)
        ..[routineId] = runs;

      String? firstFireId;
      for (final run in runs) {
        if (run.fireId != null && run.fireId!.isNotEmpty) {
          firstFireId = run.fireId;
          break;
        }
      }

      state = state.copyWith(
        runsByRoutineId: nextRuns,
        selectedFireId: firstFireId,
        clearSelectedFire: firstFireId == null,
      );

      final routine = state.routines.cast<Routine?>().firstWhere(
            (r) => r?.id == routineId,
            orElse: () => null,
          );
      final hasWebhookTrigger = routine?.triggers?.any(
            (t) => t.kind == RoutineTriggerKindEnum.webhook,
          ) ??
          false;
      if (hasWebhookTrigger) {
        try {
          final webhook = await gateway.getRoutineWebhook(routineId);
          if (!ref.mounted) return;
          final nextHooks =
              Map<String, RoutineWebhookView>.from(state.webhooksByRoutineId)
                ..[routineId] = webhook;
          state = state.copyWith(webhooksByRoutineId: nextHooks);
        } catch (_) {
          // Webhook endpoint may not exist yet for newly created routines.
        }
      }

      if (firstFireId != null &&
          routine?.workflowMode == RoutineWorkflowModeEnum.dag) {
        await loadStepRuns(routineId, firstFireId);
      }
    } catch (_) {
      // Preserve routine list when run history fetch encounters a transient issue.
    }
  }

  Future<void> loadStepRuns(String routineId, String fireId) async {
    final gateway = ref.read(routinesGatewayProvider);
    try {
      final page = await gateway.listRoutineRunSteps(routineId, fireId);
      if (!ref.mounted) return;
      final nextSteps =
          Map<String, RoutineRunStepsPage>.from(state.stepRunsByFireId)
            ..[fireId] = page;
      state = state.copyWith(
        stepRunsByFireId: nextSteps,
        selectedFireId: fireId,
      );
    } catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(errorMessage: _formatError(err));
    }
  }

  void openNewEditor() {
    state = state.copyWith(
      editorOpen: true,
      clearEditingRoutine: true,
      draftName: '',
      draftInstruction: '',
      draftTriggers: <RoutineTrigger>[
        RoutineTrigger(
          kind: RoutineTriggerKindEnum.schedule,
          spec: const <String, Object?>{
            'cron': '0 9 * * 1-5',
            'tz': 'America/New_York',
          },
        ),
      ],
      draftWorkflowMode: RoutineWorkflowModeEnum.single,
      draftSteps: const <RoutineStep>[],
      draftBriefingTemplate: '',
      dagPreviewOpen: false,
      clearError: true,
      clearFeedback: true,
    );
    _log('routine_editor_opened', msg: 'opened new routine editor');
  }

  void openEditEditor(Routine routine) {
    state = state.copyWith(
      editorOpen: true,
      editingRoutineId: routine.id,
      draftName: routine.name ?? '',
      draftInstruction: routine.instruction ?? '',
      draftTriggers: List<RoutineTrigger>.from(
        routine.triggers ?? const <RoutineTrigger>[],
      ),
      draftWorkflowMode:
          routine.workflowMode ?? RoutineWorkflowModeEnum.single,
      draftSteps: List<RoutineStep>.from(
        routine.steps ?? const <RoutineStep>[],
      ),
      draftBriefingTemplate: routine.briefingTemplate ?? '',
      dagPreviewOpen: false,
      clearError: true,
      clearFeedback: true,
    );
  }

  void closeEditor() {
    state = state.copyWith(
      editorOpen: false,
      dagPreviewOpen: false,
      clearEditingRoutine: true,
    );
  }

  void setDraftName(String value) {
    state = state.copyWith(draftName: value);
  }

  void setDraftInstruction(String value) {
    state = state.copyWith(draftInstruction: value);
  }

  void setDraftBriefingTemplate(String value) {
    state = state.copyWith(draftBriefingTemplate: value);
  }

  void addTriggerRow({
    RoutineTriggerKindEnum kind = RoutineTriggerKindEnum.schedule,
    String cron = '0 9 * * 1-5',
    String timezone = 'America/New_York',
  }) {
    final spec = kind == RoutineTriggerKindEnum.schedule
        ? <String, Object?>{'cron': cron, 'tz': timezone}
        : kind == RoutineTriggerKindEnum.webhook
            ? const <String, Object?>{'header': 'X-Hugo-Signature'}
            : const <String, Object?>{};
    final updated = List<RoutineTrigger>.from(state.draftTriggers)
      ..add(RoutineTrigger(kind: kind, spec: spec));
    state = state.copyWith(draftTriggers: updated);
    _log('routine_trigger_added', msg: 'added routine trigger row');
  }

  void updateTriggerKind(int index, RoutineTriggerKindEnum kind) {
    if (index < 0 || index >= state.draftTriggers.length) return;
    final updated = List<RoutineTrigger>.from(state.draftTriggers);
    final spec = kind == RoutineTriggerKindEnum.schedule
        ? const <String, Object?>{
            'cron': '0 9 * * 1-5',
            'tz': 'America/New_York',
          }
        : kind == RoutineTriggerKindEnum.webhook
            ? const <String, Object?>{'header': 'X-Hugo-Signature'}
            : const <String, Object?>{};
    updated[index] = updated[index].copyWith(kind: kind, spec: spec);
    state = state.copyWith(draftTriggers: updated);
  }

  void updateTriggerCron(int index, String cron) {
    if (index < 0 || index >= state.draftTriggers.length) return;
    final updated = List<RoutineTrigger>.from(state.draftTriggers);
    final spec = Map<String, Object?>.from(
      updated[index].spec ?? const <String, Object?>{},
    )..['cron'] = cron;
    updated[index] = updated[index].copyWith(spec: spec);
    state = state.copyWith(draftTriggers: updated);
  }

  void removeTriggerRow(int index) {
    if (index < 0 || index >= state.draftTriggers.length) return;
    final updated = List<RoutineTrigger>.from(state.draftTriggers)
      ..removeAt(index);
    state = state.copyWith(draftTriggers: updated);
  }

  void setWorkflowMode(RoutineWorkflowModeEnum mode) {
    final steps = (mode == RoutineWorkflowModeEnum.dag &&
            state.draftSteps.isEmpty)
        ? <RoutineStep>[
            RoutineStep(
              stepKey: 'step_1',
              title: 'Gather inputs',
              stepOrder: 1,
              dependsOn: const <String>[],
              onFailure: RoutineStepOnFailureEnum.continue_,
            ),
          ]
        : state.draftSteps;
    state = state.copyWith(
      draftWorkflowMode: mode,
      draftSteps: steps,
    );
    _log(
      'routine_workflow_mode_changed',
      msg: 'switched routine workflow mode',
    );
  }

  void addDagStep({String? title, List<String> dependsOn = const <String>[]}) {
    final nextNum = state.draftSteps.length + 1;
    final key = 'step_$nextNum';
    final updated = List<RoutineStep>.from(state.draftSteps)
      ..add(
        RoutineStep(
          stepKey: key,
          title: (title != null && title.trim().isNotEmpty)
              ? title.trim()
              : 'Step $nextNum',
          stepOrder: nextNum,
          dependsOn: List<String>.unmodifiable(dependsOn),
          onFailure: RoutineStepOnFailureEnum.continue_,
        ),
      );
    state = state.copyWith(
      draftWorkflowMode: RoutineWorkflowModeEnum.dag,
      draftSteps: updated,
    );
    _log('routine_dag_step_added', msg: 'added DAG step to draft routine');
  }

  void setStepDependencies(String stepKey, List<String> dependsOn) {
    final updated = state.draftSteps.map((step) {
      if (step.stepKey != stepKey) return step;
      return step.copyWith(
        dependsOn: List<String>.unmodifiable(
          dependsOn.where((d) => d != stepKey && d.trim().isNotEmpty),
        ),
      );
    }).toList(growable: false);
    state = state.copyWith(draftSteps: updated);
    _log(
      'routine_dag_dependencies_updated',
      msg: 'updated DAG step dependencies',
    );
  }

  void updateStepTitle(String stepKey, String title) {
    final updated = state.draftSteps.map((step) {
      if (step.stepKey != stepKey) return step;
      return step.copyWith(title: title);
    }).toList(growable: false);
    state = state.copyWith(draftSteps: updated);
  }

  void toggleDagPreview() {
    state = state.copyWith(dagPreviewOpen: !state.dagPreviewOpen);
  }

  Future<void> openConsolidatedBriefing() async {
    final routine = state.selectedRoutine;
    if (routine == null || routine.id == null) return;
    state = state.copyWith(briefingOpen: true, clearError: true);

    String? fireId = state.selectedFireId;
    if (fireId == null || fireId.isEmpty) {
      for (final run in state.selectedRuns) {
        if (run.fireId != null && run.fireId!.isNotEmpty) {
          fireId = run.fireId;
          break;
        }
      }
    }
    if (fireId != null &&
        fireId.isNotEmpty &&
        !state.stepRunsByFireId.containsKey(fireId)) {
      await loadStepRuns(routine.id!, fireId);
    }
    _log(
      'routine_briefing_opened',
      msg: 'opened consolidated DAG briefing',
      botId: routine.botId ?? state.selectedBotId,
    );
  }

  void closeBriefing() {
    state = state.copyWith(briefingOpen: false);
  }

  Future<void> saveDraft() async {
    if (state.isBusy) return;
    final name = state.draftName.trim();
    if (name.isEmpty) {
      state = state.copyWith(errorMessage: 'Routine name is required.');
      return;
    }
    final botId = state.selectedBotId.isNotEmpty
        ? state.selectedBotId
        : (state.bots.isNotEmpty ? (state.bots.first.id ?? '') : '');
    if (botId.isEmpty) {
      state = state.copyWith(errorMessage: 'Select a bot before saving.');
      return;
    }

    state = state.copyWith(
      busyAction: 'save',
      clearError: true,
      clearFeedback: true,
    );

    final body = <String, Object?>{
      'name': name,
      'instruction': state.draftInstruction.trim(),
      'enabled': true,
      'workflow_mode': state.draftWorkflowMode.value,
      'triggers': state.draftTriggers.map((t) => t.toJson()).toList(),
      if (state.draftWorkflowMode == RoutineWorkflowModeEnum.dag) ...<String, Object?>{
        'steps': state.draftSteps.map((s) => s.toJson()).toList(),
        if (state.draftBriefingTemplate.trim().isNotEmpty)
          'briefing_template': state.draftBriefingTemplate.trim(),
      },
    };

    try {
      final gateway = ref.read(routinesGatewayProvider);
      final Routine saved;
      if (state.editingRoutineId != null &&
          state.editingRoutineId!.isNotEmpty) {
        saved = await gateway.updateRoutine(
          state.editingRoutineId!,
          body,
          idempotencyKey: resolveIdempotencyKey(null),
        );
      } else {
        saved = await gateway.createRoutine(
          botId,
          body,
          idempotencyKey: resolveIdempotencyKey(null),
        );
      }
      if (!ref.mounted) return;

      final updatedList = <Routine>[];
      var replaced = false;
      for (final existing in state.routines) {
        if (existing.id == saved.id) {
          updatedList.add(saved);
          replaced = true;
        } else {
          updatedList.add(existing);
        }
      }
      if (!replaced) {
        updatedList.insert(0, saved);
      }

      state = state.copyWith(
        status: HugoScreenStatus.ready,
        routines: List<Routine>.unmodifiable(updatedList),
        selectedRoutineId: saved.id,
        editorOpen: false,
        dagPreviewOpen: false,
        clearEditingRoutine: true,
        clearBusy: true,
        feedbackMessage: 'Routine "${saved.name ?? name}" saved.',
      );
      _log(
        'routine_saved',
        msg: 'routine saved',
        botId: botId,
      );
    } catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        clearBusy: true,
        errorMessage: _formatError(err),
      );
      _log(
        'routine_save_failed',
        level: 'warn',
        msg: 'failed to save routine',
        botId: botId,
      );
    }
  }

  Future<void> togglePause(Routine routine) async {
    if (state.isBusy || routine.id == null) return;
    final nextEnabled = !(routine.enabled ?? true);
    state = state.copyWith(
      busyAction: 'pause:${routine.id}',
      clearError: true,
      clearFeedback: true,
    );
    try {
      final gateway = ref.read(routinesGatewayProvider);
      final updated = await gateway.updateRoutine(
        routine.id!,
        <String, Object?>{
          'enabled': nextEnabled,
          if (routine.version != null) 'version': routine.version,
        },
        idempotencyKey: resolveIdempotencyKey(null),
      );
      if (!ref.mounted) return;
      final nextList = state.routines
          .map((r) => r.id == updated.id ? updated : r)
          .toList(growable: false);
      state = state.copyWith(
        routines: nextList,
        clearBusy: true,
        feedbackMessage: nextEnabled
            ? 'Routine resumed (Active).'
            : 'Routine paused (Paused).',
      );
      _log(
        nextEnabled ? 'routine_resumed' : 'routine_paused',
        msg: nextEnabled ? 'routine resumed' : 'routine paused',
        botId: routine.botId ?? state.selectedBotId,
      );
    } catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        clearBusy: true,
        errorMessage: _formatError(err),
      );
      _log(
        'routine_pause_failed',
        level: 'warn',
        msg: 'failed to toggle routine pause',
        botId: routine.botId ?? state.selectedBotId,
      );
    }
  }

  Future<void> runNow(Routine routine) async {
    if (state.isBusy || routine.id == null) return;
    state = state.copyWith(
      busyAction: 'run:${routine.id}',
      clearError: true,
      clearFeedback: true,
    );
    try {
      final gateway = ref.read(routinesGatewayProvider);
      final fired = await gateway.runRoutineNow(
        routine.id!,
        idempotencyKey: resolveIdempotencyKey(null),
      );
      if (!ref.mounted) return;
      final currentRuns = List<Routine>.from(
        state.runsByRoutineId[routine.id!] ?? const <Routine>[],
      );
      currentRuns.insert(0, fired);
      final nextRuns = Map<String, List<Routine>>.from(state.runsByRoutineId)
        ..[routine.id!] = List<Routine>.unmodifiable(currentRuns);

      state = state.copyWith(
        runsByRoutineId: nextRuns,
        selectedFireId: fired.fireId ?? state.selectedFireId,
        clearBusy: true,
        feedbackMessage: fired.queued == true
            ? 'Run queued for offline bot.'
            : 'Run started.',
      );
      _log(
        'routine_run_now',
        msg: 'routine triggered manually',
        botId: routine.botId ?? state.selectedBotId,
        runId: fired.runId ?? '',
      );
    } catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        clearBusy: true,
        errorMessage: _formatError(err),
      );
      _log(
        'routine_run_now_failed',
        level: 'warn',
        msg: 'failed to trigger routine manually',
        botId: routine.botId ?? state.selectedBotId,
      );
    }
  }

  Future<void> rotateWebhook(Routine routine) async {
    if (state.isBusy || routine.id == null) return;
    state = state.copyWith(
      busyAction: 'webhook:${routine.id}',
      clearError: true,
      clearFeedback: true,
      clearOneTimeSecret: true,
    );
    try {
      final gateway = ref.read(routinesGatewayProvider);
      final rotated = await gateway.rotateRoutineWebhook(
        routine.id!,
        idempotencyKey: resolveIdempotencyKey(null),
      );
      if (!ref.mounted) return;
      final nextHooks =
          Map<String, RoutineWebhookView>.from(state.webhooksByRoutineId)
            ..[routine.id!] = rotated;

      state = state.copyWith(
        webhooksByRoutineId: nextHooks,
        oneTimeSecret: rotated.oneTimeSecret ?? 'Secret rotated (shown once)',
        oneTimeSecretRoutineId: routine.id,
        clearBusy: true,
        feedbackMessage:
            'Webhook secret rotated. Copy it now — it will not be shown again.',
      );
      // Never log the rotated secret value.
      _log(
        'routine_webhook_rotated',
        msg: 'routine webhook secret rotated',
        botId: routine.botId ?? state.selectedBotId,
      );
    } catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        clearBusy: true,
        errorMessage: _formatError(err),
      );
      _log(
        'routine_webhook_rotate_failed',
        level: 'warn',
        msg: 'failed to rotate routine webhook secret',
        botId: routine.botId ?? state.selectedBotId,
      );
    }
  }

  void dismissOneTimeSecret() {
    state = state.copyWith(clearOneTimeSecret: true);
  }

  void _log(
    String outcome, {
    required String msg,
    String level = 'info',
    String botId = '',
    String runId = '',
  }) {
    final buildInfo = ref.read(buildInfoProvider);
    final auth = ref.read(authStateProvider);
    ref.read(hugoShellLoggerProvider).emit(
          HugoShellLogRecord(
            ts: DateTime.now().toUtc(),
            level: level,
            msg: msg,
            event: kRoutinesLogEvent,
            service: HugoShellLogRecord.serviceName,
            version: buildInfo.version,
            commit: buildInfo.commit,
            traceId: _hexId(16),
            spanId: _hexId(8),
            accountId: auth.accountId,
            botId: botId,
            runId: runId,
            outcome: outcome,
          ),
        );
  }

  String _hexId(int byteLength) {
    final buffer = StringBuffer();
    for (var i = 0; i < byteLength; i++) {
      buffer.write(_random.nextInt(256).toRadixString(16).padLeft(2, '0'));
    }
    return buffer.toString();
  }

  String _formatError(Object err) {
    if (err is HugoApiException) return err.message;
    return err.toString();
  }
}

final routinesControllerProvider =
    NotifierProvider.autoDispose<RoutinesController, RoutinesState>(
  RoutinesController.new,
);
