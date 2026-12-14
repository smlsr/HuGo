//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/platform_plan.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_plan_list_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformPlanListResponse {
  /// Returns a new [PlatformPlanListResponse] instance.
  PlatformPlanListResponse({

    required  this.items,

     this.nextCursor,

     this.totalCount,

     this.activeCount,

     this.archivedCount,
  });

  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<PlatformPlan> items;



  @JsonKey(
    
    name: r'next_cursor',
    required: false,
    includeIfNull: false,
  )


  final String? nextCursor;



          // minimum: 0
  @JsonKey(
    
    name: r'total_count',
    required: false,
    includeIfNull: false,
  )


  final int? totalCount;



          // minimum: 0
  @JsonKey(
    
    name: r'active_count',
    required: false,
    includeIfNull: false,
  )


  final int? activeCount;



          // minimum: 0
  @JsonKey(
    
    name: r'archived_count',
    required: false,
    includeIfNull: false,
  )


  final int? archivedCount;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformPlanListResponse &&
      other.items == items &&
      other.nextCursor == nextCursor &&
      other.totalCount == totalCount &&
      other.activeCount == activeCount &&
      other.archivedCount == archivedCount;

    @override
    int get hashCode =>
        items.hashCode +
        nextCursor.hashCode +
        totalCount.hashCode +
        activeCount.hashCode +
        archivedCount.hashCode;

  factory PlatformPlanListResponse.fromJson(Map<String, dynamic> json) => _$PlatformPlanListResponseFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformPlanListResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

