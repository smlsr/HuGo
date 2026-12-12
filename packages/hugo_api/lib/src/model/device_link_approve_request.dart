//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'device_link_approve_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class DeviceLinkApproveRequest {
  /// Returns a new [DeviceLinkApproveRequest] instance.
  DeviceLinkApproveRequest({

     this.userCode,

     this.name,

     this.kind,

     this.version,
  });

      /// User-entered approval code from `startDeviceLink` (case- and hyphen-insensitive; required at runtime).
  @JsonKey(
    
    name: r'user_code',
    required: false,
    includeIfNull: false,
  )


  final String? userCode;



      /// Optional friendly device name chosen by the approving user.
  @JsonKey(
    
    name: r'name',
    required: false,
    includeIfNull: false,
  )


  final String? name;



      /// Optional device kind (`desktop`, `server`, or `companion`).
  @JsonKey(
    
    name: r'kind',
    required: false,
    includeIfNull: false,
  )


  final String? kind;



      /// Optional 5-part device build version.
  @JsonKey(
    
    name: r'version',
    required: false,
    includeIfNull: false,
  )


  final String? version;





    @override
    bool operator ==(Object other) => identical(this, other) || other is DeviceLinkApproveRequest &&
      other.userCode == userCode &&
      other.name == name &&
      other.kind == kind &&
      other.version == version;

    @override
    int get hashCode =>
        userCode.hashCode +
        name.hashCode +
        kind.hashCode +
        version.hashCode;

  factory DeviceLinkApproveRequest.fromJson(Map<String, dynamic> json) => _$DeviceLinkApproveRequestFromJson(json);

  Map<String, dynamic> toJson() => _$DeviceLinkApproveRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

