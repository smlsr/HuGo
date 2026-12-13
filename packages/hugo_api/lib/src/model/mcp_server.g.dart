// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'mcp_server.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$McpServerCWProxy {
  McpServer id(String? id);

  McpServer name(String? name);

  McpServer transport(String? transport);

  McpServer command(String? command);

  McpServer args(Object? args);

  McpServer url(String? url);

  McpServer runsOn(String? runsOn);

  McpServer scope(String? scope);

  McpServer source_(String? source_);

  McpServer enabled(bool? enabled);

  McpServer sampling(bool? sampling);

  McpServer tools(Object? tools);

  McpServer health(String? health);

  McpServer version(int? version);

  McpServer envKeys(List<String>? envKeys);

  McpServer headerKeys(List<String>? headerKeys);

  McpServer oauthConnected(bool? oauthConnected);

  McpServer queued(bool? queued);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `McpServer(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// McpServer(...).copyWith(id: 12, name: "My name")
  /// ````
  McpServer call({
    String? id,
    String? name,
    String? transport,
    String? command,
    Object? args,
    String? url,
    String? runsOn,
    String? scope,
    String? source_,
    bool? enabled,
    bool? sampling,
    Object? tools,
    String? health,
    int? version,
    List<String>? envKeys,
    List<String>? headerKeys,
    bool? oauthConnected,
    bool? queued,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfMcpServer.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfMcpServer.copyWith.fieldName(...)`
class _$McpServerCWProxyImpl implements _$McpServerCWProxy {
  const _$McpServerCWProxyImpl(this._value);

  final McpServer _value;

  @override
  McpServer id(String? id) => this(id: id);

  @override
  McpServer name(String? name) => this(name: name);

  @override
  McpServer transport(String? transport) => this(transport: transport);

  @override
  McpServer command(String? command) => this(command: command);

  @override
  McpServer args(Object? args) => this(args: args);

  @override
  McpServer url(String? url) => this(url: url);

  @override
  McpServer runsOn(String? runsOn) => this(runsOn: runsOn);

  @override
  McpServer scope(String? scope) => this(scope: scope);

  @override
  McpServer source_(String? source_) => this(source_: source_);

  @override
  McpServer enabled(bool? enabled) => this(enabled: enabled);

  @override
  McpServer sampling(bool? sampling) => this(sampling: sampling);

  @override
  McpServer tools(Object? tools) => this(tools: tools);

  @override
  McpServer health(String? health) => this(health: health);

  @override
  McpServer version(int? version) => this(version: version);

  @override
  McpServer envKeys(List<String>? envKeys) => this(envKeys: envKeys);

  @override
  McpServer headerKeys(List<String>? headerKeys) =>
      this(headerKeys: headerKeys);

  @override
  McpServer oauthConnected(bool? oauthConnected) =>
      this(oauthConnected: oauthConnected);

  @override
  McpServer queued(bool? queued) => this(queued: queued);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `McpServer(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// McpServer(...).copyWith(id: 12, name: "My name")
  /// ````
  McpServer call({
    Object? id = const $CopyWithPlaceholder(),
    Object? name = const $CopyWithPlaceholder(),
    Object? transport = const $CopyWithPlaceholder(),
    Object? command = const $CopyWithPlaceholder(),
    Object? args = const $CopyWithPlaceholder(),
    Object? url = const $CopyWithPlaceholder(),
    Object? runsOn = const $CopyWithPlaceholder(),
    Object? scope = const $CopyWithPlaceholder(),
    Object? source_ = const $CopyWithPlaceholder(),
    Object? enabled = const $CopyWithPlaceholder(),
    Object? sampling = const $CopyWithPlaceholder(),
    Object? tools = const $CopyWithPlaceholder(),
    Object? health = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
    Object? envKeys = const $CopyWithPlaceholder(),
    Object? headerKeys = const $CopyWithPlaceholder(),
    Object? oauthConnected = const $CopyWithPlaceholder(),
    Object? queued = const $CopyWithPlaceholder(),
  }) {
    return McpServer(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String?,
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String?,
      transport: transport == const $CopyWithPlaceholder()
          ? _value.transport
          // ignore: cast_nullable_to_non_nullable
          : transport as String?,
      command: command == const $CopyWithPlaceholder()
          ? _value.command
          // ignore: cast_nullable_to_non_nullable
          : command as String?,
      args: args == const $CopyWithPlaceholder()
          ? _value.args
          // ignore: cast_nullable_to_non_nullable
          : args as Object?,
      url: url == const $CopyWithPlaceholder()
          ? _value.url
          // ignore: cast_nullable_to_non_nullable
          : url as String?,
      runsOn: runsOn == const $CopyWithPlaceholder()
          ? _value.runsOn
          // ignore: cast_nullable_to_non_nullable
          : runsOn as String?,
      scope: scope == const $CopyWithPlaceholder()
          ? _value.scope
          // ignore: cast_nullable_to_non_nullable
          : scope as String?,
      source_: source_ == const $CopyWithPlaceholder()
          ? _value.source_
          // ignore: cast_nullable_to_non_nullable
          : source_ as String?,
      enabled: enabled == const $CopyWithPlaceholder()
          ? _value.enabled
          // ignore: cast_nullable_to_non_nullable
          : enabled as bool?,
      sampling: sampling == const $CopyWithPlaceholder()
          ? _value.sampling
          // ignore: cast_nullable_to_non_nullable
          : sampling as bool?,
      tools: tools == const $CopyWithPlaceholder()
          ? _value.tools
          // ignore: cast_nullable_to_non_nullable
          : tools as Object?,
      health: health == const $CopyWithPlaceholder()
          ? _value.health
          // ignore: cast_nullable_to_non_nullable
          : health as String?,
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as int?,
      envKeys: envKeys == const $CopyWithPlaceholder()
          ? _value.envKeys
          // ignore: cast_nullable_to_non_nullable
          : envKeys as List<String>?,
      headerKeys: headerKeys == const $CopyWithPlaceholder()
          ? _value.headerKeys
          // ignore: cast_nullable_to_non_nullable
          : headerKeys as List<String>?,
      oauthConnected: oauthConnected == const $CopyWithPlaceholder()
          ? _value.oauthConnected
          // ignore: cast_nullable_to_non_nullable
          : oauthConnected as bool?,
      queued: queued == const $CopyWithPlaceholder()
          ? _value.queued
          // ignore: cast_nullable_to_non_nullable
          : queued as bool?,
    );
  }
}

extension $McpServerCopyWith on McpServer {
  /// Returns a callable class that can be used as follows: `instanceOfMcpServer.copyWith(...)` or like so:`instanceOfMcpServer.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$McpServerCWProxy get copyWith => _$McpServerCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

McpServer _$McpServerFromJson(Map<String, dynamic> json) => $checkedCreate(
  'McpServer',
  json,
  ($checkedConvert) {
    final val = McpServer(
      id: $checkedConvert('id', (v) => v as String?),
      name: $checkedConvert('name', (v) => v as String?),
      transport: $checkedConvert('transport', (v) => v as String?),
      command: $checkedConvert('command', (v) => v as String?),
      args: $checkedConvert('args', (v) => v),
      url: $checkedConvert('url', (v) => v as String?),
      runsOn: $checkedConvert('runs_on', (v) => v as String?),
      scope: $checkedConvert('scope', (v) => v as String?),
      source_: $checkedConvert('source', (v) => v as String?),
      enabled: $checkedConvert('enabled', (v) => v as bool?),
      sampling: $checkedConvert('sampling', (v) => v as bool?),
      tools: $checkedConvert('tools', (v) => v),
      health: $checkedConvert('health', (v) => v as String?),
      version: $checkedConvert('version', (v) => (v as num?)?.toInt()),
      envKeys: $checkedConvert(
        'env_keys',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      headerKeys: $checkedConvert(
        'header_keys',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      oauthConnected: $checkedConvert('oauth_connected', (v) => v as bool?),
      queued: $checkedConvert('queued', (v) => v as bool?),
    );
    return val;
  },
  fieldKeyMap: const {
    'runsOn': 'runs_on',
    'source_': 'source',
    'envKeys': 'env_keys',
    'headerKeys': 'header_keys',
    'oauthConnected': 'oauth_connected',
  },
);

Map<String, dynamic> _$McpServerToJson(McpServer instance) => <String, dynamic>{
  'id': ?instance.id,
  'name': ?instance.name,
  'transport': ?instance.transport,
  'command': ?instance.command,
  'args': ?instance.args,
  'url': ?instance.url,
  'runs_on': ?instance.runsOn,
  'scope': ?instance.scope,
  'source': ?instance.source_,
  'enabled': ?instance.enabled,
  'sampling': ?instance.sampling,
  'tools': ?instance.tools,
  'health': ?instance.health,
  'version': ?instance.version,
  'env_keys': ?instance.envKeys,
  'header_keys': ?instance.headerKeys,
  'oauth_connected': ?instance.oauthConnected,
  'queued': ?instance.queued,
};
