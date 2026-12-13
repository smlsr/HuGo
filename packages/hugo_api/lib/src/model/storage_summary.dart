//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/storage_category_usage.dart';
import 'package:hugo_api/src/model/storage_tier.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'storage_summary.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class StorageSummary {
  /// Returns a new [StorageSummary] instance.
  StorageSummary({

    required  this.deviceId,

    required  this.defaultTier,

    required  this.cacheCapBytes,

    required  this.totalBytes,

    required  this.localCacheBytes,

    required  this.pinnedBytes,

    required  this.evictableBytes,

    required  this.protectAuthProfiles,

    required  this.categories,

    required  this.updatedAt,
  });

  @JsonKey(
    
    name: r'device_id',
    required: true,
    includeIfNull: false,
  )


  final String deviceId;



  @JsonKey(
    
    name: r'default_tier',
    required: true,
    includeIfNull: false,
  )


  final StorageTier defaultTier;



          // minimum: 1
  @JsonKey(
    
    name: r'cache_cap_bytes',
    required: true,
    includeIfNull: false,
  )


  final int cacheCapBytes;



          // minimum: 0
  @JsonKey(
    
    name: r'total_bytes',
    required: true,
    includeIfNull: false,
  )


  final int totalBytes;



          // minimum: 0
  @JsonKey(
    
    name: r'local_cache_bytes',
    required: true,
    includeIfNull: false,
  )


  final int localCacheBytes;



          // minimum: 0
  @JsonKey(
    
    name: r'pinned_bytes',
    required: true,
    includeIfNull: false,
  )


  final int pinnedBytes;



          // minimum: 0
  @JsonKey(
    
    name: r'evictable_bytes',
    required: true,
    includeIfNull: false,
  )


  final int evictableBytes;



  @JsonKey(
    
    name: r'protect_auth_profiles',
    required: true,
    includeIfNull: false,
  )


  final bool protectAuthProfiles;



  @JsonKey(
    
    name: r'categories',
    required: true,
    includeIfNull: false,
  )


  final List<StorageCategoryUsage> categories;



  @JsonKey(
    
    name: r'updated_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime updatedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is StorageSummary &&
      other.deviceId == deviceId &&
      other.defaultTier == defaultTier &&
      other.cacheCapBytes == cacheCapBytes &&
      other.totalBytes == totalBytes &&
      other.localCacheBytes == localCacheBytes &&
      other.pinnedBytes == pinnedBytes &&
      other.evictableBytes == evictableBytes &&
      other.protectAuthProfiles == protectAuthProfiles &&
      other.categories == categories &&
      other.updatedAt == updatedAt;

    @override
    int get hashCode =>
        deviceId.hashCode +
        defaultTier.hashCode +
        cacheCapBytes.hashCode +
        totalBytes.hashCode +
        localCacheBytes.hashCode +
        pinnedBytes.hashCode +
        evictableBytes.hashCode +
        protectAuthProfiles.hashCode +
        categories.hashCode +
        updatedAt.hashCode;

  factory StorageSummary.fromJson(Map<String, dynamic> json) => _$StorageSummaryFromJson(json);

  Map<String, dynamic> toJson() => _$StorageSummaryToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

