import 'dart:async';
import 'dart:math';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_chat/hugo_chat.dart';
import 'package:meta/meta.dart';

import '../../app/auth_state.dart';
import '../../app/logging.dart';
import '../../app/screen_state.dart';
import '../../data/api_provider.dart';
import '../../data/repos/repo_result.dart';
import '../../platform/build_info.dart';

/// Structured telemetry event name for `FL-PLUGINS`.
const String kPluginsLogEvent = 'fl.fl_plugins';

/// Typed gateway wrapping generated [PluginsApi] and [RegistryApi].
abstract interface class PluginsGateway {
  Future<List<PluginInstall>> listInstalledPlugins();
  Future<PluginInstall> getInstalledPlugin(String name);
  Future<PluginInstall> installPlugin(
    Map<String, Object?> body, {
    String? idempotencyKey,
  });
  Future<PluginInstall> updatePlugin(
    String name,
    Map<String, Object?> body, {
    String? idempotencyKey,
  });
  Future<void> uninstallPlugin(String name, {String? idempotencyKey});
  Future<List<RegistryPlugin>> searchRegistry({
    String? query,
    RegistryListing? listing,
  });
  Future<RegistryPlugin> getRegistryPlugin(String name);
  Future<List<RegistryPlugin>> listRegistryVersions(String name);
}

class ApiPluginsGateway implements PluginsGateway {
  ApiPluginsGateway({required HugoApi api})
      : _pluginsApi = api.getPluginsApi(),
        _registryApi = api.getRegistryApi();

  final PluginsApi _pluginsApi;
  final RegistryApi _registryApi;

  @override
  Future<List<PluginInstall>> listInstalledPlugins() async {
    try {
      final resp = await _pluginsApi.listInstalledPlugins();
      return List<PluginInstall>.unmodifiable(
        resp.data?.items ?? const <PluginInstall>[],
      );
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<PluginInstall> getInstalledPlugin(String name) async {
    try {
      final resp = await _pluginsApi.getInstalledPlugin(name: name);
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<PluginInstall> installPlugin(
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _pluginsApi.installPlugin(
        requestBody: body,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<PluginInstall> updatePlugin(
    String name,
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _pluginsApi.updatePlugin(
        name: name,
        requestBody: body,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<void> uninstallPlugin(String name, {String? idempotencyKey}) async {
    try {
      await _pluginsApi.uninstallPlugin(
        name: name,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<List<RegistryPlugin>> searchRegistry({
    String? query,
    RegistryListing? listing,
  }) async {
    try {
      final resp = await _registryApi.searchRegistry(
        q: (query != null && query.trim().isNotEmpty) ? query.trim() : null,
        listing: listing,
      );
      return List<RegistryPlugin>.unmodifiable(
        resp.data?.items ?? const <RegistryPlugin>[],
      );
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<RegistryPlugin> getRegistryPlugin(String name) async {
    try {
      final resp = await _registryApi.getRegistryPlugin(name: name);
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<List<RegistryPlugin>> listRegistryVersions(String name) async {
    try {
      final resp = await _registryApi.listRegistryVersions(name: name);
      return List<RegistryPlugin>.unmodifiable(
        resp.data?.items ?? const <RegistryPlugin>[],
      );
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }
}

final pluginsGatewayProvider = Provider<PluginsGateway>(
  (ref) => ApiPluginsGateway(api: ref.watch(hugoApiProvider)),
);

/// Extracts human-readable [HugoPluginPermission] rows from a plugin's
/// `permissions` payload (and optionally flags permissions not in [baseline]).
List<HugoPluginPermission> extractPluginPermissions(
  Object? rawPermissions, {
  Set<String> baselineNames = const <String>{},
}) {
  if (rawPermissions is! Map) return const <HugoPluginPermission>[];
  final out = <HugoPluginPermission>[];
  final map = Map<String, Object?>.from(rawPermissions);

  final actions = map['actionKinds'];
  if (actions is List) {
    for (final act in actions) {
      final name = 'action:${act.toString()}';
      out.add(
        HugoPluginPermission(
          name: name,
          description: 'Allows plugin tools to perform "$act" actions.',
          isNew: baselineNames.isNotEmpty && !baselineNames.contains(name),
        ),
      );
    }
  }

  final sites = map['sites'];
  if (sites is List) {
    for (final site in sites) {
      final name = 'site:${site.toString()}';
      out.add(
        HugoPluginPermission(
          name: name,
          description: 'Network or browser access to $site.',
          isNew: baselineNames.isNotEmpty && !baselineNames.contains(name),
        ),
      );
    }
  }

  final secrets = map['secrets'];
  if (secrets is List) {
    for (final secret in secrets) {
      if (secret is Map) {
        final key = (secret['name'] ?? secret['label'] ?? 'secret').toString();
        final label = (secret['label'] ?? key).toString();
        final name = 'secret:$key';
        out.add(
          HugoPluginPermission(
            name: name,
            description: 'Requests user-configured secret "$label".',
            isNew: baselineNames.isNotEmpty && !baselineNames.contains(name),
          ),
        );
      } else {
        final name = 'secret:${secret.toString()}';
        out.add(
          HugoPluginPermission(
            name: name,
            description: 'Requests configured secret.',
            isNew: baselineNames.isNotEmpty && !baselineNames.contains(name),
          ),
        );
      }
    }
  }

  final stdio = map['stdioServers'];
  if (stdio is List) {
    for (final srv in stdio) {
      final name = 'stdio:${srv.toString()}';
      out.add(
        HugoPluginPermission(
          name: name,
          description: 'Launches local stdio MCP server "$srv".',
          isNew: baselineNames.isNotEmpty && !baselineNames.contains(name),
        ),
      );
    }
  }

  return List<HugoPluginPermission>.unmodifiable(out);
}

Set<String> extractConsentedPermissionNames(Object? consentPayload) {
  if (consentPayload is! Map) return const <String>{};
  final map = Map<String, Object?>.from(consentPayload);
  final rawPerms = map['permissions'];
  if (rawPerms is Map) {
    return extractPluginPermissions(rawPerms).map((p) => p.name).toSet();
  }
  if (rawPerms is List) {
    return rawPerms.map((e) => e.toString()).toSet();
  }
  return const <String>{};
}

/// Pending consent card data for install or update (`S13`).
@immutable
class PendingPluginConsent {
  const PendingPluginConsent({
    required this.pluginName,
    required this.version,
    required this.publisher,
    required this.digest,
    required this.permissions,
    required this.rawPermissions,
    this.isUpdate = false,
    this.previousVersion,
    this.signature,
  });

  final String pluginName;
  final String version;
  final String publisher;
  final String digest;
  final List<HugoPluginPermission> permissions;
  final Object? rawPermissions;
  final bool isUpdate;
  final String? previousVersion;
  final String? signature;
}

/// Immutable view state for `S13` Plugins and registry (`FL-PLUGINS`).
@immutable
class PluginsState {
  const PluginsState({
    this.status = HugoScreenStatus.loading,
    this.installed = const <PluginInstall>[],
    this.registryResults = const <RegistryPlugin>[],
    this.searchQuery = '',
    this.pendingConsent,
    this.busyAction,
    this.feedbackMessage,
    this.errorMessage,
  });

  final HugoScreenStatus status;
  final List<PluginInstall> installed;
  final List<RegistryPlugin> registryResults;
  final String searchQuery;
  final PendingPluginConsent? pendingConsent;
  final String? busyAction;
  final String? feedbackMessage;
  final String? errorMessage;

  bool get isBusy => busyAction != null;

  bool isInstalled(String pluginName) =>
      installed.any((p) => p.name == pluginName);

  PluginInstall? findInstalled(String pluginName) {
    for (final item in installed) {
      if (item.name == pluginName) return item;
    }
    return null;
  }

  PluginsState copyWith({
    HugoScreenStatus? status,
    List<PluginInstall>? installed,
    List<RegistryPlugin>? registryResults,
    String? searchQuery,
    PendingPluginConsent? pendingConsent,
    bool clearPendingConsent = false,
    String? busyAction,
    bool clearBusy = false,
    String? feedbackMessage,
    bool clearFeedback = false,
    String? errorMessage,
    bool clearError = false,
  }) {
    return PluginsState(
      status: status ?? this.status,
      installed: installed ?? this.installed,
      registryResults: registryResults ?? this.registryResults,
      searchQuery: searchQuery ?? this.searchQuery,
      pendingConsent: clearPendingConsent
          ? null
          : (pendingConsent ?? this.pendingConsent),
      busyAction: clearBusy ? null : (busyAction ?? this.busyAction),
      feedbackMessage: clearFeedback
          ? null
          : (feedbackMessage ?? this.feedbackMessage),
      errorMessage: clearError ? null : (errorMessage ?? this.errorMessage),
    );
  }
}

/// Riverpod controller backing `S13` Plugins and registry (`FL-PLUGINS`).
class PluginsController extends Notifier<PluginsState> {
  final Random _random = Random.secure();

  @override
  PluginsState build() {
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
            status: (state.installed.isEmpty && state.registryResults.isEmpty)
                ? HugoScreenStatus.empty
                : HugoScreenStatus.ready,
          );
        }
      },
    );

    Future<void>.microtask(() {
      if (ref.mounted) {
        unawaited(load());
      }
    });
    return const PluginsState(status: HugoScreenStatus.loading);
  }

  Future<void> load() async {
    state = state.copyWith(
      status: HugoScreenStatus.loading,
      clearError: true,
    );
    final gateway = ref.read(pluginsGatewayProvider);
    final connectivity = ref.read(connectivityStatusProvider);

    try {
      final results = await Future.wait<Object>(<Future<Object>>[
        gateway.listInstalledPlugins(),
        gateway.searchRegistry(query: state.searchQuery),
      ]);
      if (!ref.mounted) return;

      final installed = results[0] as List<PluginInstall>;
      final registry = results[1] as List<RegistryPlugin>;
      final isEmpty = installed.isEmpty && registry.isEmpty;

      final nextStatus = connectivity == ConnectivityStatus.offline
          ? HugoScreenStatus.offline
          : (isEmpty ? HugoScreenStatus.empty : HugoScreenStatus.ready);

      state = state.copyWith(
        status: nextStatus,
        installed: installed,
        registryResults: registry,
      );
      _log('plugins_loaded', msg: 'installed plugins and registry loaded');
    } catch (err) {
      if (!ref.mounted) return;
      final offline = isNetworkOfflineError(err) ||
          ref.read(connectivityStatusProvider) == ConnectivityStatus.offline;
      state = state.copyWith(
        status: offline ? HugoScreenStatus.offline : HugoScreenStatus.error,
        errorMessage: _formatError(err),
      );
      _log(
        offline ? 'plugins_load_offline' : 'plugins_load_error',
        level: 'warn',
        msg: 'failed to load plugins and registry',
      );
    }
  }

  void setSearchQuery(String query) {
    state = state.copyWith(searchQuery: query);
  }

  Future<void> searchRegistry([String? queryOverride]) async {
    final query = queryOverride ?? state.searchQuery;
    state = state.copyWith(
      searchQuery: query,
      busyAction: 'search',
      clearError: true,
    );
    try {
      final results =
          await ref.read(pluginsGatewayProvider).searchRegistry(query: query);
      if (!ref.mounted) return;
      state = state.copyWith(
        status: (state.installed.isEmpty && results.isEmpty)
            ? HugoScreenStatus.empty
            : HugoScreenStatus.ready,
        registryResults: results,
        clearBusy: true,
      );
      _log('registry_searched', msg: 'plugin registry search completed');
    } catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        clearBusy: true,
        errorMessage: _formatError(err),
      );
    }
  }

  Future<void> openInstallCard(RegistryPlugin plugin) async {
    final name = plugin.name;
    if (name == null || name.isEmpty || state.isBusy) return;
    if (plugin.revoked == true) {
      state = state.copyWith(
        errorMessage: 'Version ${plugin.version ?? ''} of $name has been revoked.',
      );
      return;
    }

    state = state.copyWith(
      busyAction: 'prepare-install:$name',
      clearError: true,
      clearFeedback: true,
    );
    try {
      final detail = await ref.read(pluginsGatewayProvider).getRegistryPlugin(name);
      if (!ref.mounted) return;

      final targetVersion = detail.latestVersion ??
          detail.version ??
          plugin.latestVersion ??
          plugin.version ??
          '1.0.0';
      RegistryVersionSummary? summary;
      for (final ver in detail.versions ?? const <RegistryVersionSummary>[]) {
        if (!ver.revoked && ver.version == targetVersion) {
          summary = ver;
          break;
        }
      }
      final rawPerms =
          summary?.permissions ?? detail.permissions ?? plugin.permissions;
      final permissions = extractPluginPermissions(rawPerms);
      final digest = summary?.digest ?? detail.digest ?? plugin.digest ?? '';

      state = state.copyWith(
        pendingConsent: PendingPluginConsent(
          pluginName: name,
          version: targetVersion,
          publisher: detail.namespace ?? plugin.namespace ?? 'registry',
          digest: digest,
          permissions: permissions,
          rawPermissions: rawPerms,
          isUpdate: false,
          signature: summary?.signature ?? detail.signature ?? plugin.signature,
        ),
        clearBusy: true,
      );
      _log('plugin_install_card_opened', msg: 'opened plugin install card');
    } catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        clearBusy: true,
        errorMessage: _formatError(err),
      );
    }
  }

  Future<void> openUpdateCard(PluginInstall installed) async {
    final name = installed.name;
    if (name == null || name.isEmpty || state.isBusy) return;

    state = state.copyWith(
      busyAction: 'prepare-update:$name',
      clearError: true,
      clearFeedback: true,
    );
    try {
      final gateway = ref.read(pluginsGatewayProvider);
      final detail = await gateway.getRegistryPlugin(name);
      if (!ref.mounted) return;

      final targetVersion =
          detail.latestVersion ?? detail.version ?? installed.version ?? '1.0.0';
      RegistryVersionSummary? summary;
      for (final ver in detail.versions ?? const <RegistryVersionSummary>[]) {
        if (!ver.revoked && ver.version == targetVersion) {
          summary = ver;
          break;
        }
      }

      final baseline = extractConsentedPermissionNames(installed.consent);
      final rawPerms = summary?.permissions ?? detail.permissions;
      final diffPermissions = extractPluginPermissions(
        rawPerms,
        baselineNames: baseline,
      );

      state = state.copyWith(
        pendingConsent: PendingPluginConsent(
          pluginName: name,
          version: targetVersion,
          publisher: detail.namespace ?? installed.publisher ?? 'registry',
          digest: summary?.digest ?? detail.digest ?? installed.digest ?? '',
          permissions: diffPermissions,
          rawPermissions: rawPerms,
          isUpdate: true,
          previousVersion: installed.version,
          signature: summary?.signature ?? detail.signature,
        ),
        clearBusy: true,
      );
      _log('plugin_update_diff_opened', msg: 'opened plugin update permission diff');
    } catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        clearBusy: true,
        errorMessage: _formatError(err),
      );
    }
  }

  void cancelPendingConsent() {
    state = state.copyWith(clearPendingConsent: true);
  }

  Future<void> confirmPendingConsent() async {
    final pending = state.pendingConsent;
    if (pending == null || state.isBusy) return;

    state = state.copyWith(
      busyAction: pending.isUpdate ? 'update' : 'install',
      clearError: true,
      clearFeedback: true,
    );
    final payload = <String, Object?>{
      'name': pending.pluginName,
      'version': pending.version,
      'digest': pending.digest,
      'publisher': pending.publisher,
      if (pending.signature != null) 'signature': pending.signature,
      'consent': <String, Object?>{
        'digest': pending.digest,
        'approved': true,
        if (pending.rawPermissions != null)
          'permissions': pending.rawPermissions,
      },
    };

    try {
      final gateway = ref.read(pluginsGatewayProvider);
      final PluginInstall result = pending.isUpdate
          ? await gateway.updatePlugin(
              pending.pluginName,
              payload,
              idempotencyKey: resolveIdempotencyKey(null),
            )
          : await gateway.installPlugin(
              payload,
              idempotencyKey: resolveIdempotencyKey(null),
            );
      if (!ref.mounted) return;

      final nextInstalled = <PluginInstall>[];
      var replaced = false;
      for (final item in state.installed) {
        if (item.name == result.name) {
          nextInstalled.add(result);
          replaced = true;
        } else {
          nextInstalled.add(item);
        }
      }
      if (!replaced) {
        nextInstalled.insert(0, result);
      }

      state = state.copyWith(
        status: HugoScreenStatus.ready,
        installed: List<PluginInstall>.unmodifiable(nextInstalled),
        clearPendingConsent: true,
        clearBusy: true,
        feedbackMessage: pending.isUpdate
            ? 'Updated ${pending.pluginName} to v${pending.version}.'
            : 'Installed ${pending.pluginName} v${pending.version}.',
      );
      _log(
        pending.isUpdate ? 'plugin_updated' : 'plugin_installed',
        msg: pending.isUpdate ? 'plugin updated' : 'plugin installed',
      );
    } catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        clearBusy: true,
        errorMessage: _formatError(err),
      );
    }
  }

  Future<void> removePlugin(PluginInstall plugin) async {
    final name = plugin.name;
    if (name == null || name.isEmpty || state.isBusy) return;

    state = state.copyWith(
      busyAction: 'remove:$name',
      clearError: true,
      clearFeedback: true,
    );
    try {
      await ref.read(pluginsGatewayProvider).uninstallPlugin(
            name,
            idempotencyKey: resolveIdempotencyKey(null),
          );
      if (!ref.mounted) return;

      final remaining = state.installed
          .where((p) => p.name != name)
          .toList(growable: false);
      state = state.copyWith(
        status: (remaining.isEmpty && state.registryResults.isEmpty)
            ? HugoScreenStatus.empty
            : HugoScreenStatus.ready,
        installed: remaining,
        clearBusy: true,
        feedbackMessage: 'Removed plugin "$name".',
      );
      _log('plugin_removed', msg: 'plugin uninstalled');
    } catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        clearBusy: true,
        errorMessage: _formatError(err),
      );
    }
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
            event: kPluginsLogEvent,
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

final pluginsControllerProvider =
    NotifierProvider.autoDispose<PluginsController, PluginsState>(
  PluginsController.new,
);
