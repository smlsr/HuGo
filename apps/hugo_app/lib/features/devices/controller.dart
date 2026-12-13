import 'dart:async';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/events.gen.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:meta/meta.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import '../../data/data.dart';
import '../../platform/build_info.dart';

/// Structured event name emitted by `FL-DEVICES`.
const String kDevicesLogEvent = 'fl.fl_devices';

/// Data-source contract backing `S16 Devices` (`/devices`) using generated
/// `hugo_api` types (`Device`, `DeviceLinkApproveRequest`,
/// `DeviceLinkApproveResponse`, `ReauthRequest`).
abstract interface class DevicesDataSource {
  Future<List<Device>> listDevices();
  Future<Device> getDevice(String deviceId);
  Future<DeviceLinkApproveResponse> approveDeviceLink(
    DeviceLinkApproveRequest request, {
    String? idempotencyKey,
  });
  Future<Device> revokeDevice(
    String deviceId, {
    String? reason,
    String? idempotencyKey,
  });
  Future<List<ReauthRequest>> listReauthRequests();
  Future<ReauthRequestApproveResponse> approveReauthRequest(
    String requestId, {
    required ReauthDecision decision,
    String? idempotencyKey,
  });
}

/// Default `DevicesDataSource` delegating to generated `DevicesApi` and
/// `AuthApi` via `hugoApiProvider`.
class ApiDevicesDataSource implements DevicesDataSource {
  ApiDevicesDataSource(this._api);

  final HugoApi _api;

  @override
  Future<List<Device>> listDevices() async {
    try {
      final resp = await _api.getDevicesApi().listDevices();
      return List<Device>.unmodifiable(resp.data?.items ?? const <Device>[]);
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<Device> getDevice(String deviceId) async {
    try {
      final resp = await _api.getDevicesApi().getDevice(deviceId: deviceId);
      final device = resp.data;
      if (device == null) {
        throw const HugoApiException(message: 'Empty device response');
      }
      return device;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<DeviceLinkApproveResponse> approveDeviceLink(
    DeviceLinkApproveRequest request, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _api.getDevicesApi().approveDeviceLink(
            deviceLinkApproveRequest: request,
            idempotencyKey: resolveIdempotencyKey(idempotencyKey),
          );
      final data = resp.data;
      if (data == null) {
        throw const HugoApiException(message: 'Empty link approval response');
      }
      return data;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<Device> revokeDevice(
    String deviceId, {
    String? reason,
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _api.getDevicesApi().revokeDevice(
            deviceId: deviceId,
            idempotencyKey: resolveIdempotencyKey(idempotencyKey),
            requestBody: <String, Object?>{
              if (reason != null && reason.isNotEmpty) 'reason': reason,
            },
          );
      final data = resp.data;
      if (data == null) {
        throw const HugoApiException(message: 'Empty revoke response');
      }
      return data;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<List<ReauthRequest>> listReauthRequests() async {
    try {
      final resp = await _api.getAuthApi().listReauthRequests();
      return List<ReauthRequest>.unmodifiable(
        resp.data?.items ?? const <ReauthRequest>[],
      );
    } on DioException catch (err) {
      final apiErr = HugoApiException.fromDio(err);
      if (apiErr.statusCode == 403 || apiErr.statusCode == 404) {
        return const <ReauthRequest>[];
      }
      throw apiErr;
    }
  }

  @override
  Future<ReauthRequestApproveResponse> approveReauthRequest(
    String requestId, {
    required ReauthDecision decision,
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _api.getAuthApi().approveReauthRequest(
            requestId: requestId,
            idempotencyKey: resolveIdempotencyKey(idempotencyKey),
            reauthRequestApproveRequest:
                ReauthRequestApproveRequest(decision: decision),
          );
      final data = resp.data;
      if (data == null) {
        throw const HugoApiException(message: 'Empty reauth response');
      }
      return data;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }
}

final devicesDataSourceProvider = Provider<DevicesDataSource>(
  (ref) => ApiDevicesDataSource(ref.watch(hugoApiProvider)),
);

/// Immutable view state for `S16 Devices` (`/devices`).
@immutable
class DevicesState {
  const DevicesState({
    this.status = HugoScreenStatus.loading,
    this.devices = const <Device>[],
    this.reauthRequests = const <ReauthRequest>[],
    this.selectedDeviceId,
    this.isSubmitting = false,
    this.errorMessage,
    this.errorStatusCode,
    this.bannerMessage,
    this.approveError,
  });

  final HugoScreenStatus status;
  final List<Device> devices;
  final List<ReauthRequest> reauthRequests;
  final String? selectedDeviceId;
  final bool isSubmitting;
  final String? errorMessage;
  final int? errorStatusCode;
  final String? bannerMessage;
  final String? approveError;

  Device? get selectedDevice {
    if (devices.isEmpty) return null;
    final id = selectedDeviceId;
    if (id != null) {
      for (final d in devices) {
        if (d.id == id) return d;
      }
    }
    return devices.first;
  }

  List<ReauthRequest> get pendingReauthRequests => reauthRequests
      .where((ReauthRequest r) => r.status == ReauthStatus.ReauthStatusPending)
      .toList(growable: false);

  DevicesState copyWith({
    HugoScreenStatus? status,
    List<Device>? devices,
    List<ReauthRequest>? reauthRequests,
    String? selectedDeviceId,
    bool clearSelectedDeviceId = false,
    bool? isSubmitting,
    String? errorMessage,
    bool clearErrorMessage = false,
    int? errorStatusCode,
    bool clearErrorStatusCode = false,
    String? bannerMessage,
    bool clearBannerMessage = false,
    String? approveError,
    bool clearApproveError = false,
  }) {
    return DevicesState(
      status: status ?? this.status,
      devices: devices ?? this.devices,
      reauthRequests: reauthRequests ?? this.reauthRequests,
      selectedDeviceId: clearSelectedDeviceId
          ? null
          : (selectedDeviceId ?? this.selectedDeviceId),
      isSubmitting: isSubmitting ?? this.isSubmitting,
      errorMessage:
          clearErrorMessage ? null : (errorMessage ?? this.errorMessage),
      errorStatusCode: clearErrorStatusCode
          ? null
          : (errorStatusCode ?? this.errorStatusCode),
      bannerMessage:
          clearBannerMessage ? null : (bannerMessage ?? this.bannerMessage),
      approveError:
          clearApproveError ? null : (approveError ?? this.approveError),
    );
  }
}

/// Riverpod controller for `FL-DEVICES` (`S16`, `/devices`).
class DevicesController extends Notifier<DevicesState> {
  int _loadGeneration = 0;
  bool _hasLoadedData = false;

  @override
  DevicesState build() {
    _loadGeneration += 1;
    _hasLoadedData = false;
    ref.watch(authStateProvider);
    ref.watch(activeAccountIdProvider);

    ref.listen<ConnectivityStatus>(
      connectivityStatusProvider,
      (ConnectivityStatus? prev, ConnectivityStatus next) {
        if (!ref.mounted) return;
        if (next == ConnectivityStatus.offline &&
            state.status == HugoScreenStatus.ready) {
          state = state.copyWith(status: HugoScreenStatus.offline);
        } else if (next == ConnectivityStatus.online &&
            state.status == HugoScreenStatus.offline) {
          if (_hasLoadedData) {
            state = state.copyWith(
              status: state.devices.isEmpty
                  ? HugoScreenStatus.empty
                  : HugoScreenStatus.ready,
            );
          }
          unawaited(load());
        }
      },
    );

    ref.listen<AsyncValue<HugoEvent>>(
      allEventsProvider,
      (AsyncValue<HugoEvent>? prev, AsyncValue<HugoEvent> next) {
        if (!ref.mounted) return;
        next.whenData(_handleLiveEvent);
      },
    );

    Future<void>.microtask(load);
    return const DevicesState(status: HugoScreenStatus.loading);
  }

  void _emitLog({
    required String level,
    required String msg,
    required String outcome,
  }) {
    final buildInfo = ref.read(buildInfoProvider);
    final accountId = ref.read(authStateProvider).accountId;
    ref.read(hugoDataLoggerProvider).emit(
          HugoDataLogRecord(
            ts: DateTime.now().toUtc(),
            level: level,
            msg: msg,
            event: kDevicesLogEvent,
            service: HugoDataLogRecord.serviceName,
            version: buildInfo.version,
            commit: buildInfo.commit,
            traceId: '',
            spanId: '',
            accountId: accountId,
            botId: '',
            runId: '',
            outcome: outcome,
          ),
        );
  }

  void _handleLiveEvent(HugoEvent event) {
    if (event is! DeviceRevokedEvent) return;
    final targetId = event.data.deviceId;
    var changed = false;
    final updated = state.devices.map((Device d) {
      if (d.id == targetId && d.revokedAt == null) {
        changed = true;
        return d.copyWith(revokedAt: event.at.toUtc());
      }
      return d;
    }).toList(growable: false);

    if (changed) {
      state = state.copyWith(devices: updated);
      _emitLog(
        level: 'info',
        msg: 'device revoked via live event',
        outcome: 'device_revoked_event',
      );
    }
  }

  Future<void> load({bool force = false}) async {
    final gen = ++_loadGeneration;
    final previousDevices = state.devices;
    final previousReauth = state.reauthRequests;

    if (previousDevices.isEmpty) {
      state = state.copyWith(
        status: HugoScreenStatus.loading,
        clearErrorMessage: true,
        clearErrorStatusCode: true,
      );
    }

    if (!force &&
        ref.read(connectivityStatusProvider) == ConnectivityStatus.offline) {
      state = state.copyWith(
        status: HugoScreenStatus.offline,
        devices: previousDevices,
        reauthRequests: previousReauth,
      );
      return;
    }

    final dataSource = ref.read(devicesDataSourceProvider);
    try {
      final devices = await dataSource.listDevices();
      List<ReauthRequest> reauth = const <ReauthRequest>[];
      try {
        reauth = await dataSource.listReauthRequests();
      } on HugoApiException {
        reauth = previousReauth;
      }

      if (!ref.mounted || gen != _loadGeneration) return;
      final selectedId = _resolveSelectedId(devices, state.selectedDeviceId);

      _hasLoadedData = true;
      state = state.copyWith(
        status:
            devices.isEmpty ? HugoScreenStatus.empty : HugoScreenStatus.ready,
        devices: devices,
        reauthRequests: reauth,
        selectedDeviceId: selectedId,
        clearSelectedDeviceId: selectedId == null,
        clearErrorMessage: true,
        clearErrorStatusCode: true,
      );
      if (ref.read(connectivityStatusProvider) == ConnectivityStatus.offline) {
        ref
            .read(connectivityStatusProvider.notifier)
            .setStatus(ConnectivityStatus.online);
      }
      _emitLog(
        level: 'info',
        msg: 'devices loaded',
        outcome: devices.isEmpty ? 'devices_empty' : 'devices_ready',
      );
    } on HugoApiException catch (err) {
      if (!ref.mounted || gen != _loadGeneration) return;
      if (err.isOffline) {
        ref
            .read(connectivityStatusProvider.notifier)
            .setStatus(ConnectivityStatus.offline);
        state = state.copyWith(
          status: HugoScreenStatus.offline,
          devices: previousDevices,
          reauthRequests: previousReauth,
          errorMessage: err.message,
        );
        _emitLog(
          level: 'warn',
          msg: 'devices offline fallback',
          outcome: 'devices_offline',
        );
        return;
      }

      final message = err.statusCode == 403
          ? 'Access denied (403) — you do not have permission to view linked devices.'
          : err.message;
      state = state.copyWith(
        status: HugoScreenStatus.error,
        errorMessage: message,
        errorStatusCode: err.statusCode,
      );
      _emitLog(
        level: 'warn',
        msg: 'devices load failed',
        outcome: 'devices_error_${err.statusCode ?? 'unknown'}',
      );
    } catch (_) {
      if (!ref.mounted || gen != _loadGeneration) return;
      state = state.copyWith(
        status: HugoScreenStatus.error,
        errorMessage: 'Unable to load devices.',
      );
    }
  }

  void selectDevice(String deviceId) {
    state = state.copyWith(selectedDeviceId: deviceId);
  }

  Future<bool> approveLink({
    required String userCode,
    String? deviceName,
    String? kind,
  }) async {
    if (state.isSubmitting) return false;
    final normalized = userCode.trim().toUpperCase();
    if (normalized.isEmpty) {
      state = state.copyWith(
        approveError: 'Enter a device link code (for example ABCD-1234).',
      );
      return false;
    }

    state = state.copyWith(
      isSubmitting: true,
      clearApproveError: true,
      clearBannerMessage: true,
    );

    final dataSource = ref.read(devicesDataSourceProvider);
    try {
      final resp = await dataSource.approveDeviceLink(
        DeviceLinkApproveRequest(
          userCode: normalized,
          name: (deviceName != null && deviceName.trim().isNotEmpty)
              ? deviceName.trim()
              : null,
          kind: kind,
        ),
      );
      if (!ref.mounted) return false;

      // Reload real devices; the Device record is created by the backend only
      // once the remote device completes `POST /api/v1/devices/link/poll`.
      final previousIds = state.devices
          .map((Device d) => d.id)
          .whereType<String>()
          .toSet();
      List<Device> devices = state.devices;
      try {
        devices = await dataSource.listDevices();
      } on HugoApiException {
        // Keep existing list if reload fails transiently.
      }
      if (!ref.mounted) return false;

      Device? newlyLinked;
      for (final d in devices) {
        if (d.id != null && !previousIds.contains(d.id)) {
          newlyLinked = d;
          break;
        }
      }
      final selectedId = newlyLinked?.id ??
          _resolveSelectedId(devices, state.selectedDeviceId);
      final trimmedName = deviceName?.trim();
      final label = (trimmedName != null && trimmedName.isNotEmpty)
          ? '$trimmedName (${resp.userCode})'
          : 'Code ${resp.userCode}';
      final banner = newlyLinked != null
          ? 'Device linked and approved ($label).'
          : '$label approved — waiting for the device to finish connecting.';

      state = state.copyWith(
        isSubmitting: false,
        status:
            devices.isEmpty ? HugoScreenStatus.empty : HugoScreenStatus.ready,
        devices: devices,
        selectedDeviceId: selectedId,
        clearSelectedDeviceId: selectedId == null,
        bannerMessage: banner,
      );
      _emitLog(
        level: 'info',
        msg: 'device link approved',
        outcome: 'device_approve_ok',
      );
      return true;
    } on HugoApiException catch (err) {
      if (!ref.mounted) return false;
      final String msg;
      if (err.statusCode == 410 || err.code == 'link_expired') {
        msg = 'Link code expired — request a fresh code on the device.';
      } else if (err.statusCode == 409) {
        msg = 'This link code has already been approved.';
      } else if (err.statusCode == 404) {
        msg = 'Link code not found — check the code displayed on your device.';
      } else if (err.statusCode == 422) {
        msg = 'Invalid link code format — enter the 8-character XXXX-XXXX code.';
      } else if (err.statusCode == 403) {
        msg = 'Permission denied (403) while approving device link.';
      } else {
        msg = err.message;
      }
      state = state.copyWith(
        isSubmitting: false,
        status: err.isOffline ? HugoScreenStatus.offline : state.status,
        approveError: msg,
      );
      _emitLog(
        level: 'warn',
        msg: 'device link approval failed',
        outcome: 'device_approve_error_${err.statusCode ?? 'unknown'}',
      );
      return false;
    } catch (_) {
      if (!ref.mounted) return false;
      state = state.copyWith(
        isSubmitting: false,
        approveError: 'Unable to approve device link.',
      );
      return false;
    } finally {
      if (ref.mounted && state.isSubmitting) {
        state = state.copyWith(isSubmitting: false);
      }
    }
  }

  Future<void> revokeDevice(String deviceId) async {
    if (state.isSubmitting) return;
    state = state.copyWith(
      isSubmitting: true,
      clearBannerMessage: true,
    );
    try {
      final revoked = await ref.read(devicesDataSourceProvider).revokeDevice(
            deviceId,
            reason: 'user_revoked',
          );
      if (!ref.mounted) return;
      final updated = state.devices
          .map((Device d) => d.id == deviceId ? revoked : d)
          .toList(growable: false);
      state = state.copyWith(
        isSubmitting: false,
        devices: updated,
        bannerMessage: '${revoked.name ?? deviceId} marked revoked.',
      );
      _emitLog(
        level: 'info',
        msg: 'device revoked',
        outcome: 'device_revoke_ok',
      );
    } on HugoApiException catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        isSubmitting: false,
        status: err.isOffline ? HugoScreenStatus.offline : state.status,
        bannerMessage: err.statusCode == 403
            ? 'Permission denied (403) while revoking device.'
            : err.message,
      );
    } catch (_) {
      if (!ref.mounted) return;
      state = state.copyWith(
        isSubmitting: false,
        bannerMessage: 'Unable to revoke device.',
      );
    } finally {
      if (ref.mounted && state.isSubmitting) {
        state = state.copyWith(isSubmitting: false);
      }
    }
  }

  Future<void> approveReauth(
    String requestId, {
    ReauthDecision decision = ReauthDecision.ReauthDecisionApprove,
  }) async {
    if (state.isSubmitting) return;
    state = state.copyWith(isSubmitting: true, clearBannerMessage: true);
    try {
      final resp = await ref.read(devicesDataSourceProvider).approveReauthRequest(
            requestId,
            decision: decision,
          );
      if (!ref.mounted) return;
      final updatedReauth = state.reauthRequests
          .map(
            (ReauthRequest r) =>
                r.id == requestId ? r.copyWith(status: resp.status) : r,
          )
          .toList(growable: false);
      state = state.copyWith(
        isSubmitting: false,
        reauthRequests: updatedReauth,
        bannerMessage: decision == ReauthDecision.ReauthDecisionApprove
            ? 'Re-authorization approved.'
            : 'Re-authorization denied.',
      );
      _emitLog(
        level: 'info',
        msg: 'reauth decision recorded',
        outcome: 'device_reauth_${decision.value}',
      );
    } on HugoApiException catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        isSubmitting: false,
        bannerMessage: err.message,
      );
    } catch (_) {
      if (!ref.mounted) return;
      state = state.copyWith(
        isSubmitting: false,
        bannerMessage: 'Unable to submit re-authorization decision.',
      );
    } finally {
      if (ref.mounted && state.isSubmitting) {
        state = state.copyWith(isSubmitting: false);
      }
    }
  }

  static String? _resolveSelectedId(List<Device> items, String? current) {
    if (items.isEmpty) return null;
    if (current != null && items.any((Device d) => d.id == current)) {
      return current;
    }
    return items.first.id;
  }
}

final devicesControllerProvider =
    NotifierProvider.autoDispose<DevicesController, DevicesState>(
  DevicesController.new,
);
