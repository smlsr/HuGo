// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'password_login_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PasswordLoginRequestCWProxy {
  PasswordLoginRequest identifier(String identifier);

  PasswordLoginRequest password(String password);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PasswordLoginRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PasswordLoginRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PasswordLoginRequest call({String identifier, String password});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPasswordLoginRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPasswordLoginRequest.copyWith.fieldName(...)`
class _$PasswordLoginRequestCWProxyImpl
    implements _$PasswordLoginRequestCWProxy {
  const _$PasswordLoginRequestCWProxyImpl(this._value);

  final PasswordLoginRequest _value;

  @override
  PasswordLoginRequest identifier(String identifier) =>
      this(identifier: identifier);

  @override
  PasswordLoginRequest password(String password) => this(password: password);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PasswordLoginRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PasswordLoginRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PasswordLoginRequest call({
    Object? identifier = const $CopyWithPlaceholder(),
    Object? password = const $CopyWithPlaceholder(),
  }) {
    return PasswordLoginRequest(
      identifier: identifier == const $CopyWithPlaceholder()
          ? _value.identifier
          // ignore: cast_nullable_to_non_nullable
          : identifier as String,
      password: password == const $CopyWithPlaceholder()
          ? _value.password
          // ignore: cast_nullable_to_non_nullable
          : password as String,
    );
  }
}

extension $PasswordLoginRequestCopyWith on PasswordLoginRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPasswordLoginRequest.copyWith(...)` or like so:`instanceOfPasswordLoginRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PasswordLoginRequestCWProxy get copyWith =>
      _$PasswordLoginRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PasswordLoginRequest _$PasswordLoginRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('PasswordLoginRequest', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['identifier', 'password']);
  final val = PasswordLoginRequest(
    identifier: $checkedConvert('identifier', (v) => v as String),
    password: $checkedConvert('password', (v) => v as String),
  );
  return val;
});

Map<String, dynamic> _$PasswordLoginRequestToJson(
  PasswordLoginRequest instance,
) => <String, dynamic>{
  'identifier': instance.identifier,
  'password': instance.password,
};
