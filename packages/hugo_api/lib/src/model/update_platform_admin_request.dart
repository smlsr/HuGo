//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'update_platform_admin_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class UpdatePlatformAdminRequest {
  /// Returns a new [UpdatePlatformAdminRequest] instance.
  UpdatePlatformAdminRequest({

     this.note,

     this.roleLabel,

     this.status,

     this.reason,
  });

  @JsonKey(
    
    name: r'note',
    required: false,
    includeIfNull: false,
  )


  final String? note;



  @JsonKey(
    
    name: r'role_label',
    required: false,
    includeIfNull: false,
  )


  final String? roleLabel;



      /// Optional lifecycle status transition (`active` or `revoked`; revoking the last active admin fails with 409).
  @JsonKey(
    
    name: r'status',
    required: false,
    includeIfNull: false,
  )


  final String? status;



  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;





    @override
    bool operator ==(Object other) => identical(this, other) || other is UpdatePlatformAdminRequest &&
      other.note == note &&
      other.roleLabel == roleLabel &&
      other.status == status &&
      other.reason == reason;

    @override
    int get hashCode =>
        note.hashCode +
        roleLabel.hashCode +
        status.hashCode +
        reason.hashCode;

  factory UpdatePlatformAdminRequest.fromJson(Map<String, dynamic> json) => _$UpdatePlatformAdminRequestFromJson(json);

  Map<String, dynamic> toJson() => _$UpdatePlatformAdminRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

