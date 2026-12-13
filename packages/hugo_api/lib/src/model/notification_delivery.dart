//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/notification_delivery_status.dart';
import 'package:hugo_api/src/model/notification_endpoint_kind.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'notification_delivery.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class NotificationDelivery {
  /// Returns a new [NotificationDelivery] instance.
  NotificationDelivery({

    required  this.id,

     this.deviceId,

     this.pushTokenId,

    required  this.endpointKind,

    required  this.status,

     this.errorCode,

     this.deliveredAt,

     this.readAt,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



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
    
    name: r'endpoint_kind',
    required: true,
    includeIfNull: false,
  )


  final NotificationEndpointKind endpointKind;



  @JsonKey(
    
    name: r'status',
    required: true,
    includeIfNull: false,
  )


  final NotificationDeliveryStatus status;



  @JsonKey(
    
    name: r'error_code',
    required: false,
    includeIfNull: false,
  )


  final String? errorCode;



  @JsonKey(
    
    name: r'delivered_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? deliveredAt;



  @JsonKey(
    
    name: r'read_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? readAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is NotificationDelivery &&
      other.id == id &&
      other.deviceId == deviceId &&
      other.pushTokenId == pushTokenId &&
      other.endpointKind == endpointKind &&
      other.status == status &&
      other.errorCode == errorCode &&
      other.deliveredAt == deliveredAt &&
      other.readAt == readAt;

    @override
    int get hashCode =>
        id.hashCode +
        deviceId.hashCode +
        pushTokenId.hashCode +
        endpointKind.hashCode +
        status.hashCode +
        errorCode.hashCode +
        deliveredAt.hashCode +
        readAt.hashCode;

  factory NotificationDelivery.fromJson(Map<String, dynamic> json) => _$NotificationDeliveryFromJson(json);

  Map<String, dynamic> toJson() => _$NotificationDeliveryToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

