// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'team_jev_config.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$TeamJevConfigCWProxy {
  TeamJevConfig accountId(String accountId);

  TeamJevConfig accountName(String accountName);

  TeamJevConfig accountKind(TeamJevConfigAccountKindEnum accountKind);

  TeamJevConfig allowPersonalRoutingProfiles(bool allowPersonalRoutingProfiles);

  TeamJevConfig platformProfilesConfigured(bool platformProfilesConfigured);

  TeamJevConfig enabledPlatformProfileIds(
    List<String> enabledPlatformProfileIds,
  );

  TeamJevConfig defaultProfileId(String? defaultProfileId);

  TeamJevConfig dipFeeMicros(int dipFeeMicros);

  TeamJevConfig jevEnabled(bool jevEnabled);

  TeamJevConfig platformProfiles(
    List<JevPlatformProfileAvailability> platformProfiles,
  );

  TeamJevConfig teamProfiles(List<JevRoutingProfile> teamProfiles);

  TeamJevConfig version(int version);

  TeamJevConfig updatedBy(String updatedBy);

  TeamJevConfig updatedAt(DateTime updatedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `TeamJevConfig(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// TeamJevConfig(...).copyWith(id: 12, name: "My name")
  /// ````
  TeamJevConfig call({
    String accountId,
    String accountName,
    TeamJevConfigAccountKindEnum accountKind,
    bool allowPersonalRoutingProfiles,
    bool platformProfilesConfigured,
    List<String> enabledPlatformProfileIds,
    String? defaultProfileId,
    int dipFeeMicros,
    bool jevEnabled,
    List<JevPlatformProfileAvailability> platformProfiles,
    List<JevRoutingProfile> teamProfiles,
    int version,
    String updatedBy,
    DateTime updatedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfTeamJevConfig.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfTeamJevConfig.copyWith.fieldName(...)`
class _$TeamJevConfigCWProxyImpl implements _$TeamJevConfigCWProxy {
  const _$TeamJevConfigCWProxyImpl(this._value);

  final TeamJevConfig _value;

  @override
  TeamJevConfig accountId(String accountId) => this(accountId: accountId);

  @override
  TeamJevConfig accountName(String accountName) =>
      this(accountName: accountName);

  @override
  TeamJevConfig accountKind(TeamJevConfigAccountKindEnum accountKind) =>
      this(accountKind: accountKind);

  @override
  TeamJevConfig allowPersonalRoutingProfiles(
    bool allowPersonalRoutingProfiles,
  ) => this(allowPersonalRoutingProfiles: allowPersonalRoutingProfiles);

  @override
  TeamJevConfig platformProfilesConfigured(bool platformProfilesConfigured) =>
      this(platformProfilesConfigured: platformProfilesConfigured);

  @override
  TeamJevConfig enabledPlatformProfileIds(
    List<String> enabledPlatformProfileIds,
  ) => this(enabledPlatformProfileIds: enabledPlatformProfileIds);

  @override
  TeamJevConfig defaultProfileId(String? defaultProfileId) =>
      this(defaultProfileId: defaultProfileId);

  @override
  TeamJevConfig dipFeeMicros(int dipFeeMicros) =>
      this(dipFeeMicros: dipFeeMicros);

  @override
  TeamJevConfig jevEnabled(bool jevEnabled) => this(jevEnabled: jevEnabled);

  @override
  TeamJevConfig platformProfiles(
    List<JevPlatformProfileAvailability> platformProfiles,
  ) => this(platformProfiles: platformProfiles);

  @override
  TeamJevConfig teamProfiles(List<JevRoutingProfile> teamProfiles) =>
      this(teamProfiles: teamProfiles);

  @override
  TeamJevConfig version(int version) => this(version: version);

  @override
  TeamJevConfig updatedBy(String updatedBy) => this(updatedBy: updatedBy);

  @override
  TeamJevConfig updatedAt(DateTime updatedAt) => this(updatedAt: updatedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `TeamJevConfig(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// TeamJevConfig(...).copyWith(id: 12, name: "My name")
  /// ````
  TeamJevConfig call({
    Object? accountId = const $CopyWithPlaceholder(),
    Object? accountName = const $CopyWithPlaceholder(),
    Object? accountKind = const $CopyWithPlaceholder(),
    Object? allowPersonalRoutingProfiles = const $CopyWithPlaceholder(),
    Object? platformProfilesConfigured = const $CopyWithPlaceholder(),
    Object? enabledPlatformProfileIds = const $CopyWithPlaceholder(),
    Object? defaultProfileId = const $CopyWithPlaceholder(),
    Object? dipFeeMicros = const $CopyWithPlaceholder(),
    Object? jevEnabled = const $CopyWithPlaceholder(),
    Object? platformProfiles = const $CopyWithPlaceholder(),
    Object? teamProfiles = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
    Object? updatedBy = const $CopyWithPlaceholder(),
    Object? updatedAt = const $CopyWithPlaceholder(),
  }) {
    return TeamJevConfig(
      accountId: accountId == const $CopyWithPlaceholder()
          ? _value.accountId
          // ignore: cast_nullable_to_non_nullable
          : accountId as String,
      accountName: accountName == const $CopyWithPlaceholder()
          ? _value.accountName
          // ignore: cast_nullable_to_non_nullable
          : accountName as String,
      accountKind: accountKind == const $CopyWithPlaceholder()
          ? _value.accountKind
          // ignore: cast_nullable_to_non_nullable
          : accountKind as TeamJevConfigAccountKindEnum,
      allowPersonalRoutingProfiles:
          allowPersonalRoutingProfiles == const $CopyWithPlaceholder()
          ? _value.allowPersonalRoutingProfiles
          // ignore: cast_nullable_to_non_nullable
          : allowPersonalRoutingProfiles as bool,
      platformProfilesConfigured:
          platformProfilesConfigured == const $CopyWithPlaceholder()
          ? _value.platformProfilesConfigured
          // ignore: cast_nullable_to_non_nullable
          : platformProfilesConfigured as bool,
      enabledPlatformProfileIds:
          enabledPlatformProfileIds == const $CopyWithPlaceholder()
          ? _value.enabledPlatformProfileIds
          // ignore: cast_nullable_to_non_nullable
          : enabledPlatformProfileIds as List<String>,
      defaultProfileId: defaultProfileId == const $CopyWithPlaceholder()
          ? _value.defaultProfileId
          // ignore: cast_nullable_to_non_nullable
          : defaultProfileId as String?,
      dipFeeMicros: dipFeeMicros == const $CopyWithPlaceholder()
          ? _value.dipFeeMicros
          // ignore: cast_nullable_to_non_nullable
          : dipFeeMicros as int,
      jevEnabled: jevEnabled == const $CopyWithPlaceholder()
          ? _value.jevEnabled
          // ignore: cast_nullable_to_non_nullable
          : jevEnabled as bool,
      platformProfiles: platformProfiles == const $CopyWithPlaceholder()
          ? _value.platformProfiles
          // ignore: cast_nullable_to_non_nullable
          : platformProfiles as List<JevPlatformProfileAvailability>,
      teamProfiles: teamProfiles == const $CopyWithPlaceholder()
          ? _value.teamProfiles
          // ignore: cast_nullable_to_non_nullable
          : teamProfiles as List<JevRoutingProfile>,
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as int,
      updatedBy: updatedBy == const $CopyWithPlaceholder()
          ? _value.updatedBy
          // ignore: cast_nullable_to_non_nullable
          : updatedBy as String,
      updatedAt: updatedAt == const $CopyWithPlaceholder()
          ? _value.updatedAt
          // ignore: cast_nullable_to_non_nullable
          : updatedAt as DateTime,
    );
  }
}

extension $TeamJevConfigCopyWith on TeamJevConfig {
  /// Returns a callable class that can be used as follows: `instanceOfTeamJevConfig.copyWith(...)` or like so:`instanceOfTeamJevConfig.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$TeamJevConfigCWProxy get copyWith => _$TeamJevConfigCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

TeamJevConfig _$TeamJevConfigFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'TeamJevConfig',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'account_id',
        'account_name',
        'account_kind',
        'allow_personal_routing_profiles',
        'platform_profiles_configured',
        'enabled_platform_profile_ids',
        'dip_fee_micros',
        'jev_enabled',
        'platform_profiles',
        'team_profiles',
        'version',
        'updated_by',
        'updated_at',
      ],
    );
    final val = TeamJevConfig(
      accountId: $checkedConvert('account_id', (v) => v as String),
      accountName: $checkedConvert('account_name', (v) => v as String),
      accountKind: $checkedConvert(
        'account_kind',
        (v) => $enumDecode(_$TeamJevConfigAccountKindEnumEnumMap, v),
      ),
      allowPersonalRoutingProfiles: $checkedConvert(
        'allow_personal_routing_profiles',
        (v) => v as bool,
      ),
      platformProfilesConfigured: $checkedConvert(
        'platform_profiles_configured',
        (v) => v as bool,
      ),
      enabledPlatformProfileIds: $checkedConvert(
        'enabled_platform_profile_ids',
        (v) => (v as List<dynamic>).map((e) => e as String).toList(),
      ),
      defaultProfileId: $checkedConvert(
        'default_profile_id',
        (v) => v as String?,
      ),
      dipFeeMicros: $checkedConvert(
        'dip_fee_micros',
        (v) => (v as num).toInt(),
      ),
      jevEnabled: $checkedConvert('jev_enabled', (v) => v as bool),
      platformProfiles: $checkedConvert(
        'platform_profiles',
        (v) => (v as List<dynamic>)
            .map(
              (e) => JevPlatformProfileAvailability.fromJson(
                e as Map<String, dynamic>,
              ),
            )
            .toList(),
      ),
      teamProfiles: $checkedConvert(
        'team_profiles',
        (v) => (v as List<dynamic>)
            .map((e) => JevRoutingProfile.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      version: $checkedConvert('version', (v) => (v as num).toInt()),
      updatedBy: $checkedConvert('updated_by', (v) => v as String),
      updatedAt: $checkedConvert(
        'updated_at',
        (v) => DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'accountId': 'account_id',
    'accountName': 'account_name',
    'accountKind': 'account_kind',
    'allowPersonalRoutingProfiles': 'allow_personal_routing_profiles',
    'platformProfilesConfigured': 'platform_profiles_configured',
    'enabledPlatformProfileIds': 'enabled_platform_profile_ids',
    'defaultProfileId': 'default_profile_id',
    'dipFeeMicros': 'dip_fee_micros',
    'jevEnabled': 'jev_enabled',
    'platformProfiles': 'platform_profiles',
    'teamProfiles': 'team_profiles',
    'updatedBy': 'updated_by',
    'updatedAt': 'updated_at',
  },
);

Map<String, dynamic> _$TeamJevConfigToJson(
  TeamJevConfig instance,
) => <String, dynamic>{
  'account_id': instance.accountId,
  'account_name': instance.accountName,
  'account_kind': _$TeamJevConfigAccountKindEnumEnumMap[instance.accountKind]!,
  'allow_personal_routing_profiles': instance.allowPersonalRoutingProfiles,
  'platform_profiles_configured': instance.platformProfilesConfigured,
  'enabled_platform_profile_ids': instance.enabledPlatformProfileIds,
  'default_profile_id': ?instance.defaultProfileId,
  'dip_fee_micros': instance.dipFeeMicros,
  'jev_enabled': instance.jevEnabled,
  'platform_profiles': instance.platformProfiles
      .map((e) => e.toJson())
      .toList(),
  'team_profiles': instance.teamProfiles.map((e) => e.toJson()).toList(),
  'version': instance.version,
  'updated_by': instance.updatedBy,
  'updated_at': instance.updatedAt.toIso8601String(),
};

const _$TeamJevConfigAccountKindEnumEnumMap = {
  TeamJevConfigAccountKindEnum.org: 'org',
  TeamJevConfigAccountKindEnum.personal: 'personal',
};
