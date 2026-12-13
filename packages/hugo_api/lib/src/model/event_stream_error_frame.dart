//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'event_stream_error_frame.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class EventStreamErrorFrame {
  /// Returns a new [EventStreamErrorFrame] instance.
  EventStreamErrorFrame({

    required  this.type,

    required  this.code,

    required  this.message,

     this.streamKey,

     this.cursor,
  });

  @JsonKey(
    
    name: r'type',
    required: true,
    includeIfNull: false,
  )


  final EventStreamErrorFrameTypeEnum type;



  @JsonKey(
    
    name: r'code',
    required: true,
    includeIfNull: false,
  )


  final EventStreamErrorFrameCodeEnum code;



  @JsonKey(
    
    name: r'message',
    required: true,
    includeIfNull: false,
  )


  final String message;



  @JsonKey(
    
    name: r'stream_key',
    required: false,
    includeIfNull: false,
  )


  final String? streamKey;



      /// Resumable sequence cursor reported on `slow_consumer` eviction (scalar integer for single-device scalar subscriptions or composite `[*:<floor>,]<devA>:<seqA>,<devB>:<seqB>` string for multi-device/composite subscriptions).
  @JsonKey(
    
    name: r'cursor',
    required: false,
    includeIfNull: false,
  )


  final Object? cursor;





    @override
    bool operator ==(Object other) => identical(this, other) || other is EventStreamErrorFrame &&
      other.type == type &&
      other.code == code &&
      other.message == message &&
      other.streamKey == streamKey &&
      other.cursor == cursor;

    @override
    int get hashCode =>
        type.hashCode +
        code.hashCode +
        message.hashCode +
        streamKey.hashCode +
        (cursor == null ? 0 : cursor.hashCode);

  factory EventStreamErrorFrame.fromJson(Map<String, dynamic> json) => _$EventStreamErrorFrameFromJson(json);

  Map<String, dynamic> toJson() => _$EventStreamErrorFrameToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum EventStreamErrorFrameTypeEnum {
@JsonValue(r'error')
error(r'error');

const EventStreamErrorFrameTypeEnum(this.value);

final String value;

@override
String toString() => value;
}


enum EventStreamErrorFrameCodeEnum {
@JsonValue(r'not_found')
notFound(r'not_found'),
@JsonValue(r'forbidden')
forbidden(r'forbidden'),
@JsonValue(r'invalid_request')
invalidRequest(r'invalid_request'),
@JsonValue(r'slow_consumer')
slowConsumer(r'slow_consumer'),
@JsonValue(r'internal_error')
internalError(r'internal_error');

const EventStreamErrorFrameCodeEnum(this.value);

final String value;

@override
String toString() => value;
}


