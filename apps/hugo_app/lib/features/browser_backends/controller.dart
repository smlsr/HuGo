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

final RegExp _urlSchemePattern = RegExp(r'^[a-z][a-z0-9+.-]*://');
final RegExp _privateIpv4Pattern = RegExp(
  r'^(?:0\.|10\.|127\.|192\.168\.|169\.254\.|172\.(?:1[6-9]|2\d|3[01])\.)',
);
final RegExp _privateIpv6PrefixPattern = RegExp(
  r'^(?:::1$|0:0:0:0:0:0:0:1$|::$|0:0:0:0:0:0:0:0$|f[cd][0-9a-f]{2}:|fe[89ab][0-9a-f]:|(?:::ffff:|0:0:0:0:0:ffff:)(?:0\.|10\.|127\.|192\.168\.|169\.254\.|172\.(?:1[6-9]|2\d|3[01])\.))',
);

bool _isPrivateIpv4Bytes(List<int> b) {
  if (b.length != 4) return false;
  return b[0] == 0 ||
      b[0] == 10 ||
      b[0] == 127 ||
      (b[0] == 169 && b[1] == 254) ||
      (b[0] == 172 && b[1] >= 16 && b[1] <= 31) ||
      (b[0] == 192 && b[1] == 168);
}

bool _isPrivateIpLiteral(String host) {
  final parsed = InternetAddress.tryParse(host);
  if (parsed != null) {
    if (parsed.isLoopback || parsed.isLinkLocal) return true;
    final b = parsed.rawAddress;
    if (b.length == 4) {
      return _isPrivateIpv4Bytes(b);
    }
    if (b.length == 16) {
      final allZero = b.every((byte) => byte == 0);
      if (allZero) return true;
      // fc00::/7 Unique Local Addresses.
      if ((b[0] & 0xfe) == 0xfc) return true;
      // fe80::/10 Link-Local Addresses.
      if (b[0] == 0xfe && (b[1] & 0xc0) == 0x80) return true;
      // ::ffff:0:0/96 IPv4-mapped IPv6 addresses.
      var isV4Mapped = b[10] == 0xff && b[11] == 0xff;
      for (var i = 0; i < 10 && isV4Mapped; i++) {
        if (b[i] != 0) isV4Mapped = false;
      }
      if (isV4Mapped) {
        return _isPrivateIpv4Bytes(b.sublist(12, 16));
      }
    }
    return false;
  }
  return _privateIpv4Pattern.hasMatch(host) ||
      _privateIpv6PrefixPattern.hasMatch(host);
}

bool _isPrivateOrLocalDomainPattern(String pattern) {
  var host = pattern.trim().toLowerCase();
  // Strip any URL scheme BEFORE splitting on '/' so https://host/path doesn't
  // collapse to 'https:'.
  host = host.replaceFirst(_urlSchemePattern, '');
  // Drop path, query, and fragment.
  final pathIdx = host.indexOf(RegExp(r'[/?#]'));
  if (pathIdx != -1) host = host.substring(0, pathIdx);
  // Drop optional userinfo (user:pass@).
  final atIdx = host.lastIndexOf('@');
  if (atIdx != -1) host = host.substring(atIdx + 1);
  if (host.startsWith('*.')) host = host.substring(2);

  // Extract bracketed IPv6 literal ([::1]:8080 -> ::1) before port stripping;
  // only split host:port when there is a single colon (never break bare IPv6).
  if (host.startsWith('[')) {
    final closeIdx = host.indexOf(']');
    if (closeIdx > 1) {
      host = host.substring(1, closeIdx);
    }
  } else {
    final firstColon = host.indexOf(':');
    if (firstColon != -1 && firstColon == host.lastIndexOf(':')) {
      host = host.substring(0, firstColon);
    }
  }

  // Strip optional IPv6 zone identifier (%eth0) and trailing DNS dot.
  final zoneIdx = host.indexOf('%');
  if (zoneIdx != -1) host = host.substring(0, zoneIdx);
  while (host.endsWith('.')) {
    host = host.substring(0, host.length - 1);
  }
  if (host.isEmpty) return false;

  if (host == 'localhost' || host.endsWith('.localhost')) return true;
  if (host.endsWith('.local') ||
      host.endsWith('.internal') ||
      host.endsWith('.corp') ||
      host.endsWith('.lan') ||
      host.endsWith('.intranet')) {
    return true;
  }
  return _isPrivateIpLiteral(host);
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
  int _accountGen = 0;
  int _loadGen = 0;
  int _scopeGen = 0;
  int _nextMutationId = 0;
  final Set<int> _inFlightBackendMutations = <int>{};
  final Set<int> _inFlightScopeMutations = <int>{};

  bool get _hasActiveMutations =>
      _inFlightBackendMutations.isNotEmpty || _inFlightScopeMutations.isNotEmpty;

  int _beginMutation({required bool scopeBound}) {
    final id = ++_nextMutationId;
    if (scopeBound) {
      _inFlightScopeMutations.add(id);
    } else {
      _inFlightBackendMutations.add(id);
    }
    return id;
  }

  void _endMutation(int id, {required int accountGen, required bool scopeBound}) {
    if (!ref.mounted || _accountGen != accountGen) return;
    if (scopeBound) {
      _inFlightScopeMutations.remove(id);
    } else {
      _inFlightBackendMutations.remove(id);
    }
    final stillMutating = _hasActiveMutations;
    if (state.isMutating != stillMutating) {
      state = state.copyWith(isMutating: stillMutating);
    }
  }

  static ({
    List<BrowserRoutingRule> inheritedOrgRules,
    List<BrowserRoutingRule> draftRules,
  }) _partitionRoutingRules({
    required bool isBotScope,
    required BrowserRoutingPolicy? policy,
    List<BrowserRoutingRule> fallbackDraftRules = const <BrowserRoutingRule>[],
    List<BrowserRoutingRule> fallbackInheritedRules =
        const <BrowserRoutingRule>[],
  }) {
    if (!isBotScope) {
      return (
        inheritedOrgRules: const <BrowserRoutingRule>[],
        draftRules: policy?.rules ?? fallbackDraftRules,
      );
    }
    if (policy == null) {
      return (
        inheritedOrgRules: fallbackInheritedRules
            .where((r) => r.locked == true)
            .toList(growable: false),
        draftRules: fallbackDraftRules
            .where((r) => r.locked != true)
            .toList(growable: false),
      );
    }
    final rawRules = policy.rules;
    if (policy.inheritsOrgDefault == true) {
      return (
        inheritedOrgRules: rawRules,
        draftRules: const <BrowserRoutingRule>[],
      );
    }
    return (
      inheritedOrgRules:
          rawRules.where((r) => r.locked == true).toList(growable: false),
      draftRules:
          rawRules.where((r) => r.locked != true).toList(growable: false),
    );
  }

  @override
  BrowserBackendsState build() {
    final activeAccountId = ref.watch(activeAccountIdProvider);
    final auth = ref.watch(authStateProvider);
    final accountGen = ++_accountGen;
    final initLoadGen = ++_loadGen;
    ++_scopeGen;
    _inFlightBackendMutations.clear();
    _inFlightScopeMutations.clear();

    ref.listen<ConnectivityStatus>(connectivityStatusProvider, (prev, next) {
      if (!ref.mounted || _accountGen != accountGen) return;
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
      Future<void>.microtask(() {
        if (ref.mounted &&
            _accountGen == accountGen &&
            _loadGen == initLoadGen) {
          load();
        }
      });
    }
    return BrowserBackendsState(
      status:
          initialOffline ? HugoScreenStatus.offline : HugoScreenStatus.loading,
    );
  }

  Future<void> load({String? botId, bool explicitScope = false}) async {
    final accountGen = _accountGen;
    final loadGen = ++_loadGen;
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
      if (!ref.mounted || _accountGen != accountGen || _loadGen != loadGen) {
        return;
      }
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
      // Keep inherited org rules (or any locked org rules returned on bot scope)
      // read-only so PUT /bots/{id}/browser/routing never echoes org rule IDs
      // or locked: true (which the backend rejects with 422).
      final partitioned = _partitionRoutingRules(
        isBotScope: isBotScope,
        policy: policy,
      );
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
        inheritedOrgRules: partitioned.inheritedOrgRules,
        draftMode: loadedMode,
        draftOfflineFallback: loadedFallback,
        draftRules: partitioned.draftRules,
        devtoolsOrgEnabled: devtoolsEnabled,
        clearError: true,
      );
    } catch (err) {
      if (!ref.mounted || _accountGen != accountGen || _loadGen != loadGen) {
        return;
      }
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
    final accountGen = _accountGen;
    final mutationId = _beginMutation(scopeBound: false);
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
      if (!ref.mounted || _accountGen != accountGen) return false;
      final created = resp.data;
      if (created != null) {
        final next = _upsertBackend(state.backends, created);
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
        );
        return true;
      }
      return false;
    } catch (err) {
      if (!ref.mounted || _accountGen != accountGen) return false;
      state = state.copyWith(
        errorMessage: _describeError(err),
      );
      return false;
    } finally {
      _endMutation(mutationId, accountGen: accountGen, scopeBound: false);
    }
  }

  Future<void> toggleBackendEnabled(BrowserBackend backend) async {
    final accountGen = _accountGen;
    final mutationId = _beginMutation(scopeBound: false);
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
      if (!ref.mounted || _accountGen != accountGen) return;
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
        );
      }
    } catch (err) {
      if (!ref.mounted || _accountGen != accountGen) return;
      state = state.copyWith(
        conflictMessage: _isConflictError(err)
            ? 'Version conflict (409) updating ${backend.name}. Reload to sync.'
            : null,
        errorMessage: _isConflictError(err) ? null : _describeError(err),
      );
    } finally {
      _endMutation(mutationId, accountGen: accountGen, scopeBound: false);
    }
  }

  Future<void> testBackend(BrowserBackend backend) async {
    final accountGen = _accountGen;
    final mutationId = _beginMutation(scopeBound: false);
    final api = ref.read(browserApiProvider);
    state = state.copyWith(
      isMutating: true,
      clearStatusMessage: true,
      clearError: true,
    );
    try {
      final resp = await api.testBrowserBackend(backendId: backend.id);
      if (!ref.mounted || _accountGen != accountGen) return;
      final result = resp.data;
      state = state.copyWith(
        lastTestResult: result,
        statusMessage: result != null
            ? 'Probe ${backend.name}: ${result.health.value} (${result.latencyMs ?? 0} ms)'
            : 'Probe completed',
      );
    } catch (err) {
      if (!ref.mounted || _accountGen != accountGen) return;
      state = state.copyWith(
        errorMessage: _describeError(err),
      );
    } finally {
      _endMutation(mutationId, accountGen: accountGen, scopeBound: false);
    }
  }

  /// Toggles org-wide availability of the `chrome-devtools-mcp` browser
  /// backend record via `BrowserApi`. Per `D-047`, individual host opt-in
  /// (`BROWSER_CHROME_DEVTOOLS_ENABLED`) and per-tab consent revocation are
  /// device-local on `hugod`.
  Future<void> toggleDevtoolsOrgAvailability() async {
    final accountGen = _accountGen;
    final mutationId = _beginMutation(scopeBound: false);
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
        if (!ref.mounted || _accountGen != accountGen) return;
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
        if (!ref.mounted || _accountGen != accountGen) return;
        final created = resp.data;
        state = state.copyWith(
          status: HugoScreenStatus.ready,
          backends: created != null
              ? _upsertBackend(state.backends, created)
              : state.backends,
          devtoolsOrgEnabled: created?.enabled ?? true,
          statusMessage:
              'Chrome DevTools MCP enabled for org (requires host-local BROWSER_CHROME_DEVTOOLS_ENABLED=1 on hugod).',
        );
      } else {
        state = state.copyWith(
          devtoolsOrgEnabled: false,
          statusMessage: 'Chrome DevTools MCP disabled at org level.',
        );
      }
    } catch (err) {
      if (!ref.mounted || _accountGen != accountGen) return;
      state = state.copyWith(
        conflictMessage: _isConflictError(err)
            ? 'Version conflict (409) updating Chrome DevTools MCP backend. Reload and retry.'
            : null,
        errorMessage: _isConflictError(err) ? null : _describeError(err),
      );
    } finally {
      _endMutation(mutationId, accountGen: accountGen, scopeBound: false);
    }
  }

  Future<void> setRoutingScope(String? botId) async {
    ++_loadGen;
    ++_scopeGen;
    _inFlightScopeMutations.clear();
    final normalized =
        (botId != null && botId.trim().isNotEmpty) ? botId.trim() : null;
    state = state.copyWith(
      routingScopeBotId: normalized,
      clearBotScope: normalized == null,
      clearConflict: true,
      clearStatusMessage: true,
      clearError: true,
      isMutating: _hasActiveMutations,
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

    final accountGen = _accountGen;
    final scopeGen = _scopeGen;
    final mutationId = _beginMutation(scopeBound: true);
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
      if (!ref.mounted ||
          _accountGen != accountGen ||
          _scopeGen != scopeGen) {
        return;
      }
      final saved = resp.data;
      final partitioned = _partitionRoutingRules(
        isBotScope: isBotScope,
        policy: saved,
        fallbackDraftRules: sanitizedRules,
        fallbackInheritedRules: state.inheritedOrgRules,
      );
      state = state.copyWith(
        policy: saved ?? state.policy,
        inheritedOrgRules: partitioned.inheritedOrgRules,
        draftMode: saved?.mode ?? state.draftMode,
        draftOfflineFallback:
            saved?.offlineFallback ?? state.draftOfflineFallback,
        draftRules: partitioned.draftRules,
        statusMessage:
            'Saved routing policy v${saved?.version ?? currentVersion + 1} (${partitioned.draftRules.length} rules)',
      );
    } catch (err) {
      if (!ref.mounted ||
          _accountGen != accountGen ||
          _scopeGen != scopeGen) {
        return;
      }
      state = state.copyWith(
        conflictMessage: _isConflictError(err)
            ? 'Optimistic version conflict (409) saving routing policy v$currentVersion. Reload and retry.'
            : null,
        errorMessage: _isConflictError(err) ? null : _describeError(err),
      );
    } finally {
      _endMutation(mutationId, accountGen: accountGen, scopeBound: true);
    }
  }

  Future<void> runRoutingPreview({
    required String url,
    required bool hostOnline,
  }) async {
    final accountGen = _accountGen;
    final scopeGen = _scopeGen;
    final mutationId = _beginMutation(scopeBound: true);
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
      if (!ref.mounted ||
          _accountGen != accountGen ||
          _scopeGen != scopeGen) {
        return;
      }
      state = state.copyWith(
        previewResult: resp.data,
      );
    } catch (err) {
      if (!ref.mounted ||
          _accountGen != accountGen ||
          _scopeGen != scopeGen) {
        return;
      }
      state = state.copyWith(
        errorMessage: _describeError(err),
      );
    } finally {
      _endMutation(mutationId, accountGen: accountGen, scopeBound: true);
    }
  }

  static List<BrowserBackend> _upsertBackend(
    List<BrowserBackend> existing,
    BrowserBackend item,
  ) {
    final idx = existing.indexWhere((b) => b.id == item.id);
    if (idx == -1) {
      return <BrowserBackend>[...existing, item];
    }
    final next = List<BrowserBackend>.of(existing);
    next[idx] = item;
    return next;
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
