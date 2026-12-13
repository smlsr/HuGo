import 'dart:async';

import 'package:dio/dio.dart';
import 'package:flutter/foundation.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';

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
      final resp = await _notificationsApi.listNotificationEndpoints();
      endpoints = List<NotificationEndpoint>.unmodifiable(
        resp.data?.items ?? const <NotificationEndpoint>[],
      );
      for (final endpoint in endpoints) {
        if (endpoint.pushRegistered &&
            (endpoint.pushTokenId ?? '').isNotEmpty) {
          activeTokenId = endpoint.pushTokenId;
          break;
        }
      }
    } on DioException {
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

/// Supplies a device push token for `registerPushToken` (never logged or
/// displayed in UI).
final pushTokenSupplierProvider = Provider<Future<String> Function()>(
  (ref) => () async => 'hugo-device-token-${DateTime.now().millisecondsSinceEpoch}',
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

  @override
  AccountSettingsState build() {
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
    final gen = ++_generation;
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

      state = state.copyWith(
        status: nextStatus,
        me: snapshot.me,
        account: snapshot.account,
        profile: snapshot.profile,
        endpoints: snapshot.endpoints,
        activePushTokenId: snapshot.activePushTokenId,
        clearActivePushTokenId: snapshot.activePushTokenId == null,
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
    if (state.isUpdatingPush) return;

    state = state.copyWith(
      isUpdatingPush: true,
      clearActionError: true,
      clearFeedbackMessage: true,
    );

    final dataSource = ref.read(accountSettingsDataSourceProvider);
    final buildInfo = ref.read(buildInfoProvider);
    final existingId = state.activePushTokenId;

    try {
      if (existingId != null && existingId.trim().isNotEmpty) {
        await dataSource.deletePushToken(
          tokenId: existingId,
          idempotencyKey: resolveIdempotencyKey(null),
        );
        if (!ref.mounted) return;

        ref.read(hugoDataEventEmitterProvider).info(
              msg: 'push token removed',
              outcome: 'fl_account_settings_push_removed',
              accountId: state.me?.accountId ?? ref.read(activeAccountIdProvider),
            );

        state = state.copyWith(
          isUpdatingPush: false,
          clearActivePushTokenId: true,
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
        if (!ref.mounted) return;

        ref.read(hugoDataEventEmitterProvider).info(
              msg: 'push token registered',
              outcome: 'fl_account_settings_push_registered',
              accountId: state.me?.accountId ?? ref.read(activeAccountIdProvider),
            );

        state = state.copyWith(
          isUpdatingPush: false,
          activePushTokenId: registered.id,
          feedbackMessage: 'Push notifications enabled for this device.',
        );
      }
    } catch (err) {
      if (!ref.mounted) return;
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
    }
  }

  Future<bool> logout() async {
    if (state.isLoggingOut) return false;
    state = state.copyWith(
      isLoggingOut: true,
      clearActionError: true,
      clearFeedbackMessage: true,
    );

    try {
      await ref.read(accountSettingsDataSourceProvider).logout();
    } catch (_) {
      // Always revoke local auth session even if server logout failed.
    }

    if (!ref.mounted) return false;
    ref.read(hugoDataEventEmitterProvider).info(
          msg: 'user signed out',
          outcome: 'fl_account_settings_logout',
          accountId: state.me?.accountId ?? ref.read(activeAccountIdProvider),
        );
    ref.read(authStateProvider.notifier).signOut();
    state = state.copyWith(isLoggingOut: false);
    return true;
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
