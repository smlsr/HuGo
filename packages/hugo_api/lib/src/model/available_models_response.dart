//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/tiered_selectable_model.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'available_models_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class AvailableModelsResponse {
  /// Returns a new [AvailableModelsResponse] instance.
  AvailableModelsResponse({

    required  this.accountId,

    required  this.accountName,

    required  this.accountKind,

    required  this.userId,

    required  this.userDisplayName,

    required  this.teamTokenAvailable,

    required  this.teamByokAvailable,

     this.cloudInferenceEnabled,

     this.personalTokensAllowed,

     this.personalTokensPolicyNote,

    required  this.bifrostBoundaryNote,

    required  this.hugoInference,

    required  this.teamOrg,

    required  this.personalByok,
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


  final AvailableModelsResponseAccountKindEnum accountKind;



  @JsonKey(
    
    name: r'user_id',
    required: true,
    includeIfNull: false,
  )


  final String userId;



  @JsonKey(
    
    name: r'user_display_name',
    required: true,
    includeIfNull: false,
  )


  final String userDisplayName;



  @JsonKey(
    
    name: r'team_token_available',
    required: true,
    includeIfNull: false,
  )


  final bool teamTokenAvailable;



  @JsonKey(
    
    name: r'team_byok_available',
    required: true,
    includeIfNull: false,
  )


  final bool teamByokAvailable;



      /// Whether HuGo Cloud Inference (Bifrost) is enabled by both the account's Plan and Organization policy (`CR-034`).
  @JsonKey(
    
    name: r'cloud_inference_enabled',
    required: false,
    includeIfNull: false,
  )


  final bool? cloudInferenceEnabled;



      /// Whether Personal BYOK tokens are allowed for this user under their active Organization policy (`CR-034`).
  @JsonKey(
    
    name: r'personal_tokens_allowed',
    required: false,
    includeIfNull: false,
  )


  final bool? personalTokensAllowed;



      /// Human-readable explanation when Personal BYOK tokens are disabled by Organization policy.
  @JsonKey(
    
    name: r'personal_tokens_policy_note',
    required: false,
    includeIfNull: false,
  )


  final String? personalTokensPolicyNote;



  @JsonKey(
    
    name: r'bifrost_boundary_note',
    required: true,
    includeIfNull: false,
  )


  final String bifrostBoundaryNote;



  @JsonKey(
    
    name: r'hugo_inference',
    required: true,
    includeIfNull: false,
  )


  final List<TieredSelectableModel> hugoInference;



  @JsonKey(
    
    name: r'team_org',
    required: true,
    includeIfNull: false,
  )


  final List<TieredSelectableModel> teamOrg;



  @JsonKey(
    
    name: r'personal_byok',
    required: true,
    includeIfNull: false,
  )


  final List<TieredSelectableModel> personalByok;





    @override
    bool operator ==(Object other) => identical(this, other) || other is AvailableModelsResponse &&
      other.accountId == accountId &&
      other.accountName == accountName &&
      other.accountKind == accountKind &&
      other.userId == userId &&
      other.userDisplayName == userDisplayName &&
      other.teamTokenAvailable == teamTokenAvailable &&
      other.teamByokAvailable == teamByokAvailable &&
      other.cloudInferenceEnabled == cloudInferenceEnabled &&
      other.personalTokensAllowed == personalTokensAllowed &&
      other.personalTokensPolicyNote == personalTokensPolicyNote &&
      other.bifrostBoundaryNote == bifrostBoundaryNote &&
      other.hugoInference == hugoInference &&
      other.teamOrg == teamOrg &&
      other.personalByok == personalByok;

    @override
    int get hashCode =>
        accountId.hashCode +
        accountName.hashCode +
        accountKind.hashCode +
        userId.hashCode +
        userDisplayName.hashCode +
        teamTokenAvailable.hashCode +
        teamByokAvailable.hashCode +
        cloudInferenceEnabled.hashCode +
        personalTokensAllowed.hashCode +
        personalTokensPolicyNote.hashCode +
        bifrostBoundaryNote.hashCode +
        hugoInference.hashCode +
        teamOrg.hashCode +
        personalByok.hashCode;

  factory AvailableModelsResponse.fromJson(Map<String, dynamic> json) => _$AvailableModelsResponseFromJson(json);

  Map<String, dynamic> toJson() => _$AvailableModelsResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum AvailableModelsResponseAccountKindEnum {
@JsonValue(r'org')
org(r'org'),
@JsonValue(r'personal')
personal(r'personal');

const AvailableModelsResponseAccountKindEnum(this.value);

final String value;

@override
String toString() => value;
}


