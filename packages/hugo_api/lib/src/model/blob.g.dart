// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'blob.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BlobCWProxy {
  Blob sha256(String? sha256);

  Blob size(int? size);

  Blob contentType(String? contentType);

  Blob createdAt(DateTime? createdAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Blob(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Blob(...).copyWith(id: 12, name: "My name")
  /// ````
  Blob call({
    String? sha256,
    int? size,
    String? contentType,
    DateTime? createdAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBlob.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBlob.copyWith.fieldName(...)`
class _$BlobCWProxyImpl implements _$BlobCWProxy {
  const _$BlobCWProxyImpl(this._value);

  final Blob _value;

  @override
  Blob sha256(String? sha256) => this(sha256: sha256);

  @override
  Blob size(int? size) => this(size: size);

  @override
  Blob contentType(String? contentType) => this(contentType: contentType);

  @override
  Blob createdAt(DateTime? createdAt) => this(createdAt: createdAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Blob(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Blob(...).copyWith(id: 12, name: "My name")
  /// ````
  Blob call({
    Object? sha256 = const $CopyWithPlaceholder(),
    Object? size = const $CopyWithPlaceholder(),
    Object? contentType = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
  }) {
    return Blob(
      sha256: sha256 == const $CopyWithPlaceholder()
          ? _value.sha256
          // ignore: cast_nullable_to_non_nullable
          : sha256 as String?,
      size: size == const $CopyWithPlaceholder()
          ? _value.size
          // ignore: cast_nullable_to_non_nullable
          : size as int?,
      contentType: contentType == const $CopyWithPlaceholder()
          ? _value.contentType
          // ignore: cast_nullable_to_non_nullable
          : contentType as String?,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime?,
    );
  }
}

extension $BlobCopyWith on Blob {
  /// Returns a callable class that can be used as follows: `instanceOfBlob.copyWith(...)` or like so:`instanceOfBlob.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BlobCWProxy get copyWith => _$BlobCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

Blob _$BlobFromJson(Map<String, dynamic> json) => $checkedCreate(
  'Blob',
  json,
  ($checkedConvert) {
    final val = Blob(
      sha256: $checkedConvert('sha256', (v) => v as String?),
      size: $checkedConvert('size', (v) => (v as num?)?.toInt()),
      contentType: $checkedConvert('content_type', (v) => v as String?),
      createdAt: $checkedConvert(
        'created_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {'contentType': 'content_type', 'createdAt': 'created_at'},
);

Map<String, dynamic> _$BlobToJson(Blob instance) => <String, dynamic>{
  'sha256': ?instance.sha256,
  'size': ?instance.size,
  'content_type': ?instance.contentType,
  'created_at': ?instance.createdAt?.toIso8601String(),
};
