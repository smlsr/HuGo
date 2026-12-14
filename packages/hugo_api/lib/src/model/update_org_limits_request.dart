//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/per_member_limits.dart';
import 'package:hugo_api/src/model/aggregate_team_limits.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'update_org_limits_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class UpdateOrgLimitsRequest {
  /// Returns a new [UpdateOrgLimitsRequest] instance.
  UpdateOrgLimitsRequest({

     this.reason,

     this.perMemberLimits,

     this.aggregateTeamLimits,
  });

  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;



  @JsonKey(
    
    name: r'per_member_limits',
    required: false,
    includeIfNull: false,
  )


  final PerMemberLimits? perMemberLimits;



  @JsonKey(
    
    name: r'aggregate_team_limits',
    required: false,
    includeIfNull: false,
  )


  final AggregateTeamLimits? aggregateTeamLimits;





    @override
    bool operator ==(Object other) => identical(this, other) || other is UpdateOrgLimitsRequest &&
      other.reason == reason &&
      other.perMemberLimits == perMemberLimits &&
      other.aggregateTeamLimits == aggregateTeamLimits;

    @override
    int get hashCode =>
        reason.hashCode +
        perMemberLimits.hashCode +
        aggregateTeamLimits.hashCode;

  factory UpdateOrgLimitsRequest.fromJson(Map<String, dynamic> json) => _$UpdateOrgLimitsRequestFromJson(json);

  Map<String, dynamic> toJson() => _$UpdateOrgLimitsRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

