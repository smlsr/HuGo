// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'jev_platform_profile_availability.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$JevPlatformProfileAvailabilityCWProxy {
  JevPlatformProfileAvailability profile(JevRoutingProfile profile);

  JevPlatformProfileAvailability enabledForTeam(bool enabledForTeam);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `JevPlatformProfileAvailability(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// JevPlatformProfileAvailability(...).copyWith(id: 12, name: "My name")
  /// ````
  JevPlatformProfileAvailability call({
    JevRoutingProfile profile,
    bool enabledForTeam,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfJevPlatformProfileAvailability.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfJevPlatformProfileAvailability.copyWith.fieldName(...)`
class _$JevPlatformProfileAvailabilityCWProxyImpl
    implements _$JevPlatformProfileAvailabilityCWProxy {
  const _$JevPlatformProfileAvailabilityCWProxyImpl(this._value);

  final JevPlatformProfileAvailability _value;

  @override
  JevPlatformProfileAvailability profile(JevRoutingProfile profile) =>
      this(profile: profile);

  @override
  JevPlatformProfileAvailability enabledForTeam(bool enabledForTeam) =>
      this(enabledForTeam: enabledForTeam);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `JevPlatformProfileAvailability(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// JevPlatformProfileAvailability(...).copyWith(id: 12, name: "My name")
  /// ````
  JevPlatformProfileAvailability call({
    Object? profile = const $CopyWithPlaceholder(),
    Object? enabledForTeam = const $CopyWithPlaceholder(),
  }) {
    return JevPlatformProfileAvailability(
      profile: profile == const $CopyWithPlaceholder()
          ? _value.profile
          // ignore: cast_nullable_to_non_nullable
          : profile as JevRoutingProfile,
      enabledForTeam: enabledForTeam == const $CopyWithPlaceholder()
          ? _value.enabledForTeam
          // ignore: cast_nullable_to_non_nullable
          : enabledForTeam as bool,
    );
  }
}

extension $JevPlatformProfileAvailabilityCopyWith
    on JevPlatformProfileAvailability {
  /// Returns a callable class that can be used as follows: `instanceOfJevPlatformProfileAvailability.copyWith(...)` or like so:`instanceOfJevPlatformProfileAvailability.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$JevPlatformProfileAvailabilityCWProxy get copyWith =>
      _$JevPlatformProfileAvailabilityCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

JevPlatformProfileAvailability _$JevPlatformProfileAvailabilityFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'JevPlatformProfileAvailability',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['profile', 'enabled_for_team']);
    final val = JevPlatformProfileAvailability(
      profile: $checkedConvert(
        'profile',
        (v) => JevRoutingProfile.fromJson(v as Map<String, dynamic>),
      ),
      enabledForTeam: $checkedConvert('enabled_for_team', (v) => v as bool),
    );
    return val;
  },
  fieldKeyMap: const {'enabledForTeam': 'enabled_for_team'},
);

Map<String, dynamic> _$JevPlatformProfileAvailabilityToJson(
  JevPlatformProfileAvailability instance,
) => <String, dynamic>{
  'profile': instance.profile.toJson(),
  'enabled_for_team': instance.enabledForTeam,
};
