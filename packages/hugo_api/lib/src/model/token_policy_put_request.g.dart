// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'token_policy_put_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$TokenPolicyPutRequestCWProxy {
  TokenPolicyPutRequest accessTtlSeconds(int accessTtlSeconds);

  TokenPolicyPutRequest maxLifetimeSeconds(int maxLifetimeSeconds);

  TokenPolicyPutRequest idleExpirySeconds(int idleExpirySeconds);

  TokenPolicyPutRequest reauthNotifyBeforeSeconds(
    int? reauthNotifyBeforeSeconds,
  );

  TokenPolicyPutRequest reauthGraceSec(int? reauthGraceSec);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `TokenPolicyPutRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// TokenPolicyPutRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  TokenPolicyPutRequest call({
    int accessTtlSeconds,
    int maxLifetimeSeconds,
    int idleExpirySeconds,
    int? reauthNotifyBeforeSeconds,
    int? reauthGraceSec,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfTokenPolicyPutRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfTokenPolicyPutRequest.copyWith.fieldName(...)`
class _$TokenPolicyPutRequestCWProxyImpl
    implements _$TokenPolicyPutRequestCWProxy {
  const _$TokenPolicyPutRequestCWProxyImpl(this._value);

  final TokenPolicyPutRequest _value;

  @override
  TokenPolicyPutRequest accessTtlSeconds(int accessTtlSeconds) =>
      this(accessTtlSeconds: accessTtlSeconds);

  @override
  TokenPolicyPutRequest maxLifetimeSeconds(int maxLifetimeSeconds) =>
      this(maxLifetimeSeconds: maxLifetimeSeconds);

  @override
  TokenPolicyPutRequest idleExpirySeconds(int idleExpirySeconds) =>
      this(idleExpirySeconds: idleExpirySeconds);

  @override
  TokenPolicyPutRequest reauthNotifyBeforeSeconds(
    int? reauthNotifyBeforeSeconds,
  ) => this(reauthNotifyBeforeSeconds: reauthNotifyBeforeSeconds);

  @override
  TokenPolicyPutRequest reauthGraceSec(int? reauthGraceSec) =>
      this(reauthGraceSec: reauthGraceSec);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `TokenPolicyPutRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// TokenPolicyPutRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  TokenPolicyPutRequest call({
    Object? accessTtlSeconds = const $CopyWithPlaceholder(),
    Object? maxLifetimeSeconds = const $CopyWithPlaceholder(),
    Object? idleExpirySeconds = const $CopyWithPlaceholder(),
    Object? reauthNotifyBeforeSeconds = const $CopyWithPlaceholder(),
    Object? reauthGraceSec = const $CopyWithPlaceholder(),
  }) {
    return TokenPolicyPutRequest(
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
          : reauthNotifyBeforeSeconds as int?,
      reauthGraceSec: reauthGraceSec == const $CopyWithPlaceholder()
          ? _value.reauthGraceSec
          // ignore: cast_nullable_to_non_nullable
          : reauthGraceSec as int?,
    );
  }
}

extension $TokenPolicyPutRequestCopyWith on TokenPolicyPutRequest {
  /// Returns a callable class that can be used as follows: `instanceOfTokenPolicyPutRequest.copyWith(...)` or like so:`instanceOfTokenPolicyPutRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$TokenPolicyPutRequestCWProxy get copyWith =>
      _$TokenPolicyPutRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

TokenPolicyPutRequest _$TokenPolicyPutRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'TokenPolicyPutRequest',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'access_ttl_seconds',
        'max_lifetime_seconds',
        'idle_expiry_seconds',
      ],
    );
    final val = TokenPolicyPutRequest(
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
        (v) => (v as num?)?.toInt(),
      ),
      reauthGraceSec: $checkedConvert(
        'reauth_grace_sec',
        (v) => (v as num?)?.toInt(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'accessTtlSeconds': 'access_ttl_seconds',
    'maxLifetimeSeconds': 'max_lifetime_seconds',
    'idleExpirySeconds': 'idle_expiry_seconds',
    'reauthNotifyBeforeSeconds': 'reauth_notify_before_seconds',
    'reauthGraceSec': 'reauth_grace_sec',
  },
);

Map<String, dynamic> _$TokenPolicyPutRequestToJson(
  TokenPolicyPutRequest instance,
) => <String, dynamic>{
  'access_ttl_seconds': instance.accessTtlSeconds,
  'max_lifetime_seconds': instance.maxLifetimeSeconds,
  'idle_expiry_seconds': instance.idleExpirySeconds,
  'reauth_notify_before_seconds': ?instance.reauthNotifyBeforeSeconds,
  'reauth_grace_sec': ?instance.reauthGraceSec,
};
