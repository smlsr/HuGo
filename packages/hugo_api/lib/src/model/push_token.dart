//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/notification_endpoint_kind.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'push_token.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PushToken {
  /// Returns a new [PushToken] instance.
  PushToken({

    required  this.id,

    required  this.userId,

    required  this.platform,

    required  this.createdAt,

     this.endpointKind,

     this.deviceId,

     this.deviceName,

     this.notificationsEnabled,

     this.appVersion,
  });

      /// Canonical push token record ULID.
  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



      /// Owner user ULID.
  @JsonKey(
    
    name: r'user_id',
    required: true,
    includeIfNull: false,
  )


  final String userId;



      /// Push notification transport platform (`apns`, `fcm`, or `web`).
  @JsonKey(
    
    name: r'platform',
    required: true,
    includeIfNull: false,
  )


  final PushTokenPlatformEnum platform;



      /// UTC timestamp when the push token was registered.
  @JsonKey(
    
    name: r'created_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime createdAt;



  @JsonKey(
    
    name: r'endpoint_kind',
    required: false,
    includeIfNull: false,
  )


  final NotificationEndpointKind? endpointKind;



      /// Optional bound device ULID.
  @JsonKey(
    
    name: r'device_id',
    required: false,
    includeIfNull: false,
  )


  final String? deviceId;



      /// Optional human-readable device label.
  @JsonKey(
    
    name: r'device_name',
    required: false,
    includeIfNull: false,
  )


  final String? deviceName;



      /// Whether this endpoint accepts universal notifications (`false` for `companion` endpoints).
  @JsonKey(
    
    name: r'notifications_enabled',
    required: false,
    includeIfNull: false,
  )


  final bool? notificationsEnabled;



      /// Last reported 5-part client build version.
  @JsonKey(
    
    name: r'app_version',
    required: false,
    includeIfNull: false,
  )


  final String? appVersion;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PushToken &&
      other.id == id &&
      other.userId == userId &&
      other.platform == platform &&
      other.createdAt == createdAt &&
      other.endpointKind == endpointKind &&
      other.deviceId == deviceId &&
      other.deviceName == deviceName &&
      other.notificationsEnabled == notificationsEnabled &&
      other.appVersion == appVersion;

    @override
    int get hashCode =>
        id.hashCode +
        userId.hashCode +
        platform.hashCode +
        createdAt.hashCode +
        endpointKind.hashCode +
        deviceId.hashCode +
        deviceName.hashCode +
        notificationsEnabled.hashCode +
        appVersion.hashCode;

  factory PushToken.fromJson(Map<String, dynamic> json) => _$PushTokenFromJson(json);

  Map<String, dynamic> toJson() => _$PushTokenToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

/// Push notification transport platform (`apns`, `fcm`, or `web`).
enum PushTokenPlatformEnum {
@JsonValue(r'apns')
apns(r'apns'),
@JsonValue(r'fcm')
fcm(r'fcm'),
@JsonValue(r'web')
web(r'web');

const PushTokenPlatformEnum(this.value);

final String value;

@override
String toString() => value;
}


