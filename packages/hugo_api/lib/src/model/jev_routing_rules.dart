//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'jev_routing_rules.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class JevRoutingRules {
  /// Returns a new [JevRoutingRules] instance.
  JevRoutingRules({

     this.preferByok,

     this.preferToolsModel,

     this.preferReasoningModel,

     this.systemHint,
  });

      /// Prefer eligible Team BYOK or Personal BYOK models when quality/cost scores tie.
  @JsonKey(
    
    name: r'prefer_byok',
    required: false,
    includeIfNull: false,
  )


  final bool? preferByok;



      /// Prefer models with tool-calling support when tool cues are detected.
  @JsonKey(
    
    name: r'prefer_tools_model',
    required: false,
    includeIfNull: false,
  )


  final bool? preferToolsModel;



      /// Prefer higher-reasoning models when multi-step architecture or debugging cues are detected.
  @JsonKey(
    
    name: r'prefer_reasoning_model',
    required: false,
    includeIfNull: false,
  )


  final bool? preferReasoningModel;



      /// Short operator/team/user routing guidance for classifier tie-breaking.
  @JsonKey(
    
    name: r'system_hint',
    required: false,
    includeIfNull: false,
  )


  final String? systemHint;





    @override
    bool operator ==(Object other) => identical(this, other) || other is JevRoutingRules &&
      other.preferByok == preferByok &&
      other.preferToolsModel == preferToolsModel &&
      other.preferReasoningModel == preferReasoningModel &&
      other.systemHint == systemHint;

    @override
    int get hashCode =>
        preferByok.hashCode +
        preferToolsModel.hashCode +
        preferReasoningModel.hashCode +
        systemHint.hashCode;

  factory JevRoutingRules.fromJson(Map<String, dynamic> json) => _$JevRoutingRulesFromJson(json);

  Map<String, dynamic> toJson() => _$JevRoutingRulesToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

