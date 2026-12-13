//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/bot_task_kind.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'bot_task.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class BotTask {
  /// Returns a new [BotTask] instance.
  BotTask({

    required  this.botId,

    required  this.taskSlug,

     this.taskName,

    required  this.address,

    required  this.kind,

     this.routineId,

     this.assignmentId,

     this.latestRunId,

     this.status,

     this.updatedAt,
  });

  @JsonKey(
    
    name: r'bot_id',
    required: true,
    includeIfNull: false,
  )


  final String botId;



  @JsonKey(
    
    name: r'task_slug',
    required: true,
    includeIfNull: false,
  )


  final String taskSlug;



  @JsonKey(
    
    name: r'task_name',
    required: false,
    includeIfNull: false,
  )


  final String? taskName;



  @JsonKey(
    
    name: r'address',
    required: true,
    includeIfNull: false,
  )


  final String address;



  @JsonKey(
    
    name: r'kind',
    required: true,
    includeIfNull: false,
  )


  final BotTaskKind kind;



  @JsonKey(
    
    name: r'routine_id',
    required: false,
    includeIfNull: false,
  )


  final String? routineId;



  @JsonKey(
    
    name: r'assignment_id',
    required: false,
    includeIfNull: false,
  )


  final String? assignmentId;



  @JsonKey(
    
    name: r'latest_run_id',
    required: false,
    includeIfNull: false,
  )


  final String? latestRunId;



  @JsonKey(
    
    name: r'status',
    required: false,
    includeIfNull: false,
  )


  final String? status;



  @JsonKey(
    
    name: r'updated_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? updatedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is BotTask &&
      other.botId == botId &&
      other.taskSlug == taskSlug &&
      other.taskName == taskName &&
      other.address == address &&
      other.kind == kind &&
      other.routineId == routineId &&
      other.assignmentId == assignmentId &&
      other.latestRunId == latestRunId &&
      other.status == status &&
      other.updatedAt == updatedAt;

    @override
    int get hashCode =>
        botId.hashCode +
        taskSlug.hashCode +
        taskName.hashCode +
        address.hashCode +
        kind.hashCode +
        routineId.hashCode +
        assignmentId.hashCode +
        latestRunId.hashCode +
        status.hashCode +
        updatedAt.hashCode;

  factory BotTask.fromJson(Map<String, dynamic> json) => _$BotTaskFromJson(json);

  Map<String, dynamic> toJson() => _$BotTaskToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

