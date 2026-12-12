// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'app_auth_handoff_complete_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$AppAuthHandoffCompleteResponseCWProxy {
  AppAuthHandoffCompleteResponse handoffId(String handoffId);

  AppAuthHandoffCompleteResponse callbackMode(AppAuthCallbackMode callbackMode);

  AppAuthHandoffCompleteResponse loopbackPort(int? loopbackPort);

  AppAuthHandoffCompleteResponse callbackUrl(String? callbackUrl);

  AppAuthHandoffCompleteResponse exchangeCode(String exchangeCode);

  AppAuthHandoffCompleteResponse manualCode(String manualCode);

  AppAuthHandoffCompleteResponse state(String state);

  AppAuthHandoffCompleteResponse expiresAt(DateTime expiresAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AppAuthHandoffCompleteResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AppAuthHandoffCompleteResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  AppAuthHandoffCompleteResponse call({
    String handoffId,
    AppAuthCallbackMode callbackMode,
    int? loopbackPort,
    String? callbackUrl,
    String exchangeCode,
    String manualCode,
    String state,
    DateTime expiresAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfAppAuthHandoffCompleteResponse.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfAppAuthHandoffCompleteResponse.copyWith.fieldName(...)`
class _$AppAuthHandoffCompleteResponseCWProxyImpl
    implements _$AppAuthHandoffCompleteResponseCWProxy {
  const _$AppAuthHandoffCompleteResponseCWProxyImpl(this._value);

  final AppAuthHandoffCompleteResponse _value;

  @override
  AppAuthHandoffCompleteResponse handoffId(String handoffId) =>
      this(handoffId: handoffId);

  @override
  AppAuthHandoffCompleteResponse callbackMode(
    AppAuthCallbackMode callbackMode,
  ) => this(callbackMode: callbackMode);

  @override
  AppAuthHandoffCompleteResponse loopbackPort(int? loopbackPort) =>
      this(loopbackPort: loopbackPort);

  @override
  AppAuthHandoffCompleteResponse callbackUrl(String? callbackUrl) =>
      this(callbackUrl: callbackUrl);

  @override
  AppAuthHandoffCompleteResponse exchangeCode(String exchangeCode) =>
      this(exchangeCode: exchangeCode);

  @override
  AppAuthHandoffCompleteResponse manualCode(String manualCode) =>
      this(manualCode: manualCode);

  @override
  AppAuthHandoffCompleteResponse state(String state) => this(state: state);

  @override
  AppAuthHandoffCompleteResponse expiresAt(DateTime expiresAt) =>
      this(expiresAt: expiresAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AppAuthHandoffCompleteResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AppAuthHandoffCompleteResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  AppAuthHandoffCompleteResponse call({
    Object? handoffId = const $CopyWithPlaceholder(),
    Object? callbackMode = const $CopyWithPlaceholder(),
    Object? loopbackPort = const $CopyWithPlaceholder(),
    Object? callbackUrl = const $CopyWithPlaceholder(),
    Object? exchangeCode = const $CopyWithPlaceholder(),
    Object? manualCode = const $CopyWithPlaceholder(),
    Object? state = const $CopyWithPlaceholder(),
    Object? expiresAt = const $CopyWithPlaceholder(),
  }) {
    return AppAuthHandoffCompleteResponse(
      handoffId: handoffId == const $CopyWithPlaceholder()
          ? _value.handoffId
          // ignore: cast_nullable_to_non_nullable
          : handoffId as String,
      callbackMode: callbackMode == const $CopyWithPlaceholder()
          ? _value.callbackMode
          // ignore: cast_nullable_to_non_nullable
          : callbackMode as AppAuthCallbackMode,
      loopbackPort: loopbackPort == const $CopyWithPlaceholder()
          ? _value.loopbackPort
          // ignore: cast_nullable_to_non_nullable
          : loopbackPort as int?,
      callbackUrl: callbackUrl == const $CopyWithPlaceholder()
          ? _value.callbackUrl
          // ignore: cast_nullable_to_non_nullable
          : callbackUrl as String?,
      exchangeCode: exchangeCode == const $CopyWithPlaceholder()
          ? _value.exchangeCode
          // ignore: cast_nullable_to_non_nullable
          : exchangeCode as String,
      manualCode: manualCode == const $CopyWithPlaceholder()
          ? _value.manualCode
          // ignore: cast_nullable_to_non_nullable
          : manualCode as String,
      state: state == const $CopyWithPlaceholder()
          ? _value.state
          // ignore: cast_nullable_to_non_nullable
          : state as String,
      expiresAt: expiresAt == const $CopyWithPlaceholder()
          ? _value.expiresAt
          // ignore: cast_nullable_to_non_nullable
          : expiresAt as DateTime,
    );
  }
}

extension $AppAuthHandoffCompleteResponseCopyWith
    on AppAuthHandoffCompleteResponse {
  /// Returns a callable class that can be used as follows: `instanceOfAppAuthHandoffCompleteResponse.copyWith(...)` or like so:`instanceOfAppAuthHandoffCompleteResponse.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$AppAuthHandoffCompleteResponseCWProxy get copyWith =>
      _$AppAuthHandoffCompleteResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

AppAuthHandoffCompleteResponse _$AppAuthHandoffCompleteResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'AppAuthHandoffCompleteResponse',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'handoff_id',
        'callback_mode',
        'exchange_code',
        'manual_code',
        'state',
        'expires_at',
      ],
    );
    final val = AppAuthHandoffCompleteResponse(
      handoffId: $checkedConvert('handoff_id', (v) => v as String),
      callbackMode: $checkedConvert(
        'callback_mode',
        (v) => $enumDecode(_$AppAuthCallbackModeEnumMap, v),
      ),
      loopbackPort: $checkedConvert(
        'loopback_port',
        (v) => (v as num?)?.toInt(),
      ),
      callbackUrl: $checkedConvert('callback_url', (v) => v as String?),
      exchangeCode: $checkedConvert('exchange_code', (v) => v as String),
      manualCode: $checkedConvert('manual_code', (v) => v as String),
      state: $checkedConvert('state', (v) => v as String),
      expiresAt: $checkedConvert(
        'expires_at',
        (v) => DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'handoffId': 'handoff_id',
    'callbackMode': 'callback_mode',
    'loopbackPort': 'loopback_port',
    'callbackUrl': 'callback_url',
    'exchangeCode': 'exchange_code',
    'manualCode': 'manual_code',
    'expiresAt': 'expires_at',
  },
);

Map<String, dynamic> _$AppAuthHandoffCompleteResponseToJson(
  AppAuthHandoffCompleteResponse instance,
) => <String, dynamic>{
  'handoff_id': instance.handoffId,
  'callback_mode': _$AppAuthCallbackModeEnumMap[instance.callbackMode]!,
  'loopback_port': ?instance.loopbackPort,
  'callback_url': ?instance.callbackUrl,
  'exchange_code': instance.exchangeCode,
  'manual_code': instance.manualCode,
  'state': instance.state,
  'expires_at': instance.expiresAt.toIso8601String(),
};

const _$AppAuthCallbackModeEnumMap = {
  AppAuthCallbackMode.AppAuthCallbackModeLoopbackPost: 'loopback_post',
  AppAuthCallbackMode.AppAuthCallbackModeDeepLink: 'deep_link',
  AppAuthCallbackMode.AppAuthCallbackModeManualCode: 'manual_code',
};
