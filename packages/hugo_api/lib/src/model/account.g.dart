// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'account.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$AccountCWProxy {
  Account id(String? id);

  Account name(String? name);

  Account slug(String? slug);

  Account planId(String? planId);

  Account createdAt(DateTime? createdAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Account(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Account(...).copyWith(id: 12, name: "My name")
  /// ````
  Account call({
    String? id,
    String? name,
    String? slug,
    String? planId,
    DateTime? createdAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfAccount.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfAccount.copyWith.fieldName(...)`
class _$AccountCWProxyImpl implements _$AccountCWProxy {
  const _$AccountCWProxyImpl(this._value);

  final Account _value;

  @override
  Account id(String? id) => this(id: id);

  @override
  Account name(String? name) => this(name: name);

  @override
  Account slug(String? slug) => this(slug: slug);

  @override
  Account planId(String? planId) => this(planId: planId);

  @override
  Account createdAt(DateTime? createdAt) => this(createdAt: createdAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Account(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Account(...).copyWith(id: 12, name: "My name")
  /// ````
  Account call({
    Object? id = const $CopyWithPlaceholder(),
    Object? name = const $CopyWithPlaceholder(),
    Object? slug = const $CopyWithPlaceholder(),
    Object? planId = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
  }) {
    return Account(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String?,
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String?,
      slug: slug == const $CopyWithPlaceholder()
          ? _value.slug
          // ignore: cast_nullable_to_non_nullable
          : slug as String?,
      planId: planId == const $CopyWithPlaceholder()
          ? _value.planId
          // ignore: cast_nullable_to_non_nullable
          : planId as String?,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime?,
    );
  }
}

extension $AccountCopyWith on Account {
  /// Returns a callable class that can be used as follows: `instanceOfAccount.copyWith(...)` or like so:`instanceOfAccount.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$AccountCWProxy get copyWith => _$AccountCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

Account _$AccountFromJson(Map<String, dynamic> json) =>
    $checkedCreate('Account', json, ($checkedConvert) {
      final val = Account(
        id: $checkedConvert('id', (v) => v as String?),
        name: $checkedConvert('name', (v) => v as String?),
        slug: $checkedConvert('slug', (v) => v as String?),
        planId: $checkedConvert('plan_id', (v) => v as String?),
        createdAt: $checkedConvert(
          'created_at',
          (v) => v == null ? null : DateTime.parse(v as String),
        ),
      );
      return val;
    }, fieldKeyMap: const {'planId': 'plan_id', 'createdAt': 'created_at'});

Map<String, dynamic> _$AccountToJson(Account instance) => <String, dynamic>{
  'id': ?instance.id,
  'name': ?instance.name,
  'slug': ?instance.slug,
  'plan_id': ?instance.planId,
  'created_at': ?instance.createdAt?.toIso8601String(),
};
