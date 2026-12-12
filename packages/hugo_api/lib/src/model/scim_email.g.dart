// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'scim_email.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ScimEmailCWProxy {
  ScimEmail value(String value);

  ScimEmail type(String? type);

  ScimEmail primary(bool? primary);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ScimEmail(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ScimEmail(...).copyWith(id: 12, name: "My name")
  /// ````
  ScimEmail call({String value, String? type, bool? primary});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfScimEmail.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfScimEmail.copyWith.fieldName(...)`
class _$ScimEmailCWProxyImpl implements _$ScimEmailCWProxy {
  const _$ScimEmailCWProxyImpl(this._value);

  final ScimEmail _value;

  @override
  ScimEmail value(String value) => this(value: value);

  @override
  ScimEmail type(String? type) => this(type: type);

  @override
  ScimEmail primary(bool? primary) => this(primary: primary);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ScimEmail(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ScimEmail(...).copyWith(id: 12, name: "My name")
  /// ````
  ScimEmail call({
    Object? value = const $CopyWithPlaceholder(),
    Object? type = const $CopyWithPlaceholder(),
    Object? primary = const $CopyWithPlaceholder(),
  }) {
    return ScimEmail(
      value: value == const $CopyWithPlaceholder()
          ? _value.value
          // ignore: cast_nullable_to_non_nullable
          : value as String,
      type: type == const $CopyWithPlaceholder()
          ? _value.type
          // ignore: cast_nullable_to_non_nullable
          : type as String?,
      primary: primary == const $CopyWithPlaceholder()
          ? _value.primary
          // ignore: cast_nullable_to_non_nullable
          : primary as bool?,
    );
  }
}

extension $ScimEmailCopyWith on ScimEmail {
  /// Returns a callable class that can be used as follows: `instanceOfScimEmail.copyWith(...)` or like so:`instanceOfScimEmail.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ScimEmailCWProxy get copyWith => _$ScimEmailCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ScimEmail _$ScimEmailFromJson(Map<String, dynamic> json) =>
    $checkedCreate('ScimEmail', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['value']);
      final val = ScimEmail(
        value: $checkedConvert('value', (v) => v as String),
        type: $checkedConvert('type', (v) => v as String?),
        primary: $checkedConvert('primary', (v) => v as bool?),
      );
      return val;
    });

Map<String, dynamic> _$ScimEmailToJson(ScimEmail instance) => <String, dynamic>{
  'value': instance.value,
  'type': ?instance.type,
  'primary': ?instance.primary,
};
