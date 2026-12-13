// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'browser_routing_preview_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BrowserRoutingPreviewRequestCWProxy {
  BrowserRoutingPreviewRequest url(String url);

  BrowserRoutingPreviewRequest botId(String? botId);

  BrowserRoutingPreviewRequest runOrigin(String? runOrigin);

  BrowserRoutingPreviewRequest placement(String? placement);

  BrowserRoutingPreviewRequest hostOnline(bool? hostOnline);

  BrowserRoutingPreviewRequest preferredBackend(
    BrowserBackendKind? preferredBackend,
  );

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BrowserRoutingPreviewRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BrowserRoutingPreviewRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  BrowserRoutingPreviewRequest call({
    String url,
    String? botId,
    String? runOrigin,
    String? placement,
    bool? hostOnline,
    BrowserBackendKind? preferredBackend,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBrowserRoutingPreviewRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBrowserRoutingPreviewRequest.copyWith.fieldName(...)`
class _$BrowserRoutingPreviewRequestCWProxyImpl
    implements _$BrowserRoutingPreviewRequestCWProxy {
  const _$BrowserRoutingPreviewRequestCWProxyImpl(this._value);

  final BrowserRoutingPreviewRequest _value;

  @override
  BrowserRoutingPreviewRequest url(String url) => this(url: url);

  @override
  BrowserRoutingPreviewRequest botId(String? botId) => this(botId: botId);

  @override
  BrowserRoutingPreviewRequest runOrigin(String? runOrigin) =>
      this(runOrigin: runOrigin);

  @override
  BrowserRoutingPreviewRequest placement(String? placement) =>
      this(placement: placement);

  @override
  BrowserRoutingPreviewRequest hostOnline(bool? hostOnline) =>
      this(hostOnline: hostOnline);

  @override
  BrowserRoutingPreviewRequest preferredBackend(
    BrowserBackendKind? preferredBackend,
  ) => this(preferredBackend: preferredBackend);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BrowserRoutingPreviewRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BrowserRoutingPreviewRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  BrowserRoutingPreviewRequest call({
    Object? url = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? runOrigin = const $CopyWithPlaceholder(),
    Object? placement = const $CopyWithPlaceholder(),
    Object? hostOnline = const $CopyWithPlaceholder(),
    Object? preferredBackend = const $CopyWithPlaceholder(),
  }) {
    return BrowserRoutingPreviewRequest(
      url: url == const $CopyWithPlaceholder()
          ? _value.url
          // ignore: cast_nullable_to_non_nullable
          : url as String,
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String?,
      runOrigin: runOrigin == const $CopyWithPlaceholder()
          ? _value.runOrigin
          // ignore: cast_nullable_to_non_nullable
          : runOrigin as String?,
      placement: placement == const $CopyWithPlaceholder()
          ? _value.placement
          // ignore: cast_nullable_to_non_nullable
          : placement as String?,
      hostOnline: hostOnline == const $CopyWithPlaceholder()
          ? _value.hostOnline
          // ignore: cast_nullable_to_non_nullable
          : hostOnline as bool?,
      preferredBackend: preferredBackend == const $CopyWithPlaceholder()
          ? _value.preferredBackend
          // ignore: cast_nullable_to_non_nullable
          : preferredBackend as BrowserBackendKind?,
    );
  }
}

extension $BrowserRoutingPreviewRequestCopyWith
    on BrowserRoutingPreviewRequest {
  /// Returns a callable class that can be used as follows: `instanceOfBrowserRoutingPreviewRequest.copyWith(...)` or like so:`instanceOfBrowserRoutingPreviewRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BrowserRoutingPreviewRequestCWProxy get copyWith =>
      _$BrowserRoutingPreviewRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

BrowserRoutingPreviewRequest _$BrowserRoutingPreviewRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'BrowserRoutingPreviewRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['url']);
    final val = BrowserRoutingPreviewRequest(
      url: $checkedConvert('url', (v) => v as String),
      botId: $checkedConvert('bot_id', (v) => v as String?),
      runOrigin: $checkedConvert('run_origin', (v) => v as String?),
      placement: $checkedConvert('placement', (v) => v as String?),
      hostOnline: $checkedConvert('host_online', (v) => v as bool?),
      preferredBackend: $checkedConvert(
        'preferred_backend',
        (v) => $enumDecodeNullable(_$BrowserBackendKindEnumMap, v),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'botId': 'bot_id',
    'runOrigin': 'run_origin',
    'hostOnline': 'host_online',
    'preferredBackend': 'preferred_backend',
  },
);

Map<String, dynamic> _$BrowserRoutingPreviewRequestToJson(
  BrowserRoutingPreviewRequest instance,
) => <String, dynamic>{
  'url': instance.url,
  'bot_id': ?instance.botId,
  'run_origin': ?instance.runOrigin,
  'placement': ?instance.placement,
  'host_online': ?instance.hostOnline,
  'preferred_backend': ?_$BrowserBackendKindEnumMap[instance.preferredBackend],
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
