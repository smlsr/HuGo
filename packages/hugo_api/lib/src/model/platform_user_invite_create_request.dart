//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_user_invite_create_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformUserInviteCreateRequest {
  /// Returns a new [PlatformUserInviteCreateRequest] instance.
  PlatformUserInviteCreateRequest({

    required  this.email,

    required  this.planId,

     this.displayName,

     this.note,
  });

  @JsonKey(
    
    name: r'email',
    required: true,
    includeIfNull: false,
  )


  final String email;



      /// Active plan slug (including `blocked`) assigned when this invitee completes sign-up or OIDC JIT.
  @JsonKey(
    
    name: r'plan_id',
    required: true,
    includeIfNull: false,
  )


  final String planId;



  @JsonKey(
    
    name: r'display_name',
    required: false,
    includeIfNull: false,
  )


  final String? displayName;



  @JsonKey(
    
    name: r'note',
    required: false,
    includeIfNull: false,
  )


  final String? note;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformUserInviteCreateRequest &&
      other.email == email &&
      other.planId == planId &&
      other.displayName == displayName &&
      other.note == note;

    @override
    int get hashCode =>
        email.hashCode +
        planId.hashCode +
        displayName.hashCode +
        note.hashCode;

  factory PlatformUserInviteCreateRequest.fromJson(Map<String, dynamic> json) => _$PlatformUserInviteCreateRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformUserInviteCreateRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

