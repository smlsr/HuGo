//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_user_invite.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformUserInvite {
  /// Returns a new [PlatformUserInvite] instance.
  PlatformUserInvite({

    required  this.id,

    required  this.userId,

    required  this.email,

     this.displayName,

    required  this.planId,

     this.planName,

    required  this.status,

     this.note,

    required  this.invitedBy,

    required  this.invitedAt,

    required  this.updatedAt,

     this.claimedAt,

     this.revokedAt,

     this.auditId,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'user_id',
    required: true,
    includeIfNull: false,
  )


  final String userId;



  @JsonKey(
    
    name: r'email',
    required: true,
    includeIfNull: false,
  )


  final String email;



  @JsonKey(
    
    name: r'display_name',
    required: false,
    includeIfNull: false,
  )


  final String? displayName;



  @JsonKey(
    
    name: r'plan_id',
    required: true,
    includeIfNull: false,
  )


  final String planId;



  @JsonKey(
    
    name: r'plan_name',
    required: false,
    includeIfNull: false,
  )


  final String? planName;



  @JsonKey(
    
    name: r'status',
    required: true,
    includeIfNull: false,
  )


  final PlatformUserInviteStatusEnum status;



  @JsonKey(
    
    name: r'note',
    required: false,
    includeIfNull: false,
  )


  final String? note;



  @JsonKey(
    
    name: r'invited_by',
    required: true,
    includeIfNull: false,
  )


  final String invitedBy;



  @JsonKey(
    
    name: r'invited_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime invitedAt;



  @JsonKey(
    
    name: r'updated_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime updatedAt;



  @JsonKey(
    
    name: r'claimed_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? claimedAt;



  @JsonKey(
    
    name: r'revoked_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? revokedAt;



  @JsonKey(
    
    name: r'audit_id',
    required: false,
    includeIfNull: false,
  )


  final String? auditId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformUserInvite &&
      other.id == id &&
      other.userId == userId &&
      other.email == email &&
      other.displayName == displayName &&
      other.planId == planId &&
      other.planName == planName &&
      other.status == status &&
      other.note == note &&
      other.invitedBy == invitedBy &&
      other.invitedAt == invitedAt &&
      other.updatedAt == updatedAt &&
      other.claimedAt == claimedAt &&
      other.revokedAt == revokedAt &&
      other.auditId == auditId;

    @override
    int get hashCode =>
        id.hashCode +
        userId.hashCode +
        email.hashCode +
        displayName.hashCode +
        planId.hashCode +
        planName.hashCode +
        status.hashCode +
        note.hashCode +
        invitedBy.hashCode +
        invitedAt.hashCode +
        updatedAt.hashCode +
        claimedAt.hashCode +
        revokedAt.hashCode +
        auditId.hashCode;

  factory PlatformUserInvite.fromJson(Map<String, dynamic> json) => _$PlatformUserInviteFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformUserInviteToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum PlatformUserInviteStatusEnum {
@JsonValue(r'pending')
pending(r'pending'),
@JsonValue(r'claimed')
claimed(r'claimed'),
@JsonValue(r'revoked')
revoked(r'revoked');

const PlatformUserInviteStatusEnum(this.value);

final String value;

@override
String toString() => value;
}


