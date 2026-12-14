//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'team_prompts_policy_summary.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class TeamPromptsPolicySummary {
  /// Returns a new [TeamPromptsPolicySummary] instance.
  TeamPromptsPolicySummary({

    required  this.scope,

    required  this.orgMemberAccess,

    required  this.individualAndAdminAccess,

    required  this.summary,
  });

  @JsonKey(
    
    name: r'scope',
    required: true,
    includeIfNull: false,
  )


  final TeamPromptsPolicySummaryScopeEnum scope;



  @JsonKey(
    
    name: r'org_member_access',
    required: true,
    includeIfNull: false,
  )


  final bool orgMemberAccess;



  @JsonKey(
    
    name: r'individual_and_admin_access',
    required: true,
    includeIfNull: false,
  )


  final bool individualAndAdminAccess;



  @JsonKey(
    
    name: r'summary',
    required: true,
    includeIfNull: false,
  )


  final String summary;





    @override
    bool operator ==(Object other) => identical(this, other) || other is TeamPromptsPolicySummary &&
      other.scope == scope &&
      other.orgMemberAccess == orgMemberAccess &&
      other.individualAndAdminAccess == individualAndAdminAccess &&
      other.summary == summary;

    @override
    int get hashCode =>
        scope.hashCode +
        orgMemberAccess.hashCode +
        individualAndAdminAccess.hashCode +
        summary.hashCode;

  factory TeamPromptsPolicySummary.fromJson(Map<String, dynamic> json) => _$TeamPromptsPolicySummaryFromJson(json);

  Map<String, dynamic> toJson() => _$TeamPromptsPolicySummaryToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum TeamPromptsPolicySummaryScopeEnum {
@JsonValue(r'platform_managed')
platformManaged(r'platform_managed');

const TeamPromptsPolicySummaryScopeEnum(this.value);

final String value;

@override
String toString() => value;
}


