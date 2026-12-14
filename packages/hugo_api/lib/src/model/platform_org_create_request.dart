//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_org_create_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformOrgCreateRequest {
  /// Returns a new [PlatformOrgCreateRequest] instance.
  PlatformOrgCreateRequest({

    required  this.name,

    required  this.slug,

     this.planId,

     this.kind,

     this.ownerEmail,

     this.ownerUserId,

     this.cloudInferenceEnabled,

     this.allowPersonalByok,
  });

  @JsonKey(
    
    name: r'name',
    required: true,
    includeIfNull: false,
  )


  final String name;



  @JsonKey(
    
    name: r'slug',
    required: true,
    includeIfNull: false,
  )


  final String slug;



  @JsonKey(
    
    name: r'plan_id',
    required: false,
    includeIfNull: false,
  )


  final String? planId;



  @JsonKey(
    
    name: r'kind',
    required: false,
    includeIfNull: false,
  )


  final PlatformOrgCreateRequestKindEnum? kind;



  @JsonKey(
    
    name: r'owner_email',
    required: false,
    includeIfNull: false,
  )


  final String? ownerEmail;



  @JsonKey(
    
    name: r'owner_user_id',
    required: false,
    includeIfNull: false,
  )


  final String? ownerUserId;



      /// Initial Org-level Cloud Inference (Bifrost) toggle (`CR-034`, defaults to true).
  @JsonKey(
    
    name: r'cloud_inference_enabled',
    required: false,
    includeIfNull: false,
  )


  final bool? cloudInferenceEnabled;



      /// Initial Org-level Personal BYOK token permission (`CR-034`, defaults to true).
  @JsonKey(
    
    name: r'allow_personal_byok',
    required: false,
    includeIfNull: false,
  )


  final bool? allowPersonalByok;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformOrgCreateRequest &&
      other.name == name &&
      other.slug == slug &&
      other.planId == planId &&
      other.kind == kind &&
      other.ownerEmail == ownerEmail &&
      other.ownerUserId == ownerUserId &&
      other.cloudInferenceEnabled == cloudInferenceEnabled &&
      other.allowPersonalByok == allowPersonalByok;

    @override
    int get hashCode =>
        name.hashCode +
        slug.hashCode +
        planId.hashCode +
        kind.hashCode +
        ownerEmail.hashCode +
        ownerUserId.hashCode +
        cloudInferenceEnabled.hashCode +
        allowPersonalByok.hashCode;

  factory PlatformOrgCreateRequest.fromJson(Map<String, dynamic> json) => _$PlatformOrgCreateRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformOrgCreateRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum PlatformOrgCreateRequestKindEnum {
@JsonValue(r'org')
org(r'org'),
@JsonValue(r'personal')
personal(r'personal');

const PlatformOrgCreateRequestKindEnum(this.value);

final String value;

@override
String toString() => value;
}


