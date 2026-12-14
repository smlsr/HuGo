// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'team_storage_policy_summary.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$TeamStoragePolicySummaryCWProxy {
  TeamStoragePolicySummary scope(TeamStoragePolicySummaryScopeEnum scope);

  TeamStoragePolicySummary portalRoute(String portalRoute);

  TeamStoragePolicySummary orgMemberUserSettingsVisible(
    bool orgMemberUserSettingsVisible,
  );

  TeamStoragePolicySummary individualUserSettingsVisible(
    bool individualUserSettingsVisible,
  );

  TeamStoragePolicySummary summary(String summary);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `TeamStoragePolicySummary(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// TeamStoragePolicySummary(...).copyWith(id: 12, name: "My name")
  /// ````
  TeamStoragePolicySummary call({
    TeamStoragePolicySummaryScopeEnum scope,
    String portalRoute,
    bool orgMemberUserSettingsVisible,
    bool individualUserSettingsVisible,
    String summary,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfTeamStoragePolicySummary.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfTeamStoragePolicySummary.copyWith.fieldName(...)`
class _$TeamStoragePolicySummaryCWProxyImpl
    implements _$TeamStoragePolicySummaryCWProxy {
  const _$TeamStoragePolicySummaryCWProxyImpl(this._value);

  final TeamStoragePolicySummary _value;

  @override
  TeamStoragePolicySummary scope(TeamStoragePolicySummaryScopeEnum scope) =>
      this(scope: scope);

  @override
  TeamStoragePolicySummary portalRoute(String portalRoute) =>
      this(portalRoute: portalRoute);

  @override
  TeamStoragePolicySummary orgMemberUserSettingsVisible(
    bool orgMemberUserSettingsVisible,
  ) => this(orgMemberUserSettingsVisible: orgMemberUserSettingsVisible);

  @override
  TeamStoragePolicySummary individualUserSettingsVisible(
    bool individualUserSettingsVisible,
  ) => this(individualUserSettingsVisible: individualUserSettingsVisible);

  @override
  TeamStoragePolicySummary summary(String summary) => this(summary: summary);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `TeamStoragePolicySummary(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// TeamStoragePolicySummary(...).copyWith(id: 12, name: "My name")
  /// ````
  TeamStoragePolicySummary call({
    Object? scope = const $CopyWithPlaceholder(),
    Object? portalRoute = const $CopyWithPlaceholder(),
    Object? orgMemberUserSettingsVisible = const $CopyWithPlaceholder(),
    Object? individualUserSettingsVisible = const $CopyWithPlaceholder(),
    Object? summary = const $CopyWithPlaceholder(),
  }) {
    return TeamStoragePolicySummary(
      scope: scope == const $CopyWithPlaceholder()
          ? _value.scope
          // ignore: cast_nullable_to_non_nullable
          : scope as TeamStoragePolicySummaryScopeEnum,
      portalRoute: portalRoute == const $CopyWithPlaceholder()
          ? _value.portalRoute
          // ignore: cast_nullable_to_non_nullable
          : portalRoute as String,
      orgMemberUserSettingsVisible:
          orgMemberUserSettingsVisible == const $CopyWithPlaceholder()
          ? _value.orgMemberUserSettingsVisible
          // ignore: cast_nullable_to_non_nullable
          : orgMemberUserSettingsVisible as bool,
      individualUserSettingsVisible:
          individualUserSettingsVisible == const $CopyWithPlaceholder()
          ? _value.individualUserSettingsVisible
          // ignore: cast_nullable_to_non_nullable
          : individualUserSettingsVisible as bool,
      summary: summary == const $CopyWithPlaceholder()
          ? _value.summary
          // ignore: cast_nullable_to_non_nullable
          : summary as String,
    );
  }
}

extension $TeamStoragePolicySummaryCopyWith on TeamStoragePolicySummary {
  /// Returns a callable class that can be used as follows: `instanceOfTeamStoragePolicySummary.copyWith(...)` or like so:`instanceOfTeamStoragePolicySummary.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$TeamStoragePolicySummaryCWProxy get copyWith =>
      _$TeamStoragePolicySummaryCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

TeamStoragePolicySummary _$TeamStoragePolicySummaryFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'TeamStoragePolicySummary',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'scope',
        'portal_route',
        'org_member_user_settings_visible',
        'individual_user_settings_visible',
        'summary',
      ],
    );
    final val = TeamStoragePolicySummary(
      scope: $checkedConvert(
        'scope',
        (v) => $enumDecode(_$TeamStoragePolicySummaryScopeEnumEnumMap, v),
      ),
      portalRoute: $checkedConvert('portal_route', (v) => v as String),
      orgMemberUserSettingsVisible: $checkedConvert(
        'org_member_user_settings_visible',
        (v) => v as bool,
      ),
      individualUserSettingsVisible: $checkedConvert(
        'individual_user_settings_visible',
        (v) => v as bool,
      ),
      summary: $checkedConvert('summary', (v) => v as String),
    );
    return val;
  },
  fieldKeyMap: const {
    'portalRoute': 'portal_route',
    'orgMemberUserSettingsVisible': 'org_member_user_settings_visible',
    'individualUserSettingsVisible': 'individual_user_settings_visible',
  },
);

Map<String, dynamic> _$TeamStoragePolicySummaryToJson(
  TeamStoragePolicySummary instance,
) => <String, dynamic>{
  'scope': _$TeamStoragePolicySummaryScopeEnumEnumMap[instance.scope]!,
  'portal_route': instance.portalRoute,
  'org_member_user_settings_visible': instance.orgMemberUserSettingsVisible,
  'individual_user_settings_visible': instance.individualUserSettingsVisible,
  'summary': instance.summary,
};

const _$TeamStoragePolicySummaryScopeEnumEnumMap = {
  TeamStoragePolicySummaryScopeEnum.teamOrgPortal: 'team_org_portal',
};
