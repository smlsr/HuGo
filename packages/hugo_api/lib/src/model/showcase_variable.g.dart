// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'showcase_variable.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ShowcaseVariableCWProxy {
  ShowcaseVariable key(String key);

  ShowcaseVariable type(ShowcaseVariableTypeEnum type);

  ShowcaseVariable description(String description);

  ShowcaseVariable default_(Object? default_);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ShowcaseVariable(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ShowcaseVariable(...).copyWith(id: 12, name: "My name")
  /// ````
  ShowcaseVariable call({
    String key,
    ShowcaseVariableTypeEnum type,
    String description,
    Object? default_,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfShowcaseVariable.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfShowcaseVariable.copyWith.fieldName(...)`
class _$ShowcaseVariableCWProxyImpl implements _$ShowcaseVariableCWProxy {
  const _$ShowcaseVariableCWProxyImpl(this._value);

  final ShowcaseVariable _value;

  @override
  ShowcaseVariable key(String key) => this(key: key);

  @override
  ShowcaseVariable type(ShowcaseVariableTypeEnum type) => this(type: type);

  @override
  ShowcaseVariable description(String description) =>
      this(description: description);

  @override
  ShowcaseVariable default_(Object? default_) => this(default_: default_);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ShowcaseVariable(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ShowcaseVariable(...).copyWith(id: 12, name: "My name")
  /// ````
  ShowcaseVariable call({
    Object? key = const $CopyWithPlaceholder(),
    Object? type = const $CopyWithPlaceholder(),
    Object? description = const $CopyWithPlaceholder(),
    Object? default_ = const $CopyWithPlaceholder(),
  }) {
    return ShowcaseVariable(
      key: key == const $CopyWithPlaceholder()
          ? _value.key
          // ignore: cast_nullable_to_non_nullable
          : key as String,
      type: type == const $CopyWithPlaceholder()
          ? _value.type
          // ignore: cast_nullable_to_non_nullable
          : type as ShowcaseVariableTypeEnum,
      description: description == const $CopyWithPlaceholder()
          ? _value.description
          // ignore: cast_nullable_to_non_nullable
          : description as String,
      default_: default_ == const $CopyWithPlaceholder()
          ? _value.default_
          // ignore: cast_nullable_to_non_nullable
          : default_ as Object?,
    );
  }
}

extension $ShowcaseVariableCopyWith on ShowcaseVariable {
  /// Returns a callable class that can be used as follows: `instanceOfShowcaseVariable.copyWith(...)` or like so:`instanceOfShowcaseVariable.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ShowcaseVariableCWProxy get copyWith => _$ShowcaseVariableCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ShowcaseVariable _$ShowcaseVariableFromJson(Map<String, dynamic> json) =>
    $checkedCreate('ShowcaseVariable', json, ($checkedConvert) {
      $checkKeys(
        json,
        requiredKeys: const ['key', 'type', 'description', 'default'],
      );
      final val = ShowcaseVariable(
        key: $checkedConvert('key', (v) => v as String),
        type: $checkedConvert(
          'type',
          (v) => $enumDecode(_$ShowcaseVariableTypeEnumEnumMap, v),
        ),
        description: $checkedConvert('description', (v) => v as String),
        default_: $checkedConvert('default', (v) => v),
      );
      return val;
    }, fieldKeyMap: const {'default_': 'default'});

Map<String, dynamic> _$ShowcaseVariableToJson(ShowcaseVariable instance) =>
    <String, dynamic>{
      'key': instance.key,
      'type': _$ShowcaseVariableTypeEnumEnumMap[instance.type]!,
      'description': instance.description,
      'default': instance.default_,
    };

const _$ShowcaseVariableTypeEnumEnumMap = {
  ShowcaseVariableTypeEnum.string: 'string',
  ShowcaseVariableTypeEnum.int_: 'int',
  ShowcaseVariableTypeEnum.number: 'number',
  ShowcaseVariableTypeEnum.bool_: 'bool',
};
