//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/showcase_bot.dart';
import 'package:hugo_api/src/model/showcase_routine.dart';
import 'package:hugo_api/src/model/showcase_tool_binding.dart';
import 'package:hugo_api/src/model/showcase_realm.dart';
import 'package:hugo_api/src/model/showcase_channel.dart';
import 'package:hugo_api/src/model/showcase_skill_ref.dart';
import 'package:hugo_api/src/model/showcase_website_copy.dart';
import 'package:hugo_api/src/model/showcase_policy_rule.dart';
import 'package:hugo_api/src/model/showcase_prerequisite.dart';
import 'package:hugo_api/src/model/showcase_outputs.dart';
import 'package:hugo_api/src/model/showcase_variable.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'showcase_template.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ShowcaseTemplate {
  /// Returns a new [ShowcaseTemplate] instance.
  ShowcaseTemplate({

    required  this.id,

    required  this.realm,

    required  this.rank,

    required  this.headline,

    required  this.timeTag,

    required  this.summary,

    required  this.creationModes,

    required  this.integrations,

    required  this.botCount,

    required  this.routineCount,

    required  this.gaps,

    required  this.website,

    required  this.variables,

    required  this.tools,

     this.skills,

    required  this.prerequisites,

    required  this.bots,

     this.channel,

    required  this.routines,

    required  this.policyRules,

    required  this.outputs,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'realm',
    required: true,
    includeIfNull: false,
  )


  final ShowcaseRealm realm;



  @JsonKey(
    
    name: r'rank',
    required: true,
    includeIfNull: false,
  )


  final int rank;



  @JsonKey(
    
    name: r'headline',
    required: true,
    includeIfNull: false,
  )


  final String headline;



  @JsonKey(
    
    name: r'time_tag',
    required: true,
    includeIfNull: false,
  )


  final String timeTag;



  @JsonKey(
    
    name: r'summary',
    required: true,
    includeIfNull: false,
  )


  final String summary;



  @JsonKey(
    
    name: r'creation_modes',
    required: true,
    includeIfNull: false,
  )


  final List<String> creationModes;



  @JsonKey(
    
    name: r'integrations',
    required: true,
    includeIfNull: false,
  )


  final List<String> integrations;



  @JsonKey(
    
    name: r'bot_count',
    required: true,
    includeIfNull: false,
  )


  final int botCount;



  @JsonKey(
    
    name: r'routine_count',
    required: true,
    includeIfNull: false,
  )


  final int routineCount;



  @JsonKey(
    
    name: r'gaps',
    required: true,
    includeIfNull: false,
  )


  final List<String> gaps;



  @JsonKey(
    
    name: r'website',
    required: true,
    includeIfNull: false,
  )


  final ShowcaseWebsiteCopy website;



  @JsonKey(
    
    name: r'variables',
    required: true,
    includeIfNull: false,
  )


  final List<ShowcaseVariable> variables;



  @JsonKey(
    
    name: r'tools',
    required: true,
    includeIfNull: false,
  )


  final List<ShowcaseToolBinding> tools;



  @JsonKey(
    
    name: r'skills',
    required: false,
    includeIfNull: false,
  )


  final List<ShowcaseSkillRef>? skills;



  @JsonKey(
    
    name: r'prerequisites',
    required: true,
    includeIfNull: false,
  )


  final List<ShowcasePrerequisite> prerequisites;



  @JsonKey(
    
    name: r'bots',
    required: true,
    includeIfNull: false,
  )


  final List<ShowcaseBot> bots;



  @JsonKey(
    
    name: r'channel',
    required: false,
    includeIfNull: false,
  )


  final ShowcaseChannel? channel;



  @JsonKey(
    
    name: r'routines',
    required: true,
    includeIfNull: false,
  )


  final List<ShowcaseRoutine> routines;



  @JsonKey(
    
    name: r'policy_rules',
    required: true,
    includeIfNull: false,
  )


  final List<ShowcasePolicyRule> policyRules;



  @JsonKey(
    
    name: r'outputs',
    required: true,
    includeIfNull: false,
  )


  final ShowcaseOutputs outputs;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ShowcaseTemplate &&
      other.id == id &&
      other.realm == realm &&
      other.rank == rank &&
      other.headline == headline &&
      other.timeTag == timeTag &&
      other.summary == summary &&
      other.creationModes == creationModes &&
      other.integrations == integrations &&
      other.botCount == botCount &&
      other.routineCount == routineCount &&
      other.gaps == gaps &&
      other.website == website &&
      other.variables == variables &&
      other.tools == tools &&
      other.skills == skills &&
      other.prerequisites == prerequisites &&
      other.bots == bots &&
      other.channel == channel &&
      other.routines == routines &&
      other.policyRules == policyRules &&
      other.outputs == outputs;

    @override
    int get hashCode =>
        id.hashCode +
        realm.hashCode +
        rank.hashCode +
        headline.hashCode +
        timeTag.hashCode +
        summary.hashCode +
        creationModes.hashCode +
        integrations.hashCode +
        botCount.hashCode +
        routineCount.hashCode +
        gaps.hashCode +
        website.hashCode +
        variables.hashCode +
        tools.hashCode +
        skills.hashCode +
        prerequisites.hashCode +
        bots.hashCode +
        channel.hashCode +
        routines.hashCode +
        policyRules.hashCode +
        outputs.hashCode;

  factory ShowcaseTemplate.fromJson(Map<String, dynamic> json) => _$ShowcaseTemplateFromJson(json);

  Map<String, dynamic> toJson() => _$ShowcaseTemplateToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

