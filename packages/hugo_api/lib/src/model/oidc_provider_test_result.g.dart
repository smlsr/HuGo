// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'oidc_provider_test_result.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$OidcProviderTestResultCWProxy {
  OidcProviderTestResult id(String? id);

  OidcProviderTestResult idp(String? idp);

  OidcProviderTestResult issuer(String? issuer);

  OidcProviderTestResult clientId(String? clientId);

  OidcProviderTestResult redirectUris(Object? redirectUris);

  OidcProviderTestResult enabled(bool? enabled);

  OidcProviderTestResult reachable(bool? reachable);

  OidcProviderTestResult discoveryReachable(bool? discoveryReachable);

  OidcProviderTestResult jwksReachable(bool? jwksReachable);

  OidcProviderTestResult checkedAt(DateTime? checkedAt);

  OidcProviderTestResult latencyMs(int? latencyMs);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `OidcProviderTestResult(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// OidcProviderTestResult(...).copyWith(id: 12, name: "My name")
  /// ````
  OidcProviderTestResult call({
    String? id,
    String? idp,
    String? issuer,
    String? clientId,
    Object? redirectUris,
    bool? enabled,
    bool? reachable,
    bool? discoveryReachable,
    bool? jwksReachable,
    DateTime? checkedAt,
    int? latencyMs,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfOidcProviderTestResult.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfOidcProviderTestResult.copyWith.fieldName(...)`
class _$OidcProviderTestResultCWProxyImpl
    implements _$OidcProviderTestResultCWProxy {
  const _$OidcProviderTestResultCWProxyImpl(this._value);

  final OidcProviderTestResult _value;

  @override
  OidcProviderTestResult id(String? id) => this(id: id);

  @override
  OidcProviderTestResult idp(String? idp) => this(idp: idp);

  @override
  OidcProviderTestResult issuer(String? issuer) => this(issuer: issuer);

  @override
  OidcProviderTestResult clientId(String? clientId) => this(clientId: clientId);

  @override
  OidcProviderTestResult redirectUris(Object? redirectUris) =>
      this(redirectUris: redirectUris);

  @override
  OidcProviderTestResult enabled(bool? enabled) => this(enabled: enabled);

  @override
  OidcProviderTestResult reachable(bool? reachable) =>
      this(reachable: reachable);

  @override
  OidcProviderTestResult discoveryReachable(bool? discoveryReachable) =>
      this(discoveryReachable: discoveryReachable);

  @override
  OidcProviderTestResult jwksReachable(bool? jwksReachable) =>
      this(jwksReachable: jwksReachable);

  @override
  OidcProviderTestResult checkedAt(DateTime? checkedAt) =>
      this(checkedAt: checkedAt);

  @override
  OidcProviderTestResult latencyMs(int? latencyMs) =>
      this(latencyMs: latencyMs);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `OidcProviderTestResult(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// OidcProviderTestResult(...).copyWith(id: 12, name: "My name")
  /// ````
  OidcProviderTestResult call({
    Object? id = const $CopyWithPlaceholder(),
    Object? idp = const $CopyWithPlaceholder(),
    Object? issuer = const $CopyWithPlaceholder(),
    Object? clientId = const $CopyWithPlaceholder(),
    Object? redirectUris = const $CopyWithPlaceholder(),
    Object? enabled = const $CopyWithPlaceholder(),
    Object? reachable = const $CopyWithPlaceholder(),
    Object? discoveryReachable = const $CopyWithPlaceholder(),
    Object? jwksReachable = const $CopyWithPlaceholder(),
    Object? checkedAt = const $CopyWithPlaceholder(),
    Object? latencyMs = const $CopyWithPlaceholder(),
  }) {
    return OidcProviderTestResult(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String?,
      idp: idp == const $CopyWithPlaceholder()
          ? _value.idp
          // ignore: cast_nullable_to_non_nullable
          : idp as String?,
      issuer: issuer == const $CopyWithPlaceholder()
          ? _value.issuer
          // ignore: cast_nullable_to_non_nullable
          : issuer as String?,
      clientId: clientId == const $CopyWithPlaceholder()
          ? _value.clientId
          // ignore: cast_nullable_to_non_nullable
          : clientId as String?,
      redirectUris: redirectUris == const $CopyWithPlaceholder()
          ? _value.redirectUris
          // ignore: cast_nullable_to_non_nullable
          : redirectUris as Object?,
      enabled: enabled == const $CopyWithPlaceholder()
          ? _value.enabled
          // ignore: cast_nullable_to_non_nullable
          : enabled as bool?,
      reachable: reachable == const $CopyWithPlaceholder()
          ? _value.reachable
          // ignore: cast_nullable_to_non_nullable
          : reachable as bool?,
      discoveryReachable: discoveryReachable == const $CopyWithPlaceholder()
          ? _value.discoveryReachable
          // ignore: cast_nullable_to_non_nullable
          : discoveryReachable as bool?,
      jwksReachable: jwksReachable == const $CopyWithPlaceholder()
          ? _value.jwksReachable
          // ignore: cast_nullable_to_non_nullable
          : jwksReachable as bool?,
      checkedAt: checkedAt == const $CopyWithPlaceholder()
          ? _value.checkedAt
          // ignore: cast_nullable_to_non_nullable
          : checkedAt as DateTime?,
      latencyMs: latencyMs == const $CopyWithPlaceholder()
          ? _value.latencyMs
          // ignore: cast_nullable_to_non_nullable
          : latencyMs as int?,
    );
  }
}

extension $OidcProviderTestResultCopyWith on OidcProviderTestResult {
  /// Returns a callable class that can be used as follows: `instanceOfOidcProviderTestResult.copyWith(...)` or like so:`instanceOfOidcProviderTestResult.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$OidcProviderTestResultCWProxy get copyWith =>
      _$OidcProviderTestResultCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

OidcProviderTestResult _$OidcProviderTestResultFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'OidcProviderTestResult',
  json,
  ($checkedConvert) {
    final val = OidcProviderTestResult(
      id: $checkedConvert('id', (v) => v as String?),
      idp: $checkedConvert('idp', (v) => v as String?),
      issuer: $checkedConvert('issuer', (v) => v as String?),
      clientId: $checkedConvert('client_id', (v) => v as String?),
      redirectUris: $checkedConvert('redirect_uris', (v) => v),
      enabled: $checkedConvert('enabled', (v) => v as bool?),
      reachable: $checkedConvert('reachable', (v) => v as bool?),
      discoveryReachable: $checkedConvert(
        'discovery_reachable',
        (v) => v as bool?,
      ),
      jwksReachable: $checkedConvert('jwks_reachable', (v) => v as bool?),
      checkedAt: $checkedConvert(
        'checked_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      latencyMs: $checkedConvert('latency_ms', (v) => (v as num?)?.toInt()),
    );
    return val;
  },
  fieldKeyMap: const {
    'clientId': 'client_id',
    'redirectUris': 'redirect_uris',
    'discoveryReachable': 'discovery_reachable',
    'jwksReachable': 'jwks_reachable',
    'checkedAt': 'checked_at',
    'latencyMs': 'latency_ms',
  },
);

Map<String, dynamic> _$OidcProviderTestResultToJson(
  OidcProviderTestResult instance,
) => <String, dynamic>{
  'id': ?instance.id,
  'idp': ?instance.idp,
  'issuer': ?instance.issuer,
  'client_id': ?instance.clientId,
  'redirect_uris': ?instance.redirectUris,
  'enabled': ?instance.enabled,
  'reachable': ?instance.reachable,
  'discovery_reachable': ?instance.discoveryReachable,
  'jwks_reachable': ?instance.jwksReachable,
  'checked_at': ?instance.checkedAt?.toIso8601String(),
  'latency_ms': ?instance.latencyMs,
};
