//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'routine_step_run.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class RoutineStepRun {
  /// Returns a new [RoutineStepRun] instance.
  RoutineStepRun({

    required  this.id,

    required  this.fireId,

    required  this.routineId,

    required  this.stepId,

     this.stepKey,

     this.title,

     this.stepOrder,

    required  this.status,

    required  this.attempt,

     this.outputBlobSha,

     this.outputSummary,

     this.errorCode,

     this.startedAt,

     this.finishedAt,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'fire_id',
    required: true,
    includeIfNull: false,
  )


  final String fireId;



  @JsonKey(
    
    name: r'routine_id',
    required: true,
    includeIfNull: false,
  )


  final String routineId;



  @JsonKey(
    
    name: r'step_id',
    required: true,
    includeIfNull: false,
  )


  final String stepId;



  @JsonKey(
    
    name: r'step_key',
    required: false,
    includeIfNull: false,
  )


  final String? stepKey;



  @JsonKey(
    
    name: r'title',
    required: false,
    includeIfNull: false,
  )


  final String? title;



  @JsonKey(
    
    name: r'step_order',
    required: false,
    includeIfNull: false,
  )


  final int? stepOrder;



  @JsonKey(
    
    name: r'status',
    required: true,
    includeIfNull: false,
  )


  final RoutineStepRunStatusEnum status;



          // minimum: 1
  @JsonKey(
    
    name: r'attempt',
    required: true,
    includeIfNull: false,
  )


  final int attempt;



  @JsonKey(
    
    name: r'output_blob_sha',
    required: false,
    includeIfNull: false,
  )


  final String? outputBlobSha;



  @JsonKey(
    
    name: r'output_summary',
    required: false,
    includeIfNull: false,
  )


  final String? outputSummary;



  @JsonKey(
    
    name: r'error_code',
    required: false,
    includeIfNull: false,
  )


  final String? errorCode;



  @JsonKey(
    
    name: r'started_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? startedAt;



  @JsonKey(
    
    name: r'finished_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? finishedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is RoutineStepRun &&
      other.id == id &&
      other.fireId == fireId &&
      other.routineId == routineId &&
      other.stepId == stepId &&
      other.stepKey == stepKey &&
      other.title == title &&
      other.stepOrder == stepOrder &&
      other.status == status &&
      other.attempt == attempt &&
      other.outputBlobSha == outputBlobSha &&
      other.outputSummary == outputSummary &&
      other.errorCode == errorCode &&
      other.startedAt == startedAt &&
      other.finishedAt == finishedAt;

    @override
    int get hashCode =>
        id.hashCode +
        fireId.hashCode +
        routineId.hashCode +
        stepId.hashCode +
        stepKey.hashCode +
        title.hashCode +
        stepOrder.hashCode +
        status.hashCode +
        attempt.hashCode +
        outputBlobSha.hashCode +
        outputSummary.hashCode +
        errorCode.hashCode +
        startedAt.hashCode +
        finishedAt.hashCode;

  factory RoutineStepRun.fromJson(Map<String, dynamic> json) => _$RoutineStepRunFromJson(json);

  Map<String, dynamic> toJson() => _$RoutineStepRunToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum RoutineStepRunStatusEnum {
@JsonValue(r'pending')
pending(r'pending'),
@JsonValue(r'running')
running(r'running'),
@JsonValue(r'waiting_approval')
waitingApproval(r'waiting_approval'),
@JsonValue(r'done')
done(r'done'),
@JsonValue(r'failed')
failed(r'failed'),
@JsonValue(r'skipped')
skipped(r'skipped');

const RoutineStepRunStatusEnum(this.value);

final String value;

@override
String toString() => value;
}


