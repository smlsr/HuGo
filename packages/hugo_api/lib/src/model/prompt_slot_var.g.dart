// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'prompt_slot_var.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PromptSlotVarCWProxy {
  PromptSlotVar name(String name);

  PromptSlotVar type(PromptSlotVarTypeEnum type);

  PromptSlotVar trust(PromptVarTrust trust);

  PromptSlotVar required_(bool? required_);

  PromptSlotVar example(String? example);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PromptSlotVar(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PromptSlotVar(...).copyWith(id: 12, name: "My name")
  /// ````
  PromptSlotVar call({
    String name,
    PromptSlotVarTypeEnum type,
    PromptVarTrust trust,
    bool? required_,
    String? example,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPromptSlotVar.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPromptSlotVar.copyWith.fieldName(...)`
class _$PromptSlotVarCWProxyImpl implements _$PromptSlotVarCWProxy {
  const _$PromptSlotVarCWProxyImpl(this._value);

  final PromptSlotVar _value;

  @override
  PromptSlotVar name(String name) => this(name: name);

  @override
  PromptSlotVar type(PromptSlotVarTypeEnum type) => this(type: type);

  @override
  PromptSlotVar trust(PromptVarTrust trust) => this(trust: trust);

  @override
  PromptSlotVar required_(bool? required_) => this(required_: required_);

  @override
  PromptSlotVar example(String? example) => this(example: example);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PromptSlotVar(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PromptSlotVar(...).copyWith(id: 12, name: "My name")
  /// ````
  PromptSlotVar call({
    Object? name = const $CopyWithPlaceholder(),
    Object? type = const $CopyWithPlaceholder(),
    Object? trust = const $CopyWithPlaceholder(),
    Object? required_ = const $CopyWithPlaceholder(),
    Object? example = const $CopyWithPlaceholder(),
  }) {
    return PromptSlotVar(
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String,
      type: type == const $CopyWithPlaceholder()
          ? _value.type
          // ignore: cast_nullable_to_non_nullable
          : type as PromptSlotVarTypeEnum,
      trust: trust == const $CopyWithPlaceholder()
          ? _value.trust
          // ignore: cast_nullable_to_non_nullable
          : trust as PromptVarTrust,
      required_: required_ == const $CopyWithPlaceholder()
          ? _value.required_
          // ignore: cast_nullable_to_non_nullable
          : required_ as bool?,
      example: example == const $CopyWithPlaceholder()
          ? _value.example
          // ignore: cast_nullable_to_non_nullable
          : example as String?,
    );
  }
}

extension $PromptSlotVarCopyWith on PromptSlotVar {
  /// Returns a callable class that can be used as follows: `instanceOfPromptSlotVar.copyWith(...)` or like so:`instanceOfPromptSlotVar.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PromptSlotVarCWProxy get copyWith => _$PromptSlotVarCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PromptSlotVar _$PromptSlotVarFromJson(Map<String, dynamic> json) =>
    $checkedCreate('PromptSlotVar', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['name', 'type', 'trust']);
      final val = PromptSlotVar(
        name: $checkedConvert('name', (v) => v as String),
        type: $checkedConvert(
          'type',
          (v) => $enumDecode(_$PromptSlotVarTypeEnumEnumMap, v),
        ),
        trust: $checkedConvert(
          'trust',
          (v) => $enumDecode(_$PromptVarTrustEnumMap, v),
        ),
        required_: $checkedConvert('required', (v) => v as bool?),
        example: $checkedConvert('example', (v) => v as String?),
      );
      return val;
    }, fieldKeyMap: const {'required_': 'required'});

Map<String, dynamic> _$PromptSlotVarToJson(PromptSlotVar instance) =>
    <String, dynamic>{
      'name': instance.name,
      'type': _$PromptSlotVarTypeEnumEnumMap[instance.type]!,
      'trust': _$PromptVarTrustEnumMap[instance.trust]!,
      'required': ?instance.required_,
      'example': ?instance.example,
    };

const _$PromptSlotVarTypeEnumEnumMap = {
  PromptSlotVarTypeEnum.string: 'string',
  PromptSlotVarTypeEnum.int_: 'int',
  PromptSlotVarTypeEnum.bool_: 'bool',
  PromptSlotVarTypeEnum.datetime: 'datetime',
  PromptSlotVarTypeEnum.list: 'list',
  PromptSlotVarTypeEnum.object: 'object',
};

const _$PromptVarTrustEnumMap = {
  PromptVarTrust.trusted: 'trusted',
  PromptVarTrust.untrusted: 'untrusted',
};
