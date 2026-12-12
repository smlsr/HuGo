// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_config_validation_result.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformConfigValidationResultCWProxy {
  PlatformConfigValidationResult ok(bool? ok);

  PlatformConfigValidationResult messages(List<String>? messages);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformConfigValidationResult(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformConfigValidationResult(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformConfigValidationResult call({bool? ok, List<String>? messages});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformConfigValidationResult.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformConfigValidationResult.copyWith.fieldName(...)`
class _$PlatformConfigValidationResultCWProxyImpl
    implements _$PlatformConfigValidationResultCWProxy {
  const _$PlatformConfigValidationResultCWProxyImpl(this._value);

  final PlatformConfigValidationResult _value;

  @override
  PlatformConfigValidationResult ok(bool? ok) => this(ok: ok);

  @override
  PlatformConfigValidationResult messages(List<String>? messages) =>
      this(messages: messages);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformConfigValidationResult(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformConfigValidationResult(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformConfigValidationResult call({
    Object? ok = const $CopyWithPlaceholder(),
    Object? messages = const $CopyWithPlaceholder(),
  }) {
    return PlatformConfigValidationResult(
      ok: ok == const $CopyWithPlaceholder()
          ? _value.ok
          // ignore: cast_nullable_to_non_nullable
          : ok as bool?,
      messages: messages == const $CopyWithPlaceholder()
          ? _value.messages
          // ignore: cast_nullable_to_non_nullable
          : messages as List<String>?,
    );
  }
}

extension $PlatformConfigValidationResultCopyWith
    on PlatformConfigValidationResult {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformConfigValidationResult.copyWith(...)` or like so:`instanceOfPlatformConfigValidationResult.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformConfigValidationResultCWProxy get copyWith =>
      _$PlatformConfigValidationResultCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformConfigValidationResult _$PlatformConfigValidationResultFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('PlatformConfigValidationResult', json, ($checkedConvert) {
  final val = PlatformConfigValidationResult(
    ok: $checkedConvert('ok', (v) => v as bool?),
    messages: $checkedConvert(
      'messages',
      (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
    ),
  );
  return val;
});

Map<String, dynamic> _$PlatformConfigValidationResultToJson(
  PlatformConfigValidationResult instance,
) => <String, dynamic>{'ok': ?instance.ok, 'messages': ?instance.messages};
