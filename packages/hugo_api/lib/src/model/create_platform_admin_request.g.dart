// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'create_platform_admin_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$CreatePlatformAdminRequestCWProxy {
  CreatePlatformAdminRequest email(String? email);

  CreatePlatformAdminRequest userId(String? userId);

  CreatePlatformAdminRequest displayName(String? displayName);

  CreatePlatformAdminRequest mode(String? mode);

  CreatePlatformAdminRequest roleLabel(String? roleLabel);

  CreatePlatformAdminRequest note(String? note);

  CreatePlatformAdminRequest reason(String? reason);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CreatePlatformAdminRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CreatePlatformAdminRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CreatePlatformAdminRequest call({
    String? email,
    String? userId,
    String? displayName,
    String? mode,
    String? roleLabel,
    String? note,
    String? reason,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfCreatePlatformAdminRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfCreatePlatformAdminRequest.copyWith.fieldName(...)`
class _$CreatePlatformAdminRequestCWProxyImpl
    implements _$CreatePlatformAdminRequestCWProxy {
  const _$CreatePlatformAdminRequestCWProxyImpl(this._value);

  final CreatePlatformAdminRequest _value;

  @override
  CreatePlatformAdminRequest email(String? email) => this(email: email);

  @override
  CreatePlatformAdminRequest userId(String? userId) => this(userId: userId);

  @override
  CreatePlatformAdminRequest displayName(String? displayName) =>
      this(displayName: displayName);

  @override
  CreatePlatformAdminRequest mode(String? mode) => this(mode: mode);

  @override
  CreatePlatformAdminRequest roleLabel(String? roleLabel) =>
      this(roleLabel: roleLabel);

  @override
  CreatePlatformAdminRequest note(String? note) => this(note: note);

  @override
  CreatePlatformAdminRequest reason(String? reason) => this(reason: reason);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CreatePlatformAdminRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CreatePlatformAdminRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CreatePlatformAdminRequest call({
    Object? email = const $CopyWithPlaceholder(),
    Object? userId = const $CopyWithPlaceholder(),
    Object? displayName = const $CopyWithPlaceholder(),
    Object? mode = const $CopyWithPlaceholder(),
    Object? roleLabel = const $CopyWithPlaceholder(),
    Object? note = const $CopyWithPlaceholder(),
    Object? reason = const $CopyWithPlaceholder(),
  }) {
    return CreatePlatformAdminRequest(
      email: email == const $CopyWithPlaceholder()
          ? _value.email
          // ignore: cast_nullable_to_non_nullable
          : email as String?,
      userId: userId == const $CopyWithPlaceholder()
          ? _value.userId
          // ignore: cast_nullable_to_non_nullable
          : userId as String?,
      displayName: displayName == const $CopyWithPlaceholder()
          ? _value.displayName
          // ignore: cast_nullable_to_non_nullable
          : displayName as String?,
      mode: mode == const $CopyWithPlaceholder()
          ? _value.mode
          // ignore: cast_nullable_to_non_nullable
          : mode as String?,
      roleLabel: roleLabel == const $CopyWithPlaceholder()
          ? _value.roleLabel
          // ignore: cast_nullable_to_non_nullable
          : roleLabel as String?,
      note: note == const $CopyWithPlaceholder()
          ? _value.note
          // ignore: cast_nullable_to_non_nullable
          : note as String?,
      reason: reason == const $CopyWithPlaceholder()
          ? _value.reason
          // ignore: cast_nullable_to_non_nullable
          : reason as String?,
    );
  }
}

extension $CreatePlatformAdminRequestCopyWith on CreatePlatformAdminRequest {
  /// Returns a callable class that can be used as follows: `instanceOfCreatePlatformAdminRequest.copyWith(...)` or like so:`instanceOfCreatePlatformAdminRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$CreatePlatformAdminRequestCWProxy get copyWith =>
      _$CreatePlatformAdminRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

CreatePlatformAdminRequest _$CreatePlatformAdminRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'CreatePlatformAdminRequest',
  json,
  ($checkedConvert) {
    final val = CreatePlatformAdminRequest(
      email: $checkedConvert('email', (v) => v as String?),
      userId: $checkedConvert('user_id', (v) => v as String?),
      displayName: $checkedConvert('display_name', (v) => v as String?),
      mode: $checkedConvert('mode', (v) => v as String?),
      roleLabel: $checkedConvert('role_label', (v) => v as String?),
      note: $checkedConvert('note', (v) => v as String?),
      reason: $checkedConvert('reason', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'userId': 'user_id',
    'displayName': 'display_name',
    'roleLabel': 'role_label',
  },
);

Map<String, dynamic> _$CreatePlatformAdminRequestToJson(
  CreatePlatformAdminRequest instance,
) => <String, dynamic>{
  'email': ?instance.email,
  'user_id': ?instance.userId,
  'display_name': ?instance.displayName,
  'mode': ?instance.mode,
  'role_label': ?instance.roleLabel,
  'note': ?instance.note,
  'reason': ?instance.reason,
};
