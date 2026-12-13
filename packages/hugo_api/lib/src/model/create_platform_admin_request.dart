//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'create_platform_admin_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class CreatePlatformAdminRequest {
  /// Returns a new [CreatePlatformAdminRequest] instance.
  CreatePlatformAdminRequest({

     this.email,

     this.userId,

     this.displayName,

     this.mode,

     this.roleLabel,

     this.note,

     this.reason,
  });

  @JsonKey(
    
    name: r'email',
    required: false,
    includeIfNull: false,
  )


  final String? email;



  @JsonKey(
    
    name: r'user_id',
    required: false,
    includeIfNull: false,
  )


  final String? userId;



  @JsonKey(
    
    name: r'display_name',
    required: false,
    includeIfNull: false,
  )


  final String? displayName;



      /// Provisioning mode (`promote` or `create`; defaults to `promote`).
  @JsonKey(
    
    name: r'mode',
    required: false,
    includeIfNull: false,
  )


  final String? mode;



  @JsonKey(
    
    name: r'role_label',
    required: false,
    includeIfNull: false,
  )


  final String? roleLabel;



  @JsonKey(
    
    name: r'note',
    required: false,
    includeIfNull: false,
  )


  final String? note;



  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;





    @override
    bool operator ==(Object other) => identical(this, other) || other is CreatePlatformAdminRequest &&
      other.email == email &&
      other.userId == userId &&
      other.displayName == displayName &&
      other.mode == mode &&
      other.roleLabel == roleLabel &&
      other.note == note &&
      other.reason == reason;

    @override
    int get hashCode =>
        email.hashCode +
        userId.hashCode +
        displayName.hashCode +
        mode.hashCode +
        roleLabel.hashCode +
        note.hashCode +
        reason.hashCode;

  factory CreatePlatformAdminRequest.fromJson(Map<String, dynamic> json) => _$CreatePlatformAdminRequestFromJson(json);

  Map<String, dynamic> toJson() => _$CreatePlatformAdminRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

