// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'known_directory_entry.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$KnownDirectoryEntryCWProxy {
  KnownDirectoryEntry id(String id);

  KnownDirectoryEntry domainPattern(String domainPattern);

  KnownDirectoryEntry vendorName(String vendorName);

  KnownDirectoryEntry connectorKind(
    KnownDirectoryEntryConnectorKindEnum connectorKind,
  );

  KnownDirectoryEntry endpointUrl(String endpointUrl);

  KnownDirectoryEntry transport(KnownDirectoryEntryTransportEnum transport);

  KnownDirectoryEntry authMethod(KnownDirectoryEntryAuthMethodEnum authMethod);

  KnownDirectoryEntry trustTier(KnownDirectoryEntryTrustTierEnum trustTier);

  KnownDirectoryEntry capabilities(List<String> capabilities);

  KnownDirectoryEntry signature(String signature);

  KnownDirectoryEntry updatedAt(DateTime updatedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `KnownDirectoryEntry(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// KnownDirectoryEntry(...).copyWith(id: 12, name: "My name")
  /// ````
  KnownDirectoryEntry call({
    String id,
    String domainPattern,
    String vendorName,
    KnownDirectoryEntryConnectorKindEnum connectorKind,
    String endpointUrl,
    KnownDirectoryEntryTransportEnum transport,
    KnownDirectoryEntryAuthMethodEnum authMethod,
    KnownDirectoryEntryTrustTierEnum trustTier,
    List<String> capabilities,
    String signature,
    DateTime updatedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfKnownDirectoryEntry.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfKnownDirectoryEntry.copyWith.fieldName(...)`
class _$KnownDirectoryEntryCWProxyImpl implements _$KnownDirectoryEntryCWProxy {
  const _$KnownDirectoryEntryCWProxyImpl(this._value);

  final KnownDirectoryEntry _value;

  @override
  KnownDirectoryEntry id(String id) => this(id: id);

  @override
  KnownDirectoryEntry domainPattern(String domainPattern) =>
      this(domainPattern: domainPattern);

  @override
  KnownDirectoryEntry vendorName(String vendorName) =>
      this(vendorName: vendorName);

  @override
  KnownDirectoryEntry connectorKind(
    KnownDirectoryEntryConnectorKindEnum connectorKind,
  ) => this(connectorKind: connectorKind);

  @override
  KnownDirectoryEntry endpointUrl(String endpointUrl) =>
      this(endpointUrl: endpointUrl);

  @override
  KnownDirectoryEntry transport(KnownDirectoryEntryTransportEnum transport) =>
      this(transport: transport);

  @override
  KnownDirectoryEntry authMethod(
    KnownDirectoryEntryAuthMethodEnum authMethod,
  ) => this(authMethod: authMethod);

  @override
  KnownDirectoryEntry trustTier(KnownDirectoryEntryTrustTierEnum trustTier) =>
      this(trustTier: trustTier);

  @override
  KnownDirectoryEntry capabilities(List<String> capabilities) =>
      this(capabilities: capabilities);

  @override
  KnownDirectoryEntry signature(String signature) => this(signature: signature);

  @override
  KnownDirectoryEntry updatedAt(DateTime updatedAt) =>
      this(updatedAt: updatedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `KnownDirectoryEntry(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// KnownDirectoryEntry(...).copyWith(id: 12, name: "My name")
  /// ````
  KnownDirectoryEntry call({
    Object? id = const $CopyWithPlaceholder(),
    Object? domainPattern = const $CopyWithPlaceholder(),
    Object? vendorName = const $CopyWithPlaceholder(),
    Object? connectorKind = const $CopyWithPlaceholder(),
    Object? endpointUrl = const $CopyWithPlaceholder(),
    Object? transport = const $CopyWithPlaceholder(),
    Object? authMethod = const $CopyWithPlaceholder(),
    Object? trustTier = const $CopyWithPlaceholder(),
    Object? capabilities = const $CopyWithPlaceholder(),
    Object? signature = const $CopyWithPlaceholder(),
    Object? updatedAt = const $CopyWithPlaceholder(),
  }) {
    return KnownDirectoryEntry(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      domainPattern: domainPattern == const $CopyWithPlaceholder()
          ? _value.domainPattern
          // ignore: cast_nullable_to_non_nullable
          : domainPattern as String,
      vendorName: vendorName == const $CopyWithPlaceholder()
          ? _value.vendorName
          // ignore: cast_nullable_to_non_nullable
          : vendorName as String,
      connectorKind: connectorKind == const $CopyWithPlaceholder()
          ? _value.connectorKind
          // ignore: cast_nullable_to_non_nullable
          : connectorKind as KnownDirectoryEntryConnectorKindEnum,
      endpointUrl: endpointUrl == const $CopyWithPlaceholder()
          ? _value.endpointUrl
          // ignore: cast_nullable_to_non_nullable
          : endpointUrl as String,
      transport: transport == const $CopyWithPlaceholder()
          ? _value.transport
          // ignore: cast_nullable_to_non_nullable
          : transport as KnownDirectoryEntryTransportEnum,
      authMethod: authMethod == const $CopyWithPlaceholder()
          ? _value.authMethod
          // ignore: cast_nullable_to_non_nullable
          : authMethod as KnownDirectoryEntryAuthMethodEnum,
      trustTier: trustTier == const $CopyWithPlaceholder()
          ? _value.trustTier
          // ignore: cast_nullable_to_non_nullable
          : trustTier as KnownDirectoryEntryTrustTierEnum,
      capabilities: capabilities == const $CopyWithPlaceholder()
          ? _value.capabilities
          // ignore: cast_nullable_to_non_nullable
          : capabilities as List<String>,
      signature: signature == const $CopyWithPlaceholder()
          ? _value.signature
          // ignore: cast_nullable_to_non_nullable
          : signature as String,
      updatedAt: updatedAt == const $CopyWithPlaceholder()
          ? _value.updatedAt
          // ignore: cast_nullable_to_non_nullable
          : updatedAt as DateTime,
    );
  }
}

extension $KnownDirectoryEntryCopyWith on KnownDirectoryEntry {
  /// Returns a callable class that can be used as follows: `instanceOfKnownDirectoryEntry.copyWith(...)` or like so:`instanceOfKnownDirectoryEntry.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$KnownDirectoryEntryCWProxy get copyWith =>
      _$KnownDirectoryEntryCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

KnownDirectoryEntry _$KnownDirectoryEntryFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'KnownDirectoryEntry',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'id',
            'domain_pattern',
            'vendor_name',
            'connector_kind',
            'endpoint_url',
            'transport',
            'auth_method',
            'trust_tier',
            'capabilities',
            'signature',
            'updated_at',
          ],
        );
        final val = KnownDirectoryEntry(
          id: $checkedConvert('id', (v) => v as String),
          domainPattern: $checkedConvert('domain_pattern', (v) => v as String),
          vendorName: $checkedConvert('vendor_name', (v) => v as String),
          connectorKind: $checkedConvert(
            'connector_kind',
            (v) =>
                $enumDecode(_$KnownDirectoryEntryConnectorKindEnumEnumMap, v),
          ),
          endpointUrl: $checkedConvert('endpoint_url', (v) => v as String),
          transport: $checkedConvert(
            'transport',
            (v) => $enumDecode(_$KnownDirectoryEntryTransportEnumEnumMap, v),
          ),
          authMethod: $checkedConvert(
            'auth_method',
            (v) => $enumDecode(_$KnownDirectoryEntryAuthMethodEnumEnumMap, v),
          ),
          trustTier: $checkedConvert(
            'trust_tier',
            (v) => $enumDecode(_$KnownDirectoryEntryTrustTierEnumEnumMap, v),
          ),
          capabilities: $checkedConvert(
            'capabilities',
            (v) => (v as List<dynamic>).map((e) => e as String).toList(),
          ),
          signature: $checkedConvert('signature', (v) => v as String),
          updatedAt: $checkedConvert(
            'updated_at',
            (v) => DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'domainPattern': 'domain_pattern',
        'vendorName': 'vendor_name',
        'connectorKind': 'connector_kind',
        'endpointUrl': 'endpoint_url',
        'authMethod': 'auth_method',
        'trustTier': 'trust_tier',
        'updatedAt': 'updated_at',
      },
    );

Map<String, dynamic> _$KnownDirectoryEntryToJson(
  KnownDirectoryEntry instance,
) => <String, dynamic>{
  'id': instance.id,
  'domain_pattern': instance.domainPattern,
  'vendor_name': instance.vendorName,
  'connector_kind':
      _$KnownDirectoryEntryConnectorKindEnumEnumMap[instance.connectorKind]!,
  'endpoint_url': instance.endpointUrl,
  'transport': _$KnownDirectoryEntryTransportEnumEnumMap[instance.transport]!,
  'auth_method':
      _$KnownDirectoryEntryAuthMethodEnumEnumMap[instance.authMethod]!,
  'trust_tier': _$KnownDirectoryEntryTrustTierEnumEnumMap[instance.trustTier]!,
  'capabilities': instance.capabilities,
  'signature': instance.signature,
  'updated_at': instance.updatedAt.toIso8601String(),
};

const _$KnownDirectoryEntryConnectorKindEnumEnumMap = {
  KnownDirectoryEntryConnectorKindEnum.mcp: 'mcp',
  KnownDirectoryEntryConnectorKindEnum.openapi: 'openapi',
  KnownDirectoryEntryConnectorKindEnum.a2a: 'a2a',
  KnownDirectoryEntryConnectorKindEnum.top20: 'top20',
};

const _$KnownDirectoryEntryTransportEnumEnumMap = {
  KnownDirectoryEntryTransportEnum.streamableHttp: 'streamable_http',
  KnownDirectoryEntryTransportEnum.sse: 'sse',
  KnownDirectoryEntryTransportEnum.stdio: 'stdio',
};

const _$KnownDirectoryEntryAuthMethodEnumEnumMap = {
  KnownDirectoryEntryAuthMethodEnum.KnownDirectoryEntryAuthMethodOauth21:
      'oauth21',
  KnownDirectoryEntryAuthMethodEnum.KnownDirectoryEntryAuthMethodApiKey:
      'api_key',
  KnownDirectoryEntryAuthMethodEnum.KnownDirectoryEntryAuthMethodOidc: 'oidc',
  KnownDirectoryEntryAuthMethodEnum.KnownDirectoryEntryAuthMethodNone: 'none',
};

const _$KnownDirectoryEntryTrustTierEnumEnumMap = {
  KnownDirectoryEntryTrustTierEnum.verifiedFirstParty: 'verified_first_party',
  KnownDirectoryEntryTrustTierEnum.verifiedVendor: 'verified_vendor',
  KnownDirectoryEntryTrustTierEnum.community: 'community',
};
