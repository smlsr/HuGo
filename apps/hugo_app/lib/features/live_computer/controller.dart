import 'dart:async';
import 'dart:convert';
import 'dart:math';

import 'package:dio/dio.dart';
import 'package:flutter/gestures.dart';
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

/// Maps Flutter pointer button bitmask values to the backend `ports.InputRequest`
/// string button names (`"left"`, `"middle"`, `"right"`).
String encodeScreenMouseButton(int buttons) {
  if ((buttons & kSecondaryMouseButton) != 0) return 'right';
  if ((buttons & kMiddleMouseButton) != 0) return 'middle';
  return 'left';
}

/// Encodes a [HugoScreenInputEvent] into the exact `screenClientMessage` JSON
/// envelope expected by `GET /api/v1/computers/{computerId}/screen`
/// (`internal/cloud/api/computerctl/screen.go`, `pkg/ports/box.go`).
Map<String, Object?> encodeScreenInputFrame(HugoScreenInputEvent event) {
  final Map<String, Object?> input = switch (event) {
    HugoPointerDownEvent() => <String, Object?>{
        'kind': 'mouse_down',
        'x': event.x.round(),
        'y': event.y.round(),
        'button': encodeScreenMouseButton(event.buttons),
      },
    HugoPointerMoveEvent() => <String, Object?>{
        'kind': 'mouse_move',
        'x': event.x.round(),
        'y': event.y.round(),
      },
    HugoPointerUpEvent() => <String, Object?>{
        'kind': 'mouse_up',
        'x': event.x.round(),
        'y': event.y.round(),
        'button': 'left',
      },
    HugoScrollInputEvent() => <String, Object?>{
        'kind': 'wheel',
        'x': event.x.round(),
        'y': event.y.round(),
        'delta_x': event.deltaX.round(),
        'delta_y': event.deltaY.round(),
      },
    HugoKeyInputEvent() => <String, Object?>{
        'kind': event.isDown ? 'key_down' : 'key_up',
        'key': event.keyLabel,
        'modifiers': <String>[
          if (event.ctrl) 'ctrl',
          if (event.meta) 'meta',
          if (event.shift) 'shift',
          if (event.alt) 'alt',
        ],
      },
  };
  return <String, Object?>{
    'type': 'input',
    'input': input,
  };
}

/// Default [LiveScreenSession] connected over WebSocket to
/// `GET /api/v1/computers/{computerId}/screen`.
///
/// Opens in `capability=view` first so opening S07 never preempts a driving
/// bot; sending `{"type":"takeover"}` upgrades the box session to control and
/// waits for `{"type":"takeover_ack"}` before forwarding any input frames.
class ApiLiveScreenSession implements LiveScreenSession {
  ApiLiveScreenSession({
    required this.computerId,
    required this.endpoint,
    required this.connector,
    required this.tokenStore,
    this.localTokenReader = defaultLocalTokenReader,
    this.mode = 'browser',
    this.ackTimeout = const Duration(seconds: 5),
  });

  final String computerId;
  final HugoEndpoint endpoint;
  final EventSocketConnector connector;
  final AuthTokenStore tokenStore;
  final LocalTokenReader localTokenReader;
  final String mode;
  final Duration ackTimeout;

  final StreamController<HugoLiveFrame> _framesController =
      StreamController<HugoLiveFrame>.broadcast();
  EventSocketChannel? _channel;
  StreamSubscription<dynamic>? _socketSub;
  Future<void>? _opening;
  Future<void>? _takeoverInFlight;
  Future<void>? _handbackInFlight;
  Completer<void>? _takeoverCompleter;
  Completer<void>? _handbackCompleter;
  bool _takenOver = false;
  bool _closed = false;
  int _fence = 0;
  int _seq = 1;

  bool get isTakenOver => _takenOver;
  int get fence => _fence;

  @override
  Stream<HugoLiveFrame> get frames => _framesController.stream;

  @override
  HugoLiveFrame? get initialFrame => HugoLiveFrame(
        sequence: 1,
        caption: 'Connecting live stream ($computerId)...',
      );

  Uri buildScreenUri({String capability = 'view'}) {
    final scheme = endpoint.baseUri.scheme == 'https' ? 'wss' : 'ws';
    return endpoint.baseUri.replace(
      scheme: scheme,
      path: '/api/v1/computers/${Uri.encodeComponent(computerId)}/screen',
      queryParameters: <String, String>{
        'capability': capability,
        'mode': mode,
      },
      fragment: null,
    );
  }

  Future<Map<String, String>> _buildAuthHeaders() async {
    final headers = <String, String>{};
    if (endpoint.isLocal) {
      final localToken = await localTokenReader();
      if (localToken != null && localToken.isNotEmpty) {
        headers['Authorization'] = 'Bearer $localToken';
      }
      return headers;
    }
    final tokens = await tokenStore.read();
    if (tokens != null && tokens.accessToken.isNotEmpty) {
      headers['Authorization'] = 'Bearer ${tokens.accessToken}';
    }
    return headers;
  }

  Future<void> open({String capability = 'view'}) {
    if (_closed || _channel != null) return Future<void>.value();
    return _opening ??=
        _doOpen(capability: capability).whenComplete(() => _opening = null);
  }

  Future<void> _doOpen({required String capability}) async {
    final uri = buildScreenUri(capability: capability);
    final headers = await _buildAuthHeaders();
    if (_closed) return;
    final channel = await connector(uri, headers);
    if (_closed) {
      await channel.close();
      return;
    }
    _channel = channel;
    _socketSub = channel.stream.listen(
      _handleServerFrame,
      onError: _handleSocketError,
      onDone: _handleSocketDone,
    );
  }

  void _handleServerFrame(dynamic raw) {
    if (_closed) return;
    final String text;
    if (raw is String) {
      text = raw;
    } else if (raw is List<int>) {
      text = utf8.decode(raw, allowMalformed: true);
    } else {
      return;
    }

    Object? decoded;
    try {
      decoded = jsonDecode(text);
    } catch (_) {
      return;
    }
    if (decoded is! Map) return;
    final type = decoded['type']?.toString() ?? '';
    switch (type) {
      case 'ready':
        final fenceVal = decoded['fence'];
        if (fenceVal is num) _fence = fenceVal.toInt();
        final cap = decoded['capability']?.toString() ?? 'view';
        _takenOver = cap == 'control' && _fence > 0;
        _framesController.add(
          HugoLiveFrame(
            sequence: ++_seq,
            caption: 'Live stream connected ($computerId)',
          ),
        );
      case 'frame':
        final frameObj = decoded['frame'];
        if (frameObj is! Map) return;
        final rawData = frameObj['data']?.toString();
        final width = (frameObj['width'] is num)
            ? (frameObj['width'] as num).toDouble()
            : 1280.0;
        final height = (frameObj['height'] is num)
            ? (frameObj['height'] as num).toDouble()
            : 720.0;
        final seq = (frameObj['seq'] is num)
            ? (frameObj['seq'] as num).toInt()
            : ++_seq;
        _seq = seq > _seq ? seq : _seq;
        try {
          final bytes =
              (rawData != null && rawData.isNotEmpty) ? base64Decode(rawData) : null;
          _framesController.add(
            HugoLiveFrame(
              sequence: seq,
              width: width,
              height: height,
              imageBytes: bytes,
            ),
          );
        } catch (_) {
          // Drop malformed base64 frame without terminating the stream.
        }
      case 'takeover_ack':
        final fenceVal = decoded['fence'];
        if (fenceVal is num) _fence = fenceVal.toInt();
        _takenOver = true;
        final completer = _takeoverCompleter;
        _takeoverCompleter = null;
        if (completer != null && !completer.isCompleted) {
          completer.complete();
        }
      case 'handback_ack':
        _takenOver = false;
        final completer = _handbackCompleter;
        _handbackCompleter = null;
        if (completer != null && !completer.isCompleted) {
          completer.complete();
        }
      case 'input_ack':
      case 'pong':
        break;
      case 'error':
        final code = decoded['code']?.toString() ?? 'screen_error';
        final message =
            decoded['message']?.toString() ?? 'Screen stream error ($code)';
        if (code == 'forbidden' || code == 'lease_lost') {
          _takenOver = false;
        }
        final err = StateError('$code: $message');
        final takeCompleter = _takeoverCompleter;
        _takeoverCompleter = null;
        if (takeCompleter != null && !takeCompleter.isCompleted) {
          takeCompleter.completeError(err);
        }
        final handCompleter = _handbackCompleter;
        _handbackCompleter = null;
        if (handCompleter != null && !handCompleter.isCompleted) {
          handCompleter.completeError(err);
        }
      default:
        break;
    }
  }

  void _handleSocketError(Object error, StackTrace stackTrace) {
    _takenOver = false;
    final sub = _socketSub;
    final ch = _channel;
    _socketSub = null;
    _channel = null;
    if (sub != null) {
      unawaited(sub.cancel());
    }
    if (ch != null) {
      unawaited(ch.close().catchError((Object _) {}));
    }
    final takeCompleter = _takeoverCompleter;
    _takeoverCompleter = null;
    if (takeCompleter != null && !takeCompleter.isCompleted) {
      takeCompleter.completeError(error, stackTrace);
    }
    final handCompleter = _handbackCompleter;
    _handbackCompleter = null;
    if (handCompleter != null && !handCompleter.isCompleted) {
      handCompleter.completeError(error, stackTrace);
    }
  }

  void _handleSocketDone() {
    _takenOver = false;
    final sub = _socketSub;
    final ch = _channel;
    _socketSub = null;
    _channel = null;
    if (sub != null) {
      unawaited(sub.cancel());
    }
    if (ch != null) {
      unawaited(ch.close().catchError((Object _) {}));
    }
    final takeCompleter = _takeoverCompleter;
    _takeoverCompleter = null;
    if (takeCompleter != null && !takeCompleter.isCompleted) {
      takeCompleter.completeError(StateError('Live screen WebSocket closed.'));
    }
    final handCompleter = _handbackCompleter;
    _handbackCompleter = null;
    if (handCompleter != null && !handCompleter.isCompleted) {
      handCompleter.complete();
    }
  }

  @override
  Future<void> takeOver() {
    if (_closed) return Future<void>.value();
    return _takeoverInFlight ??=
        _doTakeOver().whenComplete(() => _takeoverInFlight = null);
  }

  Future<void> _doTakeOver() async {
    if (_closed) return;
    if (_channel == null) {
      await open(capability: 'view');
    }
    final channel = _channel;
    if (channel == null) {
      throw StateError('Live screen WebSocket is not connected.');
    }
    final completer = Completer<void>();
    _takeoverCompleter = completer;
    channel.send(jsonEncode(const <String, Object?>{'type': 'takeover'}));
    try {
      await completer.future.timeout(ackTimeout);
    } on TimeoutException {
      if (identical(_takeoverCompleter, completer)) {
        _takeoverCompleter = null;
      }
      // Best-effort handback in case the server granted the control lease
      // right after the client ack timeout elapsed.
      try {
        _channel?.send(jsonEncode(const <String, Object?>{'type': 'handback'}));
      } catch (_) {}
      rethrow;
    }
  }

  @override
  Future<void> handBack() {
    if (_closed) return Future<void>.value();
    return _handbackInFlight ??=
        _doHandBack().whenComplete(() => _handbackInFlight = null);
  }

  Future<void> _doHandBack() async {
    if (_closed) return;
    if (!_takenOver && _takeoverCompleter == null) return;
    final channel = _channel;
    _takenOver = false;
    if (channel == null) return;
    final completer = Completer<void>();
    _handbackCompleter = completer;
    channel.send(jsonEncode(const <String, Object?>{'type': 'handback'}));
    try {
      await completer.future.timeout(ackTimeout);
    } on TimeoutException {
      if (identical(_handbackCompleter, completer)) {
        _handbackCompleter = null;
      }
    } on StateError {
      // Swallow server error frames inside best-effort handback so unawaited
      // lease release never raises an uncaught async exception.
      if (identical(_handbackCompleter, completer)) {
        _handbackCompleter = null;
      }
    } catch (_) {
      if (identical(_handbackCompleter, completer)) {
        _handbackCompleter = null;
      }
    }
  }

  @override
  Future<void> sendInput(HugoScreenInputEvent event) async {
    if (_closed || !_takenOver) return;
    final channel = _channel;
    if (channel == null) return;
    channel.send(jsonEncode(encodeScreenInputFrame(event)));
  }

  @override
  Future<void> dispose() async {
    if (_closed) return;
    final wasTakenOver = _takenOver;
    _closed = true;
    _takenOver = false;
    final ch = _channel;
    _channel = null;
    if (wasTakenOver && ch != null) {
      try {
        ch.send(jsonEncode(const <String, Object?>{'type': 'handback'}));
      } catch (_) {
        // Best-effort lease release before closing the socket.
      }
    }
    await _socketSub?.cancel();
    _socketSub = null;
    if (ch != null) {
      try {
        await ch.close();
      } catch (_) {
        // Ignore close errors during teardown.
      }
    }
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
        endpoint: r.read(hugoEndpointProvider),
        connector: r.read(eventSocketConnectorProvider),
        tokenStore: r.read(authTokenStoreProvider),
        localTokenReader: r.read(localTokenReaderProvider),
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

  /// Most relevant non-terminal (`pending` or `taken_over`) sign-in request,
  /// or `null` when all requests are terminal (`finished`, `cancelled`,
  /// `expired`). Never falls back to a closed request.
  SignInRequest? get activeSignInRequest {
    for (final req in signInRequests) {
      final st = (req.status ?? 'pending').toLowerCase();
      if (st == 'taken_over' || st == 'pending') {
        return req;
      }
    }
    return null;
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

/// Scoped event stream for S07 Live Computer when `event:read` is granted.
final liveComputerScopedEventsProvider =
    StreamProvider.autoDispose.family<HugoEvent, String>(
  (Ref ref, String computerId) {
    final perms = ref.watch(shellPermissionsProvider).maybeWhen(
          data: (ShellPermissions value) => value,
          orElse: ShellPermissions.empty,
        );
    if (!perms.can('event', 'read')) {
      return const Stream<HugoEvent>.empty();
    }
    final accountId = ref.watch(activeAccountIdProvider);
    final scope = accountId.isNotEmpty
        ? EventSubscriptionScope.account(accountId)
        : const EventSubscriptionScope();
    return ref.watch(eventStreamClientProvider).subscribe(scope);
  },
);

/// Maps `signin.finished` AsyncAPI event status (`completed | cancelled |
/// expired`) to the REST `SignInRequest` status enum (`finished | cancelled |
/// expired`).
String mapSignInEventStatusToRest(String raw) {
  switch (raw.trim().toLowerCase()) {
    case 'completed':
      return 'finished';
    case 'cancelled':
      return 'cancelled';
    case 'expired':
    case 'timed_out':
      return 'expired';
    default:
      return raw.trim().toLowerCase();
  }
}

/// Controller for S07 Live Computer (`/computers/:computerId/live`).
class LiveComputerController extends Notifier<LiveComputerState> {
  LiveComputerController(this.computerId);

  final String computerId;
  LiveScreenSession? _session;
  bool _hasControlLease = false;
  Future<void>? _takeOverFuture;
  int _takeOverGen = 0;
  final Random _random = Random.secure();

  LiveScreenSession? get session => _session;

  @override
  LiveComputerState build() {
    ref.watch(activeAccountIdProvider);
    _hasControlLease = false;
    _takeOverFuture = null;
    _takeOverGen++;

    ref.onDispose(() {
      _hasControlLease = false;
      _takeOverFuture = null;
      _takeOverGen++;
      final s = _session;
      _session = null;
      if (s != null) {
        unawaited(s.dispose());
      }
    });

    ref.listen<AsyncValue<HugoEvent>>(
      liveComputerScopedEventsProvider(computerId),
      (AsyncValue<HugoEvent>? previous, AsyncValue<HugoEvent> next) {
        next.whenData(applyEvent);
      },
    );

    ref.listen<AsyncValue<HugoEvent>>(allEventsProvider, (
      AsyncValue<HugoEvent>? previous,
      AsyncValue<HugoEvent> next,
    ) {
      next.whenData(applyEvent);
    });

    scheduleMicrotask(_load);
    return LiveComputerState.loading(computerId);
  }

  Future<void> _releaseLease() async {
    _hasControlLease = false;
    final session = _session;
    if (session == null) return;
    try {
      await session.handBack();
    } catch (_) {
      // Best-effort lease release; never mask the triggering action/error.
    }
  }

  /// Releases a lease acquired by a specific `_doTakeOver(gen)` attempt on its
  /// captured [session] without revoking a newer takeover's lease on the live
  /// session or clearing `_hasControlLease` for another generation/session.
  Future<void> _releaseCapturedLease(
    LiveScreenSession? session, {
    required int gen,
  }) async {
    if (session == null) return;
    final sameLiveSession = ref.mounted && identical(_session, session);
    final isCurrentAttempt = sameLiveSession && gen == _takeOverGen;
    if (isCurrentAttempt) {
      _hasControlLease = false;
    } else if (sameLiveSession &&
        (_takeOverFuture != null || _hasControlLease || state.takenOver)) {
      return;
    }
    try {
      await session.handBack();
    } catch (_) {
      // Best-effort lease release; never mask the triggering action/error.
    }
  }

  Future<void> _load() async {
    if (!ref.mounted) return;
    try {
      final computer =
          await ref.read(computersRepositoryProvider).getComputer(computerId);
      if (!ref.mounted) return;

      ShellPermissions perms;
      try {
        perms = await ref.read(shellPermissionsProvider.future);
      } catch (_) {
        perms = ShellPermissions.empty();
      }
      if (!ref.mounted) return;
      List<SignInRequest> signIns = const <SignInRequest>[];
      if (perms.can('sign_in', 'read')) {
        try {
          final signInResp = await ref
              .read(hugoApiProvider)
              .getSigninApi()
              .listSignInRequests(computerId: computerId);
          signIns = signInResp.data?.items ?? const <SignInRequest>[];
        } catch (_) {
          // Sign-in list enrichment never blocks viewing the live computer screen.
        }
      }
      if (!ref.mounted) return;

      final computerState = (computer.state ?? 'running').toLowerCase();
      final isStopped = computerState == 'stopped' || computerState == 'gone';
      final isPaused = computerState == 'paused' || computerState == 'sleeping';

      if (isStopped) {
        final oldSession = _session;
        _session = null;
        if (oldSession != null) {
          unawaited(oldSession.dispose());
        }
      } else {
        if (_session == null) {
          final factory = ref.read(liveScreenSessionFactoryProvider);
          _session = factory(ref, computerId);
        }
        final activeSession = _session;
        if (activeSession is ApiLiveScreenSession) {
          unawaited(
            activeSession.open(capability: 'view').catchError((Object _) {
              // Keep screen mounted if WS upgrade fails during initial load;
              // explicit Take Over surfaces any connection error.
            }),
          );
        }
      }

      final HugoLiveStreamState streamState;
      if (isStopped) {
        streamState = HugoLiveStreamState.disconnected;
      } else if (isPaused) {
        streamState = HugoLiveStreamState.paused;
      } else {
        streamState = HugoLiveStreamState.live;
      }

      // Never auto-set `takenOver: true` on load even when a sign-in request
      // is already `taken_over`; control requires an explicit Take Over so the
      // live screen WebSocket acquires a fresh control fence and live view URL.
      state = state.copyWith(
        status: isStopped ? HugoScreenStatus.empty : HugoScreenStatus.ready,
        computer: computer,
        streamState: streamState,
        takenOver: false,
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
    _takeOverGen++;
    final hadLeaseOrInFlight =
        state.takenOver || _hasControlLease || _takeOverFuture != null;
    _takeOverFuture = null;
    if (hadLeaseOrInFlight) {
      unawaited(_releaseLease());
    }
    state = state.copyWith(
      status: HugoScreenStatus.loading,
      streamState: HugoLiveStreamState.connecting,
      takenOver: false,
      busySignIn: false,
      clearActiveLiveView: true,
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
          status: 'pending',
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
        // Match strictly on `request_id` (since `computer_id` is optional on
        // the event) so another computer's sign-in never drops this screen's
        // takeover lease.
        if (!state.signInRequests
            .any((SignInRequest r) => r.id == event.data.requestId)) {
          return;
        }
        final cancelledInFlightTakeover = _takeOverFuture != null;
        if (state.takenOver || _hasControlLease || cancelledInFlightTakeover) {
          _takeOverGen++;
          _takeOverFuture = null;
          unawaited(_releaseLease());
        }
        final mappedStatus =
            mapSignInEventStatusToRest(event.data.status ?? 'completed');
        final updated = state.signInRequests
            .map(
              (SignInRequest r) => r.id == event.data.requestId
                  ? r.copyWith(status: mappedStatus)
                  : r,
            )
            .toList(growable: false);
        state = state.copyWith(
          signInRequests: updated,
          takenOver: false,
          busySignIn: cancelledInFlightTakeover ? false : state.busySignIn,
          clearActiveLiveView: true,
          signInNotice: 'Sign-in $mappedStatus.',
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
  Future<void> takeOver() {
    if (state.takenOver || state.busySignIn || _takeOverFuture != null) {
      return _takeOverFuture ?? Future<void>.value();
    }
    final gen = ++_takeOverGen;
    final fut = _doTakeOver(gen);
    _takeOverFuture = fut;
    return fut.whenComplete(() {
      if (identical(_takeOverFuture, fut)) {
        _takeOverFuture = null;
      }
    });
  }

  Future<void> _doTakeOver(int gen) async {
    state = state.copyWith(busySignIn: true, clearActionError: true);

    var leaseAcquired = false;
    final session = _session;
    try {
      if (session != null) {
        await session.takeOver();
        leaseAcquired = true;
        if (ref.mounted && gen == _takeOverGen && identical(_session, session)) {
          _hasControlLease = true;
        }
      }
      if (!ref.mounted || gen != _takeOverGen) {
        if (leaseAcquired) {
          unawaited(_releaseCapturedLease(session, gen: gen));
        }
        return;
      }

      final activeReq = state.activeSignInRequest;
      var updatedRequests = state.signInRequests;
      String? liveViewUrl;
      DateTime? liveViewExpiresAt;

      final reqStatus = (activeReq?.status ?? '').toLowerCase();
      if (activeReq != null &&
          activeReq.id != null &&
          (reqStatus == 'pending' || reqStatus == 'taken_over')) {
        final response = await ref
            .read(hugoApiProvider)
            .getSigninApi()
            .takeOverSignIn(
              requestId: activeReq.id!,
              signInTakeOverInput: SignInTakeOverInput(
                refreshLiveView: reqStatus == 'taken_over' ? true : null,
              ),
              idempotencyKey: resolveIdempotencyKey(null),
            );
        if (!ref.mounted || gen != _takeOverGen) {
          if (leaseAcquired) {
            unawaited(_releaseCapturedLease(session, gen: gen));
          }
          return;
        }
        final updated = response.data;
        if (updated != null) {
          liveViewUrl = updated.liveViewUrl;
          liveViewExpiresAt = updated.liveViewExpiresAt;
          updatedRequests = state.signInRequests
              .map((SignInRequest r) => r.id == updated.id ? updated : r)
              .toList(growable: false);
        }
      }

      if (!ref.mounted || gen != _takeOverGen) {
        if (leaseAcquired) {
          unawaited(_releaseCapturedLease(session, gen: gen));
        }
        return;
      }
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
      if (leaseAcquired) {
        await _releaseCapturedLease(session, gen: gen);
      }
      if (!ref.mounted || gen != _takeOverGen) return;
      final apiError =
          error is DioException ? HugoApiException.fromDio(error) : error;
      final message = (apiError is HugoApiException && apiError.statusCode == 409)
          ? 'Takeover conflict (409) — lease is held elsewhere or cleared after server restart. Cancel the sign-in or refresh to retry.'
          : _describeError(apiError);
      state = state.copyWith(
        takenOver: false,
        busySignIn: false,
        actionError: message,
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
    final cancelledInFlightTakeover = _takeOverFuture != null;
    if (!state.takenOver && !_hasControlLease && !cancelledInFlightTakeover) {
      return;
    }
    final handBackGen = ++_takeOverGen;
    _takeOverFuture = null;
    final session = _session;
    try {
      await session?.handBack();
      if (identical(_session, session) && handBackGen == _takeOverGen) {
        _hasControlLease = false;
      }
      if (!ref.mounted || handBackGen != _takeOverGen) return;
      state = state.copyWith(
        takenOver: false,
        busySignIn: cancelledInFlightTakeover ? false : state.busySignIn,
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
      if (!ref.mounted || handBackGen != _takeOverGen) return;
      state = state.copyWith(
        busySignIn: cancelledInFlightTakeover ? false : state.busySignIn,
        actionError: _describeError(error),
      );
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
      if (!ref.mounted) return;
      if (state.takenOver || _hasControlLease) {
        await _releaseLease();
      }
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
      if (!ref.mounted) return;
      if (state.takenOver || _hasControlLease) {
        await _releaseLease();
      }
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

final liveComputerControllerProvider = NotifierProvider.autoDispose.family<
    LiveComputerController, LiveComputerState, String>(
  LiveComputerController.new,
);
