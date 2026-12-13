//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'clear_local_cache_result.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ClearLocalCacheResult {
  /// Returns a new [ClearLocalCacheResult] instance.
  ClearLocalCacheResult({

    required  this.deviceId,

    required  this.evictedCount,

    required  this.freedBytes,

    required  this.remainingBytes,

    required  this.skippedPinned,

    required  this.skippedUnsynced,

    required  this.protectedAuthProfilesKept,
  });

  @JsonKey(
    
    name: r'device_id',
    required: true,
    includeIfNull: false,
  )


  final String deviceId;



          // minimum: 0
  @JsonKey(
    
    name: r'evicted_count',
    required: true,
    includeIfNull: false,
  )


  final int evictedCount;



          // minimum: 0
  @JsonKey(
    
    name: r'freed_bytes',
    required: true,
    includeIfNull: false,
  )


  final int freedBytes;



          // minimum: 0
  @JsonKey(
    
    name: r'remaining_bytes',
    required: true,
    includeIfNull: false,
  )


  final int remainingBytes;



          // minimum: 0
  @JsonKey(
    
    name: r'skipped_pinned',
    required: true,
    includeIfNull: false,
  )


  final int skippedPinned;



          // minimum: 0
  @JsonKey(
    
    name: r'skipped_unsynced',
    required: true,
    includeIfNull: false,
  )


  final int skippedUnsynced;



  @JsonKey(
    
    name: r'protected_auth_profiles_kept',
    required: true,
    includeIfNull: false,
  )


  final bool protectedAuthProfilesKept;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ClearLocalCacheResult &&
      other.deviceId == deviceId &&
      other.evictedCount == evictedCount &&
      other.freedBytes == freedBytes &&
      other.remainingBytes == remainingBytes &&
      other.skippedPinned == skippedPinned &&
      other.skippedUnsynced == skippedUnsynced &&
      other.protectedAuthProfilesKept == protectedAuthProfilesKept;

    @override
    int get hashCode =>
        deviceId.hashCode +
        evictedCount.hashCode +
        freedBytes.hashCode +
        remainingBytes.hashCode +
        skippedPinned.hashCode +
        skippedUnsynced.hashCode +
        protectedAuthProfilesKept.hashCode;

  factory ClearLocalCacheResult.fromJson(Map<String, dynamic> json) => _$ClearLocalCacheResultFromJson(json);

  Map<String, dynamic> toJson() => _$ClearLocalCacheResultToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

