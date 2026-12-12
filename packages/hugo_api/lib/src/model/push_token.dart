//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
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





    @override
    bool operator ==(Object other) => identical(this, other) || other is PushToken &&
      other.id == id &&
      other.userId == userId &&
      other.platform == platform &&
      other.createdAt == createdAt;

    @override
    int get hashCode =>
        id.hashCode +
        userId.hashCode +
        platform.hashCode +
        createdAt.hashCode;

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


