//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/showcase_tool_binding.dart';
import 'package:hugo_api/src/model/showcase_realm.dart';
import 'package:hugo_api/src/model/showcase_prerequisite.dart';
import 'package:hugo_api/src/model/showcase_plan_step.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'showcase_plan.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ShowcasePlan {
  /// Returns a new [ShowcasePlan] instance.
  ShowcasePlan({

    required  this.templateId,

    required  this.realm,

    required  this.headline,

    required  this.variables,

    required  this.prerequisites,

    required  this.tools,

    required  this.steps,

    required  this.gaps,
  });

  @JsonKey(
    
    name: r'template_id',
    required: true,
    includeIfNull: false,
  )


  final String templateId;



  @JsonKey(
    
    name: r'realm',
    required: true,
    includeIfNull: false,
  )


  final ShowcaseRealm realm;



  @JsonKey(
    
    name: r'headline',
    required: true,
    includeIfNull: false,
  )


  final String headline;



  @JsonKey(
    
    name: r'variables',
    required: true,
    includeIfNull: false,
  )


  final Map<String, Object?> variables;



  @JsonKey(
    
    name: r'prerequisites',
    required: true,
    includeIfNull: false,
  )


  final List<ShowcasePrerequisite> prerequisites;



  @JsonKey(
    
    name: r'tools',
    required: true,
    includeIfNull: false,
  )


  final List<ShowcaseToolBinding> tools;



  @JsonKey(
    
    name: r'steps',
    required: true,
    includeIfNull: false,
  )


  final List<ShowcasePlanStep> steps;



  @JsonKey(
    
    name: r'gaps',
    required: true,
    includeIfNull: false,
  )


  final List<String> gaps;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ShowcasePlan &&
      other.templateId == templateId &&
      other.realm == realm &&
      other.headline == headline &&
      other.variables == variables &&
      other.prerequisites == prerequisites &&
      other.tools == tools &&
      other.steps == steps &&
      other.gaps == gaps;

    @override
    int get hashCode =>
        templateId.hashCode +
        realm.hashCode +
        headline.hashCode +
        variables.hashCode +
        prerequisites.hashCode +
        tools.hashCode +
        steps.hashCode +
        gaps.hashCode;

  factory ShowcasePlan.fromJson(Map<String, dynamic> json) => _$ShowcasePlanFromJson(json);

  Map<String, dynamic> toJson() => _$ShowcasePlanToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

