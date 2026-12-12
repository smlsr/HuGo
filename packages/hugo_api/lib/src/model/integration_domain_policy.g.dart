// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'integration_domain_policy.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$IntegrationDomainPolicyCWProxy {
  IntegrationDomainPolicy id(String id);

  IntegrationDomainPolicy botId(String? botId);

  IntegrationDomainPolicy domain(String domain);

  IntegrationDomainPolicy routingMode(
    IntegrationDomainPolicyRoutingModeEnum routingMode,
  );

  IntegrationDomainPolicy deniedConnectors(List<String>? deniedConnectors);

  IntegrationDomainPolicy approvedConnectors(List<String>? approvedConnectors);

  IntegrationDomainPolicy reason(String? reason);

  IntegrationDomainPolicy updatedBy(String? updatedBy);

  IntegrationDomainPolicy updatedAt(DateTime? updatedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `IntegrationDomainPolicy(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// IntegrationDomainPolicy(...).copyWith(id: 12, name: "My name")
  /// ````
  IntegrationDomainPolicy call({
    String id,
    String? botId,
    String domain,
    IntegrationDomainPolicyRoutingModeEnum routingMode,
    List<String>? deniedConnectors,
    List<String>? approvedConnectors,
    String? reason,
    String? updatedBy,
    DateTime? updatedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfIntegrationDomainPolicy.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfIntegrationDomainPolicy.copyWith.fieldName(...)`
class _$IntegrationDomainPolicyCWProxyImpl
    implements _$IntegrationDomainPolicyCWProxy {
  const _$IntegrationDomainPolicyCWProxyImpl(this._value);

  final IntegrationDomainPolicy _value;

  @override
  IntegrationDomainPolicy id(String id) => this(id: id);

  @override
  IntegrationDomainPolicy botId(String? botId) => this(botId: botId);

  @override
  IntegrationDomainPolicy domain(String domain) => this(domain: domain);

  @override
  IntegrationDomainPolicy routingMode(
    IntegrationDomainPolicyRoutingModeEnum routingMode,
  ) => this(routingMode: routingMode);

  @override
  IntegrationDomainPolicy deniedConnectors(List<String>? deniedConnectors) =>
      this(deniedConnectors: deniedConnectors);

  @override
  IntegrationDomainPolicy approvedConnectors(
    List<String>? approvedConnectors,
  ) => this(approvedConnectors: approvedConnectors);

  @override
  IntegrationDomainPolicy reason(String? reason) => this(reason: reason);

  @override
  IntegrationDomainPolicy updatedBy(String? updatedBy) =>
      this(updatedBy: updatedBy);

  @override
  IntegrationDomainPolicy updatedAt(DateTime? updatedAt) =>
      this(updatedAt: updatedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `IntegrationDomainPolicy(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// IntegrationDomainPolicy(...).copyWith(id: 12, name: "My name")
  /// ````
  IntegrationDomainPolicy call({
    Object? id = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? domain = const $CopyWithPlaceholder(),
    Object? routingMode = const $CopyWithPlaceholder(),
    Object? deniedConnectors = const $CopyWithPlaceholder(),
    Object? approvedConnectors = const $CopyWithPlaceholder(),
    Object? reason = const $CopyWithPlaceholder(),
    Object? updatedBy = const $CopyWithPlaceholder(),
    Object? updatedAt = const $CopyWithPlaceholder(),
  }) {
    return IntegrationDomainPolicy(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String?,
      domain: domain == const $CopyWithPlaceholder()
          ? _value.domain
          // ignore: cast_nullable_to_non_nullable
          : domain as String,
      routingMode: routingMode == const $CopyWithPlaceholder()
          ? _value.routingMode
          // ignore: cast_nullable_to_non_nullable
          : routingMode as IntegrationDomainPolicyRoutingModeEnum,
      deniedConnectors: deniedConnectors == const $CopyWithPlaceholder()
          ? _value.deniedConnectors
          // ignore: cast_nullable_to_non_nullable
          : deniedConnectors as List<String>?,
      approvedConnectors: approvedConnectors == const $CopyWithPlaceholder()
          ? _value.approvedConnectors
          // ignore: cast_nullable_to_non_nullable
          : approvedConnectors as List<String>?,
      reason: reason == const $CopyWithPlaceholder()
          ? _value.reason
          // ignore: cast_nullable_to_non_nullable
          : reason as String?,
      updatedBy: updatedBy == const $CopyWithPlaceholder()
          ? _value.updatedBy
          // ignore: cast_nullable_to_non_nullable
          : updatedBy as String?,
      updatedAt: updatedAt == const $CopyWithPlaceholder()
          ? _value.updatedAt
          // ignore: cast_nullable_to_non_nullable
          : updatedAt as DateTime?,
    );
  }
}

extension $IntegrationDomainPolicyCopyWith on IntegrationDomainPolicy {
  /// Returns a callable class that can be used as follows: `instanceOfIntegrationDomainPolicy.copyWith(...)` or like so:`instanceOfIntegrationDomainPolicy.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$IntegrationDomainPolicyCWProxy get copyWith =>
      _$IntegrationDomainPolicyCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

IntegrationDomainPolicy _$IntegrationDomainPolicyFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'IntegrationDomainPolicy',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['id', 'domain', 'routing_mode']);
    final val = IntegrationDomainPolicy(
      id: $checkedConvert('id', (v) => v as String),
      botId: $checkedConvert('bot_id', (v) => v as String?),
      domain: $checkedConvert('domain', (v) => v as String),
      routingMode: $checkedConvert(
        'routing_mode',
        (v) => $enumDecode(_$IntegrationDomainPolicyRoutingModeEnumEnumMap, v),
      ),
      deniedConnectors: $checkedConvert(
        'denied_connectors',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      approvedConnectors: $checkedConvert(
        'approved_connectors',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      reason: $checkedConvert('reason', (v) => v as String?),
      updatedBy: $checkedConvert('updated_by', (v) => v as String?),
      updatedAt: $checkedConvert(
        'updated_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'botId': 'bot_id',
    'routingMode': 'routing_mode',
    'deniedConnectors': 'denied_connectors',
    'approvedConnectors': 'approved_connectors',
    'updatedBy': 'updated_by',
    'updatedAt': 'updated_at',
  },
);

Map<String, dynamic> _$IntegrationDomainPolicyToJson(
  IntegrationDomainPolicy instance,
) => <String, dynamic>{
  'id': instance.id,
  'bot_id': ?instance.botId,
  'domain': instance.domain,
  'routing_mode':
      _$IntegrationDomainPolicyRoutingModeEnumEnumMap[instance.routingMode]!,
  'denied_connectors': ?instance.deniedConnectors,
  'approved_connectors': ?instance.approvedConnectors,
  'reason': ?instance.reason,
  'updated_by': ?instance.updatedBy,
  'updated_at': ?instance.updatedAt?.toIso8601String(),
};

const _$IntegrationDomainPolicyRoutingModeEnumEnumMap = {
  IntegrationDomainPolicyRoutingModeEnum.digitalPreferred: 'digital_preferred',
  IntegrationDomainPolicyRoutingModeEnum.askOnDiscover: 'ask_on_discover',
  IntegrationDomainPolicyRoutingModeEnum.forceBrowser: 'force_browser',
  IntegrationDomainPolicyRoutingModeEnum.digitalOnly: 'digital_only',
};
