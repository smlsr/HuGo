// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'mcp_tool.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$McpToolCWProxy {
  McpTool name(String name);

  McpTool description(String? description);

  McpTool policy(McpToolPolicyEnum policy);

  McpTool defaultPolicy(McpToolDefaultPolicyEnum? defaultPolicy);

  McpTool readOnly(bool? readOnly);

  McpTool destructive(bool? destructive);

  McpTool openWorld(bool? openWorld);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `McpTool(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// McpTool(...).copyWith(id: 12, name: "My name")
  /// ````
  McpTool call({
    String name,
    String? description,
    McpToolPolicyEnum policy,
    McpToolDefaultPolicyEnum? defaultPolicy,
    bool? readOnly,
    bool? destructive,
    bool? openWorld,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfMcpTool.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfMcpTool.copyWith.fieldName(...)`
class _$McpToolCWProxyImpl implements _$McpToolCWProxy {
  const _$McpToolCWProxyImpl(this._value);

  final McpTool _value;

  @override
  McpTool name(String name) => this(name: name);

  @override
  McpTool description(String? description) => this(description: description);

  @override
  McpTool policy(McpToolPolicyEnum policy) => this(policy: policy);

  @override
  McpTool defaultPolicy(McpToolDefaultPolicyEnum? defaultPolicy) =>
      this(defaultPolicy: defaultPolicy);

  @override
  McpTool readOnly(bool? readOnly) => this(readOnly: readOnly);

  @override
  McpTool destructive(bool? destructive) => this(destructive: destructive);

  @override
  McpTool openWorld(bool? openWorld) => this(openWorld: openWorld);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `McpTool(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// McpTool(...).copyWith(id: 12, name: "My name")
  /// ````
  McpTool call({
    Object? name = const $CopyWithPlaceholder(),
    Object? description = const $CopyWithPlaceholder(),
    Object? policy = const $CopyWithPlaceholder(),
    Object? defaultPolicy = const $CopyWithPlaceholder(),
    Object? readOnly = const $CopyWithPlaceholder(),
    Object? destructive = const $CopyWithPlaceholder(),
    Object? openWorld = const $CopyWithPlaceholder(),
  }) {
    return McpTool(
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String,
      description: description == const $CopyWithPlaceholder()
          ? _value.description
          // ignore: cast_nullable_to_non_nullable
          : description as String?,
      policy: policy == const $CopyWithPlaceholder()
          ? _value.policy
          // ignore: cast_nullable_to_non_nullable
          : policy as McpToolPolicyEnum,
      defaultPolicy: defaultPolicy == const $CopyWithPlaceholder()
          ? _value.defaultPolicy
          // ignore: cast_nullable_to_non_nullable
          : defaultPolicy as McpToolDefaultPolicyEnum?,
      readOnly: readOnly == const $CopyWithPlaceholder()
          ? _value.readOnly
          // ignore: cast_nullable_to_non_nullable
          : readOnly as bool?,
      destructive: destructive == const $CopyWithPlaceholder()
          ? _value.destructive
          // ignore: cast_nullable_to_non_nullable
          : destructive as bool?,
      openWorld: openWorld == const $CopyWithPlaceholder()
          ? _value.openWorld
          // ignore: cast_nullable_to_non_nullable
          : openWorld as bool?,
    );
  }
}

extension $McpToolCopyWith on McpTool {
  /// Returns a callable class that can be used as follows: `instanceOfMcpTool.copyWith(...)` or like so:`instanceOfMcpTool.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$McpToolCWProxy get copyWith => _$McpToolCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

McpTool _$McpToolFromJson(Map<String, dynamic> json) => $checkedCreate(
  'McpTool',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['name', 'policy']);
    final val = McpTool(
      name: $checkedConvert('name', (v) => v as String),
      description: $checkedConvert('description', (v) => v as String?),
      policy: $checkedConvert(
        'policy',
        (v) => $enumDecode(_$McpToolPolicyEnumEnumMap, v),
      ),
      defaultPolicy: $checkedConvert(
        'default_policy',
        (v) => $enumDecodeNullable(_$McpToolDefaultPolicyEnumEnumMap, v),
      ),
      readOnly: $checkedConvert('read_only', (v) => v as bool?),
      destructive: $checkedConvert('destructive', (v) => v as bool?),
      openWorld: $checkedConvert('open_world', (v) => v as bool?),
    );
    return val;
  },
  fieldKeyMap: const {
    'defaultPolicy': 'default_policy',
    'readOnly': 'read_only',
    'openWorld': 'open_world',
  },
);

Map<String, dynamic> _$McpToolToJson(McpTool instance) => <String, dynamic>{
  'name': instance.name,
  'description': ?instance.description,
  'policy': _$McpToolPolicyEnumEnumMap[instance.policy]!,
  'default_policy': ?_$McpToolDefaultPolicyEnumEnumMap[instance.defaultPolicy],
  'read_only': ?instance.readOnly,
  'destructive': ?instance.destructive,
  'open_world': ?instance.openWorld,
};

const _$McpToolPolicyEnumEnumMap = {
  McpToolPolicyEnum.allow: 'allow',
  McpToolPolicyEnum.ask: 'ask',
  McpToolPolicyEnum.block: 'block',
};

const _$McpToolDefaultPolicyEnumEnumMap = {
  McpToolDefaultPolicyEnum.allow: 'allow',
  McpToolDefaultPolicyEnum.ask: 'ask',
  McpToolDefaultPolicyEnum.block: 'block',
};
