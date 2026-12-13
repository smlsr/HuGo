// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'event_stream_unsubscribe_frame.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$EventStreamUnsubscribeFrameCWProxy {
  EventStreamUnsubscribeFrame type(EventStreamUnsubscribeFrameTypeEnum type);

  EventStreamUnsubscribeFrame accountId(String? accountId);

  EventStreamUnsubscribeFrame botId(String? botId);

  EventStreamUnsubscribeFrame conversationId(String? conversationId);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `EventStreamUnsubscribeFrame(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// EventStreamUnsubscribeFrame(...).copyWith(id: 12, name: "My name")
  /// ````
  EventStreamUnsubscribeFrame call({
    EventStreamUnsubscribeFrameTypeEnum type,
    String? accountId,
    String? botId,
    String? conversationId,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfEventStreamUnsubscribeFrame.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfEventStreamUnsubscribeFrame.copyWith.fieldName(...)`
class _$EventStreamUnsubscribeFrameCWProxyImpl
    implements _$EventStreamUnsubscribeFrameCWProxy {
  const _$EventStreamUnsubscribeFrameCWProxyImpl(this._value);

  final EventStreamUnsubscribeFrame _value;

  @override
  EventStreamUnsubscribeFrame type(EventStreamUnsubscribeFrameTypeEnum type) =>
      this(type: type);

  @override
  EventStreamUnsubscribeFrame accountId(String? accountId) =>
      this(accountId: accountId);

  @override
  EventStreamUnsubscribeFrame botId(String? botId) => this(botId: botId);

  @override
  EventStreamUnsubscribeFrame conversationId(String? conversationId) =>
      this(conversationId: conversationId);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `EventStreamUnsubscribeFrame(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// EventStreamUnsubscribeFrame(...).copyWith(id: 12, name: "My name")
  /// ````
  EventStreamUnsubscribeFrame call({
    Object? type = const $CopyWithPlaceholder(),
    Object? accountId = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? conversationId = const $CopyWithPlaceholder(),
  }) {
    return EventStreamUnsubscribeFrame(
      type: type == const $CopyWithPlaceholder()
          ? _value.type
          // ignore: cast_nullable_to_non_nullable
          : type as EventStreamUnsubscribeFrameTypeEnum,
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
    );
  }
}

extension $EventStreamUnsubscribeFrameCopyWith on EventStreamUnsubscribeFrame {
  /// Returns a callable class that can be used as follows: `instanceOfEventStreamUnsubscribeFrame.copyWith(...)` or like so:`instanceOfEventStreamUnsubscribeFrame.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$EventStreamUnsubscribeFrameCWProxy get copyWith =>
      _$EventStreamUnsubscribeFrameCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

EventStreamUnsubscribeFrame _$EventStreamUnsubscribeFrameFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'EventStreamUnsubscribeFrame',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['type']);
    final val = EventStreamUnsubscribeFrame(
      type: $checkedConvert(
        'type',
        (v) => $enumDecode(_$EventStreamUnsubscribeFrameTypeEnumEnumMap, v),
      ),
      accountId: $checkedConvert('account_id', (v) => v as String?),
      botId: $checkedConvert('bot_id', (v) => v as String?),
      conversationId: $checkedConvert('conversation_id', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'accountId': 'account_id',
    'botId': 'bot_id',
    'conversationId': 'conversation_id',
  },
);

Map<String, dynamic> _$EventStreamUnsubscribeFrameToJson(
  EventStreamUnsubscribeFrame instance,
) => <String, dynamic>{
  'type': _$EventStreamUnsubscribeFrameTypeEnumEnumMap[instance.type]!,
  'account_id': ?instance.accountId,
  'bot_id': ?instance.botId,
  'conversation_id': ?instance.conversationId,
};

const _$EventStreamUnsubscribeFrameTypeEnumEnumMap = {
  EventStreamUnsubscribeFrameTypeEnum.unsubscribe: 'unsubscribe',
};
