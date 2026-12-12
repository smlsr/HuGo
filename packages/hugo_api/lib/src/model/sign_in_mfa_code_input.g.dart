// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'sign_in_mfa_code_input.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$SignInMFACodeInputCWProxy {
  SignInMFACodeInput code(String code);

  SignInMFACodeInput challengeId(String? challengeId);

  SignInMFACodeInput domain(String? domain);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SignInMFACodeInput(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SignInMFACodeInput(...).copyWith(id: 12, name: "My name")
  /// ````
  SignInMFACodeInput call({String code, String? challengeId, String? domain});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfSignInMFACodeInput.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfSignInMFACodeInput.copyWith.fieldName(...)`
class _$SignInMFACodeInputCWProxyImpl implements _$SignInMFACodeInputCWProxy {
  const _$SignInMFACodeInputCWProxyImpl(this._value);

  final SignInMFACodeInput _value;

  @override
  SignInMFACodeInput code(String code) => this(code: code);

  @override
  SignInMFACodeInput challengeId(String? challengeId) =>
      this(challengeId: challengeId);

  @override
  SignInMFACodeInput domain(String? domain) => this(domain: domain);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SignInMFACodeInput(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SignInMFACodeInput(...).copyWith(id: 12, name: "My name")
  /// ````
  SignInMFACodeInput call({
    Object? code = const $CopyWithPlaceholder(),
    Object? challengeId = const $CopyWithPlaceholder(),
    Object? domain = const $CopyWithPlaceholder(),
  }) {
    return SignInMFACodeInput(
      code: code == const $CopyWithPlaceholder()
          ? _value.code
          // ignore: cast_nullable_to_non_nullable
          : code as String,
      challengeId: challengeId == const $CopyWithPlaceholder()
          ? _value.challengeId
          // ignore: cast_nullable_to_non_nullable
          : challengeId as String?,
      domain: domain == const $CopyWithPlaceholder()
          ? _value.domain
          // ignore: cast_nullable_to_non_nullable
          : domain as String?,
    );
  }
}

extension $SignInMFACodeInputCopyWith on SignInMFACodeInput {
  /// Returns a callable class that can be used as follows: `instanceOfSignInMFACodeInput.copyWith(...)` or like so:`instanceOfSignInMFACodeInput.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$SignInMFACodeInputCWProxy get copyWith =>
      _$SignInMFACodeInputCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

SignInMFACodeInput _$SignInMFACodeInputFromJson(Map<String, dynamic> json) =>
    $checkedCreate('SignInMFACodeInput', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['code']);
      final val = SignInMFACodeInput(
        code: $checkedConvert('code', (v) => v as String),
        challengeId: $checkedConvert('challenge_id', (v) => v as String?),
        domain: $checkedConvert('domain', (v) => v as String?),
      );
      return val;
    }, fieldKeyMap: const {'challengeId': 'challenge_id'});

Map<String, dynamic> _$SignInMFACodeInputToJson(SignInMFACodeInput instance) =>
    <String, dynamic>{
      'code': instance.code,
      'challenge_id': ?instance.challengeId,
      'domain': ?instance.domain,
    };
