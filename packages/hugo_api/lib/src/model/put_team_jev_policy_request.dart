//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'put_team_jev_policy_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PutTeamJevPolicyRequest {
  /// Returns a new [PutTeamJevPolicyRequest] instance.
  PutTeamJevPolicyRequest({

    required  this.allowPersonalRoutingProfiles,

    required  this.enabledPlatformProfileIds,

     this.defaultProfileId,

     this.expectedVersion,
  });

  @JsonKey(
    
    name: r'allow_personal_routing_profiles',
    required: true,
    includeIfNull: false,
  )


  final bool allowPersonalRoutingProfiles;



  @JsonKey(
    
    name: r'enabled_platform_profile_ids',
    required: true,
    includeIfNull: false,
  )


  final List<String> enabledPlatformProfileIds;



      /// Optional ULID of the default JEV routing profile for the Team (empty string clears default).
  @JsonKey(
    
    name: r'default_profile_id',
    required: false,
    includeIfNull: false,
  )


  final String? defaultProfileId;



          // minimum: 1
  @JsonKey(
    
    name: r'expected_version',
    required: false,
    includeIfNull: false,
  )


  final int? expectedVersion;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PutTeamJevPolicyRequest &&
      other.allowPersonalRoutingProfiles == allowPersonalRoutingProfiles &&
      other.enabledPlatformProfileIds == enabledPlatformProfileIds &&
      other.defaultProfileId == defaultProfileId &&
      other.expectedVersion == expectedVersion;

    @override
    int get hashCode =>
        allowPersonalRoutingProfiles.hashCode +
        enabledPlatformProfileIds.hashCode +
        defaultProfileId.hashCode +
        expectedVersion.hashCode;

  factory PutTeamJevPolicyRequest.fromJson(Map<String, dynamic> json) => _$PutTeamJevPolicyRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PutTeamJevPolicyRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

