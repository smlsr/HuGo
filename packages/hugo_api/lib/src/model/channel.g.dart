// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'channel.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ChannelCWProxy {
  Channel id(String? id);

  Channel name(String? name);

  Channel instructions(String? instructions);

  Channel leadBotId(String? leadBotId);

  Channel routing(String? routing);

  Channel version(int? version);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Channel(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Channel(...).copyWith(id: 12, name: "My name")
  /// ````
  Channel call({
    String? id,
    String? name,
    String? instructions,
    String? leadBotId,
    String? routing,
    int? version,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfChannel.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfChannel.copyWith.fieldName(...)`
class _$ChannelCWProxyImpl implements _$ChannelCWProxy {
  const _$ChannelCWProxyImpl(this._value);

  final Channel _value;

  @override
  Channel id(String? id) => this(id: id);

  @override
  Channel name(String? name) => this(name: name);

  @override
  Channel instructions(String? instructions) =>
      this(instructions: instructions);

  @override
  Channel leadBotId(String? leadBotId) => this(leadBotId: leadBotId);

  @override
  Channel routing(String? routing) => this(routing: routing);

  @override
  Channel version(int? version) => this(version: version);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Channel(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Channel(...).copyWith(id: 12, name: "My name")
  /// ````
  Channel call({
    Object? id = const $CopyWithPlaceholder(),
    Object? name = const $CopyWithPlaceholder(),
    Object? instructions = const $CopyWithPlaceholder(),
    Object? leadBotId = const $CopyWithPlaceholder(),
    Object? routing = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
  }) {
    return Channel(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String?,
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String?,
      instructions: instructions == const $CopyWithPlaceholder()
          ? _value.instructions
          // ignore: cast_nullable_to_non_nullable
          : instructions as String?,
      leadBotId: leadBotId == const $CopyWithPlaceholder()
          ? _value.leadBotId
          // ignore: cast_nullable_to_non_nullable
          : leadBotId as String?,
      routing: routing == const $CopyWithPlaceholder()
          ? _value.routing
          // ignore: cast_nullable_to_non_nullable
          : routing as String?,
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as int?,
    );
  }
}

extension $ChannelCopyWith on Channel {
  /// Returns a callable class that can be used as follows: `instanceOfChannel.copyWith(...)` or like so:`instanceOfChannel.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ChannelCWProxy get copyWith => _$ChannelCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

Channel _$ChannelFromJson(Map<String, dynamic> json) =>
    $checkedCreate('Channel', json, ($checkedConvert) {
      final val = Channel(
        id: $checkedConvert('id', (v) => v as String?),
        name: $checkedConvert('name', (v) => v as String?),
        instructions: $checkedConvert('instructions', (v) => v as String?),
        leadBotId: $checkedConvert('lead_bot_id', (v) => v as String?),
        routing: $checkedConvert('routing', (v) => v as String?),
        version: $checkedConvert('version', (v) => (v as num?)?.toInt()),
      );
      return val;
    }, fieldKeyMap: const {'leadBotId': 'lead_bot_id'});

Map<String, dynamic> _$ChannelToJson(Channel instance) => <String, dynamic>{
  'id': ?instance.id,
  'name': ?instance.name,
  'instructions': ?instance.instructions,
  'lead_bot_id': ?instance.leadBotId,
  'routing': ?instance.routing,
  'version': ?instance.version,
};
