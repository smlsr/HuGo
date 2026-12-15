// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_user_invite_create_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformUserInviteCreateRequestCWProxy {
  PlatformUserInviteCreateRequest email(String email);

  PlatformUserInviteCreateRequest planId(String planId);

  PlatformUserInviteCreateRequest displayName(String? displayName);

  PlatformUserInviteCreateRequest note(String? note);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformUserInviteCreateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformUserInviteCreateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformUserInviteCreateRequest call({
    String email,
    String planId,
    String? displayName,
    String? note,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformUserInviteCreateRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformUserInviteCreateRequest.copyWith.fieldName(...)`
class _$PlatformUserInviteCreateRequestCWProxyImpl
    implements _$PlatformUserInviteCreateRequestCWProxy {
  const _$PlatformUserInviteCreateRequestCWProxyImpl(this._value);

  final PlatformUserInviteCreateRequest _value;

  @override
  PlatformUserInviteCreateRequest email(String email) => this(email: email);

  @override
  PlatformUserInviteCreateRequest planId(String planId) => this(planId: planId);

  @override
  PlatformUserInviteCreateRequest displayName(String? displayName) =>
      this(displayName: displayName);

  @override
  PlatformUserInviteCreateRequest note(String? note) => this(note: note);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformUserInviteCreateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformUserInviteCreateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformUserInviteCreateRequest call({
    Object? email = const $CopyWithPlaceholder(),
    Object? planId = const $CopyWithPlaceholder(),
    Object? displayName = const $CopyWithPlaceholder(),
    Object? note = const $CopyWithPlaceholder(),
  }) {
    return PlatformUserInviteCreateRequest(
      email: email == const $CopyWithPlaceholder()
          ? _value.email
          // ignore: cast_nullable_to_non_nullable
          : email as String,
      planId: planId == const $CopyWithPlaceholder()
          ? _value.planId
          // ignore: cast_nullable_to_non_nullable
          : planId as String,
      displayName: displayName == const $CopyWithPlaceholder()
          ? _value.displayName
          // ignore: cast_nullable_to_non_nullable
          : displayName as String?,
      note: note == const $CopyWithPlaceholder()
          ? _value.note
          // ignore: cast_nullable_to_non_nullable
          : note as String?,
    );
  }
}

extension $PlatformUserInviteCreateRequestCopyWith
    on PlatformUserInviteCreateRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformUserInviteCreateRequest.copyWith(...)` or like so:`instanceOfPlatformUserInviteCreateRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformUserInviteCreateRequestCWProxy get copyWith =>
      _$PlatformUserInviteCreateRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformUserInviteCreateRequest _$PlatformUserInviteCreateRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PlatformUserInviteCreateRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['email', 'plan_id']);
    final val = PlatformUserInviteCreateRequest(
      email: $checkedConvert('email', (v) => v as String),
      planId: $checkedConvert('plan_id', (v) => v as String),
      displayName: $checkedConvert('display_name', (v) => v as String?),
      note: $checkedConvert('note', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {'planId': 'plan_id', 'displayName': 'display_name'},
);

Map<String, dynamic> _$PlatformUserInviteCreateRequestToJson(
  PlatformUserInviteCreateRequest instance,
) => <String, dynamic>{
  'email': instance.email,
  'plan_id': instance.planId,
  'display_name': ?instance.displayName,
  'note': ?instance.note,
};
