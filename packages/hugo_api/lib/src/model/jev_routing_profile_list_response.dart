//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/jev_routing_profile.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'jev_routing_profile_list_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class JevRoutingProfileListResponse {
  /// Returns a new [JevRoutingProfileListResponse] instance.
  JevRoutingProfileListResponse({

    required  this.items,
  });

  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<JevRoutingProfile> items;





    @override
    bool operator ==(Object other) => identical(this, other) || other is JevRoutingProfileListResponse &&
      other.items == items;

    @override
    int get hashCode =>
        items.hashCode;

  factory JevRoutingProfileListResponse.fromJson(Map<String, dynamic> json) => _$JevRoutingProfileListResponseFromJson(json);

  Map<String, dynamic> toJson() => _$JevRoutingProfileListResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

