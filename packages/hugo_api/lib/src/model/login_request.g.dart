// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'login_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$LoginRequestCWProxy {
  LoginRequest authType(LoginRequestAuthTypeEnum? authType);

  LoginRequest idp(String? idp);

  LoginRequest idToken(String? idToken);

  LoginRequest nonce(String? nonce);

  LoginRequest token(String? token);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `LoginRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// LoginRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  LoginRequest call({
    LoginRequestAuthTypeEnum? authType,
    String? idp,
    String? idToken,
    String? nonce,
    String? token,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfLoginRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfLoginRequest.copyWith.fieldName(...)`
class _$LoginRequestCWProxyImpl implements _$LoginRequestCWProxy {
  const _$LoginRequestCWProxyImpl(this._value);

  final LoginRequest _value;

  @override
  LoginRequest authType(LoginRequestAuthTypeEnum? authType) =>
      this(authType: authType);

  @override
  LoginRequest idp(String? idp) => this(idp: idp);

  @override
  LoginRequest idToken(String? idToken) => this(idToken: idToken);

  @override
  LoginRequest nonce(String? nonce) => this(nonce: nonce);

  @override
  LoginRequest token(String? token) => this(token: token);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `LoginRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// LoginRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  LoginRequest call({
    Object? authType = const $CopyWithPlaceholder(),
    Object? idp = const $CopyWithPlaceholder(),
    Object? idToken = const $CopyWithPlaceholder(),
    Object? nonce = const $CopyWithPlaceholder(),
    Object? token = const $CopyWithPlaceholder(),
  }) {
    return LoginRequest(
      authType: authType == const $CopyWithPlaceholder()
          ? _value.authType
          // ignore: cast_nullable_to_non_nullable
          : authType as LoginRequestAuthTypeEnum?,
      idp: idp == const $CopyWithPlaceholder()
          ? _value.idp
          // ignore: cast_nullable_to_non_nullable
          : idp as String?,
      idToken: idToken == const $CopyWithPlaceholder()
          ? _value.idToken
          // ignore: cast_nullable_to_non_nullable
          : idToken as String?,
      nonce: nonce == const $CopyWithPlaceholder()
          ? _value.nonce
          // ignore: cast_nullable_to_non_nullable
          : nonce as String?,
      token: token == const $CopyWithPlaceholder()
          ? _value.token
          // ignore: cast_nullable_to_non_nullable
          : token as String?,
    );
  }
}

extension $LoginRequestCopyWith on LoginRequest {
  /// Returns a callable class that can be used as follows: `instanceOfLoginRequest.copyWith(...)` or like so:`instanceOfLoginRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$LoginRequestCWProxy get copyWith => _$LoginRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

LoginRequest _$LoginRequestFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'LoginRequest',
      json,
      ($checkedConvert) {
        final val = LoginRequest(
          authType: $checkedConvert(
            'auth_type',
            (v) => $enumDecodeNullable(_$LoginRequestAuthTypeEnumEnumMap, v),
          ),
          idp: $checkedConvert('idp', (v) => v as String?),
          idToken: $checkedConvert('id_token', (v) => v as String?),
          nonce: $checkedConvert('nonce', (v) => v as String?),
          token: $checkedConvert('token', (v) => v as String?),
        );
        return val;
      },
      fieldKeyMap: const {'authType': 'auth_type', 'idToken': 'id_token'},
    );

Map<String, dynamic> _$LoginRequestToJson(LoginRequest instance) =>
    <String, dynamic>{
      'auth_type': ?_$LoginRequestAuthTypeEnumEnumMap[instance.authType],
      'idp': ?instance.idp,
      'id_token': ?instance.idToken,
      'nonce': ?instance.nonce,
      'token': ?instance.token,
    };

const _$LoginRequestAuthTypeEnumEnumMap = {
  LoginRequestAuthTypeEnum.sso: 'sso',
  LoginRequestAuthTypeEnum.test: 'test',
};
