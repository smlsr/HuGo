// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'my_permissions.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$MyPermissionsCWProxy {
  MyPermissions sub(String sub);

  MyPermissions accountId(String accountId);

  MyPermissions domain(String domain);

  MyPermissions permissions(List<PermissionPair> permissions);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `MyPermissions(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// MyPermissions(...).copyWith(id: 12, name: "My name")
  /// ````
  MyPermissions call({
    String sub,
    String accountId,
    String domain,
    List<PermissionPair> permissions,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfMyPermissions.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfMyPermissions.copyWith.fieldName(...)`
class _$MyPermissionsCWProxyImpl implements _$MyPermissionsCWProxy {
  const _$MyPermissionsCWProxyImpl(this._value);

  final MyPermissions _value;

  @override
  MyPermissions sub(String sub) => this(sub: sub);

  @override
  MyPermissions accountId(String accountId) => this(accountId: accountId);

  @override
  MyPermissions domain(String domain) => this(domain: domain);

  @override
  MyPermissions permissions(List<PermissionPair> permissions) =>
      this(permissions: permissions);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `MyPermissions(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// MyPermissions(...).copyWith(id: 12, name: "My name")
  /// ````
  MyPermissions call({
    Object? sub = const $CopyWithPlaceholder(),
    Object? accountId = const $CopyWithPlaceholder(),
    Object? domain = const $CopyWithPlaceholder(),
    Object? permissions = const $CopyWithPlaceholder(),
  }) {
    return MyPermissions(
      sub: sub == const $CopyWithPlaceholder()
          ? _value.sub
          // ignore: cast_nullable_to_non_nullable
          : sub as String,
      accountId: accountId == const $CopyWithPlaceholder()
          ? _value.accountId
          // ignore: cast_nullable_to_non_nullable
          : accountId as String,
      domain: domain == const $CopyWithPlaceholder()
          ? _value.domain
          // ignore: cast_nullable_to_non_nullable
          : domain as String,
      permissions: permissions == const $CopyWithPlaceholder()
          ? _value.permissions
          // ignore: cast_nullable_to_non_nullable
          : permissions as List<PermissionPair>,
    );
  }
}

extension $MyPermissionsCopyWith on MyPermissions {
  /// Returns a callable class that can be used as follows: `instanceOfMyPermissions.copyWith(...)` or like so:`instanceOfMyPermissions.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$MyPermissionsCWProxy get copyWith => _$MyPermissionsCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

MyPermissions _$MyPermissionsFromJson(Map<String, dynamic> json) =>
    $checkedCreate('MyPermissions', json, ($checkedConvert) {
      $checkKeys(
        json,
        requiredKeys: const ['sub', 'account_id', 'domain', 'permissions'],
      );
      final val = MyPermissions(
        sub: $checkedConvert('sub', (v) => v as String),
        accountId: $checkedConvert('account_id', (v) => v as String),
        domain: $checkedConvert('domain', (v) => v as String),
        permissions: $checkedConvert(
          'permissions',
          (v) => (v as List<dynamic>)
              .map((e) => PermissionPair.fromJson(e as Map<String, dynamic>))
              .toList(),
        ),
      );
      return val;
    }, fieldKeyMap: const {'accountId': 'account_id'});

Map<String, dynamic> _$MyPermissionsToJson(MyPermissions instance) =>
    <String, dynamic>{
      'sub': instance.sub,
      'account_id': instance.accountId,
      'domain': instance.domain,
      'permissions': instance.permissions.map((e) => e.toJson()).toList(),
    };
