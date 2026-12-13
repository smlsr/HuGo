// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'showcase_trigger.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ShowcaseTriggerCWProxy {
  ShowcaseTrigger kind(String kind);

  ShowcaseTrigger spec(Map<String, Object?> spec);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ShowcaseTrigger(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ShowcaseTrigger(...).copyWith(id: 12, name: "My name")
  /// ````
  ShowcaseTrigger call({String kind, Map<String, Object?> spec});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfShowcaseTrigger.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfShowcaseTrigger.copyWith.fieldName(...)`
class _$ShowcaseTriggerCWProxyImpl implements _$ShowcaseTriggerCWProxy {
  const _$ShowcaseTriggerCWProxyImpl(this._value);

  final ShowcaseTrigger _value;

  @override
  ShowcaseTrigger kind(String kind) => this(kind: kind);

  @override
  ShowcaseTrigger spec(Map<String, Object?> spec) => this(spec: spec);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ShowcaseTrigger(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ShowcaseTrigger(...).copyWith(id: 12, name: "My name")
  /// ````
  ShowcaseTrigger call({
    Object? kind = const $CopyWithPlaceholder(),
    Object? spec = const $CopyWithPlaceholder(),
  }) {
    return ShowcaseTrigger(
      kind: kind == const $CopyWithPlaceholder()
          ? _value.kind
          // ignore: cast_nullable_to_non_nullable
          : kind as String,
      spec: spec == const $CopyWithPlaceholder()
          ? _value.spec
          // ignore: cast_nullable_to_non_nullable
          : spec as Map<String, Object?>,
    );
  }
}

extension $ShowcaseTriggerCopyWith on ShowcaseTrigger {
  /// Returns a callable class that can be used as follows: `instanceOfShowcaseTrigger.copyWith(...)` or like so:`instanceOfShowcaseTrigger.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ShowcaseTriggerCWProxy get copyWith => _$ShowcaseTriggerCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ShowcaseTrigger _$ShowcaseTriggerFromJson(Map<String, dynamic> json) =>
    $checkedCreate('ShowcaseTrigger', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['kind', 'spec']);
      final val = ShowcaseTrigger(
        kind: $checkedConvert('kind', (v) => v as String),
        spec: $checkedConvert('spec', (v) => v as Map<String, dynamic>),
      );
      return val;
    });

Map<String, dynamic> _$ShowcaseTriggerToJson(ShowcaseTrigger instance) =>
    <String, dynamic>{'kind': instance.kind, 'spec': instance.spec};
