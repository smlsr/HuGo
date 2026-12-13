// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'token_policy.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$TokenPolicyCWProxy {
  TokenPolicy tokenClass(TokenClass tokenClass);

  TokenPolicy accessTtlSeconds(int accessTtlSeconds);

  TokenPolicy maxLifetimeSeconds(int maxLifetimeSeconds);

  TokenPolicy idleExpirySeconds(int idleExpirySeconds);

  TokenPolicy reauthNotifyBeforeSeconds(int reauthNotifyBeforeSeconds);

  TokenPolicy reauthGraceSec(int reauthGraceSec);

  TokenPolicy platformMinAccessTtlSeconds(int? platformMinAccessTtlSeconds);

  TokenPolicy platformMaxAccessTtlSeconds(int? platformMaxAccessTtlSeconds);

  TokenPolicy minMaxLifetimeSec(int? minMaxLifetimeSec);

  TokenPolicy platformMaxLifetimeSeconds(int? platformMaxLifetimeSeconds);

  TokenPolicy minIdleExpirySec(int? minIdleExpirySec);

  TokenPolicy maxIdleExpirySec(int? maxIdleExpirySec);

  TokenPolicy updatedAt(DateTime updatedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `TokenPolicy(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// TokenPolicy(...).copyWith(id: 12, name: "My name")
  /// ````
  TokenPolicy call({
    TokenClass tokenClass,
    int accessTtlSeconds,
    int maxLifetimeSeconds,
    int idleExpirySeconds,
    int reauthNotifyBeforeSeconds,
    int reauthGraceSec,
    int? platformMinAccessTtlSeconds,
    int? platformMaxAccessTtlSeconds,
    int? minMaxLifetimeSec,
    int? platformMaxLifetimeSeconds,
    int? minIdleExpirySec,
    int? maxIdleExpirySec,
    DateTime updatedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfTokenPolicy.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfTokenPolicy.copyWith.fieldName(...)`
class _$TokenPolicyCWProxyImpl implements _$TokenPolicyCWProxy {
  const _$TokenPolicyCWProxyImpl(this._value);

  final TokenPolicy _value;

  @override
  TokenPolicy tokenClass(TokenClass tokenClass) => this(tokenClass: tokenClass);

  @override
  TokenPolicy accessTtlSeconds(int accessTtlSeconds) =>
      this(accessTtlSeconds: accessTtlSeconds);

  @override
  TokenPolicy maxLifetimeSeconds(int maxLifetimeSeconds) =>
      this(maxLifetimeSeconds: maxLifetimeSeconds);

  @override
  TokenPolicy idleExpirySeconds(int idleExpirySeconds) =>
      this(idleExpirySeconds: idleExpirySeconds);

  @override
  TokenPolicy reauthNotifyBeforeSeconds(int reauthNotifyBeforeSeconds) =>
      this(reauthNotifyBeforeSeconds: reauthNotifyBeforeSeconds);

  @override
  TokenPolicy reauthGraceSec(int reauthGraceSec) =>
      this(reauthGraceSec: reauthGraceSec);

  @override
  TokenPolicy platformMinAccessTtlSeconds(int? platformMinAccessTtlSeconds) =>
      this(platformMinAccessTtlSeconds: platformMinAccessTtlSeconds);

  @override
  TokenPolicy platformMaxAccessTtlSeconds(int? platformMaxAccessTtlSeconds) =>
      this(platformMaxAccessTtlSeconds: platformMaxAccessTtlSeconds);

  @override
  TokenPolicy minMaxLifetimeSec(int? minMaxLifetimeSec) =>
      this(minMaxLifetimeSec: minMaxLifetimeSec);

  @override
  TokenPolicy platformMaxLifetimeSeconds(int? platformMaxLifetimeSeconds) =>
      this(platformMaxLifetimeSeconds: platformMaxLifetimeSeconds);

  @override
  TokenPolicy minIdleExpirySec(int? minIdleExpirySec) =>
      this(minIdleExpirySec: minIdleExpirySec);

  @override
  TokenPolicy maxIdleExpirySec(int? maxIdleExpirySec) =>
      this(maxIdleExpirySec: maxIdleExpirySec);

  @override
  TokenPolicy updatedAt(DateTime updatedAt) => this(updatedAt: updatedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `TokenPolicy(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// TokenPolicy(...).copyWith(id: 12, name: "My name")
  /// ````
  TokenPolicy call({
    Object? tokenClass = const $CopyWithPlaceholder(),
    Object? accessTtlSeconds = const $CopyWithPlaceholder(),
    Object? maxLifetimeSeconds = const $CopyWithPlaceholder(),
    Object? idleExpirySeconds = const $CopyWithPlaceholder(),
    Object? reauthNotifyBeforeSeconds = const $CopyWithPlaceholder(),
    Object? reauthGraceSec = const $CopyWithPlaceholder(),
    Object? platformMinAccessTtlSeconds = const $CopyWithPlaceholder(),
    Object? platformMaxAccessTtlSeconds = const $CopyWithPlaceholder(),
    Object? minMaxLifetimeSec = const $CopyWithPlaceholder(),
    Object? platformMaxLifetimeSeconds = const $CopyWithPlaceholder(),
    Object? minIdleExpirySec = const $CopyWithPlaceholder(),
    Object? maxIdleExpirySec = const $CopyWithPlaceholder(),
    Object? updatedAt = const $CopyWithPlaceholder(),
  }) {
    return TokenPolicy(
      tokenClass: tokenClass == const $CopyWithPlaceholder()
          ? _value.tokenClass
          // ignore: cast_nullable_to_non_nullable
          : tokenClass as TokenClass,
      accessTtlSeconds: accessTtlSeconds == const $CopyWithPlaceholder()
          ? _value.accessTtlSeconds
          // ignore: cast_nullable_to_non_nullable
          : accessTtlSeconds as int,
      maxLifetimeSeconds: maxLifetimeSeconds == const $CopyWithPlaceholder()
          ? _value.maxLifetimeSeconds
          // ignore: cast_nullable_to_non_nullable
          : maxLifetimeSeconds as int,
      idleExpirySeconds: idleExpirySeconds == const $CopyWithPlaceholder()
          ? _value.idleExpirySeconds
          // ignore: cast_nullable_to_non_nullable
          : idleExpirySeconds as int,
      reauthNotifyBeforeSeconds:
          reauthNotifyBeforeSeconds == const $CopyWithPlaceholder()
          ? _value.reauthNotifyBeforeSeconds
          // ignore: cast_nullable_to_non_nullable
          : reauthNotifyBeforeSeconds as int,
      reauthGraceSec: reauthGraceSec == const $CopyWithPlaceholder()
          ? _value.reauthGraceSec
          // ignore: cast_nullable_to_non_nullable
          : reauthGraceSec as int,
      platformMinAccessTtlSeconds:
          platformMinAccessTtlSeconds == const $CopyWithPlaceholder()
          ? _value.platformMinAccessTtlSeconds
          // ignore: cast_nullable_to_non_nullable
          : platformMinAccessTtlSeconds as int?,
      platformMaxAccessTtlSeconds:
          platformMaxAccessTtlSeconds == const $CopyWithPlaceholder()
          ? _value.platformMaxAccessTtlSeconds
          // ignore: cast_nullable_to_non_nullable
          : platformMaxAccessTtlSeconds as int?,
      minMaxLifetimeSec: minMaxLifetimeSec == const $CopyWithPlaceholder()
          ? _value.minMaxLifetimeSec
          // ignore: cast_nullable_to_non_nullable
          : minMaxLifetimeSec as int?,
      platformMaxLifetimeSeconds:
          platformMaxLifetimeSeconds == const $CopyWithPlaceholder()
          ? _value.platformMaxLifetimeSeconds
          // ignore: cast_nullable_to_non_nullable
          : platformMaxLifetimeSeconds as int?,
      minIdleExpirySec: minIdleExpirySec == const $CopyWithPlaceholder()
          ? _value.minIdleExpirySec
          // ignore: cast_nullable_to_non_nullable
          : minIdleExpirySec as int?,
      maxIdleExpirySec: maxIdleExpirySec == const $CopyWithPlaceholder()
          ? _value.maxIdleExpirySec
          // ignore: cast_nullable_to_non_nullable
          : maxIdleExpirySec as int?,
      updatedAt: updatedAt == const $CopyWithPlaceholder()
          ? _value.updatedAt
          // ignore: cast_nullable_to_non_nullable
          : updatedAt as DateTime,
    );
  }
}

extension $TokenPolicyCopyWith on TokenPolicy {
  /// Returns a callable class that can be used as follows: `instanceOfTokenPolicy.copyWith(...)` or like so:`instanceOfTokenPolicy.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$TokenPolicyCWProxy get copyWith => _$TokenPolicyCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

TokenPolicy _$TokenPolicyFromJson(Map<String, dynamic> json) => $checkedCreate(
  'TokenPolicy',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'token_class',
        'access_ttl_seconds',
        'max_lifetime_seconds',
        'idle_expiry_seconds',
        'reauth_notify_before_seconds',
        'reauth_grace_sec',
        'updated_at',
      ],
    );
    final val = TokenPolicy(
      tokenClass: $checkedConvert(
        'token_class',
        (v) => $enumDecode(_$TokenClassEnumMap, v),
      ),
      accessTtlSeconds: $checkedConvert(
        'access_ttl_seconds',
        (v) => (v as num).toInt(),
      ),
      maxLifetimeSeconds: $checkedConvert(
        'max_lifetime_seconds',
        (v) => (v as num).toInt(),
      ),
      idleExpirySeconds: $checkedConvert(
        'idle_expiry_seconds',
        (v) => (v as num).toInt(),
      ),
      reauthNotifyBeforeSeconds: $checkedConvert(
        'reauth_notify_before_seconds',
        (v) => (v as num).toInt(),
      ),
      reauthGraceSec: $checkedConvert(
        'reauth_grace_sec',
        (v) => (v as num).toInt(),
      ),
      platformMinAccessTtlSeconds: $checkedConvert(
        'platform_min_access_ttl_seconds',
        (v) => (v as num?)?.toInt(),
      ),
      platformMaxAccessTtlSeconds: $checkedConvert(
        'platform_max_access_ttl_seconds',
        (v) => (v as num?)?.toInt(),
      ),
      minMaxLifetimeSec: $checkedConvert(
        'min_max_lifetime_sec',
        (v) => (v as num?)?.toInt(),
      ),
      platformMaxLifetimeSeconds: $checkedConvert(
        'platform_max_lifetime_seconds',
        (v) => (v as num?)?.toInt(),
      ),
      minIdleExpirySec: $checkedConvert(
        'min_idle_expiry_sec',
        (v) => (v as num?)?.toInt(),
      ),
      maxIdleExpirySec: $checkedConvert(
        'max_idle_expiry_sec',
        (v) => (v as num?)?.toInt(),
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
    'accessTtlSeconds': 'access_ttl_seconds',
    'maxLifetimeSeconds': 'max_lifetime_seconds',
    'idleExpirySeconds': 'idle_expiry_seconds',
    'reauthNotifyBeforeSeconds': 'reauth_notify_before_seconds',
    'reauthGraceSec': 'reauth_grace_sec',
    'platformMinAccessTtlSeconds': 'platform_min_access_ttl_seconds',
    'platformMaxAccessTtlSeconds': 'platform_max_access_ttl_seconds',
    'minMaxLifetimeSec': 'min_max_lifetime_sec',
    'platformMaxLifetimeSeconds': 'platform_max_lifetime_seconds',
    'minIdleExpirySec': 'min_idle_expiry_sec',
    'maxIdleExpirySec': 'max_idle_expiry_sec',
    'updatedAt': 'updated_at',
  },
);

Map<String, dynamic> _$TokenPolicyToJson(TokenPolicy instance) =>
    <String, dynamic>{
      'token_class': _$TokenClassEnumMap[instance.tokenClass]!,
      'access_ttl_seconds': instance.accessTtlSeconds,
      'max_lifetime_seconds': instance.maxLifetimeSeconds,
      'idle_expiry_seconds': instance.idleExpirySeconds,
      'reauth_notify_before_seconds': instance.reauthNotifyBeforeSeconds,
      'reauth_grace_sec': instance.reauthGraceSec,
      'platform_min_access_ttl_seconds': ?instance.platformMinAccessTtlSeconds,
      'platform_max_access_ttl_seconds': ?instance.platformMaxAccessTtlSeconds,
      'min_max_lifetime_sec': ?instance.minMaxLifetimeSec,
      'platform_max_lifetime_seconds': ?instance.platformMaxLifetimeSeconds,
      'min_idle_expiry_sec': ?instance.minIdleExpirySec,
      'max_idle_expiry_sec': ?instance.maxIdleExpirySec,
      'updated_at': instance.updatedAt.toIso8601String(),
    };

const _$TokenClassEnumMap = {
  TokenClass.TokenClassWebSession: 'web_session',
  TokenClass.TokenClassInteractiveApp: 'interactive_app',
  TokenClass.TokenClassCompanionDaemon: 'companion_daemon',
  TokenClass.TokenClassSubagentWorker: 'subagent_worker',
  TokenClass.TokenClassApiKey: 'api_key',
};
