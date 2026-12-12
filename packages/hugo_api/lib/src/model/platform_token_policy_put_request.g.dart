// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_token_policy_put_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformTokenPolicyPutRequestCWProxy {
  PlatformTokenPolicyPutRequest defaultAccessTtlSeconds(
    int defaultAccessTtlSeconds,
  );

  PlatformTokenPolicyPutRequest defaultMaxLifetimeSeconds(
    int defaultMaxLifetimeSeconds,
  );

  PlatformTokenPolicyPutRequest defaultIdleExpirySeconds(
    int defaultIdleExpirySeconds,
  );

  PlatformTokenPolicyPutRequest minAccessTtlSeconds(int minAccessTtlSeconds);

  PlatformTokenPolicyPutRequest maxAccessTtlSeconds(int maxAccessTtlSeconds);

  PlatformTokenPolicyPutRequest maxLifetimeCeilingSeconds(
    int maxLifetimeCeilingSeconds,
  );

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformTokenPolicyPutRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformTokenPolicyPutRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformTokenPolicyPutRequest call({
    int defaultAccessTtlSeconds,
    int defaultMaxLifetimeSeconds,
    int defaultIdleExpirySeconds,
    int minAccessTtlSeconds,
    int maxAccessTtlSeconds,
    int maxLifetimeCeilingSeconds,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformTokenPolicyPutRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformTokenPolicyPutRequest.copyWith.fieldName(...)`
class _$PlatformTokenPolicyPutRequestCWProxyImpl
    implements _$PlatformTokenPolicyPutRequestCWProxy {
  const _$PlatformTokenPolicyPutRequestCWProxyImpl(this._value);

  final PlatformTokenPolicyPutRequest _value;

  @override
  PlatformTokenPolicyPutRequest defaultAccessTtlSeconds(
    int defaultAccessTtlSeconds,
  ) => this(defaultAccessTtlSeconds: defaultAccessTtlSeconds);

  @override
  PlatformTokenPolicyPutRequest defaultMaxLifetimeSeconds(
    int defaultMaxLifetimeSeconds,
  ) => this(defaultMaxLifetimeSeconds: defaultMaxLifetimeSeconds);

  @override
  PlatformTokenPolicyPutRequest defaultIdleExpirySeconds(
    int defaultIdleExpirySeconds,
  ) => this(defaultIdleExpirySeconds: defaultIdleExpirySeconds);

  @override
  PlatformTokenPolicyPutRequest minAccessTtlSeconds(int minAccessTtlSeconds) =>
      this(minAccessTtlSeconds: minAccessTtlSeconds);

  @override
  PlatformTokenPolicyPutRequest maxAccessTtlSeconds(int maxAccessTtlSeconds) =>
      this(maxAccessTtlSeconds: maxAccessTtlSeconds);

  @override
  PlatformTokenPolicyPutRequest maxLifetimeCeilingSeconds(
    int maxLifetimeCeilingSeconds,
  ) => this(maxLifetimeCeilingSeconds: maxLifetimeCeilingSeconds);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformTokenPolicyPutRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformTokenPolicyPutRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformTokenPolicyPutRequest call({
    Object? defaultAccessTtlSeconds = const $CopyWithPlaceholder(),
    Object? defaultMaxLifetimeSeconds = const $CopyWithPlaceholder(),
    Object? defaultIdleExpirySeconds = const $CopyWithPlaceholder(),
    Object? minAccessTtlSeconds = const $CopyWithPlaceholder(),
    Object? maxAccessTtlSeconds = const $CopyWithPlaceholder(),
    Object? maxLifetimeCeilingSeconds = const $CopyWithPlaceholder(),
  }) {
    return PlatformTokenPolicyPutRequest(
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
    );
  }
}

extension $PlatformTokenPolicyPutRequestCopyWith
    on PlatformTokenPolicyPutRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformTokenPolicyPutRequest.copyWith(...)` or like so:`instanceOfPlatformTokenPolicyPutRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformTokenPolicyPutRequestCWProxy get copyWith =>
      _$PlatformTokenPolicyPutRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformTokenPolicyPutRequest _$PlatformTokenPolicyPutRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PlatformTokenPolicyPutRequest',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'default_access_ttl_seconds',
        'default_max_lifetime_seconds',
        'default_idle_expiry_seconds',
        'min_access_ttl_seconds',
        'max_access_ttl_seconds',
        'max_lifetime_ceiling_seconds',
      ],
    );
    final val = PlatformTokenPolicyPutRequest(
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
    );
    return val;
  },
  fieldKeyMap: const {
    'defaultAccessTtlSeconds': 'default_access_ttl_seconds',
    'defaultMaxLifetimeSeconds': 'default_max_lifetime_seconds',
    'defaultIdleExpirySeconds': 'default_idle_expiry_seconds',
    'minAccessTtlSeconds': 'min_access_ttl_seconds',
    'maxAccessTtlSeconds': 'max_access_ttl_seconds',
    'maxLifetimeCeilingSeconds': 'max_lifetime_ceiling_seconds',
  },
);

Map<String, dynamic> _$PlatformTokenPolicyPutRequestToJson(
  PlatformTokenPolicyPutRequest instance,
) => <String, dynamic>{
  'default_access_ttl_seconds': instance.defaultAccessTtlSeconds,
  'default_max_lifetime_seconds': instance.defaultMaxLifetimeSeconds,
  'default_idle_expiry_seconds': instance.defaultIdleExpirySeconds,
  'min_access_ttl_seconds': instance.minAccessTtlSeconds,
  'max_access_ttl_seconds': instance.maxAccessTtlSeconds,
  'max_lifetime_ceiling_seconds': instance.maxLifetimeCeilingSeconds,
};
