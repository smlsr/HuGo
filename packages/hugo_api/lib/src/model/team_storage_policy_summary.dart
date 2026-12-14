//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'team_storage_policy_summary.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class TeamStoragePolicySummary {
  /// Returns a new [TeamStoragePolicySummary] instance.
  TeamStoragePolicySummary({

    required  this.scope,

    required  this.portalRoute,

    required  this.orgMemberUserSettingsVisible,

    required  this.individualUserSettingsVisible,

    required  this.summary,
  });

  @JsonKey(
    
    name: r'scope',
    required: true,
    includeIfNull: false,
  )


  final TeamStoragePolicySummaryScopeEnum scope;



  @JsonKey(
    
    name: r'portal_route',
    required: true,
    includeIfNull: false,
  )


  final String portalRoute;



  @JsonKey(
    
    name: r'org_member_user_settings_visible',
    required: true,
    includeIfNull: false,
  )


  final bool orgMemberUserSettingsVisible;



  @JsonKey(
    
    name: r'individual_user_settings_visible',
    required: true,
    includeIfNull: false,
  )


  final bool individualUserSettingsVisible;



  @JsonKey(
    
    name: r'summary',
    required: true,
    includeIfNull: false,
  )


  final String summary;





    @override
    bool operator ==(Object other) => identical(this, other) || other is TeamStoragePolicySummary &&
      other.scope == scope &&
      other.portalRoute == portalRoute &&
      other.orgMemberUserSettingsVisible == orgMemberUserSettingsVisible &&
      other.individualUserSettingsVisible == individualUserSettingsVisible &&
      other.summary == summary;

    @override
    int get hashCode =>
        scope.hashCode +
        portalRoute.hashCode +
        orgMemberUserSettingsVisible.hashCode +
        individualUserSettingsVisible.hashCode +
        summary.hashCode;

  factory TeamStoragePolicySummary.fromJson(Map<String, dynamic> json) => _$TeamStoragePolicySummaryFromJson(json);

  Map<String, dynamic> toJson() => _$TeamStoragePolicySummaryToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum TeamStoragePolicySummaryScopeEnum {
@JsonValue(r'team_org_portal')
teamOrgPortal(r'team_org_portal');

const TeamStoragePolicySummaryScopeEnum(this.value);

final String value;

@override
String toString() => value;
}


