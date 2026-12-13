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

/// Generated [McpApi] client sourced from [hugoApiProvider].
final integrationsMcpApiProvider = Provider<McpApi>((ref) {
  return ref.watch(hugoApiProvider).getMcpApi();
});

@immutable
class IntegrationsState {
  const IntegrationsState({
    this.status = HugoScreenStatus.loading,
    this.top20 = const <IntegrationTemplate>[],
    this.directory = const <KnownConnectorDirectoryEntry>[],
    this.policies = const <IntegrationDomainPolicy>[],
    this.discovered = const <DiscoveredIntegration>[],
    this.selectedTemplateId,
    this.connectedTemplateIds = const <String>{},
    this.lastAuthorizationUrl,
    this.lastDiscoveryDomain,
    this.statusMessage,
    this.errorMessage,
    this.isMutating = false,
  });

  final HugoScreenStatus status;
  final List<IntegrationTemplate> top20;
  final List<KnownConnectorDirectoryEntry> directory;
  final List<IntegrationDomainPolicy> policies;
  final List<DiscoveredIntegration> discovered;
  final String? selectedTemplateId;
  final Set<String> connectedTemplateIds;
  final String? lastAuthorizationUrl;
  final String? lastDiscoveryDomain;
  final String? statusMessage;
  final String? errorMessage;
  final bool isMutating;

  IntegrationTemplate? get selectedTemplate {
    if (selectedTemplateId == null) return null;
    for (final item in top20) {
      if (item.id == selectedTemplateId) return item;
    }
    return null;
  }

  IntegrationsState copyWith({
    HugoScreenStatus? status,
    List<IntegrationTemplate>? top20,
    List<KnownConnectorDirectoryEntry>? directory,
    List<IntegrationDomainPolicy>? policies,
    List<DiscoveredIntegration>? discovered,
    String? selectedTemplateId,
    bool clearSelectedTemplate = false,
    Set<String>? connectedTemplateIds,
    String? lastAuthorizationUrl,
    bool clearAuthorizationUrl = false,
    String? lastDiscoveryDomain,
    String? statusMessage,
    bool clearStatusMessage = false,
    String? errorMessage,
    bool clearError = false,
    bool? isMutating,
  }) {
    return IntegrationsState(
      status: status ?? this.status,
      top20: top20 ?? this.top20,
      directory: directory ?? this.directory,
      policies: policies ?? this.policies,
      discovered: discovered ?? this.discovered,
      selectedTemplateId: clearSelectedTemplate
          ? null
          : (selectedTemplateId ?? this.selectedTemplateId),
      connectedTemplateIds: connectedTemplateIds ?? this.connectedTemplateIds,
      lastAuthorizationUrl: clearAuthorizationUrl
          ? null
          : (lastAuthorizationUrl ?? this.lastAuthorizationUrl),
      lastDiscoveryDomain: lastDiscoveryDomain ?? this.lastDiscoveryDomain,
      statusMessage:
          clearStatusMessage ? null : (statusMessage ?? this.statusMessage),
      errorMessage: clearError ? null : (errorMessage ?? this.errorMessage),
      isMutating: isMutating ?? this.isMutating,
    );
  }
}

class IntegrationsController extends Notifier<IntegrationsState> {
  static const Uuid _uuid = Uuid();
  int _generation = 0;

  @override
  IntegrationsState build() {
    // Watch active tenant account and auth status so sign-out or account switch
    // immediately discards prior tenant state and invalidates in-flight loads.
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
    return IntegrationsState(
      status:
          initialOffline ? HugoScreenStatus.offline : HugoScreenStatus.loading,
    );
  }

  Future<void> load() async {
    final gen = _generation;
    final api = ref.read(integrationsMcpApiProvider);
    final connectivity = ref.read(connectivityStatusProvider);
    if (state.top20.isEmpty && state.policies.isEmpty) {
      state = state.copyWith(status: HugoScreenStatus.loading, clearError: true);
    }
    try {
      final top20Resp = await api.listTop20Integrations();
      final dirResp = await api.listKnownDirectory(limit: 50);
      final policiesResp = await api.listDomainPolicies(limit: 50);
      if (!ref.mounted || _generation != gen) return;
      final top20 = top20Resp.data?.items ?? const <IntegrationTemplate>[];
      final directory =
          dirResp.data?.items ?? const <KnownConnectorDirectoryEntry>[];
      final policies =
          policiesResp.data?.items ?? const <IntegrationDomainPolicy>[];
      final isEmpty = top20.isEmpty && directory.isEmpty && policies.isEmpty;
      final nextStatus = connectivity == ConnectivityStatus.offline
          ? HugoScreenStatus.offline
          : (isEmpty ? HugoScreenStatus.empty : HugoScreenStatus.ready);
      state = state.copyWith(
        status: nextStatus,
        top20: top20,
        directory: directory,
        policies: policies,
        clearError: true,
      );
    } catch (err) {
      if (!ref.mounted || _generation != gen) return;
      if (_isOfflineError(err)) {
        state = state.copyWith(
          status: HugoScreenStatus.offline,
          errorMessage: 'Offline — showing cached integrations and policies.',
        );
      } else {
        state = state.copyWith(
          status: HugoScreenStatus.error,
          errorMessage: _describeError(err),
        );
      }
    }
  }

  void selectTemplate(String templateId) {
    state = state.copyWith(
      selectedTemplateId: templateId,
      clearStatusMessage: true,
      clearError: true,
    );
  }

  Future<void> connectTop20(IntegrationTemplate template) async {
    final gen = _generation;
    final api = ref.read(integrationsMcpApiProvider);
    state = state.copyWith(
      isMutating: true,
      clearStatusMessage: true,
      clearAuthorizationUrl: true,
      clearError: true,
    );
    try {
      final transport =
          (template.defaultTransport ?? 'streamable-http').replaceAll('_', '-');
      final domain =
          template.domains.isNotEmpty ? template.domains.first.trim() : null;
      final createResp = await api.createMcpServer(
        idempotencyKey: _uuid.v4(),
        requestBody: <String, Object?>{
          'name': template.vendorName,
          'transport': transport,
          'url': template.defaultUrl,
          'runs_on': template.defaultRunsOn ?? 'cloud',
          'source': 'catalog:${template.id}',
          'connector_id': template.id,
          if (domain != null && domain.isNotEmpty) 'domain': domain,
        },
      );
      if (!ref.mounted || _generation != gen) return;
      final createdId = createResp.data?.id;
      String? authUrl;
      if (template.authMethod == 'oauth21' &&
          createdId != null &&
          createdId.isNotEmpty) {
        try {
          final oauthResp = await api.startMcpOAuth(
            serverId: createdId,
            idempotencyKey: _uuid.v4(),
            requestBody: const <String, Object?>{},
          );
          if (!ref.mounted || _generation != gen) return;
          authUrl = oauthResp.data?.authorizationUrl;
        } catch (_) {
          // Connector record was created; surface honest fallback guidance below.
        }
      }
      final connected = <String>{...state.connectedTemplateIds, template.id};
      final String message;
      if (authUrl != null && authUrl.isNotEmpty) {
        message =
            'Registered ${template.vendorName} — authorize via OAuth 2.1: $authUrl';
      } else if (template.authMethod == 'oauth21') {
        message =
            'Registered ${template.vendorName} connector — complete OAuth 2.1 sign-in to activate.';
      } else if (template.authMethod == 'api_key' ||
          template.authMethod == 'bearer') {
        message =
            'Registered ${template.vendorName} connector — attach tenant vault/secret refs (header_refs/env_refs) to authenticate.';
      } else {
        message = 'Registered ${template.vendorName} connector (${template.authMethod}).';
      }
      state = state.copyWith(
        connectedTemplateIds: connected,
        lastAuthorizationUrl: authUrl,
        statusMessage: message,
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

  Future<void> discoverDomain(String rawDomain) async {
    final domain = rawDomain.trim().toLowerCase();
    if (domain.isEmpty) return;
    final gen = _generation;
    final api = ref.read(integrationsMcpApiProvider);
    state = state.copyWith(
      isMutating: true,
      clearError: true,
      clearStatusMessage: true,
    );
    try {
      final resp = await api.discoverDomainIntegrations(
        idempotencyKey: _uuid.v4(),
        integrationDiscoverRequest: IntegrationDiscoverRequest(domain: domain),
      );
      if (!ref.mounted || _generation != gen) return;
      final data = resp.data;
      final items = data?.items ?? const <DiscoveredIntegration>[];
      state = state.copyWith(
        discovered: items,
        lastDiscoveryDomain: domain,
        statusMessage:
            'Discovered ${items.length} endpoint(s) for $domain (mode: ${data?.routingMode.value ?? "ask_on_discover"})',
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

  Future<void> decideDiscovered(
    DiscoveredIntegration item, {
    required IntegrationDecisionRequestDecisionEnum decision,
    String? reason,
  }) async {
    final gen = _generation;
    final api = ref.read(integrationsMcpApiProvider);
    state = state.copyWith(
      isMutating: true,
      clearStatusMessage: true,
      clearError: true,
    );
    try {
      final resp = await api.decideDiscoveredIntegration(
        id: item.id,
        idempotencyKey: _uuid.v4(),
        integrationDecisionRequest: IntegrationDecisionRequest(
          decision: decision,
          reason: reason,
        ),
      );
      if (!ref.mounted || _generation != gen) return;
      final data = resp.data;
      final updatedItem = data?.integration;
      final updatedPolicy = data?.policy;
      final nextDiscovered = updatedItem != null
          ? state.discovered
              .map((d) => d.id == updatedItem.id ? updatedItem : d)
              .toList(growable: false)
          : state.discovered;
      var nextPolicies = state.policies;
      if (updatedPolicy != null) {
        final exists = nextPolicies.any((p) => p.domain == updatedPolicy.domain);
        nextPolicies = exists
            ? nextPolicies
                .map((p) => p.domain == updatedPolicy.domain ? updatedPolicy : p)
                .toList(growable: false)
            : <IntegrationDomainPolicy>[updatedPolicy, ...nextPolicies];
      }
      state = state.copyWith(
        discovered: nextDiscovered,
        policies: nextPolicies,
        statusMessage: decision ==
                IntegrationDecisionRequestDecisionEnum.denyAndForceBrowser
            ? 'Pinned ${item.domain} to Browser Forced (CR-007)'
            : 'Approved connector ${item.domain} (${item.connectorKind})',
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

  Future<void> updateDomainPolicyMode(
    String domain,
    PutIntegrationDomainPolicyRequestRoutingModeEnum mode,
  ) async {
    final gen = _generation;
    final api = ref.read(integrationsMcpApiProvider);
    state = state.copyWith(
      isMutating: true,
      clearStatusMessage: true,
      clearError: true,
    );
    try {
      final resp = await api.putDomainRoutingPolicy(
        idempotencyKey: _uuid.v4(),
        putIntegrationDomainPolicyRequest: PutIntegrationDomainPolicyRequest(
          domain: domain,
          routingMode: mode,
        ),
      );
      if (!ref.mounted || _generation != gen) return;
      final saved = resp.data;
      if (saved != null) {
        final exists = state.policies.any((p) => p.domain == saved.domain);
        final nextPolicies = exists
            ? state.policies
                .map((p) => p.domain == saved.domain ? saved : p)
                .toList(growable: false)
            : <IntegrationDomainPolicy>[saved, ...state.policies];
        state = state.copyWith(
          policies: nextPolicies,
          statusMessage:
              'Updated routing policy for ${saved.domain}: ${saved.routingMode.value}',
          isMutating: false,
        );
      } else {
        state = state.copyWith(isMutating: false);
      }
    } catch (err) {
      if (!ref.mounted || _generation != gen) return;
      state = state.copyWith(
        isMutating: false,
        errorMessage: _describeError(err),
      );
    }
  }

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
      return err.message ??
          'Integrations API error (${err.response?.statusCode})';
    }
    return err.toString();
  }
}

final integrationsControllerProvider =
    NotifierProvider.autoDispose<IntegrationsController, IntegrationsState>(
  IntegrationsController.new,
);
