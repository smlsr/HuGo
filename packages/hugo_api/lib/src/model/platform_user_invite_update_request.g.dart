// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_user_invite_update_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformUserInviteUpdateRequestCWProxy {
  PlatformUserInviteUpdateRequest planId(String? planId);

  PlatformUserInviteUpdateRequest displayName(String? displayName);

  PlatformUserInviteUpdateRequest note(String? note);

  PlatformUserInviteUpdateRequest resend(bool? resend);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformUserInviteUpdateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformUserInviteUpdateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformUserInviteUpdateRequest call({
    String? planId,
    String? displayName,
    String? note,
    bool? resend,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformUserInviteUpdateRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformUserInviteUpdateRequest.copyWith.fieldName(...)`
class _$PlatformUserInviteUpdateRequestCWProxyImpl
    implements _$PlatformUserInviteUpdateRequestCWProxy {
  const _$PlatformUserInviteUpdateRequestCWProxyImpl(this._value);

  final PlatformUserInviteUpdateRequest _value;

  @override
  PlatformUserInviteUpdateRequest planId(String? planId) =>
      this(planId: planId);

  @override
  PlatformUserInviteUpdateRequest displayName(String? displayName) =>
      this(displayName: displayName);

  @override
  PlatformUserInviteUpdateRequest note(String? note) => this(note: note);

  @override
  PlatformUserInviteUpdateRequest resend(bool? resend) => this(resend: resend);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformUserInviteUpdateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformUserInviteUpdateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformUserInviteUpdateRequest call({
    Object? planId = const $CopyWithPlaceholder(),
    Object? displayName = const $CopyWithPlaceholder(),
    Object? note = const $CopyWithPlaceholder(),
    Object? resend = const $CopyWithPlaceholder(),
  }) {
    return PlatformUserInviteUpdateRequest(
      planId: planId == const $CopyWithPlaceholder()
          ? _value.planId
          // ignore: cast_nullable_to_non_nullable
          : planId as String?,
      displayName: displayName == const $CopyWithPlaceholder()
          ? _value.displayName
          // ignore: cast_nullable_to_non_nullable
          : displayName as String?,
      note: note == const $CopyWithPlaceholder()
          ? _value.note
          // ignore: cast_nullable_to_non_nullable
          : note as String?,
      resend: resend == const $CopyWithPlaceholder()
          ? _value.resend
          // ignore: cast_nullable_to_non_nullable
          : resend as bool?,
    );
  }
}

extension $PlatformUserInviteUpdateRequestCopyWith
    on PlatformUserInviteUpdateRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformUserInviteUpdateRequest.copyWith(...)` or like so:`instanceOfPlatformUserInviteUpdateRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformUserInviteUpdateRequestCWProxy get copyWith =>
      _$PlatformUserInviteUpdateRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformUserInviteUpdateRequest _$PlatformUserInviteUpdateRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PlatformUserInviteUpdateRequest',
  json,
  ($checkedConvert) {
    final val = PlatformUserInviteUpdateRequest(
      planId: $checkedConvert('plan_id', (v) => v as String?),
      displayName: $checkedConvert('display_name', (v) => v as String?),
      note: $checkedConvert('note', (v) => v as String?),
      resend: $checkedConvert('resend', (v) => v as bool?),
    );
    return val;
  },
  fieldKeyMap: const {'planId': 'plan_id', 'displayName': 'display_name'},
);

Map<String, dynamic> _$PlatformUserInviteUpdateRequestToJson(
  PlatformUserInviteUpdateRequest instance,
) => <String, dynamic>{
  'plan_id': ?instance.planId,
  'display_name': ?instance.displayName,
  'note': ?instance.note,
  'resend': ?instance.resend,
};
