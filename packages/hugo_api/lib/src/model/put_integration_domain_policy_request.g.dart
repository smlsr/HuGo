// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'put_integration_domain_policy_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PutIntegrationDomainPolicyRequestCWProxy {
  PutIntegrationDomainPolicyRequest id(String? id);

  PutIntegrationDomainPolicyRequest botId(String? botId);

  PutIntegrationDomainPolicyRequest domain(String domain);

  PutIntegrationDomainPolicyRequest routingMode(
    PutIntegrationDomainPolicyRequestRoutingModeEnum routingMode,
  );

  PutIntegrationDomainPolicyRequest deniedConnectors(
    List<String>? deniedConnectors,
  );

  PutIntegrationDomainPolicyRequest approvedConnectors(
    List<String>? approvedConnectors,
  );

  PutIntegrationDomainPolicyRequest reason(String? reason);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PutIntegrationDomainPolicyRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PutIntegrationDomainPolicyRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PutIntegrationDomainPolicyRequest call({
    String? id,
    String? botId,
    String domain,
    PutIntegrationDomainPolicyRequestRoutingModeEnum routingMode,
    List<String>? deniedConnectors,
    List<String>? approvedConnectors,
    String? reason,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPutIntegrationDomainPolicyRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPutIntegrationDomainPolicyRequest.copyWith.fieldName(...)`
class _$PutIntegrationDomainPolicyRequestCWProxyImpl
    implements _$PutIntegrationDomainPolicyRequestCWProxy {
  const _$PutIntegrationDomainPolicyRequestCWProxyImpl(this._value);

  final PutIntegrationDomainPolicyRequest _value;

  @override
  PutIntegrationDomainPolicyRequest id(String? id) => this(id: id);

  @override
  PutIntegrationDomainPolicyRequest botId(String? botId) => this(botId: botId);

  @override
  PutIntegrationDomainPolicyRequest domain(String domain) =>
      this(domain: domain);

  @override
  PutIntegrationDomainPolicyRequest routingMode(
    PutIntegrationDomainPolicyRequestRoutingModeEnum routingMode,
  ) => this(routingMode: routingMode);

  @override
  PutIntegrationDomainPolicyRequest deniedConnectors(
    List<String>? deniedConnectors,
  ) => this(deniedConnectors: deniedConnectors);

  @override
  PutIntegrationDomainPolicyRequest approvedConnectors(
    List<String>? approvedConnectors,
  ) => this(approvedConnectors: approvedConnectors);

  @override
  PutIntegrationDomainPolicyRequest reason(String? reason) =>
      this(reason: reason);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PutIntegrationDomainPolicyRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PutIntegrationDomainPolicyRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PutIntegrationDomainPolicyRequest call({
    Object? id = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? domain = const $CopyWithPlaceholder(),
    Object? routingMode = const $CopyWithPlaceholder(),
    Object? deniedConnectors = const $CopyWithPlaceholder(),
    Object? approvedConnectors = const $CopyWithPlaceholder(),
    Object? reason = const $CopyWithPlaceholder(),
  }) {
    return PutIntegrationDomainPolicyRequest(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String?,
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
          : routingMode as PutIntegrationDomainPolicyRequestRoutingModeEnum,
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
    );
  }
}

extension $PutIntegrationDomainPolicyRequestCopyWith
    on PutIntegrationDomainPolicyRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPutIntegrationDomainPolicyRequest.copyWith(...)` or like so:`instanceOfPutIntegrationDomainPolicyRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PutIntegrationDomainPolicyRequestCWProxy get copyWith =>
      _$PutIntegrationDomainPolicyRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PutIntegrationDomainPolicyRequest _$PutIntegrationDomainPolicyRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PutIntegrationDomainPolicyRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['domain', 'routing_mode']);
    final val = PutIntegrationDomainPolicyRequest(
      id: $checkedConvert('id', (v) => v as String?),
      botId: $checkedConvert('bot_id', (v) => v as String?),
      domain: $checkedConvert('domain', (v) => v as String),
      routingMode: $checkedConvert(
        'routing_mode',
        (v) => $enumDecode(
          _$PutIntegrationDomainPolicyRequestRoutingModeEnumEnumMap,
          v,
        ),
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
    );
    return val;
  },
  fieldKeyMap: const {
    'botId': 'bot_id',
    'routingMode': 'routing_mode',
    'deniedConnectors': 'denied_connectors',
    'approvedConnectors': 'approved_connectors',
  },
);

Map<String, dynamic> _$PutIntegrationDomainPolicyRequestToJson(
  PutIntegrationDomainPolicyRequest instance,
) => <String, dynamic>{
  'id': ?instance.id,
  'bot_id': ?instance.botId,
  'domain': instance.domain,
  'routing_mode':
      _$PutIntegrationDomainPolicyRequestRoutingModeEnumEnumMap[instance
          .routingMode]!,
  'denied_connectors': ?instance.deniedConnectors,
  'approved_connectors': ?instance.approvedConnectors,
  'reason': ?instance.reason,
};

const _$PutIntegrationDomainPolicyRequestRoutingModeEnumEnumMap = {
  PutIntegrationDomainPolicyRequestRoutingModeEnum.digitalPreferred:
      'digital_preferred',
  PutIntegrationDomainPolicyRequestRoutingModeEnum.askOnDiscover:
      'ask_on_discover',
  PutIntegrationDomainPolicyRequestRoutingModeEnum.forceBrowser:
      'force_browser',
  PutIntegrationDomainPolicyRequestRoutingModeEnum.digitalOnly: 'digital_only',
};
