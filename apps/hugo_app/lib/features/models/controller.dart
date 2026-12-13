import 'dart:async';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:meta/meta.dart';

import '../../app/auth_state.dart';
import '../../app/screen_state.dart';
import '../../data/data.dart';
import '../../platform/build_info.dart';

/// Structured event name emitted by `FL-MODELS`.
const String kModelsLogEvent = 'fl.fl_models';

/// Local / bot-managed Google Gemini authentication mode (`SCREENS.md` S17).
enum GoogleEngineMode {
  googleVertex('google_vertex', 'Vertex AI (ADC / linked credentials)'),
  googleAiStudio('google_ai_studio', 'Google AI Studio (API key)');

  const GoogleEngineMode(this.wireValue, this.label);

  final String wireValue;
  final String label;
}

/// Supported inference / BYOK engine providers surfaced on `S17` (including
/// first-class xAI / Grok per `CR-008`).
enum EngineProviderId {
  anthropic('anthropic', 'Anthropic', 'Anthropic', 'ANTHROPIC_API_KEY'),
  openai('openai', 'OpenAI', 'OpenAI', 'OPENAI_API_KEY'),
  google('google', 'Google Gemini', 'Google', 'GEMINI_API_KEY'),
  xai('xai', 'xAI (Grok)', 'xAI', 'XAI_API_KEY'),
  compat('compat', 'OpenAI-compatible', 'Compat', 'OPENAI_COMPAT_API_KEY');

  const EngineProviderId(
    this.id,
    this.displayName,
    this.badge,
    this.envHint,
  );

  final String id;
  final String displayName;
  final String badge;
  final String envHint;
}

/// Read-only view model for the active account model policy banner (`CR-010`).
///
/// Overridable via [modelsPolicyBannerProvider] so `CAP-MDL-API`
/// (`getEffectiveModelPolicy`) plugs directly in once merged to `main`.
@immutable
class EffectiveModelPolicyBanner {
  const EffectiveModelPolicyBanner({
    this.lockMode = 'unrestricted',
    this.maxCostTier = 'unlimited',
    this.allowLocal = true,
    this.summary = 'Unrestricted — Cloud Auto, Profiles, and Local BYOK enabled',
  });

  final String lockMode;
  final String maxCostTier;
  final bool allowLocal;
  final String summary;

  bool get isAutoLockdown => lockMode == 'cloud_auto_only';

  String get badgeLabel {
    switch (lockMode) {
      case 'cloud_auto_only':
        return 'Auto Lockdown — Cloud Auto Only';
      case 'profile_locked':
        return 'Profile Locked';
      case 'curated':
        return 'Curated Catalog';
      case 'unrestricted':
      default:
        return 'Unrestricted';
    }
  }
}

final modelsPolicyBannerProvider = Provider<EffectiveModelPolicyBanner>(
  (ref) => const EffectiveModelPolicyBanner(),
);

/// Data-source contract backing `S17 Models and inference` (`/models`) strictly
/// with generated `hugo_api` types (`InferenceModel`, `ApiKey`, `ApiKeyCreated`,
/// `CreateApiKeyRequest`, `Credential`, `CreateCredentialRequest`).
abstract interface class ModelsDataSource {
  Future<List<InferenceModel>> listInferenceModels();
  Future<Map<String, Object?>?> getBalance();
  Future<List<ApiKey>> listApiKeys();
  Future<ApiKeyCreated> createApiKey(
    CreateApiKeyRequest request, {
    String? idempotencyKey,
  });
  Future<void> revokeApiKey(
    String keyId, {
    String? idempotencyKey,
  });
  Future<List<Credential>> listEngineCredentials();
  Future<Credential> saveEngineCredential(
    CreateCredentialRequest request, {
    String? idempotencyKey,
  });
}

class ApiModelsDataSource implements ModelsDataSource {
  ApiModelsDataSource(this._api);

  final HugoApi _api;

  @override
  Future<List<InferenceModel>> listInferenceModels() async {
    try {
      final resp = await _api.getInferenceApi().listInferenceModels();
      return List<InferenceModel>.unmodifiable(
        resp.data?.items ?? const <InferenceModel>[],
      );
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<Map<String, Object?>?> getBalance() async {
    try {
      final resp = await _api.getBillingApi().getBalance();
      return resp.data;
    } on DioException catch (err) {
      final apiErr = HugoApiException.fromDio(err);
      if (apiErr.statusCode == 403 || apiErr.statusCode == 404) {
        return null;
      }
      throw apiErr;
    }
  }

  @override
  Future<List<ApiKey>> listApiKeys() async {
    try {
      final resp = await _api.getApikeysApi().listApiKeys();
      return List<ApiKey>.unmodifiable(resp.data?.items ?? const <ApiKey>[]);
    } on DioException catch (err) {
      final apiErr = HugoApiException.fromDio(err);
      if (apiErr.statusCode == 403 || apiErr.statusCode == 404) {
        return const <ApiKey>[];
      }
      throw apiErr;
    }
  }

  @override
  Future<ApiKeyCreated> createApiKey(
    CreateApiKeyRequest request, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _api.getApikeysApi().createApiKey(
            createApiKeyRequest: request,
            idempotencyKey: resolveIdempotencyKey(idempotencyKey),
          );
      final created = resp.data;
      if (created == null) {
        throw const HugoApiException(message: 'Empty API key response');
      }
      return created;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<void> revokeApiKey(
    String keyId, {
    String? idempotencyKey,
  }) async {
    try {
      await _api.getApikeysApi().revokeApiKey(
            keyId: keyId,
            idempotencyKey: resolveIdempotencyKey(idempotencyKey),
          );
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<List<Credential>> listEngineCredentials() async {
    try {
      final resp = await _api
          .getCredentialsApi()
          .listCredentials(kind: CredentialKind.apiToken);
      return List<Credential>.unmodifiable(
        resp.data?.items ?? const <Credential>[],
      );
    } on DioException catch (err) {
      final apiErr = HugoApiException.fromDio(err);
      if (apiErr.statusCode == 403 || apiErr.statusCode == 404) {
        return const <Credential>[];
      }
      throw apiErr;
    }
  }

  @override
  Future<Credential> saveEngineCredential(
    CreateCredentialRequest request, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _api.getCredentialsApi().createCredential(
            createCredentialRequest: request,
            idempotencyKey: resolveIdempotencyKey(idempotencyKey),
          );
      final cred = resp.data;
      if (cred == null) {
        throw const HugoApiException(message: 'Empty credential response');
      }
      return cred;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }
}

final modelsDataSourceProvider = Provider<ModelsDataSource>(
  (ref) => ApiModelsDataSource(ref.watch(hugoApiProvider)),
);

/// Immutable view state for `S17 Models and inference` (`/models`).
@immutable
class ModelsState {
  const ModelsState({
    this.status = HugoScreenStatus.loading,
    this.models = const <InferenceModel>[],
    this.balance,
    this.apiKeys = const <ApiKey>[],
    this.selectedApiKeyId,
    this.connectedProviders = const <EngineProviderId>{},
    this.selectedProvider = EngineProviderId.xai,
    this.googleMode = GoogleEngineMode.googleVertex,
    this.lastCreatedApiKey,
    this.isSubmitting = false,
    this.errorMessage,
    this.errorStatusCode,
    this.bannerMessage,
  });

  final HugoScreenStatus status;
  final List<InferenceModel> models;
  final Map<String, Object?>? balance;
  final List<ApiKey> apiKeys;
  final String? selectedApiKeyId;
  final Set<EngineProviderId> connectedProviders;
  final EngineProviderId selectedProvider;
  final GoogleEngineMode googleMode;
  final ApiKeyCreated? lastCreatedApiKey;
  final bool isSubmitting;
  final String? errorMessage;
  final int? errorStatusCode;
  final String? bannerMessage;

  ApiKey? get selectedApiKey {
    if (apiKeys.isEmpty) return null;
    final id = selectedApiKeyId;
    if (id != null) {
      for (final k in apiKeys) {
        if (k.id == id) return k;
      }
    }
    for (final k in apiKeys) {
      if (k.revokedAt == null) return k;
    }
    return apiKeys.first;
  }

  String get formattedBalance {
    final map = balance;
    if (map == null || map.isEmpty) return 'Unavailable';
    final raw = map['balance_usd'] ??
        map['credit_usd'] ??
        map['available_usd'] ??
        map['balance'];
    if (raw is num) {
      return '\$${raw.toDouble().toStringAsFixed(2)} USD';
    }
    if (raw is String && raw.isNotEmpty) {
      return raw;
    }
    return '\$0.00 USD';
  }

  ModelsState copyWith({
    HugoScreenStatus? status,
    List<InferenceModel>? models,
    Map<String, Object?>? balance,
    bool clearBalance = false,
    List<ApiKey>? apiKeys,
    String? selectedApiKeyId,
    bool clearSelectedApiKeyId = false,
    Set<EngineProviderId>? connectedProviders,
    EngineProviderId? selectedProvider,
    GoogleEngineMode? googleMode,
    ApiKeyCreated? lastCreatedApiKey,
    bool clearLastCreatedApiKey = false,
    bool? isSubmitting,
    String? errorMessage,
    bool clearErrorMessage = false,
    int? errorStatusCode,
    bool clearErrorStatusCode = false,
    String? bannerMessage,
    bool clearBannerMessage = false,
  }) {
    return ModelsState(
      status: status ?? this.status,
      models: models ?? this.models,
      balance: clearBalance ? null : (balance ?? this.balance),
      apiKeys: apiKeys ?? this.apiKeys,
      selectedApiKeyId: clearSelectedApiKeyId
          ? null
          : (selectedApiKeyId ?? this.selectedApiKeyId),
      connectedProviders: connectedProviders ?? this.connectedProviders,
      selectedProvider: selectedProvider ?? this.selectedProvider,
      googleMode: googleMode ?? this.googleMode,
      lastCreatedApiKey: clearLastCreatedApiKey
          ? null
          : (lastCreatedApiKey ?? this.lastCreatedApiKey),
      isSubmitting: isSubmitting ?? this.isSubmitting,
      errorMessage:
          clearErrorMessage ? null : (errorMessage ?? this.errorMessage),
      errorStatusCode: clearErrorStatusCode
          ? null
          : (errorStatusCode ?? this.errorStatusCode),
      bannerMessage:
          clearBannerMessage ? null : (bannerMessage ?? this.bannerMessage),
    );
  }
}

/// Riverpod controller for `FL-MODELS` (`S17`, `/models`).
class ModelsController extends Notifier<ModelsState> {
  int _loadGeneration = 0;

  @override
  ModelsState build() {
    ref.listen<ConnectivityStatus>(
      connectivityStatusProvider,
      (ConnectivityStatus? prev, ConnectivityStatus next) {
        if (!ref.mounted) return;
        if (next == ConnectivityStatus.offline &&
            state.status == HugoScreenStatus.ready) {
          state = state.copyWith(status: HugoScreenStatus.offline);
        } else if (next == ConnectivityStatus.online &&
            state.status == HugoScreenStatus.offline) {
          state = state.copyWith(
            status: state.models.isEmpty && state.apiKeys.isEmpty
                ? HugoScreenStatus.empty
                : HugoScreenStatus.ready,
          );
        }
      },
    );

    Future<void>.microtask(load);
    return const ModelsState(status: HugoScreenStatus.loading);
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
            event: kModelsLogEvent,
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

  Future<void> load() async {
    final gen = ++_loadGeneration;
    final previousModels = state.models;

    if (previousModels.isEmpty) {
      state = state.copyWith(
        status: HugoScreenStatus.loading,
        clearErrorMessage: true,
        clearErrorStatusCode: true,
      );
    }

    if (ref.read(connectivityStatusProvider) == ConnectivityStatus.offline) {
      state = state.copyWith(status: HugoScreenStatus.offline);
      return;
    }

    final dataSource = ref.read(modelsDataSourceProvider);
    try {
      final results = await Future.wait<Object?>(<Future<Object?>>[
        dataSource.listInferenceModels(),
        dataSource.getBalance(),
        dataSource.listApiKeys(),
        dataSource.listEngineCredentials(),
      ]);
      if (!ref.mounted || gen != _loadGeneration) return;

      final models = results[0]! as List<InferenceModel>;
      final balance = results[1] as Map<String, Object?>?;
      final apiKeys = results[2]! as List<ApiKey>;
      final creds = results[3]! as List<Credential>;

      final connected = <EngineProviderId>{...state.connectedProviders};
      for (final cred in creds) {
        if (cred.revokedAt != null) continue;
        final lower = cred.name.toLowerCase();
        for (final provider in EngineProviderId.values) {
          if (lower.contains(provider.id) ||
              lower.contains(provider.envHint.toLowerCase())) {
            connected.add(provider);
          }
        }
      }

      final isEmpty = models.isEmpty && apiKeys.isEmpty && connected.isEmpty;
      final selectedKeyId = _resolveSelectedKeyId(apiKeys, state.selectedApiKeyId);

      state = state.copyWith(
        status: isEmpty ? HugoScreenStatus.empty : HugoScreenStatus.ready,
        models: models,
        balance: balance,
        apiKeys: apiKeys,
        selectedApiKeyId: selectedKeyId,
        clearSelectedApiKeyId: selectedKeyId == null,
        connectedProviders: Set<EngineProviderId>.unmodifiable(connected),
        clearErrorMessage: true,
        clearErrorStatusCode: true,
      );
      _emitLog(
        level: 'info',
        msg: 'models catalog loaded',
        outcome: isEmpty ? 'models_empty' : 'models_ready',
      );
    } on HugoApiException catch (err) {
      if (!ref.mounted || gen != _loadGeneration) return;
      if (err.isOffline) {
        ref
            .read(connectivityStatusProvider.notifier)
            .setStatus(ConnectivityStatus.offline);
        state = state.copyWith(
          status: HugoScreenStatus.offline,
          errorMessage: err.message,
        );
        _emitLog(
          level: 'warn',
          msg: 'models offline fallback',
          outcome: 'models_offline',
        );
        return;
      }

      final message = err.statusCode == 403
          ? 'Access denied (403) — you do not have permission to view models and inference.'
          : err.message;
      state = state.copyWith(
        status: HugoScreenStatus.error,
        errorMessage: message,
        errorStatusCode: err.statusCode,
      );
      _emitLog(
        level: 'warn',
        msg: 'models load failed',
        outcome: 'models_error_${err.statusCode ?? 'unknown'}',
      );
    } catch (_) {
      if (!ref.mounted || gen != _loadGeneration) return;
      state = state.copyWith(
        status: HugoScreenStatus.error,
        errorMessage: 'Unable to load models and inference catalog.',
      );
    }
  }

  void selectProvider(EngineProviderId provider) {
    state = state.copyWith(
      selectedProvider: provider,
      clearBannerMessage: true,
    );
  }

  void selectApiKey(String keyId) {
    state = state.copyWith(selectedApiKeyId: keyId);
  }

  void toggleGoogleEngineMode() {
    final next = state.googleMode == GoogleEngineMode.googleVertex
        ? GoogleEngineMode.googleAiStudio
        : GoogleEngineMode.googleVertex;
    state = state.copyWith(
      googleMode: next,
      bannerMessage: 'Google Gemini mode switched to ${next.wireValue}.',
    );
    _emitLog(
      level: 'info',
      msg: 'google gemini engine mode switched',
      outcome: 'engine_google_mode_${next.wireValue}',
    );
  }

  Future<bool> addEngineKey({
    required EngineProviderId provider,
    required String apiKeyValue,
    required bool canAdminCredentials,
  }) async {
    if (state.isSubmitting) return false;
    final trimmed = apiKeyValue.trim();
    if (trimmed.isEmpty) {
      state = state.copyWith(
        bannerMessage: 'Enter a ${provider.envHint} value to connect ${provider.displayName}.',
      );
      return false;
    }

    state = state.copyWith(isSubmitting: true, clearBannerMessage: true);
    try {
      await ref.read(modelsDataSourceProvider).saveEngineCredential(
            CreateCredentialRequest(
              name: 'engine:${provider.id}',
              scope: canAdminCredentials
                  ? CredentialScope.account
                  : CredentialScope.user,
              kind: CredentialKind.apiToken,
              payload: <String, String>{provider.envHint: trimmed},
            ),
          );
      if (!ref.mounted) return false;
      final nextConnected = <EngineProviderId>{
        ...state.connectedProviders,
        provider,
      };
      state = state.copyWith(
        isSubmitting: false,
        status: HugoScreenStatus.ready,
        connectedProviders: Set<EngineProviderId>.unmodifiable(nextConnected),
        bannerMessage: '${provider.displayName} engine connected.',
      );
      // Never log the key value.
      _emitLog(
        level: 'info',
        msg: 'provider engine connected',
        outcome: 'engine_connected_${provider.id}',
      );
      return true;
    } on HugoApiException catch (err) {
      if (!ref.mounted) return false;
      state = state.copyWith(
        isSubmitting: false,
        status: err.isOffline ? HugoScreenStatus.offline : state.status,
        bannerMessage: err.statusCode == 403
            ? 'Permission denied (403) while connecting engine.'
            : err.message,
      );
      return false;
    }
  }

  Future<bool> createApiKey({
    required String name,
    List<String> scopes = const <String>['inference:use'],
  }) async {
    if (state.isSubmitting) return false;
    final label = name.trim().isEmpty ? 'Workspace API key' : name.trim();

    state = state.copyWith(
      isSubmitting: true,
      clearLastCreatedApiKey: true,
      clearBannerMessage: true,
    );
    try {
      final created = await ref.read(modelsDataSourceProvider).createApiKey(
            CreateApiKeyRequest(name: label, scopes: scopes),
          );
      if (!ref.mounted) return false;

      final listedEntry = ApiKey(
        id: created.id,
        name: created.name,
        scopes: created.scopes,
        lastUsedAt: created.lastUsedAt,
        revokedAt: created.revokedAt,
        createdAt: created.createdAt,
      );
      final nextKeys = <ApiKey>[
        listedEntry,
        ...state.apiKeys.where((ApiKey k) => k.id != listedEntry.id),
      ];

      state = state.copyWith(
        isSubmitting: false,
        status: HugoScreenStatus.ready,
        apiKeys: nextKeys,
        selectedApiKeyId: listedEntry.id,
        lastCreatedApiKey: created,
        bannerMessage:
            'API key created — copy it now; it will not be shown again.',
      );
      // Never log the plaintext API key secret.
      _emitLog(
        level: 'info',
        msg: 'api key created',
        outcome: 'apikey_created',
      );
      return true;
    } on HugoApiException catch (err) {
      if (!ref.mounted) return false;
      state = state.copyWith(
        isSubmitting: false,
        status: err.isOffline ? HugoScreenStatus.offline : state.status,
        bannerMessage: err.statusCode == 403
            ? 'Permission denied (403) while creating API key.'
            : err.message,
      );
      return false;
    }
  }

  void dismissCreatedApiKey() {
    state = state.copyWith(clearLastCreatedApiKey: true);
  }

  Future<void> revokeApiKey(String keyId) async {
    if (state.isSubmitting) return;
    state = state.copyWith(isSubmitting: true, clearBannerMessage: true);
    try {
      await ref.read(modelsDataSourceProvider).revokeApiKey(keyId);
      if (!ref.mounted) return;
      final now = DateTime.now().toUtc();
      final updatedKeys = state.apiKeys
          .map(
            (ApiKey k) => k.id == keyId ? k.copyWith(revokedAt: now) : k,
          )
          .toList(growable: false);
      state = state.copyWith(
        isSubmitting: false,
        apiKeys: updatedKeys,
        bannerMessage: 'API key revoked.',
      );
      _emitLog(
        level: 'info',
        msg: 'api key revoked',
        outcome: 'apikey_revoked',
      );
    } on HugoApiException catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        isSubmitting: false,
        status: err.isOffline ? HugoScreenStatus.offline : state.status,
        bannerMessage: err.statusCode == 403
            ? 'Permission denied (403) while revoking API key.'
            : err.message,
      );
    }
  }

  static String? _resolveSelectedKeyId(List<ApiKey> keys, String? current) {
    if (keys.isEmpty) return null;
    if (current != null && keys.any((ApiKey k) => k.id == current)) {
      return current;
    }
    for (final k in keys) {
      if (k.revokedAt == null) return k.id;
    }
    return keys.first.id;
  }
}

final modelsControllerProvider =
    NotifierProvider<ModelsController, ModelsState>(
  ModelsController.new,
);
