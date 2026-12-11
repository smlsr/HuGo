// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'bot.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BotCWProxy {
  Bot id(String? id);

  Bot name(String? name);

  Bot avatar(String? avatar);

  Bot instructions(String? instructions);

  Bot models(Object? models);

  Bot computerId(String? computerId);

  Bot placement(String? placement);

  Bot approvalMode(String? approvalMode);

  Bot memoryOn(bool? memoryOn);

  Bot version(int? version);

  Bot deletedAt(DateTime? deletedAt);

  Bot createdAt(DateTime? createdAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Bot(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Bot(...).copyWith(id: 12, name: "My name")
  /// ````
  Bot call({
    String? id,
    String? name,
    String? avatar,
    String? instructions,
    Object? models,
    String? computerId,
    String? placement,
    String? approvalMode,
    bool? memoryOn,
    int? version,
    DateTime? deletedAt,
    DateTime? createdAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBot.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBot.copyWith.fieldName(...)`
class _$BotCWProxyImpl implements _$BotCWProxy {
  const _$BotCWProxyImpl(this._value);

  final Bot _value;

  @override
  Bot id(String? id) => this(id: id);

  @override
  Bot name(String? name) => this(name: name);

  @override
  Bot avatar(String? avatar) => this(avatar: avatar);

  @override
  Bot instructions(String? instructions) => this(instructions: instructions);

  @override
  Bot models(Object? models) => this(models: models);

  @override
  Bot computerId(String? computerId) => this(computerId: computerId);

  @override
  Bot placement(String? placement) => this(placement: placement);

  @override
  Bot approvalMode(String? approvalMode) => this(approvalMode: approvalMode);

  @override
  Bot memoryOn(bool? memoryOn) => this(memoryOn: memoryOn);

  @override
  Bot version(int? version) => this(version: version);

  @override
  Bot deletedAt(DateTime? deletedAt) => this(deletedAt: deletedAt);

  @override
  Bot createdAt(DateTime? createdAt) => this(createdAt: createdAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Bot(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Bot(...).copyWith(id: 12, name: "My name")
  /// ````
  Bot call({
    Object? id = const $CopyWithPlaceholder(),
    Object? name = const $CopyWithPlaceholder(),
    Object? avatar = const $CopyWithPlaceholder(),
    Object? instructions = const $CopyWithPlaceholder(),
    Object? models = const $CopyWithPlaceholder(),
    Object? computerId = const $CopyWithPlaceholder(),
    Object? placement = const $CopyWithPlaceholder(),
    Object? approvalMode = const $CopyWithPlaceholder(),
    Object? memoryOn = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
    Object? deletedAt = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
  }) {
    return Bot(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String?,
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String?,
      avatar: avatar == const $CopyWithPlaceholder()
          ? _value.avatar
          // ignore: cast_nullable_to_non_nullable
          : avatar as String?,
      instructions: instructions == const $CopyWithPlaceholder()
          ? _value.instructions
          // ignore: cast_nullable_to_non_nullable
          : instructions as String?,
      models: models == const $CopyWithPlaceholder()
          ? _value.models
          // ignore: cast_nullable_to_non_nullable
          : models as Object?,
      computerId: computerId == const $CopyWithPlaceholder()
          ? _value.computerId
          // ignore: cast_nullable_to_non_nullable
          : computerId as String?,
      placement: placement == const $CopyWithPlaceholder()
          ? _value.placement
          // ignore: cast_nullable_to_non_nullable
          : placement as String?,
      approvalMode: approvalMode == const $CopyWithPlaceholder()
          ? _value.approvalMode
          // ignore: cast_nullable_to_non_nullable
          : approvalMode as String?,
      memoryOn: memoryOn == const $CopyWithPlaceholder()
          ? _value.memoryOn
          // ignore: cast_nullable_to_non_nullable
          : memoryOn as bool?,
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as int?,
      deletedAt: deletedAt == const $CopyWithPlaceholder()
          ? _value.deletedAt
          // ignore: cast_nullable_to_non_nullable
          : deletedAt as DateTime?,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime?,
    );
  }
}

extension $BotCopyWith on Bot {
  /// Returns a callable class that can be used as follows: `instanceOfBot.copyWith(...)` or like so:`instanceOfBot.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BotCWProxy get copyWith => _$BotCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

Bot _$BotFromJson(Map<String, dynamic> json) => $checkedCreate(
  'Bot',
  json,
  ($checkedConvert) {
    final val = Bot(
      id: $checkedConvert('id', (v) => v as String?),
      name: $checkedConvert('name', (v) => v as String?),
      avatar: $checkedConvert('avatar', (v) => v as String?),
      instructions: $checkedConvert('instructions', (v) => v as String?),
      models: $checkedConvert('models', (v) => v),
      computerId: $checkedConvert('computer_id', (v) => v as String?),
      placement: $checkedConvert('placement', (v) => v as String?),
      approvalMode: $checkedConvert('approval_mode', (v) => v as String?),
      memoryOn: $checkedConvert('memory_on', (v) => v as bool?),
      version: $checkedConvert('version', (v) => (v as num?)?.toInt()),
      deletedAt: $checkedConvert(
        'deleted_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      createdAt: $checkedConvert(
        'created_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'computerId': 'computer_id',
    'approvalMode': 'approval_mode',
    'memoryOn': 'memory_on',
    'deletedAt': 'deleted_at',
    'createdAt': 'created_at',
  },
);

Map<String, dynamic> _$BotToJson(Bot instance) => <String, dynamic>{
  'id': ?instance.id,
  'name': ?instance.name,
  'avatar': ?instance.avatar,
  'instructions': ?instance.instructions,
  'models': ?instance.models,
  'computer_id': ?instance.computerId,
  'placement': ?instance.placement,
  'approval_mode': ?instance.approvalMode,
  'memory_on': ?instance.memoryOn,
  'version': ?instance.version,
  'deleted_at': ?instance.deletedAt?.toIso8601String(),
  'created_at': ?instance.createdAt?.toIso8601String(),
};
