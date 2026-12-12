//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'register_push_token_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class RegisterPushTokenRequest {
  /// Returns a new [RegisterPushTokenRequest] instance.
  RegisterPushTokenRequest({

     this.platform,

     this.token,

     this.deviceId,
  });

      /// Push notification transport platform (`apns`, `fcm`, or `web`).
  @JsonKey(
    
    name: r'platform',
    required: false,
    includeIfNull: false,
  )


  final String? platform;



      /// Device push notification token issued by APNs, FCM, or Web Push (write-only; never returned in API responses or logged).
  @JsonKey(
    
    name: r'token',
    required: false,
    includeIfNull: false,
  )


  final String? token;



      /// Optional paired bot device ULID to notify via the durable command log (`push.token.register`).
  @JsonKey(
    
    name: r'device_id',
    required: false,
    includeIfNull: false,
  )


  final String? deviceId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is RegisterPushTokenRequest &&
      other.platform == platform &&
      other.token == token &&
      other.deviceId == deviceId;

    @override
    int get hashCode =>
        platform.hashCode +
        token.hashCode +
        deviceId.hashCode;

  factory RegisterPushTokenRequest.fromJson(Map<String, dynamic> json) => _$RegisterPushTokenRequestFromJson(json);

  Map<String, dynamic> toJson() => _$RegisterPushTokenRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

