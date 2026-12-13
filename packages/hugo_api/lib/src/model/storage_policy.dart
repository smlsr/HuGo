//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/storage_tier.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'storage_policy.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class StoragePolicy {
  /// Returns a new [StoragePolicy] instance.
  StoragePolicy({

    required  this.id,

    required  this.deviceId,

    required  this.defaultTier,

    required  this.cacheCapBytes,

    required  this.evictionPolicy,

    required  this.protectAuthProfiles,

    required  this.updatedAt,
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



  @JsonKey(
    
    name: r'eviction_policy',
    required: true,
    includeIfNull: false,
  )


  final StoragePolicyEvictionPolicyEnum evictionPolicy;



  @JsonKey(
    
    name: r'protect_auth_profiles',
    required: true,
    includeIfNull: false,
  )


  final bool protectAuthProfiles;



  @JsonKey(
    
    name: r'updated_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime updatedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is StoragePolicy &&
      other.id == id &&
      other.deviceId == deviceId &&
      other.defaultTier == defaultTier &&
      other.cacheCapBytes == cacheCapBytes &&
      other.evictionPolicy == evictionPolicy &&
      other.protectAuthProfiles == protectAuthProfiles &&
      other.updatedAt == updatedAt;

    @override
    int get hashCode =>
        id.hashCode +
        deviceId.hashCode +
        defaultTier.hashCode +
        cacheCapBytes.hashCode +
        evictionPolicy.hashCode +
        protectAuthProfiles.hashCode +
        updatedAt.hashCode;

  factory StoragePolicy.fromJson(Map<String, dynamic> json) => _$StoragePolicyFromJson(json);

  Map<String, dynamic> toJson() => _$StoragePolicyToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum StoragePolicyEvictionPolicyEnum {
@JsonValue(r'lru_unpinned')
lruUnpinned(r'lru_unpinned');

const StoragePolicyEvictionPolicyEnum(this.value);

final String value;

@override
String toString() => value;
}


