//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'put_team_inference_config_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PutTeamInferenceConfigRequest {
  /// Returns a new [PutTeamInferenceConfigRequest] instance.
  PutTeamInferenceConfigRequest({

    required  this.teamTokenEnabled,

    required  this.teamByokEnabled,

     this.cloudInferenceEnabled,

     this.allowPersonalByok,

    required  this.monthlyBudgetMicros,

    required  this.enabledModels,

     this.expectedVersion,
  });

  @JsonKey(
    
    name: r'team_token_enabled',
    required: true,
    includeIfNull: false,
  )


  final bool teamTokenEnabled;



  @JsonKey(
    
    name: r'team_byok_enabled',
    required: true,
    includeIfNull: false,
  )


  final bool teamByokEnabled;



      /// Enable or disable HuGo Cloud Inference (Bifrost) at the Org level (`CR-034`).
  @JsonKey(
    
    name: r'cloud_inference_enabled',
    required: false,
    includeIfNull: false,
  )


  final bool? cloudInferenceEnabled;



      /// Allow (`true`) or disable (`false`) Personal BYOK tokens for Org members (`CR-034`).
  @JsonKey(
    
    name: r'allow_personal_byok',
    required: false,
    includeIfNull: false,
  )


  final bool? allowPersonalByok;



          // minimum: 0
  @JsonKey(
    
    name: r'monthly_budget_micros',
    required: true,
    includeIfNull: false,
  )


  final int monthlyBudgetMicros;



  @JsonKey(
    
    name: r'enabled_models',
    required: true,
    includeIfNull: false,
  )


  final List<String> enabledModels;



          // minimum: 0
  @JsonKey(
    
    name: r'expected_version',
    required: false,
    includeIfNull: false,
  )


  final int? expectedVersion;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PutTeamInferenceConfigRequest &&
      other.teamTokenEnabled == teamTokenEnabled &&
      other.teamByokEnabled == teamByokEnabled &&
      other.cloudInferenceEnabled == cloudInferenceEnabled &&
      other.allowPersonalByok == allowPersonalByok &&
      other.monthlyBudgetMicros == monthlyBudgetMicros &&
      other.enabledModels == enabledModels &&
      other.expectedVersion == expectedVersion;

    @override
    int get hashCode =>
        teamTokenEnabled.hashCode +
        teamByokEnabled.hashCode +
        cloudInferenceEnabled.hashCode +
        allowPersonalByok.hashCode +
        monthlyBudgetMicros.hashCode +
        enabledModels.hashCode +
        expectedVersion.hashCode;

  factory PutTeamInferenceConfigRequest.fromJson(Map<String, dynamic> json) => _$PutTeamInferenceConfigRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PutTeamInferenceConfigRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

