//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/storage_category.dart';
import 'package:hugo_api/src/model/storage_tier.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'storage_object.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class StorageObject {
  /// Returns a new [StorageObject] instance.
  StorageObject({

    required  this.id,

    required  this.deviceId,

    required  this.blobSha,

    required  this.category,

    required  this.tier,

    required  this.sizeBytes,

    required  this.pinned,

    required  this.cloudSynced,

    required  this.lastAccessedAt,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'device_id',
    required: true,
    includeIfNull: false,
  )


  final String deviceId;



  @JsonKey(
    
    name: r'blob_sha',
    required: true,
    includeIfNull: false,
  )


  final String blobSha;



  @JsonKey(
    
    name: r'category',
    required: true,
    includeIfNull: false,
  )


  final StorageCategory category;



  @JsonKey(
    
    name: r'tier',
    required: true,
    includeIfNull: false,
  )


  final StorageTier tier;



          // minimum: 0
  @JsonKey(
    
    name: r'size_bytes',
    required: true,
    includeIfNull: false,
  )


  final int sizeBytes;



  @JsonKey(
    
    name: r'pinned',
    required: true,
    includeIfNull: false,
  )


  final bool pinned;



  @JsonKey(
    
    name: r'cloud_synced',
    required: true,
    includeIfNull: false,
  )


  final bool cloudSynced;



  @JsonKey(
    
    name: r'last_accessed_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime lastAccessedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is StorageObject &&
      other.id == id &&
      other.deviceId == deviceId &&
      other.blobSha == blobSha &&
      other.category == category &&
      other.tier == tier &&
      other.sizeBytes == sizeBytes &&
      other.pinned == pinned &&
      other.cloudSynced == cloudSynced &&
      other.lastAccessedAt == lastAccessedAt;

    @override
    int get hashCode =>
        id.hashCode +
        deviceId.hashCode +
        blobSha.hashCode +
        category.hashCode +
        tier.hashCode +
        sizeBytes.hashCode +
        pinned.hashCode +
        cloudSynced.hashCode +
        lastAccessedAt.hashCode;

  factory StorageObject.fromJson(Map<String, dynamic> json) => _$StorageObjectFromJson(json);

  Map<String, dynamic> toJson() => _$StorageObjectToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

