// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'browser_routing_rule.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BrowserRoutingRuleCWProxy {
  BrowserRoutingRule id(String? id);

  BrowserRoutingRule priority(int priority);

  BrowserRoutingRule domainPattern(String domainPattern);

  BrowserRoutingRule mode(BrowserRoutingMode mode);

  BrowserRoutingRule backendOrder(List<BrowserBackendKind>? backendOrder);

  BrowserRoutingRule offlineFallback(BrowserOfflineFallback offlineFallback);

  BrowserRoutingRule stickyProxy(bool? stickyProxy);

  BrowserRoutingRule proxyCountry(String? proxyCountry);

  BrowserRoutingRule persistentContext(bool? persistentContext);

  BrowserRoutingRule locked(bool? locked);

  BrowserRoutingRule createdAt(DateTime? createdAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BrowserRoutingRule(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BrowserRoutingRule(...).copyWith(id: 12, name: "My name")
  /// ````
  BrowserRoutingRule call({
    String? id,
    int priority,
    String domainPattern,
    BrowserRoutingMode mode,
    List<BrowserBackendKind>? backendOrder,
    BrowserOfflineFallback offlineFallback,
    bool? stickyProxy,
    String? proxyCountry,
    bool? persistentContext,
    bool? locked,
    DateTime? createdAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBrowserRoutingRule.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBrowserRoutingRule.copyWith.fieldName(...)`
class _$BrowserRoutingRuleCWProxyImpl implements _$BrowserRoutingRuleCWProxy {
  const _$BrowserRoutingRuleCWProxyImpl(this._value);

  final BrowserRoutingRule _value;

  @override
  BrowserRoutingRule id(String? id) => this(id: id);

  @override
  BrowserRoutingRule priority(int priority) => this(priority: priority);

  @override
  BrowserRoutingRule domainPattern(String domainPattern) =>
      this(domainPattern: domainPattern);

  @override
  BrowserRoutingRule mode(BrowserRoutingMode mode) => this(mode: mode);

  @override
  BrowserRoutingRule backendOrder(List<BrowserBackendKind>? backendOrder) =>
      this(backendOrder: backendOrder);

  @override
  BrowserRoutingRule offlineFallback(BrowserOfflineFallback offlineFallback) =>
      this(offlineFallback: offlineFallback);

  @override
  BrowserRoutingRule stickyProxy(bool? stickyProxy) =>
      this(stickyProxy: stickyProxy);

  @override
  BrowserRoutingRule proxyCountry(String? proxyCountry) =>
      this(proxyCountry: proxyCountry);

  @override
  BrowserRoutingRule persistentContext(bool? persistentContext) =>
      this(persistentContext: persistentContext);

  @override
  BrowserRoutingRule locked(bool? locked) => this(locked: locked);

  @override
  BrowserRoutingRule createdAt(DateTime? createdAt) =>
      this(createdAt: createdAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BrowserRoutingRule(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BrowserRoutingRule(...).copyWith(id: 12, name: "My name")
  /// ````
  BrowserRoutingRule call({
    Object? id = const $CopyWithPlaceholder(),
    Object? priority = const $CopyWithPlaceholder(),
    Object? domainPattern = const $CopyWithPlaceholder(),
    Object? mode = const $CopyWithPlaceholder(),
    Object? backendOrder = const $CopyWithPlaceholder(),
    Object? offlineFallback = const $CopyWithPlaceholder(),
    Object? stickyProxy = const $CopyWithPlaceholder(),
    Object? proxyCountry = const $CopyWithPlaceholder(),
    Object? persistentContext = const $CopyWithPlaceholder(),
    Object? locked = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
  }) {
    return BrowserRoutingRule(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String?,
      priority: priority == const $CopyWithPlaceholder()
          ? _value.priority
          // ignore: cast_nullable_to_non_nullable
          : priority as int,
      domainPattern: domainPattern == const $CopyWithPlaceholder()
          ? _value.domainPattern
          // ignore: cast_nullable_to_non_nullable
          : domainPattern as String,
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
      stickyProxy: stickyProxy == const $CopyWithPlaceholder()
          ? _value.stickyProxy
          // ignore: cast_nullable_to_non_nullable
          : stickyProxy as bool?,
      proxyCountry: proxyCountry == const $CopyWithPlaceholder()
          ? _value.proxyCountry
          // ignore: cast_nullable_to_non_nullable
          : proxyCountry as String?,
      persistentContext: persistentContext == const $CopyWithPlaceholder()
          ? _value.persistentContext
          // ignore: cast_nullable_to_non_nullable
          : persistentContext as bool?,
      locked: locked == const $CopyWithPlaceholder()
          ? _value.locked
          // ignore: cast_nullable_to_non_nullable
          : locked as bool?,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime?,
    );
  }
}

extension $BrowserRoutingRuleCopyWith on BrowserRoutingRule {
  /// Returns a callable class that can be used as follows: `instanceOfBrowserRoutingRule.copyWith(...)` or like so:`instanceOfBrowserRoutingRule.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BrowserRoutingRuleCWProxy get copyWith =>
      _$BrowserRoutingRuleCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

BrowserRoutingRule _$BrowserRoutingRuleFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'BrowserRoutingRule',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'priority',
            'domain_pattern',
            'mode',
            'offline_fallback',
          ],
        );
        final val = BrowserRoutingRule(
          id: $checkedConvert('id', (v) => v as String?),
          priority: $checkedConvert('priority', (v) => (v as num).toInt()),
          domainPattern: $checkedConvert('domain_pattern', (v) => v as String),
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
          stickyProxy: $checkedConvert('sticky_proxy', (v) => v as bool?),
          proxyCountry: $checkedConvert('proxy_country', (v) => v as String?),
          persistentContext: $checkedConvert(
            'persistent_context',
            (v) => v as bool?,
          ),
          locked: $checkedConvert('locked', (v) => v as bool?),
          createdAt: $checkedConvert(
            'created_at',
            (v) => v == null ? null : DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'domainPattern': 'domain_pattern',
        'backendOrder': 'backend_order',
        'offlineFallback': 'offline_fallback',
        'stickyProxy': 'sticky_proxy',
        'proxyCountry': 'proxy_country',
        'persistentContext': 'persistent_context',
        'createdAt': 'created_at',
      },
    );

Map<String, dynamic> _$BrowserRoutingRuleToJson(BrowserRoutingRule instance) =>
    <String, dynamic>{
      'id': ?instance.id,
      'priority': instance.priority,
      'domain_pattern': instance.domainPattern,
      'mode': _$BrowserRoutingModeEnumMap[instance.mode]!,
      'backend_order': ?instance.backendOrder
          ?.map((e) => _$BrowserBackendKindEnumMap[e]!)
          .toList(),
      'offline_fallback':
          _$BrowserOfflineFallbackEnumMap[instance.offlineFallback]!,
      'sticky_proxy': ?instance.stickyProxy,
      'proxy_country': ?instance.proxyCountry,
      'persistent_context': ?instance.persistentContext,
      'locked': ?instance.locked,
      'created_at': ?instance.createdAt?.toIso8601String(),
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
