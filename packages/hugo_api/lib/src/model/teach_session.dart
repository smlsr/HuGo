//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'teach_session.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class TeachSession {
  /// Returns a new [TeachSession] instance.
  TeachSession({

     this.id,

     this.botId,

     this.goal,

     this.status,

     this.eventsRef,

     this.skillId,

     this.startedAt,

     this.stoppedAt,
  });

  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final String? id;



  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



  @JsonKey(
    
    name: r'goal',
    required: false,
    includeIfNull: false,
  )


  final String? goal;



  @JsonKey(
    
    name: r'status',
    required: false,
    includeIfNull: false,
  )


  final String? status;



  @JsonKey(
    
    name: r'events_ref',
    required: false,
    includeIfNull: false,
  )


  final String? eventsRef;



  @JsonKey(
    
    name: r'skill_id',
    required: false,
    includeIfNull: false,
  )


  final String? skillId;



  @JsonKey(
    
    name: r'started_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? startedAt;



  @JsonKey(
    
    name: r'stopped_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? stoppedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is TeachSession &&
      other.id == id &&
      other.botId == botId &&
      other.goal == goal &&
      other.status == status &&
      other.eventsRef == eventsRef &&
      other.skillId == skillId &&
      other.startedAt == startedAt &&
      other.stoppedAt == stoppedAt;

    @override
    int get hashCode =>
        id.hashCode +
        botId.hashCode +
        goal.hashCode +
        status.hashCode +
        eventsRef.hashCode +
        skillId.hashCode +
        startedAt.hashCode +
        stoppedAt.hashCode;

  factory TeachSession.fromJson(Map<String, dynamic> json) => _$TeachSessionFromJson(json);

  Map<String, dynamic> toJson() => _$TeachSessionToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

