import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:math';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/events.gen.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:meta/meta.dart';

import '../data/api_provider.dart';
import '../data/cache/cursor_store.dart';
import '../data/cache/db.dart';
import '../data/logging.dart';

export '../data/cache/cursor_store.dart';
export '../data/reducers/run_reducer.dart';

/// Lifecycle states for the single application WebSocket stream.
enum EventStreamStatus {
  disconnected,
  connecting,
  connected,
  reconnecting,
  closed,
}

/// Structured server-side error frame delivered over `/api/v1/events` without
/// terminating the WebSocket (`API-EVENTS`).
@immutable
class EventStreamServerError {
  const EventStreamServerError({
    required this.code,
    required this.message,
    this.streamKey,
  });

  final String code;
  final String message;
  final String? streamKey;

  @override
  String toString() =>
      'EventStreamServerError(code: $code, message: $message, streamKey: $streamKey)';
}

/// Logical subscription scope sent in WebSocket `subscribe` / `unsubscribe`
/// frames (`docs/spec/DESIGN.md` §8).
@immutable
class EventSubscriptionScope {
  const EventSubscriptionScope({
    this.accountId,
    this.botId,
    this.conversationId,
  });

  const EventSubscriptionScope.bot(String this.botId)
      : conversationId = null,
        accountId = null;

  const EventSubscriptionScope.conversation(String this.conversationId)
      : botId = null,
        accountId = null;

  const EventSubscriptionScope.account(String this.accountId)
      : botId = null,
        conversationId = null;

  final String? accountId;
  final String? botId;
  final String? conversationId;

  String get streamKey {
    if (conversationId != null && conversationId!.isNotEmpty) {
      return 'conversation:$conversationId';
    }
    if (botId != null && botId!.isNotEmpty) {
      return 'bot:$botId';
    }
    if (accountId != null && accountId!.isNotEmpty) {
      return 'account:$accountId';
    }
    return 'all';
  }

  bool matches(HugoEvent event) {
    if (conversationId != null && conversationId!.isNotEmpty) {
      if (event.conversationId != conversationId) {
        if (event is MessageCreatedEvent &&
            event.data.conversationId == conversationId) {
          return true;
        }
        return false;
      }
      return true;
    }
    if (botId != null && botId!.isNotEmpty) {
      if (event.botId == botId) return true;
      if (event is BotPresenceEvent && event.data.botId == botId) return true;
      return false;
    }
    if (accountId != null && accountId!.isNotEmpty) {
      return event.accountId == accountId;
    }
    return true;
  }

  Map<String, Object?> toSubscribeFrame(int since) => <String, Object?>{
        'type': 'subscribe',
        if (accountId != null && accountId!.isNotEmpty) 'account_id': accountId,
        if (botId != null && botId!.isNotEmpty) 'bot_id': botId,
        if (conversationId != null && conversationId!.isNotEmpty)
          'conversation_id': conversationId,
        'since': since,
      };

  Map<String, Object?> toUnsubscribeFrame() => <String, Object?>{
        'type': 'unsubscribe',
        if (accountId != null && accountId!.isNotEmpty) 'account_id': accountId,
        if (botId != null && botId!.isNotEmpty) 'bot_id': botId,
        if (conversationId != null && conversationId!.isNotEmpty)
          'conversation_id': conversationId,
      };

  @override
  bool operator ==(Object other) =>
      identical(this, other) ||
      other is EventSubscriptionScope &&
          other.accountId == accountId &&
          other.botId == botId &&
          other.conversationId == conversationId;

  @override
  int get hashCode => Object.hash(accountId, botId, conversationId);

  @override
  String toString() => 'EventSubscriptionScope($streamKey)';
}

/// Minimal WebSocket channel interface allowing `dart:io` sockets in production
/// and deterministic mock sockets in tests.
abstract interface class EventSocketChannel {
  Stream<dynamic> get stream;
  void send(String data);
  Future<void> close([int? code, String? reason]);
}

class IoEventSocketChannel implements EventSocketChannel {
  IoEventSocketChannel(this._socket, this._httpClient);

  final WebSocket _socket;
  final HttpClient _httpClient;

  @override
  Stream<dynamic> get stream => _socket;

  @override
  void send(String data) {
    if (_socket.readyState == WebSocket.open) {
      _socket.add(data);
    }
  }

  @override
  Future<void> close([int? code, String? reason]) async {
    try {
      await _socket.close(code, reason);
    } finally {
      _httpClient.close(force: true);
    }
  }
}

typedef EventSocketConnector = Future<EventSocketChannel> Function(
  Uri uri,
  Map<String, String> headers,
);

/// Default `dart:io` WebSocket connector supporting both cloud `wss://` and
/// local `hugod` POSIX Unix domain sockets.
EventSocketConnector createIoEventSocketConnector(HugoEndpoint endpoint) {
  return (Uri uri, Map<String, String> headers) async {
    final client = createHugoHttpClient(endpoint);
    try {
      final ws = await WebSocket.connect(
        uri.toString(),
        headers: headers,
        customClient: client,
      );
      return IoEventSocketChannel(ws, client);
    } catch (_) {
      client.close(force: true);
      rethrow;
    }
  };
}

/// Exponential backoff policy for WebSocket reconnects.
@immutable
class ReconnectPolicy {
  const ReconnectPolicy({
    this.initialDelay = const Duration(milliseconds: 500),
    this.maxDelay = const Duration(seconds: 30),
    this.multiplier = 2.0,
    this.maxJitterMs = 0,
  });

  final Duration initialDelay;
  final Duration maxDelay;
  final double multiplier;
  final int maxJitterMs;

  Duration delayForAttempt(int attempt, {Random? random}) {
    final exponent = attempt < 1 ? 0 : attempt - 1;
    final scaledMs = (initialDelay.inMilliseconds * pow(multiplier, exponent))
        .round()
        .clamp(initialDelay.inMilliseconds, maxDelay.inMilliseconds);
    var totalMs = scaledMs;
    if (maxJitterMs > 0 && random != null) {
      totalMs = (scaledMs + random.nextInt(maxJitterMs + 1))
          .clamp(initialDelay.inMilliseconds, maxDelay.inMilliseconds);
    }
    return Duration(milliseconds: totalMs);
  }
}

/// Cancellable delay function used between reconnect attempts.
typedef ReconnectWaiter = Future<bool> Function(
  Duration delay,
  Future<void> cancelSignal,
);

Future<bool> defaultReconnectWaiter(
  Duration delay,
  Future<void> cancelSignal,
) {
  final completer = Completer<bool>();
  Timer? timer;
  timer = Timer(delay, () {
    if (!completer.isCompleted) {
      completer.complete(true);
    }
  });
  cancelSignal.then((_) {
    timer?.cancel();
    if (!completer.isCompleted) {
      completer.complete(false);
    }
  });
  return completer.future;
}

typedef CacheSyncCallback = Future<void> Function(HugoEvent event);

/// Single application-wide WebSocket client with exponential-backoff
/// auto-reconnect, durable `since` cursor resume, `(device_id, seq)`
/// deduplication, Drift cache hydration, and fan-out to Riverpod providers.
class EventStreamClient {
  EventStreamClient({
    required this.endpoint,
    required this.tokenStore,
    required this.cursorStore,
    required this.connector,
    this.localTokenReader = defaultLocalTokenReader,
    this.reconnectPolicy = const ReconnectPolicy(),
    this.waitForReconnect = defaultReconnectWaiter,
    this.onCacheSync,
    this.eventEmitter,
    this.onStatusChanged,
    Random? random,
  }) : _random = random ?? Random();

  final HugoEndpoint endpoint;
  final AuthTokenStore tokenStore;
  final EventCursorStore cursorStore;
  final EventSocketConnector connector;
  final LocalTokenReader localTokenReader;
  final ReconnectPolicy reconnectPolicy;
  final ReconnectWaiter waitForReconnect;
  final CacheSyncCallback? onCacheSync;
  final HugoDataEventEmitter? eventEmitter;
  final void Function(EventStreamStatus status)? onStatusChanged;
  final Random _random;

  final StreamController<HugoEvent> _eventsController =
      StreamController<HugoEvent>.broadcast();
  final StreamController<EventStreamStatus> _statusController =
      StreamController<EventStreamStatus>.broadcast();
  final StreamController<EventStreamServerError> _serverErrorsController =
      StreamController<EventStreamServerError>.broadcast();

  final Map<EventSubscriptionScope, int> _scopeRefCounts =
      <EventSubscriptionScope, int>{};
  final Set<EventSubscriptionScope> _subscribedOnSocket =
      <EventSubscriptionScope>{};
  final Set<String> _globalSeenKeys = <String>{};
  final Map<String, int> _globalFloorByDevice = <String, int>{};
  static const int _maxGlobalSeenKeys = 8192;

  EventSocketChannel? _channel;
  StreamSubscription<dynamic>? _channelSub;
  Completer<void>? _waitCancel;
  EventStreamStatus _status = EventStreamStatus.disconnected;
  int _generation = 0;
  int _reconnectAttempt = 0;
  int _connectionCount = 0;
  bool _loopRunning = false;
  bool _disposed = false;

  EventStreamStatus get status => _status;
  int get connectionCount => _connectionCount;
  Stream<HugoEvent> get events => _eventsController.stream;
  Stream<EventStreamStatus> get statusStream => _statusController.stream;
  Stream<EventStreamServerError> get serverErrors =>
      _serverErrorsController.stream;

  /// Ensures the single WebSocket connection loop is active.
  void connect() {
    if (_disposed || _loopRunning) return;
    _loopRunning = true;
    unawaited(_connectionLoop());
  }

  /// Interrupts any backoff wait and triggers an immediate reconnect.
  void reconnectNow() {
    if (_disposed) return;
    _cancelWait();
    if (!_loopRunning) {
      connect();
    }
  }

  /// Subscribes to events matching [scope], sharing the single underlying
  /// WebSocket connection across all callers and sending `subscribe` with the
  /// persisted `since` cursor.
  Stream<HugoEvent> subscribe(EventSubscriptionScope scope) {
    late final StreamController<HugoEvent> controller;
    StreamSubscription<HugoEvent>? upstreamSub;

    controller = StreamController<HugoEvent>(
      onListen: () {
        if (_disposed) {
          controller.close();
          return;
        }
        final prev = _scopeRefCounts[scope] ?? 0;
        _scopeRefCounts[scope] = prev + 1;
        upstreamSub = _eventsController.stream
            .where(scope.matches)
            .listen(controller.add, onError: controller.addError);

        if (prev == 0) {
          unawaited(_activateScope(scope));
        }
        connect();
      },
      onCancel: () async {
        await upstreamSub?.cancel();
        upstreamSub = null;
        final current = _scopeRefCounts[scope] ?? 0;
        if (current <= 1) {
          _scopeRefCounts.remove(scope);
          _subscribedOnSocket.remove(scope);
          _sendFrame(scope.toUnsubscribeFrame());
        } else {
          _scopeRefCounts[scope] = current - 1;
        }
      },
    );

    return controller.stream;
  }

  Future<void> _activateScope(EventSubscriptionScope scope) async {
    final since = await cursorStore.loadSince(scope.streamKey);
    if (_disposed || !_scopeRefCounts.containsKey(scope)) return;
    if (_status == EventStreamStatus.connected &&
        _subscribedOnSocket.add(scope)) {
      _sendFrame(scope.toSubscribeFrame(since));
    }
  }

  Future<void> _connectionLoop() async {
    while (!_disposed) {
      final gen = ++_generation;
      final isReconnect = _connectionCount > 0;
      _setStatus(
        isReconnect
            ? EventStreamStatus.reconnecting
            : EventStreamStatus.connecting,
      );

      final done = Completer<void>();
      try {
        final headers = await _buildAuthHeaders();
        if (_disposed) break;

        final channel = await connector(endpoint.wsUri, headers);
        if (_disposed || gen != _generation) {
          await channel.close();
          break;
        }

        _channel = channel;
        _connectionCount++;
        _reconnectAttempt = 0;
        _setStatus(EventStreamStatus.connected);

        eventEmitter?.info(
          msg: isReconnect
              ? 'event stream reconnected'
              : 'event stream connected',
          outcome: isReconnect ? 'ws_reconnected' : 'ws_connected',
        );

        await _resubscribeAllScopes();

        _channelSub = channel.stream.listen(
          _handleRawFrame,
          onError: (_) {
            if (!done.isCompleted) done.complete();
          },
          onDone: () {
            if (!done.isCompleted) done.complete();
          },
          cancelOnError: true,
        );

        await done.future;
      } catch (_) {
        // Connect failure falls through to backoff reconnect below.
      } finally {
        await _cleanupActiveSocket();
      }

      if (_disposed) break;

      _reconnectAttempt++;
      _setStatus(EventStreamStatus.reconnecting);
      final delay = reconnectPolicy.delayForAttempt(
        _reconnectAttempt,
        random: _random,
      );
      final cancel = Completer<void>();
      _waitCancel = cancel;
      await waitForReconnect(delay, cancel.future);
      if (identical(_waitCancel, cancel)) {
        _waitCancel = null;
      }
    }

    _loopRunning = false;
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

  Future<void> _resubscribeAllScopes() async {
    final scopes = _scopeRefCounts.keys.toList(growable: false);
    for (final scope in scopes) {
      final since = await cursorStore.loadSince(scope.streamKey);
      if (_disposed || _status != EventStreamStatus.connected) return;
      if (_scopeRefCounts.containsKey(scope) &&
          _subscribedOnSocket.add(scope)) {
        _sendFrame(scope.toSubscribeFrame(since));
      }
    }
  }

  void _handleRawFrame(dynamic raw) {
    if (_disposed) return;

    String text;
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
    } on FormatException {
      eventEmitter?.warn(
        msg: 'malformed json frame ignored',
        outcome: 'ws_frame_malformed',
      );
      return;
    }
    if (decoded is! Map) return;
    final map = Map<String, dynamic>.from(decoded);
    final frameType = map['type'];

    if (frameType == 'ping') {
      _sendFrame(const <String, Object?>{'type': 'pong'});
      return;
    }
    if (frameType == 'pong' ||
        frameType == 'subscribed' ||
        frameType == 'unsubscribed') {
      return;
    }
    if (frameType == 'error') {
      final code = map['code'] is String ? map['code'] as String : 'error';
      final message =
          map['message'] is String ? map['message'] as String : 'stream error';
      final streamKey =
          map['stream_key'] is String ? map['stream_key'] as String : null;
      if (!_serverErrorsController.isClosed) {
        _serverErrorsController.add(
          EventStreamServerError(
            code: code,
            message: message,
            streamKey: streamKey,
          ),
        );
      }
      return;
    }

    late final HugoEvent event;
    try {
      event = HugoEvent.fromJson(map);
    } on UnknownEventException {
      eventEmitter?.warn(
        msg: 'unknown event type ignored',
        outcome: 'ws_event_unknown',
      );
      return;
    } on FormatException {
      eventEmitter?.warn(
        msg: 'invalid event payload ignored',
        outcome: 'ws_event_invalid',
      );
      return;
    }

    // Advance cursors for every active scope matching this event as well as
    // its canonical scope so any reconnect resumes past this seq.
    final keysToAdvance = <String>{
      _canonicalStreamKey(event),
      for (final scope in _scopeRefCounts.keys)
        if (scope.matches(event)) scope.streamKey,
    };
    var acceptedByAnyScope = false;
    for (final key in keysToAdvance) {
      if (cursorStore.acceptAndRecord(
        streamKey: key,
        accountId: event.accountId,
        deviceId: event.deviceId,
        seq: event.seq,
        fence: event.fence,
      )) {
        acceptedByAnyScope = true;
      }
    }
    if (!acceptedByAnyScope || !_acceptGlobalDedup(event)) {
      return;
    }

    final sync = onCacheSync;
    if (sync != null) {
      unawaited(sync(event));
    }

    if (!_eventsController.isClosed) {
      _eventsController.add(event);
    }
  }

  bool _acceptGlobalDedup(HugoEvent event) {
    final key = '${event.deviceId}:${event.seq}';
    final floor = _globalFloorByDevice[event.deviceId] ?? -1;
    if (_globalSeenKeys.contains(key) || event.seq <= floor) {
      return false;
    }
    _globalSeenKeys.add(key);
    if (_globalSeenKeys.length > _maxGlobalSeenKeys) {
      final newFloor = event.seq - (_maxGlobalSeenKeys ~/ 4);
      if (newFloor > floor) {
        final prefix = '${event.deviceId}:';
        _globalSeenKeys.removeWhere((entry) {
          if (!entry.startsWith(prefix)) return false;
          final parsed = int.tryParse(entry.substring(prefix.length));
          return parsed != null && parsed <= newFloor;
        });
        _globalFloorByDevice[event.deviceId] = newFloor;
      }
    }
    return true;
  }

  static String _canonicalStreamKey(HugoEvent event) {
    if (event.conversationId != null && event.conversationId!.isNotEmpty) {
      return 'conversation:${event.conversationId}';
    }
    if (event is MessageCreatedEvent &&
        event.data.conversationId != null &&
        event.data.conversationId!.isNotEmpty) {
      return 'conversation:${event.data.conversationId}';
    }
    if (event.botId != null && event.botId!.isNotEmpty) {
      return 'bot:${event.botId}';
    }
    if (event is BotPresenceEvent && event.data.botId.isNotEmpty) {
      return 'bot:${event.data.botId}';
    }
    return 'account:${event.accountId}';
  }

  void _sendFrame(Map<String, Object?> frame) {
    final ch = _channel;
    if (ch == null || _status != EventStreamStatus.connected) return;
    ch.send(jsonEncode(frame));
  }

  void _setStatus(EventStreamStatus next) {
    if (_status == next) return;
    _status = next;
    if (!_statusController.isClosed) {
      _statusController.add(next);
    }
    onStatusChanged?.call(next);
  }

  void _cancelWait() {
    final cancel = _waitCancel;
    if (cancel != null && !cancel.isCompleted) {
      cancel.complete();
    }
    _waitCancel = null;
  }

  Future<void> _cleanupActiveSocket() async {
    _subscribedOnSocket.clear();
    final sub = _channelSub;
    _channelSub = null;
    await sub?.cancel();
    final ch = _channel;
    _channel = null;
    if (ch != null) {
      try {
        await ch.close();
      } catch (_) {}
    }
  }

  Future<void> dispose() async {
    if (_disposed) return;
    _disposed = true;
    _generation++;
    _cancelWait();
    _setStatus(EventStreamStatus.closed);
    await _cleanupActiveSocket();
    await _eventsController.close();
    await _statusController.close();
    await _serverErrorsController.close();
  }
}

/// Synchronizes domain events received over the WebSocket into [HugoCacheDb]
/// so offline views stay current.
Future<void> syncEventToCacheDb(HugoCacheDb db, HugoEvent event) async {
  switch (event) {
    case MessageCreatedEvent():
      final convId = event.conversationId ?? event.data.conversationId;
      if (convId == null || convId.isEmpty) return;
      final createdAt = event.data.createdAt != null
          ? DateTime.tryParse(event.data.createdAt!)?.toUtc()
          : null;
      await db.upsertMessage(
        id: event.data.id,
        accountId: event.accountId,
        conversationId: convId,
        role: event.data.role,
        blocks: event.data.blocks,
        runId: event.runId ?? event.data.runId,
        seq: event.seq,
        createdAt: createdAt ?? event.at.toUtc(),
      );
    case ApprovalRequestedEvent():
      await db.upsertApproval(
        Approval(
          id: event.data.id,
          runId: event.runId,
          toolCallId: event.data.toolCallId,
          kind: event.data.kind,
          summary: event.data.summary,
          detail: event.data.detail,
          status: 'pending',
          createdAt: event.at.toUtc(),
        ),
        accountId: event.accountId,
      );
    case ApprovalAnsweredEvent():
      final existing = await db.getApproval(
        event.data.id,
        accountId: event.accountId,
      );
      final answeredAt = event.data.answeredAt != null
          ? DateTime.tryParse(event.data.answeredAt!)?.toUtc()
          : event.at.toUtc();
      await db.upsertApproval(
        (existing ??
                Approval(
                  id: event.data.id,
                  runId: event.runId,
                  kind: event.data.kind,
                  summary: event.data.summary,
                ))
            .copyWith(
          status: 'answered',
          answer: event.data.answer,
          answeredBy: event.data.answeredBy,
          answeredAt: answeredAt,
        ),
        accountId: event.accountId,
      );
    case BotPresenceEvent():
      await db.updateBotPresence(
        botId: event.data.botId,
        accountId: event.accountId,
        online: event.data.online,
        state: event.data.state,
        at: event.at.toUtc(),
      );
    default:
      break;
  }
}

bool _isRunLifecycleEvent(HugoEvent event) {
  return switch (event) {
    RunStartedEvent() ||
    RunDeltaEvent() ||
    RunFinishedEvent() ||
    RunFailedEvent() ||
    RunCancelledEvent() ||
    RunInterruptedEvent() ||
    ToolStartedEvent() ||
    ToolFinishedEvent() ||
    MessageCreatedEvent() ||
    ApprovalRequestedEvent() ||
    ApprovalAnsweredEvent() ||
    QuestionAskedEvent() ||
    QuestionAnsweredEvent() ||
    SigninRequestedEvent() ||
    SigninFinishedEvent() =>
      true,
    _ => false,
  };
}

// -----------------------------------------------------------------------------
// Riverpod 3 Fan-Out Providers (single WebSocket per ProviderContainer)
// -----------------------------------------------------------------------------

final eventSocketConnectorProvider = Provider<EventSocketConnector>((ref) {
  return createIoEventSocketConnector(ref.watch(hugoEndpointProvider));
});

final eventReconnectPolicyProvider = Provider<ReconnectPolicy>(
  (ref) => const ReconnectPolicy(),
);

final eventReconnectWaiterProvider = Provider<ReconnectWaiter>(
  (ref) => defaultReconnectWaiter,
);

final eventStreamClientProvider = Provider<EventStreamClient>((ref) {
  final db = ref.watch(hugoCacheDbProvider);
  final client = EventStreamClient(
    endpoint: ref.watch(hugoEndpointProvider),
    tokenStore: ref.watch(authTokenStoreProvider),
    cursorStore: ref.watch(eventCursorStoreProvider),
    connector: ref.watch(eventSocketConnectorProvider),
    localTokenReader: ref.watch(localTokenReaderProvider),
    reconnectPolicy: ref.watch(eventReconnectPolicyProvider),
    waitForReconnect: ref.watch(eventReconnectWaiterProvider),
    onCacheSync: (event) => syncEventToCacheDb(db, event),
    eventEmitter: ref.watch(hugoDataEventEmitterProvider),
  );
  ref.onDispose(() {
    unawaited(client.dispose());
  });
  return client;
});

final eventStreamStatusProvider = StreamProvider<EventStreamStatus>((ref) {
  final client = ref.watch(eventStreamClientProvider);
  return client.statusStream;
});

final allEventsProvider = StreamProvider<HugoEvent>((ref) {
  final client = ref.watch(eventStreamClientProvider);
  return client.events;
});

final botEventsProvider =
    StreamProvider.autoDispose.family<HugoEvent, String>((ref, botId) {
  final client = ref.watch(eventStreamClientProvider);
  return client.subscribe(EventSubscriptionScope.bot(botId));
});

final conversationEventsProvider =
    StreamProvider.autoDispose.family<HugoEvent, String>((ref, conversationId) {
  final client = ref.watch(eventStreamClientProvider);
  return client.subscribe(EventSubscriptionScope.conversation(conversationId));
});

final runEventsProvider =
    StreamProvider.autoDispose.family<HugoEvent, String>((ref, conversationId) {
  final client = ref.watch(eventStreamClientProvider);
  return client
      .subscribe(EventSubscriptionScope.conversation(conversationId))
      .where(_isRunLifecycleEvent);
});
