//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/scim_name.dart';
import 'package:hugo_api/src/model/scim_meta.dart';
import 'package:hugo_api/src/model/scim_email.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'scim_user.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ScimUser {
  /// Returns a new [ScimUser] instance.
  ScimUser({

    required  this.schemas,

    required  this.id,

     this.externalId,

    required  this.userName,

     this.displayName,

     this.name,

     this.emails,

    required  this.active,

     this.meta,
  });

      /// SCIM schema URIs (`urn:ietf:params:scim:schemas:core:2.0:User`).
  @JsonKey(
    
    name: r'schemas',
    required: true,
    includeIfNull: false,
  )


  final List<String> schemas;



      /// Canonical user ULID.
  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



      /// Optional bound IdP subject identifier when set.
  @JsonKey(
    
    name: r'externalId',
    required: false,
    includeIfNull: false,
  )


  final String? externalId;



      /// Normalized lowercase user email identifier.
  @JsonKey(
    
    name: r'userName',
    required: true,
    includeIfNull: false,
  )


  final String userName;



      /// Human-readable display name.
  @JsonKey(
    
    name: r'displayName',
    required: false,
    includeIfNull: false,
  )


  final String? displayName;



  @JsonKey(
    
    name: r'name',
    required: false,
    includeIfNull: false,
  )


  final ScimName? name;



  @JsonKey(
    
    name: r'emails',
    required: false,
    includeIfNull: false,
  )


  final List<ScimEmail>? emails;



      /// Whether the user account is active (`status == \"active\"`).
  @JsonKey(
    
    name: r'active',
    required: true,
    includeIfNull: false,
  )


  final bool active;



  @JsonKey(
    
    name: r'meta',
    required: false,
    includeIfNull: false,
  )


  final ScimMeta? meta;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ScimUser &&
      other.schemas == schemas &&
      other.id == id &&
      other.externalId == externalId &&
      other.userName == userName &&
      other.displayName == displayName &&
      other.name == name &&
      other.emails == emails &&
      other.active == active &&
      other.meta == meta;

    @override
    int get hashCode =>
        schemas.hashCode +
        id.hashCode +
        externalId.hashCode +
        userName.hashCode +
        displayName.hashCode +
        name.hashCode +
        emails.hashCode +
        active.hashCode +
        meta.hashCode;

  factory ScimUser.fromJson(Map<String, dynamic> json) => _$ScimUserFromJson(json);

  Map<String, dynamic> toJson() => _$ScimUserToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

