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

/// Structured event name emitted by `FL-COMPANIONS`.
const String kCompanionsLogEvent = 'fl.fl_companions';

/// Data-source contract backing `S15` (`/companions`) strictly with generated
/// `hugo_api` types (`Computer`, `Entitlements`).
abstract interface class CompanionsDataSource {
  Future<List<Computer>> listComputers();
  Future<Entitlements?> getEntitlements();
  Future<Computer> createComputer({
    required String name,
    required String provider,
    required String size,
    required String region,
    required bool alwaysOn,
    String? idempotencyKey,
  });
  Future<Computer> getComputer(String computerId);
  Future<Computer> updateComputer(
    String computerId, {
    String? name,
    String? size,
    String? region,
    bool? alwaysOn,
    String? idempotencyKey,
  });
  Future<void> deleteComputer(
    String computerId, {
    String? idempotencyKey,
  });
  Future<Computer> wakeComputer(
    String computerId, {
    String? idempotencyKey,
  });
  Future<Computer> sleepComputer(
    String computerId, {
    String? idempotencyKey,
  });
}

/// Default `CompanionsDataSource` delegating to generated `ComputersApi` and
/// `EntitlementsApi` via `hugoApiProvider`.
class ApiCompanionsDataSource implements CompanionsDataSource {
  ApiCompanionsDataSource(this._api);

  final HugoApi _api;

  @override
  Future<List<Computer>> listComputers() async {
    try {
      final resp = await _api.getComputersApi().listComputers();
      return List<Computer>.unmodifiable(
        resp.data?.items ?? const <Computer>[],
      );
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<Entitlements?> getEntitlements() async {
    try {
      final resp = await _api.getEntitlementsApi().getEntitlements();
      return resp.data;
    } on DioException catch (err) {
      final apiErr = HugoApiException.fromDio(err);
      // Entitlements are supplemental for limit display; do not fail the whole
      // screen if an account lacks entitlement:read, but propagate offline/5xx.
      if (apiErr.statusCode == 403 || apiErr.statusCode == 404) {
        return null;
      }
      throw apiErr;
    }
  }

  @override
  Future<Computer> createComputer({
    required String name,
    required String provider,
    required String size,
    required String region,
    required bool alwaysOn,
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _api.getComputersApi().createComputer(
            idempotencyKey: resolveIdempotencyKey(idempotencyKey),
            requestBody: <String, Object?>{
              'name': name,
              'provider': provider,
              'size': size,
              'region': region,
              'role': 'primary',
              'always_on': alwaysOn,
            },
          );
      final created = resp.data;
      if (created == null) {
        throw const HugoApiException(message: 'Empty computer response');
      }
      return created;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<Computer> getComputer(String computerId) async {
    try {
      final resp =
          await _api.getComputersApi().getComputer(computerId: computerId);
      final data = resp.data;
      if (data == null) {
        throw const HugoApiException(message: 'Empty computer response');
      }
      return data;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<Computer> updateComputer(
    String computerId, {
    String? name,
    String? size,
    String? region,
    bool? alwaysOn,
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _api.getComputersApi().updateComputer(
            computerId: computerId,
            idempotencyKey: resolveIdempotencyKey(idempotencyKey),
            requestBody: <String, Object?>{
              'name': ?name,
              'size': ?size,
              'region': ?region,
              'always_on': ?alwaysOn,
            },
          );
      final updated = resp.data;
      if (updated == null) {
        throw const HugoApiException(message: 'Empty computer response');
      }
      return updated;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<void> deleteComputer(
    String computerId, {
    String? idempotencyKey,
  }) async {
    try {
      await _api.getComputersApi().deleteComputer(
            computerId: computerId,
            idempotencyKey: resolveIdempotencyKey(idempotencyKey),
          );
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<Computer> wakeComputer(
    String computerId, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _api.getComputersApi().wakeComputer(
            computerId: computerId,
            idempotencyKey: resolveIdempotencyKey(idempotencyKey),
            requestBody: const <String, Object?>{'reason': 'user_requested'},
          );
      final updated = resp.data;
      if (updated == null) {
        throw const HugoApiException(message: 'Empty computer response');
      }
      return updated;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<Computer> sleepComputer(
    String computerId, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _api.getComputersApi().sleepComputer(
            computerId: computerId,
            idempotencyKey: resolveIdempotencyKey(idempotencyKey),
            requestBody: const <String, Object?>{'reason': 'user_requested'},
          );
      final updated = resp.data;
      if (updated == null) {
        throw const HugoApiException(message: 'Empty computer response');
      }
      return updated;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }
}

final companionsDataSourceProvider = Provider<CompanionsDataSource>(
  (ref) => ApiCompanionsDataSource(ref.watch(hugoApiProvider)),
);

/// Immutable view state for `S15 Companions` (`/companions`).
@immutable
class CompanionsState {
  const CompanionsState({
    this.status = HugoScreenStatus.loading,
    this.computers = const <Computer>[],
    this.entitlements,
    this.selectedComputerId,
    this.showCreateForm = false,
    this.isSubmitting = false,
    this.pendingComputerId,
    this.errorMessage,
    this.errorStatusCode,
    this.bannerMessage,
    this.limitReached = false,
    this.limitMessage,
  });

  final HugoScreenStatus status;
  final List<Computer> computers;
  final Entitlements? entitlements;
  final String? selectedComputerId;
  final bool showCreateForm;
  final bool isSubmitting;
  final String? pendingComputerId;
  final String? errorMessage;
  final int? errorStatusCode;
  final String? bannerMessage;
  final bool limitReached;
  final String? limitMessage;

  Computer? get selectedComputer {
    if (computers.isEmpty) return null;
    final id = selectedComputerId;
    if (id != null) {
      for (final c in computers) {
        if (c.id == id) return c;
      }
    }
    return computers.first;
  }

  bool get isAtAccountCompanionLimit {
    final ent = entitlements;
    if (ent == null) return false;
    return ent.usage.companions >= ent.limits.maxCompanions;
  }

  bool get isAtCompanionLimit => limitReached || isAtAccountCompanionLimit;

  /// Member-allocation refusals (`scope: member`, `upgrade: false`) cannot be
  /// resolved via an account plan upgrade link.
  bool get isMemberAllocationLimit =>
      (limitMessage ?? '').toLowerCase().contains('member companion allocation');

  String get effectiveLimitMessage {
    if (limitMessage != null && limitMessage!.isNotEmpty) {
      return limitMessage!;
    }
    final ent = entitlements;
    if (ent != null) {
      return 'Companion limit reached (${ent.usage.companions} of '
          '${ent.limits.maxCompanions} on ${ent.planName}). Upgrade your plan '
          'to add more companions.';
    }
    return 'Companion limit reached on your current plan. View plan options to upgrade.';
  }

  CompanionsState copyWith({
    HugoScreenStatus? status,
    List<Computer>? computers,
    Entitlements? entitlements,
    bool clearEntitlements = false,
    String? selectedComputerId,
    bool clearSelectedComputerId = false,
    bool? showCreateForm,
    bool? isSubmitting,
    String? pendingComputerId,
    bool clearPendingComputerId = false,
    String? errorMessage,
    bool clearErrorMessage = false,
    int? errorStatusCode,
    bool clearErrorStatusCode = false,
    String? bannerMessage,
    bool clearBannerMessage = false,
    bool? limitReached,
    String? limitMessage,
    bool clearLimitMessage = false,
  }) {
    return CompanionsState(
      status: status ?? this.status,
      computers: computers ?? this.computers,
      entitlements:
          clearEntitlements ? null : (entitlements ?? this.entitlements),
      selectedComputerId: clearSelectedComputerId
          ? null
          : (selectedComputerId ?? this.selectedComputerId),
      showCreateForm: showCreateForm ?? this.showCreateForm,
      isSubmitting: isSubmitting ?? this.isSubmitting,
      pendingComputerId: clearPendingComputerId
          ? null
          : (pendingComputerId ?? this.pendingComputerId),
      errorMessage:
          clearErrorMessage ? null : (errorMessage ?? this.errorMessage),
      errorStatusCode: clearErrorStatusCode
          ? null
          : (errorStatusCode ?? this.errorStatusCode),
      bannerMessage:
          clearBannerMessage ? null : (bannerMessage ?? this.bannerMessage),
      limitReached: limitReached ?? this.limitReached,
      limitMessage:
          clearLimitMessage ? null : (limitMessage ?? this.limitMessage),
    );
  }
}

/// Riverpod controller for `FL-COMPANIONS` (`S15`, `/companions`).
class CompanionsController extends Notifier<CompanionsState> {
  int _loadGeneration = 0;
  bool _hasLoadedData = false;

  @override
  CompanionsState build() {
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
              status: state.computers.isEmpty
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
    return const CompanionsState(status: HugoScreenStatus.loading);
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
            event: kCompanionsLogEvent,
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
    if (event is! ComputerStateEvent) return;
    final computerId = event.data.computerId;
    final nextState = event.data.state;

    if (nextState == 'gone') {
      final remaining = state.computers
          .where((Computer c) => c.id != computerId)
          .toList(growable: false);
      state = state.copyWith(
        computers: remaining,
        selectedComputerId: remaining.isEmpty
            ? null
            : (state.selectedComputerId == computerId
                ? remaining.first.id
                : state.selectedComputerId),
        clearSelectedComputerId: remaining.isEmpty,
        status: remaining.isEmpty && state.status == HugoScreenStatus.ready
            ? HugoScreenStatus.empty
            : state.status,
      );
      return;
    }

    var changed = false;
    final updated = state.computers.map((Computer c) {
      if (c.id == computerId) {
        changed = true;
        return c.copyWith(state: nextState);
      }
      return c;
    }).toList(growable: false);

    if (changed) {
      state = state.copyWith(computers: updated);
      _emitLog(
        level: 'info',
        msg: 'companion live state updated',
        outcome: 'computer_state_$nextState',
      );
    }
  }

  Future<void> load({bool force = false}) async {
    final gen = ++_loadGeneration;
    final previousComputers = state.computers;
    final previousEntitlements = state.entitlements;

    if (previousComputers.isEmpty) {
      state = state.copyWith(
        status: HugoScreenStatus.loading,
        clearErrorMessage: true,
        clearErrorStatusCode: true,
      );
    }

    final connectivity = ref.read(connectivityStatusProvider);
    if (!force && connectivity == ConnectivityStatus.offline) {
      state = state.copyWith(
        status: HugoScreenStatus.offline,
        computers: previousComputers,
        entitlements: previousEntitlements,
      );
      return;
    }

    final dataSource = ref.read(companionsDataSourceProvider);
    try {
      final results = await Future.wait<Object?>(<Future<Object?>>[
        dataSource.listComputers(),
        dataSource.getEntitlements(),
      ]);
      if (!ref.mounted || gen != _loadGeneration) return;

      final computers = results[0]! as List<Computer>;
      final entitlements = results[1] as Entitlements?;
      final selectedId = _resolveSelectedId(computers, state.selectedComputerId);
      final atLimit = entitlements != null &&
          entitlements.usage.companions >= entitlements.limits.maxCompanions;

      _hasLoadedData = true;
      state = state.copyWith(
        status:
            computers.isEmpty ? HugoScreenStatus.empty : HugoScreenStatus.ready,
        computers: computers,
        entitlements: entitlements,
        selectedComputerId: selectedId,
        clearSelectedComputerId: selectedId == null,
        limitReached: atLimit,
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
        msg: 'companions loaded',
        outcome: computers.isEmpty ? 'companions_empty' : 'companions_ready',
      );
    } on HugoApiException catch (err) {
      if (!ref.mounted || gen != _loadGeneration) return;
      if (err.isOffline) {
        ref
            .read(connectivityStatusProvider.notifier)
            .setStatus(ConnectivityStatus.offline);
        state = state.copyWith(
          status: HugoScreenStatus.offline,
          computers: previousComputers,
          entitlements: previousEntitlements,
          errorMessage: err.message,
        );
        _emitLog(
          level: 'warn',
          msg: 'companions offline fallback',
          outcome: 'companions_offline',
        );
        return;
      }

      final message = err.statusCode == 403
          ? 'Access denied (403) — you do not have permission to view companions.'
          : err.message;
      state = state.copyWith(
        status: HugoScreenStatus.error,
        errorMessage: message,
        errorStatusCode: err.statusCode,
      );
      _emitLog(
        level: 'warn',
        msg: 'companions load failed',
        outcome: 'companions_error_${err.statusCode ?? 'unknown'}',
      );
    } catch (_) {
      if (!ref.mounted || gen != _loadGeneration) return;
      state = state.copyWith(
        status: HugoScreenStatus.error,
        errorMessage: 'Unable to load companion computers.',
      );
    }
  }

  void selectComputer(String computerId) {
    state = state.copyWith(selectedComputerId: computerId);
  }

  void openCreateForm() {
    state = state.copyWith(
      showCreateForm: true,
      clearBannerMessage: true,
      clearErrorMessage: true,
    );
  }

  void closeCreateForm() {
    state = state.copyWith(showCreateForm: false);
  }

  Future<bool> createCompanion({
    required String name,
    required String provider,
    required String size,
    required String region,
    bool alwaysOn = false,
  }) async {
    if (state.isSubmitting) return false;
    final trimmedName = name.trim();
    if (trimmedName.isEmpty) {
      state = state.copyWith(bannerMessage: 'Enter a name for this companion.');
      return false;
    }

    final isLocalDocker = _isLocalDockerSpec(provider);
    if (!isLocalDocker && state.isAtAccountCompanionLimit) {
      state = state.copyWith(
        limitReached: true,
        clearLimitMessage: true,
        clearBannerMessage: true,
      );
      _emitLog(
        level: 'warn',
        msg: 'companion create blocked by entitlement limit',
        outcome: 'companion_limit_reached',
      );
      return false;
    }

    final provisionalId = 'creating-${DateTime.now().microsecondsSinceEpoch}';
    final provisional = Computer(
      id: provisionalId,
      name: trimmedName,
      provider: provider,
      size: size,
      region: region.trim().isEmpty ? 'us-east-1' : region.trim(),
      state: 'creating',
      role: 'primary',
      alwaysOn: alwaysOn,
      createdAt: DateTime.now().toUtc(),
    );

    final priorComputers = state.computers;
    state = state.copyWith(
      isSubmitting: true,
      status: HugoScreenStatus.ready,
      computers: <Computer>[provisional, ...priorComputers],
      selectedComputerId: provisionalId,
      clearBannerMessage: true,
      clearErrorMessage: true,
    );

    try {
      final created = await ref.read(companionsDataSourceProvider).createComputer(
            name: trimmedName,
            provider: provider,
            size: size,
            region: region.trim().isEmpty ? 'us-east-1' : region.trim(),
            alwaysOn: alwaysOn,
          );
      if (!ref.mounted) return false;

      final nextList = <Computer>[
        created,
        ...priorComputers.where((Computer c) => c.id != created.id),
      ];
      final ent = state.entitlements;
      final createdIsLocalDocker = _isLocalDockerComputer(created) || isLocalDocker;
      final updatedEnt = ent == null
          ? null
          : createdIsLocalDocker
              ? ent.copyWith(
                  usage: ent.usage.copyWith(
                    localDockerComputers: ent.usage.localDockerComputers + 1,
                  ),
                )
              : ent.copyWith(
                  usage: ent.usage.copyWith(
                    companions: ent.usage.companions + 1,
                    alwaysOn:
                        alwaysOn ? ent.usage.alwaysOn + 1 : ent.usage.alwaysOn,
                  ),
                );
      final atLimit = updatedEnt != null
          ? updatedEnt.usage.companions >= updatedEnt.limits.maxCompanions
          : state.limitReached;

      state = state.copyWith(
        isSubmitting: false,
        showCreateForm: false,
        status: HugoScreenStatus.ready,
        computers: nextList,
        entitlements: updatedEnt,
        selectedComputerId: created.id ?? provisionalId,
        limitReached: atLimit,
        clearLimitMessage: true,
        bannerMessage:
            'Companion ${created.name ?? trimmedName} is ${created.state ?? 'running'}.',
      );
      _emitLog(
        level: 'info',
        msg: 'companion created',
        outcome: 'companion_created',
      );
      return true;
    } on HugoApiException catch (err) {
      if (!ref.mounted) return false;
      final isLimit = _isCompanionLimitError(err);
      state = state.copyWith(
        isSubmitting: false,
        computers: priorComputers,
        status: priorComputers.isEmpty
            ? HugoScreenStatus.empty
            : (err.isOffline ? HugoScreenStatus.offline : HugoScreenStatus.ready),
        selectedComputerId: _resolveSelectedId(priorComputers, null),
        clearSelectedComputerId: priorComputers.isEmpty,
        limitReached: isLimit ? true : state.limitReached,
        limitMessage: isLimit ? err.message : state.limitMessage,
        clearBannerMessage: isLimit,
        bannerMessage: isLimit
            ? null
            : (err.statusCode == 403
                ? 'Permission denied (403) while creating companion.'
                : err.message),
      );
      _emitLog(
        level: 'warn',
        msg: 'companion create failed',
        outcome: isLimit
            ? 'companion_limit_exceeded'
            : 'companion_create_error_${err.statusCode ?? 'unknown'}',
      );
      return false;
    } catch (_) {
      if (!ref.mounted) return false;
      state = state.copyWith(
        isSubmitting: false,
        computers: priorComputers,
        status: priorComputers.isEmpty
            ? HugoScreenStatus.empty
            : HugoScreenStatus.ready,
        selectedComputerId: _resolveSelectedId(priorComputers, null),
        clearSelectedComputerId: priorComputers.isEmpty,
        bannerMessage: 'Unable to create companion computer.',
      );
      return false;
    } finally {
      if (ref.mounted && state.isSubmitting) {
        state = state.copyWith(isSubmitting: false);
      }
    }
  }

  Future<void> wakeCompanion(String computerId) async {
    if (state.isSubmitting) return;
    state = state.copyWith(
      isSubmitting: true,
      pendingComputerId: computerId,
      clearBannerMessage: true,
    );
    try {
      final updated =
          await ref.read(companionsDataSourceProvider).wakeComputer(computerId);
      if (!ref.mounted) return;
      final nextList = state.computers
          .map((Computer c) => c.id == computerId ? updated : c)
          .toList(growable: false);
      state = state.copyWith(
        isSubmitting: false,
        clearPendingComputerId: true,
        computers: nextList,
        bannerMessage:
            '${updated.name ?? computerId} is ${updated.state ?? 'running'}.',
      );
      _emitLog(
        level: 'info',
        msg: 'companion woke',
        outcome: 'companion_wake_ok',
      );
    } on HugoApiException catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        isSubmitting: false,
        clearPendingComputerId: true,
        status: err.isOffline ? HugoScreenStatus.offline : state.status,
        bannerMessage: err.statusCode == 403
            ? 'Permission denied (403) while waking companion.'
            : err.message,
      );
    } catch (_) {
      if (!ref.mounted) return;
      state = state.copyWith(
        isSubmitting: false,
        clearPendingComputerId: true,
        bannerMessage: 'Unable to wake companion computer.',
      );
    } finally {
      if (ref.mounted && state.isSubmitting) {
        state = state.copyWith(
          isSubmitting: false,
          clearPendingComputerId: true,
        );
      }
    }
  }

  Future<void> sleepCompanion(String computerId) async {
    if (state.isSubmitting) return;
    state = state.copyWith(
      isSubmitting: true,
      pendingComputerId: computerId,
      clearBannerMessage: true,
    );
    try {
      final updated = await ref
          .read(companionsDataSourceProvider)
          .sleepComputer(computerId);
      if (!ref.mounted) return;
      final nextList = state.computers
          .map((Computer c) => c.id == computerId ? updated : c)
          .toList(growable: false);
      state = state.copyWith(
        isSubmitting: false,
        clearPendingComputerId: true,
        computers: nextList,
        bannerMessage:
            '${updated.name ?? computerId} is ${updated.state ?? 'stopped'}.',
      );
      _emitLog(
        level: 'info',
        msg: 'companion slept',
        outcome: 'companion_sleep_ok',
      );
    } on HugoApiException catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        isSubmitting: false,
        clearPendingComputerId: true,
        status: err.isOffline ? HugoScreenStatus.offline : state.status,
        bannerMessage: err.statusCode == 403
            ? 'Permission denied (403) while sleeping companion.'
            : err.message,
      );
    } catch (_) {
      if (!ref.mounted) return;
      state = state.copyWith(
        isSubmitting: false,
        clearPendingComputerId: true,
        bannerMessage: 'Unable to sleep companion computer.',
      );
    } finally {
      if (ref.mounted && state.isSubmitting) {
        state = state.copyWith(
          isSubmitting: false,
          clearPendingComputerId: true,
        );
      }
    }
  }

  Future<void> resizeCompanion(
    String computerId, {
    required String size,
    bool? alwaysOn,
  }) async {
    if (state.isSubmitting) return;
    state = state.copyWith(
      isSubmitting: true,
      pendingComputerId: computerId,
      clearBannerMessage: true,
    );
    try {
      final updated = await ref.read(companionsDataSourceProvider).updateComputer(
            computerId,
            size: size,
            alwaysOn: alwaysOn,
          );
      if (!ref.mounted) return;
      final nextList = state.computers
          .map((Computer c) => c.id == computerId ? updated : c)
          .toList(growable: false);
      state = state.copyWith(
        isSubmitting: false,
        clearPendingComputerId: true,
        computers: nextList,
        bannerMessage: 'Updated ${updated.name ?? computerId} to $size.',
      );
    } on HugoApiException catch (err) {
      if (!ref.mounted) return;
      final isLimit = _isCompanionLimitError(err);
      state = state.copyWith(
        isSubmitting: false,
        clearPendingComputerId: true,
        limitReached: isLimit ? true : state.limitReached,
        limitMessage: isLimit ? err.message : state.limitMessage,
        bannerMessage: err.message,
      );
    } catch (_) {
      if (!ref.mounted) return;
      state = state.copyWith(
        isSubmitting: false,
        clearPendingComputerId: true,
        bannerMessage: 'Unable to update companion computer.',
      );
    } finally {
      if (ref.mounted && state.isSubmitting) {
        state = state.copyWith(
          isSubmitting: false,
          clearPendingComputerId: true,
        );
      }
    }
  }

  Future<void> destroyCompanion(String computerId) async {
    if (state.isSubmitting) return;
    state = state.copyWith(
      isSubmitting: true,
      pendingComputerId: computerId,
      clearBannerMessage: true,
    );
    try {
      Computer? removedTarget;
      for (final c in state.computers) {
        if (c.id == computerId) {
          removedTarget = c;
          break;
        }
      }

      await ref.read(companionsDataSourceProvider).deleteComputer(computerId);
      if (!ref.mounted) return;
      final remaining = state.computers
          .where((Computer c) => c.id != computerId)
          .toList(growable: false);
      final wasLocalDocker =
          removedTarget != null && _isLocalDockerComputer(removedTarget);
      final wasAlwaysOn = removedTarget?.alwaysOn == true;
      final ent = state.entitlements;
      final updatedEnt = ent == null
          ? null
          : wasLocalDocker
              ? ent.copyWith(
                  usage: ent.usage.copyWith(
                    localDockerComputers: ent.usage.localDockerComputers > 0
                        ? ent.usage.localDockerComputers - 1
                        : 0,
                  ),
                )
              : ent.copyWith(
                  usage: ent.usage.copyWith(
                    companions: ent.usage.companions > 0
                        ? ent.usage.companions - 1
                        : 0,
                    alwaysOn: wasAlwaysOn && ent.usage.alwaysOn > 0
                        ? ent.usage.alwaysOn - 1
                        : ent.usage.alwaysOn,
                  ),
                );
      final atLimit = updatedEnt != null &&
          updatedEnt.usage.companions >= updatedEnt.limits.maxCompanions;

      state = state.copyWith(
        isSubmitting: false,
        clearPendingComputerId: true,
        computers: remaining,
        entitlements: updatedEnt,
        selectedComputerId: remaining.isEmpty ? null : remaining.first.id,
        clearSelectedComputerId: remaining.isEmpty,
        status: remaining.isEmpty
            ? HugoScreenStatus.empty
            : HugoScreenStatus.ready,
        limitReached: atLimit,
        clearLimitMessage: !atLimit,
        bannerMessage: 'Companion removed.',
      );
      _emitLog(
        level: 'info',
        msg: 'companion destroyed',
        outcome: 'companion_destroy_ok',
      );
    } on HugoApiException catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        isSubmitting: false,
        clearPendingComputerId: true,
        status: err.isOffline ? HugoScreenStatus.offline : state.status,
        bannerMessage: err.statusCode == 403
            ? 'Permission denied (403) while destroying companion.'
            : err.message,
      );
    } catch (_) {
      if (!ref.mounted) return;
      state = state.copyWith(
        isSubmitting: false,
        clearPendingComputerId: true,
        bannerMessage: 'Unable to destroy companion computer.',
      );
    } finally {
      if (ref.mounted && state.isSubmitting) {
        state = state.copyWith(
          isSubmitting: false,
          clearPendingComputerId: true,
        );
      }
    }
  }

  static String? _resolveSelectedId(List<Computer> items, String? current) {
    if (items.isEmpty) return null;
    if (current != null && items.any((Computer c) => c.id == current)) {
      return current;
    }
    return items.first.id;
  }

  static bool _isLocalDockerSpec(String? provider, [String? computerRole]) {
    final p = (provider ?? '').trim().toLowerCase();
    final r = (computerRole ?? '').trim().toLowerCase();
    return p == 'docker' || r == 'host';
  }

  static bool _isLocalDockerComputer(Computer computer) =>
      _isLocalDockerSpec(computer.provider, computer.role);

  static bool _isCompanionLimitError(HugoApiException err) {
    final code = (err.code ?? '').trim().toLowerCase();
    return code == 'companion_limit';
  }
}

final companionsControllerProvider =
    NotifierProvider.autoDispose<CompanionsController, CompanionsState>(
  CompanionsController.new,
);
