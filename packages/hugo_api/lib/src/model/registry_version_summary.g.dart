// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'registry_version_summary.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$RegistryVersionSummaryCWProxy {
  RegistryVersionSummary version(String version);

  RegistryVersionSummary digest(String digest);

  RegistryVersionSummary signature(String? signature);

  RegistryVersionSummary blobSha(String blobSha);

  RegistryVersionSummary permissions(Object? permissions);

  RegistryVersionSummary priceMicros(int priceMicros);

  RegistryVersionSummary revoked(bool revoked);

  RegistryVersionSummary revokedAt(DateTime? revokedAt);

  RegistryVersionSummary publishedAt(DateTime publishedAt);

  RegistryVersionSummary downloadUrl(String? downloadUrl);

  RegistryVersionSummary downloadExpiresAt(DateTime? downloadExpiresAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RegistryVersionSummary(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RegistryVersionSummary(...).copyWith(id: 12, name: "My name")
  /// ````
  RegistryVersionSummary call({
    String version,
    String digest,
    String? signature,
    String blobSha,
    Object? permissions,
    int priceMicros,
    bool revoked,
    DateTime? revokedAt,
    DateTime publishedAt,
    String? downloadUrl,
    DateTime? downloadExpiresAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfRegistryVersionSummary.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfRegistryVersionSummary.copyWith.fieldName(...)`
class _$RegistryVersionSummaryCWProxyImpl
    implements _$RegistryVersionSummaryCWProxy {
  const _$RegistryVersionSummaryCWProxyImpl(this._value);

  final RegistryVersionSummary _value;

  @override
  RegistryVersionSummary version(String version) => this(version: version);

  @override
  RegistryVersionSummary digest(String digest) => this(digest: digest);

  @override
  RegistryVersionSummary signature(String? signature) =>
      this(signature: signature);

  @override
  RegistryVersionSummary blobSha(String blobSha) => this(blobSha: blobSha);

  @override
  RegistryVersionSummary permissions(Object? permissions) =>
      this(permissions: permissions);

  @override
  RegistryVersionSummary priceMicros(int priceMicros) =>
      this(priceMicros: priceMicros);

  @override
  RegistryVersionSummary revoked(bool revoked) => this(revoked: revoked);

  @override
  RegistryVersionSummary revokedAt(DateTime? revokedAt) =>
      this(revokedAt: revokedAt);

  @override
  RegistryVersionSummary publishedAt(DateTime publishedAt) =>
      this(publishedAt: publishedAt);

  @override
  RegistryVersionSummary downloadUrl(String? downloadUrl) =>
      this(downloadUrl: downloadUrl);

  @override
  RegistryVersionSummary downloadExpiresAt(DateTime? downloadExpiresAt) =>
      this(downloadExpiresAt: downloadExpiresAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RegistryVersionSummary(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RegistryVersionSummary(...).copyWith(id: 12, name: "My name")
  /// ````
  RegistryVersionSummary call({
    Object? version = const $CopyWithPlaceholder(),
    Object? digest = const $CopyWithPlaceholder(),
    Object? signature = const $CopyWithPlaceholder(),
    Object? blobSha = const $CopyWithPlaceholder(),
    Object? permissions = const $CopyWithPlaceholder(),
    Object? priceMicros = const $CopyWithPlaceholder(),
    Object? revoked = const $CopyWithPlaceholder(),
    Object? revokedAt = const $CopyWithPlaceholder(),
    Object? publishedAt = const $CopyWithPlaceholder(),
    Object? downloadUrl = const $CopyWithPlaceholder(),
    Object? downloadExpiresAt = const $CopyWithPlaceholder(),
  }) {
    return RegistryVersionSummary(
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as String,
      digest: digest == const $CopyWithPlaceholder()
          ? _value.digest
          // ignore: cast_nullable_to_non_nullable
          : digest as String,
      signature: signature == const $CopyWithPlaceholder()
          ? _value.signature
          // ignore: cast_nullable_to_non_nullable
          : signature as String?,
      blobSha: blobSha == const $CopyWithPlaceholder()
          ? _value.blobSha
          // ignore: cast_nullable_to_non_nullable
          : blobSha as String,
      permissions: permissions == const $CopyWithPlaceholder()
          ? _value.permissions
          // ignore: cast_nullable_to_non_nullable
          : permissions as Object?,
      priceMicros: priceMicros == const $CopyWithPlaceholder()
          ? _value.priceMicros
          // ignore: cast_nullable_to_non_nullable
          : priceMicros as int,
      revoked: revoked == const $CopyWithPlaceholder()
          ? _value.revoked
          // ignore: cast_nullable_to_non_nullable
          : revoked as bool,
      revokedAt: revokedAt == const $CopyWithPlaceholder()
          ? _value.revokedAt
          // ignore: cast_nullable_to_non_nullable
          : revokedAt as DateTime?,
      publishedAt: publishedAt == const $CopyWithPlaceholder()
          ? _value.publishedAt
          // ignore: cast_nullable_to_non_nullable
          : publishedAt as DateTime,
      downloadUrl: downloadUrl == const $CopyWithPlaceholder()
          ? _value.downloadUrl
          // ignore: cast_nullable_to_non_nullable
          : downloadUrl as String?,
      downloadExpiresAt: downloadExpiresAt == const $CopyWithPlaceholder()
          ? _value.downloadExpiresAt
          // ignore: cast_nullable_to_non_nullable
          : downloadExpiresAt as DateTime?,
    );
  }
}

extension $RegistryVersionSummaryCopyWith on RegistryVersionSummary {
  /// Returns a callable class that can be used as follows: `instanceOfRegistryVersionSummary.copyWith(...)` or like so:`instanceOfRegistryVersionSummary.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$RegistryVersionSummaryCWProxy get copyWith =>
      _$RegistryVersionSummaryCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

RegistryVersionSummary _$RegistryVersionSummaryFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'RegistryVersionSummary',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'version',
        'digest',
        'blob_sha',
        'price_micros',
        'revoked',
        'published_at',
      ],
    );
    final val = RegistryVersionSummary(
      version: $checkedConvert('version', (v) => v as String),
      digest: $checkedConvert('digest', (v) => v as String),
      signature: $checkedConvert('signature', (v) => v as String?),
      blobSha: $checkedConvert('blob_sha', (v) => v as String),
      permissions: $checkedConvert('permissions', (v) => v),
      priceMicros: $checkedConvert('price_micros', (v) => (v as num).toInt()),
      revoked: $checkedConvert('revoked', (v) => v as bool),
      revokedAt: $checkedConvert(
        'revoked_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      publishedAt: $checkedConvert(
        'published_at',
        (v) => DateTime.parse(v as String),
      ),
      downloadUrl: $checkedConvert('download_url', (v) => v as String?),
      downloadExpiresAt: $checkedConvert(
        'download_expires_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'blobSha': 'blob_sha',
    'priceMicros': 'price_micros',
    'revokedAt': 'revoked_at',
    'publishedAt': 'published_at',
    'downloadUrl': 'download_url',
    'downloadExpiresAt': 'download_expires_at',
  },
);

Map<String, dynamic> _$RegistryVersionSummaryToJson(
  RegistryVersionSummary instance,
) => <String, dynamic>{
  'version': instance.version,
  'digest': instance.digest,
  'signature': ?instance.signature,
  'blob_sha': instance.blobSha,
  'permissions': ?instance.permissions,
  'price_micros': instance.priceMicros,
  'revoked': instance.revoked,
  'revoked_at': ?instance.revokedAt?.toIso8601String(),
  'published_at': instance.publishedAt.toIso8601String(),
  'download_url': ?instance.downloadUrl,
  'download_expires_at': ?instance.downloadExpiresAt?.toIso8601String(),
};
