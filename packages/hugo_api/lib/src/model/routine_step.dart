//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'routine_step.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class RoutineStep {
  /// Returns a new [RoutineStep] instance.
  RoutineStep({

     this.id,

     this.routineId,

     this.stepKey,

     this.title,

     this.stepOrder,

     this.dependsOn,

     this.conditionCel,

     this.toolOrPrompt,

     this.timeoutSec,

     this.retryPolicy,

     this.onFailure,

     this.createdAt,
  });

  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final String? id;



  @JsonKey(
    
    name: r'routine_id',
    required: false,
    includeIfNull: false,
  )


  final String? routineId;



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
    
    name: r'depends_on',
    required: false,
    includeIfNull: false,
  )


  final List<String>? dependsOn;



  @JsonKey(
    
    name: r'condition_cel',
    required: false,
    includeIfNull: false,
  )


  final String? conditionCel;



  @JsonKey(
    
    name: r'tool_or_prompt',
    required: false,
    includeIfNull: false,
  )


  final Map<String, Object?>? toolOrPrompt;



          // minimum: 1
  @JsonKey(
    
    name: r'timeout_sec',
    required: false,
    includeIfNull: false,
  )


  final int? timeoutSec;



  @JsonKey(
    
    name: r'retry_policy',
    required: false,
    includeIfNull: false,
  )


  final Map<String, Object?>? retryPolicy;



  @JsonKey(
    
    name: r'on_failure',
    required: false,
    includeIfNull: false,
  )


  final RoutineStepOnFailureEnum? onFailure;



  @JsonKey(
    
    name: r'created_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? createdAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is RoutineStep &&
      other.id == id &&
      other.routineId == routineId &&
      other.stepKey == stepKey &&
      other.title == title &&
      other.stepOrder == stepOrder &&
      other.dependsOn == dependsOn &&
      other.conditionCel == conditionCel &&
      other.toolOrPrompt == toolOrPrompt &&
      other.timeoutSec == timeoutSec &&
      other.retryPolicy == retryPolicy &&
      other.onFailure == onFailure &&
      other.createdAt == createdAt;

    @override
    int get hashCode =>
        id.hashCode +
        routineId.hashCode +
        stepKey.hashCode +
        title.hashCode +
        stepOrder.hashCode +
        dependsOn.hashCode +
        conditionCel.hashCode +
        toolOrPrompt.hashCode +
        timeoutSec.hashCode +
        retryPolicy.hashCode +
        onFailure.hashCode +
        createdAt.hashCode;

  factory RoutineStep.fromJson(Map<String, dynamic> json) => _$RoutineStepFromJson(json);

  Map<String, dynamic> toJson() => _$RoutineStepToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum RoutineStepOnFailureEnum {
@JsonValue(r'continue')
continue_(r'continue'),
@JsonValue(r'abort')
abort(r'abort'),
@JsonValue(r'fallback')
fallback(r'fallback');

const RoutineStepOnFailureEnum(this.value);

final String value;

@override
String toString() => value;
}


