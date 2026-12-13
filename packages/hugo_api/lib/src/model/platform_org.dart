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


