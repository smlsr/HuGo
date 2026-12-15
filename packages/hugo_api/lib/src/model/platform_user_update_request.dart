//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_user_update_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformUserUpdateRequest {
  /// Returns a new [PlatformUserUpdateRequest] instance.
  PlatformUserUpdateRequest({

     this.displayName,

     this.status,

     this.planId,
  });

  @JsonKey(
    
    name: r'display_name',
    required: false,
    includeIfNull: false,
  )


  final String? displayName;



  @JsonKey(
    
    name: r'status',
    required: false,
    includeIfNull: false,
  )


  final PlatformUserUpdateRequestStatusEnum? status;



      /// Target subscription plan slug (including `blocked` to place an account in Blocked / Deactivated status, or any active plan to restore access; updates pending invite plan when user is `invited`, `CR-049`).
  @JsonKey(
    
    name: r'plan_id',
    required: false,
    includeIfNull: false,
  )


  final String? planId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformUserUpdateRequest &&
      other.displayName == displayName &&
      other.status == status &&
      other.planId == planId;

    @override
    int get hashCode =>
        displayName.hashCode +
        status.hashCode +
        planId.hashCode;

  factory PlatformUserUpdateRequest.fromJson(Map<String, dynamic> json) => _$PlatformUserUpdateRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformUserUpdateRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum PlatformUserUpdateRequestStatusEnum {
@JsonValue(r'active')
active(r'active'),
@JsonValue(r'invited')
invited(r'invited'),
@JsonValue(r'blocked')
blocked(r'blocked'),
@JsonValue(r'suspended')
suspended(r'suspended'),
@JsonValue(r'disabled')
disabled(r'disabled');

const PlatformUserUpdateRequestStatusEnum(this.value);

final String value;

@override
String toString() => value;
}


