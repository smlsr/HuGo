// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'mcp_parse_draft.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$McpParseDraftCWProxy {
  McpParseDraft name(String name);

  McpParseDraft transport(String transport);

  McpParseDraft command(String? command);

  McpParseDraft args(List<String>? args);

  McpParseDraft url(String? url);

  McpParseDraft runsOn(String? runsOn);

  McpParseDraft scope(String? scope);

  McpParseDraft envKeys(List<String>? envKeys);

  McpParseDraft headerKeys(List<String>? headerKeys);

  McpParseDraft missingFields(List<String>? missingFields);

  McpParseDraft warnings(List<String>? warnings);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `McpParseDraft(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// McpParseDraft(...).copyWith(id: 12, name: "My name")
  /// ````
  McpParseDraft call({
    String name,
    String transport,
    String? command,
    List<String>? args,
    String? url,
    String? runsOn,
    String? scope,
    List<String>? envKeys,
    List<String>? headerKeys,
    List<String>? missingFields,
    List<String>? warnings,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfMcpParseDraft.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfMcpParseDraft.copyWith.fieldName(...)`
class _$McpParseDraftCWProxyImpl implements _$McpParseDraftCWProxy {
  const _$McpParseDraftCWProxyImpl(this._value);

  final McpParseDraft _value;

  @override
  McpParseDraft name(String name) => this(name: name);

  @override
  McpParseDraft transport(String transport) => this(transport: transport);

  @override
  McpParseDraft command(String? command) => this(command: command);

  @override
  McpParseDraft args(List<String>? args) => this(args: args);

  @override
  McpParseDraft url(String? url) => this(url: url);

  @override
  McpParseDraft runsOn(String? runsOn) => this(runsOn: runsOn);

  @override
  McpParseDraft scope(String? scope) => this(scope: scope);

  @override
  McpParseDraft envKeys(List<String>? envKeys) => this(envKeys: envKeys);

  @override
  McpParseDraft headerKeys(List<String>? headerKeys) =>
      this(headerKeys: headerKeys);

  @override
  McpParseDraft missingFields(List<String>? missingFields) =>
      this(missingFields: missingFields);

  @override
  McpParseDraft warnings(List<String>? warnings) => this(warnings: warnings);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `McpParseDraft(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// McpParseDraft(...).copyWith(id: 12, name: "My name")
  /// ````
  McpParseDraft call({
    Object? name = const $CopyWithPlaceholder(),
    Object? transport = const $CopyWithPlaceholder(),
    Object? command = const $CopyWithPlaceholder(),
    Object? args = const $CopyWithPlaceholder(),
    Object? url = const $CopyWithPlaceholder(),
    Object? runsOn = const $CopyWithPlaceholder(),
    Object? scope = const $CopyWithPlaceholder(),
    Object? envKeys = const $CopyWithPlaceholder(),
    Object? headerKeys = const $CopyWithPlaceholder(),
    Object? missingFields = const $CopyWithPlaceholder(),
    Object? warnings = const $CopyWithPlaceholder(),
  }) {
    return McpParseDraft(
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String,
      transport: transport == const $CopyWithPlaceholder()
          ? _value.transport
          // ignore: cast_nullable_to_non_nullable
          : transport as String,
      command: command == const $CopyWithPlaceholder()
          ? _value.command
          // ignore: cast_nullable_to_non_nullable
          : command as String?,
      args: args == const $CopyWithPlaceholder()
          ? _value.args
          // ignore: cast_nullable_to_non_nullable
          : args as List<String>?,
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
      envKeys: envKeys == const $CopyWithPlaceholder()
          ? _value.envKeys
          // ignore: cast_nullable_to_non_nullable
          : envKeys as List<String>?,
      headerKeys: headerKeys == const $CopyWithPlaceholder()
          ? _value.headerKeys
          // ignore: cast_nullable_to_non_nullable
          : headerKeys as List<String>?,
      missingFields: missingFields == const $CopyWithPlaceholder()
          ? _value.missingFields
          // ignore: cast_nullable_to_non_nullable
          : missingFields as List<String>?,
      warnings: warnings == const $CopyWithPlaceholder()
          ? _value.warnings
          // ignore: cast_nullable_to_non_nullable
          : warnings as List<String>?,
    );
  }
}

extension $McpParseDraftCopyWith on McpParseDraft {
  /// Returns a callable class that can be used as follows: `instanceOfMcpParseDraft.copyWith(...)` or like so:`instanceOfMcpParseDraft.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$McpParseDraftCWProxy get copyWith => _$McpParseDraftCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

McpParseDraft _$McpParseDraftFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'McpParseDraft',
      json,
      ($checkedConvert) {
        $checkKeys(json, requiredKeys: const ['name', 'transport']);
        final val = McpParseDraft(
          name: $checkedConvert('name', (v) => v as String),
          transport: $checkedConvert('transport', (v) => v as String),
          command: $checkedConvert('command', (v) => v as String?),
          args: $checkedConvert(
            'args',
            (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
          ),
          url: $checkedConvert('url', (v) => v as String?),
          runsOn: $checkedConvert('runs_on', (v) => v as String?),
          scope: $checkedConvert('scope', (v) => v as String?),
          envKeys: $checkedConvert(
            'env_keys',
            (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
          ),
          headerKeys: $checkedConvert(
            'header_keys',
            (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
          ),
          missingFields: $checkedConvert(
            'missing_fields',
            (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
          ),
          warnings: $checkedConvert(
            'warnings',
            (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'runsOn': 'runs_on',
        'envKeys': 'env_keys',
        'headerKeys': 'header_keys',
        'missingFields': 'missing_fields',
      },
    );

Map<String, dynamic> _$McpParseDraftToJson(McpParseDraft instance) =>
    <String, dynamic>{
      'name': instance.name,
      'transport': instance.transport,
      'command': ?instance.command,
      'args': ?instance.args,
      'url': ?instance.url,
      'runs_on': ?instance.runsOn,
      'scope': ?instance.scope,
      'env_keys': ?instance.envKeys,
      'header_keys': ?instance.headerKeys,
      'missing_fields': ?instance.missingFields,
      'warnings': ?instance.warnings,
    };
