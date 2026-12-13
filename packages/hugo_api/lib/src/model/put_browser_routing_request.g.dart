// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'put_browser_routing_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PutBrowserRoutingRequestCWProxy {
  PutBrowserRoutingRequest mode(BrowserRoutingMode mode);

  PutBrowserRoutingRequest backendOrder(List<BrowserBackendKind>? backendOrder);

  PutBrowserRoutingRequest offlineFallback(
    BrowserOfflineFallback offlineFallback,
  );

  PutBrowserRoutingRequest snapshotFirst(bool? snapshotFirst);

  PutBrowserRoutingRequest screenshotMode(
    BrowserScreenshotMode? screenshotMode,
  );

  PutBrowserRoutingRequest rules(List<BrowserRoutingRule>? rules);

  PutBrowserRoutingRequest version(int version);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PutBrowserRoutingRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PutBrowserRoutingRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PutBrowserRoutingRequest call({
    BrowserRoutingMode mode,
    List<BrowserBackendKind>? backendOrder,
    BrowserOfflineFallback offlineFallback,
    bool? snapshotFirst,
    BrowserScreenshotMode? screenshotMode,
    List<BrowserRoutingRule>? rules,
    int version,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPutBrowserRoutingRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPutBrowserRoutingRequest.copyWith.fieldName(...)`
class _$PutBrowserRoutingRequestCWProxyImpl
    implements _$PutBrowserRoutingRequestCWProxy {
  const _$PutBrowserRoutingRequestCWProxyImpl(this._value);

  final PutBrowserRoutingRequest _value;

  @override
  PutBrowserRoutingRequest mode(BrowserRoutingMode mode) => this(mode: mode);

  @override
  PutBrowserRoutingRequest backendOrder(
    List<BrowserBackendKind>? backendOrder,
  ) => this(backendOrder: backendOrder);

  @override
  PutBrowserRoutingRequest offlineFallback(
    BrowserOfflineFallback offlineFallback,
  ) => this(offlineFallback: offlineFallback);

  @override
  PutBrowserRoutingRequest snapshotFirst(bool? snapshotFirst) =>
      this(snapshotFirst: snapshotFirst);

  @override
  PutBrowserRoutingRequest screenshotMode(
    BrowserScreenshotMode? screenshotMode,
  ) => this(screenshotMode: screenshotMode);

  @override
  PutBrowserRoutingRequest rules(List<BrowserRoutingRule>? rules) =>
      this(rules: rules);

  @override
  PutBrowserRoutingRequest version(int version) => this(version: version);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PutBrowserRoutingRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PutBrowserRoutingRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PutBrowserRoutingRequest call({
    Object? mode = const $CopyWithPlaceholder(),
    Object? backendOrder = const $CopyWithPlaceholder(),
    Object? offlineFallback = const $CopyWithPlaceholder(),
    Object? snapshotFirst = const $CopyWithPlaceholder(),
    Object? screenshotMode = const $CopyWithPlaceholder(),
    Object? rules = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
  }) {
    return PutBrowserRoutingRequest(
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
          : snapshotFirst as bool?,
      screenshotMode: screenshotMode == const $CopyWithPlaceholder()
          ? _value.screenshotMode
          // ignore: cast_nullable_to_non_nullable
          : screenshotMode as BrowserScreenshotMode?,
      rules: rules == const $CopyWithPlaceholder()
          ? _value.rules
          // ignore: cast_nullable_to_non_nullable
          : rules as List<BrowserRoutingRule>?,
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as int,
    );
  }
}

extension $PutBrowserRoutingRequestCopyWith on PutBrowserRoutingRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPutBrowserRoutingRequest.copyWith(...)` or like so:`instanceOfPutBrowserRoutingRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PutBrowserRoutingRequestCWProxy get copyWith =>
      _$PutBrowserRoutingRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PutBrowserRoutingRequest _$PutBrowserRoutingRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PutBrowserRoutingRequest',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const ['mode', 'offline_fallback', 'version'],
    );
    final val = PutBrowserRoutingRequest(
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
      snapshotFirst: $checkedConvert('snapshot_first', (v) => v as bool?),
      screenshotMode: $checkedConvert(
        'screenshot_mode',
        (v) => $enumDecodeNullable(_$BrowserScreenshotModeEnumMap, v),
      ),
      rules: $checkedConvert(
        'rules',
        (v) => (v as List<dynamic>?)
            ?.map((e) => BrowserRoutingRule.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      version: $checkedConvert('version', (v) => (v as num).toInt()),
    );
    return val;
  },
  fieldKeyMap: const {
    'backendOrder': 'backend_order',
    'offlineFallback': 'offline_fallback',
    'snapshotFirst': 'snapshot_first',
    'screenshotMode': 'screenshot_mode',
  },
);

Map<String, dynamic> _$PutBrowserRoutingRequestToJson(
  PutBrowserRoutingRequest instance,
) => <String, dynamic>{
  'mode': _$BrowserRoutingModeEnumMap[instance.mode]!,
  'backend_order': ?instance.backendOrder
      ?.map((e) => _$BrowserBackendKindEnumMap[e]!)
      .toList(),
  'offline_fallback':
      _$BrowserOfflineFallbackEnumMap[instance.offlineFallback]!,
  'snapshot_first': ?instance.snapshotFirst,
  'screenshot_mode': ?_$BrowserScreenshotModeEnumMap[instance.screenshotMode],
  'rules': ?instance.rules?.map((e) => e.toJson()).toList(),
  'version': instance.version,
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
