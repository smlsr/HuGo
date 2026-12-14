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





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformUserUpdateRequest &&
      other.displayName == displayName &&
      other.status == status;

    @override
    int get hashCode =>
        displayName.hashCode +
        status.hashCode;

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
@JsonValue(r'suspended')
suspended(r'suspended'),
@JsonValue(r'disabled')
disabled(r'disabled');

const PlatformUserUpdateRequestStatusEnum(this.value);

final String value;

@override
String toString() => value;
}


