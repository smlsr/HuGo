//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/calendar_event_writable_kind.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'calendar_event_create_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class CalendarEventCreateRequest {
  /// Returns a new [CalendarEventCreateRequest] instance.
  CalendarEventCreateRequest({

    required  this.kind,

    required  this.title,

     this.notes,

     this.botId,

    required  this.startsAt,

     this.endsAt,

     this.allDay,

     this.timezone,

     this.rrule,

     this.wake,

     this.remindBeforeMinutes,

     this.attendees,

     this.linkedConversationId,

     this.linkedAssignmentId,
  });

  @JsonKey(
    
    name: r'kind',
    required: true,
    includeIfNull: false,
  )


  final CalendarEventWritableKind kind;



  @JsonKey(
    
    name: r'title',
    required: true,
    includeIfNull: false,
  )


  final String title;



  @JsonKey(
    
    name: r'notes',
    required: false,
    includeIfNull: false,
  )


  final String? notes;



  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



  @JsonKey(
    
    name: r'starts_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime startsAt;



  @JsonKey(
    
    name: r'ends_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? endsAt;



  @JsonKey(
    
    name: r'all_day',
    required: false,
    includeIfNull: false,
  )


  final bool? allDay;



  @JsonKey(
    
    name: r'timezone',
    required: false,
    includeIfNull: false,
  )


  final String? timezone;



  @JsonKey(
    
    name: r'rrule',
    required: false,
    includeIfNull: false,
  )


  final String? rrule;



  @JsonKey(
    
    name: r'wake',
    required: false,
    includeIfNull: false,
  )


  final bool? wake;



  @JsonKey(
    
    name: r'remind_before_minutes',
    required: false,
    includeIfNull: false,
  )


  final List<int>? remindBeforeMinutes;



  @JsonKey(
    
    name: r'attendees',
    required: false,
    includeIfNull: false,
  )


  final List<String>? attendees;



  @JsonKey(
    
    name: r'linked_conversation_id',
    required: false,
    includeIfNull: false,
  )


  final String? linkedConversationId;



  @JsonKey(
    
    name: r'linked_assignment_id',
    required: false,
    includeIfNull: false,
  )


  final String? linkedAssignmentId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is CalendarEventCreateRequest &&
      other.kind == kind &&
      other.title == title &&
      other.notes == notes &&
      other.botId == botId &&
      other.startsAt == startsAt &&
      other.endsAt == endsAt &&
      other.allDay == allDay &&
      other.timezone == timezone &&
      other.rrule == rrule &&
      other.wake == wake &&
      other.remindBeforeMinutes == remindBeforeMinutes &&
      other.attendees == attendees &&
      other.linkedConversationId == linkedConversationId &&
      other.linkedAssignmentId == linkedAssignmentId;

    @override
    int get hashCode =>
        kind.hashCode +
        title.hashCode +
        notes.hashCode +
        botId.hashCode +
        startsAt.hashCode +
        endsAt.hashCode +
        allDay.hashCode +
        timezone.hashCode +
        rrule.hashCode +
        wake.hashCode +
        remindBeforeMinutes.hashCode +
        attendees.hashCode +
        linkedConversationId.hashCode +
        linkedAssignmentId.hashCode;

  factory CalendarEventCreateRequest.fromJson(Map<String, dynamic> json) => _$CalendarEventCreateRequestFromJson(json);

  Map<String, dynamic> toJson() => _$CalendarEventCreateRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

