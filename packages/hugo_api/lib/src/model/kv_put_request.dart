//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/kv_value_type.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'kv_put_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class KVPutRequest {
  /// Returns a new [KVPutRequest] instance.
  KVPutRequest({

    required  this.value,

    required  this.valueType,

     this.ttlSeconds,

     this.expectedVersion,

     this.pinned,

     this.tags,
  });

      /// Typed JSON value (max 64 KiB encoded).
  @JsonKey(
    
    name: r'value',
    required: true,
    includeIfNull: true,
  )


  final Object? value;



  @JsonKey(
    
    name: r'value_type',
    required: true,
    includeIfNull: false,
  )


  final KVValueType valueType;



          // minimum: 1
          // maximum: 31536000
  @JsonKey(
    
    name: r'ttl_seconds',
    required: false,
    includeIfNull: false,
  )


  final int? ttlSeconds;



      /// 0 = create-only; omitted = last write wins.
  @JsonKey(
    
    name: r'expected_version',
    required: false,
    includeIfNull: false,
  )


  final int? expectedVersion;



  @JsonKey(
    
    name: r'pinned',
    required: false,
    includeIfNull: false,
  )


  final bool? pinned;



  @JsonKey(
    
    name: r'tags',
    required: false,
    includeIfNull: false,
  )


  final List<String>? tags;





    @override
    bool operator ==(Object other) => identical(this, other) || other is KVPutRequest &&
      other.value == value &&
      other.valueType == valueType &&
      other.ttlSeconds == ttlSeconds &&
      other.expectedVersion == expectedVersion &&
      other.pinned == pinned &&
      other.tags == tags;

    @override
    int get hashCode =>
        (value == null ? 0 : value.hashCode) +
        valueType.hashCode +
        ttlSeconds.hashCode +
        expectedVersion.hashCode +
        pinned.hashCode +
        tags.hashCode;

  factory KVPutRequest.fromJson(Map<String, dynamic> json) => _$KVPutRequestFromJson(json);

  Map<String, dynamic> toJson() => _$KVPutRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

