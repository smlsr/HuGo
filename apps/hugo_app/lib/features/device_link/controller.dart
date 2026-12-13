import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:meta/meta.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import '../../data/data.dart';
import '../../platform/build_info.dart';

/// Structured event name emitted by `FL-DEVICE-LINK`.
const String kDeviceLinkLogEvent = 'fl.fl_device_link';

/// Data-source contract backing `S30 Link a device` (`/link`) strictly via
/// generated `DevicesApi.approveDeviceLink`.
abstract interface class DeviceLinkDataSource {
  Future<DeviceLinkApproveResponse> approveDeviceLink(
    DeviceLinkApproveRequest request, {
    String? idempotencyKey,
  });
}

class ApiDeviceLinkDataSource implements DeviceLinkDataSource {
  ApiDeviceLinkDataSource(this._api);

  final HugoApi _api;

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
}

final deviceLinkDataSourceProvider = Provider<DeviceLinkDataSource>(
  (ref) => ApiDeviceLinkDataSource(ref.watch(hugoApiProvider)),
);

/// Input mode on `S30 Link a device`.
enum DeviceLinkInputMode {
  manualCode,
  qrScan,
}

/// Immutable view state for `S30 Link a device` (`/link`).
@immutable
class DeviceLinkState {
  const DeviceLinkState({
    this.status = HugoScreenStatus.ready,
    this.inputMode = DeviceLinkInputMode.manualCode,
    this.isSubmitting = false,
    this.approvedResponse,
    this.approvedDeviceName,
    this.validationError,
    this.errorMessage,
    this.errorStatusCode,
  });

  final HugoScreenStatus status;
  final DeviceLinkInputMode inputMode;
  final bool isSubmitting;
  final DeviceLinkApproveResponse? approvedResponse;
  final String? approvedDeviceName;
  final String? validationError;
  final String? errorMessage;
  final int? errorStatusCode;

  DeviceLinkState copyWith({
    HugoScreenStatus? status,
    DeviceLinkInputMode? inputMode,
    bool? isSubmitting,
    DeviceLinkApproveResponse? approvedResponse,
    bool clearApprovedResponse = false,
    String? approvedDeviceName,
    bool clearApprovedDeviceName = false,
    String? validationError,
    bool clearValidationError = false,
    String? errorMessage,
    bool clearErrorMessage = false,
    int? errorStatusCode,
    bool clearErrorStatusCode = false,
  }) {
    return DeviceLinkState(
      status: status ?? this.status,
      inputMode: inputMode ?? this.inputMode,
      isSubmitting: isSubmitting ?? this.isSubmitting,
      approvedResponse: clearApprovedResponse
          ? null
          : (approvedResponse ?? this.approvedResponse),
      approvedDeviceName: clearApprovedDeviceName
          ? null
          : (approvedDeviceName ?? this.approvedDeviceName),
      validationError: clearValidationError
          ? null
          : (validationError ?? this.validationError),
      errorMessage:
          clearErrorMessage ? null : (errorMessage ?? this.errorMessage),
      errorStatusCode: clearErrorStatusCode
          ? null
          : (errorStatusCode ?? this.errorStatusCode),
    );
  }
}

/// Normalizes a user-entered code into `XXXX-XXXX` uppercase form.
String normalizeLinkCode(String raw) {
  final stripped = raw.replaceAll(RegExp(r'[^A-Za-z0-9]'), '').toUpperCase();
  if (stripped.length == 8) {
    return '${stripped.substring(0, 4)}-${stripped.substring(4)}';
  }
  return raw.trim().toUpperCase();
}

/// Riverpod controller for `FL-DEVICE-LINK` (`S30`, `/link`).
class DeviceLinkController extends Notifier<DeviceLinkState> {
  @override
  DeviceLinkState build() {
    ref.watch(authStateProvider);
    ref.watch(activeAccountIdProvider);

    ref.listen<ConnectivityStatus>(
      connectivityStatusProvider,
      (ConnectivityStatus? prev, ConnectivityStatus next) {
        if (!ref.mounted) return;
        if (next == ConnectivityStatus.offline) {
          state = state.copyWith(status: HugoScreenStatus.offline);
        } else if (next == ConnectivityStatus.online &&
            state.status == HugoScreenStatus.offline) {
          state = state.copyWith(
            status: state.inputMode == DeviceLinkInputMode.qrScan
                ? HugoScreenStatus.empty
                : HugoScreenStatus.ready,
          );
        }
      },
    );

    final connectivity = ref.read(connectivityStatusProvider);
    return DeviceLinkState(
      status: connectivity == ConnectivityStatus.offline
          ? HugoScreenStatus.offline
          : HugoScreenStatus.ready,
    );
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
            event: kDeviceLinkLogEvent,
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

  void setInputMode(DeviceLinkInputMode mode) {
    if (mode == DeviceLinkInputMode.qrScan) {
      state = state.copyWith(
        inputMode: mode,
        status: HugoScreenStatus.empty,
        clearValidationError: true,
        clearErrorMessage: true,
      );
    } else {
      final isOffline =
          ref.read(connectivityStatusProvider) == ConnectivityStatus.offline;
      state = state.copyWith(
        inputMode: mode,
        status: isOffline ? HugoScreenStatus.offline : HugoScreenStatus.ready,
        clearValidationError: true,
        clearErrorMessage: true,
      );
    }
  }

  void resetError() {
    final isOffline =
        ref.read(connectivityStatusProvider) == ConnectivityStatus.offline;
    state = state.copyWith(
      status: isOffline ? HugoScreenStatus.offline : HugoScreenStatus.ready,
      clearErrorMessage: true,
      clearErrorStatusCode: true,
      clearValidationError: true,
    );
  }

  void clearApproval() {
    if (!ref.mounted) return;
    if (state.approvedResponse == null &&
        state.approvedDeviceName == null &&
        state.validationError == null &&
        state.errorMessage == null &&
        state.errorStatusCode == null) {
      return;
    }
    final isOffline =
        ref.read(connectivityStatusProvider) == ConnectivityStatus.offline;
    state = state.copyWith(
      status: isOffline ? HugoScreenStatus.offline : HugoScreenStatus.ready,
      clearApprovedResponse: true,
      clearApprovedDeviceName: true,
      clearValidationError: true,
      clearErrorMessage: true,
      clearErrorStatusCode: true,
    );
  }

  Future<bool> submitCode({
    required String rawCode,
    String? deviceName,
    String kind = 'desktop',
  }) async {
    if (state.isSubmitting) return false;
    final normalized = normalizeLinkCode(rawCode);
    if (normalized.isEmpty) {
      state = state.copyWith(
        validationError: 'Enter the 8-character code displayed on your device.',
      );
      return false;
    }

    if (ref.read(connectivityStatusProvider) == ConnectivityStatus.offline) {
      state = state.copyWith(
        status: HugoScreenStatus.offline,
        validationError: 'Reconnect to approve a device link.',
      );
      return false;
    }

    state = state.copyWith(
      status: HugoScreenStatus.loading,
      isSubmitting: true,
      clearValidationError: true,
      clearErrorMessage: true,
      clearErrorStatusCode: true,
    );

    try {
      final trimmedName = deviceName?.trim();
      final response =
          await ref.read(deviceLinkDataSourceProvider).approveDeviceLink(
                DeviceLinkApproveRequest(
                  userCode: normalized,
                  name: (trimmedName != null && trimmedName.isNotEmpty)
                      ? trimmedName
                      : null,
                  kind: kind,
                ),
              );
      if (!ref.mounted) return false;

      state = state.copyWith(
        status: HugoScreenStatus.ready,
        isSubmitting: false,
        approvedResponse: response,
        approvedDeviceName: trimmedName,
      );
      _emitLog(
        level: 'info',
        msg: 'device link approved',
        outcome: 'device_link_approved',
      );
      return true;
    } on HugoApiException catch (err) {
      if (!ref.mounted) return false;
      if (err.isOffline) {
        ref
            .read(connectivityStatusProvider.notifier)
            .setStatus(ConnectivityStatus.offline);
        state = state.copyWith(
          status: HugoScreenStatus.offline,
          isSubmitting: false,
          errorMessage: 'Network unavailable while approving device link.',
        );
        _emitLog(
          level: 'warn',
          msg: 'device link offline',
          outcome: 'device_link_offline',
        );
        return false;
      }

      final String message;
      if (err.statusCode == 403) {
        message =
            'Access denied (403) — you do not have permission to link devices.';
      } else if (err.statusCode == 410 || err.code == 'link_expired') {
        message =
            'Link code expired — generate a fresh code on your device and try again.';
      } else if (err.statusCode == 409) {
        message = 'This link code has already been approved or consumed.';
      } else if (err.statusCode == 404) {
        message =
            'Link code not found — verify the code displayed on your device.';
      } else if (err.statusCode == 422) {
        message =
            'Invalid link code format — enter the 8-character XXXX-XXXX code.';
      } else {
        message = err.message;
      }

      state = state.copyWith(
        status: HugoScreenStatus.error,
        isSubmitting: false,
        errorMessage: message,
        errorStatusCode: err.statusCode,
      );
      _emitLog(
        level: 'warn',
        msg: 'device link approval refused',
        outcome: 'device_link_error_${err.statusCode ?? 'unknown'}',
      );
      return false;
    } catch (_) {
      if (!ref.mounted) return false;
      state = state.copyWith(
        status: HugoScreenStatus.error,
        isSubmitting: false,
        errorMessage: 'Unable to approve this device link.',
      );
      return false;
    } finally {
      if (ref.mounted && state.isSubmitting) {
        state = state.copyWith(isSubmitting: false);
      }
    }
  }
}

final deviceLinkControllerProvider =
    NotifierProvider.autoDispose<DeviceLinkController, DeviceLinkState>(
  DeviceLinkController.new,
);
