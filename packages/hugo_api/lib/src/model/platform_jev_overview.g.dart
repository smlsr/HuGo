// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_jev_overview.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformJevOverviewCWProxy {
  PlatformJevOverview settings(PlatformJevSettings settings);

  PlatformJevOverview metrics(JevDipMetricsSummary metrics);

  PlatformJevOverview classifierCandidates(List<String> classifierCandidates);

  PlatformJevOverview profiles(List<JevRoutingProfile> profiles);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformJevOverview(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformJevOverview(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformJevOverview call({
    PlatformJevSettings settings,
    JevDipMetricsSummary metrics,
    List<String> classifierCandidates,
    List<JevRoutingProfile> profiles,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformJevOverview.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformJevOverview.copyWith.fieldName(...)`
class _$PlatformJevOverviewCWProxyImpl implements _$PlatformJevOverviewCWProxy {
  const _$PlatformJevOverviewCWProxyImpl(this._value);

  final PlatformJevOverview _value;

  @override
  PlatformJevOverview settings(PlatformJevSettings settings) =>
      this(settings: settings);

  @override
  PlatformJevOverview metrics(JevDipMetricsSummary metrics) =>
      this(metrics: metrics);

  @override
  PlatformJevOverview classifierCandidates(List<String> classifierCandidates) =>
      this(classifierCandidates: classifierCandidates);

  @override
  PlatformJevOverview profiles(List<JevRoutingProfile> profiles) =>
      this(profiles: profiles);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformJevOverview(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformJevOverview(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformJevOverview call({
    Object? settings = const $CopyWithPlaceholder(),
    Object? metrics = const $CopyWithPlaceholder(),
    Object? classifierCandidates = const $CopyWithPlaceholder(),
    Object? profiles = const $CopyWithPlaceholder(),
  }) {
    return PlatformJevOverview(
      settings: settings == const $CopyWithPlaceholder()
          ? _value.settings
          // ignore: cast_nullable_to_non_nullable
          : settings as PlatformJevSettings,
      metrics: metrics == const $CopyWithPlaceholder()
          ? _value.metrics
          // ignore: cast_nullable_to_non_nullable
          : metrics as JevDipMetricsSummary,
      classifierCandidates: classifierCandidates == const $CopyWithPlaceholder()
          ? _value.classifierCandidates
          // ignore: cast_nullable_to_non_nullable
          : classifierCandidates as List<String>,
      profiles: profiles == const $CopyWithPlaceholder()
          ? _value.profiles
          // ignore: cast_nullable_to_non_nullable
          : profiles as List<JevRoutingProfile>,
    );
  }
}

extension $PlatformJevOverviewCopyWith on PlatformJevOverview {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformJevOverview.copyWith(...)` or like so:`instanceOfPlatformJevOverview.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformJevOverviewCWProxy get copyWith =>
      _$PlatformJevOverviewCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformJevOverview _$PlatformJevOverviewFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'PlatformJevOverview',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'settings',
            'metrics',
            'classifier_candidates',
            'profiles',
          ],
        );
        final val = PlatformJevOverview(
          settings: $checkedConvert(
            'settings',
            (v) => PlatformJevSettings.fromJson(v as Map<String, dynamic>),
          ),
          metrics: $checkedConvert(
            'metrics',
            (v) => JevDipMetricsSummary.fromJson(v as Map<String, dynamic>),
          ),
          classifierCandidates: $checkedConvert(
            'classifier_candidates',
            (v) => (v as List<dynamic>).map((e) => e as String).toList(),
          ),
          profiles: $checkedConvert(
            'profiles',
            (v) => (v as List<dynamic>)
                .map(
                  (e) => JevRoutingProfile.fromJson(e as Map<String, dynamic>),
                )
                .toList(),
          ),
        );
        return val;
      },
      fieldKeyMap: const {'classifierCandidates': 'classifier_candidates'},
    );

Map<String, dynamic> _$PlatformJevOverviewToJson(
  PlatformJevOverview instance,
) => <String, dynamic>{
  'settings': instance.settings.toJson(),
  'metrics': instance.metrics.toJson(),
  'classifier_candidates': instance.classifierCandidates,
  'profiles': instance.profiles.map((e) => e.toJson()).toList(),
};
