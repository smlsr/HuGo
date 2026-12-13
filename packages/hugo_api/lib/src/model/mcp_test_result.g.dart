// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'mcp_test_result.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$McpTestResultCWProxy {
  McpTestResult serverId(String serverId);

  McpTestResult ok(bool ok);

  McpTestResult health(String health);

  McpTestResult latencyMs(int? latencyMs);

  McpTestResult toolCount(int? toolCount);

  McpTestResult tools(List<McpTool>? tools);

  McpTestResult routingMode(String? routingMode);

  McpTestResult policyReason(String? policyReason);

  McpTestResult detail(String? detail);

  McpTestResult checkedAt(DateTime? checkedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `McpTestResult(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// McpTestResult(...).copyWith(id: 12, name: "My name")
  /// ````
  McpTestResult call({
    String serverId,
    bool ok,
    String health,
    int? latencyMs,
    int? toolCount,
    List<McpTool>? tools,
    String? routingMode,
    String? policyReason,
    String? detail,
    DateTime? checkedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfMcpTestResult.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfMcpTestResult.copyWith.fieldName(...)`
class _$McpTestResultCWProxyImpl implements _$McpTestResultCWProxy {
  const _$McpTestResultCWProxyImpl(this._value);

  final McpTestResult _value;

  @override
  McpTestResult serverId(String serverId) => this(serverId: serverId);

  @override
  McpTestResult ok(bool ok) => this(ok: ok);

  @override
  McpTestResult health(String health) => this(health: health);

  @override
  McpTestResult latencyMs(int? latencyMs) => this(latencyMs: latencyMs);

  @override
  McpTestResult toolCount(int? toolCount) => this(toolCount: toolCount);

  @override
  McpTestResult tools(List<McpTool>? tools) => this(tools: tools);

  @override
  McpTestResult routingMode(String? routingMode) =>
      this(routingMode: routingMode);

  @override
  McpTestResult policyReason(String? policyReason) =>
      this(policyReason: policyReason);

  @override
  McpTestResult detail(String? detail) => this(detail: detail);

  @override
  McpTestResult checkedAt(DateTime? checkedAt) => this(checkedAt: checkedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `McpTestResult(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// McpTestResult(...).copyWith(id: 12, name: "My name")
  /// ````
  McpTestResult call({
    Object? serverId = const $CopyWithPlaceholder(),
    Object? ok = const $CopyWithPlaceholder(),
    Object? health = const $CopyWithPlaceholder(),
    Object? latencyMs = const $CopyWithPlaceholder(),
    Object? toolCount = const $CopyWithPlaceholder(),
    Object? tools = const $CopyWithPlaceholder(),
    Object? routingMode = const $CopyWithPlaceholder(),
    Object? policyReason = const $CopyWithPlaceholder(),
    Object? detail = const $CopyWithPlaceholder(),
    Object? checkedAt = const $CopyWithPlaceholder(),
  }) {
    return McpTestResult(
      serverId: serverId == const $CopyWithPlaceholder()
          ? _value.serverId
          // ignore: cast_nullable_to_non_nullable
          : serverId as String,
      ok: ok == const $CopyWithPlaceholder()
          ? _value.ok
          // ignore: cast_nullable_to_non_nullable
          : ok as bool,
      health: health == const $CopyWithPlaceholder()
          ? _value.health
          // ignore: cast_nullable_to_non_nullable
          : health as String,
      latencyMs: latencyMs == const $CopyWithPlaceholder()
          ? _value.latencyMs
          // ignore: cast_nullable_to_non_nullable
          : latencyMs as int?,
      toolCount: toolCount == const $CopyWithPlaceholder()
          ? _value.toolCount
          // ignore: cast_nullable_to_non_nullable
          : toolCount as int?,
      tools: tools == const $CopyWithPlaceholder()
          ? _value.tools
          // ignore: cast_nullable_to_non_nullable
          : tools as List<McpTool>?,
      routingMode: routingMode == const $CopyWithPlaceholder()
          ? _value.routingMode
          // ignore: cast_nullable_to_non_nullable
          : routingMode as String?,
      policyReason: policyReason == const $CopyWithPlaceholder()
          ? _value.policyReason
          // ignore: cast_nullable_to_non_nullable
          : policyReason as String?,
      detail: detail == const $CopyWithPlaceholder()
          ? _value.detail
          // ignore: cast_nullable_to_non_nullable
          : detail as String?,
      checkedAt: checkedAt == const $CopyWithPlaceholder()
          ? _value.checkedAt
          // ignore: cast_nullable_to_non_nullable
          : checkedAt as DateTime?,
    );
  }
}

extension $McpTestResultCopyWith on McpTestResult {
  /// Returns a callable class that can be used as follows: `instanceOfMcpTestResult.copyWith(...)` or like so:`instanceOfMcpTestResult.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$McpTestResultCWProxy get copyWith => _$McpTestResultCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

McpTestResult _$McpTestResultFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'McpTestResult',
      json,
      ($checkedConvert) {
        $checkKeys(json, requiredKeys: const ['server_id', 'ok', 'health']);
        final val = McpTestResult(
          serverId: $checkedConvert('server_id', (v) => v as String),
          ok: $checkedConvert('ok', (v) => v as bool),
          health: $checkedConvert('health', (v) => v as String),
          latencyMs: $checkedConvert('latency_ms', (v) => (v as num?)?.toInt()),
          toolCount: $checkedConvert('tool_count', (v) => (v as num?)?.toInt()),
          tools: $checkedConvert(
            'tools',
            (v) => (v as List<dynamic>?)
                ?.map((e) => McpTool.fromJson(e as Map<String, dynamic>))
                .toList(),
          ),
          routingMode: $checkedConvert('routing_mode', (v) => v as String?),
          policyReason: $checkedConvert('policy_reason', (v) => v as String?),
          detail: $checkedConvert('detail', (v) => v as String?),
          checkedAt: $checkedConvert(
            'checked_at',
            (v) => v == null ? null : DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'serverId': 'server_id',
        'latencyMs': 'latency_ms',
        'toolCount': 'tool_count',
        'routingMode': 'routing_mode',
        'policyReason': 'policy_reason',
        'checkedAt': 'checked_at',
      },
    );

Map<String, dynamic> _$McpTestResultToJson(McpTestResult instance) =>
    <String, dynamic>{
      'server_id': instance.serverId,
      'ok': instance.ok,
      'health': instance.health,
      'latency_ms': ?instance.latencyMs,
      'tool_count': ?instance.toolCount,
      'tools': ?instance.tools?.map((e) => e.toJson()).toList(),
      'routing_mode': ?instance.routingMode,
      'policy_reason': ?instance.policyReason,
      'detail': ?instance.detail,
      'checked_at': ?instance.checkedAt?.toIso8601String(),
    };
