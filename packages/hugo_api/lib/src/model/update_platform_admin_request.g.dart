// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'update_platform_admin_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$UpdatePlatformAdminRequestCWProxy {
  UpdatePlatformAdminRequest note(String? note);

  UpdatePlatformAdminRequest roleLabel(String? roleLabel);

  UpdatePlatformAdminRequest status(String? status);

  UpdatePlatformAdminRequest reason(String? reason);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UpdatePlatformAdminRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UpdatePlatformAdminRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  UpdatePlatformAdminRequest call({
    String? note,
    String? roleLabel,
    String? status,
    String? reason,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfUpdatePlatformAdminRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfUpdatePlatformAdminRequest.copyWith.fieldName(...)`
class _$UpdatePlatformAdminRequestCWProxyImpl
    implements _$UpdatePlatformAdminRequestCWProxy {
  const _$UpdatePlatformAdminRequestCWProxyImpl(this._value);

  final UpdatePlatformAdminRequest _value;

  @override
  UpdatePlatformAdminRequest note(String? note) => this(note: note);

  @override
  UpdatePlatformAdminRequest roleLabel(String? roleLabel) =>
      this(roleLabel: roleLabel);

  @override
  UpdatePlatformAdminRequest status(String? status) => this(status: status);

  @override
  UpdatePlatformAdminRequest reason(String? reason) => this(reason: reason);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UpdatePlatformAdminRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UpdatePlatformAdminRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  UpdatePlatformAdminRequest call({
    Object? note = const $CopyWithPlaceholder(),
    Object? roleLabel = const $CopyWithPlaceholder(),
    Object? status = const $CopyWithPlaceholder(),
    Object? reason = const $CopyWithPlaceholder(),
  }) {
    return UpdatePlatformAdminRequest(
      note: note == const $CopyWithPlaceholder()
          ? _value.note
          // ignore: cast_nullable_to_non_nullable
          : note as String?,
      roleLabel: roleLabel == const $CopyWithPlaceholder()
          ? _value.roleLabel
          // ignore: cast_nullable_to_non_nullable
          : roleLabel as String?,
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as String?,
      reason: reason == const $CopyWithPlaceholder()
          ? _value.reason
          // ignore: cast_nullable_to_non_nullable
          : reason as String?,
    );
  }
}

extension $UpdatePlatformAdminRequestCopyWith on UpdatePlatformAdminRequest {
  /// Returns a callable class that can be used as follows: `instanceOfUpdatePlatformAdminRequest.copyWith(...)` or like so:`instanceOfUpdatePlatformAdminRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$UpdatePlatformAdminRequestCWProxy get copyWith =>
      _$UpdatePlatformAdminRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

UpdatePlatformAdminRequest _$UpdatePlatformAdminRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('UpdatePlatformAdminRequest', json, ($checkedConvert) {
  final val = UpdatePlatformAdminRequest(
    note: $checkedConvert('note', (v) => v as String?),
    roleLabel: $checkedConvert('role_label', (v) => v as String?),
    status: $checkedConvert('status', (v) => v as String?),
    reason: $checkedConvert('reason', (v) => v as String?),
  );
  return val;
}, fieldKeyMap: const {'roleLabel': 'role_label'});

Map<String, dynamic> _$UpdatePlatformAdminRequestToJson(
  UpdatePlatformAdminRequest instance,
) => <String, dynamic>{
  'note': ?instance.note,
  'role_label': ?instance.roleLabel,
  'status': ?instance.status,
  'reason': ?instance.reason,
};
