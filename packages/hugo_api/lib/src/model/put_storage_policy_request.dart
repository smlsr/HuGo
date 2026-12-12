//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/storage_tier.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'put_storage_policy_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PutStoragePolicyRequest {
  /// Returns a new [PutStoragePolicyRequest] instance.
  PutStoragePolicyRequest({

    required  this.deviceId,

     this.defaultTier,

    required  this.cacheCapBytes,

     this.evictionPolicy,

     this.protectAuthProfiles,
  });

  @JsonKey(
    
    name: r'device_id',
    required: true,
    includeIfNull: false,
  )


  final String deviceId;



  @JsonKey(
    
    name: r'default_tier',
    required: false,
    includeIfNull: false,
  )


  final StorageTier? defaultTier;



          // minimum: 1
  @JsonKey(
    
    name: r'cache_cap_bytes',
    required: true,
    includeIfNull: false,
  )


  final int cacheCapBytes;



  @JsonKey(
    
    name: r'eviction_policy',
    required: false,
    includeIfNull: false,
  )


  final PutStoragePolicyRequestEvictionPolicyEnum? evictionPolicy;



      /// Must remain true (`browser_auth_profiles` is strictly protected from cache eviction and Clear Cache).
  @JsonKey(
    
    name: r'protect_auth_profiles',
    required: false,
    includeIfNull: false,
  )


  final bool? protectAuthProfiles;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PutStoragePolicyRequest &&
      other.deviceId == deviceId &&
      other.defaultTier == defaultTier &&
      other.cacheCapBytes == cacheCapBytes &&
      other.evictionPolicy == evictionPolicy &&
      other.protectAuthProfiles == protectAuthProfiles;

    @override
    int get hashCode =>
        deviceId.hashCode +
        defaultTier.hashCode +
        cacheCapBytes.hashCode +
        evictionPolicy.hashCode +
        protectAuthProfiles.hashCode;

  factory PutStoragePolicyRequest.fromJson(Map<String, dynamic> json) => _$PutStoragePolicyRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PutStoragePolicyRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum PutStoragePolicyRequestEvictionPolicyEnum {
@JsonValue(r'lru_unpinned')
lruUnpinned(r'lru_unpinned');

const PutStoragePolicyRequestEvictionPolicyEnum(this.value);

final String value;

@override
String toString() => value;
}


