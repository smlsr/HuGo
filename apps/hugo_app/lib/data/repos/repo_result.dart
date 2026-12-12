import 'dart:io';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:meta/meta.dart';
import 'package:uuid/uuid.dart';

import '../logging.dart';

/// Origin of a [CachedSnapshot] emission.
enum DataSource {
  cache,
  network,
}

/// Application-wide network connectivity state observed by data repositories.
enum ConnectivityStatus {
  online,
  offline,
}

/// Snapshot emitted by cache-first-then-network repositories.
@immutable
class CachedSnapshot<T> {
  const CachedSnapshot({
    required this.data,
    required this.source,
    this.isOffline = false,
    this.isStale = false,
    this.lastSyncedAt,
    this.nextCursor,
    this.refreshError,
  });

  final T data;
  final DataSource source;
  final bool isOffline;
  final bool isStale;
  final DateTime? lastSyncedAt;
  final String? nextCursor;
  final Object? refreshError;

  String? get offlineBannerMessage =>
      isOffline ? 'Offline — showing cached data' : null;

  @override
  bool operator ==(Object other) =>
      identical(this, other) ||
      other is CachedSnapshot<T> &&
          other.data == data &&
          other.source == source &&
          other.isOffline == isOffline &&
          other.isStale == isStale &&
          other.lastSyncedAt == lastSyncedAt &&
          other.nextCursor == nextCursor;

  @override
  int get hashCode =>
      Object.hash(data, source, isOffline, isStale, lastSyncedAt, nextCursor);
}

/// Typed network response payload paired with an optional pagination cursor.
@immutable
class NetworkPage<T> {
  const NetworkPage(this.data, {this.nextCursor});

  final T data;
  final String? nextCursor;
}

/// Structured API exception wrapping an RFC 9457 [Problem] payload when
/// returned by the server, without leaking credentials or raw auth headers.
class HugoApiException implements Exception {
  const HugoApiException({
    required this.message,
    this.statusCode,
    this.problem,
    this.isOffline = false,
  });

  factory HugoApiException.fromDio(DioException err) {
    final status = err.response?.statusCode;
    final problem = tryParseProblem(err.response?.data);
    final offline = isNetworkOfflineError(err);
    return HugoApiException(
      message: problem?.detail ??
          problem?.title ??
          (offline ? 'network unreachable' : 'request failed'),
      statusCode: status,
      problem: problem,
      isOffline: offline,
    );
  }

  final String message;
  final int? statusCode;
  final Problem? problem;
  final bool isOffline;

  String? get code => problem?.code;

  @override
  String toString() =>
      'HugoApiException(statusCode: $statusCode, code: $code, '
      'isOffline: $isOffline, message: $message)';
}

/// Attempts to parse an RFC 9457 [Problem] from a Dio response body.
Problem? tryParseProblem(Object? data) {
  if (data is! Map) return null;
  try {
    return Problem.fromJson(Map<String, dynamic>.from(data));
  } catch (_) {
    return null;
  }
}

/// Returns `true` when [error] indicates the network or upstream bot is
/// unreachable, and `false` for authoritative HTTP responses such as 401/403/404.
bool isNetworkOfflineError(Object error) {
  if (error is SocketException) return true;
  if (error is HugoApiException) return error.isOffline;
  if (error is DioException) {
    switch (error.type) {
      case DioExceptionType.connectionError:
      case DioExceptionType.connectionTimeout:
      case DioExceptionType.receiveTimeout:
      case DioExceptionType.sendTimeout:
        return true;
      case DioExceptionType.badResponse:
        final status = error.response?.statusCode;
        if (status == 503) {
          final problem = tryParseProblem(error.response?.data);
          return problem == null ||
              problem.code == 'bot_offline' ||
              problem.code == 'FLEET_UNAVAILABLE' ||
              problem.code == 'service_unavailable';
        }
        return false;
      case DioExceptionType.unknown:
        return error.error is SocketException ||
            error.error is HttpException ||
            error.error is HandshakeException;
      case DioExceptionType.badCertificate:
      case DioExceptionType.cancel:
      case DioExceptionType.transformTimeout:
        return false;
    }
  }
  return false;
}

const Uuid _idempotencyUuid = Uuid();

/// Ensures every mutation carries an `Idempotency-Key` safe for retries.
String resolveIdempotencyKey(String? provided) {
  if (provided != null && provided.trim().isNotEmpty) {
    return provided.trim();
  }
  return _idempotencyUuid.v4();
}

/// Shared cache-first-then-network stream runner used by all read repositories.
///
/// 1. Immediately yields the locally cached value (`DataSource.cache`).
/// 2. Fetches from the network, persists the fresh payload, and yields it
///    (`DataSource.network`).
/// 3. If the network is unreachable ([isNetworkOfflineError]), preserves the
///    cached value and yields an offline snapshot (`isOffline: true`) instead
///    of crashing the screen.
/// 4. Authoritative errors (`401`, `403`, `404`, `400`, `409`) propagate as
///    [HugoApiException].
Stream<CachedSnapshot<T>> cacheThenNetworkStream<T>({
  required Future<T> Function() readCache,
  required Future<DateTime?> Function() readLastSynced,
  required Future<NetworkPage<T>> Function() fetchNetwork,
  required Future<void> Function(T fresh, DateTime syncedAt, String? nextCursor)
      writeCache,
  void Function(ConnectivityStatus status)? onConnectivityChanged,
  HugoDataEventEmitter? eventEmitter,
  String accountId = '',
  String botId = '',
  DateTime Function()? clock,
}) async* {
  final nowFn = clock ?? DateTime.now;
  final cached = await readCache();
  final lastSynced = await readLastSynced();

  yield CachedSnapshot<T>(
    data: cached,
    source: DataSource.cache,
    isOffline: false,
    isStale: true,
    lastSyncedAt: lastSynced,
  );

  try {
    final page = await fetchNetwork();
    final syncedAt = nowFn().toUtc();
    await writeCache(page.data, syncedAt, page.nextCursor);
    onConnectivityChanged?.call(ConnectivityStatus.online);
    yield CachedSnapshot<T>(
      data: page.data,
      source: DataSource.network,
      isOffline: false,
      isStale: false,
      lastSyncedAt: syncedAt,
      nextCursor: page.nextCursor,
    );
  } on DioException catch (err) {
    if (isNetworkOfflineError(err)) {
      onConnectivityChanged?.call(ConnectivityStatus.offline);
      eventEmitter?.info(
        msg: 'serving cached data while offline',
        outcome: 'offline_cache_served',
        accountId: accountId,
        botId: botId,
      );
      yield CachedSnapshot<T>(
        data: cached,
        source: DataSource.cache,
        isOffline: true,
        isStale: true,
        lastSyncedAt: lastSynced,
        refreshError: HugoApiException.fromDio(err),
      );
      return;
    }
    throw HugoApiException.fromDio(err);
  } on SocketException {
    onConnectivityChanged?.call(ConnectivityStatus.offline);
    eventEmitter?.info(
      msg: 'serving cached data while offline',
      outcome: 'offline_cache_served',
      accountId: accountId,
      botId: botId,
    );
    yield CachedSnapshot<T>(
      data: cached,
      source: DataSource.cache,
      isOffline: true,
      isStale: true,
      lastSyncedAt: lastSynced,
      refreshError: const HugoApiException(
        message: 'network unreachable',
        isOffline: true,
      ),
    );
  }
}

class ConnectivityStatusController extends Notifier<ConnectivityStatus> {
  @override
  ConnectivityStatus build() => ConnectivityStatus.online;

  void setStatus(ConnectivityStatus status) {
    state = status;
  }
}

final connectivityStatusProvider =
    NotifierProvider<ConnectivityStatusController, ConnectivityStatus>(
  ConnectivityStatusController.new,
);
