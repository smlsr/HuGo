import 'dart:async';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/events.gen.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:meta/meta.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import '../../data/data.dart';

/// Data source abstraction for S32 Credentials & Saved Logins Vault
/// (`/credentials`, `CAP-VAULT-FL`), backed strictly by generated
/// [CredentialsApi] in production.
///
/// Security invariant (`D-044`): plaintext secret material is strictly
/// write-only on `createCredential` and `rotateCredential`, and is NEVER
/// returned by any response, retained in state, or emitted in logs/errors.
abstract interface class CredentialsDataSource {
  Future<CredentialList> listCredentials({
    CredentialScope? scope,
    CredentialKind? kind,
    bool includeRevoked = true,
    int limit = 50,
  });

  Future<Credential> createCredential({
    required CreateCredentialRequest request,
    String? idempotencyKey,
  });

  Future<Credential> rotateCredential({
    required String credentialId,
    required RotateCredentialRequest request,
    String? idempotencyKey,
  });

  Future<Credential> putCredentialGrants({
    required String credentialId,
    required PutCredentialGrantsRequest request,
    String? idempotencyKey,
  });

  Future<void> revokeCredential({
    required String credentialId,
    String? idempotencyKey,
  });
}

/// Production [CredentialsDataSource] wrapping generated [CredentialsApi].
class ApiCredentialsDataSource implements CredentialsDataSource {
  ApiCredentialsDataSource({required HugoApi api})
      : _api = api.getCredentialsApi();

  final CredentialsApi _api;

  @override
  Future<CredentialList> listCredentials({
    CredentialScope? scope,
    CredentialKind? kind,
    bool includeRevoked = true,
    int limit = 50,
  }) async {
    try {
      final resp = await _api.listCredentials(
        scope: scope,
        kind: kind,
        includeRevoked: includeRevoked,
        limit: limit,
      );
      return resp.data ?? CredentialList(items: const <Credential>[]);
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<Credential> createCredential({
    required CreateCredentialRequest request,
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _api.createCredential(
        createCredentialRequest: request,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      final data = resp.data;
      if (data == null) {
        throw const HugoApiException(
          statusCode: 500,
          message: 'Empty response creating credential.',
        );
      }
      return data;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<Credential> rotateCredential({
    required String credentialId,
    required RotateCredentialRequest request,
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _api.rotateCredential(
        credentialId: credentialId,
        rotateCredentialRequest: request,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      final data = resp.data;
      if (data == null) {
        throw const HugoApiException(
          statusCode: 500,
          message: 'Empty response rotating credential.',
        );
      }
      return data;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<Credential> putCredentialGrants({
    required String credentialId,
    required PutCredentialGrantsRequest request,
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _api.putCredentialGrants(
        credentialId: credentialId,
        putCredentialGrantsRequest: request,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      final data = resp.data;
      if (data == null) {
        throw const HugoApiException(
          statusCode: 500,
          message: 'Empty response saving credential grants.',
        );
      }
      return data;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<void> revokeCredential({
    required String credentialId,
    String? idempotencyKey,
  }) async {
    try {
      await _api.deleteCredential(
        credentialId: credentialId,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }
}

final credentialsDataSourceProvider = Provider<CredentialsDataSource>(
  (ref) => ApiCredentialsDataSource(api: ref.watch(hugoApiProvider)),
);

/// Immutable view state for S32 Credentials & Saved Logins Vault.
/// Holds metadata-only [Credential] records — never plaintext secrets.
@immutable
class CredentialsState {
  const CredentialsState({
    this.status = HugoScreenStatus.loading,
    this.items = const <Credential>[],
    this.selectedId,
    this.scopeFilter,
    this.isSaving = false,
    this.isRotating = false,
    this.isSavingGrants = false,
    this.isRevoking = false,
    this.feedbackMessage,
    this.actionError,
    this.errorMessage,
  });

  final HugoScreenStatus status;
  final List<Credential> items;
  final String? selectedId;
  final CredentialScope? scopeFilter;
  final bool isSaving;
  final bool isRotating;
  final bool isSavingGrants;
  final bool isRevoking;
  final String? feedbackMessage;
  final String? actionError;
  final String? errorMessage;

  Credential? get selectedCredential {
    final target = selectedId;
    if (target == null || target.isEmpty) {
      return items.isNotEmpty ? items.first : null;
    }
    for (final item in items) {
      if (item.id == target) return item;
    }
    return items.isNotEmpty ? items.first : null;
  }

  CredentialsState copyWith({
    HugoScreenStatus? status,
    List<Credential>? items,
    String? selectedId,
    bool clearSelectedId = false,
    CredentialScope? scopeFilter,
    bool clearScopeFilter = false,
    bool? isSaving,
    bool? isRotating,
    bool? isSavingGrants,
    bool? isRevoking,
    String? feedbackMessage,
    bool clearFeedbackMessage = false,
    String? actionError,
    bool clearActionError = false,
    String? errorMessage,
    bool clearErrorMessage = false,
  }) {
    return CredentialsState(
      status: status ?? this.status,
      items: items ?? this.items,
      selectedId: clearSelectedId ? null : (selectedId ?? this.selectedId),
      scopeFilter: clearScopeFilter ? null : (scopeFilter ?? this.scopeFilter),
      isSaving: isSaving ?? this.isSaving,
      isRotating: isRotating ?? this.isRotating,
      isSavingGrants: isSavingGrants ?? this.isSavingGrants,
      isRevoking: isRevoking ?? this.isRevoking,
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

/// Builds the write-only Vault payload map matching backend resolver keys
/// (`internal/vault`, `internal/mfa/totp.go`, `internal/cloud/api/credentials`).
Map<String, String> buildCredentialPayload({
  required CredentialKind kind,
  required String secretValue,
  String? usernameHint,
}) {
  final trimmedUsername = (usernameHint ?? '').trim();
  switch (kind) {
    case CredentialKind.login:
      return <String, String>{
        if (trimmedUsername.isNotEmpty) 'username': trimmedUsername,
        'password': secretValue,
      };
    case CredentialKind.password:
      return <String, String>{'password': secretValue};
    case CredentialKind.apiToken:
      return <String, String>{'token': secretValue};
    case CredentialKind.totpSeed:
      return <String, String>{'totp_seed': secretValue};
    case CredentialKind.headerBundle:
      return <String, String>{'header': secretValue};
  }
}

/// Riverpod controller for S32 Credentials & Saved Logins Vault (`CAP-VAULT-FL`).
class CredentialsController extends Notifier<CredentialsState> {
  int _generation = 0;
  int _session = 0;
  int _mutationSeq = 0;
  final Map<String, ({int seq, Credential credential, bool isCreate})>
      _recentMutations =
      <String, ({int seq, Credential credential, bool isCreate})>{};

  @override
  CredentialsState build() {
    // Watch auth & active tenant so sign-out or tenant switches wipe cached
    // vault metadata, selection, and feedback immediately.
    final authState = ref.watch(authStateProvider);
    ref.watch(activeAccountIdProvider);
    _generation++;
    _session++;
    _mutationSeq++;
    _recentMutations.clear();

    if (!authState.isSignedIn) {
      return const CredentialsState(status: HugoScreenStatus.empty);
    }

    ref.listen<AsyncValue<HugoEvent>>(allEventsProvider, (_, next) {
      next.whenData((event) {
        if (event is CredentialUsedEvent ||
            event is CredentialRotatedEvent ||
            event is CredentialRevokedEvent) {
          unawaited(refresh(silent: true));
        }
      });
    });

    ref.listen<ConnectivityStatus>(connectivityStatusProvider, (_, next) {
      if (next == ConnectivityStatus.offline &&
          state.status == HugoScreenStatus.ready) {
        state = state.copyWith(status: HugoScreenStatus.offline);
      } else if (next == ConnectivityStatus.online &&
          state.status == HugoScreenStatus.offline) {
        unawaited(refresh());
      }
    });

    unawaited(Future<void>.microtask(() => load()));
    return const CredentialsState(status: HugoScreenStatus.loading);
  }

  Future<void> load({CredentialScope? scope}) async {
    if (!ref.mounted) return;
    final gen = ++_generation;
    state = state.copyWith(
      status: HugoScreenStatus.loading,
      scopeFilter: scope,
      clearScopeFilter: scope == null,
      clearErrorMessage: true,
      clearActionError: true,
    );
    await _fetchList(scope, generation: gen);
  }

  Future<void> setScopeFilter(CredentialScope? scope) async {
    if (!ref.mounted) return;
    final gen = ++_generation;
    state = state.copyWith(
      scopeFilter: scope,
      clearScopeFilter: scope == null,
      clearErrorMessage: true,
      clearActionError: true,
    );
    await _fetchList(scope, generation: gen);
  }

  Future<void> refresh({bool silent = false}) async {
    if (!ref.mounted) return;
    final gen = ++_generation;
    if (!silent) {
      state = state.copyWith(clearErrorMessage: true, clearActionError: true);
    }
    await _fetchList(state.scopeFilter, generation: gen);
  }

  void selectCredential(String id) {
    state = state.copyWith(
      selectedId: id,
      clearActionError: true,
    );
  }

  Future<bool> createCredential({
    required String name,
    required CredentialKind kind,
    required CredentialScope scope,
    required List<String> sitePatterns,
    String? usernameHint,
    required String secretValue,
  }) async {
    if (!ref.mounted || state.isSaving) return false;
    final trimmedName = name.trim();
    if (trimmedName.isEmpty || secretValue.isEmpty) {
      state = state.copyWith(
        actionError: 'Credential name and secret value are required.',
      );
      return false;
    }

    final session = _session;
    state = state.copyWith(
      isSaving: true,
      clearActionError: true,
      clearFeedbackMessage: true,
    );

    final payload = buildCredentialPayload(
      kind: kind,
      secretValue: secretValue,
      usernameHint: usernameHint,
    );

    try {
      final created = await ref
          .read(credentialsDataSourceProvider)
          .createCredential(
            request: CreateCredentialRequest(
              name: trimmedName,
              kind: kind,
              scope: scope,
              sitePatterns: sitePatterns,
              usernameHint: (usernameHint ?? '').trim().isEmpty
                  ? null
                  : usernameHint!.trim(),
              payload: payload,
            ),
            idempotencyKey: resolveIdempotencyKey(null),
          );
      if (!ref.mounted || session != _session) return false;

      _recentMutations[created.id] = (
        seq: ++_mutationSeq,
        credential: created,
        isCreate: true,
      );

      final visible =
          state.scopeFilter == null || state.scopeFilter == created.scope;
      final feedback = visible
          ? 'Credential "${created.name}" sealed (metadata only; plaintext never shown).'
          : 'Credential "${created.name}" sealed in ${created.scope.value} scope (hidden by current filter).';

      ref.read(hugoDataEventEmitterProvider).info(
            msg: 'vault credential created',
            outcome: 'cap_vault_fl_created',
            accountId: ref.read(activeAccountIdProvider),
          );

      if (state.status == HugoScreenStatus.loading) {
        state = state.copyWith(
          selectedId: visible ? created.id : state.selectedId,
          isSaving: false,
          feedbackMessage: feedback,
        );
        return true;
      }

      final nextItems = visible
          ? List<Credential>.unmodifiable(<Credential>[
              created,
              ...state.items.where((item) => item.id != created.id),
            ])
          : state.items;

      state = state.copyWith(
        status:
            nextItems.isEmpty ? HugoScreenStatus.empty : HugoScreenStatus.ready,
        items: nextItems,
        selectedId: visible ? created.id : state.selectedId,
        isSaving: false,
        feedbackMessage: feedback,
      );
      return true;
    } catch (err) {
      if (!ref.mounted || session != _session) return false;
      final offline = isNetworkOfflineError(err);
      ref.read(hugoDataEventEmitterProvider).warn(
            msg: 'vault credential create failed',
            outcome: offline ? 'cap_vault_fl_offline' : 'cap_vault_fl_error',
            accountId: ref.read(activeAccountIdProvider),
          );
      state = state.copyWith(
        isSaving: false,
        status: offline ? HugoScreenStatus.offline : state.status,
        actionError: _describeError(err, offline: offline),
      );
      return false;
    } finally {
      if (ref.mounted && session == _session && state.isSaving) {
        state = state.copyWith(isSaving: false);
      }
    }
  }

  Future<bool> rotateCredential({
    required Credential credential,
    String? newSecretValue,
  }) async {
    if (!ref.mounted || state.isRotating) return false;
    final session = _session;
    state = state.copyWith(
      isRotating: true,
      clearActionError: true,
      clearFeedbackMessage: true,
    );

    try {
      final updated = await ref
          .read(credentialsDataSourceProvider)
          .rotateCredential(
            credentialId: credential.id,
            request: RotateCredentialRequest(
              expectedVersion: credential.version,
              payload: (newSecretValue != null && newSecretValue.isNotEmpty)
                  ? buildCredentialPayload(
                      kind: credential.kind,
                      secretValue: newSecretValue,
                      usernameHint: credential.usernameHint,
                    )
                  : null,
            ),
            idempotencyKey: resolveIdempotencyKey(null),
          );
      if (!ref.mounted || session != _session) return false;

      _recentMutations[updated.id] = (
        seq: ++_mutationSeq,
        credential: updated,
        isCreate: false,
      );

      ref.read(hugoDataEventEmitterProvider).info(
            msg: 'vault credential rotated',
            outcome: 'cap_vault_fl_rotated',
            accountId: ref.read(activeAccountIdProvider),
          );

      final nextItems = List<Credential>.unmodifiable(
        state.items.map((item) => item.id == updated.id ? updated : item),
      );
      final visible = nextItems.any((item) => item.id == updated.id);

      state = state.copyWith(
        items: nextItems,
        selectedId: visible ? updated.id : state.selectedId,
        isRotating: false,
        feedbackMessage:
            'Credential "${updated.name}" rotated to version ${updated.version}.',
      );
      return true;
    } catch (err) {
      if (!ref.mounted || session != _session) return false;
      final offline = isNetworkOfflineError(err);
      ref.read(hugoDataEventEmitterProvider).warn(
            msg: 'vault credential rotate failed',
            outcome: offline ? 'cap_vault_fl_offline' : 'cap_vault_fl_error',
            accountId: ref.read(activeAccountIdProvider),
          );
      state = state.copyWith(
        isRotating: false,
        status: offline ? HugoScreenStatus.offline : state.status,
        actionError: _describeError(err, offline: offline),
      );
      return false;
    } finally {
      if (ref.mounted && session == _session && state.isRotating) {
        state = state.copyWith(isRotating: false);
      }
    }
  }

  Future<bool> saveBotGrants({
    required Credential credential,
    required List<String> allowedBotIds,
  }) async {
    if (!ref.mounted || state.isSavingGrants) return false;
    final session = _session;
    state = state.copyWith(
      isSavingGrants: true,
      clearActionError: true,
      clearFeedbackMessage: true,
    );

    final cleaned = allowedBotIds
        .map((id) => id.trim())
        .where((id) => id.isNotEmpty)
        .toSet()
        .toList(growable: false);

    try {
      final updated = await ref
          .read(credentialsDataSourceProvider)
          .putCredentialGrants(
            credentialId: credential.id,
            request: PutCredentialGrantsRequest(allowedBotIds: cleaned),
            idempotencyKey: resolveIdempotencyKey(null),
          );
      if (!ref.mounted || session != _session) return false;

      _recentMutations[updated.id] = (
        seq: ++_mutationSeq,
        credential: updated,
        isCreate: false,
      );

      ref.read(hugoDataEventEmitterProvider).info(
            msg: 'vault credential grants updated',
            outcome: 'cap_vault_fl_grants_saved',
            accountId: ref.read(activeAccountIdProvider),
          );

      final nextItems = List<Credential>.unmodifiable(
        state.items.map((item) => item.id == updated.id ? updated : item),
      );
      final visible = nextItems.any((item) => item.id == updated.id);

      state = state.copyWith(
        items: nextItems,
        selectedId: visible ? updated.id : state.selectedId,
        isSavingGrants: false,
        feedbackMessage:
            'Updated bot grants for "${updated.name}" (${updated.allowedBotIds.length} bots).',
      );
      return true;
    } catch (err) {
      if (!ref.mounted || session != _session) return false;
      final offline = isNetworkOfflineError(err);
      ref.read(hugoDataEventEmitterProvider).warn(
            msg: 'vault credential grants save failed',
            outcome: offline ? 'cap_vault_fl_offline' : 'cap_vault_fl_error',
            accountId: ref.read(activeAccountIdProvider),
          );
      state = state.copyWith(
        isSavingGrants: false,
        status: offline ? HugoScreenStatus.offline : state.status,
        actionError: _describeError(err, offline: offline),
      );
      return false;
    } finally {
      if (ref.mounted && session == _session && state.isSavingGrants) {
        state = state.copyWith(isSavingGrants: false);
      }
    }
  }

  Future<bool> revokeCredential(Credential credential) async {
    if (!ref.mounted || state.isRevoking) return false;
    final session = _session;
    state = state.copyWith(
      isRevoking: true,
      clearActionError: true,
      clearFeedbackMessage: true,
    );

    try {
      await ref.read(credentialsDataSourceProvider).revokeCredential(
            credentialId: credential.id,
            idempotencyKey: resolveIdempotencyKey(null),
          );
      if (!ref.mounted || session != _session) return false;

      final revokedAt = DateTime.now().toUtc();
      final revokedRecord = credential.copyWith(revokedAt: revokedAt);
      _recentMutations[credential.id] = (
        seq: ++_mutationSeq,
        credential: revokedRecord,
        isCreate: false,
      );

      ref.read(hugoDataEventEmitterProvider).info(
            msg: 'vault credential revoked',
            outcome: 'cap_vault_fl_revoked',
            accountId: ref.read(activeAccountIdProvider),
          );

      final nextItems = List<Credential>.unmodifiable(
        state.items
            .map((item) => item.id == credential.id ? revokedRecord : item),
      );
      final visible = nextItems.any((item) => item.id == credential.id);

      state = state.copyWith(
        items: nextItems,
        selectedId: visible ? credential.id : state.selectedId,
        isRevoking: false,
        feedbackMessage: 'Credential "${credential.name}" revoked.',
      );
      return true;
    } catch (err) {
      if (!ref.mounted || session != _session) return false;
      final offline = isNetworkOfflineError(err);
      ref.read(hugoDataEventEmitterProvider).warn(
            msg: 'vault credential revoke failed',
            outcome: offline ? 'cap_vault_fl_offline' : 'cap_vault_fl_error',
            accountId: ref.read(activeAccountIdProvider),
          );
      state = state.copyWith(
        isRevoking: false,
        status: offline ? HugoScreenStatus.offline : state.status,
        actionError: _describeError(err, offline: offline),
      );
      return false;
    } finally {
      if (ref.mounted && session == _session && state.isRevoking) {
        state = state.copyWith(isRevoking: false);
      }
    }
  }

  Future<void> _fetchList(
    CredentialScope? scope, {
    required int generation,
  }) async {
    final mutationSeqAtStart = _mutationSeq;
    try {
      final list = await ref
          .read(credentialsDataSourceProvider)
          .listCredentials(scope: scope, includeRevoked: true);
      if (!ref.mounted || generation != _generation) return;

      ref
          .read(connectivityStatusProvider.notifier)
          .setStatus(ConnectivityStatus.online);

      final merged = List<Credential>.from(list.items);
      final newerMutations = _recentMutations.values
          .where((entry) => entry.seq > mutationSeqAtStart)
          .toList()
        ..sort((a, b) => a.seq.compareTo(b.seq));
      for (final entry in newerMutations) {
        final record = entry.credential;
        final matchesScope = scope == null || record.scope == scope;
        final idx = merged.indexWhere((item) => item.id == record.id);
        if (idx >= 0) {
          if (matchesScope) {
            merged[idx] = record;
          } else {
            merged.removeAt(idx);
          }
        } else if (entry.isCreate && matchesScope) {
          merged.insert(0, record);
        }
      }
      _recentMutations.removeWhere((_, entry) => entry.seq <= mutationSeqAtStart);

      final items = List<Credential>.unmodifiable(merged);
      final nextStatus =
          items.isEmpty ? HugoScreenStatus.empty : HugoScreenStatus.ready;
      final existingSelected = state.selectedId;
      final hasExistingSelected = existingSelected != null &&
          items.any((item) => item.id == existingSelected);
      final nextSelectedId = hasExistingSelected
          ? existingSelected
          : (items.isNotEmpty ? items.first.id : null);

      ref.read(hugoDataEventEmitterProvider).info(
            msg: 'vault credentials loaded',
            outcome: 'cap_vault_fl_loaded',
            accountId: ref.read(activeAccountIdProvider),
          );

      state = state.copyWith(
        status: nextStatus,
        items: items,
        selectedId: nextSelectedId,
        clearSelectedId: nextSelectedId == null,
        clearErrorMessage: true,
      );
    } catch (err) {
      if (!ref.mounted || generation != _generation) return;

      final offline = isNetworkOfflineError(err);
      final message = _describeError(err, offline: offline);

      ref.read(hugoDataEventEmitterProvider).warn(
            msg: 'vault credentials load failed',
            outcome: offline ? 'cap_vault_fl_offline' : 'cap_vault_fl_error',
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

  String _describeError(Object err, {required bool offline}) {
    if (offline) {
      return 'Offline — unable to reach credentials vault.';
    }
    if (err is HugoApiException) {
      if (err.statusCode == 403) {
        return 'Access denied (403): credential capability required.';
      }
      if (err.statusCode == 404) {
        return 'Credential not found (404).';
      }
      if (err.statusCode == 409) {
        return 'Version conflict (409): refresh before retrying.';
      }
      return err.message;
    }
    return 'Unable to reach credentials vault.';
  }
}

final credentialsControllerProvider =
    NotifierProvider<CredentialsController, CredentialsState>(
  CredentialsController.new,
);
