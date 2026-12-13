// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'event.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$EventCWProxy {
  Event type(String? type);

  Event accountId(String? accountId);

  Event deviceId(String? deviceId);

  Event seq(int? seq);

  Event fence(int? fence);

  Event at(DateTime? at);

  Event botId(String? botId);

  Event conversationId(String? conversationId);

  Event runId(String? runId);

  Event data(Map<String, Object?>? data);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Event(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Event(...).copyWith(id: 12, name: "My name")
  /// ````
  Event call({
    String? type,
    String? accountId,
    String? deviceId,
    int? seq,
    int? fence,
    DateTime? at,
    String? botId,
    String? conversationId,
    String? runId,
    Map<String, Object?>? data,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfEvent.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfEvent.copyWith.fieldName(...)`
class _$EventCWProxyImpl implements _$EventCWProxy {
  const _$EventCWProxyImpl(this._value);

  final Event _value;

  @override
  Event type(String? type) => this(type: type);

  @override
  Event accountId(String? accountId) => this(accountId: accountId);

  @override
  Event deviceId(String? deviceId) => this(deviceId: deviceId);

  @override
  Event seq(int? seq) => this(seq: seq);

  @override
  Event fence(int? fence) => this(fence: fence);

  @override
  Event at(DateTime? at) => this(at: at);

  @override
  Event botId(String? botId) => this(botId: botId);

  @override
  Event conversationId(String? conversationId) =>
      this(conversationId: conversationId);

  @override
  Event runId(String? runId) => this(runId: runId);

  @override
  Event data(Map<String, Object?>? data) => this(data: data);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Event(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Event(...).copyWith(id: 12, name: "My name")
  /// ````
  Event call({
    Object? type = const $CopyWithPlaceholder(),
    Object? accountId = const $CopyWithPlaceholder(),
    Object? deviceId = const $CopyWithPlaceholder(),
    Object? seq = const $CopyWithPlaceholder(),
    Object? fence = const $CopyWithPlaceholder(),
    Object? at = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? conversationId = const $CopyWithPlaceholder(),
    Object? runId = const $CopyWithPlaceholder(),
    Object? data = const $CopyWithPlaceholder(),
  }) {
    return Event(
      type: type == const $CopyWithPlaceholder()
          ? _value.type
          // ignore: cast_nullable_to_non_nullable
          : type as String?,
      accountId: accountId == const $CopyWithPlaceholder()
          ? _value.accountId
          // ignore: cast_nullable_to_non_nullable
          : accountId as String?,
      deviceId: deviceId == const $CopyWithPlaceholder()
          ? _value.deviceId
          // ignore: cast_nullable_to_non_nullable
          : deviceId as String?,
      seq: seq == const $CopyWithPlaceholder()
          ? _value.seq
          // ignore: cast_nullable_to_non_nullable
          : seq as int?,
      fence: fence == const $CopyWithPlaceholder()
          ? _value.fence
          // ignore: cast_nullable_to_non_nullable
          : fence as int?,
      at: at == const $CopyWithPlaceholder()
          ? _value.at
          // ignore: cast_nullable_to_non_nullable
          : at as DateTime?,
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String?,
      conversationId: conversationId == const $CopyWithPlaceholder()
          ? _value.conversationId
          // ignore: cast_nullable_to_non_nullable
          : conversationId as String?,
      runId: runId == const $CopyWithPlaceholder()
          ? _value.runId
          // ignore: cast_nullable_to_non_nullable
          : runId as String?,
      data: data == const $CopyWithPlaceholder()
          ? _value.data
          // ignore: cast_nullable_to_non_nullable
          : data as Map<String, Object?>?,
    );
  }
}

extension $EventCopyWith on Event {
  /// Returns a callable class that can be used as follows: `instanceOfEvent.copyWith(...)` or like so:`instanceOfEvent.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$EventCWProxy get copyWith => _$EventCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

Event _$EventFromJson(Map<String, dynamic> json) => $checkedCreate(
  'Event',
  json,
  ($checkedConvert) {
    final val = Event(
      type: $checkedConvert('type', (v) => v as String?),
      accountId: $checkedConvert('account_id', (v) => v as String?),
      deviceId: $checkedConvert('device_id', (v) => v as String?),
      seq: $checkedConvert('seq', (v) => (v as num?)?.toInt()),
      fence: $checkedConvert('fence', (v) => (v as num?)?.toInt()),
      at: $checkedConvert(
        'at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      botId: $checkedConvert('bot_id', (v) => v as String?),
      conversationId: $checkedConvert('conversation_id', (v) => v as String?),
      runId: $checkedConvert('run_id', (v) => v as String?),
      data: $checkedConvert('data', (v) => v as Map<String, dynamic>?),
    );
    return val;
  },
  fieldKeyMap: const {
    'accountId': 'account_id',
    'deviceId': 'device_id',
    'botId': 'bot_id',
    'conversationId': 'conversation_id',
    'runId': 'run_id',
  },
);

Map<String, dynamic> _$EventToJson(Event instance) => <String, dynamic>{
  'type': ?instance.type,
  'account_id': ?instance.accountId,
  'device_id': ?instance.deviceId,
  'seq': ?instance.seq,
  'fence': ?instance.fence,
  'at': ?instance.at?.toIso8601String(),
  'bot_id': ?instance.botId,
  'conversation_id': ?instance.conversationId,
  'run_id': ?instance.runId,
  'data': ?instance.data,
};
