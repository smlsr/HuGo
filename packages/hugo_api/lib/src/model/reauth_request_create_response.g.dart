// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'reauth_request_create_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ReauthRequestCreateResponseCWProxy {
  ReauthRequestCreateResponse requestId(String requestId);

  ReauthRequestCreateResponse status(ReauthStatus status);

  ReauthRequestCreateResponse tokenClass(TokenClass tokenClass);

  ReauthRequestCreateResponse pollSecret(String pollSecret);

  ReauthRequestCreateResponse approveUrl(String approveUrl);

  ReauthRequestCreateResponse intervalSeconds(int intervalSeconds);

  ReauthRequestCreateResponse expiresAt(DateTime expiresAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ReauthRequestCreateResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ReauthRequestCreateResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  ReauthRequestCreateResponse call({
    String requestId,
    ReauthStatus status,
    TokenClass tokenClass,
    String pollSecret,
    String approveUrl,
    int intervalSeconds,
    DateTime expiresAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfReauthRequestCreateResponse.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfReauthRequestCreateResponse.copyWith.fieldName(...)`
class _$ReauthRequestCreateResponseCWProxyImpl
    implements _$ReauthRequestCreateResponseCWProxy {
  const _$ReauthRequestCreateResponseCWProxyImpl(this._value);

  final ReauthRequestCreateResponse _value;

  @override
  ReauthRequestCreateResponse requestId(String requestId) =>
      this(requestId: requestId);

  @override
  ReauthRequestCreateResponse status(ReauthStatus status) =>
      this(status: status);

  @override
  ReauthRequestCreateResponse tokenClass(TokenClass tokenClass) =>
      this(tokenClass: tokenClass);

  @override
  ReauthRequestCreateResponse pollSecret(String pollSecret) =>
      this(pollSecret: pollSecret);

  @override
  ReauthRequestCreateResponse approveUrl(String approveUrl) =>
      this(approveUrl: approveUrl);

  @override
  ReauthRequestCreateResponse intervalSeconds(int intervalSeconds) =>
      this(intervalSeconds: intervalSeconds);

  @override
  ReauthRequestCreateResponse expiresAt(DateTime expiresAt) =>
      this(expiresAt: expiresAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ReauthRequestCreateResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ReauthRequestCreateResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  ReauthRequestCreateResponse call({
    Object? requestId = const $CopyWithPlaceholder(),
    Object? status = const $CopyWithPlaceholder(),
    Object? tokenClass = const $CopyWithPlaceholder(),
    Object? pollSecret = const $CopyWithPlaceholder(),
    Object? approveUrl = const $CopyWithPlaceholder(),
    Object? intervalSeconds = const $CopyWithPlaceholder(),
    Object? expiresAt = const $CopyWithPlaceholder(),
  }) {
    return ReauthRequestCreateResponse(
      requestId: requestId == const $CopyWithPlaceholder()
          ? _value.requestId
          // ignore: cast_nullable_to_non_nullable
          : requestId as String,
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as ReauthStatus,
      tokenClass: tokenClass == const $CopyWithPlaceholder()
          ? _value.tokenClass
          // ignore: cast_nullable_to_non_nullable
          : tokenClass as TokenClass,
      pollSecret: pollSecret == const $CopyWithPlaceholder()
          ? _value.pollSecret
          // ignore: cast_nullable_to_non_nullable
          : pollSecret as String,
      approveUrl: approveUrl == const $CopyWithPlaceholder()
          ? _value.approveUrl
          // ignore: cast_nullable_to_non_nullable
          : approveUrl as String,
      intervalSeconds: intervalSeconds == const $CopyWithPlaceholder()
          ? _value.intervalSeconds
          // ignore: cast_nullable_to_non_nullable
          : intervalSeconds as int,
      expiresAt: expiresAt == const $CopyWithPlaceholder()
          ? _value.expiresAt
          // ignore: cast_nullable_to_non_nullable
          : expiresAt as DateTime,
    );
  }
}

extension $ReauthRequestCreateResponseCopyWith on ReauthRequestCreateResponse {
  /// Returns a callable class that can be used as follows: `instanceOfReauthRequestCreateResponse.copyWith(...)` or like so:`instanceOfReauthRequestCreateResponse.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ReauthRequestCreateResponseCWProxy get copyWith =>
      _$ReauthRequestCreateResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ReauthRequestCreateResponse _$ReauthRequestCreateResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'ReauthRequestCreateResponse',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'request_id',
        'status',
        'token_class',
        'poll_secret',
        'approve_url',
        'interval_seconds',
        'expires_at',
      ],
    );
    final val = ReauthRequestCreateResponse(
      requestId: $checkedConvert('request_id', (v) => v as String),
      status: $checkedConvert(
        'status',
        (v) => $enumDecode(_$ReauthStatusEnumMap, v),
      ),
      tokenClass: $checkedConvert(
        'token_class',
        (v) => $enumDecode(_$TokenClassEnumMap, v),
      ),
      pollSecret: $checkedConvert('poll_secret', (v) => v as String),
      approveUrl: $checkedConvert('approve_url', (v) => v as String),
      intervalSeconds: $checkedConvert(
        'interval_seconds',
        (v) => (v as num).toInt(),
      ),
      expiresAt: $checkedConvert(
        'expires_at',
        (v) => DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'requestId': 'request_id',
    'tokenClass': 'token_class',
    'pollSecret': 'poll_secret',
    'approveUrl': 'approve_url',
    'intervalSeconds': 'interval_seconds',
    'expiresAt': 'expires_at',
  },
);

Map<String, dynamic> _$ReauthRequestCreateResponseToJson(
  ReauthRequestCreateResponse instance,
) => <String, dynamic>{
  'request_id': instance.requestId,
  'status': _$ReauthStatusEnumMap[instance.status]!,
  'token_class': _$TokenClassEnumMap[instance.tokenClass]!,
  'poll_secret': instance.pollSecret,
  'approve_url': instance.approveUrl,
  'interval_seconds': instance.intervalSeconds,
  'expires_at': instance.expiresAt.toIso8601String(),
};

const _$ReauthStatusEnumMap = {
  ReauthStatus.ReauthStatusPending: 'pending',
  ReauthStatus.ReauthStatusApproved: 'approved',
  ReauthStatus.ReauthStatusDenied: 'denied',
  ReauthStatus.ReauthStatusExpired: 'expired',
  ReauthStatus.ReauthStatusConsumed: 'consumed',
};

const _$TokenClassEnumMap = {
  TokenClass.TokenClassWebSession: 'web_session',
  TokenClass.TokenClassInteractiveApp: 'interactive_app',
  TokenClass.TokenClassCompanionDaemon: 'companion_daemon',
  TokenClass.TokenClassSubagentWorker: 'subagent_worker',
  TokenClass.TokenClassApiKey: 'api_key',
};
