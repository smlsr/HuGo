//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/model_routing_mode.dart';
import 'package:hugo_api/src/model/model_reasoning_effort.dart';
import 'package:hugo_api/src/model/model_lock_mode.dart';
import 'package:hugo_api/src/model/model_cost_tier.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'put_account_model_policy_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PutAccountModelPolicyRequest {
  /// Returns a new [PutAccountModelPolicyRequest] instance.
  PutAccountModelPolicyRequest({

     this.botId,

     this.roleName,

    required  this.lockMode,

     this.allowedModes,

     this.lockedProfileId,

     this.defaultCloudModel,

     this.allowedCloudModels,

     this.allowedLocalProviders,

     this.allowLocalByok,

     this.allowCustomProfileText,

     this.maxReasoningEffort,

     this.maxCostTier,

     this.version,
  });

  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



  @JsonKey(
    
    name: r'role_name',
    required: false,
    includeIfNull: false,
  )


  final String? roleName;



  @JsonKey(
    
    name: r'lock_mode',
    required: true,
    includeIfNull: false,
  )


  final ModelLockMode lockMode;



  @JsonKey(
    
    name: r'allowed_modes',
    required: false,
    includeIfNull: false,
  )


  final List<ModelRoutingMode>? allowedModes;



  @JsonKey(
    
    name: r'locked_profile_id',
    required: false,
    includeIfNull: false,
  )


  final String? lockedProfileId;



  @JsonKey(
    
    name: r'default_cloud_model',
    required: false,
    includeIfNull: false,
  )


  final String? defaultCloudModel;



  @JsonKey(
    
    name: r'allowed_cloud_models',
    required: false,
    includeIfNull: false,
  )


  final List<String>? allowedCloudModels;



  @JsonKey(
    
    name: r'allowed_local_providers',
    required: false,
    includeIfNull: false,
  )


  final List<String>? allowedLocalProviders;



  @JsonKey(
    
    name: r'allow_local_byok',
    required: false,
    includeIfNull: false,
  )


  final bool? allowLocalByok;



  @JsonKey(
    
    name: r'allow_custom_profile_text',
    required: false,
    includeIfNull: false,
  )


  final bool? allowCustomProfileText;



  @JsonKey(
    
    name: r'max_reasoning_effort',
    required: false,
    includeIfNull: false,
  )


  final ModelReasoningEffort? maxReasoningEffort;



  @JsonKey(
    
    name: r'max_cost_tier',
    required: false,
    includeIfNull: false,
  )


  final ModelCostTier? maxCostTier;



  @JsonKey(
    
    name: r'version',
    required: false,
    includeIfNull: false,
  )


  final int? version;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PutAccountModelPolicyRequest &&
      other.botId == botId &&
      other.roleName == roleName &&
      other.lockMode == lockMode &&
      other.allowedModes == allowedModes &&
      other.lockedProfileId == lockedProfileId &&
      other.defaultCloudModel == defaultCloudModel &&
      other.allowedCloudModels == allowedCloudModels &&
      other.allowedLocalProviders == allowedLocalProviders &&
      other.allowLocalByok == allowLocalByok &&
      other.allowCustomProfileText == allowCustomProfileText &&
      other.maxReasoningEffort == maxReasoningEffort &&
      other.maxCostTier == maxCostTier &&
      other.version == version;

    @override
    int get hashCode =>
        botId.hashCode +
        roleName.hashCode +
        lockMode.hashCode +
        allowedModes.hashCode +
        lockedProfileId.hashCode +
        defaultCloudModel.hashCode +
        allowedCloudModels.hashCode +
        allowedLocalProviders.hashCode +
        allowLocalByok.hashCode +
        allowCustomProfileText.hashCode +
        maxReasoningEffort.hashCode +
        maxCostTier.hashCode +
        version.hashCode;

  factory PutAccountModelPolicyRequest.fromJson(Map<String, dynamic> json) => _$PutAccountModelPolicyRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PutAccountModelPolicyRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

