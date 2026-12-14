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


