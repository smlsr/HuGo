// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'routine.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$RoutineCWProxy {
  Routine id(String? id);

  Routine botId(String? botId);

  Routine name(String? name);

  Routine instruction(String? instruction);

  Routine model(Object? model);

  Routine enabled(bool? enabled);

  Routine rememberItems(bool? rememberItems);

  Routine retry(String? retry);

  Routine version(int? version);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Routine(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Routine(...).copyWith(id: 12, name: "My name")
  /// ````
  Routine call({
    String? id,
    String? botId,
    String? name,
    String? instruction,
    Object? model,
    bool? enabled,
    bool? rememberItems,
    String? retry,
    int? version,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfRoutine.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfRoutine.copyWith.fieldName(...)`
class _$RoutineCWProxyImpl implements _$RoutineCWProxy {
  const _$RoutineCWProxyImpl(this._value);

  final Routine _value;

  @override
  Routine id(String? id) => this(id: id);

  @override
  Routine botId(String? botId) => this(botId: botId);

  @override
  Routine name(String? name) => this(name: name);

  @override
  Routine instruction(String? instruction) => this(instruction: instruction);

  @override
  Routine model(Object? model) => this(model: model);

  @override
  Routine enabled(bool? enabled) => this(enabled: enabled);

  @override
  Routine rememberItems(bool? rememberItems) =>
      this(rememberItems: rememberItems);

  @override
  Routine retry(String? retry) => this(retry: retry);

  @override
  Routine version(int? version) => this(version: version);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Routine(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Routine(...).copyWith(id: 12, name: "My name")
  /// ````
  Routine call({
    Object? id = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? name = const $CopyWithPlaceholder(),
    Object? instruction = const $CopyWithPlaceholder(),
    Object? model = const $CopyWithPlaceholder(),
    Object? enabled = const $CopyWithPlaceholder(),
    Object? rememberItems = const $CopyWithPlaceholder(),
    Object? retry = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
  }) {
    return Routine(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String?,
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String?,
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String?,
      instruction: instruction == const $CopyWithPlaceholder()
          ? _value.instruction
          // ignore: cast_nullable_to_non_nullable
          : instruction as String?,
      model: model == const $CopyWithPlaceholder()
          ? _value.model
          // ignore: cast_nullable_to_non_nullable
          : model as Object?,
      enabled: enabled == const $CopyWithPlaceholder()
          ? _value.enabled
          // ignore: cast_nullable_to_non_nullable
          : enabled as bool?,
      rememberItems: rememberItems == const $CopyWithPlaceholder()
          ? _value.rememberItems
          // ignore: cast_nullable_to_non_nullable
          : rememberItems as bool?,
      retry: retry == const $CopyWithPlaceholder()
          ? _value.retry
          // ignore: cast_nullable_to_non_nullable
          : retry as String?,
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as int?,
    );
  }
}

extension $RoutineCopyWith on Routine {
  /// Returns a callable class that can be used as follows: `instanceOfRoutine.copyWith(...)` or like so:`instanceOfRoutine.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$RoutineCWProxy get copyWith => _$RoutineCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

Routine _$RoutineFromJson(Map<String, dynamic> json) => $checkedCreate(
  'Routine',
  json,
  ($checkedConvert) {
    final val = Routine(
      id: $checkedConvert('id', (v) => v as String?),
      botId: $checkedConvert('bot_id', (v) => v as String?),
      name: $checkedConvert('name', (v) => v as String?),
      instruction: $checkedConvert('instruction', (v) => v as String?),
      model: $checkedConvert('model', (v) => v),
      enabled: $checkedConvert('enabled', (v) => v as bool?),
      rememberItems: $checkedConvert('remember_items', (v) => v as bool?),
      retry: $checkedConvert('retry', (v) => v as String?),
      version: $checkedConvert('version', (v) => (v as num?)?.toInt()),
    );
    return val;
  },
  fieldKeyMap: const {'botId': 'bot_id', 'rememberItems': 'remember_items'},
);

Map<String, dynamic> _$RoutineToJson(Routine instance) => <String, dynamic>{
  'id': ?instance.id,
  'bot_id': ?instance.botId,
  'name': ?instance.name,
  'instruction': ?instance.instruction,
  'model': ?instance.model,
  'enabled': ?instance.enabled,
  'remember_items': ?instance.rememberItems,
  'retry': ?instance.retry,
  'version': ?instance.version,
};
