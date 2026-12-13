// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'gatherer_source.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$GathererSourceCWProxy {
  GathererSource id(String id);

  GathererSource bundleId(String bundleId);

  GathererSource sourceKind(ResearchSourceKind sourceKind);

  GathererSource uri(String uri);

  GathererSource title(String? title);

  GathererSource snapshotBlobSha(String? snapshotBlobSha);

  GathererSource contentHash(String? contentHash);

  GathererSource tainted(bool tainted);

  GathererSource fetchedAt(DateTime fetchedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `GathererSource(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// GathererSource(...).copyWith(id: 12, name: "My name")
  /// ````
  GathererSource call({
    String id,
    String bundleId,
    ResearchSourceKind sourceKind,
    String uri,
    String? title,
    String? snapshotBlobSha,
    String? contentHash,
    bool tainted,
    DateTime fetchedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfGathererSource.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfGathererSource.copyWith.fieldName(...)`
class _$GathererSourceCWProxyImpl implements _$GathererSourceCWProxy {
  const _$GathererSourceCWProxyImpl(this._value);

  final GathererSource _value;

  @override
  GathererSource id(String id) => this(id: id);

  @override
  GathererSource bundleId(String bundleId) => this(bundleId: bundleId);

  @override
  GathererSource sourceKind(ResearchSourceKind sourceKind) =>
      this(sourceKind: sourceKind);

  @override
  GathererSource uri(String uri) => this(uri: uri);

  @override
  GathererSource title(String? title) => this(title: title);

  @override
  GathererSource snapshotBlobSha(String? snapshotBlobSha) =>
      this(snapshotBlobSha: snapshotBlobSha);

  @override
  GathererSource contentHash(String? contentHash) =>
      this(contentHash: contentHash);

  @override
  GathererSource tainted(bool tainted) => this(tainted: tainted);

  @override
  GathererSource fetchedAt(DateTime fetchedAt) => this(fetchedAt: fetchedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `GathererSource(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// GathererSource(...).copyWith(id: 12, name: "My name")
  /// ````
  GathererSource call({
    Object? id = const $CopyWithPlaceholder(),
    Object? bundleId = const $CopyWithPlaceholder(),
    Object? sourceKind = const $CopyWithPlaceholder(),
    Object? uri = const $CopyWithPlaceholder(),
    Object? title = const $CopyWithPlaceholder(),
    Object? snapshotBlobSha = const $CopyWithPlaceholder(),
    Object? contentHash = const $CopyWithPlaceholder(),
    Object? tainted = const $CopyWithPlaceholder(),
    Object? fetchedAt = const $CopyWithPlaceholder(),
  }) {
    return GathererSource(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      bundleId: bundleId == const $CopyWithPlaceholder()
          ? _value.bundleId
          // ignore: cast_nullable_to_non_nullable
          : bundleId as String,
      sourceKind: sourceKind == const $CopyWithPlaceholder()
          ? _value.sourceKind
          // ignore: cast_nullable_to_non_nullable
          : sourceKind as ResearchSourceKind,
      uri: uri == const $CopyWithPlaceholder()
          ? _value.uri
          // ignore: cast_nullable_to_non_nullable
          : uri as String,
      title: title == const $CopyWithPlaceholder()
          ? _value.title
          // ignore: cast_nullable_to_non_nullable
          : title as String?,
      snapshotBlobSha: snapshotBlobSha == const $CopyWithPlaceholder()
          ? _value.snapshotBlobSha
          // ignore: cast_nullable_to_non_nullable
          : snapshotBlobSha as String?,
      contentHash: contentHash == const $CopyWithPlaceholder()
          ? _value.contentHash
          // ignore: cast_nullable_to_non_nullable
          : contentHash as String?,
      tainted: tainted == const $CopyWithPlaceholder()
          ? _value.tainted
          // ignore: cast_nullable_to_non_nullable
          : tainted as bool,
      fetchedAt: fetchedAt == const $CopyWithPlaceholder()
          ? _value.fetchedAt
          // ignore: cast_nullable_to_non_nullable
          : fetchedAt as DateTime,
    );
  }
}

extension $GathererSourceCopyWith on GathererSource {
  /// Returns a callable class that can be used as follows: `instanceOfGathererSource.copyWith(...)` or like so:`instanceOfGathererSource.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$GathererSourceCWProxy get copyWith => _$GathererSourceCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

GathererSource _$GathererSourceFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'GathererSource',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'id',
            'bundle_id',
            'source_kind',
            'uri',
            'tainted',
            'fetched_at',
          ],
        );
        final val = GathererSource(
          id: $checkedConvert('id', (v) => v as String),
          bundleId: $checkedConvert('bundle_id', (v) => v as String),
          sourceKind: $checkedConvert(
            'source_kind',
            (v) => $enumDecode(_$ResearchSourceKindEnumMap, v),
          ),
          uri: $checkedConvert('uri', (v) => v as String),
          title: $checkedConvert('title', (v) => v as String?),
          snapshotBlobSha: $checkedConvert(
            'snapshot_blob_sha',
            (v) => v as String?,
          ),
          contentHash: $checkedConvert('content_hash', (v) => v as String?),
          tainted: $checkedConvert('tainted', (v) => v as bool),
          fetchedAt: $checkedConvert(
            'fetched_at',
            (v) => DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'bundleId': 'bundle_id',
        'sourceKind': 'source_kind',
        'snapshotBlobSha': 'snapshot_blob_sha',
        'contentHash': 'content_hash',
        'fetchedAt': 'fetched_at',
      },
    );

Map<String, dynamic> _$GathererSourceToJson(GathererSource instance) =>
    <String, dynamic>{
      'id': instance.id,
      'bundle_id': instance.bundleId,
      'source_kind': _$ResearchSourceKindEnumMap[instance.sourceKind]!,
      'uri': instance.uri,
      'title': ?instance.title,
      'snapshot_blob_sha': ?instance.snapshotBlobSha,
      'content_hash': ?instance.contentHash,
      'tainted': instance.tainted,
      'fetched_at': instance.fetchedAt.toIso8601String(),
    };

const _$ResearchSourceKindEnumMap = {
  ResearchSourceKind.web: 'web',
  ResearchSourceKind.mcp: 'mcp',
  ResearchSourceKind.mail: 'mail',
  ResearchSourceKind.doc: 'doc',
  ResearchSourceKind.file: 'file',
};
