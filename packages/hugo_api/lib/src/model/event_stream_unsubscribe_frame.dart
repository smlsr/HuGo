//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'event_stream_unsubscribe_frame.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class EventStreamUnsubscribeFrame {
  /// Returns a new [EventStreamUnsubscribeFrame] instance.
  EventStreamUnsubscribeFrame({

    required  this.type,

     this.accountId,

     this.botId,

     this.conversationId,
  });

  @JsonKey(
    
    name: r'type',
    required: true,
    includeIfNull: false,
  )


  final EventStreamUnsubscribeFrameTypeEnum type;



  @JsonKey(
    
    name: r'account_id',
    required: false,
    includeIfNull: false,
  )


  final String? accountId;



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





    @override
    bool operator ==(Object other) => identical(this, other) || other is EventStreamUnsubscribeFrame &&
      other.type == type &&
      other.accountId == accountId &&
      other.botId == botId &&
      other.conversationId == conversationId;

    @override
    int get hashCode =>
        type.hashCode +
        accountId.hashCode +
        botId.hashCode +
        conversationId.hashCode;

  factory EventStreamUnsubscribeFrame.fromJson(Map<String, dynamic> json) => _$EventStreamUnsubscribeFrameFromJson(json);

  Map<String, dynamic> toJson() => _$EventStreamUnsubscribeFrameToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum EventStreamUnsubscribeFrameTypeEnum {
@JsonValue(r'unsubscribe')
unsubscribe(r'unsubscribe');

const EventStreamUnsubscribeFrameTypeEnum(this.value);

final String value;

@override
String toString() => value;
}


