// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'jev_dip_metrics_summary.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$JevDipMetricsSummaryCWProxy {
  JevDipMetricsSummary totalDips(int totalDips);

  JevDipMetricsSummary cloudDipsBilled(int cloudDipsBilled);

  JevDipMetricsSummary byokDipsBilled(int byokDipsBilled);

  JevDipMetricsSummary teamByokDipsBilled(int teamByokDipsBilled);

  JevDipMetricsSummary personalByokDipsBilled(int personalByokDipsBilled);

  JevDipMetricsSummary totalDipRevenueMicros(int totalDipRevenueMicros);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `JevDipMetricsSummary(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// JevDipMetricsSummary(...).copyWith(id: 12, name: "My name")
  /// ````
  JevDipMetricsSummary call({
    int totalDips,
    int cloudDipsBilled,
    int byokDipsBilled,
    int teamByokDipsBilled,
    int personalByokDipsBilled,
    int totalDipRevenueMicros,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfJevDipMetricsSummary.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfJevDipMetricsSummary.copyWith.fieldName(...)`
class _$JevDipMetricsSummaryCWProxyImpl
    implements _$JevDipMetricsSummaryCWProxy {
  const _$JevDipMetricsSummaryCWProxyImpl(this._value);

  final JevDipMetricsSummary _value;

  @override
  JevDipMetricsSummary totalDips(int totalDips) => this(totalDips: totalDips);

  @override
  JevDipMetricsSummary cloudDipsBilled(int cloudDipsBilled) =>
      this(cloudDipsBilled: cloudDipsBilled);

  @override
  JevDipMetricsSummary byokDipsBilled(int byokDipsBilled) =>
      this(byokDipsBilled: byokDipsBilled);

  @override
  JevDipMetricsSummary teamByokDipsBilled(int teamByokDipsBilled) =>
      this(teamByokDipsBilled: teamByokDipsBilled);

  @override
  JevDipMetricsSummary personalByokDipsBilled(int personalByokDipsBilled) =>
      this(personalByokDipsBilled: personalByokDipsBilled);

  @override
  JevDipMetricsSummary totalDipRevenueMicros(int totalDipRevenueMicros) =>
      this(totalDipRevenueMicros: totalDipRevenueMicros);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `JevDipMetricsSummary(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// JevDipMetricsSummary(...).copyWith(id: 12, name: "My name")
  /// ````
  JevDipMetricsSummary call({
    Object? totalDips = const $CopyWithPlaceholder(),
    Object? cloudDipsBilled = const $CopyWithPlaceholder(),
    Object? byokDipsBilled = const $CopyWithPlaceholder(),
    Object? teamByokDipsBilled = const $CopyWithPlaceholder(),
    Object? personalByokDipsBilled = const $CopyWithPlaceholder(),
    Object? totalDipRevenueMicros = const $CopyWithPlaceholder(),
  }) {
    return JevDipMetricsSummary(
      totalDips: totalDips == const $CopyWithPlaceholder()
          ? _value.totalDips
          // ignore: cast_nullable_to_non_nullable
          : totalDips as int,
      cloudDipsBilled: cloudDipsBilled == const $CopyWithPlaceholder()
          ? _value.cloudDipsBilled
          // ignore: cast_nullable_to_non_nullable
          : cloudDipsBilled as int,
      byokDipsBilled: byokDipsBilled == const $CopyWithPlaceholder()
          ? _value.byokDipsBilled
          // ignore: cast_nullable_to_non_nullable
          : byokDipsBilled as int,
      teamByokDipsBilled: teamByokDipsBilled == const $CopyWithPlaceholder()
          ? _value.teamByokDipsBilled
          // ignore: cast_nullable_to_non_nullable
          : teamByokDipsBilled as int,
      personalByokDipsBilled:
          personalByokDipsBilled == const $CopyWithPlaceholder()
          ? _value.personalByokDipsBilled
          // ignore: cast_nullable_to_non_nullable
          : personalByokDipsBilled as int,
      totalDipRevenueMicros:
          totalDipRevenueMicros == const $CopyWithPlaceholder()
          ? _value.totalDipRevenueMicros
          // ignore: cast_nullable_to_non_nullable
          : totalDipRevenueMicros as int,
    );
  }
}

extension $JevDipMetricsSummaryCopyWith on JevDipMetricsSummary {
  /// Returns a callable class that can be used as follows: `instanceOfJevDipMetricsSummary.copyWith(...)` or like so:`instanceOfJevDipMetricsSummary.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$JevDipMetricsSummaryCWProxy get copyWith =>
      _$JevDipMetricsSummaryCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

JevDipMetricsSummary _$JevDipMetricsSummaryFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'JevDipMetricsSummary',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'total_dips',
        'cloud_dips_billed',
        'byok_dips_billed',
        'team_byok_dips_billed',
        'personal_byok_dips_billed',
        'total_dip_revenue_micros',
      ],
    );
    final val = JevDipMetricsSummary(
      totalDips: $checkedConvert('total_dips', (v) => (v as num).toInt()),
      cloudDipsBilled: $checkedConvert(
        'cloud_dips_billed',
        (v) => (v as num).toInt(),
      ),
      byokDipsBilled: $checkedConvert(
        'byok_dips_billed',
        (v) => (v as num).toInt(),
      ),
      teamByokDipsBilled: $checkedConvert(
        'team_byok_dips_billed',
        (v) => (v as num).toInt(),
      ),
      personalByokDipsBilled: $checkedConvert(
        'personal_byok_dips_billed',
        (v) => (v as num).toInt(),
      ),
      totalDipRevenueMicros: $checkedConvert(
        'total_dip_revenue_micros',
        (v) => (v as num).toInt(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'totalDips': 'total_dips',
    'cloudDipsBilled': 'cloud_dips_billed',
    'byokDipsBilled': 'byok_dips_billed',
    'teamByokDipsBilled': 'team_byok_dips_billed',
    'personalByokDipsBilled': 'personal_byok_dips_billed',
    'totalDipRevenueMicros': 'total_dip_revenue_micros',
  },
);

Map<String, dynamic> _$JevDipMetricsSummaryToJson(
  JevDipMetricsSummary instance,
) => <String, dynamic>{
  'total_dips': instance.totalDips,
  'cloud_dips_billed': instance.cloudDipsBilled,
  'byok_dips_billed': instance.byokDipsBilled,
  'team_byok_dips_billed': instance.teamByokDipsBilled,
  'personal_byok_dips_billed': instance.personalByokDipsBilled,
  'total_dip_revenue_micros': instance.totalDipRevenueMicros,
};
