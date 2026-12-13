// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'public_client_download.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PublicClientDownloadCWProxy {
  PublicClientDownload label(String label);

  PublicClientDownload kind(String kind);

  PublicClientDownload arch(String arch);

  PublicClientDownload url(String url);

  PublicClientDownload sha256(String sha256);

  PublicClientDownload sizeBytes(int sizeBytes);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PublicClientDownload(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PublicClientDownload(...).copyWith(id: 12, name: "My name")
  /// ````
  PublicClientDownload call({
    String label,
    String kind,
    String arch,
    String url,
    String sha256,
    int sizeBytes,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPublicClientDownload.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPublicClientDownload.copyWith.fieldName(...)`
class _$PublicClientDownloadCWProxyImpl
    implements _$PublicClientDownloadCWProxy {
  const _$PublicClientDownloadCWProxyImpl(this._value);

  final PublicClientDownload _value;

  @override
  PublicClientDownload label(String label) => this(label: label);

  @override
  PublicClientDownload kind(String kind) => this(kind: kind);

  @override
  PublicClientDownload arch(String arch) => this(arch: arch);

  @override
  PublicClientDownload url(String url) => this(url: url);

  @override
  PublicClientDownload sha256(String sha256) => this(sha256: sha256);

  @override
  PublicClientDownload sizeBytes(int sizeBytes) => this(sizeBytes: sizeBytes);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PublicClientDownload(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PublicClientDownload(...).copyWith(id: 12, name: "My name")
  /// ````
  PublicClientDownload call({
    Object? label = const $CopyWithPlaceholder(),
    Object? kind = const $CopyWithPlaceholder(),
    Object? arch = const $CopyWithPlaceholder(),
    Object? url = const $CopyWithPlaceholder(),
    Object? sha256 = const $CopyWithPlaceholder(),
    Object? sizeBytes = const $CopyWithPlaceholder(),
  }) {
    return PublicClientDownload(
      label: label == const $CopyWithPlaceholder()
          ? _value.label
          // ignore: cast_nullable_to_non_nullable
          : label as String,
      kind: kind == const $CopyWithPlaceholder()
          ? _value.kind
          // ignore: cast_nullable_to_non_nullable
          : kind as String,
      arch: arch == const $CopyWithPlaceholder()
          ? _value.arch
          // ignore: cast_nullable_to_non_nullable
          : arch as String,
      url: url == const $CopyWithPlaceholder()
          ? _value.url
          // ignore: cast_nullable_to_non_nullable
          : url as String,
      sha256: sha256 == const $CopyWithPlaceholder()
          ? _value.sha256
          // ignore: cast_nullable_to_non_nullable
          : sha256 as String,
      sizeBytes: sizeBytes == const $CopyWithPlaceholder()
          ? _value.sizeBytes
          // ignore: cast_nullable_to_non_nullable
          : sizeBytes as int,
    );
  }
}

extension $PublicClientDownloadCopyWith on PublicClientDownload {
  /// Returns a callable class that can be used as follows: `instanceOfPublicClientDownload.copyWith(...)` or like so:`instanceOfPublicClientDownload.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PublicClientDownloadCWProxy get copyWith =>
      _$PublicClientDownloadCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PublicClientDownload _$PublicClientDownloadFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('PublicClientDownload', json, ($checkedConvert) {
  $checkKeys(
    json,
    requiredKeys: const ['label', 'kind', 'arch', 'url', 'sha256', 'sizeBytes'],
  );
  final val = PublicClientDownload(
    label: $checkedConvert('label', (v) => v as String),
    kind: $checkedConvert('kind', (v) => v as String),
    arch: $checkedConvert('arch', (v) => v as String),
    url: $checkedConvert('url', (v) => v as String),
    sha256: $checkedConvert('sha256', (v) => v as String),
    sizeBytes: $checkedConvert('sizeBytes', (v) => (v as num).toInt()),
  );
  return val;
});

Map<String, dynamic> _$PublicClientDownloadToJson(
  PublicClientDownload instance,
) => <String, dynamic>{
  'label': instance.label,
  'kind': instance.kind,
  'arch': instance.arch,
  'url': instance.url,
  'sha256': instance.sha256,
  'sizeBytes': instance.sizeBytes,
};
