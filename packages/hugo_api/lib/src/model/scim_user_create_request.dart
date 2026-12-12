//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/scim_name.dart';
import 'package:hugo_api/src/model/scim_email.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'scim_user_create_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ScimUserCreateRequest {
  /// Returns a new [ScimUserCreateRequest] instance.
  ScimUserCreateRequest({

     this.schemas,

     this.externalId,

     this.userName,

     this.displayName,

     this.name,

     this.emails,

     this.active,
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
    
    name: r'userName',
    required: false,
    includeIfNull: false,
  )


  final String? userName;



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



  @JsonKey(
    
    name: r'active',
    required: false,
    includeIfNull: false,
  )


  final bool? active;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ScimUserCreateRequest &&
      other.schemas == schemas &&
      other.externalId == externalId &&
      other.userName == userName &&
      other.displayName == displayName &&
      other.name == name &&
      other.emails == emails &&
      other.active == active;

    @override
    int get hashCode =>
        schemas.hashCode +
        externalId.hashCode +
        userName.hashCode +
        displayName.hashCode +
        name.hashCode +
        emails.hashCode +
        active.hashCode;

  factory ScimUserCreateRequest.fromJson(Map<String, dynamic> json) => _$ScimUserCreateRequestFromJson(json);

  Map<String, dynamic> toJson() => _$ScimUserCreateRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

