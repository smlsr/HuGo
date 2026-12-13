// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'user_profile_update_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$UserProfileUpdateRequestCWProxy {
  UserProfileUpdateRequest displayName(String? displayName);

  UserProfileUpdateRequest avatarUrl(String? avatarUrl);

  UserProfileUpdateRequest locale(String? locale);

  UserProfileUpdateRequest timezone(String? timezone);

  UserProfileUpdateRequest bio(String? bio);

  UserProfileUpdateRequest jobTitle(String? jobTitle);

  UserProfileUpdateRequest notificationPreferences(
    NotificationPreferences? notificationPreferences,
  );

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UserProfileUpdateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UserProfileUpdateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  UserProfileUpdateRequest call({
    String? displayName,
    String? avatarUrl,
    String? locale,
    String? timezone,
    String? bio,
    String? jobTitle,
    NotificationPreferences? notificationPreferences,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfUserProfileUpdateRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfUserProfileUpdateRequest.copyWith.fieldName(...)`
class _$UserProfileUpdateRequestCWProxyImpl
    implements _$UserProfileUpdateRequestCWProxy {
  const _$UserProfileUpdateRequestCWProxyImpl(this._value);

  final UserProfileUpdateRequest _value;

  @override
  UserProfileUpdateRequest displayName(String? displayName) =>
      this(displayName: displayName);

  @override
  UserProfileUpdateRequest avatarUrl(String? avatarUrl) =>
      this(avatarUrl: avatarUrl);

  @override
  UserProfileUpdateRequest locale(String? locale) => this(locale: locale);

  @override
  UserProfileUpdateRequest timezone(String? timezone) =>
      this(timezone: timezone);

  @override
  UserProfileUpdateRequest bio(String? bio) => this(bio: bio);

  @override
  UserProfileUpdateRequest jobTitle(String? jobTitle) =>
      this(jobTitle: jobTitle);

  @override
  UserProfileUpdateRequest notificationPreferences(
    NotificationPreferences? notificationPreferences,
  ) => this(notificationPreferences: notificationPreferences);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UserProfileUpdateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UserProfileUpdateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  UserProfileUpdateRequest call({
    Object? displayName = const $CopyWithPlaceholder(),
    Object? avatarUrl = const $CopyWithPlaceholder(),
    Object? locale = const $CopyWithPlaceholder(),
    Object? timezone = const $CopyWithPlaceholder(),
    Object? bio = const $CopyWithPlaceholder(),
    Object? jobTitle = const $CopyWithPlaceholder(),
    Object? notificationPreferences = const $CopyWithPlaceholder(),
  }) {
    return UserProfileUpdateRequest(
      displayName: displayName == const $CopyWithPlaceholder()
          ? _value.displayName
          // ignore: cast_nullable_to_non_nullable
          : displayName as String?,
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
    );
  }
}

extension $UserProfileUpdateRequestCopyWith on UserProfileUpdateRequest {
  /// Returns a callable class that can be used as follows: `instanceOfUserProfileUpdateRequest.copyWith(...)` or like so:`instanceOfUserProfileUpdateRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$UserProfileUpdateRequestCWProxy get copyWith =>
      _$UserProfileUpdateRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

UserProfileUpdateRequest _$UserProfileUpdateRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'UserProfileUpdateRequest',
  json,
  ($checkedConvert) {
    final val = UserProfileUpdateRequest(
      displayName: $checkedConvert('display_name', (v) => v as String?),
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
    );
    return val;
  },
  fieldKeyMap: const {
    'displayName': 'display_name',
    'avatarUrl': 'avatar_url',
    'jobTitle': 'job_title',
    'notificationPreferences': 'notification_preferences',
  },
);

Map<String, dynamic> _$UserProfileUpdateRequestToJson(
  UserProfileUpdateRequest instance,
) => <String, dynamic>{
  'display_name': ?instance.displayName,
  'avatar_url': ?instance.avatarUrl,
  'locale': ?instance.locale,
  'timezone': ?instance.timezone,
  'bio': ?instance.bio,
  'job_title': ?instance.jobTitle,
  'notification_preferences': ?instance.notificationPreferences?.toJson(),
};
