// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'per_user_budget_config.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PerUserBudgetConfigCWProxy {
  PerUserBudgetConfig enabled(bool enabled);

  PerUserBudgetConfig softBudgetCents(int softBudgetCents);

  PerUserBudgetConfig hardBudgetCents(int hardBudgetCents);

  PerUserBudgetConfig version(int version);

  PerUserBudgetConfig updatedBy(String? updatedBy);

  PerUserBudgetConfig updatedAt(DateTime? updatedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PerUserBudgetConfig(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PerUserBudgetConfig(...).copyWith(id: 12, name: "My name")
  /// ````
  PerUserBudgetConfig call({
    bool enabled,
    int softBudgetCents,
    int hardBudgetCents,
    int version,
    String? updatedBy,
    DateTime? updatedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPerUserBudgetConfig.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPerUserBudgetConfig.copyWith.fieldName(...)`
class _$PerUserBudgetConfigCWProxyImpl implements _$PerUserBudgetConfigCWProxy {
  const _$PerUserBudgetConfigCWProxyImpl(this._value);

  final PerUserBudgetConfig _value;

  @override
  PerUserBudgetConfig enabled(bool enabled) => this(enabled: enabled);

  @override
  PerUserBudgetConfig softBudgetCents(int softBudgetCents) =>
      this(softBudgetCents: softBudgetCents);

  @override
  PerUserBudgetConfig hardBudgetCents(int hardBudgetCents) =>
      this(hardBudgetCents: hardBudgetCents);

  @override
  PerUserBudgetConfig version(int version) => this(version: version);

  @override
  PerUserBudgetConfig updatedBy(String? updatedBy) =>
      this(updatedBy: updatedBy);

  @override
  PerUserBudgetConfig updatedAt(DateTime? updatedAt) =>
      this(updatedAt: updatedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PerUserBudgetConfig(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PerUserBudgetConfig(...).copyWith(id: 12, name: "My name")
  /// ````
  PerUserBudgetConfig call({
    Object? enabled = const $CopyWithPlaceholder(),
    Object? softBudgetCents = const $CopyWithPlaceholder(),
    Object? hardBudgetCents = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
    Object? updatedBy = const $CopyWithPlaceholder(),
    Object? updatedAt = const $CopyWithPlaceholder(),
  }) {
    return PerUserBudgetConfig(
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
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as int,
      updatedBy: updatedBy == const $CopyWithPlaceholder()
          ? _value.updatedBy
          // ignore: cast_nullable_to_non_nullable
          : updatedBy as String?,
      updatedAt: updatedAt == const $CopyWithPlaceholder()
          ? _value.updatedAt
          // ignore: cast_nullable_to_non_nullable
          : updatedAt as DateTime?,
    );
  }
}

extension $PerUserBudgetConfigCopyWith on PerUserBudgetConfig {
  /// Returns a callable class that can be used as follows: `instanceOfPerUserBudgetConfig.copyWith(...)` or like so:`instanceOfPerUserBudgetConfig.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PerUserBudgetConfigCWProxy get copyWith =>
      _$PerUserBudgetConfigCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PerUserBudgetConfig _$PerUserBudgetConfigFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'PerUserBudgetConfig',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'enabled',
            'soft_budget_cents',
            'hard_budget_cents',
            'version',
          ],
        );
        final val = PerUserBudgetConfig(
          enabled: $checkedConvert('enabled', (v) => v as bool),
          softBudgetCents: $checkedConvert(
            'soft_budget_cents',
            (v) => (v as num).toInt(),
          ),
          hardBudgetCents: $checkedConvert(
            'hard_budget_cents',
            (v) => (v as num).toInt(),
          ),
          version: $checkedConvert('version', (v) => (v as num).toInt()),
          updatedBy: $checkedConvert('updated_by', (v) => v as String?),
          updatedAt: $checkedConvert(
            'updated_at',
            (v) => v == null ? null : DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'softBudgetCents': 'soft_budget_cents',
        'hardBudgetCents': 'hard_budget_cents',
        'updatedBy': 'updated_by',
        'updatedAt': 'updated_at',
      },
    );

Map<String, dynamic> _$PerUserBudgetConfigToJson(
  PerUserBudgetConfig instance,
) => <String, dynamic>{
  'enabled': instance.enabled,
  'soft_budget_cents': instance.softBudgetCents,
  'hard_budget_cents': instance.hardBudgetCents,
  'version': instance.version,
  'updated_by': ?instance.updatedBy,
  'updated_at': ?instance.updatedAt?.toIso8601String(),
};
