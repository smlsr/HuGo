// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'browser_backend_test_result.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BrowserBackendTestResultCWProxy {
  BrowserBackendTestResult backendId(String backendId);

  BrowserBackendTestResult kind(BrowserBackendKind kind);

  BrowserBackendTestResult ok(bool ok);

  BrowserBackendTestResult health(BrowserBackendHealthState health);

  BrowserBackendTestResult latencyMs(int? latencyMs);

  BrowserBackendTestResult message(String? message);

  BrowserBackendTestResult checkedAt(DateTime checkedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BrowserBackendTestResult(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BrowserBackendTestResult(...).copyWith(id: 12, name: "My name")
  /// ````
  BrowserBackendTestResult call({
    String backendId,
    BrowserBackendKind kind,
    bool ok,
    BrowserBackendHealthState health,
    int? latencyMs,
    String? message,
    DateTime checkedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBrowserBackendTestResult.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBrowserBackendTestResult.copyWith.fieldName(...)`
class _$BrowserBackendTestResultCWProxyImpl
    implements _$BrowserBackendTestResultCWProxy {
  const _$BrowserBackendTestResultCWProxyImpl(this._value);

  final BrowserBackendTestResult _value;

  @override
  BrowserBackendTestResult backendId(String backendId) =>
      this(backendId: backendId);

  @override
  BrowserBackendTestResult kind(BrowserBackendKind kind) => this(kind: kind);

  @override
  BrowserBackendTestResult ok(bool ok) => this(ok: ok);

  @override
  BrowserBackendTestResult health(BrowserBackendHealthState health) =>
      this(health: health);

  @override
  BrowserBackendTestResult latencyMs(int? latencyMs) =>
      this(latencyMs: latencyMs);

  @override
  BrowserBackendTestResult message(String? message) => this(message: message);

  @override
  BrowserBackendTestResult checkedAt(DateTime checkedAt) =>
      this(checkedAt: checkedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BrowserBackendTestResult(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BrowserBackendTestResult(...).copyWith(id: 12, name: "My name")
  /// ````
  BrowserBackendTestResult call({
    Object? backendId = const $CopyWithPlaceholder(),
    Object? kind = const $CopyWithPlaceholder(),
    Object? ok = const $CopyWithPlaceholder(),
    Object? health = const $CopyWithPlaceholder(),
    Object? latencyMs = const $CopyWithPlaceholder(),
    Object? message = const $CopyWithPlaceholder(),
    Object? checkedAt = const $CopyWithPlaceholder(),
  }) {
    return BrowserBackendTestResult(
      backendId: backendId == const $CopyWithPlaceholder()
          ? _value.backendId
          // ignore: cast_nullable_to_non_nullable
          : backendId as String,
      kind: kind == const $CopyWithPlaceholder()
          ? _value.kind
          // ignore: cast_nullable_to_non_nullable
          : kind as BrowserBackendKind,
      ok: ok == const $CopyWithPlaceholder()
          ? _value.ok
          // ignore: cast_nullable_to_non_nullable
          : ok as bool,
      health: health == const $CopyWithPlaceholder()
          ? _value.health
          // ignore: cast_nullable_to_non_nullable
          : health as BrowserBackendHealthState,
      latencyMs: latencyMs == const $CopyWithPlaceholder()
          ? _value.latencyMs
          // ignore: cast_nullable_to_non_nullable
          : latencyMs as int?,
      message: message == const $CopyWithPlaceholder()
          ? _value.message
          // ignore: cast_nullable_to_non_nullable
          : message as String?,
      checkedAt: checkedAt == const $CopyWithPlaceholder()
          ? _value.checkedAt
          // ignore: cast_nullable_to_non_nullable
          : checkedAt as DateTime,
    );
  }
}

extension $BrowserBackendTestResultCopyWith on BrowserBackendTestResult {
  /// Returns a callable class that can be used as follows: `instanceOfBrowserBackendTestResult.copyWith(...)` or like so:`instanceOfBrowserBackendTestResult.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BrowserBackendTestResultCWProxy get copyWith =>
      _$BrowserBackendTestResultCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

BrowserBackendTestResult _$BrowserBackendTestResultFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'BrowserBackendTestResult',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const ['backend_id', 'kind', 'ok', 'health', 'checked_at'],
    );
    final val = BrowserBackendTestResult(
      backendId: $checkedConvert('backend_id', (v) => v as String),
      kind: $checkedConvert(
        'kind',
        (v) => $enumDecode(_$BrowserBackendKindEnumMap, v),
      ),
      ok: $checkedConvert('ok', (v) => v as bool),
      health: $checkedConvert(
        'health',
        (v) => $enumDecode(_$BrowserBackendHealthStateEnumMap, v),
      ),
      latencyMs: $checkedConvert('latency_ms', (v) => (v as num?)?.toInt()),
      message: $checkedConvert('message', (v) => v as String?),
      checkedAt: $checkedConvert(
        'checked_at',
        (v) => DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'backendId': 'backend_id',
    'latencyMs': 'latency_ms',
    'checkedAt': 'checked_at',
  },
);

Map<String, dynamic> _$BrowserBackendTestResultToJson(
  BrowserBackendTestResult instance,
) => <String, dynamic>{
  'backend_id': instance.backendId,
  'kind': _$BrowserBackendKindEnumMap[instance.kind]!,
  'ok': instance.ok,
  'health': _$BrowserBackendHealthStateEnumMap[instance.health]!,
  'latency_ms': ?instance.latencyMs,
  'message': ?instance.message,
  'checked_at': instance.checkedAt.toIso8601String(),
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

const _$BrowserBackendHealthStateEnumMap = {
  BrowserBackendHealthState.unknown: 'unknown',
  BrowserBackendHealthState.healthy: 'healthy',
  BrowserBackendHealthState.degraded: 'degraded',
  BrowserBackendHealthState.unhealthy: 'unhealthy',
  BrowserBackendHealthState.disabled: 'disabled',
};
