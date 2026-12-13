// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'showcase_grant.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ShowcaseGrantCWProxy {
  ShowcaseGrant kind(String kind);

  ShowcaseGrant ref(String ref);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ShowcaseGrant(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ShowcaseGrant(...).copyWith(id: 12, name: "My name")
  /// ````
  ShowcaseGrant call({String kind, String ref});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfShowcaseGrant.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfShowcaseGrant.copyWith.fieldName(...)`
class _$ShowcaseGrantCWProxyImpl implements _$ShowcaseGrantCWProxy {
  const _$ShowcaseGrantCWProxyImpl(this._value);

  final ShowcaseGrant _value;

  @override
  ShowcaseGrant kind(String kind) => this(kind: kind);

  @override
  ShowcaseGrant ref(String ref) => this(ref: ref);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ShowcaseGrant(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ShowcaseGrant(...).copyWith(id: 12, name: "My name")
  /// ````
  ShowcaseGrant call({
    Object? kind = const $CopyWithPlaceholder(),
    Object? ref = const $CopyWithPlaceholder(),
  }) {
    return ShowcaseGrant(
      kind: kind == const $CopyWithPlaceholder()
          ? _value.kind
          // ignore: cast_nullable_to_non_nullable
          : kind as String,
      ref: ref == const $CopyWithPlaceholder()
          ? _value.ref
          // ignore: cast_nullable_to_non_nullable
          : ref as String,
    );
  }
}

extension $ShowcaseGrantCopyWith on ShowcaseGrant {
  /// Returns a callable class that can be used as follows: `instanceOfShowcaseGrant.copyWith(...)` or like so:`instanceOfShowcaseGrant.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ShowcaseGrantCWProxy get copyWith => _$ShowcaseGrantCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ShowcaseGrant _$ShowcaseGrantFromJson(Map<String, dynamic> json) =>
    $checkedCreate('ShowcaseGrant', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['kind', 'ref']);
      final val = ShowcaseGrant(
        kind: $checkedConvert('kind', (v) => v as String),
        ref: $checkedConvert('ref', (v) => v as String),
      );
      return val;
    });

Map<String, dynamic> _$ShowcaseGrantToJson(ShowcaseGrant instance) =>
    <String, dynamic>{'kind': instance.kind, 'ref': instance.ref};
