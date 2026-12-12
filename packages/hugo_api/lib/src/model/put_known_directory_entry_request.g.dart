// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'put_known_directory_entry_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PutKnownDirectoryEntryRequestCWProxy {
  PutKnownDirectoryEntryRequest domainPattern(String? domainPattern);

  PutKnownDirectoryEntryRequest vendorName(String? vendorName);

  PutKnownDirectoryEntryRequest connectorKind(String? connectorKind);

  PutKnownDirectoryEntryRequest endpointUrl(String? endpointUrl);

  PutKnownDirectoryEntryRequest transport(String? transport);

  PutKnownDirectoryEntryRequest authMethod(String? authMethod);

  PutKnownDirectoryEntryRequest trustTier(String? trustTier);

  PutKnownDirectoryEntryRequest capabilities(List<String>? capabilities);

  PutKnownDirectoryEntryRequest signature(String? signature);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PutKnownDirectoryEntryRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PutKnownDirectoryEntryRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PutKnownDirectoryEntryRequest call({
    String? domainPattern,
    String? vendorName,
    String? connectorKind,
    String? endpointUrl,
    String? transport,
    String? authMethod,
    String? trustTier,
    List<String>? capabilities,
    String? signature,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPutKnownDirectoryEntryRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPutKnownDirectoryEntryRequest.copyWith.fieldName(...)`
class _$PutKnownDirectoryEntryRequestCWProxyImpl
    implements _$PutKnownDirectoryEntryRequestCWProxy {
  const _$PutKnownDirectoryEntryRequestCWProxyImpl(this._value);

  final PutKnownDirectoryEntryRequest _value;

  @override
  PutKnownDirectoryEntryRequest domainPattern(String? domainPattern) =>
      this(domainPattern: domainPattern);

  @override
  PutKnownDirectoryEntryRequest vendorName(String? vendorName) =>
      this(vendorName: vendorName);

  @override
  PutKnownDirectoryEntryRequest connectorKind(String? connectorKind) =>
      this(connectorKind: connectorKind);

  @override
  PutKnownDirectoryEntryRequest endpointUrl(String? endpointUrl) =>
      this(endpointUrl: endpointUrl);

  @override
  PutKnownDirectoryEntryRequest transport(String? transport) =>
      this(transport: transport);

  @override
  PutKnownDirectoryEntryRequest authMethod(String? authMethod) =>
      this(authMethod: authMethod);

  @override
  PutKnownDirectoryEntryRequest trustTier(String? trustTier) =>
      this(trustTier: trustTier);

  @override
  PutKnownDirectoryEntryRequest capabilities(List<String>? capabilities) =>
      this(capabilities: capabilities);

  @override
  PutKnownDirectoryEntryRequest signature(String? signature) =>
      this(signature: signature);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PutKnownDirectoryEntryRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PutKnownDirectoryEntryRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PutKnownDirectoryEntryRequest call({
    Object? domainPattern = const $CopyWithPlaceholder(),
    Object? vendorName = const $CopyWithPlaceholder(),
    Object? connectorKind = const $CopyWithPlaceholder(),
    Object? endpointUrl = const $CopyWithPlaceholder(),
    Object? transport = const $CopyWithPlaceholder(),
    Object? authMethod = const $CopyWithPlaceholder(),
    Object? trustTier = const $CopyWithPlaceholder(),
    Object? capabilities = const $CopyWithPlaceholder(),
    Object? signature = const $CopyWithPlaceholder(),
  }) {
    return PutKnownDirectoryEntryRequest(
      domainPattern: domainPattern == const $CopyWithPlaceholder()
          ? _value.domainPattern
          // ignore: cast_nullable_to_non_nullable
          : domainPattern as String?,
      vendorName: vendorName == const $CopyWithPlaceholder()
          ? _value.vendorName
          // ignore: cast_nullable_to_non_nullable
          : vendorName as String?,
      connectorKind: connectorKind == const $CopyWithPlaceholder()
          ? _value.connectorKind
          // ignore: cast_nullable_to_non_nullable
          : connectorKind as String?,
      endpointUrl: endpointUrl == const $CopyWithPlaceholder()
          ? _value.endpointUrl
          // ignore: cast_nullable_to_non_nullable
          : endpointUrl as String?,
      transport: transport == const $CopyWithPlaceholder()
          ? _value.transport
          // ignore: cast_nullable_to_non_nullable
          : transport as String?,
      authMethod: authMethod == const $CopyWithPlaceholder()
          ? _value.authMethod
          // ignore: cast_nullable_to_non_nullable
          : authMethod as String?,
      trustTier: trustTier == const $CopyWithPlaceholder()
          ? _value.trustTier
          // ignore: cast_nullable_to_non_nullable
          : trustTier as String?,
      capabilities: capabilities == const $CopyWithPlaceholder()
          ? _value.capabilities
          // ignore: cast_nullable_to_non_nullable
          : capabilities as List<String>?,
      signature: signature == const $CopyWithPlaceholder()
          ? _value.signature
          // ignore: cast_nullable_to_non_nullable
          : signature as String?,
    );
  }
}

extension $PutKnownDirectoryEntryRequestCopyWith
    on PutKnownDirectoryEntryRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPutKnownDirectoryEntryRequest.copyWith(...)` or like so:`instanceOfPutKnownDirectoryEntryRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PutKnownDirectoryEntryRequestCWProxy get copyWith =>
      _$PutKnownDirectoryEntryRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PutKnownDirectoryEntryRequest _$PutKnownDirectoryEntryRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PutKnownDirectoryEntryRequest',
  json,
  ($checkedConvert) {
    final val = PutKnownDirectoryEntryRequest(
      domainPattern: $checkedConvert('domain_pattern', (v) => v as String?),
      vendorName: $checkedConvert('vendor_name', (v) => v as String?),
      connectorKind: $checkedConvert('connector_kind', (v) => v as String?),
      endpointUrl: $checkedConvert('endpoint_url', (v) => v as String?),
      transport: $checkedConvert('transport', (v) => v as String?),
      authMethod: $checkedConvert('auth_method', (v) => v as String?),
      trustTier: $checkedConvert('trust_tier', (v) => v as String?),
      capabilities: $checkedConvert(
        'capabilities',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      signature: $checkedConvert('signature', (v) => v as String?),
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
  },
);

Map<String, dynamic> _$PutKnownDirectoryEntryRequestToJson(
  PutKnownDirectoryEntryRequest instance,
) => <String, dynamic>{
  'domain_pattern': ?instance.domainPattern,
  'vendor_name': ?instance.vendorName,
  'connector_kind': ?instance.connectorKind,
  'endpoint_url': ?instance.endpointUrl,
  'transport': ?instance.transport,
  'auth_method': ?instance.authMethod,
  'trust_tier': ?instance.trustTier,
  'capabilities': ?instance.capabilities,
  'signature': ?instance.signature,
};
