//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/notification_preferences.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'user_profile.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class UserProfile {
  /// Returns a new [UserProfile] instance.
  UserProfile({

    required  this.userId,

    required  this.email,

     this.displayName,

     this.avatarUrl,

     this.locale,

     this.timezone,

     this.bio,

     this.jobTitle,

     this.notificationPreferences,

    required  this.updatedAt,
  });

  @JsonKey(
    
    name: r'user_id',
    required: true,
    includeIfNull: false,
  )


  final String userId;



      /// Canonical verified account login e-mail (immutable via profile PATCH).
  @JsonKey(
    
    name: r'email',
    required: true,
    includeIfNull: false,
  )


  final String email;



  @JsonKey(
    
    name: r'display_name',
    required: false,
    includeIfNull: false,
  )


  final String? displayName;



  @JsonKey(
    
    name: r'avatar_url',
    required: false,
    includeIfNull: false,
  )


  final String? avatarUrl;



  @JsonKey(
    
    name: r'locale',
    required: false,
    includeIfNull: false,
  )


  final String? locale;



  @JsonKey(
    
    name: r'timezone',
    required: false,
    includeIfNull: false,
  )


  final String? timezone;



  @JsonKey(
    
    name: r'bio',
    required: false,
    includeIfNull: false,
  )


  final String? bio;



  @JsonKey(
    
    name: r'job_title',
    required: false,
    includeIfNull: false,
  )


  final String? jobTitle;



  @JsonKey(
    
    name: r'notification_preferences',
    required: false,
    includeIfNull: false,
  )


  final NotificationPreferences? notificationPreferences;



  @JsonKey(
    
    name: r'updated_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime updatedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is UserProfile &&
      other.userId == userId &&
      other.email == email &&
      other.displayName == displayName &&
      other.avatarUrl == avatarUrl &&
      other.locale == locale &&
      other.timezone == timezone &&
      other.bio == bio &&
      other.jobTitle == jobTitle &&
      other.notificationPreferences == notificationPreferences &&
      other.updatedAt == updatedAt;

    @override
    int get hashCode =>
        userId.hashCode +
        email.hashCode +
        displayName.hashCode +
        avatarUrl.hashCode +
        locale.hashCode +
        timezone.hashCode +
        bio.hashCode +
        jobTitle.hashCode +
        notificationPreferences.hashCode +
        updatedAt.hashCode;

  factory UserProfile.fromJson(Map<String, dynamic> json) => _$UserProfileFromJson(json);

  Map<String, dynamic> toJson() => _$UserProfileToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

