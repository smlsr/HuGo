// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_admin_record.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformAdminRecordCWProxy {
  PlatformAdminRecord id(String? id);

  PlatformAdminRecord email(String? email);

  PlatformAdminRecord roleLabel(String? roleLabel);

  PlatformAdminRecord lastActiveAt(DateTime? lastActiveAt);

  PlatformAdminRecord isLastActiveAdmin(bool? isLastActiveAdmin);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformAdminRecord(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformAdminRecord(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformAdminRecord call({
    String? id,
    String? email,
    String? roleLabel,
    DateTime? lastActiveAt,
    bool? isLastActiveAdmin,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformAdminRecord.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformAdminRecord.copyWith.fieldName(...)`
class _$PlatformAdminRecordCWProxyImpl implements _$PlatformAdminRecordCWProxy {
  const _$PlatformAdminRecordCWProxyImpl(this._value);

  final PlatformAdminRecord _value;

  @override
  PlatformAdminRecord id(String? id) => this(id: id);

  @override
  PlatformAdminRecord email(String? email) => this(email: email);

  @override
  PlatformAdminRecord roleLabel(String? roleLabel) =>
      this(roleLabel: roleLabel);

  @override
  PlatformAdminRecord lastActiveAt(DateTime? lastActiveAt) =>
      this(lastActiveAt: lastActiveAt);

  @override
  PlatformAdminRecord isLastActiveAdmin(bool? isLastActiveAdmin) =>
      this(isLastActiveAdmin: isLastActiveAdmin);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformAdminRecord(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformAdminRecord(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformAdminRecord call({
    Object? id = const $CopyWithPlaceholder(),
    Object? email = const $CopyWithPlaceholder(),
    Object? roleLabel = const $CopyWithPlaceholder(),
    Object? lastActiveAt = const $CopyWithPlaceholder(),
    Object? isLastActiveAdmin = const $CopyWithPlaceholder(),
  }) {
    return PlatformAdminRecord(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String?,
      email: email == const $CopyWithPlaceholder()
          ? _value.email
          // ignore: cast_nullable_to_non_nullable
          : email as String?,
      roleLabel: roleLabel == const $CopyWithPlaceholder()
          ? _value.roleLabel
          // ignore: cast_nullable_to_non_nullable
          : roleLabel as String?,
      lastActiveAt: lastActiveAt == const $CopyWithPlaceholder()
          ? _value.lastActiveAt
          // ignore: cast_nullable_to_non_nullable
          : lastActiveAt as DateTime?,
      isLastActiveAdmin: isLastActiveAdmin == const $CopyWithPlaceholder()
          ? _value.isLastActiveAdmin
          // ignore: cast_nullable_to_non_nullable
          : isLastActiveAdmin as bool?,
    );
  }
}

extension $PlatformAdminRecordCopyWith on PlatformAdminRecord {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformAdminRecord.copyWith(...)` or like so:`instanceOfPlatformAdminRecord.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformAdminRecordCWProxy get copyWith =>
      _$PlatformAdminRecordCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformAdminRecord _$PlatformAdminRecordFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'PlatformAdminRecord',
      json,
      ($checkedConvert) {
        final val = PlatformAdminRecord(
          id: $checkedConvert('id', (v) => v as String?),
          email: $checkedConvert('email', (v) => v as String?),
          roleLabel: $checkedConvert('role_label', (v) => v as String?),
          lastActiveAt: $checkedConvert(
            'last_active_at',
            (v) => v == null ? null : DateTime.parse(v as String),
          ),
          isLastActiveAdmin: $checkedConvert(
            'is_last_active_admin',
            (v) => v as bool?,
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'roleLabel': 'role_label',
        'lastActiveAt': 'last_active_at',
        'isLastActiveAdmin': 'is_last_active_admin',
      },
    );

Map<String, dynamic> _$PlatformAdminRecordToJson(
  PlatformAdminRecord instance,
) => <String, dynamic>{
  'id': ?instance.id,
  'email': ?instance.email,
  'role_label': ?instance.roleLabel,
  'last_active_at': ?instance.lastActiveAt?.toIso8601String(),
  'is_last_active_admin': ?instance.isLastActiveAdmin,
};
