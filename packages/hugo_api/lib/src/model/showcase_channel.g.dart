// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'showcase_channel.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ShowcaseChannelCWProxy {
  ShowcaseChannel name(String name);

  ShowcaseChannel instructions(String instructions);

  ShowcaseChannel routing(String routing);

  ShowcaseChannel leadBot(String? leadBot);

  ShowcaseChannel members(List<String> members);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ShowcaseChannel(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ShowcaseChannel(...).copyWith(id: 12, name: "My name")
  /// ````
  ShowcaseChannel call({
    String name,
    String instructions,
    String routing,
    String? leadBot,
    List<String> members,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfShowcaseChannel.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfShowcaseChannel.copyWith.fieldName(...)`
class _$ShowcaseChannelCWProxyImpl implements _$ShowcaseChannelCWProxy {
  const _$ShowcaseChannelCWProxyImpl(this._value);

  final ShowcaseChannel _value;

  @override
  ShowcaseChannel name(String name) => this(name: name);

  @override
  ShowcaseChannel instructions(String instructions) =>
      this(instructions: instructions);

  @override
  ShowcaseChannel routing(String routing) => this(routing: routing);

  @override
  ShowcaseChannel leadBot(String? leadBot) => this(leadBot: leadBot);

  @override
  ShowcaseChannel members(List<String> members) => this(members: members);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ShowcaseChannel(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ShowcaseChannel(...).copyWith(id: 12, name: "My name")
  /// ````
  ShowcaseChannel call({
    Object? name = const $CopyWithPlaceholder(),
    Object? instructions = const $CopyWithPlaceholder(),
    Object? routing = const $CopyWithPlaceholder(),
    Object? leadBot = const $CopyWithPlaceholder(),
    Object? members = const $CopyWithPlaceholder(),
  }) {
    return ShowcaseChannel(
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String,
      instructions: instructions == const $CopyWithPlaceholder()
          ? _value.instructions
          // ignore: cast_nullable_to_non_nullable
          : instructions as String,
      routing: routing == const $CopyWithPlaceholder()
          ? _value.routing
          // ignore: cast_nullable_to_non_nullable
          : routing as String,
      leadBot: leadBot == const $CopyWithPlaceholder()
          ? _value.leadBot
          // ignore: cast_nullable_to_non_nullable
          : leadBot as String?,
      members: members == const $CopyWithPlaceholder()
          ? _value.members
          // ignore: cast_nullable_to_non_nullable
          : members as List<String>,
    );
  }
}

extension $ShowcaseChannelCopyWith on ShowcaseChannel {
  /// Returns a callable class that can be used as follows: `instanceOfShowcaseChannel.copyWith(...)` or like so:`instanceOfShowcaseChannel.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ShowcaseChannelCWProxy get copyWith => _$ShowcaseChannelCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ShowcaseChannel _$ShowcaseChannelFromJson(Map<String, dynamic> json) =>
    $checkedCreate('ShowcaseChannel', json, ($checkedConvert) {
      $checkKeys(
        json,
        requiredKeys: const ['name', 'instructions', 'routing', 'members'],
      );
      final val = ShowcaseChannel(
        name: $checkedConvert('name', (v) => v as String),
        instructions: $checkedConvert('instructions', (v) => v as String),
        routing: $checkedConvert('routing', (v) => v as String),
        leadBot: $checkedConvert('lead_bot', (v) => v as String?),
        members: $checkedConvert(
          'members',
          (v) => (v as List<dynamic>).map((e) => e as String).toList(),
        ),
      );
      return val;
    }, fieldKeyMap: const {'leadBot': 'lead_bot'});

Map<String, dynamic> _$ShowcaseChannelToJson(ShowcaseChannel instance) =>
    <String, dynamic>{
      'name': instance.name,
      'instructions': instance.instructions,
      'routing': instance.routing,
      'lead_bot': ?instance.leadBot,
      'members': instance.members,
    };
