//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/team_byok_key.dart';
import 'package:hugo_api/src/model/team_inference_catalog_model.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'team_inference_config.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class TeamInferenceConfig {
  /// Returns a new [TeamInferenceConfig] instance.
  TeamInferenceConfig({

    required  this.accountId,

    required  this.accountName,

    required  this.accountKind,

    required  this.teamTokenEnabled,

    required  this.teamTokenAvailable,

    required  this.teamByokEnabled,

     this.cloudInferenceEnabled,

     this.allowPersonalByok,

     this.planCloudInferenceEnabled,

     this.planCloudInferenceModels,

    required  this.monthlyBudgetMicros,

    required  this.remainingBudgetMicros,

    required  this.enabledModels,

    required  this.availableCatalogModels,

    required  this.byokKeys,

    required  this.version,

     this.updatedBy,

    required  this.updatedAt,
  });

  @JsonKey(
    
    name: r'account_id',
    required: true,
    includeIfNull: false,
  )


  final String accountId;



  @JsonKey(
    
    name: r'account_name',
    required: true,
    includeIfNull: false,
  )


  final String accountName;



  @JsonKey(
    
    name: r'account_kind',
    required: true,
    includeIfNull: false,
  )


  final TeamInferenceConfigAccountKindEnum accountKind;



  @JsonKey(
    
    name: r'team_token_enabled',
    required: true,
    includeIfNull: false,
  )


  final bool teamTokenEnabled;



  @JsonKey(
    
    name: r'team_token_available',
    required: true,
    includeIfNull: false,
  )


  final bool teamTokenAvailable;



  @JsonKey(
    
    name: r'team_byok_enabled',
    required: true,
    includeIfNull: false,
  )


  final bool teamByokEnabled;



      /// Whether HuGo Cloud Inference (Bifrost) is enabled for this Organization (`CR-034`).
  @JsonKey(
    
    name: r'cloud_inference_enabled',
    required: false,
    includeIfNull: false,
  )


  final bool? cloudInferenceEnabled;



      /// Whether Org members may configure/use Personal BYOK tokens (`CR-034`). When false, members must use company Team BYOK and/or HuGo Cloud Inference.
  @JsonKey(
    
    name: r'allow_personal_byok',
    required: false,
    includeIfNull: false,
  )


  final bool? allowPersonalByok;



      /// Whether the Organization's active subscription plan enables HuGo Cloud Inference (`CR-034`).
  @JsonKey(
    
    name: r'plan_cloud_inference_enabled',
    required: false,
    includeIfNull: false,
  )


  final bool? planCloudInferenceEnabled;



      /// Effective Cloud Inference model IDs permitted by both the Bifrost Router and the Organization's subscription plan (`CR-034`).
  @JsonKey(
    
    name: r'plan_cloud_inference_models',
    required: false,
    includeIfNull: false,
  )


  final List<String>? planCloudInferenceModels;



  @JsonKey(
    
    name: r'monthly_budget_micros',
    required: true,
    includeIfNull: false,
  )


  final int monthlyBudgetMicros;



  @JsonKey(
    
    name: r'remaining_budget_micros',
    required: true,
    includeIfNull: false,
  )


  final int remainingBudgetMicros;



  @JsonKey(
    
    name: r'enabled_models',
    required: true,
    includeIfNull: false,
  )


  final List<String> enabledModels;



  @JsonKey(
    
    name: r'available_catalog_models',
    required: true,
    includeIfNull: false,
  )


  final List<TeamInferenceCatalogModel> availableCatalogModels;



  @JsonKey(
    
    name: r'byok_keys',
    required: true,
    includeIfNull: false,
  )


  final List<TeamByokKey> byokKeys;



  @JsonKey(
    
    name: r'version',
    required: true,
    includeIfNull: false,
  )


  final int version;



  @JsonKey(
    
    name: r'updated_by',
    required: false,
    includeIfNull: false,
  )


  final String? updatedBy;



  @JsonKey(
    
    name: r'updated_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime updatedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is TeamInferenceConfig &&
      other.accountId == accountId &&
      other.accountName == accountName &&
      other.accountKind == accountKind &&
      other.teamTokenEnabled == teamTokenEnabled &&
      other.teamTokenAvailable == teamTokenAvailable &&
      other.teamByokEnabled == teamByokEnabled &&
      other.cloudInferenceEnabled == cloudInferenceEnabled &&
      other.allowPersonalByok == allowPersonalByok &&
      other.planCloudInferenceEnabled == planCloudInferenceEnabled &&
      other.planCloudInferenceModels == planCloudInferenceModels &&
      other.monthlyBudgetMicros == monthlyBudgetMicros &&
      other.remainingBudgetMicros == remainingBudgetMicros &&
      other.enabledModels == enabledModels &&
      other.availableCatalogModels == availableCatalogModels &&
      other.byokKeys == byokKeys &&
      other.version == version &&
      other.updatedBy == updatedBy &&
      other.updatedAt == updatedAt;

    @override
    int get hashCode =>
        accountId.hashCode +
        accountName.hashCode +
        accountKind.hashCode +
        teamTokenEnabled.hashCode +
        teamTokenAvailable.hashCode +
        teamByokEnabled.hashCode +
        cloudInferenceEnabled.hashCode +
        allowPersonalByok.hashCode +
        planCloudInferenceEnabled.hashCode +
        planCloudInferenceModels.hashCode +
        monthlyBudgetMicros.hashCode +
        remainingBudgetMicros.hashCode +
        enabledModels.hashCode +
        availableCatalogModels.hashCode +
        byokKeys.hashCode +
        version.hashCode +
        updatedBy.hashCode +
        updatedAt.hashCode;

  factory TeamInferenceConfig.fromJson(Map<String, dynamic> json) => _$TeamInferenceConfigFromJson(json);

  Map<String, dynamic> toJson() => _$TeamInferenceConfigToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum TeamInferenceConfigAccountKindEnum {
@JsonValue(r'org')
org(r'org'),
@JsonValue(r'personal')
personal(r'personal');

const TeamInferenceConfigAccountKindEnum(this.value);

final String value;

@override
String toString() => value;
}


