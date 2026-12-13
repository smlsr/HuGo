//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'clear_local_cache_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ClearLocalCacheRequest {
  /// Returns a new [ClearLocalCacheRequest] instance.
  ClearLocalCacheRequest({

     this.deviceId,

     this.categories,
  });

  @JsonKey(
    
    name: r'device_id',
    required: false,
    includeIfNull: false,
  )


  final String? deviceId;



      /// Subset of managed cache categories (`artifacts`, `recordings`, `browser_cache`, `skill_venvs`, `offline_db`, `logs_temp`). Omit to clear all six safe categories. Passing `browser_auth_profiles` returns `422 validation_failed`.
  @JsonKey(
    
    name: r'categories',
    required: false,
    includeIfNull: false,
  )


  final List<String>? categories;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ClearLocalCacheRequest &&
      other.deviceId == deviceId &&
      other.categories == categories;

    @override
    int get hashCode =>
        deviceId.hashCode +
        categories.hashCode;

  factory ClearLocalCacheRequest.fromJson(Map<String, dynamic> json) => _$ClearLocalCacheRequestFromJson(json);

  Map<String, dynamic> toJson() => _$ClearLocalCacheRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

