// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'user_profile.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$UserProfileCWProxy {
  UserProfile userId(String userId);

  UserProfile email(String email);

  UserProfile displayName(String? displayName);

  UserProfile firstName(String? firstName);

  UserProfile lastName(String? lastName);

  UserProfile age(int? age);

  UserProfile phoneNumber(String? phoneNumber);

  UserProfile hasPassword(bool? hasPassword);

  UserProfile avatarUrl(String? avatarUrl);

  UserProfile locale(String? locale);

  UserProfile timezone(String? timezone);

  UserProfile bio(String? bio);

  UserProfile jobTitle(String? jobTitle);

  UserProfile notificationPreferences(
    NotificationPreferences? notificationPreferences,
  );

  UserProfile updatedAt(DateTime updatedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UserProfile(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UserProfile(...).copyWith(id: 12, name: "My name")
  /// ````
  UserProfile call({
    String userId,
    String email,
    String? displayName,
    String? firstName,
    String? lastName,
    int? age,
    String? phoneNumber,
    bool? hasPassword,
    String? avatarUrl,
    String? locale,
    String? timezone,
    String? bio,
    String? jobTitle,
    NotificationPreferences? notificationPreferences,
    DateTime updatedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfUserProfile.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfUserProfile.copyWith.fieldName(...)`
class _$UserProfileCWProxyImpl implements _$UserProfileCWProxy {
  const _$UserProfileCWProxyImpl(this._value);

  final UserProfile _value;

  @override
  UserProfile userId(String userId) => this(userId: userId);

  @override
  UserProfile email(String email) => this(email: email);

  @override
  UserProfile displayName(String? displayName) =>
      this(displayName: displayName);

  @override
  UserProfile firstName(String? firstName) => this(firstName: firstName);

  @override
  UserProfile lastName(String? lastName) => this(lastName: lastName);

  @override
  UserProfile age(int? age) => this(age: age);

  @override
  UserProfile phoneNumber(String? phoneNumber) =>
      this(phoneNumber: phoneNumber);

  @override
  UserProfile hasPassword(bool? hasPassword) => this(hasPassword: hasPassword);

  @override
  UserProfile avatarUrl(String? avatarUrl) => this(avatarUrl: avatarUrl);

  @override
  UserProfile locale(String? locale) => this(locale: locale);

  @override
  UserProfile timezone(String? timezone) => this(timezone: timezone);

  @override
  UserProfile bio(String? bio) => this(bio: bio);

  @override
  UserProfile jobTitle(String? jobTitle) => this(jobTitle: jobTitle);

  @override
  UserProfile notificationPreferences(
    NotificationPreferences? notificationPreferences,
  ) => this(notificationPreferences: notificationPreferences);

  @override
  UserProfile updatedAt(DateTime updatedAt) => this(updatedAt: updatedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UserProfile(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UserProfile(...).copyWith(id: 12, name: "My name")
  /// ````
  UserProfile call({
    Object? userId = const $CopyWithPlaceholder(),
    Object? email = const $CopyWithPlaceholder(),
    Object? displayName = const $CopyWithPlaceholder(),
    Object? firstName = const $CopyWithPlaceholder(),
    Object? lastName = const $CopyWithPlaceholder(),
    Object? age = const $CopyWithPlaceholder(),
    Object? phoneNumber = const $CopyWithPlaceholder(),
    Object? hasPassword = const $CopyWithPlaceholder(),
    Object? avatarUrl = const $CopyWithPlaceholder(),
    Object? locale = const $CopyWithPlaceholder(),
    Object? timezone = const $CopyWithPlaceholder(),
    Object? bio = const $CopyWithPlaceholder(),
    Object? jobTitle = const $CopyWithPlaceholder(),
    Object? notificationPreferences = const $CopyWithPlaceholder(),
    Object? updatedAt = const $CopyWithPlaceholder(),
  }) {
    return UserProfile(
      userId: userId == const $CopyWithPlaceholder()
          ? _value.userId
          // ignore: cast_nullable_to_non_nullable
          : userId as String,
      email: email == const $CopyWithPlaceholder()
          ? _value.email
          // ignore: cast_nullable_to_non_nullable
          : email as String,
      displayName: displayName == const $CopyWithPlaceholder()
          ? _value.displayName
          // ignore: cast_nullable_to_non_nullable
          : displayName as String?,
      firstName: firstName == const $CopyWithPlaceholder()
          ? _value.firstName
          // ignore: cast_nullable_to_non_nullable
          : firstName as String?,
      lastName: lastName == const $CopyWithPlaceholder()
          ? _value.lastName
          // ignore: cast_nullable_to_non_nullable
          : lastName as String?,
      age: age == const $CopyWithPlaceholder()
          ? _value.age
          // ignore: cast_nullable_to_non_nullable
          : age as int?,
      phoneNumber: phoneNumber == const $CopyWithPlaceholder()
          ? _value.phoneNumber
          // ignore: cast_nullable_to_non_nullable
          : phoneNumber as String?,
      hasPassword: hasPassword == const $CopyWithPlaceholder()
          ? _value.hasPassword
          // ignore: cast_nullable_to_non_nullable
          : hasPassword as bool?,
      avatarUrl: avatarUrl == const $CopyWithPlaceholder()
          ? _value.avatarUrl
          // ignore: cast_nullable_to_non_nullable
          : avatarUrl as String?,
      locale: locale == const $CopyWithPlaceholder()
          ? _value.locale
          // ignore: cast_nullable_to_non_nullable
          : locale as String?,
      timezone: timezone == const $CopyWithPlaceholder()
          ? _value.timezone
          // ignore: cast_nullable_to_non_nullable
          : timezone as String?,
      bio: bio == const $CopyWithPlaceholder()
          ? _value.bio
          // ignore: cast_nullable_to_non_nullable
          : bio as String?,
      jobTitle: jobTitle == const $CopyWithPlaceholder()
          ? _value.jobTitle
          // ignore: cast_nullable_to_non_nullable
          : jobTitle as String?,
      notificationPreferences:
          notificationPreferences == const $CopyWithPlaceholder()
          ? _value.notificationPreferences
          // ignore: cast_nullable_to_non_nullable
          : notificationPreferences as NotificationPreferences?,
      updatedAt: updatedAt == const $CopyWithPlaceholder()
          ? _value.updatedAt
          // ignore: cast_nullable_to_non_nullable
          : updatedAt as DateTime,
    );
  }
}

extension $UserProfileCopyWith on UserProfile {
  /// Returns a callable class that can be used as follows: `instanceOfUserProfile.copyWith(...)` or like so:`instanceOfUserProfile.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$UserProfileCWProxy get copyWith => _$UserProfileCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

UserProfile _$UserProfileFromJson(Map<String, dynamic> json) => $checkedCreate(
  'UserProfile',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['user_id', 'email', 'updated_at']);
    final val = UserProfile(
      userId: $checkedConvert('user_id', (v) => v as String),
      email: $checkedConvert('email', (v) => v as String),
      displayName: $checkedConvert('display_name', (v) => v as String?),
      firstName: $checkedConvert('first_name', (v) => v as String?),
      lastName: $checkedConvert('last_name', (v) => v as String?),
      age: $checkedConvert('age', (v) => (v as num?)?.toInt()),
      phoneNumber: $checkedConvert('phone_number', (v) => v as String?),
      hasPassword: $checkedConvert('has_password', (v) => v as bool?),
      avatarUrl: $checkedConvert('avatar_url', (v) => v as String?),
      locale: $checkedConvert('locale', (v) => v as String?),
      timezone: $checkedConvert('timezone', (v) => v as String?),
      bio: $checkedConvert('bio', (v) => v as String?),
      jobTitle: $checkedConvert('job_title', (v) => v as String?),
      notificationPreferences: $checkedConvert(
        'notification_preferences',
        (v) => v == null
            ? null
            : NotificationPreferences.fromJson(v as Map<String, dynamic>),
      ),
      updatedAt: $checkedConvert(
        'updated_at',
        (v) => DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'userId': 'user_id',
    'displayName': 'display_name',
    'firstName': 'first_name',
    'lastName': 'last_name',
    'phoneNumber': 'phone_number',
    'hasPassword': 'has_password',
    'avatarUrl': 'avatar_url',
    'jobTitle': 'job_title',
    'notificationPreferences': 'notification_preferences',
    'updatedAt': 'updated_at',
  },
);

Map<String, dynamic> _$UserProfileToJson(UserProfile instance) =>
    <String, dynamic>{
      'user_id': instance.userId,
      'email': instance.email,
      'display_name': ?instance.displayName,
      'first_name': ?instance.firstName,
      'last_name': ?instance.lastName,
      'age': ?instance.age,
      'phone_number': ?instance.phoneNumber,
      'has_password': ?instance.hasPassword,
      'avatar_url': ?instance.avatarUrl,
      'locale': ?instance.locale,
      'timezone': ?instance.timezone,
      'bio': ?instance.bio,
      'job_title': ?instance.jobTitle,
      'notification_preferences': ?instance.notificationPreferences?.toJson(),
      'updated_at': instance.updatedAt.toIso8601String(),
    };
