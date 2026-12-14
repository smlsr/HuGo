//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'device_history_event.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class DeviceHistoryEvent {
  /// Returns a new [DeviceHistoryEvent] instance.
  DeviceHistoryEvent({

    required  this.id,

    required  this.at,

    required  this.kind,

    required  this.title,

    required  this.detail,

     this.actorName,

     this.actorEmail,

    required  this.status,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'at',
    required: true,
    includeIfNull: false,
  )


  final DateTime at;



  @JsonKey(
    
    name: r'kind',
    required: true,
    includeIfNull: false,
  )


  final DeviceHistoryEventKindEnum kind;



  @JsonKey(
    
    name: r'title',
    required: true,
    includeIfNull: false,
  )


  final String title;



  @JsonKey(
    
    name: r'detail',
    required: true,
    includeIfNull: false,
  )


  final String detail;



  @JsonKey(
    
    name: r'actor_name',
    required: false,
    includeIfNull: false,
  )


  final String? actorName;



  @JsonKey(
    
    name: r'actor_email',
    required: false,
    includeIfNull: false,
  )


  final String? actorEmail;



  @JsonKey(
    
    name: r'status',
    required: true,
    includeIfNull: false,
  )


  final String status;





    @override
    bool operator ==(Object other) => identical(this, other) || other is DeviceHistoryEvent &&
      other.id == id &&
      other.at == at &&
      other.kind == kind &&
      other.title == title &&
      other.detail == detail &&
      other.actorName == actorName &&
      other.actorEmail == actorEmail &&
      other.status == status;

    @override
    int get hashCode =>
        id.hashCode +
        at.hashCode +
        kind.hashCode +
        title.hashCode +
        detail.hashCode +
        actorName.hashCode +
        actorEmail.hashCode +
        status.hashCode;

  factory DeviceHistoryEvent.fromJson(Map<String, dynamic> json) => _$DeviceHistoryEventFromJson(json);

  Map<String, dynamic> toJson() => _$DeviceHistoryEventToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum DeviceHistoryEventKindEnum {
@JsonValue(r'task_run')
taskRun(r'task_run'),
@JsonValue(r'heartbeat')
heartbeat(r'heartbeat'),
@JsonValue(r'lifecycle')
lifecycle(r'lifecycle'),
@JsonValue(r'budget')
budget(r'budget');

const DeviceHistoryEventKindEnum(this.value);

final String value;

@override
String toString() => value;
}


