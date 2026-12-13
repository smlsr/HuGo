// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'discovered_integration.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$DiscoveredIntegrationCWProxy {
  DiscoveredIntegration id(String id);

  DiscoveredIntegration botId(String? botId);

  DiscoveredIntegration domain(String domain);

  DiscoveredIntegration connectorKind(String connectorKind);

  DiscoveredIntegration endpointUrl(String? endpointUrl);

  DiscoveredIntegration trustTier(String trustTier);

  DiscoveredIntegration discoverySource(String? discoverySource);

  DiscoveredIntegration status(DiscoveredIntegrationStatusEnum status);

  DiscoveredIntegration metadata(Map<String, Object?>? metadata);

  DiscoveredIntegration discoveredAt(DateTime? discoveredAt);

  DiscoveredIntegration expiresAt(DateTime? expiresAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DiscoveredIntegration(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DiscoveredIntegration(...).copyWith(id: 12, name: "My name")
  /// ````
  DiscoveredIntegration call({
    String id,
    String? botId,
    String domain,
    String connectorKind,
    String? endpointUrl,
    String trustTier,
    String? discoverySource,
    DiscoveredIntegrationStatusEnum status,
    Map<String, Object?>? metadata,
    DateTime? discoveredAt,
    DateTime? expiresAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfDiscoveredIntegration.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfDiscoveredIntegration.copyWith.fieldName(...)`
class _$DiscoveredIntegrationCWProxyImpl
    implements _$DiscoveredIntegrationCWProxy {
  const _$DiscoveredIntegrationCWProxyImpl(this._value);

  final DiscoveredIntegration _value;

  @override
  DiscoveredIntegration id(String id) => this(id: id);

  @override
  DiscoveredIntegration botId(String? botId) => this(botId: botId);

  @override
  DiscoveredIntegration domain(String domain) => this(domain: domain);

  @override
  DiscoveredIntegration connectorKind(String connectorKind) =>
      this(connectorKind: connectorKind);

  @override
  DiscoveredIntegration endpointUrl(String? endpointUrl) =>
      this(endpointUrl: endpointUrl);

  @override
  DiscoveredIntegration trustTier(String trustTier) =>
      this(trustTier: trustTier);

  @override
  DiscoveredIntegration discoverySource(String? discoverySource) =>
      this(discoverySource: discoverySource);

  @override
  DiscoveredIntegration status(DiscoveredIntegrationStatusEnum status) =>
      this(status: status);

  @override
  DiscoveredIntegration metadata(Map<String, Object?>? metadata) =>
      this(metadata: metadata);

  @override
  DiscoveredIntegration discoveredAt(DateTime? discoveredAt) =>
      this(discoveredAt: discoveredAt);

  @override
  DiscoveredIntegration expiresAt(DateTime? expiresAt) =>
      this(expiresAt: expiresAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DiscoveredIntegration(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DiscoveredIntegration(...).copyWith(id: 12, name: "My name")
  /// ````
  DiscoveredIntegration call({
    Object? id = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? domain = const $CopyWithPlaceholder(),
    Object? connectorKind = const $CopyWithPlaceholder(),
    Object? endpointUrl = const $CopyWithPlaceholder(),
    Object? trustTier = const $CopyWithPlaceholder(),
    Object? discoverySource = const $CopyWithPlaceholder(),
    Object? status = const $CopyWithPlaceholder(),
    Object? metadata = const $CopyWithPlaceholder(),
    Object? discoveredAt = const $CopyWithPlaceholder(),
    Object? expiresAt = const $CopyWithPlaceholder(),
  }) {
    return DiscoveredIntegration(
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
      connectorKind: connectorKind == const $CopyWithPlaceholder()
          ? _value.connectorKind
          // ignore: cast_nullable_to_non_nullable
          : connectorKind as String,
      endpointUrl: endpointUrl == const $CopyWithPlaceholder()
          ? _value.endpointUrl
          // ignore: cast_nullable_to_non_nullable
          : endpointUrl as String?,
      trustTier: trustTier == const $CopyWithPlaceholder()
          ? _value.trustTier
          // ignore: cast_nullable_to_non_nullable
          : trustTier as String,
      discoverySource: discoverySource == const $CopyWithPlaceholder()
          ? _value.discoverySource
          // ignore: cast_nullable_to_non_nullable
          : discoverySource as String?,
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as DiscoveredIntegrationStatusEnum,
      metadata: metadata == const $CopyWithPlaceholder()
          ? _value.metadata
          // ignore: cast_nullable_to_non_nullable
          : metadata as Map<String, Object?>?,
      discoveredAt: discoveredAt == const $CopyWithPlaceholder()
          ? _value.discoveredAt
          // ignore: cast_nullable_to_non_nullable
          : discoveredAt as DateTime?,
      expiresAt: expiresAt == const $CopyWithPlaceholder()
          ? _value.expiresAt
          // ignore: cast_nullable_to_non_nullable
          : expiresAt as DateTime?,
    );
  }
}

extension $DiscoveredIntegrationCopyWith on DiscoveredIntegration {
  /// Returns a callable class that can be used as follows: `instanceOfDiscoveredIntegration.copyWith(...)` or like so:`instanceOfDiscoveredIntegration.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$DiscoveredIntegrationCWProxy get copyWith =>
      _$DiscoveredIntegrationCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

DiscoveredIntegration _$DiscoveredIntegrationFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'DiscoveredIntegration',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'id',
        'domain',
        'connector_kind',
        'trust_tier',
        'status',
      ],
    );
    final val = DiscoveredIntegration(
      id: $checkedConvert('id', (v) => v as String),
      botId: $checkedConvert('bot_id', (v) => v as String?),
      domain: $checkedConvert('domain', (v) => v as String),
      connectorKind: $checkedConvert('connector_kind', (v) => v as String),
      endpointUrl: $checkedConvert('endpoint_url', (v) => v as String?),
      trustTier: $checkedConvert('trust_tier', (v) => v as String),
      discoverySource: $checkedConvert('discovery_source', (v) => v as String?),
      status: $checkedConvert(
        'status',
        (v) => $enumDecode(_$DiscoveredIntegrationStatusEnumEnumMap, v),
      ),
      metadata: $checkedConvert('metadata', (v) => v as Map<String, dynamic>?),
      discoveredAt: $checkedConvert(
        'discovered_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      expiresAt: $checkedConvert(
        'expires_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'botId': 'bot_id',
    'connectorKind': 'connector_kind',
    'endpointUrl': 'endpoint_url',
    'trustTier': 'trust_tier',
    'discoverySource': 'discovery_source',
    'discoveredAt': 'discovered_at',
    'expiresAt': 'expires_at',
  },
);

Map<String, dynamic> _$DiscoveredIntegrationToJson(
  DiscoveredIntegration instance,
) => <String, dynamic>{
  'id': instance.id,
  'bot_id': ?instance.botId,
  'domain': instance.domain,
  'connector_kind': instance.connectorKind,
  'endpoint_url': ?instance.endpointUrl,
  'trust_tier': instance.trustTier,
  'discovery_source': ?instance.discoverySource,
  'status': _$DiscoveredIntegrationStatusEnumEnumMap[instance.status]!,
  'metadata': ?instance.metadata,
  'discovered_at': ?instance.discoveredAt?.toIso8601String(),
  'expires_at': ?instance.expiresAt?.toIso8601String(),
};

const _$DiscoveredIntegrationStatusEnumEnumMap = {
  DiscoveredIntegrationStatusEnum.discovered: 'discovered',
  DiscoveredIntegrationStatusEnum.approved: 'approved',
  DiscoveredIntegrationStatusEnum.denied: 'denied',
  DiscoveredIntegrationStatusEnum.installed: 'installed',
};
