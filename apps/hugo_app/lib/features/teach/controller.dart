import 'dart:async';
import 'dart:math';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/events.gen.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_chat/hugo_chat.dart';
import 'package:meta/meta.dart';

import '../../app/auth_state.dart';
import '../../app/logging.dart';
import '../../app/screen_state.dart';
import '../../data/data.dart';
import '../../platform/build_info.dart';

/// Lifecycle phase for S09 Teach a Task (`/bots/:botId/teach`).
enum TeachPhase {
  idle,
  recording,
  compiling,
  drafted,
  saved,
  expired,
}

/// Controls whether the 1-second recording elapsed timer runs (always
/// cancelled on stop and dispose).
final teachTimerEnabledProvider = Provider<bool>((Ref ref) => true);

/// Immutable state for S09 Teach a Task (`/bots/:botId/teach`).
@immutable
class TeachState {
  const TeachState({
    required this.status,
    required this.botId,
    this.botName,
    this.phase = TeachPhase.idle,
    this.session,
    this.elapsedSeconds = 0,
    this.maxDurationSeconds = 600,
    this.protectedInputActive = false,
    this.recordedEvents = const <Map<String, Object?>>[],
    this.protectedKeystrokesSuppressed = 0,
    this.busy = false,
    this.testRunStarted = false,
    this.testResult,
    this.statusNotice,
    this.actionError,
    this.isOffline = false,
    this.offlineBanner,
    this.errorMessage,
  });

  const TeachState.loading(String botId)
      : this(status: HugoScreenStatus.loading, botId: botId);

  final HugoScreenStatus status;
  final String botId;
  final String? botName;
  final TeachPhase phase;
  final TeachSession? session;
  final int elapsedSeconds;
  final int maxDurationSeconds;
  final bool protectedInputActive;
  final List<Map<String, Object?>> recordedEvents;
  final int protectedKeystrokesSuppressed;
  final bool busy;
  final bool testRunStarted;
  final SkillTestResponse? testResult;
  final String? statusNotice;
  final String? actionError;
  final bool isOffline;
  final String? offlineBanner;
  final String? errorMessage;

  TeachDraft? get draft => session?.draft;

  /// True once `saveTeachDraft` returned a server-assigned `skill_id` (present
  /// even on HTTP 202 queued offline saves).
  bool get hasSavedSkillId =>
      session?.skillId != null && session!.skillId!.trim().isNotEmpty;

  /// True when the save completed via HTTP 202 offline queue (`queued: true`).
  bool get saveQueued => session?.queued ?? false;

  /// Formats `elapsed / max` as `MM:SS / MM:SS` (hard 10-minute cap per F6).
  String get formattedTimer {
    String fmt(int secs) {
      final m = (secs ~/ 60).toString().padLeft(2, '0');
      final s = (secs % 60).toString().padLeft(2, '0');
      return '$m:$s';
    }

    return '${fmt(elapsedSeconds)} / ${fmt(maxDurationSeconds)}';
  }

  HugoDraftSkillData? toDraftSkillCardData() {
    final currentDraft = draft;
    if (currentDraft == null) return null;
    final steps = _extractSteps(currentDraft);
    return HugoDraftSkillData(
      id: session?.skillId ?? 'teach-draft',
      name: currentDraft.name ?? 'taught-skill',
      whenToUse: currentDraft.description ??
          session?.goal ??
          'Replay the recorded workflow.',
      steps: steps,
    );
  }

  static List<String> _extractSteps(TeachDraft draft) {
    final steps = <String>[];
    final md = draft.skillMd ?? '';
    for (final line in md.split('\n')) {
      final trimmed = line.trim();
      if (RegExp(r'^\d+\.\s+').hasMatch(trimmed)) {
        steps.add(trimmed.replaceFirst(RegExp(r'^\d+\.\s+'), ''));
      }
    }
    if (steps.isNotEmpty) return steps;
    final count = draft.stepsCount ?? 0;
    if (count > 0) {
      return List<String>.generate(count, (int i) => 'Recorded step ${i + 1}');
    }
    return const <String>['Open target page and execute recorded flow'];
  }

  TeachState copyWith({
    HugoScreenStatus? status,
    String? botName,
    TeachPhase? phase,
    TeachSession? session,
    bool clearSession = false,
    int? elapsedSeconds,
    int? maxDurationSeconds,
    bool? protectedInputActive,
    List<Map<String, Object?>>? recordedEvents,
    int? protectedKeystrokesSuppressed,
    bool? busy,
    bool? testRunStarted,
    SkillTestResponse? testResult,
    bool clearTestResult = false,
    String? statusNotice,
    bool clearStatusNotice = false,
    String? actionError,
    bool clearActionError = false,
    bool? isOffline,
    String? offlineBanner,
    bool clearOfflineBanner = false,
    String? errorMessage,
    bool clearError = false,
  }) {
    return TeachState(
      status: status ?? this.status,
      botId: botId,
      botName: botName ?? this.botName,
      phase: phase ?? this.phase,
      session: clearSession ? null : (session ?? this.session),
      elapsedSeconds: elapsedSeconds ?? this.elapsedSeconds,
      maxDurationSeconds: maxDurationSeconds ?? this.maxDurationSeconds,
      protectedInputActive: protectedInputActive ?? this.protectedInputActive,
      recordedEvents: recordedEvents ?? this.recordedEvents,
      protectedKeystrokesSuppressed:
          protectedKeystrokesSuppressed ?? this.protectedKeystrokesSuppressed,
      busy: busy ?? this.busy,
      testRunStarted: testRunStarted ?? this.testRunStarted,
      testResult: clearTestResult ? null : (testResult ?? this.testResult),
      statusNotice:
          clearStatusNotice ? null : (statusNotice ?? this.statusNotice),
      actionError: clearActionError ? null : (actionError ?? this.actionError),
      isOffline: isOffline ?? this.isOffline,
      offlineBanner: clearOfflineBanner
          ? null
          : (offlineBanner ?? this.offlineBanner),
      errorMessage: clearError ? null : (errorMessage ?? this.errorMessage),
    );
  }
}

/// Hard backend limit on recorded teach events per session (`teach/handlers.go`).
const int kMaxTeachRecordedEvents = 500;

/// Scoped bot event stream for S09 Teach a Task when `event:read` is granted.
final teachScopedEventsProvider =
    StreamProvider.autoDispose.family<HugoEvent, String>(
  (Ref ref, String botId) {
    final perms = ref.watch(shellPermissionsProvider).maybeWhen(
          data: (ShellPermissions value) => value,
          orElse: ShellPermissions.empty,
        );
    if (!perms.can('event', 'read')) {
      return const Stream<HugoEvent>.empty();
    }
    return ref
        .watch(eventStreamClientProvider)
        .subscribe(EventSubscriptionScope.bot(botId));
  },
);

/// Controller for S09 Teach a Task (`/bots/:botId/teach`).
class TeachController extends Notifier<TeachState> {
  TeachController(this.botId);

  final String botId;
  StreamSubscription<CachedSnapshot<Bot?>>? _botSub;
  Timer? _elapsedTimer;
  final Map<String, String> _stopKeys = <String, String>{};
  final Map<String, String> _saveKeys = <String, String>{};
  final Random _random = Random.secure();

  TeachPhase _phaseFor(TeachSession s) => switch ((s.status ?? '').toLowerCase()) {
        'saved' => TeachPhase.saved,
        'expired' || 'cancelled' || 'failed' => TeachPhase.expired,
        _ when s.draft != null => TeachPhase.drafted,
        'stopped' || 'compiling' || 'drafted' => TeachPhase.compiling,
        _ => TeachPhase.recording,
      };

  int _phaseRank(TeachPhase phase) => switch (phase) {
        TeachPhase.idle => 0,
        TeachPhase.recording => 1,
        TeachPhase.compiling => 2,
        TeachPhase.drafted => 3,
        TeachPhase.saved => 4,
        TeachPhase.expired => 4,
      };

  TeachPhase _monotonicPhase(TeachPhase current, TeachPhase candidate) {
    if (current == TeachPhase.saved || current == TeachPhase.expired) {
      return current;
    }
    return _phaseRank(candidate) >= _phaseRank(current) ? candidate : current;
  }

  bool _isTerminalStopError(HugoApiException apiError) {
    if (apiError.statusCode == 409 || apiError.statusCode == 410) {
      return true;
    }
    if (apiError.statusCode == 422) {
      final text =
          '${apiError.problem?.code ?? ''} ${apiError.problem?.title ?? ''} ${apiError.problem?.detail ?? ''}'
              .toLowerCase();
      return text.contains('expired') ||
          text.contains('stopped') ||
          text.contains('not recording') ||
          text.contains('cancelled') ||
          text.contains('saved');
    }
    return false;
  }

  @override
  TeachState build() {
    ref.watch(activeAccountIdProvider);
    _stopKeys.clear();
    _saveKeys.clear();

    ref.onDispose(() {
      _stopTimer();
      unawaited(_botSub?.cancel());
      _botSub = null;
    });

    ref.listen<AsyncValue<HugoEvent>>(teachScopedEventsProvider(botId), (
      AsyncValue<HugoEvent>? previous,
      AsyncValue<HugoEvent> next,
    ) {
      next.whenData(applyEvent);
    });

    ref.listen<AsyncValue<HugoEvent>>(allEventsProvider, (
      AsyncValue<HugoEvent>? previous,
      AsyncValue<HugoEvent> next,
    ) {
      next.whenData(applyEvent);
    });

    scheduleMicrotask(_subscribeBot);
    return TeachState.loading(botId);
  }

  void _subscribeBot() {
    if (!ref.mounted) return;
    unawaited(_botSub?.cancel());
    _botSub = ref.read(botRepositoryProvider).watchBot(botId).listen(
      (CachedSnapshot<Bot?> snapshot) {
        if (!ref.mounted) return;
        final bot = snapshot.data;
        if (snapshot.isOffline) {
          state = state.copyWith(
            status: HugoScreenStatus.offline,
            botName: bot?.name ?? state.botName,
            isOffline: true,
            offlineBanner:
                'Offline — live teach recording requires an online bot.',
            clearError: true,
          );
          return;
        }
        if (bot == null) {
          state = state.copyWith(
            status: HugoScreenStatus.empty,
            clearError: true,
          );
          return;
        }
        state = state.copyWith(
          status: HugoScreenStatus.ready,
          botName: bot.name ?? botId,
          isOffline: false,
          clearOfflineBanner: true,
          clearError: true,
        );
      },
      onError: (Object error, StackTrace stackTrace) {
        if (!ref.mounted) return;
        final apiError =
            error is DioException ? HugoApiException.fromDio(error) : error;
        final offline = isNetworkOfflineError(apiError) ||
            (apiError is HugoApiException && apiError.statusCode == 503);
        if (apiError is HugoApiException && apiError.statusCode == 404) {
          state = state.copyWith(
            status: HugoScreenStatus.empty,
            clearError: true,
          );
        } else if (offline) {
          state = state.copyWith(
            status: HugoScreenStatus.offline,
            isOffline: true,
            offlineBanner:
                'Offline — live teach recording requires an online bot.',
            errorMessage: _describeError(apiError),
          );
        } else {
          state = state.copyWith(
            status: HugoScreenStatus.error,
            errorMessage: _describeError(apiError),
          );
        }
        _emitLog(
          level: 'warn',
          msg: 'teach screen load failed',
          outcome: _errorOutcome(apiError),
        );
      },
    );
  }

  void refresh() {
    state = state.copyWith(
      status: HugoScreenStatus.loading,
      clearError: true,
      clearActionError: true,
    );
    _subscribeBot();
  }

  void applyEvent(HugoEvent event) {
    if (!ref.mounted) return;
    if (event.botId != null && event.botId!.isNotEmpty && event.botId != botId) {
      return;
    }
    switch (event) {
      case TeachStartedEvent():
        final currentId = state.session?.id;
        final isActiveDifferentSession = currentId != null &&
            currentId.isNotEmpty &&
            currentId != event.data.sessionId &&
            (state.phase == TeachPhase.recording ||
                state.phase == TeachPhase.compiling ||
                state.phase == TeachPhase.drafted);
        if (isActiveDifferentSession) {
          return;
        }
        if (currentId == event.data.sessionId &&
            (state.phase == TeachPhase.compiling ||
                state.phase == TeachPhase.drafted ||
                state.phase == TeachPhase.saved ||
                state.phase == TeachPhase.expired)) {
          return;
        }
        _stopKeys.clear();
        final nextSession = (state.session ?? TeachSession()).copyWith(
          id: event.data.sessionId,
          botId: botId,
          goal: event.data.goal ?? state.session?.goal,
          status: 'recording',
        );
        state = state.copyWith(
          status: HugoScreenStatus.ready,
          phase: TeachPhase.recording,
          session: nextSession,
          statusNotice: 'Recording live demonstration.',
        );
        _startTimer();
      case TeachStoppedEvent():
        if (state.session?.id != event.data.sessionId) {
          return;
        }
        if (state.phase == TeachPhase.drafted ||
            state.phase == TeachPhase.saved ||
            state.phase == TeachPhase.expired) {
          return;
        }
        _stopTimer();
        final rawStatus = (event.data.status ?? '').toLowerCase();
        final candidate = (rawStatus == 'expired' ||
                rawStatus == 'cancelled' ||
                rawStatus == 'failed')
            ? TeachPhase.expired
            : TeachPhase.compiling;
        state = state.copyWith(
          phase: _monotonicPhase(state.phase, candidate),
          session: state.session?.copyWith(status: event.data.status),
        );
      case TeachDraftedEvent():
        if (state.session?.id != event.data.sessionId) {
          return;
        }
        _stopTimer();
        unawaited(_refreshDraft(event.data.sessionId));
      default:
        break;
    }
  }

  Future<void> _refreshDraft(String sessionId) async {
    try {
      final resp = await ref
          .read(hugoApiProvider)
          .getTeachApi()
          .getTeachDraft(sessionId: sessionId);
      if (!ref.mounted || resp.data == null) return;
      if (state.session?.id != sessionId) return;
      final nextPhase = _monotonicPhase(state.phase, _phaseFor(resp.data!));
      state = state.copyWith(
        phase: nextPhase,
        session: resp.data,
      );
    } catch (_) {
      // Event-triggered draft refresh is best-effort.
    }
  }

  /// Starts a live teach recording session (hard 10-minute cap per F6).
  Future<void> startRecording({String goal = ''}) async {
    if (state.busy || state.phase == TeachPhase.recording) return;
    final cleanGoal =
        goal.trim().isEmpty ? 'Record reusable task for $botId' : goal.trim();

    _stopKeys.clear();
    state = state.copyWith(
      busy: true,
      clearActionError: true,
      clearStatusNotice: true,
      clearTestResult: true,
      testRunStarted: false,
      protectedInputActive: false,
      recordedEvents: const <Map<String, Object?>>[],
      protectedKeystrokesSuppressed: 0,
      elapsedSeconds: 0,
    );

    try {
      final response = await ref
          .read(hugoApiProvider)
          .getTeachApi()
          .startTeachSession(
            botId: botId,
            requestBody: <String, Object?>{
              'goal': cleanGoal,
              'max_duration_seconds': 600,
              'target_mode': 'bot_browser',
            },
            idempotencyKey: resolveIdempotencyKey(null),
          );
      if (!ref.mounted) return;
      final session = response.data ??
          TeachSession(
            id: 'teach_${DateTime.now().millisecondsSinceEpoch}',
            botId: botId,
            goal: cleanGoal,
            status: 'recording',
            maxDurationSeconds: 600,
          );
      state = state.copyWith(
        status: HugoScreenStatus.ready,
        busy: false,
        phase: TeachPhase.recording,
        session: session,
        maxDurationSeconds: session.maxDurationSeconds ?? 600,
        statusNotice: 'Recording started — 10-minute cap active.',
      );
      _startTimer();
      _emitLog(
        level: 'info',
        msg: 'teach session started',
        outcome: 'recording',
      );
    } catch (error) {
      if (!ref.mounted) return;
      final apiError =
          error is DioException ? HugoApiException.fromDio(error) : error;
      state = state.copyWith(
        busy: false,
        actionError: _describeError(apiError),
      );
      _emitLog(
        level: 'warn',
        msg: 'teach session start failed',
        outcome: _errorOutcome(apiError),
      );
    }
  }

  /// Toggles Protected Input mode so sensitive keystrokes are never captured
  /// into recorded events (`F6`, `TCH-RECORDER`).
  void toggleProtectedInput([bool? enabled]) {
    if (state.phase != TeachPhase.recording) return;
    final next = enabled ?? !state.protectedInputActive;
    state = state.copyWith(
      protectedInputActive: next,
      statusNotice: next
          ? 'Protected input enabled — keystrokes are not recorded.'
          : 'Protected input disabled — recording resumed.',
    );
    _emitLog(
      level: 'info',
      msg: 'teach protected input toggled',
      outcome: next ? 'protected_on' : 'protected_off',
    );
  }

  /// Captures a user demonstration step unless [TeachState.protectedInputActive]
  /// is enabled, in which case the keystrokes are scrubbed and never recorded.
  /// Enforces the backend 500-event cap so `stopTeachSession` never hits 422.
  void recordInteraction({
    required String kind,
    String? label,
    String? textHint,
  }) {
    if (state.phase != TeachPhase.recording) return;
    if (state.protectedInputActive) {
      state = state.copyWith(
        protectedKeystrokesSuppressed: state.protectedKeystrokesSuppressed + 1,
      );
      return;
    }
    if (state.recordedEvents.length >= kMaxTeachRecordedEvents) {
      state = state.copyWith(
        statusNotice:
            'Maximum of $kMaxTeachRecordedEvents recorded steps reached — stop recording to compile.',
      );
      return;
    }
    final event = <String, Object?>{
      'kind': kind,
      if (label != null && label.isNotEmpty) 'label': label,
      if (textHint != null && textHint.isNotEmpty) 'text_hint': textHint,
    };
    state = state.copyWith(
      recordedEvents: <Map<String, Object?>>[...state.recordedEvents, event],
    );
  }

  /// Stops recording, compiles the scrubbed events into a draft skill, and
  /// loads the compiled draft (`SKILL.md` + `replay.yaml`).
  Future<void> stopRecording({String reason = 'completed'}) async {
    final sessionId = state.session?.id;
    if (sessionId == null ||
        sessionId.isEmpty ||
        state.busy ||
        state.phase != TeachPhase.recording) {
      return;
    }

    _stopTimer();
    final stopKey = _stopKeys.putIfAbsent(
      '$sessionId|$reason',
      () => resolveIdempotencyKey(null),
    );
    state = state.copyWith(
      busy: true,
      phase: TeachPhase.compiling,
      protectedInputActive: false,
      clearActionError: true,
      statusNotice: 'Compiling draft skill...',
    );

    try {
      final api = ref.read(hugoApiProvider).getTeachApi();
      final stopResp = await api.stopTeachSession(
        sessionId: sessionId,
        requestBody: <String, Object?>{
          'events': state.recordedEvents,
          'reason': reason,
          'compile': true,
        },
        idempotencyKey: stopKey,
      );
      if (!ref.mounted) return;
      var updatedSession = stopResp.data;
      final initialPhase =
          updatedSession != null ? _phaseFor(updatedSession) : null;
      if (updatedSession == null ||
          (updatedSession.draft == null &&
              initialPhase != TeachPhase.saved &&
              initialPhase != TeachPhase.expired)) {
        final draftResp = await api.getTeachDraft(sessionId: sessionId);
        if (!ref.mounted) return;
        updatedSession = draftResp.data ?? updatedSession;
      }

      final nextPhase = updatedSession != null
          ? _monotonicPhase(state.phase, _phaseFor(updatedSession))
          : TeachPhase.expired;
      final notice = switch (nextPhase) {
        TeachPhase.drafted => 'Draft skill ready for review.',
        TeachPhase.saved => 'Skill already saved.',
        TeachPhase.compiling => 'Compiling draft skill...',
        TeachPhase.expired => 'Recording ended without a compiled draft.',
        TeachPhase.idle || TeachPhase.recording => 'Recording stopped.',
      };
      state = state.copyWith(
        busy: false,
        phase: nextPhase,
        session: updatedSession,
        statusNotice: notice,
      );
      _emitLog(
        level: 'info',
        msg: 'teach session stopped',
        outcome: nextPhase.name,
      );
    } catch (error) {
      if (!ref.mounted) return;
      final apiError =
          error is DioException ? HugoApiException.fromDio(error) : error;
      if (apiError is HugoApiException && _isTerminalStopError(apiError)) {
        TeachSession? reconciled;
        try {
          final draftResp = await ref
              .read(hugoApiProvider)
              .getTeachApi()
              .getTeachDraft(sessionId: sessionId);
          reconciled = draftResp.data;
        } catch (_) {
          // Fall back to expired when draft reconciliation fails.
        }
        if (!ref.mounted) return;
        final reconciledPhase =
            reconciled != null ? _phaseFor(reconciled) : TeachPhase.expired;
        state = state.copyWith(
          busy: false,
          phase: reconciledPhase,
          session: reconciled ?? state.session,
          actionError: _describeError(apiError),
        );
        if (reconciledPhase == TeachPhase.recording &&
            state.elapsedSeconds < state.maxDurationSeconds) {
          _startTimer();
        }
      } else {
        final shouldRevertToRecording = state.phase == TeachPhase.compiling;
        state = state.copyWith(
          busy: false,
          phase: shouldRevertToRecording ? TeachPhase.recording : state.phase,
          actionError: _describeError(apiError),
        );
        if (shouldRevertToRecording &&
            state.elapsedSeconds < state.maxDurationSeconds) {
          _startTimer();
        }
      }
      _emitLog(
        level: 'warn',
        msg: 'teach session stop failed',
        outcome: _errorOutcome(apiError),
      );
    }
  }

  /// Saves the compiled draft skill via `saveTeachDraft`.
  Future<void> saveDraft(String editedName) async {
    final sessionId = state.session?.id;
    if (sessionId == null || sessionId.isEmpty) {
      throw StateError('No active teach session to save.');
    }
    if (state.busy) {
      throw StateError('Teach action already in progress.');
    }
    final cleanName = editedName.trim().isEmpty
        ? (state.draft?.name ?? 'taught-skill')
        : editedName.trim();
    final saveKey = _saveKeys.putIfAbsent(
      '$sessionId|$cleanName',
      () => resolveIdempotencyKey(null),
    );

    state = state.copyWith(
      busy: true,
      clearActionError: true,
    );

    try {
      final response = await ref
          .read(hugoApiProvider)
          .getTeachApi()
          .saveTeachDraft(
            sessionId: sessionId,
            requestBody: <String, Object?>{
              'name': cleanName,
              if (state.draft?.description != null)
                'description': state.draft!.description,
              if (state.draft?.skillMd != null)
                'skill_md': state.draft!.skillMd,
              if (state.draft?.replayYaml != null)
                'replay_yaml': state.draft!.replayYaml,
              'enabled': true,
              'scope': 'bot',
            },
            idempotencyKey: saveKey,
          );
      if (!ref.mounted) return;
      final savedSession = response.data ??
          state.session?.copyWith(
            status: 'saved',
            draft: state.draft?.copyWith(name: cleanName),
          );
      final queued =
          response.statusCode == 202 || (savedSession?.queued ?? false);
      final effectiveSession =
          queued && savedSession != null && !(savedSession.queued ?? false)
              ? savedSession.copyWith(queued: true)
              : savedSession;
      state = state.copyWith(
        busy: false,
        phase: TeachPhase.saved,
        session: effectiveSession,
        statusNotice: queued
            ? 'Skill "$cleanName" queued for bot sync.'
            : 'Skill "$cleanName" saved.',
      );
      _emitLog(
        level: 'info',
        msg: 'teach draft saved',
        outcome: queued ? 'queued' : 'saved',
      );
    } catch (error) {
      if (!ref.mounted) rethrow;
      final apiError =
          error is DioException ? HugoApiException.fromDio(error) : error;
      state = state.copyWith(
        busy: false,
        actionError: _describeError(apiError),
      );
      _emitLog(
        level: 'warn',
        msg: 'teach draft save failed',
        outcome: _errorOutcome(apiError),
      );
      rethrow;
    }
  }

  /// Launches a skill validation/test run via `SkillsApi.testSkill` (`mode: 'validate'`).
  ///
  /// Requires a saved server-assigned `skill_id`; never falls back to the
  /// teach `session.id`.
  Future<void> testDraftSkill() async {
    if (state.busy) {
      throw StateError('Teach action already in progress.');
    }
    final skillId = state.session?.skillId;
    if (skillId == null || skillId.trim().isEmpty) {
      const msg = 'Save the draft skill before running a test.';
      state = state.copyWith(actionError: msg);
      throw StateError(msg);
    }

    state = state.copyWith(
      busy: true,
      clearActionError: true,
    );

    try {
      final response = await ref
          .read(hugoApiProvider)
          .getSkillsApi()
          .testSkill(
            skillId: skillId,
            skillTestRequest: SkillTestRequest(
              botId: botId,
              mode: 'validate',
            ),
            idempotencyKey: resolveIdempotencyKey(null),
          );
      if (!ref.mounted) return;
      final result = response.data;
      state = state.copyWith(
        busy: false,
        testRunStarted: true,
        testResult: result,
        statusNotice: (result?.ok ?? true)
            ? 'Test run started — all side effects require approval.'
            : 'Skill test reported validation warnings.',
      );
      _emitLog(
        level: 'info',
        msg: 'taught skill test started',
        outcome: (result?.ok ?? true) ? 'started' : 'warnings',
      );
    } catch (error) {
      if (!ref.mounted) rethrow;
      final apiError =
          error is DioException ? HugoApiException.fromDio(error) : error;
      state = state.copyWith(
        busy: false,
        actionError: _describeError(apiError),
      );
      _emitLog(
        level: 'warn',
        msg: 'taught skill test failed',
        outcome: _errorOutcome(apiError),
      );
      rethrow;
    }
  }

  void _startTimer() {
    _stopTimer();
    if (!ref.read(teachTimerEnabledProvider)) return;
    _elapsedTimer = Timer.periodic(const Duration(seconds: 1), (_) {
      if (!ref.mounted || state.phase != TeachPhase.recording) {
        _stopTimer();
        return;
      }
      final next = state.elapsedSeconds + 1;
      if (next >= state.maxDurationSeconds) {
        state = state.copyWith(elapsedSeconds: state.maxDurationSeconds);
        unawaited(stopRecording(reason: 'timeout'));
      } else {
        state = state.copyWith(elapsedSeconds: next);
      }
    });
  }

  void _stopTimer() {
    _elapsedTimer?.cancel();
    _elapsedTimer = null;
  }

  String _describeError(Object error) {
    if (error is HugoApiException) {
      if (error.statusCode == 403) {
        return 'Permission denied (403): teach:write permission required.';
      }
      if (error.statusCode == 409) {
        return error.problem?.detail ??
            'A teach recording is already active for this bot.';
      }
      if (error.statusCode == 503) {
        return 'Bot is offline (503). Reconnect to record a teach session.';
      }
      return error.problem?.detail ??
          error.problem?.title ??
          error.message;
    }
    if (isNetworkOfflineError(error)) {
      return 'Offline — reconnect to start or stop teach recording.';
    }
    return 'Unable to complete teach action.';
  }

  String _errorOutcome(Object error) {
    if (error is HugoApiException) {
      if (error.statusCode == 403) return 'forbidden';
      if (error.statusCode == 409) return 'conflict';
      if (error.statusCode == 503) return 'bot_offline';
      return 'http_${error.statusCode}';
    }
    return isNetworkOfflineError(error) ? 'offline' : 'error';
  }

  void _emitLog({
    required String level,
    required String msg,
    required String outcome,
  }) {
    final buildInfo = ref.read(buildInfoProvider);
    final auth = ref.read(authStateProvider);
    ref.read(hugoShellLoggerProvider).emit(
          HugoShellLogRecord(
            ts: DateTime.now().toUtc(),
            level: level,
            msg: msg,
            event: 'fl.fl_teach',
            service: HugoShellLogRecord.serviceName,
            version: buildInfo.version,
            commit: buildInfo.commit,
            traceId: _hexId(16),
            spanId: _hexId(8),
            accountId: auth.accountId,
            botId: botId,
            runId: '',
            outcome: outcome,
          ),
        );
  }

  String _hexId(int bytes) {
    final buf = StringBuffer();
    for (var i = 0; i < bytes; i++) {
      buf.write(_random.nextInt(256).toRadixString(16).padLeft(2, '0'));
    }
    return buf.toString();
  }
}

final teachControllerProvider = NotifierProvider.autoDispose.family<
    TeachController, TeachState, String>(
  TeachController.new,
);
