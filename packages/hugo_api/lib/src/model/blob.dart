//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/storage_category.dart';
import 'package:hugo_api/src/model/storage_tier.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'blob.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class Blob {
  /// Returns a new [Blob] instance.
  Blob({

    required  this.sha256,

    required  this.size,

    required  this.contentType,

    required  this.createdAt,

    required  this.exists,

     this.uploadUrl,

     this.uploadMethod,

     this.uploadHeaders,

     this.uploadExpiresAt,

     this.downloadUrl,

     this.downloadExpiresAt,

     this.storageTier,

     this.category,

     this.pinned,

     this.cloudSynced,

     this.lastAccessedAt,

     this.deviceId,
  });

      /// Lowercase 64-character hex SHA-256 content digest.
  @JsonKey(
    
    name: r'sha256',
    required: true,
    includeIfNull: false,
  )


  final String sha256;



      /// Exact blob size in bytes.
  @JsonKey(
    
    name: r'size',
    required: true,
    includeIfNull: false,
  )


  final int size;



      /// MIME media type of the blob.
  @JsonKey(
    
    name: r'content_type',
    required: true,
    includeIfNull: false,
  )


  final String contentType;



      /// UTC timestamp when the blob was stored or upload session was initialized.
  @JsonKey(
    
    name: r'created_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime createdAt;



      /// True when the blob already exists for the caller's tenant and no upload URL is issued.
  @JsonKey(
    
    name: r'exists',
    required: true,
    includeIfNull: false,
  )


  final bool exists;



      /// Short-lived pre-signed HTTP PUT URL issued when `exists` is false; omitted when `exists` is true or finalized.
  @JsonKey(
    
    name: r'upload_url',
    required: false,
    includeIfNull: false,
  )


  final String? uploadUrl;



      /// HTTP method required for `upload_url` (`PUT` when issued).
  @JsonKey(
    
    name: r'upload_method',
    required: false,
    includeIfNull: false,
  )


  final String? uploadMethod;



      /// Signed HTTP headers that must accompany the upload PUT request.
  @JsonKey(
    
    name: r'upload_headers',
    required: false,
    includeIfNull: false,
  )


  final Map<String, String>? uploadHeaders;



      /// UTC expiry timestamp of `upload_url`.
  @JsonKey(
    
    name: r'upload_expires_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? uploadExpiresAt;



      /// Short-lived pre-signed HTTP GET URL for streaming directly from object storage.
  @JsonKey(
    
    name: r'download_url',
    required: false,
    includeIfNull: false,
  )


  final String? downloadUrl;



      /// UTC expiry timestamp of `download_url`.
  @JsonKey(
    
    name: r'download_expires_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? downloadExpiresAt;



  @JsonKey(
    
    name: r'storage_tier',
    required: false,
    includeIfNull: false,
  )


  final StorageTier? storageTier;



  @JsonKey(
    
    name: r'category',
    required: false,
    includeIfNull: false,
  )


  final StorageCategory? category;



      /// CR-009 pin flag protecting local cache copies from LRU eviction.
  @JsonKey(
    
    name: r'pinned',
    required: false,
    includeIfNull: false,
  )


  final bool? pinned;



      /// CR-009 flag set to `true` once the blob is verified and finalized in cloud object storage.
  @JsonKey(
    
    name: r'cloud_synced',
    required: false,
    includeIfNull: false,
  )


  final bool? cloudSynced;



      /// CR-009 UTC timestamp when the blob was last uploaded or read.
  @JsonKey(
    
    name: r'last_accessed_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? lastAccessedAt;



      /// Optional companion device ULID owning the `storage_object_tiers` row.
  @JsonKey(
    
    name: r'device_id',
    required: false,
    includeIfNull: false,
  )


  final String? deviceId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is Blob &&
      other.sha256 == sha256 &&
      other.size == size &&
      other.contentType == contentType &&
      other.createdAt == createdAt &&
      other.exists == exists &&
      other.uploadUrl == uploadUrl &&
      other.uploadMethod == uploadMethod &&
      other.uploadHeaders == uploadHeaders &&
      other.uploadExpiresAt == uploadExpiresAt &&
      other.downloadUrl == downloadUrl &&
      other.downloadExpiresAt == downloadExpiresAt &&
      other.storageTier == storageTier &&
      other.category == category &&
      other.pinned == pinned &&
      other.cloudSynced == cloudSynced &&
      other.lastAccessedAt == lastAccessedAt &&
      other.deviceId == deviceId;

    @override
    int get hashCode =>
        sha256.hashCode +
        size.hashCode +
        contentType.hashCode +
        createdAt.hashCode +
        exists.hashCode +
        uploadUrl.hashCode +
        uploadMethod.hashCode +
        uploadHeaders.hashCode +
        uploadExpiresAt.hashCode +
        downloadUrl.hashCode +
        downloadExpiresAt.hashCode +
        storageTier.hashCode +
        category.hashCode +
        pinned.hashCode +
        cloudSynced.hashCode +
        lastAccessedAt.hashCode +
        deviceId.hashCode;

  factory Blob.fromJson(Map<String, dynamic> json) => _$BlobFromJson(json);

  Map<String, dynamic> toJson() => _$BlobToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

