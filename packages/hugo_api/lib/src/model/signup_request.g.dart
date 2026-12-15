// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'signup_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$SignupRequestCWProxy {
  SignupRequest email(String email);

  SignupRequest password(String password);

  SignupRequest signupSecret(String? signupSecret);

  SignupRequest username(String? username);

  SignupRequest displayName(String? displayName);

  SignupRequest firstName(String? firstName);

  SignupRequest lastName(String? lastName);

  SignupRequest age(int? age);

  SignupRequest phoneNumber(String? phoneNumber);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SignupRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SignupRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  SignupRequest call({
    String email,
    String password,
    String? signupSecret,
    String? username,
    String? displayName,
    String? firstName,
    String? lastName,
    int? age,
    String? phoneNumber,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfSignupRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfSignupRequest.copyWith.fieldName(...)`
class _$SignupRequestCWProxyImpl implements _$SignupRequestCWProxy {
  const _$SignupRequestCWProxyImpl(this._value);

  final SignupRequest _value;

  @override
  SignupRequest email(String email) => this(email: email);

  @override
  SignupRequest password(String password) => this(password: password);

  @override
  SignupRequest signupSecret(String? signupSecret) =>
      this(signupSecret: signupSecret);

  @override
  SignupRequest username(String? username) => this(username: username);

  @override
  SignupRequest displayName(String? displayName) =>
      this(displayName: displayName);

  @override
  SignupRequest firstName(String? firstName) => this(firstName: firstName);

  @override
  SignupRequest lastName(String? lastName) => this(lastName: lastName);

  @override
  SignupRequest age(int? age) => this(age: age);

  @override
  SignupRequest phoneNumber(String? phoneNumber) =>
      this(phoneNumber: phoneNumber);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SignupRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SignupRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  SignupRequest call({
    Object? email = const $CopyWithPlaceholder(),
    Object? password = const $CopyWithPlaceholder(),
    Object? signupSecret = const $CopyWithPlaceholder(),
    Object? username = const $CopyWithPlaceholder(),
    Object? displayName = const $CopyWithPlaceholder(),
    Object? firstName = const $CopyWithPlaceholder(),
    Object? lastName = const $CopyWithPlaceholder(),
    Object? age = const $CopyWithPlaceholder(),
    Object? phoneNumber = const $CopyWithPlaceholder(),
  }) {
    return SignupRequest(
      email: email == const $CopyWithPlaceholder()
          ? _value.email
          // ignore: cast_nullable_to_non_nullable
          : email as String,
      password: password == const $CopyWithPlaceholder()
          ? _value.password
          // ignore: cast_nullable_to_non_nullable
          : password as String,
      signupSecret: signupSecret == const $CopyWithPlaceholder()
          ? _value.signupSecret
          // ignore: cast_nullable_to_non_nullable
          : signupSecret as String?,
      username: username == const $CopyWithPlaceholder()
          ? _value.username
          // ignore: cast_nullable_to_non_nullable
          : username as String?,
      displayName: displayName == const $CopyWithPlaceholder()
          ? _value.displayName
          // ignore: cast_nullable_to_non_nullable
          : displayName as String?,
      firstName: firstName == const $CopyWithPlaceholder()
          ? _value.firstName
          // ignore: cast_nullable_to_non_nullable
          : firstName as String?,
      lastName: lastName == const $CopyWithPlaceholder()
          ? _value.lastName
          // ignore: cast_nullable_to_non_nullable
          : lastName as String?,
      age: age == const $CopyWithPlaceholder()
          ? _value.age
          // ignore: cast_nullable_to_non_nullable
          : age as int?,
      phoneNumber: phoneNumber == const $CopyWithPlaceholder()
          ? _value.phoneNumber
          // ignore: cast_nullable_to_non_nullable
          : phoneNumber as String?,
    );
  }
}

extension $SignupRequestCopyWith on SignupRequest {
  /// Returns a callable class that can be used as follows: `instanceOfSignupRequest.copyWith(...)` or like so:`instanceOfSignupRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$SignupRequestCWProxy get copyWith => _$SignupRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

SignupRequest _$SignupRequestFromJson(Map<String, dynamic> json) =>
    $checkedCreate('SignupRequest', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['email', 'password']);
      final val = SignupRequest(
        email: $checkedConvert('email', (v) => v as String),
        password: $checkedConvert('password', (v) => v as String),
        signupSecret: $checkedConvert('signupSecret', (v) => v as String?),
        username: $checkedConvert('username', (v) => v as String?),
        displayName: $checkedConvert('displayName', (v) => v as String?),
        firstName: $checkedConvert('firstName', (v) => v as String?),
        lastName: $checkedConvert('lastName', (v) => v as String?),
        age: $checkedConvert('age', (v) => (v as num?)?.toInt()),
        phoneNumber: $checkedConvert('phoneNumber', (v) => v as String?),
      );
      return val;
    });

Map<String, dynamic> _$SignupRequestToJson(SignupRequest instance) =>
    <String, dynamic>{
      'email': instance.email,
      'password': instance.password,
      'signupSecret': ?instance.signupSecret,
      'username': ?instance.username,
      'displayName': ?instance.displayName,
      'firstName': ?instance.firstName,
      'lastName': ?instance.lastName,
      'age': ?instance.age,
      'phoneNumber': ?instance.phoneNumber,
    };
