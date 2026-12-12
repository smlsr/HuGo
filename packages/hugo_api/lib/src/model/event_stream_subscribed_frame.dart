//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'event_stream_subscribed_frame.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class EventStreamSubscribedFrame {
  /// Returns a new [EventStreamSubscribedFrame] instance.
  EventStreamSubscribedFrame({

    required  this.type,

    required  this.streamKey,

     this.botId,

     this.conversationId,

     this.since,

    required  this.cursor,

     this.replayed,
  });

  @JsonKey(
    
    name: r'type',
    required: true,
    includeIfNull: false,
  )


  final EventStreamSubscribedFrameTypeEnum type;



      /// Canonical subscription scope key (`bot:<id>`, `conversation:<id>`, `account:<id>`, or `all`).
  @JsonKey(
    
    name: r'stream_key',
    required: true,
    includeIfNull: false,
  )


  final String streamKey;



  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



  @JsonKey(
    
    name: r'conversation_id',
    required: false,
    includeIfNull: false,
  )


  final String? conversationId;



          // minimum: 0
  @JsonKey(
    
    name: r'since',
    required: false,
    includeIfNull: false,
  )


  final int? since;



      /// Highest sequence number delivered at catch-up; usable as `since` on reconnect.
          // minimum: 0
  @JsonKey(
    
    name: r'cursor',
    required: true,
    includeIfNull: false,
  )


  final int cursor;



      /// Number of persisted `device_events` replayed before switching to live delivery.
          // minimum: 0
  @JsonKey(
    
    name: r'replayed',
    required: false,
    includeIfNull: false,
  )


  final int? replayed;





    @override
    bool operator ==(Object other) => identical(this, other) || other is EventStreamSubscribedFrame &&
      other.type == type &&
      other.streamKey == streamKey &&
      other.botId == botId &&
      other.conversationId == conversationId &&
      other.since == since &&
      other.cursor == cursor &&
      other.replayed == replayed;

    @override
    int get hashCode =>
        type.hashCode +
        streamKey.hashCode +
        botId.hashCode +
        conversationId.hashCode +
        since.hashCode +
        cursor.hashCode +
        replayed.hashCode;

  factory EventStreamSubscribedFrame.fromJson(Map<String, dynamic> json) => _$EventStreamSubscribedFrameFromJson(json);

  Map<String, dynamic> toJson() => _$EventStreamSubscribedFrameToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum EventStreamSubscribedFrameTypeEnum {
@JsonValue(r'subscribed')
subscribed(r'subscribed');

const EventStreamSubscribedFrameTypeEnum(this.value);

final String value;

@override
String toString() => value;
}


