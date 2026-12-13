// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'create_browser_backend_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$CreateBrowserBackendRequestCWProxy {
  CreateBrowserBackendRequest id(String? id);

  CreateBrowserBackendRequest name(String name);

  CreateBrowserBackendRequest kind(BrowserBackendKind kind);

  CreateBrowserBackendRequest runsOn(BrowserRunsOn? runsOn);

  CreateBrowserBackendRequest enabled(bool? enabled);

  CreateBrowserBackendRequest endpointUrl(String? endpointUrl);

  CreateBrowserBackendRequest config(Map<String, Object?>? config);

  CreateBrowserBackendRequest credentialSource(
    BrowserCredentialSource? credentialSource,
  );

  CreateBrowserBackendRequest secretRef(String? secretRef);

  CreateBrowserBackendRequest secret(String? secret);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CreateBrowserBackendRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CreateBrowserBackendRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CreateBrowserBackendRequest call({
    String? id,
    String name,
    BrowserBackendKind kind,
    BrowserRunsOn? runsOn,
    bool? enabled,
    String? endpointUrl,
    Map<String, Object?>? config,
    BrowserCredentialSource? credentialSource,
    String? secretRef,
    String? secret,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfCreateBrowserBackendRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfCreateBrowserBackendRequest.copyWith.fieldName(...)`
class _$CreateBrowserBackendRequestCWProxyImpl
    implements _$CreateBrowserBackendRequestCWProxy {
  const _$CreateBrowserBackendRequestCWProxyImpl(this._value);

  final CreateBrowserBackendRequest _value;

  @override
  CreateBrowserBackendRequest id(String? id) => this(id: id);

  @override
  CreateBrowserBackendRequest name(String name) => this(name: name);

  @override
  CreateBrowserBackendRequest kind(BrowserBackendKind kind) => this(kind: kind);

  @override
  CreateBrowserBackendRequest runsOn(BrowserRunsOn? runsOn) =>
      this(runsOn: runsOn);

  @override
  CreateBrowserBackendRequest enabled(bool? enabled) => this(enabled: enabled);

  @override
  CreateBrowserBackendRequest endpointUrl(String? endpointUrl) =>
      this(endpointUrl: endpointUrl);

  @override
  CreateBrowserBackendRequest config(Map<String, Object?>? config) =>
      this(config: config);

  @override
  CreateBrowserBackendRequest credentialSource(
    BrowserCredentialSource? credentialSource,
  ) => this(credentialSource: credentialSource);

  @override
  CreateBrowserBackendRequest secretRef(String? secretRef) =>
      this(secretRef: secretRef);

  @override
  CreateBrowserBackendRequest secret(String? secret) => this(secret: secret);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CreateBrowserBackendRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CreateBrowserBackendRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CreateBrowserBackendRequest call({
    Object? id = const $CopyWithPlaceholder(),
    Object? name = const $CopyWithPlaceholder(),
    Object? kind = const $CopyWithPlaceholder(),
    Object? runsOn = const $CopyWithPlaceholder(),
    Object? enabled = const $CopyWithPlaceholder(),
    Object? endpointUrl = const $CopyWithPlaceholder(),
    Object? config = const $CopyWithPlaceholder(),
    Object? credentialSource = const $CopyWithPlaceholder(),
    Object? secretRef = const $CopyWithPlaceholder(),
    Object? secret = const $CopyWithPlaceholder(),
  }) {
    return CreateBrowserBackendRequest(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String?,
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String,
      kind: kind == const $CopyWithPlaceholder()
          ? _value.kind
          // ignore: cast_nullable_to_non_nullable
          : kind as BrowserBackendKind,
      runsOn: runsOn == const $CopyWithPlaceholder()
          ? _value.runsOn
          // ignore: cast_nullable_to_non_nullable
          : runsOn as BrowserRunsOn?,
      enabled: enabled == const $CopyWithPlaceholder()
          ? _value.enabled
          // ignore: cast_nullable_to_non_nullable
          : enabled as bool?,
      endpointUrl: endpointUrl == const $CopyWithPlaceholder()
          ? _value.endpointUrl
          // ignore: cast_nullable_to_non_nullable
          : endpointUrl as String?,
      config: config == const $CopyWithPlaceholder()
          ? _value.config
          // ignore: cast_nullable_to_non_nullable
          : config as Map<String, Object?>?,
      credentialSource: credentialSource == const $CopyWithPlaceholder()
          ? _value.credentialSource
          // ignore: cast_nullable_to_non_nullable
          : credentialSource as BrowserCredentialSource?,
      secretRef: secretRef == const $CopyWithPlaceholder()
          ? _value.secretRef
          // ignore: cast_nullable_to_non_nullable
          : secretRef as String?,
      secret: secret == const $CopyWithPlaceholder()
          ? _value.secret
          // ignore: cast_nullable_to_non_nullable
          : secret as String?,
    );
  }
}

extension $CreateBrowserBackendRequestCopyWith on CreateBrowserBackendRequest {
  /// Returns a callable class that can be used as follows: `instanceOfCreateBrowserBackendRequest.copyWith(...)` or like so:`instanceOfCreateBrowserBackendRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$CreateBrowserBackendRequestCWProxy get copyWith =>
      _$CreateBrowserBackendRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

CreateBrowserBackendRequest _$CreateBrowserBackendRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'CreateBrowserBackendRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['name', 'kind']);
    final val = CreateBrowserBackendRequest(
      id: $checkedConvert('id', (v) => v as String?),
      name: $checkedConvert('name', (v) => v as String),
      kind: $checkedConvert(
        'kind',
        (v) => $enumDecode(_$BrowserBackendKindEnumMap, v),
      ),
      runsOn: $checkedConvert(
        'runs_on',
        (v) => $enumDecodeNullable(_$BrowserRunsOnEnumMap, v),
      ),
      enabled: $checkedConvert('enabled', (v) => v as bool?),
      endpointUrl: $checkedConvert('endpoint_url', (v) => v as String?),
      config: $checkedConvert('config', (v) => v as Map<String, dynamic>?),
      credentialSource: $checkedConvert(
        'credential_source',
        (v) => $enumDecodeNullable(_$BrowserCredentialSourceEnumMap, v),
      ),
      secretRef: $checkedConvert('secret_ref', (v) => v as String?),
      secret: $checkedConvert('secret', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'runsOn': 'runs_on',
    'endpointUrl': 'endpoint_url',
    'credentialSource': 'credential_source',
    'secretRef': 'secret_ref',
  },
);

Map<String, dynamic> _$CreateBrowserBackendRequestToJson(
  CreateBrowserBackendRequest instance,
) => <String, dynamic>{
  'id': ?instance.id,
  'name': instance.name,
  'kind': _$BrowserBackendKindEnumMap[instance.kind]!,
  'runs_on': ?_$BrowserRunsOnEnumMap[instance.runsOn],
  'enabled': ?instance.enabled,
  'endpoint_url': ?instance.endpointUrl,
  'config': ?instance.config,
  'credential_source':
      ?_$BrowserCredentialSourceEnumMap[instance.credentialSource],
  'secret_ref': ?instance.secretRef,
  'secret': ?instance.secret,
};

const _$BrowserBackendKindEnumMap = {
  BrowserBackendKind.boxChromedp: 'box-chromedp',
  BrowserBackendKind.playwrightMcp: 'playwright-mcp',
  BrowserBackendKind.playwrightPersistentMcp: 'playwright-persistent-mcp',
  BrowserBackendKind.chromeDevtoolsMcp: 'chrome-devtools-mcp',
  BrowserBackendKind.browserbaseMcp: 'browserbase-mcp',
  BrowserBackendKind.kernelMcp: 'kernel-mcp',
  BrowserBackendKind.customMcpBrowser: 'custom-mcp-browser',
};

const _$BrowserRunsOnEnumMap = {
  BrowserRunsOn.host: 'host',
  BrowserRunsOn.computer: 'computer',
  BrowserRunsOn.cloud: 'cloud',
  BrowserRunsOn.gateway: 'gateway',
};

const _$BrowserCredentialSourceEnumMap = {
  BrowserCredentialSource.none: 'none',
  BrowserCredentialSource.platformSecret: 'platform_secret',
  BrowserCredentialSource.byok: 'byok',
  BrowserCredentialSource.vaultRef: 'vault_ref',
};
