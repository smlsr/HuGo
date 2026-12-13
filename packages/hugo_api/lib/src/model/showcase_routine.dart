//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/showcase_step.dart';
import 'package:hugo_api/src/model/showcase_trigger.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'showcase_routine.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ShowcaseRoutine {
  /// Returns a new [ShowcaseRoutine] instance.
  ShowcaseRoutine({

    required  this.key,

    required  this.bot,

    required  this.name,

    required  this.instruction,

     this.model,

    required  this.enabled,

    required  this.rememberItems,

    required  this.retry,

    required  this.workflowMode,

     this.briefingTemplate,

    required  this.triggers,

     this.steps,
  });

  @JsonKey(
    
    name: r'key',
    required: true,
    includeIfNull: false,
  )


  final String key;



  @JsonKey(
    
    name: r'bot',
    required: true,
    includeIfNull: false,
  )


  final String bot;



  @JsonKey(
    
    name: r'name',
    required: true,
    includeIfNull: false,
  )


  final String name;



  @JsonKey(
    
    name: r'instruction',
    required: true,
    includeIfNull: false,
  )


  final String instruction;



  @JsonKey(
    
    name: r'model',
    required: false,
    includeIfNull: false,
  )


  final Map<String, Object?>? model;



  @JsonKey(
    
    name: r'enabled',
    required: true,
    includeIfNull: false,
  )


  final bool enabled;



  @JsonKey(
    
    name: r'remember_items',
    required: true,
    includeIfNull: false,
  )


  final bool rememberItems;



  @JsonKey(
    
    name: r'retry',
    required: true,
    includeIfNull: false,
  )


  final String retry;



  @JsonKey(
    
    name: r'workflow_mode',
    required: true,
    includeIfNull: false,
  )


  final String workflowMode;



  @JsonKey(
    
    name: r'briefing_template',
    required: false,
    includeIfNull: false,
  )


  final String? briefingTemplate;



  @JsonKey(
    
    name: r'triggers',
    required: true,
    includeIfNull: false,
  )


  final List<ShowcaseTrigger> triggers;



  @JsonKey(
    
    name: r'steps',
    required: false,
    includeIfNull: false,
  )


  final List<ShowcaseStep>? steps;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ShowcaseRoutine &&
      other.key == key &&
      other.bot == bot &&
      other.name == name &&
      other.instruction == instruction &&
      other.model == model &&
      other.enabled == enabled &&
      other.rememberItems == rememberItems &&
      other.retry == retry &&
      other.workflowMode == workflowMode &&
      other.briefingTemplate == briefingTemplate &&
      other.triggers == triggers &&
      other.steps == steps;

    @override
    int get hashCode =>
        key.hashCode +
        bot.hashCode +
        name.hashCode +
        instruction.hashCode +
        model.hashCode +
        enabled.hashCode +
        rememberItems.hashCode +
        retry.hashCode +
        workflowMode.hashCode +
        briefingTemplate.hashCode +
        triggers.hashCode +
        steps.hashCode;

  factory ShowcaseRoutine.fromJson(Map<String, dynamic> json) => _$ShowcaseRoutineFromJson(json);

  Map<String, dynamic> toJson() => _$ShowcaseRoutineToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

