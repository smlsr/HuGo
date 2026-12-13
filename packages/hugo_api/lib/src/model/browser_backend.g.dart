// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'browser_backend.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BrowserBackendCWProxy {
  BrowserBackend id(String id);

  BrowserBackend name(String name);

  BrowserBackend kind(BrowserBackendKind kind);

  BrowserBackend tier(BrowserTier tier);

  BrowserBackend runsOn(BrowserRunsOn runsOn);

  BrowserBackend enabled(bool enabled);

  BrowserBackend endpointUrl(String? endpointUrl);

  BrowserBackend config(Map<String, Object?>? config);

  BrowserBackend credentialSource(BrowserCredentialSource credentialSource);

  BrowserBackend secretRef(String? secretRef);

  BrowserBackend hasSecret(bool hasSecret);

  BrowserBackend health(BrowserBackendHealthState health);

  BrowserBackend lastProbedAt(DateTime? lastProbedAt);

  BrowserBackend version(int version);

  BrowserBackend createdAt(DateTime createdAt);

  BrowserBackend updatedAt(DateTime updatedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BrowserBackend(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BrowserBackend(...).copyWith(id: 12, name: "My name")
  /// ````
  BrowserBackend call({
    String id,
    String name,
    BrowserBackendKind kind,
    BrowserTier tier,
    BrowserRunsOn runsOn,
    bool enabled,
    String? endpointUrl,
    Map<String, Object?>? config,
    BrowserCredentialSource credentialSource,
    String? secretRef,
    bool hasSecret,
    BrowserBackendHealthState health,
    DateTime? lastProbedAt,
    int version,
    DateTime createdAt,
    DateTime updatedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBrowserBackend.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBrowserBackend.copyWith.fieldName(...)`
class _$BrowserBackendCWProxyImpl implements _$BrowserBackendCWProxy {
  const _$BrowserBackendCWProxyImpl(this._value);

  final BrowserBackend _value;

  @override
  BrowserBackend id(String id) => this(id: id);

  @override
  BrowserBackend name(String name) => this(name: name);

  @override
  BrowserBackend kind(BrowserBackendKind kind) => this(kind: kind);

  @override
  BrowserBackend tier(BrowserTier tier) => this(tier: tier);

  @override
  BrowserBackend runsOn(BrowserRunsOn runsOn) => this(runsOn: runsOn);

  @override
  BrowserBackend enabled(bool enabled) => this(enabled: enabled);

  @override
  BrowserBackend endpointUrl(String? endpointUrl) =>
      this(endpointUrl: endpointUrl);

  @override
  BrowserBackend config(Map<String, Object?>? config) => this(config: config);

  @override
  BrowserBackend credentialSource(BrowserCredentialSource credentialSource) =>
      this(credentialSource: credentialSource);

  @override
  BrowserBackend secretRef(String? secretRef) => this(secretRef: secretRef);

  @override
  BrowserBackend hasSecret(bool hasSecret) => this(hasSecret: hasSecret);

  @override
  BrowserBackend health(BrowserBackendHealthState health) =>
      this(health: health);

  @override
  BrowserBackend lastProbedAt(DateTime? lastProbedAt) =>
      this(lastProbedAt: lastProbedAt);

  @override
  BrowserBackend version(int version) => this(version: version);

  @override
  BrowserBackend createdAt(DateTime createdAt) => this(createdAt: createdAt);

  @override
  BrowserBackend updatedAt(DateTime updatedAt) => this(updatedAt: updatedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BrowserBackend(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BrowserBackend(...).copyWith(id: 12, name: "My name")
  /// ````
  BrowserBackend call({
    Object? id = const $CopyWithPlaceholder(),
    Object? name = const $CopyWithPlaceholder(),
    Object? kind = const $CopyWithPlaceholder(),
    Object? tier = const $CopyWithPlaceholder(),
    Object? runsOn = const $CopyWithPlaceholder(),
    Object? enabled = const $CopyWithPlaceholder(),
    Object? endpointUrl = const $CopyWithPlaceholder(),
    Object? config = const $CopyWithPlaceholder(),
    Object? credentialSource = const $CopyWithPlaceholder(),
    Object? secretRef = const $CopyWithPlaceholder(),
    Object? hasSecret = const $CopyWithPlaceholder(),
    Object? health = const $CopyWithPlaceholder(),
    Object? lastProbedAt = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
    Object? updatedAt = const $CopyWithPlaceholder(),
  }) {
    return BrowserBackend(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String,
      kind: kind == const $CopyWithPlaceholder()
          ? _value.kind
          // ignore: cast_nullable_to_non_nullable
          : kind as BrowserBackendKind,
      tier: tier == const $CopyWithPlaceholder()
          ? _value.tier
          // ignore: cast_nullable_to_non_nullable
          : tier as BrowserTier,
      runsOn: runsOn == const $CopyWithPlaceholder()
          ? _value.runsOn
          // ignore: cast_nullable_to_non_nullable
          : runsOn as BrowserRunsOn,
      enabled: enabled == const $CopyWithPlaceholder()
          ? _value.enabled
          // ignore: cast_nullable_to_non_nullable
          : enabled as bool,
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
          : credentialSource as BrowserCredentialSource,
      secretRef: secretRef == const $CopyWithPlaceholder()
          ? _value.secretRef
          // ignore: cast_nullable_to_non_nullable
          : secretRef as String?,
      hasSecret: hasSecret == const $CopyWithPlaceholder()
          ? _value.hasSecret
          // ignore: cast_nullable_to_non_nullable
          : hasSecret as bool,
      health: health == const $CopyWithPlaceholder()
          ? _value.health
          // ignore: cast_nullable_to_non_nullable
          : health as BrowserBackendHealthState,
      lastProbedAt: lastProbedAt == const $CopyWithPlaceholder()
          ? _value.lastProbedAt
          // ignore: cast_nullable_to_non_nullable
          : lastProbedAt as DateTime?,
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as int,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime,
      updatedAt: updatedAt == const $CopyWithPlaceholder()
          ? _value.updatedAt
          // ignore: cast_nullable_to_non_nullable
          : updatedAt as DateTime,
    );
  }
}

extension $BrowserBackendCopyWith on BrowserBackend {
  /// Returns a callable class that can be used as follows: `instanceOfBrowserBackend.copyWith(...)` or like so:`instanceOfBrowserBackend.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BrowserBackendCWProxy get copyWith => _$BrowserBackendCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

BrowserBackend _$BrowserBackendFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'BrowserBackend',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'id',
            'name',
            'kind',
            'tier',
            'runs_on',
            'enabled',
            'credential_source',
            'has_secret',
            'health',
            'version',
            'created_at',
            'updated_at',
          ],
        );
        final val = BrowserBackend(
          id: $checkedConvert('id', (v) => v as String),
          name: $checkedConvert('name', (v) => v as String),
          kind: $checkedConvert(
            'kind',
            (v) => $enumDecode(_$BrowserBackendKindEnumMap, v),
          ),
          tier: $checkedConvert(
            'tier',
            (v) => $enumDecode(_$BrowserTierEnumMap, v),
          ),
          runsOn: $checkedConvert(
            'runs_on',
            (v) => $enumDecode(_$BrowserRunsOnEnumMap, v),
          ),
          enabled: $checkedConvert('enabled', (v) => v as bool),
          endpointUrl: $checkedConvert('endpoint_url', (v) => v as String?),
          config: $checkedConvert('config', (v) => v as Map<String, dynamic>?),
          credentialSource: $checkedConvert(
            'credential_source',
            (v) => $enumDecode(_$BrowserCredentialSourceEnumMap, v),
          ),
          secretRef: $checkedConvert('secret_ref', (v) => v as String?),
          hasSecret: $checkedConvert('has_secret', (v) => v as bool),
          health: $checkedConvert(
            'health',
            (v) => $enumDecode(_$BrowserBackendHealthStateEnumMap, v),
          ),
          lastProbedAt: $checkedConvert(
            'last_probed_at',
            (v) => v == null ? null : DateTime.parse(v as String),
          ),
          version: $checkedConvert('version', (v) => (v as num).toInt()),
          createdAt: $checkedConvert(
            'created_at',
            (v) => DateTime.parse(v as String),
          ),
          updatedAt: $checkedConvert(
            'updated_at',
            (v) => DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'runsOn': 'runs_on',
        'endpointUrl': 'endpoint_url',
        'credentialSource': 'credential_source',
        'secretRef': 'secret_ref',
        'hasSecret': 'has_secret',
        'lastProbedAt': 'last_probed_at',
        'createdAt': 'created_at',
        'updatedAt': 'updated_at',
      },
    );

Map<String, dynamic> _$BrowserBackendToJson(BrowserBackend instance) =>
    <String, dynamic>{
      'id': instance.id,
      'name': instance.name,
      'kind': _$BrowserBackendKindEnumMap[instance.kind]!,
      'tier': _$BrowserTierEnumMap[instance.tier]!,
      'runs_on': _$BrowserRunsOnEnumMap[instance.runsOn]!,
      'enabled': instance.enabled,
      'endpoint_url': ?instance.endpointUrl,
      'config': ?instance.config,
      'credential_source':
          _$BrowserCredentialSourceEnumMap[instance.credentialSource]!,
      'secret_ref': ?instance.secretRef,
      'has_secret': instance.hasSecret,
      'health': _$BrowserBackendHealthStateEnumMap[instance.health]!,
      'last_probed_at': ?instance.lastProbedAt?.toIso8601String(),
      'version': instance.version,
      'created_at': instance.createdAt.toIso8601String(),
      'updated_at': instance.updatedAt.toIso8601String(),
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

const _$BrowserTierEnumMap = {
  BrowserTier.tier1Stateless: 'tier1_stateless',
  BrowserTier.tier2LocalPortal: 'tier2_local_portal',
  BrowserTier.tier3CloudStealth: 'tier3_cloud_stealth',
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

const _$BrowserBackendHealthStateEnumMap = {
  BrowserBackendHealthState.unknown: 'unknown',
  BrowserBackendHealthState.healthy: 'healthy',
  BrowserBackendHealthState.degraded: 'degraded',
  BrowserBackendHealthState.unhealthy: 'unhealthy',
  BrowserBackendHealthState.disabled: 'disabled',
};
