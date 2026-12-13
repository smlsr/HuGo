// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'reauth_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ReauthRequestCWProxy {
  ReauthRequest id(String id);

  ReauthRequest tokenClass(TokenClass tokenClass);

  ReauthRequest deviceId(String? deviceId);

  ReauthRequest deviceName(String? deviceName);

  ReauthRequest parkedRunId(String? parkedRunId);

  ReauthRequest status(ReauthStatus status);

  ReauthRequest reason(String reason);

  ReauthRequest expiresAt(DateTime expiresAt);

  ReauthRequest approvedAt(DateTime? approvedAt);

  ReauthRequest createdAt(DateTime createdAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ReauthRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ReauthRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  ReauthRequest call({
    String id,
    TokenClass tokenClass,
    String? deviceId,
    String? deviceName,
    String? parkedRunId,
    ReauthStatus status,
    String reason,
    DateTime expiresAt,
    DateTime? approvedAt,
    DateTime createdAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfReauthRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfReauthRequest.copyWith.fieldName(...)`
class _$ReauthRequestCWProxyImpl implements _$ReauthRequestCWProxy {
  const _$ReauthRequestCWProxyImpl(this._value);

  final ReauthRequest _value;

  @override
  ReauthRequest id(String id) => this(id: id);

  @override
  ReauthRequest tokenClass(TokenClass tokenClass) =>
      this(tokenClass: tokenClass);

  @override
  ReauthRequest deviceId(String? deviceId) => this(deviceId: deviceId);

  @override
  ReauthRequest deviceName(String? deviceName) => this(deviceName: deviceName);

  @override
  ReauthRequest parkedRunId(String? parkedRunId) =>
      this(parkedRunId: parkedRunId);

  @override
  ReauthRequest status(ReauthStatus status) => this(status: status);

  @override
  ReauthRequest reason(String reason) => this(reason: reason);

  @override
  ReauthRequest expiresAt(DateTime expiresAt) => this(expiresAt: expiresAt);

  @override
  ReauthRequest approvedAt(DateTime? approvedAt) =>
      this(approvedAt: approvedAt);

  @override
  ReauthRequest createdAt(DateTime createdAt) => this(createdAt: createdAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ReauthRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ReauthRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  ReauthRequest call({
    Object? id = const $CopyWithPlaceholder(),
    Object? tokenClass = const $CopyWithPlaceholder(),
    Object? deviceId = const $CopyWithPlaceholder(),
    Object? deviceName = const $CopyWithPlaceholder(),
    Object? parkedRunId = const $CopyWithPlaceholder(),
    Object? status = const $CopyWithPlaceholder(),
    Object? reason = const $CopyWithPlaceholder(),
    Object? expiresAt = const $CopyWithPlaceholder(),
    Object? approvedAt = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
  }) {
    return ReauthRequest(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      tokenClass: tokenClass == const $CopyWithPlaceholder()
          ? _value.tokenClass
          // ignore: cast_nullable_to_non_nullable
          : tokenClass as TokenClass,
      deviceId: deviceId == const $CopyWithPlaceholder()
          ? _value.deviceId
          // ignore: cast_nullable_to_non_nullable
          : deviceId as String?,
      deviceName: deviceName == const $CopyWithPlaceholder()
          ? _value.deviceName
          // ignore: cast_nullable_to_non_nullable
          : deviceName as String?,
      parkedRunId: parkedRunId == const $CopyWithPlaceholder()
          ? _value.parkedRunId
          // ignore: cast_nullable_to_non_nullable
          : parkedRunId as String?,
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as ReauthStatus,
      reason: reason == const $CopyWithPlaceholder()
          ? _value.reason
          // ignore: cast_nullable_to_non_nullable
          : reason as String,
      expiresAt: expiresAt == const $CopyWithPlaceholder()
          ? _value.expiresAt
          // ignore: cast_nullable_to_non_nullable
          : expiresAt as DateTime,
      approvedAt: approvedAt == const $CopyWithPlaceholder()
          ? _value.approvedAt
          // ignore: cast_nullable_to_non_nullable
          : approvedAt as DateTime?,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime,
    );
  }
}

extension $ReauthRequestCopyWith on ReauthRequest {
  /// Returns a callable class that can be used as follows: `instanceOfReauthRequest.copyWith(...)` or like so:`instanceOfReauthRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ReauthRequestCWProxy get copyWith => _$ReauthRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ReauthRequest _$ReauthRequestFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'ReauthRequest',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'id',
            'token_class',
            'status',
            'reason',
            'expires_at',
            'created_at',
          ],
        );
        final val = ReauthRequest(
          id: $checkedConvert('id', (v) => v as String),
          tokenClass: $checkedConvert(
            'token_class',
            (v) => $enumDecode(_$TokenClassEnumMap, v),
          ),
          deviceId: $checkedConvert('device_id', (v) => v as String?),
          deviceName: $checkedConvert('device_name', (v) => v as String?),
          parkedRunId: $checkedConvert('parked_run_id', (v) => v as String?),
          status: $checkedConvert(
            'status',
            (v) => $enumDecode(_$ReauthStatusEnumMap, v),
          ),
          reason: $checkedConvert('reason', (v) => v as String),
          expiresAt: $checkedConvert(
            'expires_at',
            (v) => DateTime.parse(v as String),
          ),
          approvedAt: $checkedConvert(
            'approved_at',
            (v) => v == null ? null : DateTime.parse(v as String),
          ),
          createdAt: $checkedConvert(
            'created_at',
            (v) => DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'tokenClass': 'token_class',
        'deviceId': 'device_id',
        'deviceName': 'device_name',
        'parkedRunId': 'parked_run_id',
        'expiresAt': 'expires_at',
        'approvedAt': 'approved_at',
        'createdAt': 'created_at',
      },
    );

Map<String, dynamic> _$ReauthRequestToJson(ReauthRequest instance) =>
    <String, dynamic>{
      'id': instance.id,
      'token_class': _$TokenClassEnumMap[instance.tokenClass]!,
      'device_id': ?instance.deviceId,
      'device_name': ?instance.deviceName,
      'parked_run_id': ?instance.parkedRunId,
      'status': _$ReauthStatusEnumMap[instance.status]!,
      'reason': instance.reason,
      'expires_at': instance.expiresAt.toIso8601String(),
      'approved_at': ?instance.approvedAt?.toIso8601String(),
      'created_at': instance.createdAt.toIso8601String(),
    };

const _$TokenClassEnumMap = {
  TokenClass.TokenClassWebSession: 'web_session',
  TokenClass.TokenClassInteractiveApp: 'interactive_app',
  TokenClass.TokenClassCompanionDaemon: 'companion_daemon',
  TokenClass.TokenClassSubagentWorker: 'subagent_worker',
  TokenClass.TokenClassApiKey: 'api_key',
};

const _$ReauthStatusEnumMap = {
  ReauthStatus.ReauthStatusPending: 'pending',
  ReauthStatus.ReauthStatusApproved: 'approved',
  ReauthStatus.ReauthStatusDenied: 'denied',
  ReauthStatus.ReauthStatusExpired: 'expired',
  ReauthStatus.ReauthStatusConsumed: 'consumed',
};
