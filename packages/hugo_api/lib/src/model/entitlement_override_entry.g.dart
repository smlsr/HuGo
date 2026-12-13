// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'entitlement_override_entry.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$EntitlementOverrideEntryCWProxy {
  EntitlementOverrideEntry key(String key);

  EntitlementOverrideEntry value(Object? value);

  EntitlementOverrideEntry setBy(String setBy);

  EntitlementOverrideEntry reason(String reason);

  EntitlementOverrideEntry setAt(DateTime setAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `EntitlementOverrideEntry(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// EntitlementOverrideEntry(...).copyWith(id: 12, name: "My name")
  /// ````
  EntitlementOverrideEntry call({
    String key,
    Object? value,
    String setBy,
    String reason,
    DateTime setAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfEntitlementOverrideEntry.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfEntitlementOverrideEntry.copyWith.fieldName(...)`
class _$EntitlementOverrideEntryCWProxyImpl
    implements _$EntitlementOverrideEntryCWProxy {
  const _$EntitlementOverrideEntryCWProxyImpl(this._value);

  final EntitlementOverrideEntry _value;

  @override
  EntitlementOverrideEntry key(String key) => this(key: key);

  @override
  EntitlementOverrideEntry value(Object? value) => this(value: value);

  @override
  EntitlementOverrideEntry setBy(String setBy) => this(setBy: setBy);

  @override
  EntitlementOverrideEntry reason(String reason) => this(reason: reason);

  @override
  EntitlementOverrideEntry setAt(DateTime setAt) => this(setAt: setAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `EntitlementOverrideEntry(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// EntitlementOverrideEntry(...).copyWith(id: 12, name: "My name")
  /// ````
  EntitlementOverrideEntry call({
    Object? key = const $CopyWithPlaceholder(),
    Object? value = const $CopyWithPlaceholder(),
    Object? setBy = const $CopyWithPlaceholder(),
    Object? reason = const $CopyWithPlaceholder(),
    Object? setAt = const $CopyWithPlaceholder(),
  }) {
    return EntitlementOverrideEntry(
      key: key == const $CopyWithPlaceholder()
          ? _value.key
          // ignore: cast_nullable_to_non_nullable
          : key as String,
      value: value == const $CopyWithPlaceholder()
          ? _value.value
          // ignore: cast_nullable_to_non_nullable
          : value as Object?,
      setBy: setBy == const $CopyWithPlaceholder()
          ? _value.setBy
          // ignore: cast_nullable_to_non_nullable
          : setBy as String,
      reason: reason == const $CopyWithPlaceholder()
          ? _value.reason
          // ignore: cast_nullable_to_non_nullable
          : reason as String,
      setAt: setAt == const $CopyWithPlaceholder()
          ? _value.setAt
          // ignore: cast_nullable_to_non_nullable
          : setAt as DateTime,
    );
  }
}

extension $EntitlementOverrideEntryCopyWith on EntitlementOverrideEntry {
  /// Returns a callable class that can be used as follows: `instanceOfEntitlementOverrideEntry.copyWith(...)` or like so:`instanceOfEntitlementOverrideEntry.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$EntitlementOverrideEntryCWProxy get copyWith =>
      _$EntitlementOverrideEntryCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

EntitlementOverrideEntry _$EntitlementOverrideEntryFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'EntitlementOverrideEntry',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const ['key', 'value', 'set_by', 'reason', 'set_at'],
    );
    final val = EntitlementOverrideEntry(
      key: $checkedConvert('key', (v) => v as String),
      value: $checkedConvert('value', (v) => v),
      setBy: $checkedConvert('set_by', (v) => v as String),
      reason: $checkedConvert('reason', (v) => v as String),
      setAt: $checkedConvert('set_at', (v) => DateTime.parse(v as String)),
    );
    return val;
  },
  fieldKeyMap: const {'setBy': 'set_by', 'setAt': 'set_at'},
);

Map<String, dynamic> _$EntitlementOverrideEntryToJson(
  EntitlementOverrideEntry instance,
) => <String, dynamic>{
  'key': instance.key,
  'value': instance.value,
  'set_by': instance.setBy,
  'reason': instance.reason,
  'set_at': instance.setAt.toIso8601String(),
};
