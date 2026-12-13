// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'scim_name.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ScimNameCWProxy {
  ScimName formatted(String? formatted);

  ScimName givenName(String? givenName);

  ScimName familyName(String? familyName);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ScimName(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ScimName(...).copyWith(id: 12, name: "My name")
  /// ````
  ScimName call({String? formatted, String? givenName, String? familyName});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfScimName.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfScimName.copyWith.fieldName(...)`
class _$ScimNameCWProxyImpl implements _$ScimNameCWProxy {
  const _$ScimNameCWProxyImpl(this._value);

  final ScimName _value;

  @override
  ScimName formatted(String? formatted) => this(formatted: formatted);

  @override
  ScimName givenName(String? givenName) => this(givenName: givenName);

  @override
  ScimName familyName(String? familyName) => this(familyName: familyName);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ScimName(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ScimName(...).copyWith(id: 12, name: "My name")
  /// ````
  ScimName call({
    Object? formatted = const $CopyWithPlaceholder(),
    Object? givenName = const $CopyWithPlaceholder(),
    Object? familyName = const $CopyWithPlaceholder(),
  }) {
    return ScimName(
      formatted: formatted == const $CopyWithPlaceholder()
          ? _value.formatted
          // ignore: cast_nullable_to_non_nullable
          : formatted as String?,
      givenName: givenName == const $CopyWithPlaceholder()
          ? _value.givenName
          // ignore: cast_nullable_to_non_nullable
          : givenName as String?,
      familyName: familyName == const $CopyWithPlaceholder()
          ? _value.familyName
          // ignore: cast_nullable_to_non_nullable
          : familyName as String?,
    );
  }
}

extension $ScimNameCopyWith on ScimName {
  /// Returns a callable class that can be used as follows: `instanceOfScimName.copyWith(...)` or like so:`instanceOfScimName.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ScimNameCWProxy get copyWith => _$ScimNameCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ScimName _$ScimNameFromJson(Map<String, dynamic> json) =>
    $checkedCreate('ScimName', json, ($checkedConvert) {
      final val = ScimName(
        formatted: $checkedConvert('formatted', (v) => v as String?),
        givenName: $checkedConvert('givenName', (v) => v as String?),
        familyName: $checkedConvert('familyName', (v) => v as String?),
      );
      return val;
    });

Map<String, dynamic> _$ScimNameToJson(ScimName instance) => <String, dynamic>{
  'formatted': ?instance.formatted,
  'givenName': ?instance.givenName,
  'familyName': ?instance.familyName,
};
