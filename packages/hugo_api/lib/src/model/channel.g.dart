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

  Channel conversationId(String? conversationId);

  Channel members(List<ChannelMember>? members);

  Channel queued(bool? queued);

  Channel commandCseq(int? commandCseq);

  Channel messageId(String? messageId);

  Channel runId(String? runId);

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
    String? conversationId,
    List<ChannelMember>? members,
    bool? queued,
    int? commandCseq,
    String? messageId,
    String? runId,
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
  Channel conversationId(String? conversationId) =>
      this(conversationId: conversationId);

  @override
  Channel members(List<ChannelMember>? members) => this(members: members);

  @override
  Channel queued(bool? queued) => this(queued: queued);

  @override
  Channel commandCseq(int? commandCseq) => this(commandCseq: commandCseq);

  @override
  Channel messageId(String? messageId) => this(messageId: messageId);

  @override
  Channel runId(String? runId) => this(runId: runId);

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
    Object? conversationId = const $CopyWithPlaceholder(),
    Object? members = const $CopyWithPlaceholder(),
    Object? queued = const $CopyWithPlaceholder(),
    Object? commandCseq = const $CopyWithPlaceholder(),
    Object? messageId = const $CopyWithPlaceholder(),
    Object? runId = const $CopyWithPlaceholder(),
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
      conversationId: conversationId == const $CopyWithPlaceholder()
          ? _value.conversationId
          // ignore: cast_nullable_to_non_nullable
          : conversationId as String?,
      members: members == const $CopyWithPlaceholder()
          ? _value.members
          // ignore: cast_nullable_to_non_nullable
          : members as List<ChannelMember>?,
      queued: queued == const $CopyWithPlaceholder()
          ? _value.queued
          // ignore: cast_nullable_to_non_nullable
          : queued as bool?,
      commandCseq: commandCseq == const $CopyWithPlaceholder()
          ? _value.commandCseq
          // ignore: cast_nullable_to_non_nullable
          : commandCseq as int?,
      messageId: messageId == const $CopyWithPlaceholder()
          ? _value.messageId
          // ignore: cast_nullable_to_non_nullable
          : messageId as String?,
      runId: runId == const $CopyWithPlaceholder()
          ? _value.runId
          // ignore: cast_nullable_to_non_nullable
          : runId as String?,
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

Channel _$ChannelFromJson(Map<String, dynamic> json) => $checkedCreate(
  'Channel',
  json,
  ($checkedConvert) {
    final val = Channel(
      id: $checkedConvert('id', (v) => v as String?),
      name: $checkedConvert('name', (v) => v as String?),
      instructions: $checkedConvert('instructions', (v) => v as String?),
      leadBotId: $checkedConvert('lead_bot_id', (v) => v as String?),
      routing: $checkedConvert('routing', (v) => v as String?),
      version: $checkedConvert('version', (v) => (v as num?)?.toInt()),
      conversationId: $checkedConvert('conversation_id', (v) => v as String?),
      members: $checkedConvert(
        'members',
        (v) => (v as List<dynamic>?)
            ?.map((e) => ChannelMember.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      queued: $checkedConvert('queued', (v) => v as bool?),
      commandCseq: $checkedConvert('command_cseq', (v) => (v as num?)?.toInt()),
      messageId: $checkedConvert('message_id', (v) => v as String?),
      runId: $checkedConvert('run_id', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'leadBotId': 'lead_bot_id',
    'conversationId': 'conversation_id',
    'commandCseq': 'command_cseq',
    'messageId': 'message_id',
    'runId': 'run_id',
  },
);

Map<String, dynamic> _$ChannelToJson(Channel instance) => <String, dynamic>{
  'id': ?instance.id,
  'name': ?instance.name,
  'instructions': ?instance.instructions,
  'lead_bot_id': ?instance.leadBotId,
  'routing': ?instance.routing,
  'version': ?instance.version,
  'conversation_id': ?instance.conversationId,
  'members': ?instance.members?.map((e) => e.toJson()).toList(),
  'queued': ?instance.queued,
  'command_cseq': ?instance.commandCseq,
  'message_id': ?instance.messageId,
  'run_id': ?instance.runId,
};
