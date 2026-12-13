// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'reauth_request_poll_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ReauthRequestPollResponseCWProxy {
  ReauthRequestPollResponse requestId(String requestId);

  ReauthRequestPollResponse status(ReauthStatus status);

  ReauthRequestPollResponse intervalSeconds(int? intervalSeconds);

  ReauthRequestPollResponse expiresAt(DateTime expiresAt);

  ReauthRequestPollResponse session(Session? session);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ReauthRequestPollResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ReauthRequestPollResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  ReauthRequestPollResponse call({
    String requestId,
    ReauthStatus status,
    int? intervalSeconds,
    DateTime expiresAt,
    Session? session,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfReauthRequestPollResponse.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfReauthRequestPollResponse.copyWith.fieldName(...)`
class _$ReauthRequestPollResponseCWProxyImpl
    implements _$ReauthRequestPollResponseCWProxy {
  const _$ReauthRequestPollResponseCWProxyImpl(this._value);

  final ReauthRequestPollResponse _value;

  @override
  ReauthRequestPollResponse requestId(String requestId) =>
      this(requestId: requestId);

  @override
  ReauthRequestPollResponse status(ReauthStatus status) => this(status: status);

  @override
  ReauthRequestPollResponse intervalSeconds(int? intervalSeconds) =>
      this(intervalSeconds: intervalSeconds);

  @override
  ReauthRequestPollResponse expiresAt(DateTime expiresAt) =>
      this(expiresAt: expiresAt);

  @override
  ReauthRequestPollResponse session(Session? session) => this(session: session);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ReauthRequestPollResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ReauthRequestPollResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  ReauthRequestPollResponse call({
    Object? requestId = const $CopyWithPlaceholder(),
    Object? status = const $CopyWithPlaceholder(),
    Object? intervalSeconds = const $CopyWithPlaceholder(),
    Object? expiresAt = const $CopyWithPlaceholder(),
    Object? session = const $CopyWithPlaceholder(),
  }) {
    return ReauthRequestPollResponse(
      requestId: requestId == const $CopyWithPlaceholder()
          ? _value.requestId
          // ignore: cast_nullable_to_non_nullable
          : requestId as String,
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as ReauthStatus,
      intervalSeconds: intervalSeconds == const $CopyWithPlaceholder()
          ? _value.intervalSeconds
          // ignore: cast_nullable_to_non_nullable
          : intervalSeconds as int?,
      expiresAt: expiresAt == const $CopyWithPlaceholder()
          ? _value.expiresAt
          // ignore: cast_nullable_to_non_nullable
          : expiresAt as DateTime,
      session: session == const $CopyWithPlaceholder()
          ? _value.session
          // ignore: cast_nullable_to_non_nullable
          : session as Session?,
    );
  }
}

extension $ReauthRequestPollResponseCopyWith on ReauthRequestPollResponse {
  /// Returns a callable class that can be used as follows: `instanceOfReauthRequestPollResponse.copyWith(...)` or like so:`instanceOfReauthRequestPollResponse.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ReauthRequestPollResponseCWProxy get copyWith =>
      _$ReauthRequestPollResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ReauthRequestPollResponse _$ReauthRequestPollResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'ReauthRequestPollResponse',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const ['request_id', 'status', 'expires_at'],
    );
    final val = ReauthRequestPollResponse(
      requestId: $checkedConvert('request_id', (v) => v as String),
      status: $checkedConvert(
        'status',
        (v) => $enumDecode(_$ReauthStatusEnumMap, v),
      ),
      intervalSeconds: $checkedConvert(
        'interval_seconds',
        (v) => (v as num?)?.toInt(),
      ),
      expiresAt: $checkedConvert(
        'expires_at',
        (v) => DateTime.parse(v as String),
      ),
      session: $checkedConvert(
        'session',
        (v) => v == null ? null : Session.fromJson(v as Map<String, dynamic>),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'requestId': 'request_id',
    'intervalSeconds': 'interval_seconds',
    'expiresAt': 'expires_at',
  },
);

Map<String, dynamic> _$ReauthRequestPollResponseToJson(
  ReauthRequestPollResponse instance,
) => <String, dynamic>{
  'request_id': instance.requestId,
  'status': _$ReauthStatusEnumMap[instance.status]!,
  'interval_seconds': ?instance.intervalSeconds,
  'expires_at': instance.expiresAt.toIso8601String(),
  'session': ?instance.session?.toJson(),
};

const _$ReauthStatusEnumMap = {
  ReauthStatus.ReauthStatusPending: 'pending',
  ReauthStatus.ReauthStatusApproved: 'approved',
  ReauthStatus.ReauthStatusDenied: 'denied',
  ReauthStatus.ReauthStatusExpired: 'expired',
  ReauthStatus.ReauthStatusConsumed: 'consumed',
};
