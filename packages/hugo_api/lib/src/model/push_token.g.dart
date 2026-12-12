// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'push_token.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PushTokenCWProxy {
  PushToken id(String id);

  PushToken userId(String userId);

  PushToken platform(PushTokenPlatformEnum platform);

  PushToken createdAt(DateTime createdAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PushToken(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PushToken(...).copyWith(id: 12, name: "My name")
  /// ````
  PushToken call({
    String id,
    String userId,
    PushTokenPlatformEnum platform,
    DateTime createdAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPushToken.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPushToken.copyWith.fieldName(...)`
class _$PushTokenCWProxyImpl implements _$PushTokenCWProxy {
  const _$PushTokenCWProxyImpl(this._value);

  final PushToken _value;

  @override
  PushToken id(String id) => this(id: id);

  @override
  PushToken userId(String userId) => this(userId: userId);

  @override
  PushToken platform(PushTokenPlatformEnum platform) =>
      this(platform: platform);

  @override
  PushToken createdAt(DateTime createdAt) => this(createdAt: createdAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PushToken(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PushToken(...).copyWith(id: 12, name: "My name")
  /// ````
  PushToken call({
    Object? id = const $CopyWithPlaceholder(),
    Object? userId = const $CopyWithPlaceholder(),
    Object? platform = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
  }) {
    return PushToken(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      userId: userId == const $CopyWithPlaceholder()
          ? _value.userId
          // ignore: cast_nullable_to_non_nullable
          : userId as String,
      platform: platform == const $CopyWithPlaceholder()
          ? _value.platform
          // ignore: cast_nullable_to_non_nullable
          : platform as PushTokenPlatformEnum,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime,
    );
  }
}

extension $PushTokenCopyWith on PushToken {
  /// Returns a callable class that can be used as follows: `instanceOfPushToken.copyWith(...)` or like so:`instanceOfPushToken.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PushTokenCWProxy get copyWith => _$PushTokenCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PushToken _$PushTokenFromJson(Map<String, dynamic> json) =>
    $checkedCreate('PushToken', json, ($checkedConvert) {
      $checkKeys(
        json,
        requiredKeys: const ['id', 'user_id', 'platform', 'created_at'],
      );
      final val = PushToken(
        id: $checkedConvert('id', (v) => v as String),
        userId: $checkedConvert('user_id', (v) => v as String),
        platform: $checkedConvert(
          'platform',
          (v) => $enumDecode(_$PushTokenPlatformEnumEnumMap, v),
        ),
        createdAt: $checkedConvert(
          'created_at',
          (v) => DateTime.parse(v as String),
        ),
      );
      return val;
    }, fieldKeyMap: const {'userId': 'user_id', 'createdAt': 'created_at'});

Map<String, dynamic> _$PushTokenToJson(PushToken instance) => <String, dynamic>{
  'id': instance.id,
  'user_id': instance.userId,
  'platform': _$PushTokenPlatformEnumEnumMap[instance.platform]!,
  'created_at': instance.createdAt.toIso8601String(),
};

const _$PushTokenPlatformEnumEnumMap = {
  PushTokenPlatformEnum.apns: 'apns',
  PushTokenPlatformEnum.fcm: 'fcm',
  PushTokenPlatformEnum.web: 'web',
};
