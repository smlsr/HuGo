//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/notification_scope.dart';
import 'package:hugo_api/src/model/notification_priority.dart';
import 'package:hugo_api/src/model/notification_delivery.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'notification_message.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class NotificationMessage {
  /// Returns a new [NotificationMessage] instance.
  NotificationMessage({

    required  this.id,

    required  this.scope,

     this.userId,

     this.deviceId,

    required  this.title,

    required  this.body,

     this.iconUrl,

     this.imageUrl,

     this.actionUrl,

    required  this.priority,

     this.category,

     this.metadata,

    required  this.deliveredCount,

    required  this.failedCount,

    required  this.skippedCompanionCount,

     this.deliveries,

     this.readAt,

    required  this.createdAt,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'scope',
    required: true,
    includeIfNull: false,
  )


  final NotificationScope scope;



  @JsonKey(
    
    name: r'user_id',
    required: false,
    includeIfNull: false,
  )


  final String? userId;



  @JsonKey(
    
    name: r'device_id',
    required: false,
    includeIfNull: false,
  )


  final String? deviceId;



  @JsonKey(
    
    name: r'title',
    required: true,
    includeIfNull: false,
  )


  final String title;



  @JsonKey(
    
    name: r'body',
    required: true,
    includeIfNull: false,
  )


  final String body;



  @JsonKey(
    
    name: r'icon_url',
    required: false,
    includeIfNull: false,
  )


  final String? iconUrl;



  @JsonKey(
    
    name: r'image_url',
    required: false,
    includeIfNull: false,
  )


  final String? imageUrl;



  @JsonKey(
    
    name: r'action_url',
    required: false,
    includeIfNull: false,
  )


  final String? actionUrl;



  @JsonKey(
    
    name: r'priority',
    required: true,
    includeIfNull: false,
  )


  final NotificationPriority priority;



  @JsonKey(
    
    name: r'category',
    required: false,
    includeIfNull: false,
  )


  final String? category;



  @JsonKey(
    
    name: r'metadata',
    required: false,
    includeIfNull: false,
  )


  final Map<String, Object?>? metadata;



  @JsonKey(
    
    name: r'delivered_count',
    required: true,
    includeIfNull: false,
  )


  final int deliveredCount;



      /// Number of eligible human-endpoint delivery attempts that failed.
  @JsonKey(
    
    name: r'failed_count',
    required: true,
    includeIfNull: false,
  )


  final int failedCount;



      /// Number of headless `companion` devices intentionally skipped during account-wide fanout.
  @JsonKey(
    
    name: r'skipped_companion_count',
    required: true,
    includeIfNull: false,
  )


  final int skippedCompanionCount;



  @JsonKey(
    
    name: r'deliveries',
    required: false,
    includeIfNull: false,
  )


  final List<NotificationDelivery>? deliveries;



  @JsonKey(
    
    name: r'read_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? readAt;



  @JsonKey(
    
    name: r'created_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime createdAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is NotificationMessage &&
      other.id == id &&
      other.scope == scope &&
      other.userId == userId &&
      other.deviceId == deviceId &&
      other.title == title &&
      other.body == body &&
      other.iconUrl == iconUrl &&
      other.imageUrl == imageUrl &&
      other.actionUrl == actionUrl &&
      other.priority == priority &&
      other.category == category &&
      other.metadata == metadata &&
      other.deliveredCount == deliveredCount &&
      other.failedCount == failedCount &&
      other.skippedCompanionCount == skippedCompanionCount &&
      other.deliveries == deliveries &&
      other.readAt == readAt &&
      other.createdAt == createdAt;

    @override
    int get hashCode =>
        id.hashCode +
        scope.hashCode +
        userId.hashCode +
        deviceId.hashCode +
        title.hashCode +
        body.hashCode +
        iconUrl.hashCode +
        imageUrl.hashCode +
        actionUrl.hashCode +
        priority.hashCode +
        category.hashCode +
        metadata.hashCode +
        deliveredCount.hashCode +
        failedCount.hashCode +
        skippedCompanionCount.hashCode +
        deliveries.hashCode +
        readAt.hashCode +
        createdAt.hashCode;

  factory NotificationMessage.fromJson(Map<String, dynamic> json) => _$NotificationMessageFromJson(json);

  Map<String, dynamic> toJson() => _$NotificationMessageToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

