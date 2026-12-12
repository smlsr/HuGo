//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/storage_category.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'storage_category_usage.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class StorageCategoryUsage {
  /// Returns a new [StorageCategoryUsage] instance.
  StorageCategoryUsage({

    required  this.category,

    required  this.objectCount,

    required  this.totalBytes,

    required  this.pinnedBytes,

    required  this.evictableBytes,
  });

  @JsonKey(
    
    name: r'category',
    required: true,
    includeIfNull: false,
  )


  final StorageCategory category;



          // minimum: 0
  @JsonKey(
    
    name: r'object_count',
    required: true,
    includeIfNull: false,
  )


  final int objectCount;



          // minimum: 0
  @JsonKey(
    
    name: r'total_bytes',
    required: true,
    includeIfNull: false,
  )


  final int totalBytes;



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





    @override
    bool operator ==(Object other) => identical(this, other) || other is StorageCategoryUsage &&
      other.category == category &&
      other.objectCount == objectCount &&
      other.totalBytes == totalBytes &&
      other.pinnedBytes == pinnedBytes &&
      other.evictableBytes == evictableBytes;

    @override
    int get hashCode =>
        category.hashCode +
        objectCount.hashCode +
        totalBytes.hashCode +
        pinnedBytes.hashCode +
        evictableBytes.hashCode;

  factory StorageCategoryUsage.fromJson(Map<String, dynamic> json) => _$StorageCategoryUsageFromJson(json);

  Map<String, dynamic> toJson() => _$StorageCategoryUsageToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

