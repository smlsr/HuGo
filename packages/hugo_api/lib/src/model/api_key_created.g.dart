// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'api_key_created.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ApiKeyCreatedCWProxy {
  ApiKeyCreated id(String id);

  ApiKeyCreated name(String name);

  ApiKeyCreated scopes(List<String> scopes);

  ApiKeyCreated key(String? key);

  ApiKeyCreated lastUsedAt(DateTime? lastUsedAt);

  ApiKeyCreated revokedAt(DateTime? revokedAt);

  ApiKeyCreated createdAt(DateTime createdAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ApiKeyCreated(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ApiKeyCreated(...).copyWith(id: 12, name: "My name")
  /// ````
  ApiKeyCreated call({
    String id,
    String name,
    List<String> scopes,
    String? key,
    DateTime? lastUsedAt,
    DateTime? revokedAt,
    DateTime createdAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfApiKeyCreated.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfApiKeyCreated.copyWith.fieldName(...)`
class _$ApiKeyCreatedCWProxyImpl implements _$ApiKeyCreatedCWProxy {
  const _$ApiKeyCreatedCWProxyImpl(this._value);

  final ApiKeyCreated _value;

  @override
  ApiKeyCreated id(String id) => this(id: id);

  @override
  ApiKeyCreated name(String name) => this(name: name);

  @override
  ApiKeyCreated scopes(List<String> scopes) => this(scopes: scopes);

  @override
  ApiKeyCreated key(String? key) => this(key: key);

  @override
  ApiKeyCreated lastUsedAt(DateTime? lastUsedAt) =>
      this(lastUsedAt: lastUsedAt);

  @override
  ApiKeyCreated revokedAt(DateTime? revokedAt) => this(revokedAt: revokedAt);

  @override
  ApiKeyCreated createdAt(DateTime createdAt) => this(createdAt: createdAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ApiKeyCreated(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ApiKeyCreated(...).copyWith(id: 12, name: "My name")
  /// ````
  ApiKeyCreated call({
    Object? id = const $CopyWithPlaceholder(),
    Object? name = const $CopyWithPlaceholder(),
    Object? scopes = const $CopyWithPlaceholder(),
    Object? key = const $CopyWithPlaceholder(),
    Object? lastUsedAt = const $CopyWithPlaceholder(),
    Object? revokedAt = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
  }) {
    return ApiKeyCreated(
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
      key: key == const $CopyWithPlaceholder()
          ? _value.key
          // ignore: cast_nullable_to_non_nullable
          : key as String?,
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

extension $ApiKeyCreatedCopyWith on ApiKeyCreated {
  /// Returns a callable class that can be used as follows: `instanceOfApiKeyCreated.copyWith(...)` or like so:`instanceOfApiKeyCreated.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ApiKeyCreatedCWProxy get copyWith => _$ApiKeyCreatedCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ApiKeyCreated _$ApiKeyCreatedFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'ApiKeyCreated',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const ['id', 'name', 'scopes', 'created_at'],
        );
        final val = ApiKeyCreated(
          id: $checkedConvert('id', (v) => v as String),
          name: $checkedConvert('name', (v) => v as String),
          scopes: $checkedConvert(
            'scopes',
            (v) => (v as List<dynamic>).map((e) => e as String).toList(),
          ),
          key: $checkedConvert('key', (v) => v as String?),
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

Map<String, dynamic> _$ApiKeyCreatedToJson(ApiKeyCreated instance) =>
    <String, dynamic>{
      'id': instance.id,
      'name': instance.name,
      'scopes': instance.scopes,
      'key': ?instance.key,
      'last_used_at': ?instance.lastUsedAt?.toIso8601String(),
      'revoked_at': ?instance.revokedAt?.toIso8601String(),
      'created_at': instance.createdAt.toIso8601String(),
    };
