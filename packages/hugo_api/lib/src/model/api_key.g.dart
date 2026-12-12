// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'api_key.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ApiKeyCWProxy {
  ApiKey id(String id);

  ApiKey name(String name);

  ApiKey scopes(List<String> scopes);

  ApiKey lastUsedAt(DateTime? lastUsedAt);

  ApiKey revokedAt(DateTime? revokedAt);

  ApiKey createdAt(DateTime createdAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ApiKey(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ApiKey(...).copyWith(id: 12, name: "My name")
  /// ````
  ApiKey call({
    String id,
    String name,
    List<String> scopes,
    DateTime? lastUsedAt,
    DateTime? revokedAt,
    DateTime createdAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfApiKey.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfApiKey.copyWith.fieldName(...)`
class _$ApiKeyCWProxyImpl implements _$ApiKeyCWProxy {
  const _$ApiKeyCWProxyImpl(this._value);

  final ApiKey _value;

  @override
  ApiKey id(String id) => this(id: id);

  @override
  ApiKey name(String name) => this(name: name);

  @override
  ApiKey scopes(List<String> scopes) => this(scopes: scopes);

  @override
  ApiKey lastUsedAt(DateTime? lastUsedAt) => this(lastUsedAt: lastUsedAt);

  @override
  ApiKey revokedAt(DateTime? revokedAt) => this(revokedAt: revokedAt);

  @override
  ApiKey createdAt(DateTime createdAt) => this(createdAt: createdAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ApiKey(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ApiKey(...).copyWith(id: 12, name: "My name")
  /// ````
  ApiKey call({
    Object? id = const $CopyWithPlaceholder(),
    Object? name = const $CopyWithPlaceholder(),
    Object? scopes = const $CopyWithPlaceholder(),
    Object? lastUsedAt = const $CopyWithPlaceholder(),
    Object? revokedAt = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
  }) {
    return ApiKey(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String,
      scopes: scopes == const $CopyWithPlaceholder()
          ? _value.scopes
          // ignore: cast_nullable_to_non_nullable
          : scopes as List<String>,
      lastUsedAt: lastUsedAt == const $CopyWithPlaceholder()
          ? _value.lastUsedAt
          // ignore: cast_nullable_to_non_nullable
          : lastUsedAt as DateTime?,
      revokedAt: revokedAt == const $CopyWithPlaceholder()
          ? _value.revokedAt
          // ignore: cast_nullable_to_non_nullable
          : revokedAt as DateTime?,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime,
    );
  }
}

extension $ApiKeyCopyWith on ApiKey {
  /// Returns a callable class that can be used as follows: `instanceOfApiKey.copyWith(...)` or like so:`instanceOfApiKey.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ApiKeyCWProxy get copyWith => _$ApiKeyCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ApiKey _$ApiKeyFromJson(Map<String, dynamic> json) => $checkedCreate(
  'ApiKey',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const ['id', 'name', 'scopes', 'created_at'],
    );
    final val = ApiKey(
      id: $checkedConvert('id', (v) => v as String),
      name: $checkedConvert('name', (v) => v as String),
      scopes: $checkedConvert(
        'scopes',
        (v) => (v as List<dynamic>).map((e) => e as String).toList(),
      ),
      lastUsedAt: $checkedConvert(
        'last_used_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      revokedAt: $checkedConvert(
        'revoked_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      createdAt: $checkedConvert(
        'created_at',
        (v) => DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'lastUsedAt': 'last_used_at',
    'revokedAt': 'revoked_at',
    'createdAt': 'created_at',
  },
);

Map<String, dynamic> _$ApiKeyToJson(ApiKey instance) => <String, dynamic>{
  'id': instance.id,
  'name': instance.name,
  'scopes': instance.scopes,
  'last_used_at': ?instance.lastUsedAt?.toIso8601String(),
  'revoked_at': ?instance.revokedAt?.toIso8601String(),
  'created_at': instance.createdAt.toIso8601String(),
};
