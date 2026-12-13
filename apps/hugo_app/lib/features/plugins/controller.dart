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

/// Normalizes a plugin name from `<namespace>/<slug>` (registry format) to bare
/// `<slug>` (installed plugin format validated by `bundle.ValidateName`).
String normalizePluginSlug(String rawName) {
  final trimmed = rawName.trim();
  final slash = trimmed.lastIndexOf('/');
  if (slash >= 0 && slash + 1 < trimmed.length) {
    return trimmed.substring(slash + 1);
  }
  return trimmed;
}

/// Builds the canonical backend snake_case permission snapshot expected by
/// `POST /api/v1/plugins/install` and `POST /api/v1/plugins/{name}/update`
/// (`sites`, `action_kinds`, `stdio_servers`, `secrets`, `skill_scripts`).
Map<String, Object?> buildSnakeCasePermissionSnapshot(Object? rawPermissions) {
  if (rawPermissions is! Map) return const <String, Object?>{};
  final map = Map<String, Object?>.from(rawPermissions);
  final snapshot = <String, Object?>{};

  List<String> stringList(Object? raw) {
    if (raw is! List) return const <String>[];
    return raw
        .map((e) {
          if (e is Map) {
            return (e['name'] ?? e['label'] ?? '').toString().trim();
          }
          return e.toString().trim();
        })
        .where((s) => s.isNotEmpty)
        .toList(growable: false);
  }

  final sites = stringList(map['sites']);
  if (sites.isNotEmpty) snapshot['sites'] = sites;

  final actionKinds = stringList(map['action_kinds'] ?? map['actionKinds']);
  if (actionKinds.isNotEmpty) snapshot['action_kinds'] = actionKinds;

  final stdioServers = stringList(map['stdio_servers'] ?? map['stdioServers']);
  if (stdioServers.isNotEmpty) snapshot['stdio_servers'] = stdioServers;

  final secrets = stringList(map['secrets']);
  if (secrets.isNotEmpty) snapshot['secrets'] = secrets;

  final rawScripts = map['skill_scripts'] ?? map['skillScripts'];
  if (rawScripts is List) {
    final normalizedScripts = <Map<String, Object?>>[];
    for (final entry in rawScripts) {
      if (entry is Map) {
        final sha = (entry['sha256'] ?? '').toString().trim();
        if (sha.isEmpty) continue;
        normalizedScripts.add(<String, Object?>{
          if (entry['skill'] != null) 'skill': entry['skill'].toString().trim(),
          if (entry['script'] != null)
            'script': entry['script'].toString().trim(),
          'sha256': sha,
        });
      }
    }
    if (normalizedScripts.isNotEmpty) {
      snapshot['skill_scripts'] = normalizedScripts;
    }
  }

  return snapshot;
}

/// Extracts human-readable [HugoPluginPermission] rows from a plugin's
/// `permissions` or persisted `consent` payload (supporting both snake_case
/// backend keys and camelCase registry keys). When [baselineNames] is non-null
/// (an update diff, even if the installed plugin previously consented to zero
/// permissions), any permission not in [baselineNames] is flagged `isNew`.
List<HugoPluginPermission> extractPluginPermissions(
  Object? rawPermissions, {
  Set<String>? baselineNames,
}) {
  if (rawPermissions is! Map) return const <HugoPluginPermission>[];
  final out = <HugoPluginPermission>[];
  final map = Map<String, Object?>.from(rawPermissions);
  bool isNewPermission(String name) =>
      baselineNames != null && !baselineNames.contains(name);

  final actions = map['action_kinds'] ?? map['actionKinds'];
  if (actions is List) {
    for (final act in actions) {
      final value = act.toString().trim();
      if (value.isEmpty) continue;
      final name = 'action:$value';
      out.add(
        HugoPluginPermission(
          name: name,
          description: 'Allows plugin tools to perform "$value" actions.',
          isNew: isNewPermission(name),
        ),
      );
    }
  }

  final sites = map['sites'];
  if (sites is List) {
    for (final site in sites) {
      final value = site.toString().trim();
      if (value.isEmpty) continue;
      final name = 'site:$value';
      out.add(
        HugoPluginPermission(
          name: name,
          description: 'Network or browser access to $value.',
          isNew: isNewPermission(name),
        ),
      );
    }
  }

  final secrets = map['secrets'];
  if (secrets is List) {
    for (final secret in secrets) {
      if (secret is Map) {
        final key = (secret['name'] ?? secret['label'] ?? 'secret')
            .toString()
            .trim();
        final label = (secret['label'] ?? key).toString().trim();
        final name = 'secret:$key';
        out.add(
          HugoPluginPermission(
            name: name,
            description: 'Requests user-configured secret "$label".',
            isNew: isNewPermission(name),
          ),
        );
      } else {
        final value = secret.toString().trim();
        if (value.isEmpty) continue;
        final name = 'secret:$value';
        out.add(
          HugoPluginPermission(
            name: name,
            description: 'Requests configured secret "$value".',
            isNew: isNewPermission(name),
          ),
        );
      }
    }
  }

  final stdio = map['stdio_servers'] ?? map['stdioServers'];
  if (stdio is List) {
    for (final srv in stdio) {
      final value = (srv is Map
              ? (srv['name'] ?? srv['label'] ?? '')
              : srv)
          .toString()
          .trim();
      if (value.isEmpty) continue;
      final name = 'stdio:$value';
      out.add(
        HugoPluginPermission(
          name: name,
          description: 'Launches local stdio MCP server "$value".',
          isNew: isNewPermission(name),
        ),
      );
    }
  }

  final scripts = map['skill_scripts'] ?? map['skillScripts'];
  if (scripts is List) {
    for (final entry in scripts) {
      if (entry is! Map) continue;
      final skill = (entry['skill'] ?? '').toString().trim();
      final script = (entry['script'] ?? '').toString().trim();
      final sha = (entry['sha256'] ?? '')
          .toString()
          .trim()
          .toLowerCase()
          .replaceFirst('sha256:', '');
      if (sha.isEmpty) continue;
      final shortSha = sha.length > 12 ? sha.substring(0, 12) : sha;
      final name = 'script:$skill/$script@$shortSha';
      out.add(
        HugoPluginPermission(
          name: name,
          description: 'Executes skill script $skill/$script@$shortSha.',
          isNew: isNewPermission(name),
        ),
      );
    }
  }

  return List<HugoPluginPermission>.unmodifiable(out);
}

Set<String> extractConsentedPermissionNames(Object? consentPayload) {
  if (consentPayload is! Map) return const <String>{};
  final map = Map<String, Object?>.from(consentPayload);
  final topLevel = extractPluginPermissions(map).map((p) => p.name).toSet();
  final rawPerms = map['permissions'];
  if (rawPerms is Map) {
    topLevel.addAll(extractPluginPermissions(rawPerms).map((p) => p.name));
  } else if (rawPerms is List) {
    topLevel.addAll(rawPerms.map((e) => e.toString()));
  }
  return topLevel;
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
    this.signatureOk = true,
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
  final bool signatureOk;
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

  bool isInstalled(String pluginName) {
    final target = normalizePluginSlug(pluginName);
    return installed.any(
      (p) => p.name != null && normalizePluginSlug(p.name!) == target,
    );
  }

  PluginInstall? findInstalled(String pluginName) {
    final target = normalizePluginSlug(pluginName);
    for (final item in installed) {
      if (item.name != null && normalizePluginSlug(item.name!) == target) {
        return item;
      }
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
      final isEmpty =
          installed.isEmpty && registry.isEmpty && state.searchQuery.trim().isEmpty;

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
        status: (state.installed.isEmpty &&
                results.isEmpty &&
                query.trim().isEmpty)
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

      final targetVersion = (detail.latestVersion ??
              detail.version ??
              plugin.latestVersion ??
              plugin.version ??
              '')
          .trim();
      if (targetVersion.isEmpty) {
        state = state.copyWith(
          clearBusy: true,
          errorMessage: 'Plugin $name has no installable version metadata.',
        );
        return;
      }
      RegistryVersionSummary? summary;
      var targetRevoked = false;
      for (final ver in detail.versions ?? const <RegistryVersionSummary>[]) {
        if (ver.version == targetVersion) {
          if (ver.revoked) {
            targetRevoked = true;
          } else {
            summary = ver;
          }
          break;
        }
      }
      if (targetRevoked || detail.revoked == true) {
        state = state.copyWith(
          clearBusy: true,
          errorMessage:
              'Version $targetVersion of $name has been revoked and cannot be installed.',
        );
        return;
      }
      final rawPerms =
          summary?.permissions ?? detail.permissions ?? plugin.permissions;
      final permissions = extractPluginPermissions(rawPerms);
      final digest =
          (summary?.digest ?? detail.digest ?? plugin.digest ?? '').trim();
      if (digest.isEmpty) {
        state = state.copyWith(
          clearBusy: true,
          errorMessage:
              'Plugin $name v$targetVersion is missing a verifiable bundle digest.',
        );
        return;
      }
      final sig = _targetSignature(
        detail,
        summary,
        targetVersion,
        fallback: plugin,
      );
      final sigOk = _signatureOk(sig);

      state = state.copyWith(
        pendingConsent: PendingPluginConsent(
          pluginName: normalizePluginSlug(name),
          version: targetVersion,
          publisher: detail.namespace ?? plugin.namespace ?? 'registry',
          digest: digest,
          permissions: permissions,
          rawPermissions: rawPerms,
          isUpdate: false,
          signature: sig,
          signatureOk: sigOk,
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

  String? _targetSignature(
    RegistryPlugin detail,
    RegistryVersionSummary? summary,
    String targetVersion, {
    RegistryPlugin? fallback,
  }) {
    if (summary != null) return summary.signature;
    if (detail.version == targetVersion) return detail.signature;
    if (fallback != null && fallback.version == targetVersion) {
      return fallback.signature;
    }
    return null;
  }

  bool _signatureOk(String? sig) => sig != null && sig.trim().isNotEmpty;

  Future<RegistryPlugin> _fetchRegistryDetailForInstalled(
    PluginsGateway gateway,
    PluginInstall installed,
  ) async {
    final name = installed.name ?? '';
    final slug = normalizePluginSlug(name);
    final publisher = installed.publisher?.trim() ?? '';
    if (!name.contains('/') && publisher.isNotEmpty) {
      try {
        return await gateway.getRegistryPlugin('$publisher/$slug');
      } catch (_) {
        // Fall back to matching registry result or bare name.
      }
    }
    for (final candidate in state.registryResults) {
      if (candidate.name != null &&
          normalizePluginSlug(candidate.name!) == slug) {
        return gateway.getRegistryPlugin(candidate.name!);
      }
    }
    return gateway.getRegistryPlugin(name);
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
      final detail = await _fetchRegistryDetailForInstalled(gateway, installed);
      if (!ref.mounted) return;

      final targetVersion =
          (detail.latestVersion ?? detail.version ?? '').trim();
      if (targetVersion.isEmpty) {
        state = state.copyWith(
          clearBusy: true,
          errorMessage: 'No update version metadata available for $name.',
        );
        return;
      }
      RegistryVersionSummary? summary;
      var targetRevoked = false;
      for (final ver in detail.versions ?? const <RegistryVersionSummary>[]) {
        if (ver.version == targetVersion) {
          if (ver.revoked) {
            targetRevoked = true;
          } else {
            summary = ver;
          }
          break;
        }
      }
      if (targetRevoked || detail.revoked == true) {
        state = state.copyWith(
          clearBusy: true,
          errorMessage:
              'Version $targetVersion of $name has been revoked and cannot be installed.',
        );
        return;
      }

      final digest = (summary?.digest ?? detail.digest ?? '').trim();
      if (digest.isEmpty) {
        state = state.copyWith(
          clearBusy: true,
          errorMessage:
              'Update $name v$targetVersion is missing a verifiable bundle digest.',
        );
        return;
      }

      final baseline = extractConsentedPermissionNames(installed.consent);
      final rawPerms = summary?.permissions ?? detail.permissions;
      final diffPermissions = extractPluginPermissions(
        rawPerms,
        baselineNames: baseline,
      );
      final sig = _targetSignature(detail, summary, targetVersion);
      final sigOk = _signatureOk(sig);

      state = state.copyWith(
        pendingConsent: PendingPluginConsent(
          pluginName: normalizePluginSlug(name),
          version: targetVersion,
          publisher: detail.namespace ?? installed.publisher ?? 'registry',
          digest: digest,
          permissions: diffPermissions,
          rawPermissions: rawPerms,
          isUpdate: true,
          previousVersion: installed.version,
          signature: sig,
          signatureOk: sigOk,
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
    final installName = normalizePluginSlug(pending.pluginName);
    final permSnapshot = buildSnakeCasePermissionSnapshot(pending.rawPermissions);
    final consentPayload = <String, Object?>{
      'granted': true,
      'digest': pending.digest,
      ...permSnapshot,
    };
    final payload = <String, Object?>{
      'name': installName,
      'version': pending.version,
      'digest': pending.digest,
      'publisher': pending.publisher,
      'signature_ok': pending.signatureOk,
      if (pending.signature != null) 'signature': pending.signature,
      if (pending.isUpdate) 'permissions': permSnapshot,
      'consent': consentPayload,
    };

    try {
      final gateway = ref.read(pluginsGatewayProvider);
      final PluginInstall result = pending.isUpdate
          ? await gateway.updatePlugin(
              installName,
              payload,
              idempotencyKey: resolveIdempotencyKey(null),
            )
          : await gateway.installPlugin(
              payload,
              idempotencyKey: resolveIdempotencyKey(null),
            );
      if (!ref.mounted) return;

      final resultSlug = normalizePluginSlug(result.name ?? installName);
      final nextInstalled = <PluginInstall>[];
      var replaced = false;
      for (final item in state.installed) {
        if (item.name != null && normalizePluginSlug(item.name!) == resultSlug) {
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
            ? 'Updated $installName to v${pending.version}.'
            : 'Installed $installName v${pending.version}.',
      );
      _log(
        pending.isUpdate ? 'plugin_updated' : 'plugin_installed',
        msg: pending.isUpdate ? 'plugin updated' : 'plugin installed',
      );
    } catch (err) {
      if (ref.mounted) {
        state = state.copyWith(
          clearBusy: true,
          errorMessage: _formatError(err),
        );
      }
      rethrow;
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
            normalizePluginSlug(name),
            idempotencyKey: resolveIdempotencyKey(null),
          );
      if (!ref.mounted) return;

      final targetSlug = normalizePluginSlug(name);
      final remaining = state.installed
          .where((p) => p.name == null || normalizePluginSlug(p.name!) != targetSlug)
          .toList(growable: false);
      state = state.copyWith(
        status: (remaining.isEmpty &&
                state.registryResults.isEmpty &&
                state.searchQuery.trim().isEmpty)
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
