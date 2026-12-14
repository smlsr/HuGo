// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'team_permission_delete_result.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$TeamPermissionDeleteResultCWProxy {
  TeamPermissionDeleteResult deleted(bool deleted);

  TeamPermissionDeleteResult id(String id);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `TeamPermissionDeleteResult(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// TeamPermissionDeleteResult(...).copyWith(id: 12, name: "My name")
  /// ````
  TeamPermissionDeleteResult call({bool deleted, String id});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfTeamPermissionDeleteResult.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfTeamPermissionDeleteResult.copyWith.fieldName(...)`
class _$TeamPermissionDeleteResultCWProxyImpl
    implements _$TeamPermissionDeleteResultCWProxy {
  const _$TeamPermissionDeleteResultCWProxyImpl(this._value);

  final TeamPermissionDeleteResult _value;

  @override
  TeamPermissionDeleteResult deleted(bool deleted) => this(deleted: deleted);

  @override
  TeamPermissionDeleteResult id(String id) => this(id: id);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `TeamPermissionDeleteResult(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// TeamPermissionDeleteResult(...).copyWith(id: 12, name: "My name")
  /// ````
  TeamPermissionDeleteResult call({
    Object? deleted = const $CopyWithPlaceholder(),
    Object? id = const $CopyWithPlaceholder(),
  }) {
    return TeamPermissionDeleteResult(
      deleted: deleted == const $CopyWithPlaceholder()
          ? _value.deleted
          // ignore: cast_nullable_to_non_nullable
          : deleted as bool,
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
    );
  }
}

extension $TeamPermissionDeleteResultCopyWith on TeamPermissionDeleteResult {
  /// Returns a callable class that can be used as follows: `instanceOfTeamPermissionDeleteResult.copyWith(...)` or like so:`instanceOfTeamPermissionDeleteResult.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$TeamPermissionDeleteResultCWProxy get copyWith =>
      _$TeamPermissionDeleteResultCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

TeamPermissionDeleteResult _$TeamPermissionDeleteResultFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('TeamPermissionDeleteResult', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['deleted', 'id']);
  final val = TeamPermissionDeleteResult(
    deleted: $checkedConvert('deleted', (v) => v as bool),
    id: $checkedConvert('id', (v) => v as String),
  );
  return val;
});

Map<String, dynamic> _$TeamPermissionDeleteResultToJson(
  TeamPermissionDeleteResult instance,
) => <String, dynamic>{'deleted': instance.deleted, 'id': instance.id};
