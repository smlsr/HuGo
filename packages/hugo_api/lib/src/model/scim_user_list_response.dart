//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/scim_user.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'scim_user_list_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ScimUserListResponse {
  /// Returns a new [ScimUserListResponse] instance.
  ScimUserListResponse({

    required  this.schemas,

    required  this.totalResults,

    required  this.startIndex,

    required  this.itemsPerPage,

    required  this.resources,
  });

      /// SCIM list response schema URI (`urn:ietf:params:scim:api:messages:2.0:ListResponse`).
  @JsonKey(
    
    name: r'schemas',
    required: true,
    includeIfNull: false,
  )


  final List<String> schemas;



          // minimum: 0
  @JsonKey(
    
    name: r'totalResults',
    required: true,
    includeIfNull: false,
  )


  final int totalResults;



          // minimum: 1
  @JsonKey(
    
    name: r'startIndex',
    required: true,
    includeIfNull: false,
  )


  final int startIndex;



          // minimum: 0
  @JsonKey(
    
    name: r'itemsPerPage',
    required: true,
    includeIfNull: false,
  )


  final int itemsPerPage;



  @JsonKey(
    
    name: r'Resources',
    required: true,
    includeIfNull: false,
  )


  final List<ScimUser> resources;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ScimUserListResponse &&
      other.schemas == schemas &&
      other.totalResults == totalResults &&
      other.startIndex == startIndex &&
      other.itemsPerPage == itemsPerPage &&
      other.resources == resources;

    @override
    int get hashCode =>
        schemas.hashCode +
        totalResults.hashCode +
        startIndex.hashCode +
        itemsPerPage.hashCode +
        resources.hashCode;

  factory ScimUserListResponse.fromJson(Map<String, dynamic> json) => _$ScimUserListResponseFromJson(json);

  Map<String, dynamic> toJson() => _$ScimUserListResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

