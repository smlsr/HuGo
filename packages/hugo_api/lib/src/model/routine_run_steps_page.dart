//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/routine_step_run.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'routine_run_steps_page.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class RoutineRunStepsPage {
  /// Returns a new [RoutineRunStepsPage] instance.
  RoutineRunStepsPage({

    required  this.fireId,

    required  this.routineId,

    required  this.workflowMode,

     this.status,

     this.briefingUrl,

     this.briefingTemplate,

    required  this.items,

     this.nextCursor,
  });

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
    
    name: r'workflow_mode',
    required: true,
    includeIfNull: false,
  )


  final RoutineRunStepsPageWorkflowModeEnum workflowMode;



  @JsonKey(
    
    name: r'status',
    required: false,
    includeIfNull: false,
  )


  final String? status;



      /// Consolidated briefing link for this DAG routine run, when produced.
  @JsonKey(
    
    name: r'briefing_url',
    required: false,
    includeIfNull: false,
  )


  final String? briefingUrl;



  @JsonKey(
    
    name: r'briefing_template',
    required: false,
    includeIfNull: false,
  )


  final String? briefingTemplate;



  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<RoutineStepRun> items;



  @JsonKey(
    
    name: r'next_cursor',
    required: false,
    includeIfNull: false,
  )


  final String? nextCursor;





    @override
    bool operator ==(Object other) => identical(this, other) || other is RoutineRunStepsPage &&
      other.fireId == fireId &&
      other.routineId == routineId &&
      other.workflowMode == workflowMode &&
      other.status == status &&
      other.briefingUrl == briefingUrl &&
      other.briefingTemplate == briefingTemplate &&
      other.items == items &&
      other.nextCursor == nextCursor;

    @override
    int get hashCode =>
        fireId.hashCode +
        routineId.hashCode +
        workflowMode.hashCode +
        status.hashCode +
        briefingUrl.hashCode +
        briefingTemplate.hashCode +
        items.hashCode +
        nextCursor.hashCode;

  factory RoutineRunStepsPage.fromJson(Map<String, dynamic> json) => _$RoutineRunStepsPageFromJson(json);

  Map<String, dynamic> toJson() => _$RoutineRunStepsPageToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum RoutineRunStepsPageWorkflowModeEnum {
@JsonValue(r'single')
single(r'single'),
@JsonValue(r'dag')
dag(r'dag');

const RoutineRunStepsPageWorkflowModeEnum(this.value);

final String value;

@override
String toString() => value;
}


