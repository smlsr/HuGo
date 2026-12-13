//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/calendar_event_status.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'calendar_event_update_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class CalendarEventUpdateRequest {
  /// Returns a new [CalendarEventUpdateRequest] instance.
  CalendarEventUpdateRequest({

     this.title,

     this.notes,

     this.startsAt,

     this.endsAt,

     this.allDay,

     this.timezone,

     this.rrule,

     this.wake,

     this.remindBeforeMinutes,

     this.attendees,

     this.status,

     this.expectedVersion,
  });

  @JsonKey(
    
    name: r'title',
    required: false,
    includeIfNull: false,
  )


  final String? title;



  @JsonKey(
    
    name: r'notes',
    required: false,
    includeIfNull: false,
  )


  final String? notes;



  @JsonKey(
    
    name: r'starts_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? startsAt;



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
    
    name: r'status',
    required: false,
    includeIfNull: false,
  )


  final CalendarEventStatus? status;



  @JsonKey(
    
    name: r'expected_version',
    required: false,
    includeIfNull: false,
  )


  final int? expectedVersion;





    @override
    bool operator ==(Object other) => identical(this, other) || other is CalendarEventUpdateRequest &&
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
      other.expectedVersion == expectedVersion;

    @override
    int get hashCode =>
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
        expectedVersion.hashCode;

  factory CalendarEventUpdateRequest.fromJson(Map<String, dynamic> json) => _$CalendarEventUpdateRequestFromJson(json);

  Map<String, dynamic> toJson() => _$CalendarEventUpdateRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

