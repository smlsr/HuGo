// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'public_probed_summary.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PublicProbedSummaryCWProxy {
  PublicProbedSummary total(int total);

  PublicProbedSummary up(int up);

  PublicProbedSummary degraded(int degraded);

  PublicProbedSummary down(int down);

  PublicProbedSummary versionMatched(int versionMatched);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PublicProbedSummary(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PublicProbedSummary(...).copyWith(id: 12, name: "My name")
  /// ````
  PublicProbedSummary call({
    int total,
    int up,
    int degraded,
    int down,
    int versionMatched,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPublicProbedSummary.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPublicProbedSummary.copyWith.fieldName(...)`
class _$PublicProbedSummaryCWProxyImpl implements _$PublicProbedSummaryCWProxy {
  const _$PublicProbedSummaryCWProxyImpl(this._value);

  final PublicProbedSummary _value;

  @override
  PublicProbedSummary total(int total) => this(total: total);

  @override
  PublicProbedSummary up(int up) => this(up: up);

  @override
  PublicProbedSummary degraded(int degraded) => this(degraded: degraded);

  @override
  PublicProbedSummary down(int down) => this(down: down);

  @override
  PublicProbedSummary versionMatched(int versionMatched) =>
      this(versionMatched: versionMatched);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PublicProbedSummary(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PublicProbedSummary(...).copyWith(id: 12, name: "My name")
  /// ````
  PublicProbedSummary call({
    Object? total = const $CopyWithPlaceholder(),
    Object? up = const $CopyWithPlaceholder(),
    Object? degraded = const $CopyWithPlaceholder(),
    Object? down = const $CopyWithPlaceholder(),
    Object? versionMatched = const $CopyWithPlaceholder(),
  }) {
    return PublicProbedSummary(
      total: total == const $CopyWithPlaceholder()
          ? _value.total
          // ignore: cast_nullable_to_non_nullable
          : total as int,
      up: up == const $CopyWithPlaceholder()
          ? _value.up
          // ignore: cast_nullable_to_non_nullable
          : up as int,
      degraded: degraded == const $CopyWithPlaceholder()
          ? _value.degraded
          // ignore: cast_nullable_to_non_nullable
          : degraded as int,
      down: down == const $CopyWithPlaceholder()
          ? _value.down
          // ignore: cast_nullable_to_non_nullable
          : down as int,
      versionMatched: versionMatched == const $CopyWithPlaceholder()
          ? _value.versionMatched
          // ignore: cast_nullable_to_non_nullable
          : versionMatched as int,
    );
  }
}

extension $PublicProbedSummaryCopyWith on PublicProbedSummary {
  /// Returns a callable class that can be used as follows: `instanceOfPublicProbedSummary.copyWith(...)` or like so:`instanceOfPublicProbedSummary.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PublicProbedSummaryCWProxy get copyWith =>
      _$PublicProbedSummaryCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PublicProbedSummary _$PublicProbedSummaryFromJson(Map<String, dynamic> json) =>
    $checkedCreate('PublicProbedSummary', json, ($checkedConvert) {
      $checkKeys(
        json,
        requiredKeys: const [
          'total',
          'up',
          'degraded',
          'down',
          'versionMatched',
        ],
      );
      final val = PublicProbedSummary(
        total: $checkedConvert('total', (v) => (v as num).toInt()),
        up: $checkedConvert('up', (v) => (v as num).toInt()),
        degraded: $checkedConvert('degraded', (v) => (v as num).toInt()),
        down: $checkedConvert('down', (v) => (v as num).toInt()),
        versionMatched: $checkedConvert(
          'versionMatched',
          (v) => (v as num).toInt(),
        ),
      );
      return val;
    });

Map<String, dynamic> _$PublicProbedSummaryToJson(
  PublicProbedSummary instance,
) => <String, dynamic>{
  'total': instance.total,
  'up': instance.up,
  'degraded': instance.degraded,
  'down': instance.down,
  'versionMatched': instance.versionMatched,
};
