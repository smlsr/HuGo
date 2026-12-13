// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'reauth_request_approve_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ReauthRequestApproveResponseCWProxy {
  ReauthRequestApproveResponse id(String id);

  ReauthRequestApproveResponse status(ReauthStatus status);

  ReauthRequestApproveResponse tokenClass(TokenClass tokenClass);

  ReauthRequestApproveResponse approvedAt(DateTime? approvedAt);

  ReauthRequestApproveResponse expiresAt(DateTime expiresAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ReauthRequestApproveResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ReauthRequestApproveResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  ReauthRequestApproveResponse call({
    String id,
    ReauthStatus status,
    TokenClass tokenClass,
    DateTime? approvedAt,
    DateTime expiresAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfReauthRequestApproveResponse.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfReauthRequestApproveResponse.copyWith.fieldName(...)`
class _$ReauthRequestApproveResponseCWProxyImpl
    implements _$ReauthRequestApproveResponseCWProxy {
  const _$ReauthRequestApproveResponseCWProxyImpl(this._value);

  final ReauthRequestApproveResponse _value;

  @override
  ReauthRequestApproveResponse id(String id) => this(id: id);

  @override
  ReauthRequestApproveResponse status(ReauthStatus status) =>
      this(status: status);

  @override
  ReauthRequestApproveResponse tokenClass(TokenClass tokenClass) =>
      this(tokenClass: tokenClass);

  @override
  ReauthRequestApproveResponse approvedAt(DateTime? approvedAt) =>
      this(approvedAt: approvedAt);

  @override
  ReauthRequestApproveResponse expiresAt(DateTime expiresAt) =>
      this(expiresAt: expiresAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ReauthRequestApproveResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ReauthRequestApproveResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  ReauthRequestApproveResponse call({
    Object? id = const $CopyWithPlaceholder(),
    Object? status = const $CopyWithPlaceholder(),
    Object? tokenClass = const $CopyWithPlaceholder(),
    Object? approvedAt = const $CopyWithPlaceholder(),
    Object? expiresAt = const $CopyWithPlaceholder(),
  }) {
    return ReauthRequestApproveResponse(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as ReauthStatus,
      tokenClass: tokenClass == const $CopyWithPlaceholder()
          ? _value.tokenClass
          // ignore: cast_nullable_to_non_nullable
          : tokenClass as TokenClass,
      approvedAt: approvedAt == const $CopyWithPlaceholder()
          ? _value.approvedAt
          // ignore: cast_nullable_to_non_nullable
          : approvedAt as DateTime?,
      expiresAt: expiresAt == const $CopyWithPlaceholder()
          ? _value.expiresAt
          // ignore: cast_nullable_to_non_nullable
          : expiresAt as DateTime,
    );
  }
}

extension $ReauthRequestApproveResponseCopyWith
    on ReauthRequestApproveResponse {
  /// Returns a callable class that can be used as follows: `instanceOfReauthRequestApproveResponse.copyWith(...)` or like so:`instanceOfReauthRequestApproveResponse.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ReauthRequestApproveResponseCWProxy get copyWith =>
      _$ReauthRequestApproveResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ReauthRequestApproveResponse _$ReauthRequestApproveResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'ReauthRequestApproveResponse',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const ['id', 'status', 'token_class', 'expires_at'],
    );
    final val = ReauthRequestApproveResponse(
      id: $checkedConvert('id', (v) => v as String),
      status: $checkedConvert(
        'status',
        (v) => $enumDecode(_$ReauthStatusEnumMap, v),
      ),
      tokenClass: $checkedConvert(
        'token_class',
        (v) => $enumDecode(_$TokenClassEnumMap, v),
      ),
      approvedAt: $checkedConvert(
        'approved_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      expiresAt: $checkedConvert(
        'expires_at',
        (v) => DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'tokenClass': 'token_class',
    'approvedAt': 'approved_at',
    'expiresAt': 'expires_at',
  },
);

Map<String, dynamic> _$ReauthRequestApproveResponseToJson(
  ReauthRequestApproveResponse instance,
) => <String, dynamic>{
  'id': instance.id,
  'status': _$ReauthStatusEnumMap[instance.status]!,
  'token_class': _$TokenClassEnumMap[instance.tokenClass]!,
  'approved_at': ?instance.approvedAt?.toIso8601String(),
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
