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

  PlatformTokenPolicy minMaxLifetimeSec(int minMaxLifetimeSec);

  PlatformTokenPolicy maxLifetimeCeilingSeconds(int maxLifetimeCeilingSeconds);

  PlatformTokenPolicy minIdleExpirySec(int minIdleExpirySec);

  PlatformTokenPolicy maxIdleExpirySec(int maxIdleExpirySec);

  PlatformTokenPolicy reauthGraceSec(int reauthGraceSec);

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
    int minMaxLifetimeSec,
    int maxLifetimeCeilingSeconds,
    int minIdleExpirySec,
    int maxIdleExpirySec,
    int reauthGraceSec,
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
  PlatformTokenPolicy minMaxLifetimeSec(int minMaxLifetimeSec) =>
      this(minMaxLifetimeSec: minMaxLifetimeSec);

  @override
  PlatformTokenPolicy maxLifetimeCeilingSeconds(
    int maxLifetimeCeilingSeconds,
  ) => this(maxLifetimeCeilingSeconds: maxLifetimeCeilingSeconds);

  @override
  PlatformTokenPolicy minIdleExpirySec(int minIdleExpirySec) =>
      this(minIdleExpirySec: minIdleExpirySec);

  @override
  PlatformTokenPolicy maxIdleExpirySec(int maxIdleExpirySec) =>
      this(maxIdleExpirySec: maxIdleExpirySec);

  @override
  PlatformTokenPolicy reauthGraceSec(int reauthGraceSec) =>
      this(reauthGraceSec: reauthGraceSec);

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
    Object? minMaxLifetimeSec = const $CopyWithPlaceholder(),
    Object? maxLifetimeCeilingSeconds = const $CopyWithPlaceholder(),
    Object? minIdleExpirySec = const $CopyWithPlaceholder(),
    Object? maxIdleExpirySec = const $CopyWithPlaceholder(),
    Object? reauthGraceSec = const $CopyWithPlaceholder(),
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
      minMaxLifetimeSec: minMaxLifetimeSec == const $CopyWithPlaceholder()
          ? _value.minMaxLifetimeSec
          // ignore: cast_nullable_to_non_nullable
          : minMaxLifetimeSec as int,
      maxLifetimeCeilingSeconds:
          maxLifetimeCeilingSeconds == const $CopyWithPlaceholder()
          ? _value.maxLifetimeCeilingSeconds
          // ignore: cast_nullable_to_non_nullable
          : maxLifetimeCeilingSeconds as int,
      minIdleExpirySec: minIdleExpirySec == const $CopyWithPlaceholder()
          ? _value.minIdleExpirySec
          // ignore: cast_nullable_to_non_nullable
          : minIdleExpirySec as int,
      maxIdleExpirySec: maxIdleExpirySec == const $CopyWithPlaceholder()
          ? _value.maxIdleExpirySec
          // ignore: cast_nullable_to_non_nullable
          : maxIdleExpirySec as int,
      reauthGraceSec: reauthGraceSec == const $CopyWithPlaceholder()
          ? _value.reauthGraceSec
          // ignore: cast_nullable_to_non_nullable
          : reauthGraceSec as int,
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
            'min_max_lifetime_sec',
            'max_lifetime_ceiling_seconds',
            'min_idle_expiry_sec',
            'max_idle_expiry_sec',
            'reauth_grace_sec',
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
          minMaxLifetimeSec: $checkedConvert(
            'min_max_lifetime_sec',
            (v) => (v as num).toInt(),
          ),
          maxLifetimeCeilingSeconds: $checkedConvert(
            'max_lifetime_ceiling_seconds',
            (v) => (v as num).toInt(),
          ),
          minIdleExpirySec: $checkedConvert(
            'min_idle_expiry_sec',
            (v) => (v as num).toInt(),
          ),
          maxIdleExpirySec: $checkedConvert(
            'max_idle_expiry_sec',
            (v) => (v as num).toInt(),
          ),
          reauthGraceSec: $checkedConvert(
            'reauth_grace_sec',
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
        'minMaxLifetimeSec': 'min_max_lifetime_sec',
        'maxLifetimeCeilingSeconds': 'max_lifetime_ceiling_seconds',
        'minIdleExpirySec': 'min_idle_expiry_sec',
        'maxIdleExpirySec': 'max_idle_expiry_sec',
        'reauthGraceSec': 'reauth_grace_sec',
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
  'min_max_lifetime_sec': instance.minMaxLifetimeSec,
  'max_lifetime_ceiling_seconds': instance.maxLifetimeCeilingSeconds,
  'min_idle_expiry_sec': instance.minIdleExpirySec,
  'max_idle_expiry_sec': instance.maxIdleExpirySec,
  'reauth_grace_sec': instance.reauthGraceSec,
  'updated_at': instance.updatedAt.toIso8601String(),
};

const _$TokenClassEnumMap = {
  TokenClass.TokenClassWebSession: 'web_session',
  TokenClass.TokenClassInteractiveApp: 'interactive_app',
  TokenClass.TokenClassCompanionDaemon: 'companion_daemon',
  TokenClass.TokenClassSubagentWorker: 'subagent_worker',
  TokenClass.TokenClassApiKey: 'api_key',
};
