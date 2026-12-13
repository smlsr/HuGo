//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/research_source_kind.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'gatherer_source.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class GathererSource {
  /// Returns a new [GathererSource] instance.
  GathererSource({

    required  this.id,

    required  this.bundleId,

    required  this.sourceKind,

    required  this.uri,

     this.title,

     this.snapshotBlobSha,

     this.contentHash,

    required  this.tainted,

    required  this.fetchedAt,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'bundle_id',
    required: true,
    includeIfNull: false,
  )


  final String bundleId;



  @JsonKey(
    
    name: r'source_kind',
    required: true,
    includeIfNull: false,
  )


  final ResearchSourceKind sourceKind;



  @JsonKey(
    
    name: r'uri',
    required: true,
    includeIfNull: false,
  )


  final String uri;



  @JsonKey(
    
    name: r'title',
    required: false,
    includeIfNull: false,
  )


  final String? title;



  @JsonKey(
    
    name: r'snapshot_blob_sha',
    required: false,
    includeIfNull: false,
  )


  final String? snapshotBlobSha;



  @JsonKey(
    
    name: r'content_hash',
    required: false,
    includeIfNull: false,
  )


  final String? contentHash;



      /// Always `true` for untrusted evidence ingested by the Research Gatherer.
  @JsonKey(
    
    name: r'tainted',
    required: true,
    includeIfNull: false,
  )


  final bool tainted;



  @JsonKey(
    
    name: r'fetched_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime fetchedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is GathererSource &&
      other.id == id &&
      other.bundleId == bundleId &&
      other.sourceKind == sourceKind &&
      other.uri == uri &&
      other.title == title &&
      other.snapshotBlobSha == snapshotBlobSha &&
      other.contentHash == contentHash &&
      other.tainted == tainted &&
      other.fetchedAt == fetchedAt;

    @override
    int get hashCode =>
        id.hashCode +
        bundleId.hashCode +
        sourceKind.hashCode +
        uri.hashCode +
        title.hashCode +
        snapshotBlobSha.hashCode +
        contentHash.hashCode +
        tainted.hashCode +
        fetchedAt.hashCode;

  factory GathererSource.fromJson(Map<String, dynamic> json) => _$GathererSourceFromJson(json);

  Map<String, dynamic> toJson() => _$GathererSourceToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

