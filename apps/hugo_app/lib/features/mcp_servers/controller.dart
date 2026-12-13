import 'dart:async';
import 'dart:math';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:meta/meta.dart';

import '../../app/auth_state.dart';
import '../../app/logging.dart';
import '../../app/screen_state.dart';
import '../../data/api_provider.dart';
import '../../data/repos/repo_result.dart';
import '../../platform/build_info.dart';

/// Structured telemetry event name for `FL-MCP-SERVERS`.
const String kMcpServersLogEvent = 'fl.fl_mcp_servers';

/// Callback used to open an external OAuth sign-in URL (overridable in tests
/// and platform launchers).
typedef McpOAuthLauncher = Future<void> Function(Uri authorizationUrl);

final mcpOAuthLauncherProvider = Provider<McpOAuthLauncher>(
  (ref) => (Uri _) async {},
);

/// Typed gateway wrapping generated [McpApi].
abstract interface class McpServersGateway {
  Future<List<McpServer>> listServers();
  Future<McpParseResponse> parsePaste(String input);
  Future<McpServer> createServer(
    Map<String, Object?> body, {
    String? idempotencyKey,
  });
  Future<McpServer> updateServer(
    String serverId,
    Map<String, Object?> body, {
    String? idempotencyKey,
  });
  Future<void> deleteServer(String serverId, {String? idempotencyKey});
  Future<McpTestResult> testServer(
    String serverId, {
    Map<String, Object?> body,
    String? idempotencyKey,
  });
  Future<List<McpTool>> listTools(String serverId);
  Future<McpServer> putToolPolicy(
    String serverId,
    String toolName,
    McpToolPolicyEnum policy, {
    String? idempotencyKey,
  });
  Future<McpOAuthStartResponse> startOAuth(
    String serverId, {
    Map<String, Object?> body,
    String? idempotencyKey,
  });
  Future<List<IntegrationDomainPolicy>> listDomainPolicies();
  Future<IntegrationDomainPolicy> putDomainRoutingPolicy(
    PutIntegrationDomainPolicyRequest request, {
    String? idempotencyKey,
  });
}

class ApiMcpServersGateway implements McpServersGateway {
  ApiMcpServersGateway({required HugoApi api}) : _mcpApi = api.getMcpApi();

  final McpApi _mcpApi;

  @override
  Future<List<McpServer>> listServers() async {
    try {
      final resp = await _mcpApi.listMcpServers();
      return List<McpServer>.unmodifiable(
        resp.data?.items ?? const <McpServer>[],
      );
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<McpParseResponse> parsePaste(String input) async {
    try {
      final resp = await _mcpApi.parseMcpPaste(
        requestBody: <String, Object?>{'input': input},
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<McpServer> createServer(
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _mcpApi.createMcpServer(
        requestBody: body,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<McpServer> updateServer(
    String serverId,
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _mcpApi.updateMcpServer(
        serverId: serverId,
        requestBody: body,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<void> deleteServer(String serverId, {String? idempotencyKey}) async {
    try {
      await _mcpApi.deleteMcpServer(
        serverId: serverId,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<McpTestResult> testServer(
    String serverId, {
    Map<String, Object?> body = const <String, Object?>{},
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _mcpApi.testMcpServer(
        serverId: serverId,
        requestBody: body,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<List<McpTool>> listTools(String serverId) async {
    try {
      final resp = await _mcpApi.listMcpTools(serverId: serverId);
      return List<McpTool>.unmodifiable(
        resp.data?.items ?? const <McpTool>[],
      );
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<McpServer> putToolPolicy(
    String serverId,
    String toolName,
    McpToolPolicyEnum policy, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _mcpApi.putMcpToolPolicy(
        serverId: serverId,
        tool: toolName,
        requestBody: <String, Object?>{'policy': policy.value},
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<McpOAuthStartResponse> startOAuth(
    String serverId, {
    Map<String, Object?> body = const <String, Object?>{},
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _mcpApi.startMcpOAuth(
        serverId: serverId,
        requestBody: body,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<List<IntegrationDomainPolicy>> listDomainPolicies() async {
    try {
      final resp = await _mcpApi.listDomainPolicies();
      return List<IntegrationDomainPolicy>.unmodifiable(
        resp.data?.items ?? const <IntegrationDomainPolicy>[],
      );
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<IntegrationDomainPolicy> putDomainRoutingPolicy(
    PutIntegrationDomainPolicyRequest request, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _mcpApi.putDomainRoutingPolicy(
        putIntegrationDomainPolicyRequest: request,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }
}

final mcpServersGatewayProvider = Provider<McpServersGateway>(
  (ref) => ApiMcpServersGateway(api: ref.watch(hugoApiProvider)),
);

/// Extracts a normalized domain host from an MCP server's URL.
///
/// Returns an empty string for stdio-only or non-URL servers so the UI never
/// fabricates fake `<name>.example.com` domain policies.
String deriveServerDomain(McpServer? server) {
  final rawUrl = server?.url?.trim() ?? '';
  if (rawUrl.isNotEmpty) {
    final parsed = Uri.tryParse(rawUrl);
    if (parsed != null && parsed.host.isNotEmpty) {
      return parsed.host.toLowerCase();
    }
  }
  return '';
}

/// Immutable view state for `S14` MCP servers (`FL-MCP-SERVERS`).
@immutable
class McpServersState {
  const McpServersState({
    this.status = HugoScreenStatus.loading,
    this.servers = const <McpServer>[],
    this.selectedServerId,
    this.tools = const <McpTool>[],
    this.domainPolicies = const <IntegrationDomainPolicy>[],
    this.parsedDrafts = const <McpParseDraft>[],
    this.parsedKind,
    this.lastTestResult,
    this.lastOAuthStart,
    this.busyAction,
    this.feedbackMessage,
    this.errorMessage,
  });

  final HugoScreenStatus status;
  final List<McpServer> servers;
  final String? selectedServerId;
  final List<McpTool> tools;
  final List<IntegrationDomainPolicy> domainPolicies;
  final List<McpParseDraft> parsedDrafts;
  final String? parsedKind;
  final McpTestResult? lastTestResult;
  final McpOAuthStartResponse? lastOAuthStart;
  final String? busyAction;
  final String? feedbackMessage;
  final String? errorMessage;

  bool get isBusy => busyAction != null;

  McpServer? get selectedServer {
    if (selectedServerId == null) return null;
    for (final s in servers) {
      if (s.id == selectedServerId) return s;
    }
    return null;
  }

  McpServersState copyWith({
    HugoScreenStatus? status,
    List<McpServer>? servers,
    String? selectedServerId,
    bool clearSelectedServer = false,
    List<McpTool>? tools,
    List<IntegrationDomainPolicy>? domainPolicies,
    List<McpParseDraft>? parsedDrafts,
    String? parsedKind,
    bool clearParsedDrafts = false,
    McpTestResult? lastTestResult,
    bool clearTestResult = false,
    McpOAuthStartResponse? lastOAuthStart,
    bool clearOAuthStart = false,
    String? busyAction,
    bool clearBusy = false,
    String? feedbackMessage,
    bool clearFeedback = false,
    String? errorMessage,
    bool clearError = false,
  }) {
    return McpServersState(
      status: status ?? this.status,
      servers: servers ?? this.servers,
      selectedServerId: clearSelectedServer
          ? null
          : (selectedServerId ?? this.selectedServerId),
      tools: tools ?? this.tools,
      domainPolicies: domainPolicies ?? this.domainPolicies,
      parsedDrafts:
          clearParsedDrafts ? const <McpParseDraft>[] : (parsedDrafts ?? this.parsedDrafts),
      parsedKind: clearParsedDrafts ? null : (parsedKind ?? this.parsedKind),
      lastTestResult: clearTestResult
          ? null
          : (lastTestResult ?? this.lastTestResult),
      lastOAuthStart: clearOAuthStart
          ? null
          : (lastOAuthStart ?? this.lastOAuthStart),
      busyAction: clearBusy ? null : (busyAction ?? this.busyAction),
      feedbackMessage: clearFeedback
          ? null
          : (feedbackMessage ?? this.feedbackMessage),
      errorMessage: clearError ? null : (errorMessage ?? this.errorMessage),
    );
  }
}

/// Validates an optional backend `runs_on` placement (`host`, `bot`,
/// `computer`, `cloud`, `gateway`) for an MCP server [transport].
///
/// Returns `null` when [requestedRunsOn] is omitted or incompatible with
/// [transport] (for example `'cloud'` or `'local'` on `stdio`) so the field is
/// omitted from the create payload and the server applies its canonical default
/// (`host` for `stdio`, `cloud` for HTTP/SSE).
String? resolveMcpRunsOn(String transport, String? requestedRunsOn) {
  final normalizedTransport = transport.trim().toLowerCase();
  final requested = requestedRunsOn?.trim().toLowerCase() ?? '';
  if (requested.isEmpty) return null;
  if (normalizedTransport == 'stdio') {
    if (requested == 'host' || requested == 'computer') {
      return requested;
    }
    return null;
  }
  switch (requested) {
    case 'cloud':
    case 'gateway':
    case 'host':
    case 'bot':
    case 'computer':
      return requested;
    default:
      return null;
  }
}

/// Riverpod controller backing `S14` MCP servers (`FL-MCP-SERVERS`).
class McpServersController extends Notifier<McpServersState> {
  final Random _random = Random.secure();

  @override
  McpServersState build() {
    ref.listen<ConnectivityStatus>(
      connectivityStatusProvider,
      (ConnectivityStatus? prev, ConnectivityStatus next) {
        if (!ref.mounted) return;
        if (next == ConnectivityStatus.offline &&
            (state.status == HugoScreenStatus.ready ||
                state.status == HugoScreenStatus.empty)) {
          state = state.copyWith(status: HugoScreenStatus.offline);
        } else if (next == ConnectivityStatus.online &&
            state.status == HugoScreenStatus.offline) {
          unawaited(load());
        }
      },
    );

    Future<void>.microtask(() {
      if (ref.mounted) {
        unawaited(load());
      }
    });
    return const McpServersState(status: HugoScreenStatus.loading);
  }

  Future<void> load() async {
    state = state.copyWith(
      status: HugoScreenStatus.loading,
      clearError: true,
    );
    final gateway = ref.read(mcpServersGatewayProvider);
    final connectivity = ref.read(connectivityStatusProvider);

    try {
      final servers = await gateway.listServers();
      List<IntegrationDomainPolicy> policies = const <IntegrationDomainPolicy>[];
      try {
        policies = await gateway.listDomainPolicies();
      } catch (_) {
        policies = const <IntegrationDomainPolicy>[];
      }
      if (!ref.mounted) return;

      final selectedId = _pickSelectedId(servers, state.selectedServerId);
      List<McpTool> tools = const <McpTool>[];
      if (selectedId != null) {
        try {
          tools = await gateway.listTools(selectedId);
        } catch (_) {
          tools = const <McpTool>[];
        }
      }
      if (!ref.mounted) return;

      final nextStatus = connectivity == ConnectivityStatus.offline
          ? HugoScreenStatus.offline
          : (servers.isEmpty
              ? HugoScreenStatus.empty
              : HugoScreenStatus.ready);

      state = state.copyWith(
        status: nextStatus,
        servers: servers,
        selectedServerId: selectedId,
        clearSelectedServer: selectedId == null,
        tools: tools,
        domainPolicies: policies,
      );
      _log('mcp_servers_loaded', msg: 'mcp servers list loaded');
    } catch (err) {
      if (!ref.mounted) return;
      final offline = isNetworkOfflineError(err) ||
          ref.read(connectivityStatusProvider) == ConnectivityStatus.offline;
      state = state.copyWith(
        status: offline ? HugoScreenStatus.offline : HugoScreenStatus.error,
        errorMessage: _formatError(err),
      );
      _log(
        offline ? 'mcp_servers_load_offline' : 'mcp_servers_load_error',
        level: 'warn',
        msg: 'failed to load mcp servers',
      );
    }
  }

  Future<void> selectServer(String serverId) async {
    state = state.copyWith(
      selectedServerId: serverId,
      tools: const <McpTool>[],
      clearTestResult: true,
      clearOAuthStart: true,
      clearFeedback: true,
      clearError: true,
    );
    try {
      final tools =
          await ref.read(mcpServersGatewayProvider).listTools(serverId);
      if (!ref.mounted || state.selectedServerId != serverId) return;
      state = state.copyWith(tools: tools);
    } catch (err) {
      if (!ref.mounted || state.selectedServerId != serverId) return;
      state = state.copyWith(
        tools: const <McpTool>[],
        errorMessage: _formatError(err),
      );
    }
  }

  Future<void> parsePaste(String rawInput) async {
    final trimmed = rawInput.trim();
    if (trimmed.isEmpty || state.isBusy) {
      if (trimmed.isEmpty) {
        state = state.copyWith(
          errorMessage: 'Paste a URL, command, or JSON server snippet first.',
        );
      }
      return;
    }

    state = state.copyWith(
      busyAction: 'parse',
      clearError: true,
      clearFeedback: true,
    );
    try {
      final parsed = await ref.read(mcpServersGatewayProvider).parsePaste(trimmed);
      if (!ref.mounted) return;
      state = state.copyWith(
        status: (parsed.drafts.isNotEmpty &&
                state.status == HugoScreenStatus.empty)
            ? HugoScreenStatus.ready
            : state.status,
        parsedDrafts: parsed.drafts,
        parsedKind: parsed.kind,
        clearBusy: true,
        feedbackMessage: parsed.drafts.isEmpty
            ? 'No server drafts detected in pasted text.'
            : 'Parsed ${parsed.drafts.length} ${parsed.kind} draft(s). Review fields and save.',
      );
      _log('mcp_paste_parsed', msg: 'pasted mcp configuration parsed');
    } catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        clearBusy: true,
        errorMessage: _formatError(err),
      );
    }
  }

  void clearParsedDrafts() {
    state = state.copyWith(
      status: state.servers.isEmpty && state.status == HugoScreenStatus.ready
          ? HugoScreenStatus.empty
          : state.status,
      clearParsedDrafts: true,
      clearError: true,
    );
  }

  Future<void> createFromDraft({
    required String name,
    required String transport,
    String? url,
    String? command,
    List<String> args = const <String>[],
    String? runsOn,
    String scope = 'account',
    Map<String, String>? env,
    Map<String, String>? headers,
    Map<String, Object?>? oauth,
    String? domain,
    int draftIndex = 0,
  }) async {
    if (name.trim().isEmpty || state.isBusy) return;

    state = state.copyWith(
      busyAction: 'create',
      clearError: true,
      clearFeedback: true,
    );
    final normalizedTransport =
        transport.trim().isEmpty ? 'http' : transport.trim().toLowerCase();
    final effectiveRunsOn = resolveMcpRunsOn(normalizedTransport, runsOn);
    final trimmedUrl = url?.trim();
    final trimmedCommand = command?.trim();

    final payload = <String, Object?>{
      'name': name.trim(),
      'transport': normalizedTransport,
      'runs_on': ?effectiveRunsOn,
      'scope': scope.trim().isEmpty ? 'account' : scope.trim(),
      'enabled': true,
      if (trimmedUrl != null && trimmedUrl.isNotEmpty) 'url': trimmedUrl,
      if (trimmedCommand != null && trimmedCommand.isNotEmpty)
        'command': trimmedCommand,
      if (args.isNotEmpty) 'args': args,
      if (env != null && env.isNotEmpty) 'env': env,
      if (headers != null && headers.isNotEmpty) 'headers': headers,
      if (oauth != null && oauth.isNotEmpty) 'oauth': oauth,
      if (domain != null && domain.trim().isNotEmpty) 'domain': domain.trim(),
    };

    try {
      final created = await ref.read(mcpServersGatewayProvider).createServer(
            payload,
            idempotencyKey: resolveIdempotencyKey(null),
          );
      if (!ref.mounted) return;
      final next = <McpServer>[created, ...state.servers];
      final remainingDrafts = List<McpParseDraft>.from(state.parsedDrafts);
      if (draftIndex >= 0 && draftIndex < remainingDrafts.length) {
        remainingDrafts.removeAt(draftIndex);
      } else if (remainingDrafts.isNotEmpty) {
        remainingDrafts.removeAt(0);
      }
      state = state.copyWith(
        status: HugoScreenStatus.ready,
        servers: List<McpServer>.unmodifiable(next),
        selectedServerId: created.id,
        tools: const <McpTool>[],
        parsedDrafts: List<McpParseDraft>.unmodifiable(remainingDrafts),
        clearParsedDrafts: remainingDrafts.isEmpty,
        clearBusy: true,
        feedbackMessage: remainingDrafts.isEmpty
            ? 'Added MCP server "${created.name ?? name}".'
            : 'Added MCP server "${created.name ?? name}". ${remainingDrafts.length} draft(s) remaining.',
      );
      _log('mcp_server_created', msg: 'mcp server created from paste draft');
    } catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        clearBusy: true,
        errorMessage: _formatError(err),
      );
    }
  }

  Future<void> testSelectedServer() async {
    final server = state.selectedServer;
    final serverId = server?.id;
    if (serverId == null || state.isBusy) return;

    state = state.copyWith(
      busyAction: 'test',
      clearError: true,
      clearFeedback: true,
    );
    try {
      final result = await ref.read(mcpServersGatewayProvider).testServer(
            serverId,
            body: const <String, Object?>{},
            idempotencyKey: resolveIdempotencyKey(null),
          );
      if (!ref.mounted) return;
      final stillSelected = state.selectedServerId == serverId;

      final nextTools = result.tools ?? state.tools;
      final count = result.toolCount ?? nextTools.length;
      final updatedServers = state.servers
          .map(
            (s) => s.id == serverId ? s.copyWith(health: result.health) : s,
          )
          .toList(growable: false);

      state = state.copyWith(
        servers: updatedServers,
        tools: stillSelected ? nextTools : null,
        lastTestResult: stillSelected ? result : null,
        clearBusy: true,
        feedbackMessage: stillSelected
            ? (result.ok
                ? 'Connected: $count tools'
                : 'Test failed (${result.health}): ${result.detail ?? result.policyReason ?? 'connection error'}')
            : null,
      );
      _log(
        result.ok ? 'mcp_server_test_ok' : 'mcp_server_test_failed',
        level: result.ok ? 'info' : 'warn',
        msg: 'mcp server test completed',
      );
    } catch (err) {
      if (!ref.mounted) return;
      final stillSelected = state.selectedServerId == serverId;
      state = state.copyWith(
        clearBusy: true,
        errorMessage: stillSelected ? _formatError(err) : null,
      );
    }
  }

  Future<void> startSelectedOAuth() async {
    final server = state.selectedServer;
    final serverId = server?.id;
    if (serverId == null || state.isBusy) return;

    state = state.copyWith(
      busyAction: 'oauth',
      clearError: true,
      clearFeedback: true,
    );
    try {
      final oauth = await ref.read(mcpServersGatewayProvider).startOAuth(
            serverId,
            body: const <String, Object?>{},
            idempotencyKey: resolveIdempotencyKey(null),
          );
      final uri = Uri.tryParse(oauth.authorizationUrl);
      if (uri != null) {
        await ref.read(mcpOAuthLauncherProvider)(uri);
      }
      if (!ref.mounted) return;
      final stillSelected = state.selectedServerId == serverId;
      state = state.copyWith(
        lastOAuthStart: stillSelected ? oauth : null,
        clearBusy: true,
        feedbackMessage: stillSelected
            ? 'OAuth sign-in started (${oauth.callbackMode.value}).'
            : null,
      );
      _log('mcp_oauth_started', msg: 'started mcp oauth flow');
    } catch (err) {
      if (!ref.mounted) return;
      final stillSelected = state.selectedServerId == serverId;
      state = state.copyWith(
        clearBusy: true,
        errorMessage: stillSelected ? _formatError(err) : null,
      );
    }
  }

  Future<void> toggleSelectedServer() async {
    final server = state.selectedServer;
    final serverId = server?.id;
    if (serverId == null || state.isBusy) return;

    final nextEnabled = !(server?.enabled ?? true);
    state = state.copyWith(
      busyAction: 'toggle',
      clearError: true,
      clearFeedback: true,
    );
    try {
      final updated = await ref.read(mcpServersGatewayProvider).updateServer(
            serverId,
            <String, Object?>{
              'enabled': nextEnabled,
              if (server?.version != null) 'version': server!.version,
            },
            idempotencyKey: resolveIdempotencyKey(null),
          );
      if (!ref.mounted) return;
      final stillSelected = state.selectedServerId == serverId;
      state = state.copyWith(
        servers: state.servers
            .map((s) => s.id == updated.id ? updated : s)
            .toList(growable: false),
        clearBusy: true,
        feedbackMessage: stillSelected
            ? (nextEnabled
                ? 'Enabled "${updated.name ?? serverId}".'
                : 'Disabled "${updated.name ?? serverId}".')
            : null,
      );
      _log('mcp_server_toggled', msg: 'mcp server enabled state updated');
    } catch (err) {
      if (!ref.mounted) return;
      final stillSelected = state.selectedServerId == serverId;
      state = state.copyWith(
        clearBusy: true,
        errorMessage: stillSelected ? _formatError(err) : null,
      );
    }
  }

  Future<void> setToolPolicy(
    String toolName,
    McpToolPolicyEnum policy,
  ) async {
    final serverId = state.selectedServerId;
    if (serverId == null || state.isBusy) return;

    state = state.copyWith(
      busyAction: 'policy:$toolName',
      clearError: true,
      clearFeedback: true,
    );
    try {
      final updatedServer =
          await ref.read(mcpServersGatewayProvider).putToolPolicy(
                serverId,
                toolName,
                policy,
                idempotencyKey: resolveIdempotencyKey(null),
              );
      if (!ref.mounted) return;
      final stillSelected = state.selectedServerId == serverId;
      final updatedTools = stillSelected
          ? state.tools
              .map(
                (t) => t.name == toolName ? t.copyWith(policy: policy) : t,
              )
              .toList(growable: false)
          : null;
      state = state.copyWith(
        servers: state.servers
            .map((s) => s.id == updatedServer.id ? updatedServer : s)
            .toList(growable: false),
        tools: updatedTools,
        clearBusy: true,
        feedbackMessage: stillSelected
            ? 'Policy for "$toolName" set to ${policy.value}.'
            : null,
      );
      _log('mcp_tool_policy_updated', msg: 'mcp tool policy updated');
    } catch (err) {
      if (!ref.mounted) return;
      final stillSelected = state.selectedServerId == serverId;
      state = state.copyWith(
        clearBusy: true,
        errorMessage: stillSelected ? _formatError(err) : null,
      );
    }
  }

  /// CR-009: Records a `force_browser` domain routing policy so future tasks on
  /// [domain] skip MCP and execute via the browser instead.
  Future<void> denyAndForceBrowser({
    required String domain,
    String? connectorName,
  }) async {
    final trimmed = domain.trim().toLowerCase();
    if (trimmed.isEmpty || state.isBusy) {
      if (trimmed.isEmpty) {
        state = state.copyWith(
          errorMessage: 'Enter a domain to set force_browser routing.',
        );
      }
      return;
    }

    state = state.copyWith(
      busyAction: 'force-browser',
      clearError: true,
      clearFeedback: true,
    );
    try {
      final saved =
          await ref.read(mcpServersGatewayProvider).putDomainRoutingPolicy(
                PutIntegrationDomainPolicyRequest(
                  domain: trimmed,
                  routingMode:
                      PutIntegrationDomainPolicyRequestRoutingModeEnum
                          .forceBrowser,
                  deniedConnectors: connectorName != null &&
                          connectorName.trim().isNotEmpty
                      ? <String>[connectorName.trim()]
                      : null,
                  reason: 'Denied MCP server; forced browser routing via S14.',
                ),
                idempotencyKey: resolveIdempotencyKey(null),
              );
      if (!ref.mounted) return;

      final nextPolicies = <IntegrationDomainPolicy>[];
      var replaced = false;
      for (final p in state.domainPolicies) {
        if (p.domain.toLowerCase() == saved.domain.toLowerCase()) {
          nextPolicies.add(saved);
          replaced = true;
        } else {
          nextPolicies.add(p);
        }
      }
      if (!replaced) {
        nextPolicies.insert(0, saved);
      }

      state = state.copyWith(
        domainPolicies: List<IntegrationDomainPolicy>.unmodifiable(nextPolicies),
        clearBusy: true,
        feedbackMessage:
            'Saved force_browser policy for ${saved.domain}; future runs use browser.',
      );
      _log(
        'mcp_domain_force_browser_saved',
        msg: 'domain routing policy set to force_browser',
      );
    } catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        clearBusy: true,
        errorMessage: _formatError(err),
      );
    }
  }

  String? _pickSelectedId(List<McpServer> servers, String? preferredId) {
    if (servers.isEmpty) return null;
    if (preferredId != null && servers.any((s) => s.id == preferredId)) {
      return preferredId;
    }
    return servers.first.id;
  }

  void _log(
    String outcome, {
    required String msg,
    String level = 'info',
  }) {
    final buildInfo = ref.read(buildInfoProvider);
    final auth = ref.read(authStateProvider);
    ref.read(hugoShellLoggerProvider).emit(
          HugoShellLogRecord(
            ts: DateTime.now().toUtc(),
            level: level,
            msg: msg,
            event: kMcpServersLogEvent,
            service: HugoShellLogRecord.serviceName,
            version: buildInfo.version,
            commit: buildInfo.commit,
            traceId: _hexId(16),
            spanId: _hexId(8),
            accountId: auth.accountId,
            botId: '',
            runId: '',
            outcome: outcome,
          ),
        );
  }

  String _hexId(int byteLength) {
    final buffer = StringBuffer();
    for (var i = 0; i < byteLength; i++) {
      buffer.write(_random.nextInt(256).toRadixString(16).padLeft(2, '0'));
    }
    return buffer.toString();
  }

  String _formatError(Object err) {
    if (err is HugoApiException) return err.message;
    return err.toString();
  }
}

final mcpServersControllerProvider =
    NotifierProvider.autoDispose<McpServersController, McpServersState>(
  McpServersController.new,
);
