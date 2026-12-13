// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'scim_group_member.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ScimGroupMemberCWProxy {
  ScimGroupMember value(String value);

  ScimGroupMember dollarRef(String? dollarRef);

  ScimGroupMember display(String? display);

  ScimGroupMember type(String? type);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ScimGroupMember(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ScimGroupMember(...).copyWith(id: 12, name: "My name")
  /// ````
  ScimGroupMember call({
    String value,
    String? dollarRef,
    String? display,
    String? type,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfScimGroupMember.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfScimGroupMember.copyWith.fieldName(...)`
class _$ScimGroupMemberCWProxyImpl implements _$ScimGroupMemberCWProxy {
  const _$ScimGroupMemberCWProxyImpl(this._value);

  final ScimGroupMember _value;

  @override
  ScimGroupMember value(String value) => this(value: value);

  @override
  ScimGroupMember dollarRef(String? dollarRef) => this(dollarRef: dollarRef);

  @override
  ScimGroupMember display(String? display) => this(display: display);

  @override
  ScimGroupMember type(String? type) => this(type: type);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ScimGroupMember(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ScimGroupMember(...).copyWith(id: 12, name: "My name")
  /// ````
  ScimGroupMember call({
    Object? value = const $CopyWithPlaceholder(),
    Object? dollarRef = const $CopyWithPlaceholder(),
    Object? display = const $CopyWithPlaceholder(),
    Object? type = const $CopyWithPlaceholder(),
  }) {
    return ScimGroupMember(
      value: value == const $CopyWithPlaceholder()
          ? _value.value
          // ignore: cast_nullable_to_non_nullable
          : value as String,
      dollarRef: dollarRef == const $CopyWithPlaceholder()
          ? _value.dollarRef
          // ignore: cast_nullable_to_non_nullable
          : dollarRef as String?,
      display: display == const $CopyWithPlaceholder()
          ? _value.display
          // ignore: cast_nullable_to_non_nullable
          : display as String?,
      type: type == const $CopyWithPlaceholder()
          ? _value.type
          // ignore: cast_nullable_to_non_nullable
          : type as String?,
    );
  }
}

extension $ScimGroupMemberCopyWith on ScimGroupMember {
  /// Returns a callable class that can be used as follows: `instanceOfScimGroupMember.copyWith(...)` or like so:`instanceOfScimGroupMember.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ScimGroupMemberCWProxy get copyWith => _$ScimGroupMemberCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ScimGroupMember _$ScimGroupMemberFromJson(Map<String, dynamic> json) =>
    $checkedCreate('ScimGroupMember', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['value']);
      final val = ScimGroupMember(
        value: $checkedConvert('value', (v) => v as String),
        dollarRef: $checkedConvert(r'$ref', (v) => v as String?),
        display: $checkedConvert('display', (v) => v as String?),
        type: $checkedConvert('type', (v) => v as String?),
      );
      return val;
    }, fieldKeyMap: const {'dollarRef': r'$ref'});

Map<String, dynamic> _$ScimGroupMemberToJson(ScimGroupMember instance) =>
    <String, dynamic>{
      'value': instance.value,
      r'$ref': ?instance.dollarRef,
      'display': ?instance.display,
      'type': ?instance.type,
    };
