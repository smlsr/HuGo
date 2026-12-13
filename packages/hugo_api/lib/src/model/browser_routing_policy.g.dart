// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'browser_routing_policy.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BrowserRoutingPolicyCWProxy {
  BrowserRoutingPolicy id(String id);

  BrowserRoutingPolicy scope(BrowserRoutingPolicyScopeEnum scope);

  BrowserRoutingPolicy botId(String? botId);

  BrowserRoutingPolicy mode(BrowserRoutingMode mode);

  BrowserRoutingPolicy backendOrder(List<BrowserBackendKind>? backendOrder);

  BrowserRoutingPolicy offlineFallback(BrowserOfflineFallback offlineFallback);

  BrowserRoutingPolicy snapshotFirst(bool snapshotFirst);

  BrowserRoutingPolicy screenshotMode(BrowserScreenshotMode screenshotMode);

  BrowserRoutingPolicy rules(List<BrowserRoutingRule> rules);

  BrowserRoutingPolicy inheritsOrgDefault(bool? inheritsOrgDefault);

  BrowserRoutingPolicy version(int version);

  BrowserRoutingPolicy updatedAt(DateTime updatedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BrowserRoutingPolicy(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BrowserRoutingPolicy(...).copyWith(id: 12, name: "My name")
  /// ````
  BrowserRoutingPolicy call({
    String id,
    BrowserRoutingPolicyScopeEnum scope,
    String? botId,
    BrowserRoutingMode mode,
    List<BrowserBackendKind>? backendOrder,
    BrowserOfflineFallback offlineFallback,
    bool snapshotFirst,
    BrowserScreenshotMode screenshotMode,
    List<BrowserRoutingRule> rules,
    bool? inheritsOrgDefault,
    int version,
    DateTime updatedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBrowserRoutingPolicy.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBrowserRoutingPolicy.copyWith.fieldName(...)`
class _$BrowserRoutingPolicyCWProxyImpl
    implements _$BrowserRoutingPolicyCWProxy {
  const _$BrowserRoutingPolicyCWProxyImpl(this._value);

  final BrowserRoutingPolicy _value;

  @override
  BrowserRoutingPolicy id(String id) => this(id: id);

  @override
  BrowserRoutingPolicy scope(BrowserRoutingPolicyScopeEnum scope) =>
      this(scope: scope);

  @override
  BrowserRoutingPolicy botId(String? botId) => this(botId: botId);

  @override
  BrowserRoutingPolicy mode(BrowserRoutingMode mode) => this(mode: mode);

  @override
  BrowserRoutingPolicy backendOrder(List<BrowserBackendKind>? backendOrder) =>
      this(backendOrder: backendOrder);

  @override
  BrowserRoutingPolicy offlineFallback(
    BrowserOfflineFallback offlineFallback,
  ) => this(offlineFallback: offlineFallback);

  @override
  BrowserRoutingPolicy snapshotFirst(bool snapshotFirst) =>
      this(snapshotFirst: snapshotFirst);

  @override
  BrowserRoutingPolicy screenshotMode(BrowserScreenshotMode screenshotMode) =>
      this(screenshotMode: screenshotMode);

  @override
  BrowserRoutingPolicy rules(List<BrowserRoutingRule> rules) =>
      this(rules: rules);

  @override
  BrowserRoutingPolicy inheritsOrgDefault(bool? inheritsOrgDefault) =>
      this(inheritsOrgDefault: inheritsOrgDefault);

  @override
  BrowserRoutingPolicy version(int version) => this(version: version);

  @override
  BrowserRoutingPolicy updatedAt(DateTime updatedAt) =>
      this(updatedAt: updatedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BrowserRoutingPolicy(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BrowserRoutingPolicy(...).copyWith(id: 12, name: "My name")
  /// ````
  BrowserRoutingPolicy call({
    Object? id = const $CopyWithPlaceholder(),
    Object? scope = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? mode = const $CopyWithPlaceholder(),
    Object? backendOrder = const $CopyWithPlaceholder(),
    Object? offlineFallback = const $CopyWithPlaceholder(),
    Object? snapshotFirst = const $CopyWithPlaceholder(),
    Object? screenshotMode = const $CopyWithPlaceholder(),
    Object? rules = const $CopyWithPlaceholder(),
    Object? inheritsOrgDefault = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
    Object? updatedAt = const $CopyWithPlaceholder(),
  }) {
    return BrowserRoutingPolicy(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      scope: scope == const $CopyWithPlaceholder()
          ? _value.scope
          // ignore: cast_nullable_to_non_nullable
          : scope as BrowserRoutingPolicyScopeEnum,
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String?,
      mode: mode == const $CopyWithPlaceholder()
          ? _value.mode
          // ignore: cast_nullable_to_non_nullable
          : mode as BrowserRoutingMode,
      backendOrder: backendOrder == const $CopyWithPlaceholder()
          ? _value.backendOrder
          // ignore: cast_nullable_to_non_nullable
          : backendOrder as List<BrowserBackendKind>?,
      offlineFallback: offlineFallback == const $CopyWithPlaceholder()
          ? _value.offlineFallback
          // ignore: cast_nullable_to_non_nullable
          : offlineFallback as BrowserOfflineFallback,
      snapshotFirst: snapshotFirst == const $CopyWithPlaceholder()
          ? _value.snapshotFirst
          // ignore: cast_nullable_to_non_nullable
          : snapshotFirst as bool,
      screenshotMode: screenshotMode == const $CopyWithPlaceholder()
          ? _value.screenshotMode
          // ignore: cast_nullable_to_non_nullable
          : screenshotMode as BrowserScreenshotMode,
      rules: rules == const $CopyWithPlaceholder()
          ? _value.rules
          // ignore: cast_nullable_to_non_nullable
          : rules as List<BrowserRoutingRule>,
      inheritsOrgDefault: inheritsOrgDefault == const $CopyWithPlaceholder()
          ? _value.inheritsOrgDefault
          // ignore: cast_nullable_to_non_nullable
          : inheritsOrgDefault as bool?,
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as int,
      updatedAt: updatedAt == const $CopyWithPlaceholder()
          ? _value.updatedAt
          // ignore: cast_nullable_to_non_nullable
          : updatedAt as DateTime,
    );
  }
}

extension $BrowserRoutingPolicyCopyWith on BrowserRoutingPolicy {
  /// Returns a callable class that can be used as follows: `instanceOfBrowserRoutingPolicy.copyWith(...)` or like so:`instanceOfBrowserRoutingPolicy.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BrowserRoutingPolicyCWProxy get copyWith =>
      _$BrowserRoutingPolicyCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

BrowserRoutingPolicy _$BrowserRoutingPolicyFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'BrowserRoutingPolicy',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'id',
        'scope',
        'mode',
        'offline_fallback',
        'snapshot_first',
        'screenshot_mode',
        'rules',
        'version',
        'updated_at',
      ],
    );
    final val = BrowserRoutingPolicy(
      id: $checkedConvert('id', (v) => v as String),
      scope: $checkedConvert(
        'scope',
        (v) => $enumDecode(_$BrowserRoutingPolicyScopeEnumEnumMap, v),
      ),
      botId: $checkedConvert('bot_id', (v) => v as String?),
      mode: $checkedConvert(
        'mode',
        (v) => $enumDecode(_$BrowserRoutingModeEnumMap, v),
      ),
      backendOrder: $checkedConvert(
        'backend_order',
        (v) => (v as List<dynamic>?)
            ?.map((e) => $enumDecode(_$BrowserBackendKindEnumMap, e))
            .toList(),
      ),
      offlineFallback: $checkedConvert(
        'offline_fallback',
        (v) => $enumDecode(_$BrowserOfflineFallbackEnumMap, v),
      ),
      snapshotFirst: $checkedConvert('snapshot_first', (v) => v as bool),
      screenshotMode: $checkedConvert(
        'screenshot_mode',
        (v) => $enumDecode(_$BrowserScreenshotModeEnumMap, v),
      ),
      rules: $checkedConvert(
        'rules',
        (v) => (v as List<dynamic>)
            .map((e) => BrowserRoutingRule.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      inheritsOrgDefault: $checkedConvert(
        'inherits_org_default',
        (v) => v as bool?,
      ),
      version: $checkedConvert('version', (v) => (v as num).toInt()),
      updatedAt: $checkedConvert(
        'updated_at',
        (v) => DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'botId': 'bot_id',
    'backendOrder': 'backend_order',
    'offlineFallback': 'offline_fallback',
    'snapshotFirst': 'snapshot_first',
    'screenshotMode': 'screenshot_mode',
    'inheritsOrgDefault': 'inherits_org_default',
    'updatedAt': 'updated_at',
  },
);

Map<String, dynamic> _$BrowserRoutingPolicyToJson(
  BrowserRoutingPolicy instance,
) => <String, dynamic>{
  'id': instance.id,
  'scope': _$BrowserRoutingPolicyScopeEnumEnumMap[instance.scope]!,
  'bot_id': ?instance.botId,
  'mode': _$BrowserRoutingModeEnumMap[instance.mode]!,
  'backend_order': ?instance.backendOrder
      ?.map((e) => _$BrowserBackendKindEnumMap[e]!)
      .toList(),
  'offline_fallback':
      _$BrowserOfflineFallbackEnumMap[instance.offlineFallback]!,
  'snapshot_first': instance.snapshotFirst,
  'screenshot_mode': _$BrowserScreenshotModeEnumMap[instance.screenshotMode]!,
  'rules': instance.rules.map((e) => e.toJson()).toList(),
  'inherits_org_default': ?instance.inheritsOrgDefault,
  'version': instance.version,
  'updated_at': instance.updatedAt.toIso8601String(),
};

const _$BrowserRoutingPolicyScopeEnumEnumMap = {
  BrowserRoutingPolicyScopeEnum.org: 'org',
  BrowserRoutingPolicyScopeEnum.bot: 'bot',
};

const _$BrowserRoutingModeEnumMap = {
  BrowserRoutingMode.auto: 'auto',
  BrowserRoutingMode.localOnly: 'local_only',
  BrowserRoutingMode.cloudStateless: 'cloud_stateless',
  BrowserRoutingMode.cloudStealth: 'cloud_stealth',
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

const _$BrowserOfflineFallbackEnumMap = {
  BrowserOfflineFallback.queueAndNotify: 'queue_and_notify',
  BrowserOfflineFallback.failHostOffline: 'fail_host_offline',
  BrowserOfflineFallback.fallbackCloudStealth: 'fallback_cloud_stealth',
};

const _$BrowserScreenshotModeEnumMap = {
  BrowserScreenshotMode.onDemand: 'on_demand',
  BrowserScreenshotMode.disabled: 'disabled',
  BrowserScreenshotMode.always: 'always',
};
