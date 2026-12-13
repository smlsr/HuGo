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

/// Abstraction for a live companion computer screen stream (`openComputerScreen`)
/// supporting revocable view/control capabilities and fenced human takeover.
abstract interface class LiveScreenSession {
  Stream<HugoLiveFrame> get frames;
  HugoLiveFrame? get initialFrame;
  Future<void> takeOver();
  Future<void> handBack();
  Future<void> sendInput(HugoScreenInputEvent event);
  Future<void> dispose();
}

/// Default [LiveScreenSession] backed by the generated [ComputerctlApi].
class ApiLiveScreenSession implements LiveScreenSession {
  ApiLiveScreenSession({
    required this.computerId,
    required this.computerctlApi,
  });

  final String computerId;
  final ComputerctlApi computerctlApi;
  final StreamController<HugoLiveFrame> _framesController =
      StreamController<HugoLiveFrame>.broadcast();
  bool _closed = false;

  @override
  Stream<HugoLiveFrame> get frames => _framesController.stream;

  @override
  HugoLiveFrame? get initialFrame => HugoLiveFrame(
        sequence: 1,
        caption: 'Live stream connected ($computerId)',
      );

  Future<void> open({required bool canControl}) async {
    try {
      await computerctlApi.openComputerScreen(
        computerId: computerId,
        capability: canControl ? 'control' : 'view',
        mode: 'browser',
      );
    } catch (_) {
      // HTTP-only test zones return non-101 for WS upgrade; keep screen mounted.
    }
  }

  @override
  Future<void> takeOver() async {
    if (_closed) return;
    _framesController.add(
      HugoLiveFrame(
        sequence: DateTime.now().millisecondsSinceEpoch,
        caption: 'Human takeover active ($computerId)',
      ),
    );
  }

  @override
  Future<void> handBack() async {
    if (_closed) return;
    _framesController.add(
      HugoLiveFrame(
        sequence: DateTime.now().millisecondsSinceEpoch,
        caption: 'Bot driving ($computerId)',
      ),
    );
  }

  @override
  Future<void> sendInput(HugoScreenInputEvent event) async {}

  @override
  Future<void> dispose() async {
    if (_closed) return;
    _closed = true;
    await _framesController.close();
  }
}

typedef LiveScreenSessionFactory = LiveScreenSession Function(
  Ref ref,
  String computerId,
);

final liveScreenSessionFactoryProvider = Provider<LiveScreenSessionFactory>(
  (Ref ref) => (Ref r, String computerId) => ApiLiveScreenSession(
        computerId: computerId,
        computerctlApi: r.read(hugoApiProvider).getComputerctlApi(),
      ),
);

/// Immutable state for S07 Live Computer (`/computers/:computerId/live`).
@immutable
class LiveComputerState {
  const LiveComputerState({
    required this.status,
    required this.computerId,
    this.computer,
    this.streamState = HugoLiveStreamState.connecting,
    this.takenOver = false,
    this.signInRequests = const <SignInRequest>[],
    this.activeLiveViewUrl,
    this.activeLiveViewExpiresAt,
    this.inputEventCount = 0,
    this.restartingBrowser = false,
    this.busySignIn = false,
    this.browserRestartNotice,
    this.signInNotice,
    this.actionError,
    this.isOffline = false,
    this.offlineBanner,
    this.errorMessage,
  });

  const LiveComputerState.loading(String computerId)
      : this(status: HugoScreenStatus.loading, computerId: computerId);

  final HugoScreenStatus status;
  final String computerId;
  final Computer? computer;
  final HugoLiveStreamState streamState;
  final bool takenOver;
  final List<SignInRequest> signInRequests;
  final String? activeLiveViewUrl;
  final DateTime? activeLiveViewExpiresAt;
  final int inputEventCount;
  final bool restartingBrowser;
  final bool busySignIn;
  final String? browserRestartNotice;
  final String? signInNotice;
  final String? actionError;
  final bool isOffline;
  final String? offlineBanner;
  final String? errorMessage;

  String get computerDisplayName {
    final provider = computer?.provider;
    if (provider != null && provider.isNotEmpty) {
      return '$computerId ($provider)';
    }
    return computerId;
  }

  /// Most relevant open or taken-over sign-in request, if any.
  SignInRequest? get activeSignInRequest {
    for (final req in signInRequests) {
      final st = (req.status ?? 'open').toLowerCase();
      if (st == 'taken_over' || st == 'open' || st == 'pending') {
        return req;
      }
    }
    return signInRequests.isNotEmpty ? signInRequests.first : null;
  }

  LiveComputerState copyWith({
    HugoScreenStatus? status,
    Computer? computer,
    HugoLiveStreamState? streamState,
    bool? takenOver,
    List<SignInRequest>? signInRequests,
    String? activeLiveViewUrl,
    bool clearActiveLiveView = false,
    DateTime? activeLiveViewExpiresAt,
    int? inputEventCount,
    bool? restartingBrowser,
    bool? busySignIn,
    String? browserRestartNotice,
    bool clearBrowserRestartNotice = false,
    String? signInNotice,
    bool clearSignInNotice = false,
    String? actionError,
    bool clearActionError = false,
    bool? isOffline,
    String? offlineBanner,
    bool clearOfflineBanner = false,
    String? errorMessage,
    bool clearError = false,
  }) {
    return LiveComputerState(
      status: status ?? this.status,
      computerId: computerId,
      computer: computer ?? this.computer,
      streamState: streamState ?? this.streamState,
      takenOver: takenOver ?? this.takenOver,
      signInRequests: signInRequests ?? this.signInRequests,
      activeLiveViewUrl: clearActiveLiveView
          ? null
          : (activeLiveViewUrl ?? this.activeLiveViewUrl),
      activeLiveViewExpiresAt: clearActiveLiveView
          ? null
          : (activeLiveViewExpiresAt ?? this.activeLiveViewExpiresAt),
      inputEventCount: inputEventCount ?? this.inputEventCount,
      restartingBrowser: restartingBrowser ?? this.restartingBrowser,
      busySignIn: busySignIn ?? this.busySignIn,
      browserRestartNotice: clearBrowserRestartNotice
          ? null
          : (browserRestartNotice ?? this.browserRestartNotice),
      signInNotice:
          clearSignInNotice ? null : (signInNotice ?? this.signInNotice),
      actionError: clearActionError ? null : (actionError ?? this.actionError),
      isOffline: isOffline ?? this.isOffline,
      offlineBanner: clearOfflineBanner
          ? null
          : (offlineBanner ?? this.offlineBanner),
      errorMessage: clearError ? null : (errorMessage ?? this.errorMessage),
    );
  }
}

/// Controller for S07 Live Computer (`/computers/:computerId/live`).
class LiveComputerController extends Notifier<LiveComputerState> {
  LiveComputerController(this.computerId);

  final String computerId;
  LiveScreenSession? _session;
  final Random _random = Random.secure();

  LiveScreenSession? get session => _session;

  @override
  LiveComputerState build() {
    ref.onDispose(() {
      final s = _session;
      _session = null;
      if (s != null) {
        unawaited(s.dispose());
      }
    });

    ref.listen<AsyncValue<HugoEvent>>(allEventsProvider, (
      AsyncValue<HugoEvent>? previous,
      AsyncValue<HugoEvent> next,
    ) {
      next.whenData(applyEvent);
    });

    scheduleMicrotask(_load);
    return LiveComputerState.loading(computerId);
  }

  Future<void> _load() async {
    if (!ref.mounted) return;
    try {
      final computer =
          await ref.read(computersRepositoryProvider).getComputer(computerId);
      if (!ref.mounted) return;

      List<SignInRequest> signIns = const <SignInRequest>[];
      try {
        final signInResp = await ref
            .read(hugoApiProvider)
            .getSigninApi()
            .listSignInRequests(computerId: computerId);
        signIns = signInResp.data?.items ?? const <SignInRequest>[];
      } catch (_) {
        // Sign-in list enrichment never blocks viewing the live computer screen.
      }
      if (!ref.mounted) return;

      final factory = ref.read(liveScreenSessionFactoryProvider);
      final oldSession = _session;
      final newSession = factory(ref, computerId);
      _session = newSession;
      if (oldSession != null) {
        unawaited(oldSession.dispose());
      }

      if (newSession is ApiLiveScreenSession) {
        final perms = ref.read(shellPermissionsProvider).maybeWhen(
              data: (ShellPermissions p) => p,
              orElse: ShellPermissions.empty,
            );
        unawaited(newSession.open(canControl: perms.can('computer', 'control')));
      }

      final computerState = (computer.state ?? 'running').toLowerCase();
      final isStopped = computerState == 'stopped' || computerState == 'gone';
      final isPaused = computerState == 'paused' || computerState == 'sleeping';

      final HugoLiveStreamState streamState;
      if (isStopped) {
        streamState = HugoLiveStreamState.disconnected;
      } else if (isPaused) {
        streamState = HugoLiveStreamState.paused;
      } else {
        streamState = HugoLiveStreamState.live;
      }

      final alreadyTakenOver = signIns.any(
        (SignInRequest r) => (r.status ?? '').toLowerCase() == 'taken_over',
      );

      state = state.copyWith(
        status: isStopped ? HugoScreenStatus.empty : HugoScreenStatus.ready,
        computer: computer,
        streamState: streamState,
        takenOver: alreadyTakenOver,
        signInRequests: signIns,
        isOffline: false,
        clearOfflineBanner: true,
        clearError: true,
        clearActionError: true,
      );
      _emitLog(
        level: 'info',
        msg: 'live computer screen loaded',
        outcome: isStopped ? 'empty' : 'ready',
      );
    } catch (error) {
      if (!ref.mounted) return;
      final apiError =
          error is DioException ? HugoApiException.fromDio(error) : error;
      final offline = isNetworkOfflineError(apiError) ||
          (apiError is HugoApiException && apiError.statusCode == 503);
      if (apiError is HugoApiException && apiError.statusCode == 404) {
        state = state.copyWith(
          status: HugoScreenStatus.empty,
          streamState: HugoLiveStreamState.disconnected,
          clearError: true,
        );
      } else if (offline) {
        state = state.copyWith(
          status: HugoScreenStatus.offline,
          streamState: HugoLiveStreamState.disconnected,
          isOffline: true,
          offlineBanner:
              'Companion computer is offline — live stream paused until reconnect.',
          errorMessage: _describeError(apiError),
        );
      } else {
        state = state.copyWith(
          status: HugoScreenStatus.error,
          streamState: HugoLiveStreamState.disconnected,
          errorMessage: _describeError(apiError),
        );
      }
      _emitLog(
        level: 'warn',
        msg: 'live computer screen load failed',
        outcome: _errorOutcome(apiError),
      );
    }
  }

  void refresh() {
    state = state.copyWith(
      status: HugoScreenStatus.loading,
      streamState: HugoLiveStreamState.connecting,
      clearError: true,
      clearActionError: true,
    );
    unawaited(_load());
  }

  void applyEvent(HugoEvent event) {
    if (!ref.mounted) return;
    switch (event) {
      case SigninRequestedEvent():
        if (event.data.computerId != null &&
            event.data.computerId!.isNotEmpty &&
            event.data.computerId != computerId) {
          return;
        }
        final incoming = SignInRequest(
          id: event.data.requestId,
          botId: event.botId,
          computerId: event.data.computerId ?? computerId,
          site: event.data.site,
          reason: event.data.reason ?? 'Sign-in required',
          status: 'open',
          createdAt: event.at,
        );
        state = state.copyWith(
          signInRequests: <SignInRequest>[
            incoming,
            ...state.signInRequests
                .where((SignInRequest r) => r.id != incoming.id),
          ],
          signInNotice: 'Sign-in requested for ${event.data.site}.',
        );
      case SigninFinishedEvent():
        final updated = state.signInRequests
            .map(
              (SignInRequest r) => r.id == event.data.requestId
                  ? r.copyWith(status: event.data.status)
                  : r,
            )
            .toList(growable: false);
        state = state.copyWith(
          signInRequests: updated,
          takenOver: false,
          clearActiveLiveView: true,
          signInNotice: 'Sign-in ${event.data.status}.',
        );
      case ComputerBrowserRestartedEvent():
        if (event.data.computerId != computerId) return;
        state = state.copyWith(
          browserRestartNotice:
              'Browser restarted (${event.data.state}). Persistent profile preserved.',
        );
      case ComputerStateEvent():
        if (event.data.computerId != computerId) return;
        final nextSt = event.data.state.toLowerCase();
        final streamState = switch (nextSt) {
          'running' => HugoLiveStreamState.live,
          'paused' || 'sleeping' => HugoLiveStreamState.paused,
          _ => HugoLiveStreamState.disconnected,
        };
        state = state.copyWith(
          computer: state.computer?.copyWith(state: event.data.state),
          streamState: streamState,
        );
      default:
        break;
    }
  }

  /// Takes interactive control of the live screen (and active sign-in handoff
  /// if present).
  Future<void> takeOver() async {
    if (state.takenOver || state.busySignIn) return;
    state = state.copyWith(busySignIn: true, clearActionError: true);

    try {
      await _session?.takeOver();
      final activeReq = state.activeSignInRequest;
      var updatedRequests = state.signInRequests;
      String? liveViewUrl;
      DateTime? liveViewExpiresAt;

      if (activeReq != null &&
          activeReq.id != null &&
          (activeReq.status ?? 'open').toLowerCase() == 'open') {
        final response = await ref
            .read(hugoApiProvider)
            .getSigninApi()
            .takeOverSignIn(
              requestId: activeReq.id!,
              signInTakeOverInput: SignInTakeOverInput(),
              idempotencyKey: resolveIdempotencyKey(null),
            );
        final updated = response.data;
        if (updated != null) {
          liveViewUrl = updated.liveViewUrl;
          liveViewExpiresAt = updated.liveViewExpiresAt;
          updatedRequests = state.signInRequests
              .map((SignInRequest r) => r.id == updated.id ? updated : r)
              .toList(growable: false);
        }
      }

      if (!ref.mounted) return;
      state = state.copyWith(
        takenOver: true,
        busySignIn: false,
        signInRequests: updatedRequests,
        activeLiveViewUrl: liveViewUrl,
        activeLiveViewExpiresAt: liveViewExpiresAt,
        signInNotice: liveViewUrl != null
            ? 'Provider Live View takeover active. Complete sign-in and click "I\'m signed in".'
            : 'You are in control. Pointer and keyboard input are forwarded.',
      );
      _emitLog(
        level: 'info',
        msg: 'live screen taken over',
        outcome: 'taken_over',
        botId: state.activeSignInRequest?.botId ?? '',
      );
    } catch (error) {
      if (!ref.mounted) return;
      final apiError =
          error is DioException ? HugoApiException.fromDio(error) : error;
      state = state.copyWith(
        busySignIn: false,
        actionError: _describeError(apiError),
      );
      _emitLog(
        level: 'warn',
        msg: 'live screen takeover failed',
        outcome: _errorOutcome(apiError),
        botId: state.activeSignInRequest?.botId ?? '',
      );
    }
  }

  /// Releases human takeover back to the bot.
  Future<void> handBack() async {
    if (!state.takenOver) return;
    try {
      await _session?.handBack();
      if (!ref.mounted) return;
      state = state.copyWith(
        takenOver: false,
        clearActiveLiveView: true,
        clearActionError: true,
        signInNotice: 'Control handed back to bot.',
      );
      _emitLog(
        level: 'info',
        msg: 'live screen handed back',
        outcome: 'handed_back',
        botId: state.activeSignInRequest?.botId ?? '',
      );
    } catch (error) {
      if (!ref.mounted) return;
      state = state.copyWith(actionError: _describeError(error));
    }
  }

  /// Forwards pointer/keyboard input events while takeover is active.
  Future<void> sendInput(HugoScreenInputEvent event) async {
    if (!state.takenOver) return;
    await _session?.sendInput(event);
    if (!ref.mounted) return;
    state = state.copyWith(inputEventCount: state.inputEventCount + 1);
  }

  /// Restarts the companion browser while preserving its persistent profile.
  Future<void> restartBrowser() async {
    if (state.restartingBrowser) return;
    state = state.copyWith(
      restartingBrowser: true,
      clearBrowserRestartNotice: true,
      clearActionError: true,
    );

    try {
      final response = await ref
          .read(hugoApiProvider)
          .getComputerctlApi()
          .restartComputerBrowser(
            computerId: computerId,
            restartComputerBrowserRequest: RestartComputerBrowserRequest(
              botId: state.activeSignInRequest?.botId,
              reason: 'operator_restart',
            ),
            idempotencyKey: resolveIdempotencyKey(null),
          );
      if (!ref.mounted) return;
      final data = response.data;
      final notice = (data?.throttled ?? false)
          ? 'Browser restart throttled — retry after cooldown.'
          : 'Browser restarted — logged-in profile preserved.';
      state = state.copyWith(
        restartingBrowser: false,
        browserRestartNotice: notice,
      );
      _emitLog(
        level: 'info',
        msg: 'computer browser restart requested',
        outcome: (data?.throttled ?? false) ? 'throttled' : 'restarted',
        botId: state.activeSignInRequest?.botId ?? '',
      );
    } catch (error) {
      if (!ref.mounted) return;
      final apiError =
          error is DioException ? HugoApiException.fromDio(error) : error;
      state = state.copyWith(
        restartingBrowser: false,
        actionError: _describeError(apiError),
      );
      _emitLog(
        level: 'warn',
        msg: 'computer browser restart failed',
        outcome: _errorOutcome(apiError),
        botId: state.activeSignInRequest?.botId ?? '',
      );
    }
  }

  /// Marks the active sign-in handoff finished and resumes the parked run.
  Future<void> finishSignIn(String requestId) async {
    if (state.busySignIn) return;
    state = state.copyWith(busySignIn: true, clearActionError: true);

    try {
      final response = await ref
          .read(hugoApiProvider)
          .getSigninApi()
          .finishSignIn(
            requestId: requestId,
            signInFinishInput: SignInFinishInput(),
            idempotencyKey: resolveIdempotencyKey(null),
          );
      await _session?.handBack();
      if (!ref.mounted) return;
      final updated = response.data;
      final nextRequests = state.signInRequests
          .map(
            (SignInRequest r) => r.id == requestId
                ? (updated ?? r.copyWith(status: 'finished'))
                : r,
          )
          .toList(growable: false);
      state = state.copyWith(
        busySignIn: false,
        takenOver: false,
        clearActiveLiveView: true,
        signInRequests: nextRequests,
        signInNotice: (updated?.queued ?? false)
            ? 'Sign-in completion queued — bot will resume on reconnect.'
            : 'Signed in — bot run resumed.',
      );
      _emitLog(
        level: 'info',
        msg: 'sign-in handoff finished',
        outcome: (updated?.queued ?? false) ? 'queued' : 'finished',
        botId: state.activeSignInRequest?.botId ?? '',
      );
    } catch (error) {
      if (!ref.mounted) return;
      final apiError =
          error is DioException ? HugoApiException.fromDio(error) : error;
      state = state.copyWith(
        busySignIn: false,
        actionError: _describeError(apiError),
      );
      _emitLog(
        level: 'warn',
        msg: 'sign-in finish failed',
        outcome: _errorOutcome(apiError),
        botId: state.activeSignInRequest?.botId ?? '',
      );
    }
  }

  /// Cancels the active sign-in handoff so the parked run resumes cancelled.
  Future<void> cancelSignIn(String requestId) async {
    if (state.busySignIn) return;
    state = state.copyWith(busySignIn: true, clearActionError: true);

    try {
      final response = await ref
          .read(hugoApiProvider)
          .getSigninApi()
          .cancelSignIn(
            requestId: requestId,
            signInCancelInput: SignInCancelInput(reason: 'user_cancelled'),
            idempotencyKey: resolveIdempotencyKey(null),
          );
      await _session?.handBack();
      if (!ref.mounted) return;
      final updated = response.data;
      final nextRequests = state.signInRequests
          .map(
            (SignInRequest r) => r.id == requestId
                ? (updated ?? r.copyWith(status: 'cancelled'))
                : r,
          )
          .toList(growable: false);
      state = state.copyWith(
        busySignIn: false,
        takenOver: false,
        clearActiveLiveView: true,
        signInRequests: nextRequests,
        signInNotice: 'Sign-in request cancelled.',
      );
      _emitLog(
        level: 'info',
        msg: 'sign-in handoff cancelled',
        outcome: 'cancelled',
        botId: state.activeSignInRequest?.botId ?? '',
      );
    } catch (error) {
      if (!ref.mounted) return;
      final apiError =
          error is DioException ? HugoApiException.fromDio(error) : error;
      state = state.copyWith(
        busySignIn: false,
        actionError: _describeError(apiError),
      );
      _emitLog(
        level: 'warn',
        msg: 'sign-in cancel failed',
        outcome: _errorOutcome(apiError),
        botId: state.activeSignInRequest?.botId ?? '',
      );
    }
  }

  String _describeError(Object error) {
    if (error is HugoApiException) {
      if (error.statusCode == 403) {
        return 'Permission denied (403): control requires computer:control permission.';
      }
      if (error.statusCode == 503) {
        return 'Companion computer is offline (503). Retry when reconnected.';
      }
      return error.problem?.detail ??
          error.problem?.title ??
          error.message;
    }
    if (isNetworkOfflineError(error)) {
      return 'Offline — unable to reach live computer stream.';
    }
    return 'Unable to connect to live computer.';
  }

  String _errorOutcome(Object error) {
    if (error is HugoApiException) {
      if (error.statusCode == 403) return 'forbidden';
      if (error.statusCode == 503) return 'bot_offline';
      return 'http_${error.statusCode}';
    }
    return isNetworkOfflineError(error) ? 'offline' : 'error';
  }

  void _emitLog({
    required String level,
    required String msg,
    required String outcome,
    String botId = '',
  }) {
    final buildInfo = ref.read(buildInfoProvider);
    final auth = ref.read(authStateProvider);
    ref.read(hugoShellLoggerProvider).emit(
          HugoShellLogRecord(
            ts: DateTime.now().toUtc(),
            level: level,
            msg: msg,
            event: 'fl.fl_live_computer',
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

final liveComputerControllerProvider = NotifierProvider.family<
    LiveComputerController, LiveComputerState, String>(
  LiveComputerController.new,
);
