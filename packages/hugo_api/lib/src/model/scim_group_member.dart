//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'scim_group_member.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ScimGroupMember {
  /// Returns a new [ScimGroupMember] instance.
  ScimGroupMember({

    required  this.value,

     this.dollarRef,

     this.display,

     this.type,
  });

      /// Canonical user ULID of the group member.
  @JsonKey(
    
    name: r'value',
    required: true,
    includeIfNull: false,
  )


  final String value;



      /// Canonical SCIM User resource URI (`/scim/v2/Users/{id}`).
  @JsonKey(
    
    name: r'$ref',
    required: false,
    includeIfNull: false,
  )


  final String? dollarRef;



      /// Optional human-readable display name of the member.
  @JsonKey(
    
    name: r'display',
    required: false,
    includeIfNull: false,
  )


  final String? display;



      /// Optional SCIM member resource type (`User`).
  @JsonKey(
    
    name: r'type',
    required: false,
    includeIfNull: false,
  )


  final String? type;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ScimGroupMember &&
      other.value == value &&
      other.dollarRef == dollarRef &&
      other.display == display &&
      other.type == type;

    @override
    int get hashCode =>
        value.hashCode +
        dollarRef.hashCode +
        display.hashCode +
        type.hashCode;

  factory ScimGroupMember.fromJson(Map<String, dynamic> json) => _$ScimGroupMemberFromJson(json);

  Map<String, dynamic> toJson() => _$ScimGroupMemberToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

