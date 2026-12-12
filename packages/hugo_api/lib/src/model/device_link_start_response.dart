//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'device_link_start_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class DeviceLinkStartResponse {
  /// Returns a new [DeviceLinkStartResponse] instance.
  DeviceLinkStartResponse({

    required  this.deviceCode,

    required  this.userCode,

    required  this.verificationUrl,

    required  this.expiresAt,

    required  this.expiresIn,

    required  this.intervalSeconds,
  });

      /// High-entropy secret device code held by the device for polling `/api/v1/devices/link/poll`.
  @JsonKey(
    
    name: r'device_code',
    required: true,
    includeIfNull: false,
  )


  final String deviceCode;



      /// Short human-entered approval code (`XXXX-XXXX`) entered by a signed-in user at `/link`.
  @JsonKey(
    
    name: r'user_code',
    required: true,
    includeIfNull: false,
  )


  final String userCode;



      /// Absolute verification URL (`<HUGO_BASE_URL>/link?code=<user_code>`).
  @JsonKey(
    
    name: r'verification_url',
    required: true,
    includeIfNull: false,
  )


  final String verificationUrl;



      /// UTC RFC 3339 expiration timestamp (10 minutes from start).
  @JsonKey(
    
    name: r'expires_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime expiresAt;



      /// Link lifetime in seconds (`600`).
  @JsonKey(
    
    name: r'expires_in',
    required: true,
    includeIfNull: false,
  )


  final int expiresIn;



      /// Recommended polling interval in seconds (`5`).
  @JsonKey(
    
    name: r'interval_seconds',
    required: true,
    includeIfNull: false,
  )


  final int intervalSeconds;





    @override
    bool operator ==(Object other) => identical(this, other) || other is DeviceLinkStartResponse &&
      other.deviceCode == deviceCode &&
      other.userCode == userCode &&
      other.verificationUrl == verificationUrl &&
      other.expiresAt == expiresAt &&
      other.expiresIn == expiresIn &&
      other.intervalSeconds == intervalSeconds;

    @override
    int get hashCode =>
        deviceCode.hashCode +
        userCode.hashCode +
        verificationUrl.hashCode +
        expiresAt.hashCode +
        expiresIn.hashCode +
        intervalSeconds.hashCode;

  factory DeviceLinkStartResponse.fromJson(Map<String, dynamic> json) => _$DeviceLinkStartResponseFromJson(json);

  Map<String, dynamic> toJson() => _$DeviceLinkStartResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

