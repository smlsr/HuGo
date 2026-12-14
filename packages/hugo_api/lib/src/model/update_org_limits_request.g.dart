// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'update_org_limits_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$UpdateOrgLimitsRequestCWProxy {
  UpdateOrgLimitsRequest reason(String? reason);

  UpdateOrgLimitsRequest perMemberLimits(PerMemberLimits? perMemberLimits);

  UpdateOrgLimitsRequest aggregateTeamLimits(
    AggregateTeamLimits? aggregateTeamLimits,
  );

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UpdateOrgLimitsRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UpdateOrgLimitsRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  UpdateOrgLimitsRequest call({
    String? reason,
    PerMemberLimits? perMemberLimits,
    AggregateTeamLimits? aggregateTeamLimits,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfUpdateOrgLimitsRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfUpdateOrgLimitsRequest.copyWith.fieldName(...)`
class _$UpdateOrgLimitsRequestCWProxyImpl
    implements _$UpdateOrgLimitsRequestCWProxy {
  const _$UpdateOrgLimitsRequestCWProxyImpl(this._value);

  final UpdateOrgLimitsRequest _value;

  @override
  UpdateOrgLimitsRequest reason(String? reason) => this(reason: reason);

  @override
  UpdateOrgLimitsRequest perMemberLimits(PerMemberLimits? perMemberLimits) =>
      this(perMemberLimits: perMemberLimits);

  @override
  UpdateOrgLimitsRequest aggregateTeamLimits(
    AggregateTeamLimits? aggregateTeamLimits,
  ) => this(aggregateTeamLimits: aggregateTeamLimits);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UpdateOrgLimitsRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UpdateOrgLimitsRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  UpdateOrgLimitsRequest call({
    Object? reason = const $CopyWithPlaceholder(),
    Object? perMemberLimits = const $CopyWithPlaceholder(),
    Object? aggregateTeamLimits = const $CopyWithPlaceholder(),
  }) {
    return UpdateOrgLimitsRequest(
      reason: reason == const $CopyWithPlaceholder()
          ? _value.reason
          // ignore: cast_nullable_to_non_nullable
          : reason as String?,
      perMemberLimits: perMemberLimits == const $CopyWithPlaceholder()
          ? _value.perMemberLimits
          // ignore: cast_nullable_to_non_nullable
          : perMemberLimits as PerMemberLimits?,
      aggregateTeamLimits: aggregateTeamLimits == const $CopyWithPlaceholder()
          ? _value.aggregateTeamLimits
          // ignore: cast_nullable_to_non_nullable
          : aggregateTeamLimits as AggregateTeamLimits?,
    );
  }
}

extension $UpdateOrgLimitsRequestCopyWith on UpdateOrgLimitsRequest {
  /// Returns a callable class that can be used as follows: `instanceOfUpdateOrgLimitsRequest.copyWith(...)` or like so:`instanceOfUpdateOrgLimitsRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$UpdateOrgLimitsRequestCWProxy get copyWith =>
      _$UpdateOrgLimitsRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

UpdateOrgLimitsRequest _$UpdateOrgLimitsRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'UpdateOrgLimitsRequest',
  json,
  ($checkedConvert) {
    final val = UpdateOrgLimitsRequest(
      reason: $checkedConvert('reason', (v) => v as String?),
      perMemberLimits: $checkedConvert(
        'per_member_limits',
        (v) => v == null
            ? null
            : PerMemberLimits.fromJson(v as Map<String, dynamic>),
      ),
      aggregateTeamLimits: $checkedConvert(
        'aggregate_team_limits',
        (v) => v == null
            ? null
            : AggregateTeamLimits.fromJson(v as Map<String, dynamic>),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'perMemberLimits': 'per_member_limits',
    'aggregateTeamLimits': 'aggregate_team_limits',
  },
);

Map<String, dynamic> _$UpdateOrgLimitsRequestToJson(
  UpdateOrgLimitsRequest instance,
) => <String, dynamic>{
  'reason': ?instance.reason,
  'per_member_limits': ?instance.perMemberLimits?.toJson(),
  'aggregate_team_limits': ?instance.aggregateTeamLimits?.toJson(),
};
