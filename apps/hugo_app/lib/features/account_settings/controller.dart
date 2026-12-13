import 'dart:async';

import 'package:dio/dio.dart';
import 'package:flutter/foundation.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:uuid/uuid.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import '../../data/data.dart';
import '../../platform/build_info.dart';

/// Snapshot loaded for S22 Account and settings (`/settings`).
@immutable
class AccountSettingsSnapshot {
  const AccountSettingsSnapshot({
    required this.me,
    this.account,
    this.profile,
    this.endpoints = const <NotificationEndpoint>[],
    this.activePushTokenId,
  });

  final Me me;
  final Account? account;
  final UserProfile? profile;
  final List<NotificationEndpoint> endpoints;
  final String? activePushTokenId;
}

/// Data source abstraction for S22 Account and settings (`FL-ACCOUNT-SETTINGS`)
/// strictly backed by generated `hugo_api` clients (`MeApi`, `AccountsApi`,
/// `NotificationsApi`, `PushApi`, `AuthApi`) in production.
abstract interface class AccountSettingsDataSource {
  Future<AccountSettingsSnapshot> load();

  Future<List<NotificationEndpoint>> listNotificationEndpoints();

  Future<PushToken> registerPushToken({
    required RegisterPushTokenRequest request,
    String? idempotencyKey,
  });

  Future<void> deletePushToken({
    required String tokenId,
    String? idempotencyKey,
  });

  Future<void> logout();
}

/// Selects the active push token ID belonging to the current device's
/// [NotificationEndpointKind] among eligible, registered endpoints.
///
/// Never returns companion endpoints (`eligibleForNotifications == false`) or
/// tokens belonging to other client platforms.
String? selectActivePushTokenId(
  List<NotificationEndpoint> endpoints, {
  NotificationEndpointKind? expectedKind,
  String? preferredTokenId,
}) {
  final targetKind = expectedKind ?? resolveEndpointKind();
  final preferred = (preferredTokenId ?? '').trim();
  String? fallbackId;
  for (final endpoint in endpoints) {
    final tokenId = (endpoint.pushTokenId ?? '').trim();
    if (!endpoint.eligibleForNotifications ||
        !endpoint.pushRegistered ||
        tokenId.isEmpty ||
        endpoint.endpointKind != targetKind) {
      continue;
    }
    if (preferred.isNotEmpty && tokenId == preferred) {
      return tokenId;
    }
    fallbackId ??= tokenId;
  }
  return fallbackId;
}

/// Resolves the normalized client platform label used for push registration
/// and the About HuGo dialog (`VERSIONING.md` V11/V12).
String resolveClientPlatformLabel() {
  if (kIsWeb) return 'web';
  switch (defaultTargetPlatform) {
    case TargetPlatform.macOS:
      return 'macos';
    case TargetPlatform.windows:
      return 'windows';
    case TargetPlatform.linux:
      return 'linux';
    case TargetPlatform.iOS:
      return 'ios';
    case TargetPlatform.android:
      return 'android';
    case TargetPlatform.fuchsia:
      return 'linux';
  }
}

NotificationEndpointKind resolveEndpointKind() {
  switch (resolveClientPlatformLabel()) {
    case 'ios':
      return NotificationEndpointKind.NotificationEndpointKindIos;
    case 'macos':
      return NotificationEndpointKind.NotificationEndpointKindMacos;
    case 'windows':
      return NotificationEndpointKind.NotificationEndpointKindWindows;
    case 'android':
      return NotificationEndpointKind.NotificationEndpointKindAndroid;
    default:
      return NotificationEndpointKind.NotificationEndpointKindWeb;
  }
}

String resolvePushTransportPlatform() {
  switch (resolveClientPlatformLabel()) {
    case 'ios':
    case 'macos':
      return 'apns';
    case 'android':
      return 'fcm';
    default:
      return 'web';
  }
}

/// Production [AccountSettingsDataSource] wrapping generated `hugo_api` clients.
class ApiAccountSettingsDataSource implements AccountSettingsDataSource {
  ApiAccountSettingsDataSource({
    required HugoApi api,
    required this.authRepository,
    required this.accountRepository,
    required this.pushRepository,
  })  : _meApi = api.getMeApi(),
        _notificationsApi = api.getNotificationsApi(),
        _pushApi = api.getPushApi();

  final MeApi _meApi;
  final NotificationsApi _notificationsApi;
  final PushApi _pushApi;
  final AuthRepository authRepository;
  final AccountRepository accountRepository;
  final PushRepository pushRepository;

  @override
  Future<AccountSettingsSnapshot> load() async {
    final Me me;
    try {
      final resp = await _meApi.getMe();
      final data = resp.data;
      if (data == null) {
        throw const HugoApiException(
          statusCode: 500,
          message: 'Empty response from /api/v1/me.',
        );
      }
      me = data;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }

    Account? account;
    try {
      account = await accountRepository.getAccount(me.accountId);
    } catch (_) {
      // Callers without account:read still render their own Me profile cleanly.
    }

    UserProfile? profile;
    try {
      final resp = await _meApi.getMyProfile();
      profile = resp.data;
    } on DioException {
      // Optional enrichment when S44 profile endpoint is unavailable.
    }

    List<NotificationEndpoint> endpoints = const <NotificationEndpoint>[];
    String? activeTokenId;
    try {
      endpoints = await listNotificationEndpoints();
      activeTokenId = selectActivePushTokenId(endpoints);
    } on HugoApiException {
      // Optional enrichment when notifications endpoint list is unavailable.
    }

    return AccountSettingsSnapshot(
      me: me,
      account: account,
      profile: profile,
      endpoints: endpoints,
      activePushTokenId: activeTokenId,
    );
  }

  @override
  Future<List<NotificationEndpoint>> listNotificationEndpoints() async {
    try {
      final resp = await _notificationsApi.listNotificationEndpoints();
      return List<NotificationEndpoint>.unmodifiable(
        resp.data?.items ?? const <NotificationEndpoint>[],
      );
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<PushToken> registerPushToken({
    required RegisterPushTokenRequest request,
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _pushApi.registerPushToken(
        registerPushTokenRequest: request,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      final data = resp.data;
      if (data == null) {
        throw const HugoApiException(
          statusCode: 500,
          message: 'Empty response registering push token.',
        );
      }
      return data;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<void> deletePushToken({
    required String tokenId,
    String? idempotencyKey,
  }) {
    return pushRepository.deletePushToken(
      tokenId,
      idempotencyKey: idempotencyKey,
    );
  }

  @override
  Future<void> logout() => authRepository.logout();
}

final accountSettingsDataSourceProvider = Provider<AccountSettingsDataSource>(
  (ref) => ApiAccountSettingsDataSource(
    api: ref.watch(hugoApiProvider),
    authRepository: ref.watch(authRepositoryProvider),
    accountRepository: ref.watch(accountRepositoryProvider),
    pushRepository: ref.watch(pushRepositoryProvider),
  ),
);

final _devicePushTokenCacheProvider = Provider<Map<String, String>>((ref) {
  ref.watch(
    authStateProvider.select((AuthState a) => (a.status, a.userId)),
  );
  return <String, String>{};
});

/// Per-`(userId, accountId)` device push token string so repeated toggle-on
/// calls within the same user+account reuse `(account_id, user_id, token)`
/// deduplication without colliding across accounts, users, or processes on the
/// global `UNIQUE` index on `push_tokens.token`.
final stableDevicePushTokenProvider = Provider<String>((ref) {
  final auth = ref.watch(
    authStateProvider.select(
      (AuthState a) => (a.status, a.userId, a.accountId),
    ),
  );
  final activeAccount = ref.watch(activeAccountIdProvider);
  final effectiveAccount =
      activeAccount.trim().isNotEmpty ? activeAccount.trim() : auth.$3.trim();
  final cache = ref.watch(_devicePushTokenCacheProvider);
  final cacheKey = '${(auth.$2 ?? '').trim()}|$effectiveAccount';
  return cache.putIfAbsent(
    cacheKey,
    () =>
        'hugo-device-token-${resolveClientPlatformLabel()}-${const Uuid().v4()}',
  );
});

/// Supplies a device push token for `registerPushToken` (never logged or
/// displayed in UI).
final pushTokenSupplierProvider = Provider<Future<String> Function()>(
  (ref) {
    final stableToken = ref.watch(stableDevicePushTokenProvider);
    return () async => stableToken;
  },
);

/// Per-account, per-platform local store retaining the `PushToken.id` returned
/// by `registerPushToken`. Required as the source of truth until planned
/// `GET /api/v1/notifications/endpoints` (`CAP-NOTIFY-UNIVERSAL`) is served
/// instead of HTTP 501.
class LocalPushTokenIdStore extends Notifier<Map<String, String>> {
  @override
  Map<String, String> build() {
    ref.watch(
      authStateProvider.select((AuthState a) => (a.status, a.userId)),
    );
    return const <String, String>{};
  }

  static String _key(String accountId) =>
      '${accountId.trim()}|${resolveClientPlatformLabel()}';

  String? readFor(String accountId) => state[_key(accountId)];

  void writeFor(String accountId, String tokenId) {
    final trimmed = tokenId.trim();
    if (trimmed.isEmpty) return;
    state = <String, String>{...state, _key(accountId): trimmed};
  }

  void removeFor(String accountId) {
    final k = _key(accountId);
    if (!state.containsKey(k)) return;
    final next = <String, String>{...state}..remove(k);
    state = next;
  }

  void clearAll() {
    if (state.isEmpty) return;
    state = const <String, String>{};
  }
}

final localPushTokenIdStoreProvider =
    NotifierProvider<LocalPushTokenIdStore, Map<String, String>>(
  LocalPushTokenIdStore.new,
);

/// Immutable view state for S22 Account and settings (`/settings`).
@immutable
class AccountSettingsState {
  const AccountSettingsState({
    this.status = HugoScreenStatus.loading,
    this.me,
    this.account,
    this.profile,
    this.endpoints = const <NotificationEndpoint>[],
    this.activePushTokenId,
    this.isUpdatingPush = false,
    this.isLoggingOut = false,
    this.feedbackMessage,
    this.actionError,
    this.errorMessage,
  });

  final HugoScreenStatus status;
  final Me? me;
  final Account? account;
  final UserProfile? profile;
  final List<NotificationEndpoint> endpoints;
  final String? activePushTokenId;
  final bool isUpdatingPush;
  final bool isLoggingOut;
  final String? feedbackMessage;
  final String? actionError;
  final String? errorMessage;

  bool get pushEnabled =>
      activePushTokenId != null && activePushTokenId!.trim().isNotEmpty;

  AccountSettingsState copyWith({
    HugoScreenStatus? status,
    Me? me,
    Account? account,
    UserProfile? profile,
    List<NotificationEndpoint>? endpoints,
    String? activePushTokenId,
    bool clearActivePushTokenId = false,
    bool? isUpdatingPush,
    bool? isLoggingOut,
    String? feedbackMessage,
    bool clearFeedbackMessage = false,
    String? actionError,
    bool clearActionError = false,
    String? errorMessage,
    bool clearErrorMessage = false,
  }) {
    return AccountSettingsState(
      status: status ?? this.status,
      me: me ?? this.me,
      account: account ?? this.account,
      profile: profile ?? this.profile,
      endpoints: endpoints ?? this.endpoints,
      activePushTokenId: clearActivePushTokenId
          ? null
          : (activePushTokenId ?? this.activePushTokenId),
      isUpdatingPush: isUpdatingPush ?? this.isUpdatingPush,
      isLoggingOut: isLoggingOut ?? this.isLoggingOut,
      feedbackMessage: clearFeedbackMessage
          ? null
          : (feedbackMessage ?? this.feedbackMessage),
      actionError:
          clearActionError ? null : (actionError ?? this.actionError),
      errorMessage:
          clearErrorMessage ? null : (errorMessage ?? this.errorMessage),
    );
  }
}

/// Riverpod controller for S22 Account and settings (`FL-ACCOUNT-SETTINGS`).
class AccountSettingsController extends Notifier<AccountSettingsState> {
  int _generation = 0;
  int _session = 0;
  int _pushStateSeq = 0;
  final List<
      ({
        int seq,
        String? removedTokenId,
        NotificationEndpoint? registeredEndpoint,
        List<NotificationEndpoint>? serverEndpoints,
      })> _recentPushMutations = <({
    int seq,
    String? removedTokenId,
    NotificationEndpoint? registeredEndpoint,
    List<NotificationEndpoint>? serverEndpoints,
  })>[];

  @override
  AccountSettingsState build() {
    // Watch auth & active tenant so sign-out or tenant switches wipe cached
    // identity, account, profile, endpoint, and push-token state immediately.
    final authState = ref.watch(authStateProvider);
    ref.watch(activeAccountIdProvider);
    _generation++;
    _session++;
    _pushStateSeq++;
    _recentPushMutations.clear();

    if (!authState.isSignedIn) {
      return const AccountSettingsState(status: HugoScreenStatus.empty);
    }

    ref.listen<ConnectivityStatus>(connectivityStatusProvider, (_, next) {
      if (next == ConnectivityStatus.offline &&
          state.status == HugoScreenStatus.ready) {
        state = state.copyWith(status: HugoScreenStatus.offline);
      } else if (next == ConnectivityStatus.online &&
          state.status == HugoScreenStatus.offline) {
        unawaited(load());
      }
    });

    unawaited(Future<void>.microtask(() => load()));
    return const AccountSettingsState(status: HugoScreenStatus.loading);
  }

  Future<void> load() async {
    if (!ref.mounted) return;
    final gen = ++_generation;
    final pushSeqAtLoadStart = _pushStateSeq;
    state = state.copyWith(
      status: HugoScreenStatus.loading,
      clearErrorMessage: true,
      clearActionError: true,
    );

    try {
      final snapshot = await ref.read(accountSettingsDataSourceProvider).load();
      if (!ref.mounted || gen != _generation) return;

      ref
          .read(connectivityStatusProvider.notifier)
          .setStatus(ConnectivityStatus.online);
      final isEmptyIdentity =
          snapshot.me.id.trim().isEmpty && snapshot.me.email.trim().isEmpty;
      final nextStatus =
          isEmptyIdentity ? HugoScreenStatus.empty : HugoScreenStatus.ready;

      ref.read(hugoDataEventEmitterProvider).info(
            msg: 'account settings loaded',
            outcome: 'fl_account_settings_loaded',
            accountId: snapshot.me.accountId,
          );

      final accountKey = snapshot.me.accountId.trim().isNotEmpty
          ? snapshot.me.accountId.trim()
          : ref.read(activeAccountIdProvider);
      final preserveNewerPush = _pushStateSeq != pushSeqAtLoadStart;

      if (preserveNewerPush) {
        final currentTokenId = state.activePushTokenId;
        if (currentTokenId != null && currentTokenId.trim().isNotEmpty) {
          ref
              .read(localPushTokenIdStoreProvider.notifier)
              .writeFor(accountKey, currentTokenId);
        } else {
          ref
              .read(localPushTokenIdStoreProvider.notifier)
              .removeFor(accountKey);
        }
        final newerMutations = _recentPushMutations
            .where((entry) => entry.seq > pushSeqAtLoadStart)
            .toList(growable: false);
        var mergedEndpoints = List<NotificationEndpoint>.unmodifiable(
          snapshot.endpoints,
        );
        for (final entry in newerMutations) {
          if (entry.serverEndpoints != null) {
            mergedEndpoints = List<NotificationEndpoint>.unmodifiable(
              entry.serverEndpoints!,
            );
          } else if (entry.removedTokenId != null) {
            mergedEndpoints = _excludePushToken(
              mergedEndpoints,
              entry.removedTokenId!,
            );
          } else if (entry.registeredEndpoint != null) {
            mergedEndpoints = _upsertPushEndpoint(
              mergedEndpoints,
              entry.registeredEndpoint!,
            );
          }
        }
        _recentPushMutations
            .removeWhere((entry) => entry.seq <= pushSeqAtLoadStart);
        state = state.copyWith(
          status: nextStatus,
          me: snapshot.me,
          account: snapshot.account,
          profile: snapshot.profile,
          endpoints: mergedEndpoints,
          clearErrorMessage: true,
        );
        return;
      }

      _recentPushMutations
          .removeWhere((entry) => entry.seq <= pushSeqAtLoadStart);

      final storedTokenId =
          ref.read(localPushTokenIdStoreProvider.notifier).readFor(accountKey);
      final resolvedActiveTokenId = snapshot.endpoints.isNotEmpty
          ? (selectActivePushTokenId(
                snapshot.endpoints,
                preferredTokenId: snapshot.activePushTokenId ?? storedTokenId,
              ) ??
              storedTokenId)
          : (snapshot.activePushTokenId ?? storedTokenId);
      if (resolvedActiveTokenId != null &&
          resolvedActiveTokenId.trim().isNotEmpty) {
        ref
            .read(localPushTokenIdStoreProvider.notifier)
            .writeFor(accountKey, resolvedActiveTokenId);
      }

      state = state.copyWith(
        status: nextStatus,
        me: snapshot.me,
        account: snapshot.account,
        profile: snapshot.profile,
        endpoints: snapshot.endpoints,
        activePushTokenId: resolvedActiveTokenId,
        clearActivePushTokenId: resolvedActiveTokenId == null,
        clearErrorMessage: true,
      );
    } catch (err) {
      if (!ref.mounted || gen != _generation) return;

      final offline = isNetworkOfflineError(err);
      final message = _describeError(err, offline: offline);

      ref.read(hugoDataEventEmitterProvider).warn(
            msg: 'account settings load failed',
            outcome: offline
                ? 'fl_account_settings_offline'
                : 'fl_account_settings_error',
            accountId: ref.read(activeAccountIdProvider),
          );

      if (offline) {
        ref
            .read(connectivityStatusProvider.notifier)
            .setStatus(ConnectivityStatus.offline);
        state = state.copyWith(
          status: HugoScreenStatus.offline,
          errorMessage: message,
        );
        return;
      }

      state = state.copyWith(
        status: HugoScreenStatus.error,
        errorMessage: message,
      );
    }
  }

  Future<void> togglePushNotifications() async {
    if (!ref.mounted || state.isUpdatingPush) return;
    final session = _session;

    state = state.copyWith(
      isUpdatingPush: true,
      clearActionError: true,
      clearFeedbackMessage: true,
    );

    final dataSource = ref.read(accountSettingsDataSourceProvider);
    final buildInfo = ref.read(buildInfoProvider);
    final existingId = state.activePushTokenId;
    final accountKey =
        state.me?.accountId ?? ref.read(activeAccountIdProvider) ?? '';

    try {
      if (existingId != null && existingId.trim().isNotEmpty) {
        await dataSource.deletePushToken(
          tokenId: existingId,
          idempotencyKey: resolveIdempotencyKey(null),
        );
        if (!ref.mounted || session != _session) return;

        ref
            .read(localPushTokenIdStoreProvider.notifier)
            .removeFor(accountKey);

        List<NotificationEndpoint> nextEndpoints;
        List<NotificationEndpoint>? serverEndpoints;
        try {
          final fetched = await dataSource.listNotificationEndpoints();
          if (!ref.mounted || session != _session) return;
          nextEndpoints = fetched;
          serverEndpoints = fetched;
        } catch (_) {
          if (!ref.mounted || session != _session) return;
          // 501/404 expected prior to CAP-NOTIFY-UNIVERSAL; keep local state.
          nextEndpoints = _excludePushToken(state.endpoints, existingId);
        }

        final remainingTokenId = nextEndpoints.isNotEmpty
            ? selectActivePushTokenId(nextEndpoints)
            : null;
        final nextActiveId =
            remainingTokenId == existingId ? null : remainingTokenId;

        ref.read(hugoDataEventEmitterProvider).info(
              msg: 'push token removed',
              outcome: 'fl_account_settings_push_removed',
              accountId: accountKey,
            );

        _recentPushMutations.add((
          seq: ++_pushStateSeq,
          removedTokenId: existingId,
          registeredEndpoint: null,
          serverEndpoints: serverEndpoints,
        ));
        state = state.copyWith(
          isUpdatingPush: false,
          endpoints: nextEndpoints,
          activePushTokenId: nextActiveId,
          clearActivePushTokenId: nextActiveId == null,
          feedbackMessage: 'Push notifications disabled for this device.',
        );
      } else {
        final rawToken = await ref.read(pushTokenSupplierProvider)();
        final registered = await dataSource.registerPushToken(
          request: RegisterPushTokenRequest(
            platform: resolvePushTransportPlatform(),
            token: rawToken,
            endpointKind: resolveEndpointKind(),
            deviceName: 'HuGo ${resolveClientPlatformLabel()}',
            appVersion: buildInfo.version,
          ),
          idempotencyKey: resolveIdempotencyKey(null),
        );
        if (!ref.mounted || session != _session) return;

        ref
            .read(localPushTokenIdStoreProvider.notifier)
            .writeFor(accountKey, registered.id);

        final registeredEndpoint = NotificationEndpoint(
          deviceId: registered.deviceId,
          pushTokenId: registered.id,
          deviceName:
              registered.deviceName ?? 'HuGo ${resolveClientPlatformLabel()}',
          endpointKind: registered.endpointKind ?? resolveEndpointKind(),
          eligibleForNotifications: true,
          pushRegistered: true,
          appVersion: registered.appVersion ?? buildInfo.version,
        );
        List<NotificationEndpoint> nextEndpoints;
        List<NotificationEndpoint>? serverEndpoints;
        try {
          final fetched = await dataSource.listNotificationEndpoints();
          if (!ref.mounted || session != _session) return;
          nextEndpoints = fetched;
          serverEndpoints = fetched;
        } catch (_) {
          if (!ref.mounted || session != _session) return;
          // 501/404 expected prior to CAP-NOTIFY-UNIVERSAL; keep local state.
          nextEndpoints = _upsertPushEndpoint(
            state.endpoints,
            registeredEndpoint,
          );
        }

        ref.read(hugoDataEventEmitterProvider).info(
              msg: 'push token registered',
              outcome: 'fl_account_settings_push_registered',
              accountId: accountKey,
            );

        _recentPushMutations.add((
          seq: ++_pushStateSeq,
          removedTokenId: null,
          registeredEndpoint: registeredEndpoint,
          serverEndpoints: serverEndpoints,
        ));
        state = state.copyWith(
          isUpdatingPush: false,
          endpoints: nextEndpoints,
          activePushTokenId: registered.id,
          feedbackMessage: 'Push notifications enabled for this device.',
        );
      }
    } catch (err) {
      if (!ref.mounted || session != _session) return;
      final offline = isNetworkOfflineError(err);
      ref.read(hugoDataEventEmitterProvider).warn(
            msg: 'push notification toggle failed',
            outcome: offline
                ? 'fl_account_settings_push_offline'
                : 'fl_account_settings_push_error',
            accountId: state.me?.accountId ?? ref.read(activeAccountIdProvider),
          );
      state = state.copyWith(
        isUpdatingPush: false,
        status: offline ? HugoScreenStatus.offline : state.status,
        actionError: _describeError(err, offline: offline),
      );
    } finally {
      if (ref.mounted && session == _session && state.isUpdatingPush) {
        state = state.copyWith(isUpdatingPush: false);
      }
    }
  }

  Future<bool> logout() async {
    if (!ref.mounted || state.isLoggingOut) return false;
    state = state.copyWith(
      isLoggingOut: true,
      clearActionError: true,
      clearFeedbackMessage: true,
    );

    _session++;
    _generation++;
    _pushStateSeq++;
    _recentPushMutations.clear();
    ref.read(localPushTokenIdStoreProvider.notifier).clearAll();

    try {
      await ref.read(accountSettingsDataSourceProvider).logout();
    } catch (_) {
      // Always revoke local auth session even if server logout failed.
    }

    if (!ref.mounted) return true;
    ref.read(hugoDataEventEmitterProvider).info(
          msg: 'user signed out',
          outcome: 'fl_account_settings_logout',
          accountId: state.me?.accountId ?? ref.read(activeAccountIdProvider),
        );
    state = const AccountSettingsState(status: HugoScreenStatus.empty);
    ref.read(authStateProvider.notifier).signOut();
    return true;
  }

  List<NotificationEndpoint> _excludePushToken(
    List<NotificationEndpoint> endpoints,
    String tokenId,
  ) {
    final target = tokenId.trim();
    if (target.isEmpty) return List<NotificationEndpoint>.unmodifiable(endpoints);
    return List<NotificationEndpoint>.unmodifiable(
      endpoints.where(
        (NotificationEndpoint e) => (e.pushTokenId ?? '').trim() != target,
      ),
    );
  }

  List<NotificationEndpoint> _upsertPushEndpoint(
    List<NotificationEndpoint> endpoints,
    NotificationEndpoint registeredEndpoint,
  ) {
    final targetToken = (registeredEndpoint.pushTokenId ?? '').trim();
    if (targetToken.isEmpty) {
      return List<NotificationEndpoint>.unmodifiable(endpoints);
    }
    if (endpoints.any(
      (NotificationEndpoint e) => (e.pushTokenId ?? '').trim() == targetToken,
    )) {
      return List<NotificationEndpoint>.unmodifiable(endpoints);
    }
    final targetDevice = (registeredEndpoint.deviceId ?? '').trim();
    if (targetDevice.isNotEmpty) {
      final deviceIdx = endpoints.indexWhere(
        (NotificationEndpoint e) => (e.deviceId ?? '').trim() == targetDevice,
      );
      if (deviceIdx >= 0) {
        final next = List<NotificationEndpoint>.from(endpoints);
        next[deviceIdx] = registeredEndpoint;
        return List<NotificationEndpoint>.unmodifiable(next);
      }
    }
    return List<NotificationEndpoint>.unmodifiable(
      <NotificationEndpoint>[...endpoints, registeredEndpoint],
    );
  }

  String _describeError(Object err, {required bool offline}) {
    if (offline) {
      return 'Offline — unable to reach account settings service.';
    }
    if (err is HugoApiException) {
      if (err.statusCode == 403) {
        return 'Access denied (403): required capability not granted.';
      }
      if (err.statusCode == 404) {
        return 'Account settings resource not found (404).';
      }
      return err.message;
    }
    return 'Unable to update account settings.';
  }
}

final accountSettingsControllerProvider =
    NotifierProvider<AccountSettingsController, AccountSettingsState>(
  AccountSettingsController.new,
);
