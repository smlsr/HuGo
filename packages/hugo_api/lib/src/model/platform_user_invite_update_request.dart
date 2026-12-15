//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_user_invite_update_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformUserInviteUpdateRequest {
  /// Returns a new [PlatformUserInviteUpdateRequest] instance.
  PlatformUserInviteUpdateRequest({

     this.planId,

     this.displayName,

     this.note,

     this.resend,
  });

  @JsonKey(
    
    name: r'plan_id',
    required: false,
    includeIfNull: false,
  )


  final String? planId;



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



      /// When `true`, refreshes `invited_at` and appends an immutable resend audit row.
  @JsonKey(
    
    name: r'resend',
    required: false,
    includeIfNull: false,
  )


  final bool? resend;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformUserInviteUpdateRequest &&
      other.planId == planId &&
      other.displayName == displayName &&
      other.note == note &&
      other.resend == resend;

    @override
    int get hashCode =>
        planId.hashCode +
        displayName.hashCode +
        note.hashCode +
        resend.hashCode;

  factory PlatformUserInviteUpdateRequest.fromJson(Map<String, dynamic> json) => _$PlatformUserInviteUpdateRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformUserInviteUpdateRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

