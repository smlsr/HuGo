// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'change_my_password_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ChangeMyPasswordRequestCWProxy {
  ChangeMyPasswordRequest currentPassword(String? currentPassword);

  ChangeMyPasswordRequest newPassword(String newPassword);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ChangeMyPasswordRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ChangeMyPasswordRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  ChangeMyPasswordRequest call({String? currentPassword, String newPassword});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfChangeMyPasswordRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfChangeMyPasswordRequest.copyWith.fieldName(...)`
class _$ChangeMyPasswordRequestCWProxyImpl
    implements _$ChangeMyPasswordRequestCWProxy {
  const _$ChangeMyPasswordRequestCWProxyImpl(this._value);

  final ChangeMyPasswordRequest _value;

  @override
  ChangeMyPasswordRequest currentPassword(String? currentPassword) =>
      this(currentPassword: currentPassword);

  @override
  ChangeMyPasswordRequest newPassword(String newPassword) =>
      this(newPassword: newPassword);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ChangeMyPasswordRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ChangeMyPasswordRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  ChangeMyPasswordRequest call({
    Object? currentPassword = const $CopyWithPlaceholder(),
    Object? newPassword = const $CopyWithPlaceholder(),
  }) {
    return ChangeMyPasswordRequest(
      currentPassword: currentPassword == const $CopyWithPlaceholder()
          ? _value.currentPassword
          // ignore: cast_nullable_to_non_nullable
          : currentPassword as String?,
      newPassword: newPassword == const $CopyWithPlaceholder()
          ? _value.newPassword
          // ignore: cast_nullable_to_non_nullable
          : newPassword as String,
    );
  }
}

extension $ChangeMyPasswordRequestCopyWith on ChangeMyPasswordRequest {
  /// Returns a callable class that can be used as follows: `instanceOfChangeMyPasswordRequest.copyWith(...)` or like so:`instanceOfChangeMyPasswordRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ChangeMyPasswordRequestCWProxy get copyWith =>
      _$ChangeMyPasswordRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ChangeMyPasswordRequest _$ChangeMyPasswordRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'ChangeMyPasswordRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['new_password']);
    final val = ChangeMyPasswordRequest(
      currentPassword: $checkedConvert('current_password', (v) => v as String?),
      newPassword: $checkedConvert('new_password', (v) => v as String),
    );
    return val;
  },
  fieldKeyMap: const {
    'currentPassword': 'current_password',
    'newPassword': 'new_password',
  },
);

Map<String, dynamic> _$ChangeMyPasswordRequestToJson(
  ChangeMyPasswordRequest instance,
) => <String, dynamic>{
  'current_password': ?instance.currentPassword,
  'new_password': instance.newPassword,
};
