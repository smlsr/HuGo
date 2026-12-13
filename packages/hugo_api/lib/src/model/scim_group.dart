//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/scim_group_member.dart';
import 'package:hugo_api/src/model/scim_meta.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'scim_group.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ScimGroup {
  /// Returns a new [ScimGroup] instance.
  ScimGroup({

    required  this.schemas,

    required  this.id,

     this.externalId,

    required  this.displayName,

     this.members,

     this.meta,
  });

      /// SCIM schema URIs (`urn:ietf:params:scim:schemas:core:2.0:Group`).
  @JsonKey(
    
    name: r'schemas',
    required: true,
    includeIfNull: false,
  )


  final List<String> schemas;



      /// Canonical group ULID.
  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



      /// Optional external IdP group identifier.
  @JsonKey(
    
    name: r'externalId',
    required: false,
    includeIfNull: false,
  )


  final String? externalId;



      /// Human-readable SCIM group name matched against `sso_group_mappings.idp_group`.
  @JsonKey(
    
    name: r'displayName',
    required: true,
    includeIfNull: false,
  )


  final String displayName;



  @JsonKey(
    
    name: r'members',
    required: false,
    includeIfNull: false,
  )


  final List<ScimGroupMember>? members;



  @JsonKey(
    
    name: r'meta',
    required: false,
    includeIfNull: false,
  )


  final ScimMeta? meta;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ScimGroup &&
      other.schemas == schemas &&
      other.id == id &&
      other.externalId == externalId &&
      other.displayName == displayName &&
      other.members == members &&
      other.meta == meta;

    @override
    int get hashCode =>
        schemas.hashCode +
        id.hashCode +
        externalId.hashCode +
        displayName.hashCode +
        members.hashCode +
        meta.hashCode;

  factory ScimGroup.fromJson(Map<String, dynamic> json) => _$ScimGroupFromJson(json);

  Map<String, dynamic> toJson() => _$ScimGroupToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

