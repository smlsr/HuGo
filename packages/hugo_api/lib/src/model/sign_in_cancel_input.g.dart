// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'sign_in_cancel_input.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$SignInCancelInputCWProxy {
  SignInCancelInput reason(String? reason);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SignInCancelInput(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SignInCancelInput(...).copyWith(id: 12, name: "My name")
  /// ````
  SignInCancelInput call({String? reason});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfSignInCancelInput.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfSignInCancelInput.copyWith.fieldName(...)`
class _$SignInCancelInputCWProxyImpl implements _$SignInCancelInputCWProxy {
  const _$SignInCancelInputCWProxyImpl(this._value);

  final SignInCancelInput _value;

  @override
  SignInCancelInput reason(String? reason) => this(reason: reason);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SignInCancelInput(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SignInCancelInput(...).copyWith(id: 12, name: "My name")
  /// ````
  SignInCancelInput call({Object? reason = const $CopyWithPlaceholder()}) {
    return SignInCancelInput(
      reason: reason == const $CopyWithPlaceholder()
          ? _value.reason
          // ignore: cast_nullable_to_non_nullable
          : reason as String?,
    );
  }
}

extension $SignInCancelInputCopyWith on SignInCancelInput {
  /// Returns a callable class that can be used as follows: `instanceOfSignInCancelInput.copyWith(...)` or like so:`instanceOfSignInCancelInput.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$SignInCancelInputCWProxy get copyWith =>
      _$SignInCancelInputCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

SignInCancelInput _$SignInCancelInputFromJson(Map<String, dynamic> json) =>
    $checkedCreate('SignInCancelInput', json, ($checkedConvert) {
      final val = SignInCancelInput(
        reason: $checkedConvert('reason', (v) => v as String?),
      );
      return val;
    });

Map<String, dynamic> _$SignInCancelInputToJson(SignInCancelInput instance) =>
    <String, dynamic>{'reason': ?instance.reason};
