//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_org.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformOrg {
  /// Returns a new [PlatformOrg] instance.
  PlatformOrg({

    required  this.id,

    required  this.name,

    required  this.slug,

    required  this.kind,

    required  this.planId,

    required  this.memberCount,

    required  this.botCount,

    required  this.ruleCount,

     this.cloudInferenceEnabled,

     this.allowPersonalByok,

     this.planName,

     this.maxSeats,

    required  this.createdAt,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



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
    
    name: r'kind',
    required: true,
    includeIfNull: false,
  )


  final PlatformOrgKindEnum kind;



  @JsonKey(
    
    name: r'plan_id',
    required: true,
    includeIfNull: false,
  )


  final String planId;



          // minimum: 0
  @JsonKey(
    
    name: r'member_count',
    required: true,
    includeIfNull: false,
  )


  final int memberCount;



          // minimum: 0
  @JsonKey(
    
    name: r'bot_count',
    required: true,
    includeIfNull: false,
  )


  final int botCount;



          // minimum: 0
  @JsonKey(
    
    name: r'rule_count',
    required: true,
    includeIfNull: false,
  )


  final int ruleCount;



      /// Whether HuGo Cloud Inference (Bifrost) is enabled at the Org level (`CR-034`, defaults to true).
  @JsonKey(
    
    name: r'cloud_inference_enabled',
    required: false,
    includeIfNull: false,
  )


  final bool? cloudInferenceEnabled;



      /// Whether members of this Org may configure/use Personal BYOK tokens (`CR-034`, defaults to true; when false, members must use company Team BYOK and/or Bifrost).
  @JsonKey(
    
    name: r'allow_personal_byok',
    required: false,
    includeIfNull: false,
  )


  final bool? allowPersonalByok;



      /// Human-readable display name of the assigned subscription plan.
  @JsonKey(
    
    name: r'plan_name',
    required: false,
    includeIfNull: false,
  )


  final String? planName;



      /// Seat limit from the assigned subscription plan.
          // minimum: 0
  @JsonKey(
    
    name: r'max_seats',
    required: false,
    includeIfNull: false,
  )


  final int? maxSeats;



  @JsonKey(
    
    name: r'created_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime createdAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformOrg &&
      other.id == id &&
      other.name == name &&
      other.slug == slug &&
      other.kind == kind &&
      other.planId == planId &&
      other.memberCount == memberCount &&
      other.botCount == botCount &&
      other.ruleCount == ruleCount &&
      other.cloudInferenceEnabled == cloudInferenceEnabled &&
      other.allowPersonalByok == allowPersonalByok &&
      other.planName == planName &&
      other.maxSeats == maxSeats &&
      other.createdAt == createdAt;

    @override
    int get hashCode =>
        id.hashCode +
        name.hashCode +
        slug.hashCode +
        kind.hashCode +
        planId.hashCode +
        memberCount.hashCode +
        botCount.hashCode +
        ruleCount.hashCode +
        cloudInferenceEnabled.hashCode +
        allowPersonalByok.hashCode +
        planName.hashCode +
        maxSeats.hashCode +
        createdAt.hashCode;

  factory PlatformOrg.fromJson(Map<String, dynamic> json) => _$PlatformOrgFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformOrgToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum PlatformOrgKindEnum {
@JsonValue(r'personal')
personal(r'personal'),
@JsonValue(r'org')
org(r'org');

const PlatformOrgKindEnum(this.value);

final String value;

@override
String toString() => value;
}


