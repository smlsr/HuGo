//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/jev_platform_profile_availability.dart';
import 'package:hugo_api/src/model/jev_routing_profile.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'team_jev_config.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class TeamJevConfig {
  /// Returns a new [TeamJevConfig] instance.
  TeamJevConfig({

    required  this.accountId,

    required  this.accountName,

    required  this.accountKind,

    required  this.allowPersonalRoutingProfiles,

    required  this.platformProfilesConfigured,

    required  this.enabledPlatformProfileIds,

     this.defaultProfileId,

    required  this.dipFeeMicros,

    required  this.jevEnabled,

    required  this.platformProfiles,

    required  this.teamProfiles,

    required  this.version,

    required  this.updatedBy,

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


  final TeamJevConfigAccountKindEnum accountKind;



  @JsonKey(
    
    name: r'allow_personal_routing_profiles',
    required: true,
    includeIfNull: false,
  )


  final bool allowPersonalRoutingProfiles;



  @JsonKey(
    
    name: r'platform_profiles_configured',
    required: true,
    includeIfNull: false,
  )


  final bool platformProfilesConfigured;



  @JsonKey(
    
    name: r'enabled_platform_profile_ids',
    required: true,
    includeIfNull: false,
  )


  final List<String> enabledPlatformProfileIds;



  @JsonKey(
    
    name: r'default_profile_id',
    required: false,
    includeIfNull: false,
  )


  final String? defaultProfileId;



  @JsonKey(
    
    name: r'dip_fee_micros',
    required: true,
    includeIfNull: false,
  )


  final int dipFeeMicros;



  @JsonKey(
    
    name: r'jev_enabled',
    required: true,
    includeIfNull: false,
  )


  final bool jevEnabled;



  @JsonKey(
    
    name: r'platform_profiles',
    required: true,
    includeIfNull: false,
  )


  final List<JevPlatformProfileAvailability> platformProfiles;



  @JsonKey(
    
    name: r'team_profiles',
    required: true,
    includeIfNull: false,
  )


  final List<JevRoutingProfile> teamProfiles;



          // minimum: 1
  @JsonKey(
    
    name: r'version',
    required: true,
    includeIfNull: false,
  )


  final int version;



  @JsonKey(
    
    name: r'updated_by',
    required: true,
    includeIfNull: false,
  )


  final String updatedBy;



  @JsonKey(
    
    name: r'updated_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime updatedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is TeamJevConfig &&
      other.accountId == accountId &&
      other.accountName == accountName &&
      other.accountKind == accountKind &&
      other.allowPersonalRoutingProfiles == allowPersonalRoutingProfiles &&
      other.platformProfilesConfigured == platformProfilesConfigured &&
      other.enabledPlatformProfileIds == enabledPlatformProfileIds &&
      other.defaultProfileId == defaultProfileId &&
      other.dipFeeMicros == dipFeeMicros &&
      other.jevEnabled == jevEnabled &&
      other.platformProfiles == platformProfiles &&
      other.teamProfiles == teamProfiles &&
      other.version == version &&
      other.updatedBy == updatedBy &&
      other.updatedAt == updatedAt;

    @override
    int get hashCode =>
        accountId.hashCode +
        accountName.hashCode +
        accountKind.hashCode +
        allowPersonalRoutingProfiles.hashCode +
        platformProfilesConfigured.hashCode +
        enabledPlatformProfileIds.hashCode +
        defaultProfileId.hashCode +
        dipFeeMicros.hashCode +
        jevEnabled.hashCode +
        platformProfiles.hashCode +
        teamProfiles.hashCode +
        version.hashCode +
        updatedBy.hashCode +
        updatedAt.hashCode;

  factory TeamJevConfig.fromJson(Map<String, dynamic> json) => _$TeamJevConfigFromJson(json);

  Map<String, dynamic> toJson() => _$TeamJevConfigToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum TeamJevConfigAccountKindEnum {
@JsonValue(r'org')
org(r'org'),
@JsonValue(r'personal')
personal(r'personal');

const TeamJevConfigAccountKindEnum(this.value);

final String value;

@override
String toString() => value;
}


