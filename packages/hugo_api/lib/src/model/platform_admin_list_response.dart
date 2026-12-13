//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/platform_admin_record.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_admin_list_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformAdminListResponse {
  /// Returns a new [PlatformAdminListResponse] instance.
  PlatformAdminListResponse({

     this.items,

     this.activeCount,

     this.nextCursor,
  });

  @JsonKey(
    
    name: r'items',
    required: false,
    includeIfNull: false,
  )


  final List<PlatformAdminRecord>? items;



      /// Total active Platform Admins in the platform control plane.
  @JsonKey(
    
    name: r'active_count',
    required: false,
    includeIfNull: false,
  )


  final int? activeCount;



  @JsonKey(
    
    name: r'next_cursor',
    required: false,
    includeIfNull: false,
  )


  final String? nextCursor;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformAdminListResponse &&
      other.items == items &&
      other.activeCount == activeCount &&
      other.nextCursor == nextCursor;

    @override
    int get hashCode =>
        items.hashCode +
        activeCount.hashCode +
        nextCursor.hashCode;

  factory PlatformAdminListResponse.fromJson(Map<String, dynamic> json) => _$PlatformAdminListResponseFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformAdminListResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

