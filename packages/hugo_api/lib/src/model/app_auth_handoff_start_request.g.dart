// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'app_auth_handoff_start_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$AppAuthHandoffStartRequestCWProxy {
  AppAuthHandoffStartRequest clientKind(AppAuthClientKind clientKind);

  AppAuthHandoffStartRequest callbackMode(AppAuthCallbackMode callbackMode);

  AppAuthHandoffStartRequest loopbackPort(int? loopbackPort);

  AppAuthHandoffStartRequest callbackUrl(String? callbackUrl);

  AppAuthHandoffStartRequest codeChallenge(String codeChallenge);

  AppAuthHandoffStartRequest codeChallengeMethod(
    AppAuthHandoffStartRequestCodeChallengeMethodEnum codeChallengeMethod,
  );

  AppAuthHandoffStartRequest state(String state);

  AppAuthHandoffStartRequest handoffKeyHash(String handoffKeyHash);

  AppAuthHandoffStartRequest tokenClass(TokenClass? tokenClass);

  AppAuthHandoffStartRequest deviceName(String? deviceName);

  AppAuthHandoffStartRequest endpointKind(
    NotificationEndpointKind? endpointKind,
  );

  AppAuthHandoffStartRequest appVersion(String? appVersion);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AppAuthHandoffStartRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AppAuthHandoffStartRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  AppAuthHandoffStartRequest call({
    AppAuthClientKind clientKind,
    AppAuthCallbackMode callbackMode,
    int? loopbackPort,
    String? callbackUrl,
    String codeChallenge,
    AppAuthHandoffStartRequestCodeChallengeMethodEnum codeChallengeMethod,
    String state,
    String handoffKeyHash,
    TokenClass? tokenClass,
    String? deviceName,
    NotificationEndpointKind? endpointKind,
    String? appVersion,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfAppAuthHandoffStartRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfAppAuthHandoffStartRequest.copyWith.fieldName(...)`
class _$AppAuthHandoffStartRequestCWProxyImpl
    implements _$AppAuthHandoffStartRequestCWProxy {
  const _$AppAuthHandoffStartRequestCWProxyImpl(this._value);

  final AppAuthHandoffStartRequest _value;

  @override
  AppAuthHandoffStartRequest clientKind(AppAuthClientKind clientKind) =>
      this(clientKind: clientKind);

  @override
  AppAuthHandoffStartRequest callbackMode(AppAuthCallbackMode callbackMode) =>
      this(callbackMode: callbackMode);

  @override
  AppAuthHandoffStartRequest loopbackPort(int? loopbackPort) =>
      this(loopbackPort: loopbackPort);

  @override
  AppAuthHandoffStartRequest callbackUrl(String? callbackUrl) =>
      this(callbackUrl: callbackUrl);

  @override
  AppAuthHandoffStartRequest codeChallenge(String codeChallenge) =>
      this(codeChallenge: codeChallenge);

  @override
  AppAuthHandoffStartRequest codeChallengeMethod(
    AppAuthHandoffStartRequestCodeChallengeMethodEnum codeChallengeMethod,
  ) => this(codeChallengeMethod: codeChallengeMethod);

  @override
  AppAuthHandoffStartRequest state(String state) => this(state: state);

  @override
  AppAuthHandoffStartRequest handoffKeyHash(String handoffKeyHash) =>
      this(handoffKeyHash: handoffKeyHash);

  @override
  AppAuthHandoffStartRequest tokenClass(TokenClass? tokenClass) =>
      this(tokenClass: tokenClass);

  @override
  AppAuthHandoffStartRequest deviceName(String? deviceName) =>
      this(deviceName: deviceName);

  @override
  AppAuthHandoffStartRequest endpointKind(
    NotificationEndpointKind? endpointKind,
  ) => this(endpointKind: endpointKind);

  @override
  AppAuthHandoffStartRequest appVersion(String? appVersion) =>
      this(appVersion: appVersion);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AppAuthHandoffStartRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AppAuthHandoffStartRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  AppAuthHandoffStartRequest call({
    Object? clientKind = const $CopyWithPlaceholder(),
    Object? callbackMode = const $CopyWithPlaceholder(),
    Object? loopbackPort = const $CopyWithPlaceholder(),
    Object? callbackUrl = const $CopyWithPlaceholder(),
    Object? codeChallenge = const $CopyWithPlaceholder(),
    Object? codeChallengeMethod = const $CopyWithPlaceholder(),
    Object? state = const $CopyWithPlaceholder(),
    Object? handoffKeyHash = const $CopyWithPlaceholder(),
    Object? tokenClass = const $CopyWithPlaceholder(),
    Object? deviceName = const $CopyWithPlaceholder(),
    Object? endpointKind = const $CopyWithPlaceholder(),
    Object? appVersion = const $CopyWithPlaceholder(),
  }) {
    return AppAuthHandoffStartRequest(
      clientKind: clientKind == const $CopyWithPlaceholder()
          ? _value.clientKind
          // ignore: cast_nullable_to_non_nullable
          : clientKind as AppAuthClientKind,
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
      codeChallenge: codeChallenge == const $CopyWithPlaceholder()
          ? _value.codeChallenge
          // ignore: cast_nullable_to_non_nullable
          : codeChallenge as String,
      codeChallengeMethod: codeChallengeMethod == const $CopyWithPlaceholder()
          ? _value.codeChallengeMethod
          // ignore: cast_nullable_to_non_nullable
          : codeChallengeMethod
                as AppAuthHandoffStartRequestCodeChallengeMethodEnum,
      state: state == const $CopyWithPlaceholder()
          ? _value.state
          // ignore: cast_nullable_to_non_nullable
          : state as String,
      handoffKeyHash: handoffKeyHash == const $CopyWithPlaceholder()
          ? _value.handoffKeyHash
          // ignore: cast_nullable_to_non_nullable
          : handoffKeyHash as String,
      tokenClass: tokenClass == const $CopyWithPlaceholder()
          ? _value.tokenClass
          // ignore: cast_nullable_to_non_nullable
          : tokenClass as TokenClass?,
      deviceName: deviceName == const $CopyWithPlaceholder()
          ? _value.deviceName
          // ignore: cast_nullable_to_non_nullable
          : deviceName as String?,
      endpointKind: endpointKind == const $CopyWithPlaceholder()
          ? _value.endpointKind
          // ignore: cast_nullable_to_non_nullable
          : endpointKind as NotificationEndpointKind?,
      appVersion: appVersion == const $CopyWithPlaceholder()
          ? _value.appVersion
          // ignore: cast_nullable_to_non_nullable
          : appVersion as String?,
    );
  }
}

extension $AppAuthHandoffStartRequestCopyWith on AppAuthHandoffStartRequest {
  /// Returns a callable class that can be used as follows: `instanceOfAppAuthHandoffStartRequest.copyWith(...)` or like so:`instanceOfAppAuthHandoffStartRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$AppAuthHandoffStartRequestCWProxy get copyWith =>
      _$AppAuthHandoffStartRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

AppAuthHandoffStartRequest _$AppAuthHandoffStartRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'AppAuthHandoffStartRequest',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'client_kind',
        'callback_mode',
        'code_challenge',
        'code_challenge_method',
        'state',
        'handoff_key_hash',
      ],
    );
    final val = AppAuthHandoffStartRequest(
      clientKind: $checkedConvert(
        'client_kind',
        (v) => $enumDecode(_$AppAuthClientKindEnumMap, v),
      ),
      callbackMode: $checkedConvert(
        'callback_mode',
        (v) => $enumDecode(_$AppAuthCallbackModeEnumMap, v),
      ),
      loopbackPort: $checkedConvert(
        'loopback_port',
        (v) => (v as num?)?.toInt(),
      ),
      callbackUrl: $checkedConvert('callback_url', (v) => v as String?),
      codeChallenge: $checkedConvert('code_challenge', (v) => v as String),
      codeChallengeMethod: $checkedConvert(
        'code_challenge_method',
        (v) => $enumDecode(
          _$AppAuthHandoffStartRequestCodeChallengeMethodEnumEnumMap,
          v,
        ),
      ),
      state: $checkedConvert('state', (v) => v as String),
      handoffKeyHash: $checkedConvert('handoff_key_hash', (v) => v as String),
      tokenClass: $checkedConvert(
        'token_class',
        (v) => $enumDecodeNullable(_$TokenClassEnumMap, v),
      ),
      deviceName: $checkedConvert('device_name', (v) => v as String?),
      endpointKind: $checkedConvert(
        'endpoint_kind',
        (v) => $enumDecodeNullable(_$NotificationEndpointKindEnumMap, v),
      ),
      appVersion: $checkedConvert('app_version', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'clientKind': 'client_kind',
    'callbackMode': 'callback_mode',
    'loopbackPort': 'loopback_port',
    'callbackUrl': 'callback_url',
    'codeChallenge': 'code_challenge',
    'codeChallengeMethod': 'code_challenge_method',
    'handoffKeyHash': 'handoff_key_hash',
    'tokenClass': 'token_class',
    'deviceName': 'device_name',
    'endpointKind': 'endpoint_kind',
    'appVersion': 'app_version',
  },
);

Map<String, dynamic> _$AppAuthHandoffStartRequestToJson(
  AppAuthHandoffStartRequest instance,
) => <String, dynamic>{
  'client_kind': _$AppAuthClientKindEnumMap[instance.clientKind]!,
  'callback_mode': _$AppAuthCallbackModeEnumMap[instance.callbackMode]!,
  'loopback_port': ?instance.loopbackPort,
  'callback_url': ?instance.callbackUrl,
  'code_challenge': instance.codeChallenge,
  'code_challenge_method':
      _$AppAuthHandoffStartRequestCodeChallengeMethodEnumEnumMap[instance
          .codeChallengeMethod]!,
  'state': instance.state,
  'handoff_key_hash': instance.handoffKeyHash,
  'token_class': ?_$TokenClassEnumMap[instance.tokenClass],
  'device_name': ?instance.deviceName,
  'endpoint_kind': ?_$NotificationEndpointKindEnumMap[instance.endpointKind],
  'app_version': ?instance.appVersion,
};

const _$AppAuthClientKindEnumMap = {
  AppAuthClientKind.AppAuthClientKindDesktop: 'desktop',
  AppAuthClientKind.AppAuthClientKindCli: 'cli',
  AppAuthClientKind.AppAuthClientKindIos: 'ios',
  AppAuthClientKind.AppAuthClientKindAndroid: 'android',
  AppAuthClientKind.AppAuthClientKindExtension: 'extension',
};

const _$AppAuthCallbackModeEnumMap = {
  AppAuthCallbackMode.AppAuthCallbackModeLoopbackPost: 'loopback_post',
  AppAuthCallbackMode.AppAuthCallbackModeDeepLink: 'deep_link',
  AppAuthCallbackMode.AppAuthCallbackModeManualCode: 'manual_code',
};

const _$AppAuthHandoffStartRequestCodeChallengeMethodEnumEnumMap = {
  AppAuthHandoffStartRequestCodeChallengeMethodEnum.S256: 'S256',
};

const _$TokenClassEnumMap = {
  TokenClass.TokenClassWebSession: 'web_session',
  TokenClass.TokenClassInteractiveApp: 'interactive_app',
  TokenClass.TokenClassCompanionDaemon: 'companion_daemon',
  TokenClass.TokenClassSubagentWorker: 'subagent_worker',
  TokenClass.TokenClassApiKey: 'api_key',
};

const _$NotificationEndpointKindEnumMap = {
  NotificationEndpointKind.NotificationEndpointKindIos: 'ios',
  NotificationEndpointKind.NotificationEndpointKindMacos: 'macos',
  NotificationEndpointKind.NotificationEndpointKindWindows: 'windows',
  NotificationEndpointKind.NotificationEndpointKindAndroid: 'android',
  NotificationEndpointKind.NotificationEndpointKindWeb: 'web',
  NotificationEndpointKind.NotificationEndpointKindCompanion: 'companion',
};
