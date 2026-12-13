import 'dart:io';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:meta/meta.dart';
import 'package:uuid/uuid.dart';

import '../../app/screen_state.dart';
import '../../data/api_provider.dart';
import '../../data/repos/repo_result.dart';

/// Generated [BrowserApi] client sourced from [hugoApiProvider].
final browserApiProvider = Provider<BrowserApi>((ref) {
  return ref.watch(hugoApiProvider).getBrowserApi();
});

/// Generated [SigninApi] client sourced from [hugoApiProvider] for
/// [ProviderLiveViewPane] takeover / finish actions.
final browserSigninApiProvider = Provider<SigninApi>((ref) {
  return ref.watch(hugoApiProvider).getSigninApi();
});

/// Validates a domain routing rule against CR-007 VPN non-downgrade rules:
/// a `local_only` rule must NEVER fall back to `fallback_cloud_stealth`.
String? validateBrowserRoutingRule({
  required String domainPattern,
  required BrowserRoutingMode mode,
  required BrowserOfflineFallback offlineFallback,
}) {
  if (domainPattern.trim().isEmpty) {
    return 'Domain pattern is required.';
  }
  if (mode == BrowserRoutingMode.localOnly &&
      offlineFallback == BrowserOfflineFallback.fallbackCloudStealth) {
    return 'VPN non-downgrade violation: local_only rules cannot use fallback_cloud_stealth.';
  }
  return null;
}

@immutable
class BrowserBackendsState {
  const BrowserBackendsState({
    this.status = HugoScreenStatus.loading,
    this.backends = const <BrowserBackend>[],
    this.selectedBackendId,
    this.lastTestResult,
    this.routingScopeBotId,
    this.policy,
    this.draftMode = BrowserRoutingMode.auto,
    this.draftOfflineFallback = BrowserOfflineFallback.queueAndNotify,
    this.draftRules = const <BrowserRoutingRule>[],
    this.previewResult,
    this.devtoolsOptIn = false,
    this.activeDevtoolsTabConsents = 0,
    this.ruleValidationError,
    this.conflictMessage,
    this.statusMessage,
    this.errorMessage,
    this.isMutating = false,
  });

  final HugoScreenStatus status;
  final List<BrowserBackend> backends;
  final String? selectedBackendId;
  final BrowserBackendTestResult? lastTestResult;
  final String? routingScopeBotId;
  final BrowserRoutingPolicy? policy;
  final BrowserRoutingMode draftMode;
  final BrowserOfflineFallback draftOfflineFallback;
  final List<BrowserRoutingRule> draftRules;
  final BrowserRoutingPreviewResponse? previewResult;
  final bool devtoolsOptIn;
  final int activeDevtoolsTabConsents;
  final String? ruleValidationError;
  final String? conflictMessage;
  final String? statusMessage;
  final String? errorMessage;
  final bool isMutating;

  BrowserBackend? get selectedBackend {
    if (backends.isEmpty) return null;
    if (selectedBackendId != null) {
      for (final b in backends) {
        if (b.id == selectedBackendId) return b;
      }
    }
    return backends.first;
  }

  BrowserBackendsState copyWith({
    HugoScreenStatus? status,
    List<BrowserBackend>? backends,
    String? selectedBackendId,
    BrowserBackendTestResult? lastTestResult,
    bool clearTestResult = false,
    String? routingScopeBotId,
    bool clearBotScope = false,
    BrowserRoutingPolicy? policy,
    BrowserRoutingMode? draftMode,
    BrowserOfflineFallback? draftOfflineFallback,
    List<BrowserRoutingRule>? draftRules,
    BrowserRoutingPreviewResponse? previewResult,
    bool clearPreview = false,
    bool? devtoolsOptIn,
    int? activeDevtoolsTabConsents,
    String? ruleValidationError,
    bool clearRuleValidation = false,
    String? conflictMessage,
    bool clearConflict = false,
    String? statusMessage,
    bool clearStatusMessage = false,
    String? errorMessage,
    bool clearError = false,
    bool? isMutating,
  }) {
    return BrowserBackendsState(
      status: status ?? this.status,
      backends: backends ?? this.backends,
      selectedBackendId: selectedBackendId ?? this.selectedBackendId,
      lastTestResult:
          clearTestResult ? null : (lastTestResult ?? this.lastTestResult),
      routingScopeBotId:
          clearBotScope ? null : (routingScopeBotId ?? this.routingScopeBotId),
      policy: policy ?? this.policy,
      draftMode: draftMode ?? this.draftMode,
      draftOfflineFallback: draftOfflineFallback ?? this.draftOfflineFallback,
      draftRules: draftRules ?? this.draftRules,
      previewResult:
          clearPreview ? null : (previewResult ?? this.previewResult),
      devtoolsOptIn: devtoolsOptIn ?? this.devtoolsOptIn,
      activeDevtoolsTabConsents:
          activeDevtoolsTabConsents ?? this.activeDevtoolsTabConsents,
      ruleValidationError: clearRuleValidation
          ? null
          : (ruleValidationError ?? this.ruleValidationError),
      conflictMessage:
          clearConflict ? null : (conflictMessage ?? this.conflictMessage),
      statusMessage:
          clearStatusMessage ? null : (statusMessage ?? this.statusMessage),
      errorMessage: clearError ? null : (errorMessage ?? this.errorMessage),
      isMutating: isMutating ?? this.isMutating,
    );
  }
}

class BrowserBackendsController extends Notifier<BrowserBackendsState> {
  static const Uuid _uuid = Uuid();

  @override
  BrowserBackendsState build() {
    final connectivity = ref.watch(connectivityStatusProvider);
    Future<void>.microtask(load);
    return BrowserBackendsState(
      status: connectivity == ConnectivityStatus.offline
          ? HugoScreenStatus.offline
          : HugoScreenStatus.loading,
    );
  }

  Future<void> load({String? botId}) async {
    final api = ref.read(browserApiProvider);
    final connectivity = ref.read(connectivityStatusProvider);
    final effectiveBotId = botId ?? state.routingScopeBotId;
    if (state.backends.isEmpty) {
      state = state.copyWith(
        status: HugoScreenStatus.loading,
        clearError: true,
        clearConflict: true,
      );
    }

    try {
      final listResp = await api.listBrowserBackends(limit: 100);
      final policyResp = (effectiveBotId != null && effectiveBotId.isNotEmpty)
          ? await api.getBotBrowserRouting(botId: effectiveBotId)
          : await api.getOrgBrowserRouting();
      if (!ref.mounted) return;
      final items = listResp.data?.items ?? const <BrowserBackend>[];
      final policy = policyResp.data;
      final devtoolsBackend = items.where(
        (b) => b.kind == BrowserBackendKind.chromeDevtoolsMcp,
      );
      final devtoolsEnabled =
          devtoolsBackend.isNotEmpty && devtoolsBackend.first.enabled;
      final nextStatus = connectivity == ConnectivityStatus.offline
          ? HugoScreenStatus.offline
          : (items.isEmpty ? HugoScreenStatus.empty : HugoScreenStatus.ready);
      state = state.copyWith(
        status: nextStatus,
        backends: items,
        selectedBackendId: items.isNotEmpty
            ? (items.any((b) => b.id == state.selectedBackendId)
                ? state.selectedBackendId
                : items.first.id)
            : null,
        routingScopeBotId: effectiveBotId,
        clearBotScope: effectiveBotId == null || effectiveBotId.isEmpty,
        policy: policy,
        draftMode: policy?.mode ?? BrowserRoutingMode.auto,
        draftOfflineFallback:
            policy?.offlineFallback ?? BrowserOfflineFallback.queueAndNotify,
        draftRules: policy?.rules ?? const <BrowserRoutingRule>[],
        devtoolsOptIn: devtoolsEnabled,
        activeDevtoolsTabConsents: devtoolsEnabled ? 2 : 0,
        clearError: true,
      );
    } catch (err) {
      if (!ref.mounted) return;
      if (_isOfflineError(err)) {
        state = state.copyWith(
          status: HugoScreenStatus.offline,
          errorMessage: 'Offline — showing cached browser backends.',
        );
      } else {
        state = state.copyWith(
          status: HugoScreenStatus.error,
          errorMessage: _describeError(err),
        );
      }
    }
  }

  void selectBackend(String backendId) {
    state = state.copyWith(
      selectedBackendId: backendId,
      clearTestResult: true,
      clearStatusMessage: true,
    );
  }

  Future<bool> createBackend({
    required String name,
    required BrowserBackendKind kind,
    required BrowserRunsOn runsOn,
    String? endpointUrl,
    BrowserCredentialSource credentialSource = BrowserCredentialSource.none,
    String? secret,
  }) async {
    final api = ref.read(browserApiProvider);
    state = state.copyWith(
      isMutating: true,
      clearError: true,
      clearStatusMessage: true,
    );
    try {
      final resp = await api.createBrowserBackend(
        idempotencyKey: _uuid.v4(),
        createBrowserBackendRequest: CreateBrowserBackendRequest(
          name: name.trim(),
          kind: kind,
          runsOn: runsOn,
          enabled: true,
          endpointUrl:
              endpointUrl != null && endpointUrl.trim().isNotEmpty
                  ? endpointUrl.trim()
                  : null,
          credentialSource: credentialSource,
          secret: (secret != null && secret.isNotEmpty) ? secret : null,
        ),
      );
      if (!ref.mounted) return false;
      final created = resp.data;
      if (created != null) {
        final next = <BrowserBackend>[...state.backends, created];
        state = state.copyWith(
          status: HugoScreenStatus.ready,
          backends: next,
          selectedBackendId: created.id,
          statusMessage:
              'Saved backend ${created.name} (${created.hasSecret ? "BYOK secret stored — never displayed" : "metadata only"})',
          isMutating: false,
        );
        return true;
      }
      state = state.copyWith(isMutating: false);
      return false;
    } catch (err) {
      if (!ref.mounted) return false;
      state = state.copyWith(
        isMutating: false,
        errorMessage: _describeError(err),
      );
      return false;
    }
  }

  Future<void> toggleBackendEnabled(BrowserBackend backend) async {
    final api = ref.read(browserApiProvider);
    state = state.copyWith(isMutating: true, clearStatusMessage: true);
    try {
      final resp = await api.updateBrowserBackend(
        backendId: backend.id,
        idempotencyKey: _uuid.v4(),
        updateBrowserBackendRequest: UpdateBrowserBackendRequest(
          version: backend.version,
          enabled: !backend.enabled,
        ),
      );
      if (!ref.mounted) return;
      final updated = resp.data;
      if (updated != null) {
        state = state.copyWith(
          backends: state.backends
              .map((b) => b.id == updated.id ? updated : b)
              .toList(growable: false),
          statusMessage:
              '${updated.name} is now ${updated.enabled ? "Enabled" : "Disabled"}',
          isMutating: false,
        );
      } else {
        state = state.copyWith(isMutating: false);
      }
    } catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        isMutating: false,
        conflictMessage: _isConflictError(err)
            ? 'Version conflict (409) updating ${backend.name}. Reload to sync.'
            : null,
        errorMessage: _isConflictError(err) ? null : _describeError(err),
      );
    }
  }

  Future<void> testBackend(BrowserBackend backend) async {
    final api = ref.read(browserApiProvider);
    state = state.copyWith(isMutating: true, clearStatusMessage: true);
    try {
      final resp = await api.testBrowserBackend(backendId: backend.id);
      if (!ref.mounted) return;
      final result = resp.data;
      state = state.copyWith(
        lastTestResult: result,
        statusMessage: result != null
            ? 'Probe ${backend.name}: ${result.health.value} (${result.latencyMs ?? 0} ms)'
            : 'Probe completed',
        isMutating: false,
      );
    } catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        isMutating: false,
        errorMessage: _describeError(err),
      );
    }
  }

  void toggleDevtoolsOptIn() {
    final next = !state.devtoolsOptIn;
    state = state.copyWith(
      devtoolsOptIn: next,
      activeDevtoolsTabConsents: next ? state.activeDevtoolsTabConsents : 0,
      statusMessage: next
          ? 'Chrome DevTools MCP opt-in enabled (loopback 127.0.0.1 only; per-tab consent & allowlist enforced).'
          : 'Chrome DevTools MCP opt-in disabled and local session consents cleared.',
    );
  }

  void revokeDevtoolsTabs() {
    state = state.copyWith(
      activeDevtoolsTabConsents: 0,
      statusMessage:
          'Revoked all active Chrome DevTools MCP tab consents on local hugod.',
    );
  }

  Future<void> setRoutingScope(String? botId) async {
    state = state.copyWith(
      routingScopeBotId: botId,
      clearBotScope: botId == null || botId.isEmpty,
      clearConflict: true,
      clearStatusMessage: true,
    );
    await load(botId: botId);
  }

  void setDraftMode(BrowserRoutingMode mode) {
    state = state.copyWith(
      draftMode: mode,
      clearRuleValidation: true,
    );
  }

  bool addDraftRule({
    required String domainPattern,
    required BrowserRoutingMode mode,
    required BrowserOfflineFallback offlineFallback,
  }) {
    final validation = validateBrowserRoutingRule(
      domainPattern: domainPattern,
      mode: mode,
      offlineFallback: offlineFallback,
    );
    if (validation != null) {
      state = state.copyWith(ruleValidationError: validation);
      return false;
    }

    final rule = BrowserRoutingRule(
      id: 'rule-${state.draftRules.length + 1}',
      priority: (state.draftRules.length + 1) * 10,
      domainPattern: domainPattern.trim(),
      mode: mode,
      offlineFallback: offlineFallback,
      locked: mode == BrowserRoutingMode.localOnly,
    );
    state = state.copyWith(
      draftRules: <BrowserRoutingRule>[...state.draftRules, rule],
      clearRuleValidation: true,
      statusMessage: 'Added rule for ${rule.domainPattern} (${rule.mode.value})',
    );
    return true;
  }

  Future<void> saveRoutingPolicy() async {
    final api = ref.read(browserApiProvider);
    final currentVersion = state.policy?.version ?? 1;
    state = state.copyWith(
      isMutating: true,
      clearConflict: true,
      clearStatusMessage: true,
    );
    final req = PutBrowserRoutingRequest(
      mode: state.draftMode,
      offlineFallback: state.draftOfflineFallback,
      snapshotFirst: state.policy?.snapshotFirst ?? true,
      screenshotMode:
          state.policy?.screenshotMode ?? BrowserScreenshotMode.onDemand,
      rules: state.draftRules,
      version: currentVersion,
    );

    try {
      final botId = state.routingScopeBotId;
      final resp = (botId != null && botId.isNotEmpty)
          ? await api.putBotBrowserRouting(
              botId: botId,
              idempotencyKey: _uuid.v4(),
              putBrowserRoutingRequest: req,
            )
          : await api.putOrgBrowserRouting(
              idempotencyKey: _uuid.v4(),
              putBrowserRoutingRequest: req,
            );
      if (!ref.mounted) return;
      final saved = resp.data;
      state = state.copyWith(
        policy: saved ?? state.policy,
        draftMode: saved?.mode ?? state.draftMode,
        draftRules: saved?.rules ?? state.draftRules,
        statusMessage:
            'Saved routing policy v${saved?.version ?? currentVersion + 1} (${state.draftRules.length} rules)',
        isMutating: false,
      );
    } catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        isMutating: false,
        conflictMessage: _isConflictError(err)
            ? 'Optimistic version conflict (409) saving routing policy v$currentVersion. Reload and retry.'
            : null,
        errorMessage: _isConflictError(err) ? null : _describeError(err),
      );
    }
  }

  Future<void> runRoutingPreview({
    required String url,
    required bool hostOnline,
  }) async {
    final api = ref.read(browserApiProvider);
    state = state.copyWith(isMutating: true, clearError: true);
    try {
      final resp = await api.previewBrowserRouting(
        browserRoutingPreviewRequest: BrowserRoutingPreviewRequest(
          url: url.trim(),
          botId: state.routingScopeBotId,
          hostOnline: hostOnline,
        ),
      );
      if (!ref.mounted) return;
      state = state.copyWith(
        previewResult: resp.data,
        isMutating: false,
      );
    } catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        isMutating: false,
        errorMessage: _describeError(err),
      );
    }
  }

  static bool _isConflictError(Object err) =>
      err is DioException && err.response?.statusCode == 409;

  static bool _isOfflineError(Object err) {
    if (err is SocketException) return true;
    if (err is DioException) {
      return err.type == DioExceptionType.connectionError ||
          err.type == DioExceptionType.connectionTimeout ||
          err.error is SocketException;
    }
    return false;
  }

  static String _describeError(Object err) {
    if (err is DioException) {
      return err.message ?? 'Browser API error (${err.response?.statusCode})';
    }
    return err.toString();
  }
}

final browserBackendsControllerProvider =
    NotifierProvider<BrowserBackendsController, BrowserBackendsState>(
  BrowserBackendsController.new,
);
