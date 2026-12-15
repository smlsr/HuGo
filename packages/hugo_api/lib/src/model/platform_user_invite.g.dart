// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_user_invite.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformUserInviteCWProxy {
  PlatformUserInvite id(String id);

  PlatformUserInvite userId(String userId);

  PlatformUserInvite email(String email);

  PlatformUserInvite displayName(String? displayName);

  PlatformUserInvite planId(String planId);

  PlatformUserInvite planName(String? planName);

  PlatformUserInvite status(PlatformUserInviteStatusEnum status);

  PlatformUserInvite note(String? note);

  PlatformUserInvite invitedBy(String invitedBy);

  PlatformUserInvite invitedAt(DateTime invitedAt);

  PlatformUserInvite updatedAt(DateTime updatedAt);

  PlatformUserInvite claimedAt(DateTime? claimedAt);

  PlatformUserInvite revokedAt(DateTime? revokedAt);

  PlatformUserInvite auditId(String? auditId);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformUserInvite(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformUserInvite(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformUserInvite call({
    String id,
    String userId,
    String email,
    String? displayName,
    String planId,
    String? planName,
    PlatformUserInviteStatusEnum status,
    String? note,
    String invitedBy,
    DateTime invitedAt,
    DateTime updatedAt,
    DateTime? claimedAt,
    DateTime? revokedAt,
    String? auditId,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformUserInvite.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformUserInvite.copyWith.fieldName(...)`
class _$PlatformUserInviteCWProxyImpl implements _$PlatformUserInviteCWProxy {
  const _$PlatformUserInviteCWProxyImpl(this._value);

  final PlatformUserInvite _value;

  @override
  PlatformUserInvite id(String id) => this(id: id);

  @override
  PlatformUserInvite userId(String userId) => this(userId: userId);

  @override
  PlatformUserInvite email(String email) => this(email: email);

  @override
  PlatformUserInvite displayName(String? displayName) =>
      this(displayName: displayName);

  @override
  PlatformUserInvite planId(String planId) => this(planId: planId);

  @override
  PlatformUserInvite planName(String? planName) => this(planName: planName);

  @override
  PlatformUserInvite status(PlatformUserInviteStatusEnum status) =>
      this(status: status);

  @override
  PlatformUserInvite note(String? note) => this(note: note);

  @override
  PlatformUserInvite invitedBy(String invitedBy) => this(invitedBy: invitedBy);

  @override
  PlatformUserInvite invitedAt(DateTime invitedAt) =>
      this(invitedAt: invitedAt);

  @override
  PlatformUserInvite updatedAt(DateTime updatedAt) =>
      this(updatedAt: updatedAt);

  @override
  PlatformUserInvite claimedAt(DateTime? claimedAt) =>
      this(claimedAt: claimedAt);

  @override
  PlatformUserInvite revokedAt(DateTime? revokedAt) =>
      this(revokedAt: revokedAt);

  @override
  PlatformUserInvite auditId(String? auditId) => this(auditId: auditId);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformUserInvite(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformUserInvite(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformUserInvite call({
    Object? id = const $CopyWithPlaceholder(),
    Object? userId = const $CopyWithPlaceholder(),
    Object? email = const $CopyWithPlaceholder(),
    Object? displayName = const $CopyWithPlaceholder(),
    Object? planId = const $CopyWithPlaceholder(),
    Object? planName = const $CopyWithPlaceholder(),
    Object? status = const $CopyWithPlaceholder(),
    Object? note = const $CopyWithPlaceholder(),
    Object? invitedBy = const $CopyWithPlaceholder(),
    Object? invitedAt = const $CopyWithPlaceholder(),
    Object? updatedAt = const $CopyWithPlaceholder(),
    Object? claimedAt = const $CopyWithPlaceholder(),
    Object? revokedAt = const $CopyWithPlaceholder(),
    Object? auditId = const $CopyWithPlaceholder(),
  }) {
    return PlatformUserInvite(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      userId: userId == const $CopyWithPlaceholder()
          ? _value.userId
          // ignore: cast_nullable_to_non_nullable
          : userId as String,
      email: email == const $CopyWithPlaceholder()
          ? _value.email
          // ignore: cast_nullable_to_non_nullable
          : email as String,
      displayName: displayName == const $CopyWithPlaceholder()
          ? _value.displayName
          // ignore: cast_nullable_to_non_nullable
          : displayName as String?,
      planId: planId == const $CopyWithPlaceholder()
          ? _value.planId
          // ignore: cast_nullable_to_non_nullable
          : planId as String,
      planName: planName == const $CopyWithPlaceholder()
          ? _value.planName
          // ignore: cast_nullable_to_non_nullable
          : planName as String?,
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as PlatformUserInviteStatusEnum,
      note: note == const $CopyWithPlaceholder()
          ? _value.note
          // ignore: cast_nullable_to_non_nullable
          : note as String?,
      invitedBy: invitedBy == const $CopyWithPlaceholder()
          ? _value.invitedBy
          // ignore: cast_nullable_to_non_nullable
          : invitedBy as String,
      invitedAt: invitedAt == const $CopyWithPlaceholder()
          ? _value.invitedAt
          // ignore: cast_nullable_to_non_nullable
          : invitedAt as DateTime,
      updatedAt: updatedAt == const $CopyWithPlaceholder()
          ? _value.updatedAt
          // ignore: cast_nullable_to_non_nullable
          : updatedAt as DateTime,
      claimedAt: claimedAt == const $CopyWithPlaceholder()
          ? _value.claimedAt
          // ignore: cast_nullable_to_non_nullable
          : claimedAt as DateTime?,
      revokedAt: revokedAt == const $CopyWithPlaceholder()
          ? _value.revokedAt
          // ignore: cast_nullable_to_non_nullable
          : revokedAt as DateTime?,
      auditId: auditId == const $CopyWithPlaceholder()
          ? _value.auditId
          // ignore: cast_nullable_to_non_nullable
          : auditId as String?,
    );
  }
}

extension $PlatformUserInviteCopyWith on PlatformUserInvite {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformUserInvite.copyWith(...)` or like so:`instanceOfPlatformUserInvite.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformUserInviteCWProxy get copyWith =>
      _$PlatformUserInviteCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformUserInvite _$PlatformUserInviteFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'PlatformUserInvite',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'id',
            'user_id',
            'email',
            'plan_id',
            'status',
            'invited_by',
            'invited_at',
            'updated_at',
          ],
        );
        final val = PlatformUserInvite(
          id: $checkedConvert('id', (v) => v as String),
          userId: $checkedConvert('user_id', (v) => v as String),
          email: $checkedConvert('email', (v) => v as String),
          displayName: $checkedConvert('display_name', (v) => v as String?),
          planId: $checkedConvert('plan_id', (v) => v as String),
          planName: $checkedConvert('plan_name', (v) => v as String?),
          status: $checkedConvert(
            'status',
            (v) => $enumDecode(_$PlatformUserInviteStatusEnumEnumMap, v),
          ),
          note: $checkedConvert('note', (v) => v as String?),
          invitedBy: $checkedConvert('invited_by', (v) => v as String),
          invitedAt: $checkedConvert(
            'invited_at',
            (v) => DateTime.parse(v as String),
          ),
          updatedAt: $checkedConvert(
            'updated_at',
            (v) => DateTime.parse(v as String),
          ),
          claimedAt: $checkedConvert(
            'claimed_at',
            (v) => v == null ? null : DateTime.parse(v as String),
          ),
          revokedAt: $checkedConvert(
            'revoked_at',
            (v) => v == null ? null : DateTime.parse(v as String),
          ),
          auditId: $checkedConvert('audit_id', (v) => v as String?),
        );
        return val;
      },
      fieldKeyMap: const {
        'userId': 'user_id',
        'displayName': 'display_name',
        'planId': 'plan_id',
        'planName': 'plan_name',
        'invitedBy': 'invited_by',
        'invitedAt': 'invited_at',
        'updatedAt': 'updated_at',
        'claimedAt': 'claimed_at',
        'revokedAt': 'revoked_at',
        'auditId': 'audit_id',
      },
    );

Map<String, dynamic> _$PlatformUserInviteToJson(PlatformUserInvite instance) =>
    <String, dynamic>{
      'id': instance.id,
      'user_id': instance.userId,
      'email': instance.email,
      'display_name': ?instance.displayName,
      'plan_id': instance.planId,
      'plan_name': ?instance.planName,
      'status': _$PlatformUserInviteStatusEnumEnumMap[instance.status]!,
      'note': ?instance.note,
      'invited_by': instance.invitedBy,
      'invited_at': instance.invitedAt.toIso8601String(),
      'updated_at': instance.updatedAt.toIso8601String(),
      'claimed_at': ?instance.claimedAt?.toIso8601String(),
      'revoked_at': ?instance.revokedAt?.toIso8601String(),
      'audit_id': ?instance.auditId,
    };

const _$PlatformUserInviteStatusEnumEnumMap = {
  PlatformUserInviteStatusEnum.pending: 'pending',
  PlatformUserInviteStatusEnum.claimed: 'claimed',
  PlatformUserInviteStatusEnum.revoked: 'revoked',
};
