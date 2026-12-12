// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'event_stream_error_frame.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$EventStreamErrorFrameCWProxy {
  EventStreamErrorFrame type(EventStreamErrorFrameTypeEnum type);

  EventStreamErrorFrame code(EventStreamErrorFrameCodeEnum code);

  EventStreamErrorFrame message(String message);

  EventStreamErrorFrame streamKey(String? streamKey);

  EventStreamErrorFrame cursor(int? cursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `EventStreamErrorFrame(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// EventStreamErrorFrame(...).copyWith(id: 12, name: "My name")
  /// ````
  EventStreamErrorFrame call({
    EventStreamErrorFrameTypeEnum type,
    EventStreamErrorFrameCodeEnum code,
    String message,
    String? streamKey,
    int? cursor,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfEventStreamErrorFrame.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfEventStreamErrorFrame.copyWith.fieldName(...)`
class _$EventStreamErrorFrameCWProxyImpl
    implements _$EventStreamErrorFrameCWProxy {
  const _$EventStreamErrorFrameCWProxyImpl(this._value);

  final EventStreamErrorFrame _value;

  @override
  EventStreamErrorFrame type(EventStreamErrorFrameTypeEnum type) =>
      this(type: type);

  @override
  EventStreamErrorFrame code(EventStreamErrorFrameCodeEnum code) =>
      this(code: code);

  @override
  EventStreamErrorFrame message(String message) => this(message: message);

  @override
  EventStreamErrorFrame streamKey(String? streamKey) =>
      this(streamKey: streamKey);

  @override
  EventStreamErrorFrame cursor(int? cursor) => this(cursor: cursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `EventStreamErrorFrame(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// EventStreamErrorFrame(...).copyWith(id: 12, name: "My name")
  /// ````
  EventStreamErrorFrame call({
    Object? type = const $CopyWithPlaceholder(),
    Object? code = const $CopyWithPlaceholder(),
    Object? message = const $CopyWithPlaceholder(),
    Object? streamKey = const $CopyWithPlaceholder(),
    Object? cursor = const $CopyWithPlaceholder(),
  }) {
    return EventStreamErrorFrame(
      type: type == const $CopyWithPlaceholder()
          ? _value.type
          // ignore: cast_nullable_to_non_nullable
          : type as EventStreamErrorFrameTypeEnum,
      code: code == const $CopyWithPlaceholder()
          ? _value.code
          // ignore: cast_nullable_to_non_nullable
          : code as EventStreamErrorFrameCodeEnum,
      message: message == const $CopyWithPlaceholder()
          ? _value.message
          // ignore: cast_nullable_to_non_nullable
          : message as String,
      streamKey: streamKey == const $CopyWithPlaceholder()
          ? _value.streamKey
          // ignore: cast_nullable_to_non_nullable
          : streamKey as String?,
      cursor: cursor == const $CopyWithPlaceholder()
          ? _value.cursor
          // ignore: cast_nullable_to_non_nullable
          : cursor as int?,
    );
  }
}

extension $EventStreamErrorFrameCopyWith on EventStreamErrorFrame {
  /// Returns a callable class that can be used as follows: `instanceOfEventStreamErrorFrame.copyWith(...)` or like so:`instanceOfEventStreamErrorFrame.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$EventStreamErrorFrameCWProxy get copyWith =>
      _$EventStreamErrorFrameCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

EventStreamErrorFrame _$EventStreamErrorFrameFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('EventStreamErrorFrame', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['type', 'code', 'message']);
  final val = EventStreamErrorFrame(
    type: $checkedConvert(
      'type',
      (v) => $enumDecode(_$EventStreamErrorFrameTypeEnumEnumMap, v),
    ),
    code: $checkedConvert(
      'code',
      (v) => $enumDecode(_$EventStreamErrorFrameCodeEnumEnumMap, v),
    ),
    message: $checkedConvert('message', (v) => v as String),
    streamKey: $checkedConvert('stream_key', (v) => v as String?),
    cursor: $checkedConvert('cursor', (v) => (v as num?)?.toInt()),
  );
  return val;
}, fieldKeyMap: const {'streamKey': 'stream_key'});

Map<String, dynamic> _$EventStreamErrorFrameToJson(
  EventStreamErrorFrame instance,
) => <String, dynamic>{
  'type': _$EventStreamErrorFrameTypeEnumEnumMap[instance.type]!,
  'code': _$EventStreamErrorFrameCodeEnumEnumMap[instance.code]!,
  'message': instance.message,
  'stream_key': ?instance.streamKey,
  'cursor': ?instance.cursor,
};

const _$EventStreamErrorFrameTypeEnumEnumMap = {
  EventStreamErrorFrameTypeEnum.error: 'error',
};

const _$EventStreamErrorFrameCodeEnumEnumMap = {
  EventStreamErrorFrameCodeEnum.notFound: 'not_found',
  EventStreamErrorFrameCodeEnum.forbidden: 'forbidden',
  EventStreamErrorFrameCodeEnum.invalidRequest: 'invalid_request',
  EventStreamErrorFrameCodeEnum.slowConsumer: 'slow_consumer',
  EventStreamErrorFrameCodeEnum.internalError: 'internal_error',
};
