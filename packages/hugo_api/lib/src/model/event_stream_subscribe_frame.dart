//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'event_stream_subscribe_frame.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class EventStreamSubscribeFrame {
  /// Returns a new [EventStreamSubscribeFrame] instance.
  EventStreamSubscribeFrame({

    required  this.type,

     this.accountId,

     this.botId,

     this.conversationId,

     this.since,
  });

  @JsonKey(
    
    name: r'type',
    required: true,
    includeIfNull: false,
  )


  final EventStreamSubscribeFrameTypeEnum type;



      /// Optional account ULID; must match the authenticated caller's active account (otherwise answered with `not_found` keeping the socket open).
  @JsonKey(
    
    name: r'account_id',
    required: false,
    includeIfNull: false,
  )


  final String? accountId;



      /// Optional bot ULID to subscribe to (includes `bot.presence` and bound companion `computer.state` events).
  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



      /// Optional conversation ULID to subscribe to.
  @JsonKey(
    
    name: r'conversation_id',
    required: false,
    includeIfNull: false,
  )


  final String? conversationId;



      /// Optional non-negative replay cursor (scalar `seq` integer, `<device_id>:<seq>`, or composite `[*:<floor>,]<devA>:<seqA>,<devB>:<seqB>`); server replays matching events strictly after `since` before live fan-out.
  @JsonKey(
    
    name: r'since',
    required: false,
    includeIfNull: false,
  )


  final Object? since;





    @override
    bool operator ==(Object other) => identical(this, other) || other is EventStreamSubscribeFrame &&
      other.type == type &&
      other.accountId == accountId &&
      other.botId == botId &&
      other.conversationId == conversationId &&
      other.since == since;

    @override
    int get hashCode =>
        type.hashCode +
        accountId.hashCode +
        botId.hashCode +
        conversationId.hashCode +
        (since == null ? 0 : since.hashCode);

  factory EventStreamSubscribeFrame.fromJson(Map<String, dynamic> json) => _$EventStreamSubscribeFrameFromJson(json);

  Map<String, dynamic> toJson() => _$EventStreamSubscribeFrameToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum EventStreamSubscribeFrameTypeEnum {
@JsonValue(r'subscribe')
subscribe(r'subscribe');

const EventStreamSubscribeFrameTypeEnum(this.value);

final String value;

@override
String toString() => value;
}


