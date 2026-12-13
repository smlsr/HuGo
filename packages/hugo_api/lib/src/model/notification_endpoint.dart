//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/notification_endpoint_kind.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'notification_endpoint.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class NotificationEndpoint {
  /// Returns a new [NotificationEndpoint] instance.
  NotificationEndpoint({

     this.deviceId,

     this.pushTokenId,

     this.deviceName,

    required  this.endpointKind,

    required  this.eligibleForNotifications,

    required  this.pushRegistered,

     this.appVersion,

     this.lastSeenAt,
  });

  @JsonKey(
    
    name: r'device_id',
    required: false,
    includeIfNull: false,
  )


  final String? deviceId;



  @JsonKey(
    
    name: r'push_token_id',
    required: false,
    includeIfNull: false,
  )


  final String? pushTokenId;



  @JsonKey(
    
    name: r'device_name',
    required: false,
    includeIfNull: false,
  )


  final String? deviceName;



  @JsonKey(
    
    name: r'endpoint_kind',
    required: true,
    includeIfNull: false,
  )


  final NotificationEndpointKind endpointKind;



  @JsonKey(
    
    name: r'eligible_for_notifications',
    required: true,
    includeIfNull: false,
  )


  final bool eligibleForNotifications;



  @JsonKey(
    
    name: r'push_registered',
    required: true,
    includeIfNull: false,
  )


  final bool pushRegistered;



  @JsonKey(
    
    name: r'app_version',
    required: false,
    includeIfNull: false,
  )


  final String? appVersion;



  @JsonKey(
    
    name: r'last_seen_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? lastSeenAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is NotificationEndpoint &&
      other.deviceId == deviceId &&
      other.pushTokenId == pushTokenId &&
      other.deviceName == deviceName &&
      other.endpointKind == endpointKind &&
      other.eligibleForNotifications == eligibleForNotifications &&
      other.pushRegistered == pushRegistered &&
      other.appVersion == appVersion &&
      other.lastSeenAt == lastSeenAt;

    @override
    int get hashCode =>
        deviceId.hashCode +
        pushTokenId.hashCode +
        deviceName.hashCode +
        endpointKind.hashCode +
        eligibleForNotifications.hashCode +
        pushRegistered.hashCode +
        appVersion.hashCode +
        lastSeenAt.hashCode;

  factory NotificationEndpoint.fromJson(Map<String, dynamic> json) => _$NotificationEndpointFromJson(json);

  Map<String, dynamic> toJson() => _$NotificationEndpointToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

