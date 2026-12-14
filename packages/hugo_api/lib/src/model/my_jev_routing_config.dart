//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/jev_routing_profile.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'my_jev_routing_config.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class MyJevRoutingConfig {
  /// Returns a new [MyJevRoutingConfig] instance.
  MyJevRoutingConfig({

    required  this.accountId,

    required  this.accountName,

    required  this.accountKind,

    required  this.userId,

    required  this.userDisplayName,

    required  this.canManagePersonalProfiles,

    required  this.personalProfilesPolicyNotice,

    required  this.jevEnabled,

    required  this.dipFeeMicros,

    required  this.platformProfiles,

    required  this.teamProfiles,

    required  this.personalProfiles,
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


  final MyJevRoutingConfigAccountKindEnum accountKind;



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
    
    name: r'can_manage_personal_profiles',
    required: true,
    includeIfNull: false,
  )


  final bool canManagePersonalProfiles;



  @JsonKey(
    
    name: r'personal_profiles_policy_notice',
    required: true,
    includeIfNull: false,
  )


  final String personalProfilesPolicyNotice;



  @JsonKey(
    
    name: r'jev_enabled',
    required: true,
    includeIfNull: false,
  )


  final bool jevEnabled;



  @JsonKey(
    
    name: r'dip_fee_micros',
    required: true,
    includeIfNull: false,
  )


  final int dipFeeMicros;



  @JsonKey(
    
    name: r'platform_profiles',
    required: true,
    includeIfNull: false,
  )


  final List<JevRoutingProfile> platformProfiles;



  @JsonKey(
    
    name: r'team_profiles',
    required: true,
    includeIfNull: false,
  )


  final List<JevRoutingProfile> teamProfiles;



  @JsonKey(
    
    name: r'personal_profiles',
    required: true,
    includeIfNull: false,
  )


  final List<JevRoutingProfile> personalProfiles;





    @override
    bool operator ==(Object other) => identical(this, other) || other is MyJevRoutingConfig &&
      other.accountId == accountId &&
      other.accountName == accountName &&
      other.accountKind == accountKind &&
      other.userId == userId &&
      other.userDisplayName == userDisplayName &&
      other.canManagePersonalProfiles == canManagePersonalProfiles &&
      other.personalProfilesPolicyNotice == personalProfilesPolicyNotice &&
      other.jevEnabled == jevEnabled &&
      other.dipFeeMicros == dipFeeMicros &&
      other.platformProfiles == platformProfiles &&
      other.teamProfiles == teamProfiles &&
      other.personalProfiles == personalProfiles;

    @override
    int get hashCode =>
        accountId.hashCode +
        accountName.hashCode +
        accountKind.hashCode +
        userId.hashCode +
        userDisplayName.hashCode +
        canManagePersonalProfiles.hashCode +
        personalProfilesPolicyNotice.hashCode +
        jevEnabled.hashCode +
        dipFeeMicros.hashCode +
        platformProfiles.hashCode +
        teamProfiles.hashCode +
        personalProfiles.hashCode;

  factory MyJevRoutingConfig.fromJson(Map<String, dynamic> json) => _$MyJevRoutingConfigFromJson(json);

  Map<String, dynamic> toJson() => _$MyJevRoutingConfigToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum MyJevRoutingConfigAccountKindEnum {
@JsonValue(r'org')
org(r'org'),
@JsonValue(r'personal')
personal(r'personal');

const MyJevRoutingConfigAccountKindEnum(this.value);

final String value;

@override
String toString() => value;
}


