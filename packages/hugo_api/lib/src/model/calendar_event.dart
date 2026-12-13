//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/prompt_var_trust.dart';
import 'package:hugo_api/src/model/calendar_event_source.dart';
import 'package:hugo_api/src/model/calendar_event_kind.dart';
import 'package:hugo_api/src/model/calendar_event_status.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'calendar_event.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class CalendarEvent {
  /// Returns a new [CalendarEvent] instance.
  CalendarEvent({

    required  this.id,

     this.accountId,

     this.botId,

     this.routineId,

    required  this.kind,

     this.projected,

    required  this.title,

     this.notes,

    required  this.startsAt,

     this.endsAt,

     this.allDay,

    required  this.timezone,

     this.rrule,

     this.wake,

     this.remindBeforeMinutes,

     this.attendees,

    required  this.status,

     this.source_,

     this.externalRef,

     this.trust,

     this.linkedConversationId,

     this.linkedAssignmentId,

     this.createdByKind,

     this.createdById,

     this.nextOccurrenceAt,

     this.version,

     this.createdAt,

     this.updatedAt,
  });

      /// ULID, or `proj:<kind>:<id>` for projected items.
  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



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
    
    name: r'routine_id',
    required: false,
    includeIfNull: false,
  )


  final String? routineId;



  @JsonKey(
    
    name: r'kind',
    required: true,
    includeIfNull: false,
  )


  final CalendarEventKind kind;



  @JsonKey(
    
    name: r'projected',
    required: false,
    includeIfNull: false,
  )


  final bool? projected;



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
    required: true,
    includeIfNull: false,
  )


  final String timezone;



      /// RFC 5545 RRULE subset.
  @JsonKey(
    
    name: r'rrule',
    required: false,
    includeIfNull: false,
  )


  final String? rrule;



      /// Wakes the bot at `starts_at` via a `once` trigger.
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



      /// Addresses or user ULIDs.
  @JsonKey(
    
    name: r'attendees',
    required: false,
    includeIfNull: false,
  )


  final List<String>? attendees;



  @JsonKey(
    
    name: r'status',
    required: true,
    includeIfNull: false,
  )


  final CalendarEventStatus status;



  @JsonKey(
    
    name: r'source',
    required: false,
    includeIfNull: false,
  )


  final CalendarEventSource? source_;



  @JsonKey(
    
    name: r'external_ref',
    required: false,
    includeIfNull: false,
  )


  final String? externalRef;



  @JsonKey(
    
    name: r'trust',
    required: false,
    includeIfNull: false,
  )


  final PromptVarTrust? trust;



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



      /// Actor kind.
  @JsonKey(
    
    name: r'created_by_kind',
    required: false,
    includeIfNull: false,
  )


  final CalendarEventCreatedByKindEnum? createdByKind;



  @JsonKey(
    
    name: r'created_by_id',
    required: false,
    includeIfNull: false,
  )


  final String? createdById;



  @JsonKey(
    
    name: r'next_occurrence_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? nextOccurrenceAt;



  @JsonKey(
    
    name: r'version',
    required: false,
    includeIfNull: false,
  )


  final int? version;



  @JsonKey(
    
    name: r'created_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? createdAt;



  @JsonKey(
    
    name: r'updated_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? updatedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is CalendarEvent &&
      other.id == id &&
      other.accountId == accountId &&
      other.botId == botId &&
      other.routineId == routineId &&
      other.kind == kind &&
      other.projected == projected &&
      other.title == title &&
      other.notes == notes &&
      other.startsAt == startsAt &&
      other.endsAt == endsAt &&
      other.allDay == allDay &&
      other.timezone == timezone &&
      other.rrule == rrule &&
      other.wake == wake &&
      other.remindBeforeMinutes == remindBeforeMinutes &&
      other.attendees == attendees &&
      other.status == status &&
      other.source_ == source_ &&
      other.externalRef == externalRef &&
      other.trust == trust &&
      other.linkedConversationId == linkedConversationId &&
      other.linkedAssignmentId == linkedAssignmentId &&
      other.createdByKind == createdByKind &&
      other.createdById == createdById &&
      other.nextOccurrenceAt == nextOccurrenceAt &&
      other.version == version &&
      other.createdAt == createdAt &&
      other.updatedAt == updatedAt;

    @override
    int get hashCode =>
        id.hashCode +
        accountId.hashCode +
        botId.hashCode +
        routineId.hashCode +
        kind.hashCode +
        projected.hashCode +
        title.hashCode +
        notes.hashCode +
        startsAt.hashCode +
        endsAt.hashCode +
        allDay.hashCode +
        timezone.hashCode +
        rrule.hashCode +
        wake.hashCode +
        remindBeforeMinutes.hashCode +
        attendees.hashCode +
        status.hashCode +
        source_.hashCode +
        externalRef.hashCode +
        trust.hashCode +
        linkedConversationId.hashCode +
        linkedAssignmentId.hashCode +
        createdByKind.hashCode +
        createdById.hashCode +
        nextOccurrenceAt.hashCode +
        version.hashCode +
        createdAt.hashCode +
        updatedAt.hashCode;

  factory CalendarEvent.fromJson(Map<String, dynamic> json) => _$CalendarEventFromJson(json);

  Map<String, dynamic> toJson() => _$CalendarEventToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

/// Actor kind.
enum CalendarEventCreatedByKindEnum {
@JsonValue(r'user')
user(r'user'),
@JsonValue(r'bot')
bot(r'bot'),
@JsonValue(r'system')
system(r'system');

const CalendarEventCreatedByKindEnum(this.value);

final String value;

@override
String toString() => value;
}


