// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'public_connected_agents_summary.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PublicConnectedAgentsSummaryCWProxy {
  PublicConnectedAgentsSummary hostsOnline(int hostsOnline);

  PublicConnectedAgentsSummary companionsOnline(int companionsOnline);

  PublicConnectedAgentsSummary heartbeatWindowSeconds(
    int heartbeatWindowSeconds,
  );

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PublicConnectedAgentsSummary(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PublicConnectedAgentsSummary(...).copyWith(id: 12, name: "My name")
  /// ````
  PublicConnectedAgentsSummary call({
    int hostsOnline,
    int companionsOnline,
    int heartbeatWindowSeconds,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPublicConnectedAgentsSummary.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPublicConnectedAgentsSummary.copyWith.fieldName(...)`
class _$PublicConnectedAgentsSummaryCWProxyImpl
    implements _$PublicConnectedAgentsSummaryCWProxy {
  const _$PublicConnectedAgentsSummaryCWProxyImpl(this._value);

  final PublicConnectedAgentsSummary _value;

  @override
  PublicConnectedAgentsSummary hostsOnline(int hostsOnline) =>
      this(hostsOnline: hostsOnline);

  @override
  PublicConnectedAgentsSummary companionsOnline(int companionsOnline) =>
      this(companionsOnline: companionsOnline);

  @override
  PublicConnectedAgentsSummary heartbeatWindowSeconds(
    int heartbeatWindowSeconds,
  ) => this(heartbeatWindowSeconds: heartbeatWindowSeconds);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PublicConnectedAgentsSummary(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PublicConnectedAgentsSummary(...).copyWith(id: 12, name: "My name")
  /// ````
  PublicConnectedAgentsSummary call({
    Object? hostsOnline = const $CopyWithPlaceholder(),
    Object? companionsOnline = const $CopyWithPlaceholder(),
    Object? heartbeatWindowSeconds = const $CopyWithPlaceholder(),
  }) {
    return PublicConnectedAgentsSummary(
      hostsOnline: hostsOnline == const $CopyWithPlaceholder()
          ? _value.hostsOnline
          // ignore: cast_nullable_to_non_nullable
          : hostsOnline as int,
      companionsOnline: companionsOnline == const $CopyWithPlaceholder()
          ? _value.companionsOnline
          // ignore: cast_nullable_to_non_nullable
          : companionsOnline as int,
      heartbeatWindowSeconds:
          heartbeatWindowSeconds == const $CopyWithPlaceholder()
          ? _value.heartbeatWindowSeconds
          // ignore: cast_nullable_to_non_nullable
          : heartbeatWindowSeconds as int,
    );
  }
}

extension $PublicConnectedAgentsSummaryCopyWith
    on PublicConnectedAgentsSummary {
  /// Returns a callable class that can be used as follows: `instanceOfPublicConnectedAgentsSummary.copyWith(...)` or like so:`instanceOfPublicConnectedAgentsSummary.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PublicConnectedAgentsSummaryCWProxy get copyWith =>
      _$PublicConnectedAgentsSummaryCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PublicConnectedAgentsSummary _$PublicConnectedAgentsSummaryFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('PublicConnectedAgentsSummary', json, ($checkedConvert) {
  $checkKeys(
    json,
    requiredKeys: const [
      'hostsOnline',
      'companionsOnline',
      'heartbeatWindowSeconds',
    ],
  );
  final val = PublicConnectedAgentsSummary(
    hostsOnline: $checkedConvert('hostsOnline', (v) => (v as num).toInt()),
    companionsOnline: $checkedConvert(
      'companionsOnline',
      (v) => (v as num).toInt(),
    ),
    heartbeatWindowSeconds: $checkedConvert(
      'heartbeatWindowSeconds',
      (v) => (v as num).toInt(),
    ),
  );
  return val;
});

Map<String, dynamic> _$PublicConnectedAgentsSummaryToJson(
  PublicConnectedAgentsSummary instance,
) => <String, dynamic>{
  'hostsOnline': instance.hostsOnline,
  'companionsOnline': instance.companionsOnline,
  'heartbeatWindowSeconds': instance.heartbeatWindowSeconds,
};
