// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'sign_in_finish_input.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$SignInFinishInputCWProxy {
  SignInFinishInput note(String? note);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SignInFinishInput(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SignInFinishInput(...).copyWith(id: 12, name: "My name")
  /// ````
  SignInFinishInput call({String? note});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfSignInFinishInput.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfSignInFinishInput.copyWith.fieldName(...)`
class _$SignInFinishInputCWProxyImpl implements _$SignInFinishInputCWProxy {
  const _$SignInFinishInputCWProxyImpl(this._value);

  final SignInFinishInput _value;

  @override
  SignInFinishInput note(String? note) => this(note: note);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SignInFinishInput(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SignInFinishInput(...).copyWith(id: 12, name: "My name")
  /// ````
  SignInFinishInput call({Object? note = const $CopyWithPlaceholder()}) {
    return SignInFinishInput(
      note: note == const $CopyWithPlaceholder()
          ? _value.note
          // ignore: cast_nullable_to_non_nullable
          : note as String?,
    );
  }
}

extension $SignInFinishInputCopyWith on SignInFinishInput {
  /// Returns a callable class that can be used as follows: `instanceOfSignInFinishInput.copyWith(...)` or like so:`instanceOfSignInFinishInput.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$SignInFinishInputCWProxy get copyWith =>
      _$SignInFinishInputCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

SignInFinishInput _$SignInFinishInputFromJson(Map<String, dynamic> json) =>
    $checkedCreate('SignInFinishInput', json, ($checkedConvert) {
      final val = SignInFinishInput(
        note: $checkedConvert('note', (v) => v as String?),
      );
      return val;
    });

Map<String, dynamic> _$SignInFinishInputToJson(SignInFinishInput instance) =>
    <String, dynamic>{'note': ?instance.note};
