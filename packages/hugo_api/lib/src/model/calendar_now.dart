//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/calendar_event.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'calendar_now.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class CalendarNow {
  /// Returns a new [CalendarNow] instance.
  CalendarNow({

    required  this.now,

    required  this.timezone,

     this.timezoneSource,

    required  this.utcOffset,

    required  this.localDate,

     this.localTime,

    required  this.dayOfWeek,

     this.isoWeek,

     this.isBusinessDay,

     this.nextBusinessDay,

     this.windowStart,

     this.windowEnd,

     this.upcoming,
  });

  @JsonKey(
    
    name: r'now',
    required: true,
    includeIfNull: false,
  )


  final DateTime now;



  @JsonKey(
    
    name: r'timezone',
    required: true,
    includeIfNull: false,
  )


  final String timezone;



      /// Which link of the chain supplied the timezone.
  @JsonKey(
    
    name: r'timezone_source',
    required: false,
    includeIfNull: false,
  )


  final CalendarNowTimezoneSourceEnum? timezoneSource;



  @JsonKey(
    
    name: r'utc_offset',
    required: true,
    includeIfNull: false,
  )


  final String utcOffset;



  @JsonKey(
    
    name: r'local_date',
    required: true,
    includeIfNull: false,
  )


  final DateTime localDate;



  @JsonKey(
    
    name: r'local_time',
    required: false,
    includeIfNull: false,
  )


  final String? localTime;



  @JsonKey(
    
    name: r'day_of_week',
    required: true,
    includeIfNull: false,
  )


  final String dayOfWeek;



  @JsonKey(
    
    name: r'iso_week',
    required: false,
    includeIfNull: false,
  )


  final int? isoWeek;



  @JsonKey(
    
    name: r'is_business_day',
    required: false,
    includeIfNull: false,
  )


  final bool? isBusinessDay;



  @JsonKey(
    
    name: r'next_business_day',
    required: false,
    includeIfNull: false,
  )


  final DateTime? nextBusinessDay;



  @JsonKey(
    
    name: r'window_start',
    required: false,
    includeIfNull: false,
  )


  final DateTime? windowStart;



  @JsonKey(
    
    name: r'window_end',
    required: false,
    includeIfNull: false,
  )


  final DateTime? windowEnd;



  @JsonKey(
    
    name: r'upcoming',
    required: false,
    includeIfNull: false,
  )


  final List<CalendarEvent>? upcoming;





    @override
    bool operator ==(Object other) => identical(this, other) || other is CalendarNow &&
      other.now == now &&
      other.timezone == timezone &&
      other.timezoneSource == timezoneSource &&
      other.utcOffset == utcOffset &&
      other.localDate == localDate &&
      other.localTime == localTime &&
      other.dayOfWeek == dayOfWeek &&
      other.isoWeek == isoWeek &&
      other.isBusinessDay == isBusinessDay &&
      other.nextBusinessDay == nextBusinessDay &&
      other.windowStart == windowStart &&
      other.windowEnd == windowEnd &&
      other.upcoming == upcoming;

    @override
    int get hashCode =>
        now.hashCode +
        timezone.hashCode +
        timezoneSource.hashCode +
        utcOffset.hashCode +
        localDate.hashCode +
        localTime.hashCode +
        dayOfWeek.hashCode +
        isoWeek.hashCode +
        isBusinessDay.hashCode +
        nextBusinessDay.hashCode +
        windowStart.hashCode +
        windowEnd.hashCode +
        upcoming.hashCode;

  factory CalendarNow.fromJson(Map<String, dynamic> json) => _$CalendarNowFromJson(json);

  Map<String, dynamic> toJson() => _$CalendarNowToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

/// Which link of the chain supplied the timezone.
enum CalendarNowTimezoneSourceEnum {
@JsonValue(r'override')
override(r'override'),
@JsonValue(r'task')
task(r'task'),
@JsonValue(r'bot')
bot(r'bot'),
@JsonValue(r'user_profile')
userProfile(r'user_profile'),
@JsonValue(r'account')
account(r'account'),
@JsonValue(r'default')
default_(r'default');

const CalendarNowTimezoneSourceEnum(this.value);

final String value;

@override
String toString() => value;
}


