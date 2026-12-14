// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'team_prompts_policy_summary.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$TeamPromptsPolicySummaryCWProxy {
  TeamPromptsPolicySummary scope(TeamPromptsPolicySummaryScopeEnum scope);

  TeamPromptsPolicySummary orgMemberAccess(bool orgMemberAccess);

  TeamPromptsPolicySummary individualAndAdminAccess(
    bool individualAndAdminAccess,
  );

  TeamPromptsPolicySummary summary(String summary);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `TeamPromptsPolicySummary(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// TeamPromptsPolicySummary(...).copyWith(id: 12, name: "My name")
  /// ````
  TeamPromptsPolicySummary call({
    TeamPromptsPolicySummaryScopeEnum scope,
    bool orgMemberAccess,
    bool individualAndAdminAccess,
    String summary,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfTeamPromptsPolicySummary.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfTeamPromptsPolicySummary.copyWith.fieldName(...)`
class _$TeamPromptsPolicySummaryCWProxyImpl
    implements _$TeamPromptsPolicySummaryCWProxy {
  const _$TeamPromptsPolicySummaryCWProxyImpl(this._value);

  final TeamPromptsPolicySummary _value;

  @override
  TeamPromptsPolicySummary scope(TeamPromptsPolicySummaryScopeEnum scope) =>
      this(scope: scope);

  @override
  TeamPromptsPolicySummary orgMemberAccess(bool orgMemberAccess) =>
      this(orgMemberAccess: orgMemberAccess);

  @override
  TeamPromptsPolicySummary individualAndAdminAccess(
    bool individualAndAdminAccess,
  ) => this(individualAndAdminAccess: individualAndAdminAccess);

  @override
  TeamPromptsPolicySummary summary(String summary) => this(summary: summary);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `TeamPromptsPolicySummary(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// TeamPromptsPolicySummary(...).copyWith(id: 12, name: "My name")
  /// ````
  TeamPromptsPolicySummary call({
    Object? scope = const $CopyWithPlaceholder(),
    Object? orgMemberAccess = const $CopyWithPlaceholder(),
    Object? individualAndAdminAccess = const $CopyWithPlaceholder(),
    Object? summary = const $CopyWithPlaceholder(),
  }) {
    return TeamPromptsPolicySummary(
      scope: scope == const $CopyWithPlaceholder()
          ? _value.scope
          // ignore: cast_nullable_to_non_nullable
          : scope as TeamPromptsPolicySummaryScopeEnum,
      orgMemberAccess: orgMemberAccess == const $CopyWithPlaceholder()
          ? _value.orgMemberAccess
          // ignore: cast_nullable_to_non_nullable
          : orgMemberAccess as bool,
      individualAndAdminAccess:
          individualAndAdminAccess == const $CopyWithPlaceholder()
          ? _value.individualAndAdminAccess
          // ignore: cast_nullable_to_non_nullable
          : individualAndAdminAccess as bool,
      summary: summary == const $CopyWithPlaceholder()
          ? _value.summary
          // ignore: cast_nullable_to_non_nullable
          : summary as String,
    );
  }
}

extension $TeamPromptsPolicySummaryCopyWith on TeamPromptsPolicySummary {
  /// Returns a callable class that can be used as follows: `instanceOfTeamPromptsPolicySummary.copyWith(...)` or like so:`instanceOfTeamPromptsPolicySummary.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$TeamPromptsPolicySummaryCWProxy get copyWith =>
      _$TeamPromptsPolicySummaryCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

TeamPromptsPolicySummary _$TeamPromptsPolicySummaryFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'TeamPromptsPolicySummary',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'scope',
        'org_member_access',
        'individual_and_admin_access',
        'summary',
      ],
    );
    final val = TeamPromptsPolicySummary(
      scope: $checkedConvert(
        'scope',
        (v) => $enumDecode(_$TeamPromptsPolicySummaryScopeEnumEnumMap, v),
      ),
      orgMemberAccess: $checkedConvert('org_member_access', (v) => v as bool),
      individualAndAdminAccess: $checkedConvert(
        'individual_and_admin_access',
        (v) => v as bool,
      ),
      summary: $checkedConvert('summary', (v) => v as String),
    );
    return val;
  },
  fieldKeyMap: const {
    'orgMemberAccess': 'org_member_access',
    'individualAndAdminAccess': 'individual_and_admin_access',
  },
);

Map<String, dynamic> _$TeamPromptsPolicySummaryToJson(
  TeamPromptsPolicySummary instance,
) => <String, dynamic>{
  'scope': _$TeamPromptsPolicySummaryScopeEnumEnumMap[instance.scope]!,
  'org_member_access': instance.orgMemberAccess,
  'individual_and_admin_access': instance.individualAndAdminAccess,
  'summary': instance.summary,
};

const _$TeamPromptsPolicySummaryScopeEnumEnumMap = {
  TeamPromptsPolicySummaryScopeEnum.platformManaged: 'platform_managed',
};
