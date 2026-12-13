//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/notification_scope.dart';
import 'package:hugo_api/src/model/notification_priority.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'send_notification_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class SendNotificationRequest {
  /// Returns a new [SendNotificationRequest] instance.
  SendNotificationRequest({

    required  this.scope,

     this.userId,

     this.deviceId,

    required  this.title,

    required  this.body,

     this.iconUrl,

     this.imageUrl,

     this.actionUrl,

     this.priority,

     this.category,

     this.metadata,
  });

  @JsonKey(
    
    name: r'scope',
    required: true,
    includeIfNull: false,
  )


  final NotificationScope scope;



      /// Optional target user ULID within the caller active account (for `scope: account`; defaults to all account members or caller depending on role).
  @JsonKey(
    
    name: r'user_id',
    required: false,
    includeIfNull: false,
  )


  final String? userId;



      /// Required when `scope: device`; must identify a human-attended endpoint (`ios`, `macos`, `windows`, `android`, `web`), never `companion`.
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



      /// Optional HTTPS icon URL rendered with the notification.
  @JsonKey(
    
    name: r'icon_url',
    required: false,
    includeIfNull: false,
  )


  final String? iconUrl;



      /// Optional HTTPS rich preview image URL rendered in mobile/desktop/web notifications.
  @JsonKey(
    
    name: r'image_url',
    required: false,
    includeIfNull: false,
  )


  final String? imageUrl;



      /// Optional deep-link or HTTPS URL opened when the user taps the notification.
  @JsonKey(
    
    name: r'action_url',
    required: false,
    includeIfNull: false,
  )


  final String? actionUrl;



  @JsonKey(
    
    name: r'priority',
    required: false,
    includeIfNull: false,
  )


  final NotificationPriority? priority;



      /// Optional notification grouping tag (e.g. `reauth`, `approval`, `system`, `bot_alert`).
  @JsonKey(
    
    name: r'category',
    required: false,
    includeIfNull: false,
  )


  final String? category;



      /// Optional arbitrary non-secret key-value metadata passed through to recipient clients.
  @JsonKey(
    
    name: r'metadata',
    required: false,
    includeIfNull: false,
  )


  final Map<String, Object?>? metadata;





    @override
    bool operator ==(Object other) => identical(this, other) || other is SendNotificationRequest &&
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
      other.metadata == metadata;

    @override
    int get hashCode =>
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
        metadata.hashCode;

  factory SendNotificationRequest.fromJson(Map<String, dynamic> json) => _$SendNotificationRequestFromJson(json);

  Map<String, dynamic> toJson() => _$SendNotificationRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

