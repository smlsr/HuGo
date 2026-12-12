// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'bot_grant.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BotGrantCWProxy {
  BotGrant id(String? id);

  BotGrant botId(String? botId);

  BotGrant kind(String kind);

  BotGrant ref(String ref);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BotGrant(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BotGrant(...).copyWith(id: 12, name: "My name")
  /// ````
  BotGrant call({String? id, String? botId, String kind, String ref});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBotGrant.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBotGrant.copyWith.fieldName(...)`
class _$BotGrantCWProxyImpl implements _$BotGrantCWProxy {
  const _$BotGrantCWProxyImpl(this._value);

  final BotGrant _value;

  @override
  BotGrant id(String? id) => this(id: id);

  @override
  BotGrant botId(String? botId) => this(botId: botId);

  @override
  BotGrant kind(String kind) => this(kind: kind);

  @override
  BotGrant ref(String ref) => this(ref: ref);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BotGrant(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BotGrant(...).copyWith(id: 12, name: "My name")
  /// ````
  BotGrant call({
    Object? id = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? kind = const $CopyWithPlaceholder(),
    Object? ref = const $CopyWithPlaceholder(),
  }) {
    return BotGrant(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String?,
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String?,
      kind: kind == const $CopyWithPlaceholder()
          ? _value.kind
          // ignore: cast_nullable_to_non_nullable
          : kind as String,
      ref: ref == const $CopyWithPlaceholder()
          ? _value.ref
          // ignore: cast_nullable_to_non_nullable
          : ref as String,
    );
  }
}

extension $BotGrantCopyWith on BotGrant {
  /// Returns a callable class that can be used as follows: `instanceOfBotGrant.copyWith(...)` or like so:`instanceOfBotGrant.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BotGrantCWProxy get copyWith => _$BotGrantCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

BotGrant _$BotGrantFromJson(Map<String, dynamic> json) =>
    $checkedCreate('BotGrant', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['kind', 'ref']);
      final val = BotGrant(
        id: $checkedConvert('id', (v) => v as String?),
        botId: $checkedConvert('bot_id', (v) => v as String?),
        kind: $checkedConvert('kind', (v) => v as String),
        ref: $checkedConvert('ref', (v) => v as String),
      );
      return val;
    }, fieldKeyMap: const {'botId': 'bot_id'});

Map<String, dynamic> _$BotGrantToJson(BotGrant instance) => <String, dynamic>{
  'id': ?instance.id,
  'bot_id': ?instance.botId,
  'kind': instance.kind,
  'ref': instance.ref,
};
