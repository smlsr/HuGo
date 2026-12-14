//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'device_task_summary.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class DeviceTaskSummary {
  /// Returns a new [DeviceTaskSummary] instance.
  DeviceTaskSummary({

    required  this.id,

    required  this.botId,

    required  this.botName,

    required  this.taskName,

    required  this.status,

    required  this.startedAt,

     this.completedAt,

    required  this.costCents,

    required  this.tokens,

     this.createdByDisplayName,

     this.createdByEmail,
  });

      /// Run or task ULID.
  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



      /// Bot ULID.
  @JsonKey(
    
    name: r'bot_id',
    required: true,
    includeIfNull: false,
  )


  final String botId;



      /// Human-readable bot display name.
  @JsonKey(
    
    name: r'bot_name',
    required: true,
    includeIfNull: false,
  )


  final String botName;



      /// Human-readable task title.
  @JsonKey(
    
    name: r'task_name',
    required: true,
    includeIfNull: false,
  )


  final String taskName;



  @JsonKey(
    
    name: r'status',
    required: true,
    includeIfNull: false,
  )


  final DeviceTaskSummaryStatusEnum status;



  @JsonKey(
    
    name: r'started_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime startedAt;



  @JsonKey(
    
    name: r'completed_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? completedAt;



          // minimum: 0
  @JsonKey(
    
    name: r'cost_cents',
    required: true,
    includeIfNull: false,
  )


  final int costCents;



          // minimum: 0
  @JsonKey(
    
    name: r'tokens',
    required: true,
    includeIfNull: false,
  )


  final int tokens;



  @JsonKey(
    
    name: r'created_by_display_name',
    required: false,
    includeIfNull: false,
  )


  final String? createdByDisplayName;



  @JsonKey(
    
    name: r'created_by_email',
    required: false,
    includeIfNull: false,
  )


  final String? createdByEmail;





    @override
    bool operator ==(Object other) => identical(this, other) || other is DeviceTaskSummary &&
      other.id == id &&
      other.botId == botId &&
      other.botName == botName &&
      other.taskName == taskName &&
      other.status == status &&
      other.startedAt == startedAt &&
      other.completedAt == completedAt &&
      other.costCents == costCents &&
      other.tokens == tokens &&
      other.createdByDisplayName == createdByDisplayName &&
      other.createdByEmail == createdByEmail;

    @override
    int get hashCode =>
        id.hashCode +
        botId.hashCode +
        botName.hashCode +
        taskName.hashCode +
        status.hashCode +
        startedAt.hashCode +
        completedAt.hashCode +
        costCents.hashCode +
        tokens.hashCode +
        createdByDisplayName.hashCode +
        createdByEmail.hashCode;

  factory DeviceTaskSummary.fromJson(Map<String, dynamic> json) => _$DeviceTaskSummaryFromJson(json);

  Map<String, dynamic> toJson() => _$DeviceTaskSummaryToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum DeviceTaskSummaryStatusEnum {
@JsonValue(r'queued')
queued(r'queued'),
@JsonValue(r'running')
running(r'running'),
@JsonValue(r'waiting_approval')
waitingApproval(r'waiting_approval'),
@JsonValue(r'succeeded')
succeeded(r'succeeded'),
@JsonValue(r'failed')
failed(r'failed'),
@JsonValue(r'cancelled')
cancelled(r'cancelled');

const DeviceTaskSummaryStatusEnum(this.value);

final String value;

@override
String toString() => value;
}


