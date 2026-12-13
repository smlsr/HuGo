//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'event.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class Event {
  /// Returns a new [Event] instance.
  Event({

     this.type,

     this.accountId,

     this.deviceId,

     this.seq,

     this.fence,

     this.at,

     this.botId,

     this.conversationId,

     this.runId,

     this.data,
  });

      /// Canonical AsyncAPI event type (e.g. `message.created`, `run.delta`, `bot.presence`, `computer.state`).
  @JsonKey(
    
    name: r'type',
    required: false,
    includeIfNull: false,
  )


  final String? type;



      /// Tenant account ULID owning this event.
  @JsonKey(
    
    name: r'account_id',
    required: false,
    includeIfNull: false,
  )


  final String? accountId;



      /// Originating device or computer ULID (may be empty for cloud-generated presence events).
  @JsonKey(
    
    name: r'device_id',
    required: false,
    includeIfNull: false,
  )


  final String? deviceId;



      /// Monotonic per-device sequence number (`0` for ephemeral cloud presence/state events).
          // minimum: 0
  @JsonKey(
    
    name: r'seq',
    required: false,
    includeIfNull: false,
  )


  final int? seq;



      /// Monotonic bot controller lease fencing epoch.
          // minimum: 0
  @JsonKey(
    
    name: r'fence',
    required: false,
    includeIfNull: false,
  )


  final int? fence;



      /// RFC 3339 UTC timestamp when the event occurred.
  @JsonKey(
    
    name: r'at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? at;



      /// Optional bot ULID associated with the event.
  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



      /// Optional conversation ULID associated with the event.
  @JsonKey(
    
    name: r'conversation_id',
    required: false,
    includeIfNull: false,
  )


  final String? conversationId;



      /// Optional agent run ULID associated with the event.
  @JsonKey(
    
    name: r'run_id',
    required: false,
    includeIfNull: false,
  )


  final String? runId;



      /// Event-type-specific payload defined in `api/asyncapi/events.v1.yaml`.
  @JsonKey(
    
    name: r'data',
    required: false,
    includeIfNull: false,
  )


  final Map<String, Object?>? data;





    @override
    bool operator ==(Object other) => identical(this, other) || other is Event &&
      other.type == type &&
      other.accountId == accountId &&
      other.deviceId == deviceId &&
      other.seq == seq &&
      other.fence == fence &&
      other.at == at &&
      other.botId == botId &&
      other.conversationId == conversationId &&
      other.runId == runId &&
      other.data == data;

    @override
    int get hashCode =>
        type.hashCode +
        accountId.hashCode +
        deviceId.hashCode +
        seq.hashCode +
        fence.hashCode +
        at.hashCode +
        botId.hashCode +
        conversationId.hashCode +
        runId.hashCode +
        data.hashCode;

  factory Event.fromJson(Map<String, dynamic> json) => _$EventFromJson(json);

  Map<String, dynamic> toJson() => _$EventToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

