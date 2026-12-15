//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/notification_preferences.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'user_profile_update_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class UserProfileUpdateRequest {
  /// Returns a new [UserProfileUpdateRequest] instance.
  UserProfileUpdateRequest({

     this.displayName,

     this.firstName,

     this.lastName,

     this.age,

     this.phoneNumber,

     this.avatarUrl,

     this.locale,

     this.timezone,

     this.bio,

     this.jobTitle,

     this.notificationPreferences,
  });

  @JsonKey(
    
    name: r'display_name',
    required: false,
    includeIfNull: false,
  )


  final String? displayName;



      /// Required minimum profile first name (`1..80` characters, `CR-049`).
  @JsonKey(
    
    name: r'first_name',
    required: false,
    includeIfNull: false,
  )


  final String? firstName;



      /// Required minimum profile last name (`1..80` characters, `CR-049`).
  @JsonKey(
    
    name: r'last_name',
    required: false,
    includeIfNull: false,
  )


  final String? lastName;



      /// Required minimum profile age (`13..150`, `CR-049`).
          // minimum: 13
          // maximum: 150
  @JsonKey(
    
    name: r'age',
    required: false,
    includeIfNull: false,
  )


  final int? age;



      /// Required minimum profile phone number (7–15 digits, E.164 or standard format, `CR-049`).
  @JsonKey(
    
    name: r'phone_number',
    required: false,
    includeIfNull: false,
  )


  final String? phoneNumber;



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





    @override
    bool operator ==(Object other) => identical(this, other) || other is UserProfileUpdateRequest &&
      other.displayName == displayName &&
      other.firstName == firstName &&
      other.lastName == lastName &&
      other.age == age &&
      other.phoneNumber == phoneNumber &&
      other.avatarUrl == avatarUrl &&
      other.locale == locale &&
      other.timezone == timezone &&
      other.bio == bio &&
      other.jobTitle == jobTitle &&
      other.notificationPreferences == notificationPreferences;

    @override
    int get hashCode =>
        displayName.hashCode +
        firstName.hashCode +
        lastName.hashCode +
        age.hashCode +
        phoneNumber.hashCode +
        avatarUrl.hashCode +
        locale.hashCode +
        timezone.hashCode +
        bio.hashCode +
        jobTitle.hashCode +
        notificationPreferences.hashCode;

  factory UserProfileUpdateRequest.fromJson(Map<String, dynamic> json) => _$UserProfileUpdateRequestFromJson(json);

  Map<String, dynamic> toJson() => _$UserProfileUpdateRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

