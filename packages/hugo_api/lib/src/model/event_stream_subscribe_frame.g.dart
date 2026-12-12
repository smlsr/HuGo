// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'event_stream_subscribe_frame.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$EventStreamSubscribeFrameCWProxy {
  EventStreamSubscribeFrame type(EventStreamSubscribeFrameTypeEnum type);

  EventStreamSubscribeFrame accountId(String? accountId);

  EventStreamSubscribeFrame botId(String? botId);

  EventStreamSubscribeFrame conversationId(String? conversationId);

  EventStreamSubscribeFrame since(int? since);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `EventStreamSubscribeFrame(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// EventStreamSubscribeFrame(...).copyWith(id: 12, name: "My name")
  /// ````
  EventStreamSubscribeFrame call({
    EventStreamSubscribeFrameTypeEnum type,
    String? accountId,
    String? botId,
    String? conversationId,
    int? since,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfEventStreamSubscribeFrame.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfEventStreamSubscribeFrame.copyWith.fieldName(...)`
class _$EventStreamSubscribeFrameCWProxyImpl
    implements _$EventStreamSubscribeFrameCWProxy {
  const _$EventStreamSubscribeFrameCWProxyImpl(this._value);

  final EventStreamSubscribeFrame _value;

  @override
  EventStreamSubscribeFrame type(EventStreamSubscribeFrameTypeEnum type) =>
      this(type: type);

  @override
  EventStreamSubscribeFrame accountId(String? accountId) =>
      this(accountId: accountId);

  @override
  EventStreamSubscribeFrame botId(String? botId) => this(botId: botId);

  @override
  EventStreamSubscribeFrame conversationId(String? conversationId) =>
      this(conversationId: conversationId);

  @override
  EventStreamSubscribeFrame since(int? since) => this(since: since);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `EventStreamSubscribeFrame(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// EventStreamSubscribeFrame(...).copyWith(id: 12, name: "My name")
  /// ````
  EventStreamSubscribeFrame call({
    Object? type = const $CopyWithPlaceholder(),
    Object? accountId = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? conversationId = const $CopyWithPlaceholder(),
    Object? since = const $CopyWithPlaceholder(),
  }) {
    return EventStreamSubscribeFrame(
      type: type == const $CopyWithPlaceholder()
          ? _value.type
          // ignore: cast_nullable_to_non_nullable
          : type as EventStreamSubscribeFrameTypeEnum,
      accountId: accountId == const $CopyWithPlaceholder()
          ? _value.accountId
          // ignore: cast_nullable_to_non_nullable
          : accountId as String?,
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
    );
  }
}

extension $EventStreamSubscribeFrameCopyWith on EventStreamSubscribeFrame {
  /// Returns a callable class that can be used as follows: `instanceOfEventStreamSubscribeFrame.copyWith(...)` or like so:`instanceOfEventStreamSubscribeFrame.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$EventStreamSubscribeFrameCWProxy get copyWith =>
      _$EventStreamSubscribeFrameCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

EventStreamSubscribeFrame _$EventStreamSubscribeFrameFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'EventStreamSubscribeFrame',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['type']);
    final val = EventStreamSubscribeFrame(
      type: $checkedConvert(
        'type',
        (v) => $enumDecode(_$EventStreamSubscribeFrameTypeEnumEnumMap, v),
      ),
      accountId: $checkedConvert('account_id', (v) => v as String?),
      botId: $checkedConvert('bot_id', (v) => v as String?),
      conversationId: $checkedConvert('conversation_id', (v) => v as String?),
      since: $checkedConvert('since', (v) => (v as num?)?.toInt()),
    );
    return val;
  },
  fieldKeyMap: const {
    'accountId': 'account_id',
    'botId': 'bot_id',
    'conversationId': 'conversation_id',
  },
);

Map<String, dynamic> _$EventStreamSubscribeFrameToJson(
  EventStreamSubscribeFrame instance,
) => <String, dynamic>{
  'type': _$EventStreamSubscribeFrameTypeEnumEnumMap[instance.type]!,
  'account_id': ?instance.accountId,
  'bot_id': ?instance.botId,
  'conversation_id': ?instance.conversationId,
  'since': ?instance.since,
};

const _$EventStreamSubscribeFrameTypeEnumEnumMap = {
  EventStreamSubscribeFrameTypeEnum.subscribe: 'subscribe',
};
