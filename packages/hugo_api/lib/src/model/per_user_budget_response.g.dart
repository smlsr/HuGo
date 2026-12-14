// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'per_user_budget_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PerUserBudgetResponseCWProxy {
  PerUserBudgetResponse accountId(String accountId);

  PerUserBudgetResponse period(String period);

  PerUserBudgetResponse config(PerUserBudgetConfig config);

  PerUserBudgetResponse members(List<PerUserBudgetMemberStatus> members);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PerUserBudgetResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PerUserBudgetResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  PerUserBudgetResponse call({
    String accountId,
    String period,
    PerUserBudgetConfig config,
    List<PerUserBudgetMemberStatus> members,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPerUserBudgetResponse.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPerUserBudgetResponse.copyWith.fieldName(...)`
class _$PerUserBudgetResponseCWProxyImpl
    implements _$PerUserBudgetResponseCWProxy {
  const _$PerUserBudgetResponseCWProxyImpl(this._value);

  final PerUserBudgetResponse _value;

  @override
  PerUserBudgetResponse accountId(String accountId) =>
      this(accountId: accountId);

  @override
  PerUserBudgetResponse period(String period) => this(period: period);

  @override
  PerUserBudgetResponse config(PerUserBudgetConfig config) =>
      this(config: config);

  @override
  PerUserBudgetResponse members(List<PerUserBudgetMemberStatus> members) =>
      this(members: members);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PerUserBudgetResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PerUserBudgetResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  PerUserBudgetResponse call({
    Object? accountId = const $CopyWithPlaceholder(),
    Object? period = const $CopyWithPlaceholder(),
    Object? config = const $CopyWithPlaceholder(),
    Object? members = const $CopyWithPlaceholder(),
  }) {
    return PerUserBudgetResponse(
      accountId: accountId == const $CopyWithPlaceholder()
          ? _value.accountId
          // ignore: cast_nullable_to_non_nullable
          : accountId as String,
      period: period == const $CopyWithPlaceholder()
          ? _value.period
          // ignore: cast_nullable_to_non_nullable
          : period as String,
      config: config == const $CopyWithPlaceholder()
          ? _value.config
          // ignore: cast_nullable_to_non_nullable
          : config as PerUserBudgetConfig,
      members: members == const $CopyWithPlaceholder()
          ? _value.members
          // ignore: cast_nullable_to_non_nullable
          : members as List<PerUserBudgetMemberStatus>,
    );
  }
}

extension $PerUserBudgetResponseCopyWith on PerUserBudgetResponse {
  /// Returns a callable class that can be used as follows: `instanceOfPerUserBudgetResponse.copyWith(...)` or like so:`instanceOfPerUserBudgetResponse.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PerUserBudgetResponseCWProxy get copyWith =>
      _$PerUserBudgetResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PerUserBudgetResponse _$PerUserBudgetResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('PerUserBudgetResponse', json, ($checkedConvert) {
  $checkKeys(
    json,
    requiredKeys: const ['account_id', 'period', 'config', 'members'],
  );
  final val = PerUserBudgetResponse(
    accountId: $checkedConvert('account_id', (v) => v as String),
    period: $checkedConvert('period', (v) => v as String),
    config: $checkedConvert(
      'config',
      (v) => PerUserBudgetConfig.fromJson(v as Map<String, dynamic>),
    ),
    members: $checkedConvert(
      'members',
      (v) => (v as List<dynamic>)
          .map(
            (e) =>
                PerUserBudgetMemberStatus.fromJson(e as Map<String, dynamic>),
          )
          .toList(),
    ),
  );
  return val;
}, fieldKeyMap: const {'accountId': 'account_id'});

Map<String, dynamic> _$PerUserBudgetResponseToJson(
  PerUserBudgetResponse instance,
) => <String, dynamic>{
  'account_id': instance.accountId,
  'period': instance.period,
  'config': instance.config.toJson(),
  'members': instance.members.map((e) => e.toJson()).toList(),
};
