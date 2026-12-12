//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'device_link_approve_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class DeviceLinkApproveResponse {
  /// Returns a new [DeviceLinkApproveResponse] instance.
  DeviceLinkApproveResponse({

    required  this.status,

    required  this.userCode,

    required  this.accountId,

    required  this.approvedBy,

    required  this.expiresAt,
  });

      /// Approval status (`approved`).
  @JsonKey(
    
    name: r'status',
    required: true,
    includeIfNull: false,
  )


  final DeviceLinkApproveResponseStatusEnum status;



      /// Canonical normalized user code (`XXXX-XXXX`).
  @JsonKey(
    
    name: r'user_code',
    required: true,
    includeIfNull: false,
  )


  final String userCode;



      /// Account ULID bound to the device link.
  @JsonKey(
    
    name: r'account_id',
    required: true,
    includeIfNull: false,
  )


  final String accountId;



      /// User ULID of the signed-in approver.
  @JsonKey(
    
    name: r'approved_by',
    required: true,
    includeIfNull: false,
  )


  final String approvedBy;



      /// UTC RFC 3339 expiration timestamp of the approved link.
  @JsonKey(
    
    name: r'expires_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime expiresAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is DeviceLinkApproveResponse &&
      other.status == status &&
      other.userCode == userCode &&
      other.accountId == accountId &&
      other.approvedBy == approvedBy &&
      other.expiresAt == expiresAt;

    @override
    int get hashCode =>
        status.hashCode +
        userCode.hashCode +
        accountId.hashCode +
        approvedBy.hashCode +
        expiresAt.hashCode;

  factory DeviceLinkApproveResponse.fromJson(Map<String, dynamic> json) => _$DeviceLinkApproveResponseFromJson(json);

  Map<String, dynamic> toJson() => _$DeviceLinkApproveResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

/// Approval status (`approved`).
enum DeviceLinkApproveResponseStatusEnum {
@JsonValue(r'approved')
approved(r'approved');

const DeviceLinkApproveResponseStatusEnum(this.value);

final String value;

@override
String toString() => value;
}


