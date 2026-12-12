// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_token_policy.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformTokenPolicyCWProxy {
  PlatformTokenPolicy tokenClass(TokenClass tokenClass);

  PlatformTokenPolicy defaultAccessTtlSeconds(int defaultAccessTtlSeconds);

  PlatformTokenPolicy defaultMaxLifetimeSeconds(int defaultMaxLifetimeSeconds);

  PlatformTokenPolicy defaultIdleExpirySeconds(int defaultIdleExpirySeconds);

  PlatformTokenPolicy minAccessTtlSeconds(int minAccessTtlSeconds);

  PlatformTokenPolicy maxAccessTtlSeconds(int maxAccessTtlSeconds);

  PlatformTokenPolicy maxLifetimeCeilingSeconds(int maxLifetimeCeilingSeconds);

  PlatformTokenPolicy updatedAt(DateTime updatedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformTokenPolicy(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformTokenPolicy(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformTokenPolicy call({
    TokenClass tokenClass,
    int defaultAccessTtlSeconds,
    int defaultMaxLifetimeSeconds,
    int defaultIdleExpirySeconds,
    int minAccessTtlSeconds,
    int maxAccessTtlSeconds,
    int maxLifetimeCeilingSeconds,
    DateTime updatedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformTokenPolicy.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformTokenPolicy.copyWith.fieldName(...)`
class _$PlatformTokenPolicyCWProxyImpl implements _$PlatformTokenPolicyCWProxy {
  const _$PlatformTokenPolicyCWProxyImpl(this._value);

  final PlatformTokenPolicy _value;

  @override
  PlatformTokenPolicy tokenClass(TokenClass tokenClass) =>
      this(tokenClass: tokenClass);

  @override
  PlatformTokenPolicy defaultAccessTtlSeconds(int defaultAccessTtlSeconds) =>
      this(defaultAccessTtlSeconds: defaultAccessTtlSeconds);

  @override
  PlatformTokenPolicy defaultMaxLifetimeSeconds(
    int defaultMaxLifetimeSeconds,
  ) => this(defaultMaxLifetimeSeconds: defaultMaxLifetimeSeconds);

  @override
  PlatformTokenPolicy defaultIdleExpirySeconds(int defaultIdleExpirySeconds) =>
      this(defaultIdleExpirySeconds: defaultIdleExpirySeconds);

  @override
  PlatformTokenPolicy minAccessTtlSeconds(int minAccessTtlSeconds) =>
      this(minAccessTtlSeconds: minAccessTtlSeconds);

  @override
  PlatformTokenPolicy maxAccessTtlSeconds(int maxAccessTtlSeconds) =>
      this(maxAccessTtlSeconds: maxAccessTtlSeconds);

  @override
  PlatformTokenPolicy maxLifetimeCeilingSeconds(
    int maxLifetimeCeilingSeconds,
  ) => this(maxLifetimeCeilingSeconds: maxLifetimeCeilingSeconds);

  @override
  PlatformTokenPolicy updatedAt(DateTime updatedAt) =>
      this(updatedAt: updatedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformTokenPolicy(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformTokenPolicy(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformTokenPolicy call({
    Object? tokenClass = const $CopyWithPlaceholder(),
    Object? defaultAccessTtlSeconds = const $CopyWithPlaceholder(),
    Object? defaultMaxLifetimeSeconds = const $CopyWithPlaceholder(),
    Object? defaultIdleExpirySeconds = const $CopyWithPlaceholder(),
    Object? minAccessTtlSeconds = const $CopyWithPlaceholder(),
    Object? maxAccessTtlSeconds = const $CopyWithPlaceholder(),
    Object? maxLifetimeCeilingSeconds = const $CopyWithPlaceholder(),
    Object? updatedAt = const $CopyWithPlaceholder(),
  }) {
    return PlatformTokenPolicy(
      tokenClass: tokenClass == const $CopyWithPlaceholder()
          ? _value.tokenClass
          // ignore: cast_nullable_to_non_nullable
          : tokenClass as TokenClass,
      defaultAccessTtlSeconds:
          defaultAccessTtlSeconds == const $CopyWithPlaceholder()
          ? _value.defaultAccessTtlSeconds
          // ignore: cast_nullable_to_non_nullable
          : defaultAccessTtlSeconds as int,
      defaultMaxLifetimeSeconds:
          defaultMaxLifetimeSeconds == const $CopyWithPlaceholder()
          ? _value.defaultMaxLifetimeSeconds
          // ignore: cast_nullable_to_non_nullable
          : defaultMaxLifetimeSeconds as int,
      defaultIdleExpirySeconds:
          defaultIdleExpirySeconds == const $CopyWithPlaceholder()
          ? _value.defaultIdleExpirySeconds
          // ignore: cast_nullable_to_non_nullable
          : defaultIdleExpirySeconds as int,
      minAccessTtlSeconds: minAccessTtlSeconds == const $CopyWithPlaceholder()
          ? _value.minAccessTtlSeconds
          // ignore: cast_nullable_to_non_nullable
          : minAccessTtlSeconds as int,
      maxAccessTtlSeconds: maxAccessTtlSeconds == const $CopyWithPlaceholder()
          ? _value.maxAccessTtlSeconds
          // ignore: cast_nullable_to_non_nullable
          : maxAccessTtlSeconds as int,
      maxLifetimeCeilingSeconds:
          maxLifetimeCeilingSeconds == const $CopyWithPlaceholder()
          ? _value.maxLifetimeCeilingSeconds
          // ignore: cast_nullable_to_non_nullable
          : maxLifetimeCeilingSeconds as int,
      updatedAt: updatedAt == const $CopyWithPlaceholder()
          ? _value.updatedAt
          // ignore: cast_nullable_to_non_nullable
          : updatedAt as DateTime,
    );
  }
}

extension $PlatformTokenPolicyCopyWith on PlatformTokenPolicy {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformTokenPolicy.copyWith(...)` or like so:`instanceOfPlatformTokenPolicy.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformTokenPolicyCWProxy get copyWith =>
      _$PlatformTokenPolicyCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformTokenPolicy _$PlatformTokenPolicyFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'PlatformTokenPolicy',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'token_class',
            'default_access_ttl_seconds',
            'default_max_lifetime_seconds',
            'default_idle_expiry_seconds',
            'min_access_ttl_seconds',
            'max_access_ttl_seconds',
            'max_lifetime_ceiling_seconds',
            'updated_at',
          ],
        );
        final val = PlatformTokenPolicy(
          tokenClass: $checkedConvert(
            'token_class',
            (v) => $enumDecode(_$TokenClassEnumMap, v),
          ),
          defaultAccessTtlSeconds: $checkedConvert(
            'default_access_ttl_seconds',
            (v) => (v as num).toInt(),
          ),
          defaultMaxLifetimeSeconds: $checkedConvert(
            'default_max_lifetime_seconds',
            (v) => (v as num).toInt(),
          ),
          defaultIdleExpirySeconds: $checkedConvert(
            'default_idle_expiry_seconds',
            (v) => (v as num).toInt(),
          ),
          minAccessTtlSeconds: $checkedConvert(
            'min_access_ttl_seconds',
            (v) => (v as num).toInt(),
          ),
          maxAccessTtlSeconds: $checkedConvert(
            'max_access_ttl_seconds',
            (v) => (v as num).toInt(),
          ),
          maxLifetimeCeilingSeconds: $checkedConvert(
            'max_lifetime_ceiling_seconds',
            (v) => (v as num).toInt(),
          ),
          updatedAt: $checkedConvert(
            'updated_at',
            (v) => DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'tokenClass': 'token_class',
        'defaultAccessTtlSeconds': 'default_access_ttl_seconds',
        'defaultMaxLifetimeSeconds': 'default_max_lifetime_seconds',
        'defaultIdleExpirySeconds': 'default_idle_expiry_seconds',
        'minAccessTtlSeconds': 'min_access_ttl_seconds',
        'maxAccessTtlSeconds': 'max_access_ttl_seconds',
        'maxLifetimeCeilingSeconds': 'max_lifetime_ceiling_seconds',
        'updatedAt': 'updated_at',
      },
    );

Map<String, dynamic> _$PlatformTokenPolicyToJson(
  PlatformTokenPolicy instance,
) => <String, dynamic>{
  'token_class': _$TokenClassEnumMap[instance.tokenClass]!,
  'default_access_ttl_seconds': instance.defaultAccessTtlSeconds,
  'default_max_lifetime_seconds': instance.defaultMaxLifetimeSeconds,
  'default_idle_expiry_seconds': instance.defaultIdleExpirySeconds,
  'min_access_ttl_seconds': instance.minAccessTtlSeconds,
  'max_access_ttl_seconds': instance.maxAccessTtlSeconds,
  'max_lifetime_ceiling_seconds': instance.maxLifetimeCeilingSeconds,
  'updated_at': instance.updatedAt.toIso8601String(),
};

const _$TokenClassEnumMap = {
  TokenClass.TokenClassWebSession: 'web_session',
  TokenClass.TokenClassInteractiveApp: 'interactive_app',
  TokenClass.TokenClassCompanionDaemon: 'companion_daemon',
  TokenClass.TokenClassSubagentWorker: 'subagent_worker',
  TokenClass.TokenClassApiKey: 'api_key',
};
