// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'publisher_key_info.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PublisherKeyInfoCWProxy {
  PublisherKeyInfo id(String id);

  PublisherKeyInfo publisherId(String publisherId);

  PublisherKeyInfo publicKey(String publicKey);

  PublisherKeyInfo publicKeyPem(String? publicKeyPem);

  PublisherKeyInfo fingerprint(String fingerprint);

  PublisherKeyInfo revoked(bool revoked);

  PublisherKeyInfo revokedAt(DateTime? revokedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PublisherKeyInfo(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PublisherKeyInfo(...).copyWith(id: 12, name: "My name")
  /// ````
  PublisherKeyInfo call({
    String id,
    String publisherId,
    String publicKey,
    String? publicKeyPem,
    String fingerprint,
    bool revoked,
    DateTime? revokedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPublisherKeyInfo.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPublisherKeyInfo.copyWith.fieldName(...)`
class _$PublisherKeyInfoCWProxyImpl implements _$PublisherKeyInfoCWProxy {
  const _$PublisherKeyInfoCWProxyImpl(this._value);

  final PublisherKeyInfo _value;

  @override
  PublisherKeyInfo id(String id) => this(id: id);

  @override
  PublisherKeyInfo publisherId(String publisherId) =>
      this(publisherId: publisherId);

  @override
  PublisherKeyInfo publicKey(String publicKey) => this(publicKey: publicKey);

  @override
  PublisherKeyInfo publicKeyPem(String? publicKeyPem) =>
      this(publicKeyPem: publicKeyPem);

  @override
  PublisherKeyInfo fingerprint(String fingerprint) =>
      this(fingerprint: fingerprint);

  @override
  PublisherKeyInfo revoked(bool revoked) => this(revoked: revoked);

  @override
  PublisherKeyInfo revokedAt(DateTime? revokedAt) => this(revokedAt: revokedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PublisherKeyInfo(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PublisherKeyInfo(...).copyWith(id: 12, name: "My name")
  /// ````
  PublisherKeyInfo call({
    Object? id = const $CopyWithPlaceholder(),
    Object? publisherId = const $CopyWithPlaceholder(),
    Object? publicKey = const $CopyWithPlaceholder(),
    Object? publicKeyPem = const $CopyWithPlaceholder(),
    Object? fingerprint = const $CopyWithPlaceholder(),
    Object? revoked = const $CopyWithPlaceholder(),
    Object? revokedAt = const $CopyWithPlaceholder(),
  }) {
    return PublisherKeyInfo(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      publisherId: publisherId == const $CopyWithPlaceholder()
          ? _value.publisherId
          // ignore: cast_nullable_to_non_nullable
          : publisherId as String,
      publicKey: publicKey == const $CopyWithPlaceholder()
          ? _value.publicKey
          // ignore: cast_nullable_to_non_nullable
          : publicKey as String,
      publicKeyPem: publicKeyPem == const $CopyWithPlaceholder()
          ? _value.publicKeyPem
          // ignore: cast_nullable_to_non_nullable
          : publicKeyPem as String?,
      fingerprint: fingerprint == const $CopyWithPlaceholder()
          ? _value.fingerprint
          // ignore: cast_nullable_to_non_nullable
          : fingerprint as String,
      revoked: revoked == const $CopyWithPlaceholder()
          ? _value.revoked
          // ignore: cast_nullable_to_non_nullable
          : revoked as bool,
      revokedAt: revokedAt == const $CopyWithPlaceholder()
          ? _value.revokedAt
          // ignore: cast_nullable_to_non_nullable
          : revokedAt as DateTime?,
    );
  }
}

extension $PublisherKeyInfoCopyWith on PublisherKeyInfo {
  /// Returns a callable class that can be used as follows: `instanceOfPublisherKeyInfo.copyWith(...)` or like so:`instanceOfPublisherKeyInfo.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PublisherKeyInfoCWProxy get copyWith => _$PublisherKeyInfoCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PublisherKeyInfo _$PublisherKeyInfoFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'PublisherKeyInfo',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'id',
            'publisher_id',
            'public_key',
            'fingerprint',
            'revoked',
          ],
        );
        final val = PublisherKeyInfo(
          id: $checkedConvert('id', (v) => v as String),
          publisherId: $checkedConvert('publisher_id', (v) => v as String),
          publicKey: $checkedConvert('public_key', (v) => v as String),
          publicKeyPem: $checkedConvert('public_key_pem', (v) => v as String?),
          fingerprint: $checkedConvert('fingerprint', (v) => v as String),
          revoked: $checkedConvert('revoked', (v) => v as bool),
          revokedAt: $checkedConvert(
            'revoked_at',
            (v) => v == null ? null : DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'publisherId': 'publisher_id',
        'publicKey': 'public_key',
        'publicKeyPem': 'public_key_pem',
        'revokedAt': 'revoked_at',
      },
    );

Map<String, dynamic> _$PublisherKeyInfoToJson(PublisherKeyInfo instance) =>
    <String, dynamic>{
      'id': instance.id,
      'publisher_id': instance.publisherId,
      'public_key': instance.publicKey,
      'public_key_pem': ?instance.publicKeyPem,
      'fingerprint': instance.fingerprint,
      'revoked': instance.revoked,
      'revoked_at': ?instance.revokedAt?.toIso8601String(),
    };
