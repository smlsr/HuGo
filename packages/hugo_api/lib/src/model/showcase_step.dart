//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'showcase_step.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ShowcaseStep {
  /// Returns a new [ShowcaseStep] instance.
  ShowcaseStep({

    required  this.stepKey,

    required  this.title,

    required  this.dependsOn,

     this.conditionCel,

    required  this.toolOrPrompt,

    required  this.timeoutSec,

     this.retryPolicy,

    required  this.onFailure,
  });

  @JsonKey(
    
    name: r'step_key',
    required: true,
    includeIfNull: false,
  )


  final String stepKey;



  @JsonKey(
    
    name: r'title',
    required: true,
    includeIfNull: false,
  )


  final String title;



  @JsonKey(
    
    name: r'depends_on',
    required: true,
    includeIfNull: false,
  )


  final List<String> dependsOn;



  @JsonKey(
    
    name: r'condition_cel',
    required: false,
    includeIfNull: false,
  )


  final String? conditionCel;



  @JsonKey(
    
    name: r'tool_or_prompt',
    required: true,
    includeIfNull: false,
  )


  final Map<String, Object?> toolOrPrompt;



  @JsonKey(
    
    name: r'timeout_sec',
    required: true,
    includeIfNull: false,
  )


  final int timeoutSec;



  @JsonKey(
    
    name: r'retry_policy',
    required: false,
    includeIfNull: false,
  )


  final Map<String, Object?>? retryPolicy;



  @JsonKey(
    
    name: r'on_failure',
    required: true,
    includeIfNull: false,
  )


  final String onFailure;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ShowcaseStep &&
      other.stepKey == stepKey &&
      other.title == title &&
      other.dependsOn == dependsOn &&
      other.conditionCel == conditionCel &&
      other.toolOrPrompt == toolOrPrompt &&
      other.timeoutSec == timeoutSec &&
      other.retryPolicy == retryPolicy &&
      other.onFailure == onFailure;

    @override
    int get hashCode =>
        stepKey.hashCode +
        title.hashCode +
        dependsOn.hashCode +
        conditionCel.hashCode +
        toolOrPrompt.hashCode +
        timeoutSec.hashCode +
        retryPolicy.hashCode +
        onFailure.hashCode;

  factory ShowcaseStep.fromJson(Map<String, dynamic> json) => _$ShowcaseStepFromJson(json);

  Map<String, dynamic> toJson() => _$ShowcaseStepToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

