// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'app_auth_handoff_start_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$AppAuthHandoffStartResponseCWProxy {
  AppAuthHandoffStartResponse handoffId(String handoffId);

  AppAuthHandoffStartResponse loginUrl(String loginUrl);

  AppAuthHandoffStartResponse callbackMode(AppAuthCallbackMode callbackMode);

  AppAuthHandoffStartResponse expiresIn(int expiresIn);

  AppAuthHandoffStartResponse expiresAt(DateTime expiresAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AppAuthHandoffStartResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AppAuthHandoffStartResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  AppAuthHandoffStartResponse call({
    String handoffId,
    String loginUrl,
    AppAuthCallbackMode callbackMode,
    int expiresIn,
    DateTime expiresAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfAppAuthHandoffStartResponse.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfAppAuthHandoffStartResponse.copyWith.fieldName(...)`
class _$AppAuthHandoffStartResponseCWProxyImpl
    implements _$AppAuthHandoffStartResponseCWProxy {
  const _$AppAuthHandoffStartResponseCWProxyImpl(this._value);

  final AppAuthHandoffStartResponse _value;

  @override
  AppAuthHandoffStartResponse handoffId(String handoffId) =>
      this(handoffId: handoffId);

  @override
  AppAuthHandoffStartResponse loginUrl(String loginUrl) =>
      this(loginUrl: loginUrl);

  @override
  AppAuthHandoffStartResponse callbackMode(AppAuthCallbackMode callbackMode) =>
      this(callbackMode: callbackMode);

  @override
  AppAuthHandoffStartResponse expiresIn(int expiresIn) =>
      this(expiresIn: expiresIn);

  @override
  AppAuthHandoffStartResponse expiresAt(DateTime expiresAt) =>
      this(expiresAt: expiresAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AppAuthHandoffStartResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AppAuthHandoffStartResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  AppAuthHandoffStartResponse call({
    Object? handoffId = const $CopyWithPlaceholder(),
    Object? loginUrl = const $CopyWithPlaceholder(),
    Object? callbackMode = const $CopyWithPlaceholder(),
    Object? expiresIn = const $CopyWithPlaceholder(),
    Object? expiresAt = const $CopyWithPlaceholder(),
  }) {
    return AppAuthHandoffStartResponse(
      handoffId: handoffId == const $CopyWithPlaceholder()
          ? _value.handoffId
          // ignore: cast_nullable_to_non_nullable
          : handoffId as String,
      loginUrl: loginUrl == const $CopyWithPlaceholder()
          ? _value.loginUrl
          // ignore: cast_nullable_to_non_nullable
          : loginUrl as String,
      callbackMode: callbackMode == const $CopyWithPlaceholder()
          ? _value.callbackMode
          // ignore: cast_nullable_to_non_nullable
          : callbackMode as AppAuthCallbackMode,
      expiresIn: expiresIn == const $CopyWithPlaceholder()
          ? _value.expiresIn
          // ignore: cast_nullable_to_non_nullable
          : expiresIn as int,
      expiresAt: expiresAt == const $CopyWithPlaceholder()
          ? _value.expiresAt
          // ignore: cast_nullable_to_non_nullable
          : expiresAt as DateTime,
    );
  }
}

extension $AppAuthHandoffStartResponseCopyWith on AppAuthHandoffStartResponse {
  /// Returns a callable class that can be used as follows: `instanceOfAppAuthHandoffStartResponse.copyWith(...)` or like so:`instanceOfAppAuthHandoffStartResponse.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$AppAuthHandoffStartResponseCWProxy get copyWith =>
      _$AppAuthHandoffStartResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

AppAuthHandoffStartResponse _$AppAuthHandoffStartResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'AppAuthHandoffStartResponse',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'handoff_id',
        'login_url',
        'callback_mode',
        'expires_in',
        'expires_at',
      ],
    );
    final val = AppAuthHandoffStartResponse(
      handoffId: $checkedConvert('handoff_id', (v) => v as String),
      loginUrl: $checkedConvert('login_url', (v) => v as String),
      callbackMode: $checkedConvert(
        'callback_mode',
        (v) => $enumDecode(_$AppAuthCallbackModeEnumMap, v),
      ),
      expiresIn: $checkedConvert('expires_in', (v) => (v as num).toInt()),
      expiresAt: $checkedConvert(
        'expires_at',
        (v) => DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'handoffId': 'handoff_id',
    'loginUrl': 'login_url',
    'callbackMode': 'callback_mode',
    'expiresIn': 'expires_in',
    'expiresAt': 'expires_at',
  },
);

Map<String, dynamic> _$AppAuthHandoffStartResponseToJson(
  AppAuthHandoffStartResponse instance,
) => <String, dynamic>{
  'handoff_id': instance.handoffId,
  'login_url': instance.loginUrl,
  'callback_mode': _$AppAuthCallbackModeEnumMap[instance.callbackMode]!,
  'expires_in': instance.expiresIn,
  'expires_at': instance.expiresAt.toIso8601String(),
};

const _$AppAuthCallbackModeEnumMap = {
  AppAuthCallbackMode.AppAuthCallbackModeLoopbackPost: 'loopback_post',
  AppAuthCallbackMode.AppAuthCallbackModeDeepLink: 'deep_link',
  AppAuthCallbackMode.AppAuthCallbackModeManualCode: 'manual_code',
};
