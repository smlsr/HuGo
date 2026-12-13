// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'password_updated.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PasswordUpdatedCWProxy {
  PasswordUpdated updated(bool updated);

  PasswordUpdated mustChangePassword(bool mustChangePassword);

  PasswordUpdated updatedAt(DateTime updatedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PasswordUpdated(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PasswordUpdated(...).copyWith(id: 12, name: "My name")
  /// ````
  PasswordUpdated call({
    bool updated,
    bool mustChangePassword,
    DateTime updatedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPasswordUpdated.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPasswordUpdated.copyWith.fieldName(...)`
class _$PasswordUpdatedCWProxyImpl implements _$PasswordUpdatedCWProxy {
  const _$PasswordUpdatedCWProxyImpl(this._value);

  final PasswordUpdated _value;

  @override
  PasswordUpdated updated(bool updated) => this(updated: updated);

  @override
  PasswordUpdated mustChangePassword(bool mustChangePassword) =>
      this(mustChangePassword: mustChangePassword);

  @override
  PasswordUpdated updatedAt(DateTime updatedAt) => this(updatedAt: updatedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PasswordUpdated(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PasswordUpdated(...).copyWith(id: 12, name: "My name")
  /// ````
  PasswordUpdated call({
    Object? updated = const $CopyWithPlaceholder(),
    Object? mustChangePassword = const $CopyWithPlaceholder(),
    Object? updatedAt = const $CopyWithPlaceholder(),
  }) {
    return PasswordUpdated(
      updated: updated == const $CopyWithPlaceholder()
          ? _value.updated
          // ignore: cast_nullable_to_non_nullable
          : updated as bool,
      mustChangePassword: mustChangePassword == const $CopyWithPlaceholder()
          ? _value.mustChangePassword
          // ignore: cast_nullable_to_non_nullable
          : mustChangePassword as bool,
      updatedAt: updatedAt == const $CopyWithPlaceholder()
          ? _value.updatedAt
          // ignore: cast_nullable_to_non_nullable
          : updatedAt as DateTime,
    );
  }
}

extension $PasswordUpdatedCopyWith on PasswordUpdated {
  /// Returns a callable class that can be used as follows: `instanceOfPasswordUpdated.copyWith(...)` or like so:`instanceOfPasswordUpdated.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PasswordUpdatedCWProxy get copyWith => _$PasswordUpdatedCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PasswordUpdated _$PasswordUpdatedFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'PasswordUpdated',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const ['updated', 'must_change_password', 'updated_at'],
        );
        final val = PasswordUpdated(
          updated: $checkedConvert('updated', (v) => v as bool),
          mustChangePassword: $checkedConvert(
            'must_change_password',
            (v) => v as bool,
          ),
          updatedAt: $checkedConvert(
            'updated_at',
            (v) => DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'mustChangePassword': 'must_change_password',
        'updatedAt': 'updated_at',
      },
    );

Map<String, dynamic> _$PasswordUpdatedToJson(PasswordUpdated instance) =>
    <String, dynamic>{
      'updated': instance.updated,
      'must_change_password': instance.mustChangePassword,
      'updated_at': instance.updatedAt.toIso8601String(),
    };
