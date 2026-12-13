// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'reauth_request_create_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ReauthRequestCreateRequestCWProxy {
  ReauthRequestCreateRequest tokenClass(TokenClass tokenClass);

  ReauthRequestCreateRequest deviceId(String? deviceId);

  ReauthRequestCreateRequest sessionId(String? sessionId);

  ReauthRequestCreateRequest parkedRunId(String? parkedRunId);

  ReauthRequestCreateRequest reason(String reason);

  ReauthRequestCreateRequest proof(String? proof);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ReauthRequestCreateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ReauthRequestCreateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  ReauthRequestCreateRequest call({
    TokenClass tokenClass,
    String? deviceId,
    String? sessionId,
    String? parkedRunId,
    String reason,
    String? proof,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfReauthRequestCreateRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfReauthRequestCreateRequest.copyWith.fieldName(...)`
class _$ReauthRequestCreateRequestCWProxyImpl
    implements _$ReauthRequestCreateRequestCWProxy {
  const _$ReauthRequestCreateRequestCWProxyImpl(this._value);

  final ReauthRequestCreateRequest _value;

  @override
  ReauthRequestCreateRequest tokenClass(TokenClass tokenClass) =>
      this(tokenClass: tokenClass);

  @override
  ReauthRequestCreateRequest deviceId(String? deviceId) =>
      this(deviceId: deviceId);

  @override
  ReauthRequestCreateRequest sessionId(String? sessionId) =>
      this(sessionId: sessionId);

  @override
  ReauthRequestCreateRequest parkedRunId(String? parkedRunId) =>
      this(parkedRunId: parkedRunId);

  @override
  ReauthRequestCreateRequest reason(String reason) => this(reason: reason);

  @override
  ReauthRequestCreateRequest proof(String? proof) => this(proof: proof);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ReauthRequestCreateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ReauthRequestCreateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  ReauthRequestCreateRequest call({
    Object? tokenClass = const $CopyWithPlaceholder(),
    Object? deviceId = const $CopyWithPlaceholder(),
    Object? sessionId = const $CopyWithPlaceholder(),
    Object? parkedRunId = const $CopyWithPlaceholder(),
    Object? reason = const $CopyWithPlaceholder(),
    Object? proof = const $CopyWithPlaceholder(),
  }) {
    return ReauthRequestCreateRequest(
      tokenClass: tokenClass == const $CopyWithPlaceholder()
          ? _value.tokenClass
          // ignore: cast_nullable_to_non_nullable
          : tokenClass as TokenClass,
      deviceId: deviceId == const $CopyWithPlaceholder()
          ? _value.deviceId
          // ignore: cast_nullable_to_non_nullable
          : deviceId as String?,
      sessionId: sessionId == const $CopyWithPlaceholder()
          ? _value.sessionId
          // ignore: cast_nullable_to_non_nullable
          : sessionId as String?,
      parkedRunId: parkedRunId == const $CopyWithPlaceholder()
          ? _value.parkedRunId
          // ignore: cast_nullable_to_non_nullable
          : parkedRunId as String?,
      reason: reason == const $CopyWithPlaceholder()
          ? _value.reason
          // ignore: cast_nullable_to_non_nullable
          : reason as String,
      proof: proof == const $CopyWithPlaceholder()
          ? _value.proof
          // ignore: cast_nullable_to_non_nullable
          : proof as String?,
    );
  }
}

extension $ReauthRequestCreateRequestCopyWith on ReauthRequestCreateRequest {
  /// Returns a callable class that can be used as follows: `instanceOfReauthRequestCreateRequest.copyWith(...)` or like so:`instanceOfReauthRequestCreateRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ReauthRequestCreateRequestCWProxy get copyWith =>
      _$ReauthRequestCreateRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ReauthRequestCreateRequest _$ReauthRequestCreateRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'ReauthRequestCreateRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['token_class', 'reason']);
    final val = ReauthRequestCreateRequest(
      tokenClass: $checkedConvert(
        'token_class',
        (v) => $enumDecode(_$TokenClassEnumMap, v),
      ),
      deviceId: $checkedConvert('device_id', (v) => v as String?),
      sessionId: $checkedConvert('session_id', (v) => v as String?),
      parkedRunId: $checkedConvert('parked_run_id', (v) => v as String?),
      reason: $checkedConvert('reason', (v) => v as String),
      proof: $checkedConvert('proof', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'tokenClass': 'token_class',
    'deviceId': 'device_id',
    'sessionId': 'session_id',
    'parkedRunId': 'parked_run_id',
  },
);

Map<String, dynamic> _$ReauthRequestCreateRequestToJson(
  ReauthRequestCreateRequest instance,
) => <String, dynamic>{
  'token_class': _$TokenClassEnumMap[instance.tokenClass]!,
  'device_id': ?instance.deviceId,
  'session_id': ?instance.sessionId,
  'parked_run_id': ?instance.parkedRunId,
  'reason': instance.reason,
  'proof': ?instance.proof,
};

const _$TokenClassEnumMap = {
  TokenClass.TokenClassWebSession: 'web_session',
  TokenClass.TokenClassInteractiveApp: 'interactive_app',
  TokenClass.TokenClassCompanionDaemon: 'companion_daemon',
  TokenClass.TokenClassSubagentWorker: 'subagent_worker',
  TokenClass.TokenClassApiKey: 'api_key',
};
