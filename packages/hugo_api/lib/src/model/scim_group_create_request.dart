//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/scim_group_member.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'scim_group_create_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ScimGroupCreateRequest {
  /// Returns a new [ScimGroupCreateRequest] instance.
  ScimGroupCreateRequest({

     this.schemas,

     this.externalId,

     this.displayName,

     this.members,
  });

  @JsonKey(
    
    name: r'schemas',
    required: false,
    includeIfNull: false,
  )


  final List<String>? schemas;



  @JsonKey(
    
    name: r'externalId',
    required: false,
    includeIfNull: false,
  )


  final String? externalId;



  @JsonKey(
    
    name: r'displayName',
    required: false,
    includeIfNull: false,
  )


  final String? displayName;



  @JsonKey(
    
    name: r'members',
    required: false,
    includeIfNull: false,
  )


  final List<ScimGroupMember>? members;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ScimGroupCreateRequest &&
      other.schemas == schemas &&
      other.externalId == externalId &&
      other.displayName == displayName &&
      other.members == members;

    @override
    int get hashCode =>
        schemas.hashCode +
        externalId.hashCode +
        displayName.hashCode +
        members.hashCode;

  factory ScimGroupCreateRequest.fromJson(Map<String, dynamic> json) => _$ScimGroupCreateRequestFromJson(json);

  Map<String, dynamic> toJson() => _$ScimGroupCreateRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

