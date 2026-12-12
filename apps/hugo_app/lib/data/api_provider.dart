import 'dart:async';
import 'dart:io';

import 'package:dio/dio.dart';
import 'package:dio/io.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:meta/meta.dart';
import 'package:path/path.dart' as p;
import 'package:uuid/uuid.dart';

import 'logging.dart';

/// Extra key used to pass raw message item maps alongside `ConversationsApi.listMessages`
/// until `API-CONVERSATIONS` replaces the placeholder `Conversation` response schema.
const String kRawMessageItemsExtraKey = '_hugoRawMessageItems';

/// Transport mode selected for HUGO API and WebSocket calls.
enum HugoEndpointMode {
  localSocket,
  localLoopback,
  cloud,
}

/// Active HUGO API and realtime endpoint configuration.
@immutable
class HugoEndpoint {
  const HugoEndpoint({
    required this.mode,
    required this.baseUri,
    required this.wsUri,
    this.unixSocketPath,
  });

  factory HugoEndpoint.cloud([Uri? baseUri]) {
    final resolvedBase = baseUri ?? defaultCloudBaseUri();
    return HugoEndpoint(
      mode: HugoEndpointMode.cloud,
      baseUri: resolvedBase,
      wsUri: deriveEventStreamUri(resolvedBase),
    );
  }

  factory HugoEndpoint.localSocket(String socketPath) {
    final base = Uri.parse('http://hugod.local');
    return HugoEndpoint(
      mode: HugoEndpointMode.localSocket,
      baseUri: base,
      wsUri: Uri.parse('ws://hugod.local/api/v1/events'),
      unixSocketPath: socketPath,
    );
  }

  factory HugoEndpoint.localLoopback(Uri baseUri) {
    return HugoEndpoint(
      mode: HugoEndpointMode.localLoopback,
      baseUri: baseUri,
      wsUri: deriveEventStreamUri(baseUri),
    );
  }

  final HugoEndpointMode mode;
  final Uri baseUri;
  final Uri wsUri;
  final String? unixSocketPath;

  bool get isLocal =>
      mode == HugoEndpointMode.localSocket ||
      mode == HugoEndpointMode.localLoopback;

  static Uri defaultCloudBaseUri({Map<String, String>? env}) {
    const compileTimeBase = String.fromEnvironment('HUGO_API_BASE_URL');
    final envBase = (env ?? Platform.environment)['HUGO_API_BASE_URL']?.trim();
    final raw = (envBase != null && envBase.isNotEmpty)
        ? envBase
        : (compileTimeBase.isNotEmpty ? compileTimeBase : HugoApi.basePath);
    return Uri.parse(raw);
  }

  static Uri deriveEventStreamUri(Uri baseUri) {
    final scheme = baseUri.scheme == 'https' ? 'wss' : 'ws';
    return baseUri.replace(
      scheme: scheme,
      path: '/api/v1/events',
      query: null,
      fragment: null,
    );
  }

  @override
  bool operator ==(Object other) =>
      identical(this, other) ||
      other is HugoEndpoint &&
          other.mode == mode &&
          other.baseUri == baseUri &&
          other.wsUri == wsUri &&
          other.unixSocketPath == unixSocketPath;

  @override
  int get hashCode => Object.hash(mode, baseUri, wsUri, unixSocketPath);

  @override
  String toString() =>
      'HugoEndpoint(mode: $mode, baseUri: $baseUri, unixSocketPath: $unixSocketPath)';
}

typedef LocalSocketProbe = Future<bool> Function(String socketPath);
typedef LocalTokenReader = Future<String?> Function();

/// Returns the default HUGO local data directory (`HUGO_DATA_DIR` or `~/.hugo`),
/// matching `internal/bot/app/app.go`.
String? defaultHugoDataDir({Map<String, String>? env}) {
  final environment = env ?? Platform.environment;
  final explicit = environment['HUGO_DATA_DIR']?.trim();
  if (explicit != null && explicit.isNotEmpty) {
    return explicit;
  }
  final home = environment['HOME']?.trim() ?? environment['USERPROFILE']?.trim();
  if (home == null || home.isEmpty) {
    return null;
  }
  return p.join(home, '.hugo');
}

/// Returns the default `hugod` Unix domain socket path (`HUGOD_SOCKET` or
/// `<dataDir>/hugod.sock`), matching `internal/bot/app/ipc/ipc_unix.go`.
///
/// Returns `null` when `HUGOD_SOCKET=none` or on platforms without POSIX
/// Unix domain sockets.
String? defaultHugodSocketPath({
  Map<String, String>? env,
  bool? supportsUnixSockets,
}) {
  final environment = env ?? Platform.environment;
  final explicit = environment['HUGOD_SOCKET']?.trim();
  if (explicit != null && explicit.isNotEmpty) {
    if (explicit.toLowerCase() == 'none') return null;
    return explicit;
  }
  final allowUnix = supportsUnixSockets ?? (Platform.isLinux || Platform.isMacOS);
  if (!allowUnix) return null;
  final dataDir = defaultHugoDataDir(env: environment);
  if (dataDir == null || dataDir.isEmpty) return null;
  return p.join(dataDir, 'hugod.sock');
}

/// Checks whether a local `hugod` Unix domain socket exists and accepts a
/// connection within [timeout].
Future<bool> probeUnixSocket(
  String socketPath, {
  Duration timeout = const Duration(milliseconds: 500),
}) async {
  if (socketPath.isEmpty) return false;
  if (FileSystemEntity.typeSync(socketPath) == FileSystemEntityType.notFound) {
    return false;
  }
  Socket? socket;
  try {
    socket = await Socket.connect(
      InternetAddress(socketPath, type: InternetAddressType.unix),
      0,
      timeout: timeout,
    );
    return true;
  } on SocketException {
    return false;
  } on OSError {
    return false;
  } on TimeoutException {
    return false;
  } finally {
    socket?.destroy();
  }
}

/// Resolves the active [HugoEndpoint]: selects the local `hugod` Unix domain
/// socket when present and reachable, otherwise falls back to `hugo-cloud`.
Future<HugoEndpoint> resolveHugoEndpoint({
  Uri? cloudBaseUri,
  String? socketPathOverride,
  Map<String, String>? env,
  LocalSocketProbe socketProbe = probeUnixSocket,
  bool? supportsUnixSockets,
}) async {
  final candidateSocket = socketPathOverride ??
      defaultHugodSocketPath(
        env: env,
        supportsUnixSockets: supportsUnixSockets,
      );
  if (candidateSocket != null && candidateSocket.isNotEmpty) {
    final reachable = await socketProbe(candidateSocket);
    if (reachable) {
      return HugoEndpoint.localSocket(candidateSocket);
    }
  }
  return HugoEndpoint.cloud(
    cloudBaseUri ?? HugoEndpoint.defaultCloudBaseUri(env: env),
  );
}

/// Reads the local `hugod` install token from `HUGOD_TOKEN` or the file
/// fallback under `<dataDir>/keychain/hugod_install_token` (`0600`).
Future<String?> defaultLocalTokenReader({Map<String, String>? env}) async {
  final environment = env ?? Platform.environment;
  final fromEnv = environment['HUGOD_TOKEN']?.trim();
  if (fromEnv != null && fromEnv.isNotEmpty) {
    return fromEnv;
  }
  final dataDir = defaultHugoDataDir(env: environment);
  if (dataDir == null || dataDir.isEmpty) return null;
  try {
    final file = File(p.join(dataDir, 'keychain', 'hugod_install_token'));
    if (!await file.exists()) return null;
    final raw = (await file.readAsString()).trim();
    return raw.isEmpty ? null : raw;
  } on FileSystemException {
    return null;
  }
}

/// Builds a `dart:io` [HttpClient] configured to dial [endpoint], routing over
/// the Unix domain socket when [endpoint.mode] is [HugoEndpointMode.localSocket].
HttpClient createHugoHttpClient(HugoEndpoint endpoint) {
  final client = HttpClient();
  if (endpoint.mode == HugoEndpointMode.localSocket &&
      endpoint.unixSocketPath != null &&
      endpoint.unixSocketPath!.isNotEmpty) {
    final socketPath = endpoint.unixSocketPath!;
    client.connectionFactory = (uri, proxyHost, proxyPort) async {
      final address = InternetAddress(socketPath, type: InternetAddressType.unix);
      return ConnectionTask.fromSocket(Socket.connect(address, 0), () {});
    };
  }
  return client;
}

/// Immutable cloud auth session tokens.
///
/// [toString] redacts all credential material so tokens cannot leak into logs
/// or error traces.
@immutable
class AuthSessionTokens {
  const AuthSessionTokens({
    required this.accessToken,
    this.refreshToken,
    this.expiresAt,
    this.accountId,
    this.sessionId,
  });

  final String accessToken;
  final String? refreshToken;
  final DateTime? expiresAt;
  final String? accountId;
  final String? sessionId;

  bool isExpiredOrExpiringSoon(
    DateTime now, {
    Duration skew = const Duration(seconds: 30),
  }) {
    final exp = expiresAt;
    if (exp == null) return false;
    return !exp.toUtc().isAfter(now.toUtc().add(skew));
  }

  AuthSessionTokens copyWith({
    String? accessToken,
    String? refreshToken,
    DateTime? expiresAt,
    String? accountId,
    String? sessionId,
  }) {
    return AuthSessionTokens(
      accessToken: accessToken ?? this.accessToken,
      refreshToken: refreshToken ?? this.refreshToken,
      expiresAt: expiresAt ?? this.expiresAt,
      accountId: accountId ?? this.accountId,
      sessionId: sessionId ?? this.sessionId,
    );
  }

  @override
  bool operator ==(Object other) =>
      identical(this, other) ||
      other is AuthSessionTokens &&
          other.accessToken == accessToken &&
          other.refreshToken == refreshToken &&
          other.expiresAt == expiresAt &&
          other.accountId == accountId &&
          other.sessionId == sessionId;

  @override
  int get hashCode =>
      Object.hash(accessToken, refreshToken, expiresAt, accountId, sessionId);

  @override
  String toString() =>
      'AuthSessionTokens(accountId: $accountId, '
      'hasAccessToken: ${accessToken.isNotEmpty}, '
      'hasRefreshToken: ${refreshToken != null && refreshToken!.isNotEmpty}, '
      'expiresAt: $expiresAt)';
}

/// Abstract credential store for cloud access and refresh tokens.
abstract interface class AuthTokenStore {
  Future<AuthSessionTokens?> read();
  Future<void> write(AuthSessionTokens tokens);
  Future<void> clear();
  Stream<AuthSessionTokens?> get changes;
}

class InMemoryAuthTokenStore implements AuthTokenStore {
  InMemoryAuthTokenStore([AuthSessionTokens? initial]) : _current = initial;

  AuthSessionTokens? _current;
  final StreamController<AuthSessionTokens?> _controller =
      StreamController<AuthSessionTokens?>.broadcast();

  @override
  Future<AuthSessionTokens?> read() async => _current;

  @override
  Future<void> write(AuthSessionTokens tokens) async {
    _current = tokens;
    if (!_controller.isClosed) {
      _controller.add(tokens);
    }
  }

  @override
  Future<void> clear() async {
    _current = null;
    if (!_controller.isClosed) {
      _controller.add(null);
    }
  }

  @override
  Stream<AuthSessionTokens?> get changes => _controller.stream;

  Future<void> dispose() => _controller.close();
}

/// Dio interceptor handling `X-Request-Id`, bearer / local install-token
/// attachment, proactive expiry refresh, and single-flight 401 refresh + retry.
class HugoAuthInterceptor extends Interceptor {
  HugoAuthInterceptor({
    required this.endpoint,
    required this.tokenStore,
    required this.localTokenReader,
    required this.refreshDio,
    required this.retryDio,
    this.eventEmitter,
    this.onSessionExpired,
    DateTime Function()? clock,
    this.refreshSkew = const Duration(seconds: 30),
    Uuid? uuid,
  })  : _refreshAuthApi = AuthApi(refreshDio),
        _clock = clock ?? DateTime.now,
        _uuid = uuid ?? const Uuid();

  static const String _retriedExtraKey = '_hugoAuthRetried';
  static const String _usedAccessTokenExtraKey = '_hugoUsedAccessToken';
  static final RegExp _messagesPathPattern =
      RegExp(r'^/api/v1/conversations/[^/]+/messages$');

  final HugoEndpoint endpoint;
  final AuthTokenStore tokenStore;
  final LocalTokenReader localTokenReader;
  final Dio refreshDio;
  final AuthApi _refreshAuthApi;
  final Dio retryDio;

  void close({bool force = false}) {
    refreshDio.close(force: force);
    retryDio.close(force: force);
  }
  final HugoDataEventEmitter? eventEmitter;
  final void Function()? onSessionExpired;
  final DateTime Function() _clock;
  final Duration refreshSkew;
  final Uuid _uuid;

  Completer<AuthSessionTokens?>? _refreshInFlight;

  @override
  Future<void> onRequest(
    RequestOptions options,
    RequestInterceptorHandler handler,
  ) async {
    options.headers.putIfAbsent('X-Request-Id', _uuid.v4);

    if (!_requiresAuth(options) || _hasExplicitAuthorization(options)) {
      handler.next(options);
      return;
    }

    if (endpoint.isLocal) {
      final localToken = await localTokenReader();
      if (localToken != null && localToken.isNotEmpty) {
        options.headers['Authorization'] = 'Bearer $localToken';
      }
      handler.next(options);
      return;
    }

    var tokens = await tokenStore.read();
    if (tokens != null &&
        tokens.isExpiredOrExpiringSoon(_clock(), skew: refreshSkew) &&
        tokens.refreshToken != null &&
        tokens.refreshToken!.isNotEmpty) {
      final refreshed = await _refreshSingleFlight(
        rejectedAccessToken: tokens.accessToken,
      );
      if (refreshed != null) {
        tokens = refreshed;
      }
    }

    if (tokens != null && tokens.accessToken.isNotEmpty) {
      options.headers['Authorization'] = 'Bearer ${tokens.accessToken}';
      options.extra[_usedAccessTokenExtraKey] = tokens.accessToken;
    }
    handler.next(options);
  }

  @override
  void onResponse(
    Response<dynamic> response,
    ResponseInterceptorHandler handler,
  ) {
    captureRawMessageItems(response);
    handler.next(response);
  }

  static void captureRawMessageItems(Response<dynamic> response) {
    final req = response.requestOptions;
    if (req.method.toUpperCase() == 'GET' &&
        _messagesPathPattern.hasMatch(req.path) &&
        response.data is Map) {
      final items = (response.data as Map)['items'];
      if (items is List) {
        final rawItems = <Map<String, Object?>>[];
        for (final entry in items) {
          if (entry is Map) {
            rawItems.add(Map<String, Object?>.from(entry));
          }
        }
        response.extra[kRawMessageItemsExtraKey] = rawItems;
      }
    }
  }

  @override
  Future<void> onError(
    DioException err,
    ErrorInterceptorHandler handler,
  ) async {
    final response = err.response;
    final options = err.requestOptions;

    if (endpoint.isLocal ||
        response?.statusCode != 401 ||
        options.extra[_retriedExtraKey] == true ||
        _isAuthPublicPath(options.path)) {
      handler.next(err);
      return;
    }

    final rejectedToken = options.extra[_usedAccessTokenExtraKey] as String?;
    final refreshed = await _refreshSingleFlight(
      rejectedAccessToken: rejectedToken,
    );
    if (refreshed == null || refreshed.accessToken.isEmpty) {
      handler.next(err);
      return;
    }

    final retryHeaders = Map<String, dynamic>.from(options.headers)
      ..['Authorization'] = 'Bearer ${refreshed.accessToken}';
    final retryExtra = Map<String, dynamic>.from(options.extra)
      ..[_retriedExtraKey] = true
      ..[_usedAccessTokenExtraKey] = refreshed.accessToken;

    final retryOptions = options.copyWith(
      headers: retryHeaders,
      extra: retryExtra,
    );

    try {
      final retried = await retryDio.fetch<dynamic>(retryOptions);
      captureRawMessageItems(retried);
      handler.resolve(retried);
    } on DioException catch (retryErr) {
      handler.next(retryErr);
    }
  }

  /// Refreshes the session using a single-flight mutex so concurrent 401s
  /// invoke `POST /api/v1/auth/refresh` exactly once.
  Future<AuthSessionTokens?> _refreshSingleFlight({
    String? rejectedAccessToken,
  }) async {
    final inFlight = _refreshInFlight;
    if (inFlight != null) {
      return inFlight.future;
    }

    final current = await tokenStore.read();
    if (current == null) return null;

    // If another request already rotated the token past what we sent, reuse it.
    if (rejectedAccessToken != null &&
        rejectedAccessToken.isNotEmpty &&
        current.accessToken.isNotEmpty &&
        current.accessToken != rejectedAccessToken) {
      return current;
    }

    final refreshToken = current.refreshToken;
    if (refreshToken == null || refreshToken.isEmpty) {
      return null;
    }

    final completer = Completer<AuthSessionTokens?>();
    _refreshInFlight = completer;

    try {
      final resp = await _refreshAuthApi.refreshSession(
        refreshSessionRequest: RefreshSessionRequest(
          refreshToken: refreshToken,
        ),
      );
      final session = resp.data;
      final parsed = parseRefreshedTokens(
        session == null ? null : Map<String, Object?>.from(session.toJson()),
        previous: current,
        now: _clock(),
      );
      if (parsed == null || parsed.accessToken.isEmpty) {
        await _handleRefreshFailure(accountId: current.accountId ?? '');
        completer.complete(null);
        return null;
      }
      await tokenStore.write(parsed);
      eventEmitter?.info(
        msg: 'auth session refreshed',
        outcome: 'auth_refresh_succeeded',
        accountId: parsed.accountId ?? current.accountId ?? '',
      );
      completer.complete(parsed);
      return parsed;
    } catch (_) {
      await _handleRefreshFailure(accountId: current.accountId ?? '');
      completer.complete(null);
      return null;
    } finally {
      if (identical(_refreshInFlight, completer)) {
        _refreshInFlight = null;
      }
    }
  }

  Future<void> _handleRefreshFailure({required String accountId}) async {
    await tokenStore.clear();
    eventEmitter?.warn(
      msg: 'auth session refresh failed',
      outcome: 'auth_refresh_failed',
      accountId: accountId,
    );
    onSessionExpired?.call();
  }

  static AuthSessionTokens? parseRefreshedTokens(
    Map<String, Object?>? body, {
    required AuthSessionTokens previous,
    required DateTime now,
  }) {
    if (body == null) return null;
    Map<String, Object?> source = body;
    final nested = body['session'];
    if (nested is Map) {
      source = Map<String, Object?>.from(nested);
    }

    final access = (source['access_token'] ?? source['token']) as String?;
    if (access == null || access.isEmpty) return null;

    final nextRefresh = source['refresh_token'] as String?;
    DateTime? expiresAt;
    final rawExpiresAt = source['expires_at'];
    if (rawExpiresAt is String && rawExpiresAt.isNotEmpty) {
      expiresAt = DateTime.tryParse(rawExpiresAt)?.toUtc();
    } else if (source['expires_in'] is num) {
      expiresAt = now
          .toUtc()
          .add(Duration(seconds: (source['expires_in'] as num).toInt()));
    }

    final accountId =
        (source['account_id'] ?? body['account_id']) as String? ??
            previous.accountId;
    final sessionId =
        (source['session_id'] ?? body['session_id']) as String? ??
            previous.sessionId;

    return AuthSessionTokens(
      accessToken: access,
      refreshToken: (nextRefresh != null && nextRefresh.isNotEmpty)
          ? nextRefresh
          : previous.refreshToken,
      expiresAt: expiresAt,
      accountId: accountId,
      sessionId: sessionId,
    );
  }

  static bool _requiresAuth(RequestOptions options) {
    final secure = options.extra['secure'];
    if (secure is List) {
      return secure.isNotEmpty;
    }
    return !_isAuthPublicPath(options.path);
  }

  static bool _hasExplicitAuthorization(RequestOptions options) {
    for (final entry in options.headers.entries) {
      if (entry.key.toLowerCase() == 'authorization' &&
          entry.value != null &&
          entry.value.toString().trim().isNotEmpty) {
        return true;
      }
    }
    return false;
  }

  static bool _isAuthPublicPath(String path) {
    return path == '/api/v1/auth/refresh' ||
        path == '/api/v1/auth/login' ||
        path == '/api/v1/auth/choose-account' ||
        path.startsWith('/api/v1/auth/sso/');
  }
}

/// Creates a [Dio] instance wired to [endpoint] and [HugoAuthInterceptor]
/// without duplicate default auth interceptors.
Dio createHugoDio({
  required HugoEndpoint endpoint,
  required AuthTokenStore tokenStore,
  LocalTokenReader localTokenReader = defaultLocalTokenReader,
  HugoDataEventEmitter? eventEmitter,
  void Function()? onSessionExpired,
  DateTime Function()? clock,
  Duration connectTimeout = const Duration(seconds: 10),
  Duration receiveTimeout = const Duration(seconds: 30),
  Duration sendTimeout = const Duration(seconds: 15),
  Duration refreshSkew = const Duration(seconds: 30),
}) {
  BaseOptions makeBaseOptions() => BaseOptions(
        baseUrl: endpoint.baseUri.toString(),
        connectTimeout: connectTimeout,
        receiveTimeout: receiveTimeout,
        sendTimeout: sendTimeout,
      );

  IOHttpClientAdapter makeAdapter() => IOHttpClientAdapter(
        createHttpClient: () => createHugoHttpClient(endpoint),
      );

  final dio = Dio(makeBaseOptions())..httpClientAdapter = makeAdapter();
  final refreshDio = Dio(makeBaseOptions())..httpClientAdapter = makeAdapter();
  final retryDio = Dio(makeBaseOptions())..httpClientAdapter = makeAdapter();

  final interceptor = HugoAuthInterceptor(
    endpoint: endpoint,
    tokenStore: tokenStore,
    localTokenReader: localTokenReader,
    refreshDio: refreshDio,
    retryDio: retryDio,
    eventEmitter: eventEmitter,
    onSessionExpired: onSessionExpired,
    clock: clock,
    refreshSkew: refreshSkew,
  );
  dio.interceptors.add(interceptor);
  return dio;
}

/// Builds a generated [HugoApi] client bound to [dio] without adding
/// conflicting default interceptors.
HugoApi createHugoApiClient(Dio dio) {
  return HugoApi(dio: dio, interceptors: const <Interceptor>[]);
}

// -----------------------------------------------------------------------------
// Riverpod 3 Providers
// -----------------------------------------------------------------------------

final authTokenStoreProvider = Provider<AuthTokenStore>((ref) {
  final store = InMemoryAuthTokenStore();
  ref.onDispose(store.dispose);
  return store;
});

final localTokenReaderProvider = Provider<LocalTokenReader>(
  (ref) => defaultLocalTokenReader,
);

final localSocketProbeProvider = Provider<LocalSocketProbe>(
  (ref) => probeUnixSocket,
);

/// Controls the active [HugoEndpoint] (`localSocket` when `hugod` is running,
/// otherwise `cloud`). `UIF-SIDECAR` can invoke [resolveAndApply] or
/// [setEndpoint] whenever the bundled daemon starts or stops.
class HugoEndpointController extends Notifier<HugoEndpoint> {
  @override
  HugoEndpoint build() => HugoEndpoint.cloud();

  void setEndpoint(HugoEndpoint endpoint) {
    state = endpoint;
  }

  Future<HugoEndpoint> resolveAndApply({
    Uri? cloudBaseUri,
    String? socketPathOverride,
    Map<String, String>? env,
    bool? supportsUnixSockets,
  }) async {
    final probe = ref.read(localSocketProbeProvider);
    final resolved = await resolveHugoEndpoint(
      cloudBaseUri: cloudBaseUri,
      socketPathOverride: socketPathOverride,
      env: env,
      socketProbe: probe,
      supportsUnixSockets: supportsUnixSockets,
    );
    state = resolved;
    ref.read(hugoDataEventEmitterProvider).info(
          msg: 'endpoint resolved',
          outcome: 'endpoint_${resolved.mode.name}',
          accountId: ref.read(activeAccountIdProvider),
        );
    return resolved;
  }
}

final hugoEndpointProvider =
    NotifierProvider<HugoEndpointController, HugoEndpoint>(
  HugoEndpointController.new,
);

/// Tracks the currently selected tenant `account_id` used to isolate local
/// Drift cache reads and writes.
class ActiveAccountIdController extends Notifier<String> {
  @override
  String build() => '';

  void setAccountId(String accountId) {
    state = accountId;
  }

  void clear() {
    state = '';
  }
}

final activeAccountIdProvider =
    NotifierProvider<ActiveAccountIdController, String>(
  ActiveAccountIdController.new,
);

/// Increments whenever cloud token refresh fails so `UIF-FL-SHELL` can
/// redirect to `/login`.
class SessionExpiredController extends Notifier<int> {
  @override
  int build() => 0;

  void notifyExpired() {
    state = state + 1;
  }
}

final sessionExpiredCounterProvider =
    NotifierProvider<SessionExpiredController, int>(
  SessionExpiredController.new,
);

final hugoDioProvider = Provider<Dio>((ref) {
  final endpoint = ref.watch(hugoEndpointProvider);
  final tokenStore = ref.watch(authTokenStoreProvider);
  final localTokenReader = ref.watch(localTokenReaderProvider);
  final eventEmitter = ref.watch(hugoDataEventEmitterProvider);
  final dio = createHugoDio(
    endpoint: endpoint,
    tokenStore: tokenStore,
    localTokenReader: localTokenReader,
    eventEmitter: eventEmitter,
    onSessionExpired: () {
      ref.read(sessionExpiredCounterProvider.notifier).notifyExpired();
    },
  );
  ref.onDispose(() {
    for (final interceptor in dio.interceptors) {
      if (interceptor is HugoAuthInterceptor) {
        interceptor.close(force: true);
      }
    }
    dio.close(force: true);
  });
  return dio;
});

final hugoApiProvider = Provider<HugoApi>((ref) {
  return createHugoApiClient(ref.watch(hugoDioProvider));
});
