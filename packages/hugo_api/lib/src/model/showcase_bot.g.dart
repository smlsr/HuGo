// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'showcase_bot.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ShowcaseBotCWProxy {
  ShowcaseBot key(String key);

  ShowcaseBot name(String name);

  ShowcaseBot avatar(String? avatar);

  ShowcaseBot instructions(String instructions);

  ShowcaseBot approvalMode(String approvalMode);

  ShowcaseBot placement(String placement);

  ShowcaseBot memoryOn(bool memoryOn);

  ShowcaseBot models(Map<String, Object?>? models);

  ShowcaseBot defaultSelection(Map<String, Object?>? defaultSelection);

  ShowcaseBot grants(List<ShowcaseGrant> grants);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ShowcaseBot(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ShowcaseBot(...).copyWith(id: 12, name: "My name")
  /// ````
  ShowcaseBot call({
    String key,
    String name,
    String? avatar,
    String instructions,
    String approvalMode,
    String placement,
    bool memoryOn,
    Map<String, Object?>? models,
    Map<String, Object?>? defaultSelection,
    List<ShowcaseGrant> grants,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfShowcaseBot.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfShowcaseBot.copyWith.fieldName(...)`
class _$ShowcaseBotCWProxyImpl implements _$ShowcaseBotCWProxy {
  const _$ShowcaseBotCWProxyImpl(this._value);

  final ShowcaseBot _value;

  @override
  ShowcaseBot key(String key) => this(key: key);

  @override
  ShowcaseBot name(String name) => this(name: name);

  @override
  ShowcaseBot avatar(String? avatar) => this(avatar: avatar);

  @override
  ShowcaseBot instructions(String instructions) =>
      this(instructions: instructions);

  @override
  ShowcaseBot approvalMode(String approvalMode) =>
      this(approvalMode: approvalMode);

  @override
  ShowcaseBot placement(String placement) => this(placement: placement);

  @override
  ShowcaseBot memoryOn(bool memoryOn) => this(memoryOn: memoryOn);

  @override
  ShowcaseBot models(Map<String, Object?>? models) => this(models: models);

  @override
  ShowcaseBot defaultSelection(Map<String, Object?>? defaultSelection) =>
      this(defaultSelection: defaultSelection);

  @override
  ShowcaseBot grants(List<ShowcaseGrant> grants) => this(grants: grants);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ShowcaseBot(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ShowcaseBot(...).copyWith(id: 12, name: "My name")
  /// ````
  ShowcaseBot call({
    Object? key = const $CopyWithPlaceholder(),
    Object? name = const $CopyWithPlaceholder(),
    Object? avatar = const $CopyWithPlaceholder(),
    Object? instructions = const $CopyWithPlaceholder(),
    Object? approvalMode = const $CopyWithPlaceholder(),
    Object? placement = const $CopyWithPlaceholder(),
    Object? memoryOn = const $CopyWithPlaceholder(),
    Object? models = const $CopyWithPlaceholder(),
    Object? defaultSelection = const $CopyWithPlaceholder(),
    Object? grants = const $CopyWithPlaceholder(),
  }) {
    return ShowcaseBot(
      key: key == const $CopyWithPlaceholder()
          ? _value.key
          // ignore: cast_nullable_to_non_nullable
          : key as String,
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String,
      avatar: avatar == const $CopyWithPlaceholder()
          ? _value.avatar
          // ignore: cast_nullable_to_non_nullable
          : avatar as String?,
      instructions: instructions == const $CopyWithPlaceholder()
          ? _value.instructions
          // ignore: cast_nullable_to_non_nullable
          : instructions as String,
      approvalMode: approvalMode == const $CopyWithPlaceholder()
          ? _value.approvalMode
          // ignore: cast_nullable_to_non_nullable
          : approvalMode as String,
      placement: placement == const $CopyWithPlaceholder()
          ? _value.placement
          // ignore: cast_nullable_to_non_nullable
          : placement as String,
      memoryOn: memoryOn == const $CopyWithPlaceholder()
          ? _value.memoryOn
          // ignore: cast_nullable_to_non_nullable
          : memoryOn as bool,
      models: models == const $CopyWithPlaceholder()
          ? _value.models
          // ignore: cast_nullable_to_non_nullable
          : models as Map<String, Object?>?,
      defaultSelection: defaultSelection == const $CopyWithPlaceholder()
          ? _value.defaultSelection
          // ignore: cast_nullable_to_non_nullable
          : defaultSelection as Map<String, Object?>?,
      grants: grants == const $CopyWithPlaceholder()
          ? _value.grants
          // ignore: cast_nullable_to_non_nullable
          : grants as List<ShowcaseGrant>,
    );
  }
}

extension $ShowcaseBotCopyWith on ShowcaseBot {
  /// Returns a callable class that can be used as follows: `instanceOfShowcaseBot.copyWith(...)` or like so:`instanceOfShowcaseBot.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ShowcaseBotCWProxy get copyWith => _$ShowcaseBotCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ShowcaseBot _$ShowcaseBotFromJson(Map<String, dynamic> json) => $checkedCreate(
  'ShowcaseBot',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'key',
        'name',
        'instructions',
        'approval_mode',
        'placement',
        'memory_on',
        'grants',
      ],
    );
    final val = ShowcaseBot(
      key: $checkedConvert('key', (v) => v as String),
      name: $checkedConvert('name', (v) => v as String),
      avatar: $checkedConvert('avatar', (v) => v as String?),
      instructions: $checkedConvert('instructions', (v) => v as String),
      approvalMode: $checkedConvert('approval_mode', (v) => v as String),
      placement: $checkedConvert('placement', (v) => v as String),
      memoryOn: $checkedConvert('memory_on', (v) => v as bool),
      models: $checkedConvert('models', (v) => v as Map<String, dynamic>?),
      defaultSelection: $checkedConvert(
        'default_selection',
        (v) => v as Map<String, dynamic>?,
      ),
      grants: $checkedConvert(
        'grants',
        (v) => (v as List<dynamic>)
            .map((e) => ShowcaseGrant.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'approvalMode': 'approval_mode',
    'memoryOn': 'memory_on',
    'defaultSelection': 'default_selection',
  },
);

Map<String, dynamic> _$ShowcaseBotToJson(ShowcaseBot instance) =>
    <String, dynamic>{
      'key': instance.key,
      'name': instance.name,
      'avatar': ?instance.avatar,
      'instructions': instance.instructions,
      'approval_mode': instance.approvalMode,
      'placement': instance.placement,
      'memory_on': instance.memoryOn,
      'models': ?instance.models,
      'default_selection': ?instance.defaultSelection,
      'grants': instance.grants.map((e) => e.toJson()).toList(),
    };
