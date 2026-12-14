// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'put_team_jev_policy_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PutTeamJevPolicyRequestCWProxy {
  PutTeamJevPolicyRequest allowPersonalRoutingProfiles(
    bool allowPersonalRoutingProfiles,
  );

  PutTeamJevPolicyRequest enabledPlatformProfileIds(
    List<String> enabledPlatformProfileIds,
  );

  PutTeamJevPolicyRequest defaultProfileId(String? defaultProfileId);

  PutTeamJevPolicyRequest expectedVersion(int? expectedVersion);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PutTeamJevPolicyRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PutTeamJevPolicyRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PutTeamJevPolicyRequest call({
    bool allowPersonalRoutingProfiles,
    List<String> enabledPlatformProfileIds,
    String? defaultProfileId,
    int? expectedVersion,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPutTeamJevPolicyRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPutTeamJevPolicyRequest.copyWith.fieldName(...)`
class _$PutTeamJevPolicyRequestCWProxyImpl
    implements _$PutTeamJevPolicyRequestCWProxy {
  const _$PutTeamJevPolicyRequestCWProxyImpl(this._value);

  final PutTeamJevPolicyRequest _value;

  @override
  PutTeamJevPolicyRequest allowPersonalRoutingProfiles(
    bool allowPersonalRoutingProfiles,
  ) => this(allowPersonalRoutingProfiles: allowPersonalRoutingProfiles);

  @override
  PutTeamJevPolicyRequest enabledPlatformProfileIds(
    List<String> enabledPlatformProfileIds,
  ) => this(enabledPlatformProfileIds: enabledPlatformProfileIds);

  @override
  PutTeamJevPolicyRequest defaultProfileId(String? defaultProfileId) =>
      this(defaultProfileId: defaultProfileId);

  @override
  PutTeamJevPolicyRequest expectedVersion(int? expectedVersion) =>
      this(expectedVersion: expectedVersion);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PutTeamJevPolicyRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PutTeamJevPolicyRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PutTeamJevPolicyRequest call({
    Object? allowPersonalRoutingProfiles = const $CopyWithPlaceholder(),
    Object? enabledPlatformProfileIds = const $CopyWithPlaceholder(),
    Object? defaultProfileId = const $CopyWithPlaceholder(),
    Object? expectedVersion = const $CopyWithPlaceholder(),
  }) {
    return PutTeamJevPolicyRequest(
      allowPersonalRoutingProfiles:
          allowPersonalRoutingProfiles == const $CopyWithPlaceholder()
          ? _value.allowPersonalRoutingProfiles
          // ignore: cast_nullable_to_non_nullable
          : allowPersonalRoutingProfiles as bool,
      enabledPlatformProfileIds:
          enabledPlatformProfileIds == const $CopyWithPlaceholder()
          ? _value.enabledPlatformProfileIds
          // ignore: cast_nullable_to_non_nullable
          : enabledPlatformProfileIds as List<String>,
      defaultProfileId: defaultProfileId == const $CopyWithPlaceholder()
          ? _value.defaultProfileId
          // ignore: cast_nullable_to_non_nullable
          : defaultProfileId as String?,
      expectedVersion: expectedVersion == const $CopyWithPlaceholder()
          ? _value.expectedVersion
          // ignore: cast_nullable_to_non_nullable
          : expectedVersion as int?,
    );
  }
}

extension $PutTeamJevPolicyRequestCopyWith on PutTeamJevPolicyRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPutTeamJevPolicyRequest.copyWith(...)` or like so:`instanceOfPutTeamJevPolicyRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PutTeamJevPolicyRequestCWProxy get copyWith =>
      _$PutTeamJevPolicyRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PutTeamJevPolicyRequest _$PutTeamJevPolicyRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PutTeamJevPolicyRequest',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'allow_personal_routing_profiles',
        'enabled_platform_profile_ids',
      ],
    );
    final val = PutTeamJevPolicyRequest(
      allowPersonalRoutingProfiles: $checkedConvert(
        'allow_personal_routing_profiles',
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
      expectedVersion: $checkedConvert(
        'expected_version',
        (v) => (v as num?)?.toInt(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'allowPersonalRoutingProfiles': 'allow_personal_routing_profiles',
    'enabledPlatformProfileIds': 'enabled_platform_profile_ids',
    'defaultProfileId': 'default_profile_id',
    'expectedVersion': 'expected_version',
  },
);

Map<String, dynamic> _$PutTeamJevPolicyRequestToJson(
  PutTeamJevPolicyRequest instance,
) => <String, dynamic>{
  'allow_personal_routing_profiles': instance.allowPersonalRoutingProfiles,
  'enabled_platform_profile_ids': instance.enabledPlatformProfileIds,
  'default_profile_id': ?instance.defaultProfileId,
  'expected_version': ?instance.expectedVersion,
};
