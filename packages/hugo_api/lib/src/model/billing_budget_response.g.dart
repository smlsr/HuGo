// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'billing_budget_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BillingBudgetResponseCWProxy {
  BillingBudgetResponse period(String period);

  BillingBudgetResponse monthlyCloudSpendMicros(int monthlyCloudSpendMicros);

  BillingBudgetResponse budget(UsageBudget? budget);

  BillingBudgetResponse items(List<UsageBudget> items);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BillingBudgetResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BillingBudgetResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  BillingBudgetResponse call({
    String period,
    int monthlyCloudSpendMicros,
    UsageBudget? budget,
    List<UsageBudget> items,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBillingBudgetResponse.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBillingBudgetResponse.copyWith.fieldName(...)`
class _$BillingBudgetResponseCWProxyImpl
    implements _$BillingBudgetResponseCWProxy {
  const _$BillingBudgetResponseCWProxyImpl(this._value);

  final BillingBudgetResponse _value;

  @override
  BillingBudgetResponse period(String period) => this(period: period);

  @override
  BillingBudgetResponse monthlyCloudSpendMicros(int monthlyCloudSpendMicros) =>
      this(monthlyCloudSpendMicros: monthlyCloudSpendMicros);

  @override
  BillingBudgetResponse budget(UsageBudget? budget) => this(budget: budget);

  @override
  BillingBudgetResponse items(List<UsageBudget> items) => this(items: items);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BillingBudgetResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BillingBudgetResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  BillingBudgetResponse call({
    Object? period = const $CopyWithPlaceholder(),
    Object? monthlyCloudSpendMicros = const $CopyWithPlaceholder(),
    Object? budget = const $CopyWithPlaceholder(),
    Object? items = const $CopyWithPlaceholder(),
  }) {
    return BillingBudgetResponse(
      period: period == const $CopyWithPlaceholder()
          ? _value.period
          // ignore: cast_nullable_to_non_nullable
          : period as String,
      monthlyCloudSpendMicros:
          monthlyCloudSpendMicros == const $CopyWithPlaceholder()
          ? _value.monthlyCloudSpendMicros
          // ignore: cast_nullable_to_non_nullable
          : monthlyCloudSpendMicros as int,
      budget: budget == const $CopyWithPlaceholder()
          ? _value.budget
          // ignore: cast_nullable_to_non_nullable
          : budget as UsageBudget?,
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<UsageBudget>,
    );
  }
}

extension $BillingBudgetResponseCopyWith on BillingBudgetResponse {
  /// Returns a callable class that can be used as follows: `instanceOfBillingBudgetResponse.copyWith(...)` or like so:`instanceOfBillingBudgetResponse.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BillingBudgetResponseCWProxy get copyWith =>
      _$BillingBudgetResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

BillingBudgetResponse _$BillingBudgetResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'BillingBudgetResponse',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const ['period', 'monthly_cloud_spend_micros', 'items'],
    );
    final val = BillingBudgetResponse(
      period: $checkedConvert('period', (v) => v as String),
      monthlyCloudSpendMicros: $checkedConvert(
        'monthly_cloud_spend_micros',
        (v) => (v as num).toInt(),
      ),
      budget: $checkedConvert(
        'budget',
        (v) =>
            v == null ? null : UsageBudget.fromJson(v as Map<String, dynamic>),
      ),
      items: $checkedConvert(
        'items',
        (v) => (v as List<dynamic>)
            .map((e) => UsageBudget.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {'monthlyCloudSpendMicros': 'monthly_cloud_spend_micros'},
);

Map<String, dynamic> _$BillingBudgetResponseToJson(
  BillingBudgetResponse instance,
) => <String, dynamic>{
  'period': instance.period,
  'monthly_cloud_spend_micros': instance.monthlyCloudSpendMicros,
  'budget': ?instance.budget?.toJson(),
  'items': instance.items.map((e) => e.toJson()).toList(),
};
