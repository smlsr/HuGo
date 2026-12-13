//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'change_my_password_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ChangeMyPasswordRequest {
  /// Returns a new [ChangeMyPasswordRequest] instance.
  ChangeMyPasswordRequest({

     this.currentPassword,

    required  this.newPassword,
  });

      /// Required when the authenticated user already has an active password credential; verified in constant time before rotating.
  @JsonKey(
    
    name: r'current_password',
    required: false,
    includeIfNull: false,
  )


  final String? currentPassword;



      /// Replacement password (12 to 128 characters; hashed with Argon2id and never logged).
  @JsonKey(
    
    name: r'new_password',
    required: true,
    includeIfNull: false,
  )


  final String newPassword;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ChangeMyPasswordRequest &&
      other.currentPassword == currentPassword &&
      other.newPassword == newPassword;

    @override
    int get hashCode =>
        currentPassword.hashCode +
        newPassword.hashCode;

  factory ChangeMyPasswordRequest.fromJson(Map<String, dynamic> json) => _$ChangeMyPasswordRequestFromJson(json);

  Map<String, dynamic> toJson() => _$ChangeMyPasswordRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

