// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'account_model_policy_bundle.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$AccountModelPolicyBundleCWProxy {
  AccountModelPolicyBundle defaultPolicy(AccountModelPolicy? defaultPolicy);

  AccountModelPolicyBundle items(List<AccountModelPolicy> items);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AccountModelPolicyBundle(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AccountModelPolicyBundle(...).copyWith(id: 12, name: "My name")
  /// ````
  AccountModelPolicyBundle call({
    AccountModelPolicy? defaultPolicy,
    List<AccountModelPolicy> items,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfAccountModelPolicyBundle.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfAccountModelPolicyBundle.copyWith.fieldName(...)`
class _$AccountModelPolicyBundleCWProxyImpl
    implements _$AccountModelPolicyBundleCWProxy {
  const _$AccountModelPolicyBundleCWProxyImpl(this._value);

  final AccountModelPolicyBundle _value;

  @override
  AccountModelPolicyBundle defaultPolicy(AccountModelPolicy? defaultPolicy) =>
      this(defaultPolicy: defaultPolicy);

  @override
  AccountModelPolicyBundle items(List<AccountModelPolicy> items) =>
      this(items: items);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AccountModelPolicyBundle(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AccountModelPolicyBundle(...).copyWith(id: 12, name: "My name")
  /// ````
  AccountModelPolicyBundle call({
    Object? defaultPolicy = const $CopyWithPlaceholder(),
    Object? items = const $CopyWithPlaceholder(),
  }) {
    return AccountModelPolicyBundle(
      defaultPolicy: defaultPolicy == const $CopyWithPlaceholder()
          ? _value.defaultPolicy
          // ignore: cast_nullable_to_non_nullable
          : defaultPolicy as AccountModelPolicy?,
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<AccountModelPolicy>,
    );
  }
}

extension $AccountModelPolicyBundleCopyWith on AccountModelPolicyBundle {
  /// Returns a callable class that can be used as follows: `instanceOfAccountModelPolicyBundle.copyWith(...)` or like so:`instanceOfAccountModelPolicyBundle.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$AccountModelPolicyBundleCWProxy get copyWith =>
      _$AccountModelPolicyBundleCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

AccountModelPolicyBundle _$AccountModelPolicyBundleFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'AccountModelPolicyBundle',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['items']);
    final val = AccountModelPolicyBundle(
      defaultPolicy: $checkedConvert(
        'default_policy',
        (v) => v == null
            ? null
            : AccountModelPolicy.fromJson(v as Map<String, dynamic>),
      ),
      items: $checkedConvert(
        'items',
        (v) => (v as List<dynamic>)
            .map((e) => AccountModelPolicy.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {'defaultPolicy': 'default_policy'},
);

Map<String, dynamic> _$AccountModelPolicyBundleToJson(
  AccountModelPolicyBundle instance,
) => <String, dynamic>{
  'default_policy': ?instance.defaultPolicy?.toJson(),
  'items': instance.items.map((e) => e.toJson()).toList(),
};
