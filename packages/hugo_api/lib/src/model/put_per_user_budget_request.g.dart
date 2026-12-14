// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'put_per_user_budget_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PutPerUserBudgetRequestCWProxy {
  PutPerUserBudgetRequest enabled(bool enabled);

  PutPerUserBudgetRequest softBudgetCents(int softBudgetCents);

  PutPerUserBudgetRequest hardBudgetCents(int hardBudgetCents);

  PutPerUserBudgetRequest baseVersion(int? baseVersion);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PutPerUserBudgetRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PutPerUserBudgetRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PutPerUserBudgetRequest call({
    bool enabled,
    int softBudgetCents,
    int hardBudgetCents,
    int? baseVersion,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPutPerUserBudgetRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPutPerUserBudgetRequest.copyWith.fieldName(...)`
class _$PutPerUserBudgetRequestCWProxyImpl
    implements _$PutPerUserBudgetRequestCWProxy {
  const _$PutPerUserBudgetRequestCWProxyImpl(this._value);

  final PutPerUserBudgetRequest _value;

  @override
  PutPerUserBudgetRequest enabled(bool enabled) => this(enabled: enabled);

  @override
  PutPerUserBudgetRequest softBudgetCents(int softBudgetCents) =>
      this(softBudgetCents: softBudgetCents);

  @override
  PutPerUserBudgetRequest hardBudgetCents(int hardBudgetCents) =>
      this(hardBudgetCents: hardBudgetCents);

  @override
  PutPerUserBudgetRequest baseVersion(int? baseVersion) =>
      this(baseVersion: baseVersion);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PutPerUserBudgetRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PutPerUserBudgetRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PutPerUserBudgetRequest call({
    Object? enabled = const $CopyWithPlaceholder(),
    Object? softBudgetCents = const $CopyWithPlaceholder(),
    Object? hardBudgetCents = const $CopyWithPlaceholder(),
    Object? baseVersion = const $CopyWithPlaceholder(),
  }) {
    return PutPerUserBudgetRequest(
      enabled: enabled == const $CopyWithPlaceholder()
          ? _value.enabled
          // ignore: cast_nullable_to_non_nullable
          : enabled as bool,
      softBudgetCents: softBudgetCents == const $CopyWithPlaceholder()
          ? _value.softBudgetCents
          // ignore: cast_nullable_to_non_nullable
          : softBudgetCents as int,
      hardBudgetCents: hardBudgetCents == const $CopyWithPlaceholder()
          ? _value.hardBudgetCents
          // ignore: cast_nullable_to_non_nullable
          : hardBudgetCents as int,
      baseVersion: baseVersion == const $CopyWithPlaceholder()
          ? _value.baseVersion
          // ignore: cast_nullable_to_non_nullable
          : baseVersion as int?,
    );
  }
}

extension $PutPerUserBudgetRequestCopyWith on PutPerUserBudgetRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPutPerUserBudgetRequest.copyWith(...)` or like so:`instanceOfPutPerUserBudgetRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PutPerUserBudgetRequestCWProxy get copyWith =>
      _$PutPerUserBudgetRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PutPerUserBudgetRequest _$PutPerUserBudgetRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PutPerUserBudgetRequest',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const ['enabled', 'soft_budget_cents', 'hard_budget_cents'],
    );
    final val = PutPerUserBudgetRequest(
      enabled: $checkedConvert('enabled', (v) => v as bool),
      softBudgetCents: $checkedConvert(
        'soft_budget_cents',
        (v) => (v as num).toInt(),
      ),
      hardBudgetCents: $checkedConvert(
        'hard_budget_cents',
        (v) => (v as num).toInt(),
      ),
      baseVersion: $checkedConvert('base_version', (v) => (v as num?)?.toInt()),
    );
    return val;
  },
  fieldKeyMap: const {
    'softBudgetCents': 'soft_budget_cents',
    'hardBudgetCents': 'hard_budget_cents',
    'baseVersion': 'base_version',
  },
);

Map<String, dynamic> _$PutPerUserBudgetRequestToJson(
  PutPerUserBudgetRequest instance,
) => <String, dynamic>{
  'enabled': instance.enabled,
  'soft_budget_cents': instance.softBudgetCents,
  'hard_budget_cents': instance.hardBudgetCents,
  'base_version': ?instance.baseVersion,
};
