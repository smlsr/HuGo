//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/device.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'device_link_poll_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class DeviceLinkPollResponse {
  /// Returns a new [DeviceLinkPollResponse] instance.
  DeviceLinkPollResponse({

    required  this.status,

     this.intervalSeconds,

     this.deviceId,

     this.accountId,

     this.accountSlug,

     this.credential,

     this.tokenType,

     this.expiresAt,

     this.device,
  });

      /// Current link status (`pending` or `linked`).
  @JsonKey(
    
    name: r'status',
    required: true,
    includeIfNull: false,
  )


  final DeviceLinkPollResponseStatusEnum status;



      /// Recommended polling interval in seconds while `status` is `pending`.
  @JsonKey(
    
    name: r'interval_seconds',
    required: false,
    includeIfNull: false,
  )


  final int? intervalSeconds;



      /// Assigned device ULID (present when `status` is `linked`).
  @JsonKey(
    
    name: r'device_id',
    required: false,
    includeIfNull: false,
  )


  final String? deviceId;



      /// Account ULID to which the device credential is bound (present when `status` is `linked`).
  @JsonKey(
    
    name: r'account_id',
    required: false,
    includeIfNull: false,
  )


  final String? accountId;



      /// Account slug (e.g. `acme`) when resolvable (present when `status` is `linked`).
  @JsonKey(
    
    name: r'account_slug',
    required: false,
    includeIfNull: false,
  )


  final String? accountSlug;



      /// Signed EdDSA device credential bearer token bound to `device_id` and `account_id` (returned once when `status` is `linked`).
  @JsonKey(
    
    name: r'credential',
    required: false,
    includeIfNull: false,
  )


  final String? credential;



      /// Credential token scheme (`Bearer`, present when `status` is `linked`).
  @JsonKey(
    
    name: r'token_type',
    required: false,
    includeIfNull: false,
  )


  final String? tokenType;



      /// Link expiration (when `pending`) or credential expiration (when `linked`), UTC RFC 3339.
  @JsonKey(
    
    name: r'expires_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? expiresAt;



  @JsonKey(
    
    name: r'device',
    required: false,
    includeIfNull: false,
  )


  final Device? device;





    @override
    bool operator ==(Object other) => identical(this, other) || other is DeviceLinkPollResponse &&
      other.status == status &&
      other.intervalSeconds == intervalSeconds &&
      other.deviceId == deviceId &&
      other.accountId == accountId &&
      other.accountSlug == accountSlug &&
      other.credential == credential &&
      other.tokenType == tokenType &&
      other.expiresAt == expiresAt &&
      other.device == device;

    @override
    int get hashCode =>
        status.hashCode +
        intervalSeconds.hashCode +
        deviceId.hashCode +
        accountId.hashCode +
        accountSlug.hashCode +
        credential.hashCode +
        tokenType.hashCode +
        expiresAt.hashCode +
        device.hashCode;

  factory DeviceLinkPollResponse.fromJson(Map<String, dynamic> json) => _$DeviceLinkPollResponseFromJson(json);

  Map<String, dynamic> toJson() => _$DeviceLinkPollResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

/// Current link status (`pending` or `linked`).
enum DeviceLinkPollResponseStatusEnum {
@JsonValue(r'pending')
pending(r'pending'),
@JsonValue(r'linked')
linked(r'linked');

const DeviceLinkPollResponseStatusEnum(this.value);

final String value;

@override
String toString() => value;
}


