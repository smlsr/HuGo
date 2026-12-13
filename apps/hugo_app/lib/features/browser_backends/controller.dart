import 'dart:io';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:meta/meta.dart';
import 'package:uuid/uuid.dart';

import '../../app/auth_state.dart';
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

final RegExp _privateIpv4Pattern = RegExp(
  r'^(?:10\.|127\.|192\.168\.|169\.254\.|172\.(?:1[6-9]|2\d|3[01])\.)',
);

bool _isPrivateOrLocalDomainPattern(String pattern) {
  var host = pattern.trim().toLowerCase();
  if (host.startsWith('*.')) host = host.substring(2);
  if (host.contains('/')) host = host.split('/').first;
  if (host.contains(':')) host = host.split(':').first;
  if (host == 'localhost' || host == '::1') return true;
  if (host.endsWith('.local') ||
      host.endsWith('.internal') ||
      host.endsWith('.corp') ||
      host.endsWith('.lan') ||
      host.endsWith('.intranet')) {
    return true;
  }
  return _privateIpv4Pattern.hasMatch(host);
}

/// Validates a domain routing rule against CR-007 VPN non-downgrade rules:
/// neither a `local_only` rule nor a private/`.local` domain pattern may use
/// `fallback_cloud_stealth`.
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
  if (offlineFallback == BrowserOfflineFallback.fallbackCloudStealth &&
      _isPrivateOrLocalDomainPattern(domainPattern)) {
    return 'VPN non-downgrade violation: private or .local domain patterns cannot use fallback_cloud_stealth.';
  }
  return null;
}

/// Validates a policy-level mode + offline_fallback pair against CR-007 VPN
/// non-downgrade constraints.
String? validateBrowserRoutingPolicyMode({
  required BrowserRoutingMode mode,
  required BrowserOfflineFallback offlineFallback,
}) {
  if (mode == BrowserRoutingMode.localOnly &&
      offlineFallback == BrowserOfflineFallback.fallbackCloudStealth) {
    return 'VPN non-downgrade violation: local_only policy cannot use fallback_cloud_stealth.';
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
    this.inheritedOrgRules = const <BrowserRoutingRule>[],
    this.draftMode = BrowserRoutingMode.auto,
    this.draftOfflineFallback = BrowserOfflineFallback.queueAndNotify,
    this.draftRules = const <BrowserRoutingRule>[],
    this.previewResult,
    this.devtoolsOrgEnabled = false,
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
  final List<BrowserRoutingRule> inheritedOrgRules;
  final BrowserRoutingMode draftMode;
  final BrowserOfflineFallback draftOfflineFallback;
  final List<BrowserRoutingRule> draftRules;
  final BrowserRoutingPreviewResponse? previewResult;
  final bool devtoolsOrgEnabled;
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

  BrowserBackend? get devtoolsBackend {
    for (final b in backends) {
      if (b.kind == BrowserBackendKind.chromeDevtoolsMcp) return b;
    }
    return null;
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
    List<BrowserRoutingRule>? inheritedOrgRules,
    BrowserRoutingMode? draftMode,
    BrowserOfflineFallback? draftOfflineFallback,
    List<BrowserRoutingRule>? draftRules,
    BrowserRoutingPreviewResponse? previewResult,
    bool clearPreview = false,
    bool? devtoolsOrgEnabled,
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
      inheritedOrgRules: inheritedOrgRules ?? this.inheritedOrgRules,
      draftMode: draftMode ?? this.draftMode,
      draftOfflineFallback: draftOfflineFallback ?? this.draftOfflineFallback,
      draftRules: draftRules ?? this.draftRules,
      previewResult:
          clearPreview ? null : (previewResult ?? this.previewResult),
      devtoolsOrgEnabled: devtoolsOrgEnabled ?? this.devtoolsOrgEnabled,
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
  int _generation = 0;

  @override
  BrowserBackendsState build() {
    final activeAccountId = ref.watch(activeAccountIdProvider);
    final auth = ref.watch(authStateProvider);
    final buildGen = ++_generation;

    ref.listen<ConnectivityStatus>(connectivityStatusProvider, (prev, next) {
      if (!ref.mounted || _generation != buildGen) return;
      if (next == ConnectivityStatus.offline) {
        state = state.copyWith(status: HugoScreenStatus.offline);
      } else if (prev == ConnectivityStatus.offline &&
          next == ConnectivityStatus.online) {
        Future<void>.microtask(load);
      }
    });

    final initialOffline =
        ref.read(connectivityStatusProvider) == ConnectivityStatus.offline;
    if (auth.isSignedIn || activeAccountId.isEmpty) {
      Future<void>.microtask(load);
    }
    return BrowserBackendsState(
      status:
          initialOffline ? HugoScreenStatus.offline : HugoScreenStatus.loading,
    );
  }

  Future<void> load({String? botId, bool explicitScope = false}) async {
    final gen = _generation;
    final api = ref.read(browserApiProvider);
    final connectivity = ref.read(connectivityStatusProvider);
    final effectiveBotId =
        explicitScope ? botId : (botId ?? state.routingScopeBotId);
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
      if (!ref.mounted || _generation != gen) return;
      final items = listResp.data?.items ?? const <BrowserBackend>[];
      final policy = policyResp.data;
      BrowserBackend? devtoolsBackend;
      for (final b in items) {
        if (b.kind == BrowserBackendKind.chromeDevtoolsMcp) {
          devtoolsBackend = b;
          break;
        }
      }
      final devtoolsEnabled =
          devtoolsBackend != null && devtoolsBackend.enabled;
      final loadedMode = policy?.mode ?? BrowserRoutingMode.auto;
      var loadedFallback =
          policy?.offlineFallback ?? BrowserOfflineFallback.queueAndNotify;
      if (loadedMode == BrowserRoutingMode.localOnly &&
          loadedFallback == BrowserOfflineFallback.fallbackCloudStealth) {
        loadedFallback = BrowserOfflineFallback.failHostOffline;
      }
      final isBotScope =
          effectiveBotId != null && effectiveBotId.isNotEmpty;
      final bool isBotInheritingOrg =
          isBotScope && policy?.inheritsOrgDefault == true;
      final rawRules = policy?.rules ?? const <BrowserRoutingRule>[];
      final inheritedRules = isBotInheritingOrg
          ? rawRules
          : (isBotScope
              ? rawRules.where((r) => r.locked == true).toList(growable: false)
              : const <BrowserRoutingRule>[]);
      // Keep inherited org rules (or any locked org rules returned on bot scope)
      // read-only so PUT /bots/{id}/browser/routing never echoes org rule IDs
      // or locked: true (which the backend rejects with 422).
      final editableRules = isBotInheritingOrg
          ? const <BrowserRoutingRule>[]
          : (isBotScope
              ? rawRules.where((r) => r.locked != true).toList(growable: false)
              : rawRules);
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
        inheritedOrgRules: inheritedRules,
        draftMode: loadedMode,
        draftOfflineFallback: loadedFallback,
        draftRules: editableRules,
        devtoolsOrgEnabled: devtoolsEnabled,
        clearError: true,
      );
    } catch (err) {
      if (!ref.mounted || _generation != gen) return;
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
      clearError: true,
    );
  }

  Future<bool> createBackend({
    required String name,
    required BrowserBackendKind kind,
    required BrowserRunsOn runsOn,
    String? endpointUrl,
    BrowserCredentialSource credentialSource = BrowserCredentialSource.none,
    String? secretRef,
    String? secret,
  }) async {
    final gen = _generation;
    final api = ref.read(browserApiProvider);
    state = state.copyWith(
      isMutating: true,
      clearError: true,
      clearStatusMessage: true,
    );
    try {
      final hasSecret = secret != null && secret.isNotEmpty;
      final trimmedSecretRef = secretRef?.trim();
      final effectiveCredSource = hasSecret
          ? BrowserCredentialSource.byok
          : credentialSource;
      final resp = await api.createBrowserBackend(
        idempotencyKey: _uuid.v4(),
        createBrowserBackendRequest: CreateBrowserBackendRequest(
          name: name.trim(),
          kind: kind,
          runsOn: runsOn,
          enabled: true,
          endpointUrl: endpointUrl != null && endpointUrl.trim().isNotEmpty
              ? endpointUrl.trim()
              : null,
          credentialSource: effectiveCredSource,
          secretRef: effectiveCredSource == BrowserCredentialSource.vaultRef &&
                  trimmedSecretRef != null &&
                  trimmedSecretRef.isNotEmpty
              ? trimmedSecretRef
              : null,
          secret: hasSecret ? secret : null,
        ),
      );
      if (!ref.mounted || _generation != gen) return false;
      final created = resp.data;
      if (created != null) {
        final next = <BrowserBackend>[...state.backends, created];
        state = state.copyWith(
          status: HugoScreenStatus.ready,
          backends: next,
          selectedBackendId: created.id,
          devtoolsOrgEnabled:
              created.kind == BrowserBackendKind.chromeDevtoolsMcp
                  ? created.enabled
                  : state.devtoolsOrgEnabled,
          statusMessage:
              'Saved backend ${created.name} (${created.hasSecret ? "BYOK secret stored — never displayed" : "metadata only"})',
          isMutating: false,
        );
        return true;
      }
      state = state.copyWith(isMutating: false);
      return false;
    } catch (err) {
      if (!ref.mounted || _generation != gen) return false;
      state = state.copyWith(
        isMutating: false,
        errorMessage: _describeError(err),
      );
      return false;
    }
  }

  Future<void> toggleBackendEnabled(BrowserBackend backend) async {
    final gen = _generation;
    final api = ref.read(browserApiProvider);
    state = state.copyWith(
      isMutating: true,
      clearStatusMessage: true,
      clearError: true,
    );
    try {
      final resp = await api.updateBrowserBackend(
        backendId: backend.id,
        idempotencyKey: _uuid.v4(),
        updateBrowserBackendRequest: UpdateBrowserBackendRequest(
          version: backend.version,
          enabled: !backend.enabled,
        ),
      );
      if (!ref.mounted || _generation != gen) return;
      final updated = resp.data;
      if (updated != null) {
        final isDevtools =
            updated.kind == BrowserBackendKind.chromeDevtoolsMcp;
        state = state.copyWith(
          backends: state.backends
              .map((b) => b.id == updated.id ? updated : b)
              .toList(growable: false),
          devtoolsOrgEnabled:
              isDevtools ? updated.enabled : state.devtoolsOrgEnabled,
          statusMessage:
              '${updated.name} is now ${updated.enabled ? "Enabled" : "Disabled"}',
          isMutating: false,
        );
      } else {
        state = state.copyWith(isMutating: false);
      }
    } catch (err) {
      if (!ref.mounted || _generation != gen) return;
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
    final gen = _generation;
    final api = ref.read(browserApiProvider);
    state = state.copyWith(
      isMutating: true,
      clearStatusMessage: true,
      clearError: true,
    );
    try {
      final resp = await api.testBrowserBackend(backendId: backend.id);
      if (!ref.mounted || _generation != gen) return;
      final result = resp.data;
      state = state.copyWith(
        lastTestResult: result,
        statusMessage: result != null
            ? 'Probe ${backend.name}: ${result.health.value} (${result.latencyMs ?? 0} ms)'
            : 'Probe completed',
        isMutating: false,
      );
    } catch (err) {
      if (!ref.mounted || _generation != gen) return;
      state = state.copyWith(
        isMutating: false,
        errorMessage: _describeError(err),
      );
    }
  }

  /// Toggles org-wide availability of the `chrome-devtools-mcp` browser
  /// backend record via `BrowserApi`. Per `D-047`, individual host opt-in
  /// (`BROWSER_CHROME_DEVTOOLS_ENABLED`) and per-tab consent revocation are
  /// device-local on `hugod`.
  Future<void> toggleDevtoolsOrgAvailability() async {
    final gen = _generation;
    final api = ref.read(browserApiProvider);
    final existing = state.devtoolsBackend;
    final nextEnabled = !state.devtoolsOrgEnabled;
    state = state.copyWith(
      isMutating: true,
      clearError: true,
      clearStatusMessage: true,
    );
    try {
      if (existing != null) {
        final resp = await api.updateBrowserBackend(
          backendId: existing.id,
          idempotencyKey: _uuid.v4(),
          updateBrowserBackendRequest: UpdateBrowserBackendRequest(
            version: existing.version,
            enabled: nextEnabled,
          ),
        );
        if (!ref.mounted || _generation != gen) return;
        final updated = resp.data;
        state = state.copyWith(
          backends: updated != null
              ? state.backends
                  .map((b) => b.id == updated.id ? updated : b)
                  .toList(growable: false)
              : state.backends,
          devtoolsOrgEnabled: updated?.enabled ?? nextEnabled,
          statusMessage: nextEnabled
              ? 'Chrome DevTools MCP enabled for org (requires host-local BROWSER_CHROME_DEVTOOLS_ENABLED=1 on hugod).'
              : 'Chrome DevTools MCP disabled at org level.',
          isMutating: false,
        );
      } else if (nextEnabled) {
        final resp = await api.createBrowserBackend(
          idempotencyKey: _uuid.v4(),
          createBrowserBackendRequest: CreateBrowserBackendRequest(
            name: 'Local Chrome DevTools MCP',
            kind: BrowserBackendKind.chromeDevtoolsMcp,
            runsOn: BrowserRunsOn.host,
            enabled: true,
            credentialSource: BrowserCredentialSource.none,
          ),
        );
        if (!ref.mounted || _generation != gen) return;
        final created = resp.data;
        state = state.copyWith(
          status: HugoScreenStatus.ready,
          backends: created != null
              ? <BrowserBackend>[...state.backends, created]
              : state.backends,
          devtoolsOrgEnabled: created?.enabled ?? true,
          statusMessage:
              'Chrome DevTools MCP enabled for org (requires host-local BROWSER_CHROME_DEVTOOLS_ENABLED=1 on hugod).',
          isMutating: false,
        );
      } else {
        state = state.copyWith(
          devtoolsOrgEnabled: false,
          statusMessage: 'Chrome DevTools MCP disabled at org level.',
          isMutating: false,
        );
      }
    } catch (err) {
      if (!ref.mounted || _generation != gen) return;
      state = state.copyWith(
        isMutating: false,
        conflictMessage: _isConflictError(err)
            ? 'Version conflict (409) updating Chrome DevTools MCP backend. Reload and retry.'
            : null,
        errorMessage: _isConflictError(err) ? null : _describeError(err),
      );
    }
  }

  Future<void> setRoutingScope(String? botId) async {
    final normalized =
        (botId != null && botId.trim().isNotEmpty) ? botId.trim() : null;
    state = state.copyWith(
      routingScopeBotId: normalized,
      clearBotScope: normalized == null,
      clearConflict: true,
      clearStatusMessage: true,
      clearError: true,
    );
    await load(botId: normalized, explicitScope: true);
  }

  void setDraftMode(BrowserRoutingMode mode) {
    var nextOffline = state.draftOfflineFallback;
    if (mode == BrowserRoutingMode.localOnly &&
        nextOffline == BrowserOfflineFallback.fallbackCloudStealth) {
      nextOffline = BrowserOfflineFallback.failHostOffline;
    }
    state = state.copyWith(
      draftMode: mode,
      draftOfflineFallback: nextOffline,
      clearRuleValidation: true,
    );
  }

  void setDraftOfflineFallback(BrowserOfflineFallback fallback) {
    final validation = validateBrowserRoutingPolicyMode(
      mode: state.draftMode,
      offlineFallback: fallback,
    );
    if (validation != null) {
      state = state.copyWith(ruleValidationError: validation);
      return;
    }
    state = state.copyWith(
      draftOfflineFallback: fallback,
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

    final isOrgScope = state.routingScopeBotId == null;
    // Omit `id` for newly added rules — backend requires any provided id to be
    // a server-issued ULID (non-ULID ids return 422). Only org scope rules may
    // set `locked: true` (bot scope rules with `locked: true` return 422).
    final rule = BrowserRoutingRule(
      priority:
          (state.inheritedOrgRules.length + state.draftRules.length + 1) * 10,
      domainPattern: domainPattern.trim(),
      mode: mode,
      offlineFallback: offlineFallback,
      locked: isOrgScope ? (mode == BrowserRoutingMode.localOnly) : null,
    );
    state = state.copyWith(
      draftRules: <BrowserRoutingRule>[...state.draftRules, rule],
      clearRuleValidation: true,
      statusMessage: 'Added rule for ${rule.domainPattern} (${rule.mode.value})',
    );
    return true;
  }

  Future<void> saveRoutingPolicy() async {
    final policyValidation = validateBrowserRoutingPolicyMode(
      mode: state.draftMode,
      offlineFallback: state.draftOfflineFallback,
    );
    if (policyValidation != null) {
      state = state.copyWith(ruleValidationError: policyValidation);
      return;
    }

    final gen = _generation;
    final api = ref.read(browserApiProvider);
    // Initial create contract uses version: 0 when no policy is stored yet.
    final currentVersion = state.policy?.version ?? 0;
    state = state.copyWith(
      isMutating: true,
      clearConflict: true,
      clearStatusMessage: true,
      clearError: true,
    );

    final botId = state.routingScopeBotId;
    final isBotScope = botId != null && botId.isNotEmpty;
    final sanitizedRules = isBotScope
        ? state.draftRules
            .where((r) => r.locked != true)
            .map(
              (r) => BrowserRoutingRule(
                id: r.id,
                priority: r.priority,
                domainPattern: r.domainPattern,
                mode: r.mode,
                backendOrder: r.backendOrder,
                offlineFallback: r.offlineFallback,
                stickyProxy: r.stickyProxy,
                proxyCountry: r.proxyCountry,
                persistentContext: r.persistentContext,
                locked: null,
              ),
            )
            .toList(growable: false)
        : state.draftRules;

    final req = PutBrowserRoutingRequest(
      mode: state.draftMode,
      offlineFallback: state.draftOfflineFallback,
      snapshotFirst: state.policy?.snapshotFirst ?? true,
      screenshotMode:
          state.policy?.screenshotMode ?? BrowserScreenshotMode.onDemand,
      rules: sanitizedRules,
      version: currentVersion,
    );

    try {
      final resp = isBotScope
          ? await api.putBotBrowserRouting(
              botId: botId,
              idempotencyKey: _uuid.v4(),
              putBrowserRoutingRequest: req,
            )
          : await api.putOrgBrowserRouting(
              idempotencyKey: _uuid.v4(),
              putBrowserRoutingRequest: req,
            );
      if (!ref.mounted || _generation != gen) return;
      final saved = resp.data;
      state = state.copyWith(
        policy: saved ?? state.policy,
        draftMode: saved?.mode ?? state.draftMode,
        draftOfflineFallback:
            saved?.offlineFallback ?? state.draftOfflineFallback,
        draftRules: saved?.rules ?? sanitizedRules,
        statusMessage:
            'Saved routing policy v${saved?.version ?? currentVersion + 1} (${(saved?.rules ?? sanitizedRules).length} rules)',
        isMutating: false,
      );
    } catch (err) {
      if (!ref.mounted || _generation != gen) return;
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
    final gen = _generation;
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
      if (!ref.mounted || _generation != gen) return;
      state = state.copyWith(
        previewResult: resp.data,
        isMutating: false,
      );
    } catch (err) {
      if (!ref.mounted || _generation != gen) return;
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
    NotifierProvider.autoDispose<BrowserBackendsController, BrowserBackendsState>(
  BrowserBackendsController.new,
);
