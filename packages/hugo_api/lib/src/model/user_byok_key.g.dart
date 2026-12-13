// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'user_byok_key.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$UserByokKeyCWProxy {
  UserByokKey id(String id);

  UserByokKey accountId(String accountId);

  UserByokKey userId(String userId);

  UserByokKey provider(ByokProvider provider);

  UserByokKey providerDisplayName(String providerDisplayName);

  UserByokKey label(String label);

  UserByokKey baseUrl(String? baseUrl);

  UserByokKey routingPlane(InferenceRoutingPlane routingPlane);

  UserByokKey fingerprint(String fingerprint);

  UserByokKey status(ByokKeyStatus status);

  UserByokKey version(int version);

  UserByokKey createdAt(DateTime createdAt);

  UserByokKey rotatedAt(DateTime? rotatedAt);

  UserByokKey revokedAt(DateTime? revokedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UserByokKey(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UserByokKey(...).copyWith(id: 12, name: "My name")
  /// ````
  UserByokKey call({
    String id,
    String accountId,
    String userId,
    ByokProvider provider,
    String providerDisplayName,
    String label,
    String? baseUrl,
    InferenceRoutingPlane routingPlane,
    String fingerprint,
    ByokKeyStatus status,
    int version,
    DateTime createdAt,
    DateTime? rotatedAt,
    DateTime? revokedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfUserByokKey.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfUserByokKey.copyWith.fieldName(...)`
class _$UserByokKeyCWProxyImpl implements _$UserByokKeyCWProxy {
  const _$UserByokKeyCWProxyImpl(this._value);

  final UserByokKey _value;

  @override
  UserByokKey id(String id) => this(id: id);

  @override
  UserByokKey accountId(String accountId) => this(accountId: accountId);

  @override
  UserByokKey userId(String userId) => this(userId: userId);

  @override
  UserByokKey provider(ByokProvider provider) => this(provider: provider);

  @override
  UserByokKey providerDisplayName(String providerDisplayName) =>
      this(providerDisplayName: providerDisplayName);

  @override
  UserByokKey label(String label) => this(label: label);

  @override
  UserByokKey baseUrl(String? baseUrl) => this(baseUrl: baseUrl);

  @override
  UserByokKey routingPlane(InferenceRoutingPlane routingPlane) =>
      this(routingPlane: routingPlane);

  @override
  UserByokKey fingerprint(String fingerprint) => this(fingerprint: fingerprint);

  @override
  UserByokKey status(ByokKeyStatus status) => this(status: status);

  @override
  UserByokKey version(int version) => this(version: version);

  @override
  UserByokKey createdAt(DateTime createdAt) => this(createdAt: createdAt);

  @override
  UserByokKey rotatedAt(DateTime? rotatedAt) => this(rotatedAt: rotatedAt);

  @override
  UserByokKey revokedAt(DateTime? revokedAt) => this(revokedAt: revokedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UserByokKey(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UserByokKey(...).copyWith(id: 12, name: "My name")
  /// ````
  UserByokKey call({
    Object? id = const $CopyWithPlaceholder(),
    Object? accountId = const $CopyWithPlaceholder(),
    Object? userId = const $CopyWithPlaceholder(),
    Object? provider = const $CopyWithPlaceholder(),
    Object? providerDisplayName = const $CopyWithPlaceholder(),
    Object? label = const $CopyWithPlaceholder(),
    Object? baseUrl = const $CopyWithPlaceholder(),
    Object? routingPlane = const $CopyWithPlaceholder(),
    Object? fingerprint = const $CopyWithPlaceholder(),
    Object? status = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
    Object? rotatedAt = const $CopyWithPlaceholder(),
    Object? revokedAt = const $CopyWithPlaceholder(),
  }) {
    return UserByokKey(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      accountId: accountId == const $CopyWithPlaceholder()
          ? _value.accountId
          // ignore: cast_nullable_to_non_nullable
          : accountId as String,
      userId: userId == const $CopyWithPlaceholder()
          ? _value.userId
          // ignore: cast_nullable_to_non_nullable
          : userId as String,
      provider: provider == const $CopyWithPlaceholder()
          ? _value.provider
          // ignore: cast_nullable_to_non_nullable
          : provider as ByokProvider,
      providerDisplayName: providerDisplayName == const $CopyWithPlaceholder()
          ? _value.providerDisplayName
          // ignore: cast_nullable_to_non_nullable
          : providerDisplayName as String,
      label: label == const $CopyWithPlaceholder()
          ? _value.label
          // ignore: cast_nullable_to_non_nullable
          : label as String,
      baseUrl: baseUrl == const $CopyWithPlaceholder()
          ? _value.baseUrl
          // ignore: cast_nullable_to_non_nullable
          : baseUrl as String?,
      routingPlane: routingPlane == const $CopyWithPlaceholder()
          ? _value.routingPlane
          // ignore: cast_nullable_to_non_nullable
          : routingPlane as InferenceRoutingPlane,
      fingerprint: fingerprint == const $CopyWithPlaceholder()
          ? _value.fingerprint
          // ignore: cast_nullable_to_non_nullable
          : fingerprint as String,
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as ByokKeyStatus,
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as int,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime,
      rotatedAt: rotatedAt == const $CopyWithPlaceholder()
          ? _value.rotatedAt
          // ignore: cast_nullable_to_non_nullable
          : rotatedAt as DateTime?,
      revokedAt: revokedAt == const $CopyWithPlaceholder()
          ? _value.revokedAt
          // ignore: cast_nullable_to_non_nullable
          : revokedAt as DateTime?,
    );
  }
}

extension $UserByokKeyCopyWith on UserByokKey {
  /// Returns a callable class that can be used as follows: `instanceOfUserByokKey.copyWith(...)` or like so:`instanceOfUserByokKey.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$UserByokKeyCWProxy get copyWith => _$UserByokKeyCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

UserByokKey _$UserByokKeyFromJson(Map<String, dynamic> json) => $checkedCreate(
  'UserByokKey',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'id',
        'account_id',
        'user_id',
        'provider',
        'provider_display_name',
        'label',
        'routing_plane',
        'fingerprint',
        'status',
        'version',
        'created_at',
      ],
    );
    final val = UserByokKey(
      id: $checkedConvert('id', (v) => v as String),
      accountId: $checkedConvert('account_id', (v) => v as String),
      userId: $checkedConvert('user_id', (v) => v as String),
      provider: $checkedConvert(
        'provider',
        (v) => $enumDecode(_$ByokProviderEnumMap, v),
      ),
      providerDisplayName: $checkedConvert(
        'provider_display_name',
        (v) => v as String,
      ),
      label: $checkedConvert('label', (v) => v as String),
      baseUrl: $checkedConvert('base_url', (v) => v as String?),
      routingPlane: $checkedConvert(
        'routing_plane',
        (v) => $enumDecode(_$InferenceRoutingPlaneEnumMap, v),
      ),
      fingerprint: $checkedConvert('fingerprint', (v) => v as String),
      status: $checkedConvert(
        'status',
        (v) => $enumDecode(_$ByokKeyStatusEnumMap, v),
      ),
      version: $checkedConvert('version', (v) => (v as num).toInt()),
      createdAt: $checkedConvert(
        'created_at',
        (v) => DateTime.parse(v as String),
      ),
      rotatedAt: $checkedConvert(
        'rotated_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      revokedAt: $checkedConvert(
        'revoked_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'accountId': 'account_id',
    'userId': 'user_id',
    'providerDisplayName': 'provider_display_name',
    'baseUrl': 'base_url',
    'routingPlane': 'routing_plane',
    'createdAt': 'created_at',
    'rotatedAt': 'rotated_at',
    'revokedAt': 'revoked_at',
  },
);

Map<String, dynamic> _$UserByokKeyToJson(UserByokKey instance) =>
    <String, dynamic>{
      'id': instance.id,
      'account_id': instance.accountId,
      'user_id': instance.userId,
      'provider': _$ByokProviderEnumMap[instance.provider]!,
      'provider_display_name': instance.providerDisplayName,
      'label': instance.label,
      'base_url': ?instance.baseUrl,
      'routing_plane': _$InferenceRoutingPlaneEnumMap[instance.routingPlane]!,
      'fingerprint': instance.fingerprint,
      'status': _$ByokKeyStatusEnumMap[instance.status]!,
      'version': instance.version,
      'created_at': instance.createdAt.toIso8601String(),
      'rotated_at': ?instance.rotatedAt?.toIso8601String(),
      'revoked_at': ?instance.revokedAt?.toIso8601String(),
    };

const _$ByokProviderEnumMap = {
  ByokProvider.openai: 'openai',
  ByokProvider.anthropic: 'anthropic',
  ByokProvider.google: 'google',
  ByokProvider.xai: 'xai',
  ByokProvider.compat: 'compat',
};

const _$InferenceRoutingPlaneEnumMap = {
  InferenceRoutingPlane.cloudBifrost: 'cloud_bifrost',
  InferenceRoutingPlane.directProvider: 'direct_provider',
};

const _$ByokKeyStatusEnumMap = {
  ByokKeyStatus.active: 'active',
  ByokKeyStatus.revoked: 'revoked',
};
