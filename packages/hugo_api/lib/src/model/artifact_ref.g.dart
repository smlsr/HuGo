// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'artifact_ref.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ArtifactRefCWProxy {
  ArtifactRef blobId(String blobId);

  ArtifactRef sha256(String sha256);

  ArtifactRef mimeType(String? mimeType);

  ArtifactRef filename(String? filename);

  ArtifactRef sizeBytes(int? sizeBytes);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ArtifactRef(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ArtifactRef(...).copyWith(id: 12, name: "My name")
  /// ````
  ArtifactRef call({
    String blobId,
    String sha256,
    String? mimeType,
    String? filename,
    int? sizeBytes,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfArtifactRef.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfArtifactRef.copyWith.fieldName(...)`
class _$ArtifactRefCWProxyImpl implements _$ArtifactRefCWProxy {
  const _$ArtifactRefCWProxyImpl(this._value);

  final ArtifactRef _value;

  @override
  ArtifactRef blobId(String blobId) => this(blobId: blobId);

  @override
  ArtifactRef sha256(String sha256) => this(sha256: sha256);

  @override
  ArtifactRef mimeType(String? mimeType) => this(mimeType: mimeType);

  @override
  ArtifactRef filename(String? filename) => this(filename: filename);

  @override
  ArtifactRef sizeBytes(int? sizeBytes) => this(sizeBytes: sizeBytes);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ArtifactRef(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ArtifactRef(...).copyWith(id: 12, name: "My name")
  /// ````
  ArtifactRef call({
    Object? blobId = const $CopyWithPlaceholder(),
    Object? sha256 = const $CopyWithPlaceholder(),
    Object? mimeType = const $CopyWithPlaceholder(),
    Object? filename = const $CopyWithPlaceholder(),
    Object? sizeBytes = const $CopyWithPlaceholder(),
  }) {
    return ArtifactRef(
      blobId: blobId == const $CopyWithPlaceholder()
          ? _value.blobId
          // ignore: cast_nullable_to_non_nullable
          : blobId as String,
      sha256: sha256 == const $CopyWithPlaceholder()
          ? _value.sha256
          // ignore: cast_nullable_to_non_nullable
          : sha256 as String,
      mimeType: mimeType == const $CopyWithPlaceholder()
          ? _value.mimeType
          // ignore: cast_nullable_to_non_nullable
          : mimeType as String?,
      filename: filename == const $CopyWithPlaceholder()
          ? _value.filename
          // ignore: cast_nullable_to_non_nullable
          : filename as String?,
      sizeBytes: sizeBytes == const $CopyWithPlaceholder()
          ? _value.sizeBytes
          // ignore: cast_nullable_to_non_nullable
          : sizeBytes as int?,
    );
  }
}

extension $ArtifactRefCopyWith on ArtifactRef {
  /// Returns a callable class that can be used as follows: `instanceOfArtifactRef.copyWith(...)` or like so:`instanceOfArtifactRef.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ArtifactRefCWProxy get copyWith => _$ArtifactRefCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ArtifactRef _$ArtifactRefFromJson(Map<String, dynamic> json) => $checkedCreate(
  'ArtifactRef',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['blob_id', 'sha256']);
    final val = ArtifactRef(
      blobId: $checkedConvert('blob_id', (v) => v as String),
      sha256: $checkedConvert('sha256', (v) => v as String),
      mimeType: $checkedConvert('mime_type', (v) => v as String?),
      filename: $checkedConvert('filename', (v) => v as String?),
      sizeBytes: $checkedConvert('size_bytes', (v) => (v as num?)?.toInt()),
    );
    return val;
  },
  fieldKeyMap: const {
    'blobId': 'blob_id',
    'mimeType': 'mime_type',
    'sizeBytes': 'size_bytes',
  },
);

Map<String, dynamic> _$ArtifactRefToJson(ArtifactRef instance) =>
    <String, dynamic>{
      'blob_id': instance.blobId,
      'sha256': instance.sha256,
      'mime_type': ?instance.mimeType,
      'filename': ?instance.filename,
      'size_bytes': ?instance.sizeBytes,
    };
