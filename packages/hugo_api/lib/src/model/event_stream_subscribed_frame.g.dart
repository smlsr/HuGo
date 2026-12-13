// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'event_stream_subscribed_frame.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$EventStreamSubscribedFrameCWProxy {
  EventStreamSubscribedFrame type(EventStreamSubscribedFrameTypeEnum type);

  EventStreamSubscribedFrame streamKey(String streamKey);

  EventStreamSubscribedFrame botId(String? botId);

  EventStreamSubscribedFrame conversationId(String? conversationId);

  EventStreamSubscribedFrame since(int? since);

  EventStreamSubscribedFrame cursor(int cursor);

  EventStreamSubscribedFrame replayed(int? replayed);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `EventStreamSubscribedFrame(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// EventStreamSubscribedFrame(...).copyWith(id: 12, name: "My name")
  /// ````
  EventStreamSubscribedFrame call({
    EventStreamSubscribedFrameTypeEnum type,
    String streamKey,
    String? botId,
    String? conversationId,
    int? since,
    int cursor,
    int? replayed,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfEventStreamSubscribedFrame.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfEventStreamSubscribedFrame.copyWith.fieldName(...)`
class _$EventStreamSubscribedFrameCWProxyImpl
    implements _$EventStreamSubscribedFrameCWProxy {
  const _$EventStreamSubscribedFrameCWProxyImpl(this._value);

  final EventStreamSubscribedFrame _value;

  @override
  EventStreamSubscribedFrame type(EventStreamSubscribedFrameTypeEnum type) =>
      this(type: type);

  @override
  EventStreamSubscribedFrame streamKey(String streamKey) =>
      this(streamKey: streamKey);

  @override
  EventStreamSubscribedFrame botId(String? botId) => this(botId: botId);

  @override
  EventStreamSubscribedFrame conversationId(String? conversationId) =>
      this(conversationId: conversationId);

  @override
  EventStreamSubscribedFrame since(int? since) => this(since: since);

  @override
  EventStreamSubscribedFrame cursor(int cursor) => this(cursor: cursor);

  @override
  EventStreamSubscribedFrame replayed(int? replayed) =>
      this(replayed: replayed);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `EventStreamSubscribedFrame(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// EventStreamSubscribedFrame(...).copyWith(id: 12, name: "My name")
  /// ````
  EventStreamSubscribedFrame call({
    Object? type = const $CopyWithPlaceholder(),
    Object? streamKey = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? conversationId = const $CopyWithPlaceholder(),
    Object? since = const $CopyWithPlaceholder(),
    Object? cursor = const $CopyWithPlaceholder(),
    Object? replayed = const $CopyWithPlaceholder(),
  }) {
    return EventStreamSubscribedFrame(
      type: type == const $CopyWithPlaceholder()
          ? _value.type
          // ignore: cast_nullable_to_non_nullable
          : type as EventStreamSubscribedFrameTypeEnum,
      streamKey: streamKey == const $CopyWithPlaceholder()
          ? _value.streamKey
          // ignore: cast_nullable_to_non_nullable
          : streamKey as String,
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String?,
      conversationId: conversationId == const $CopyWithPlaceholder()
          ? _value.conversationId
          // ignore: cast_nullable_to_non_nullable
          : conversationId as String?,
      since: since == const $CopyWithPlaceholder()
          ? _value.since
          // ignore: cast_nullable_to_non_nullable
          : since as int?,
      cursor: cursor == const $CopyWithPlaceholder()
          ? _value.cursor
          // ignore: cast_nullable_to_non_nullable
          : cursor as int,
      replayed: replayed == const $CopyWithPlaceholder()
          ? _value.replayed
          // ignore: cast_nullable_to_non_nullable
          : replayed as int?,
    );
  }
}

extension $EventStreamSubscribedFrameCopyWith on EventStreamSubscribedFrame {
  /// Returns a callable class that can be used as follows: `instanceOfEventStreamSubscribedFrame.copyWith(...)` or like so:`instanceOfEventStreamSubscribedFrame.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$EventStreamSubscribedFrameCWProxy get copyWith =>
      _$EventStreamSubscribedFrameCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

EventStreamSubscribedFrame _$EventStreamSubscribedFrameFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'EventStreamSubscribedFrame',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['type', 'stream_key', 'cursor']);
    final val = EventStreamSubscribedFrame(
      type: $checkedConvert(
        'type',
        (v) => $enumDecode(_$EventStreamSubscribedFrameTypeEnumEnumMap, v),
      ),
      streamKey: $checkedConvert('stream_key', (v) => v as String),
      botId: $checkedConvert('bot_id', (v) => v as String?),
      conversationId: $checkedConvert('conversation_id', (v) => v as String?),
      since: $checkedConvert('since', (v) => (v as num?)?.toInt()),
      cursor: $checkedConvert('cursor', (v) => (v as num).toInt()),
      replayed: $checkedConvert('replayed', (v) => (v as num?)?.toInt()),
    );
    return val;
  },
  fieldKeyMap: const {
    'streamKey': 'stream_key',
    'botId': 'bot_id',
    'conversationId': 'conversation_id',
  },
);

Map<String, dynamic> _$EventStreamSubscribedFrameToJson(
  EventStreamSubscribedFrame instance,
) => <String, dynamic>{
  'type': _$EventStreamSubscribedFrameTypeEnumEnumMap[instance.type]!,
  'stream_key': instance.streamKey,
  'bot_id': ?instance.botId,
  'conversation_id': ?instance.conversationId,
  'since': ?instance.since,
  'cursor': instance.cursor,
  'replayed': ?instance.replayed,
};

const _$EventStreamSubscribedFrameTypeEnumEnumMap = {
  EventStreamSubscribedFrameTypeEnum.subscribed: 'subscribed',
};
