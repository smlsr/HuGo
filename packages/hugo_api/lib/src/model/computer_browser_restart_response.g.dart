// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'computer_browser_restart_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ComputerBrowserRestartResponseCWProxy {
  ComputerBrowserRestartResponse computerId(String computerId);

  ComputerBrowserRestartResponse botId(String? botId);

  ComputerBrowserRestartResponse restarted(bool restarted);

  ComputerBrowserRestartResponse throttled(bool throttled);

  ComputerBrowserRestartResponse reason(String? reason);

  ComputerBrowserRestartResponse cdpEndpoint(String? cdpEndpoint);

  ComputerBrowserRestartResponse restartedAt(DateTime? restartedAt);

  ComputerBrowserRestartResponse nextAllowedAt(DateTime? nextAllowedAt);

  ComputerBrowserRestartResponse auditEventId(String? auditEventId);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ComputerBrowserRestartResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ComputerBrowserRestartResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  ComputerBrowserRestartResponse call({
    String computerId,
    String? botId,
    bool restarted,
    bool throttled,
    String? reason,
    String? cdpEndpoint,
    DateTime? restartedAt,
    DateTime? nextAllowedAt,
    String? auditEventId,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfComputerBrowserRestartResponse.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfComputerBrowserRestartResponse.copyWith.fieldName(...)`
class _$ComputerBrowserRestartResponseCWProxyImpl
    implements _$ComputerBrowserRestartResponseCWProxy {
  const _$ComputerBrowserRestartResponseCWProxyImpl(this._value);

  final ComputerBrowserRestartResponse _value;

  @override
  ComputerBrowserRestartResponse computerId(String computerId) =>
      this(computerId: computerId);

  @override
  ComputerBrowserRestartResponse botId(String? botId) => this(botId: botId);

  @override
  ComputerBrowserRestartResponse restarted(bool restarted) =>
      this(restarted: restarted);

  @override
  ComputerBrowserRestartResponse throttled(bool throttled) =>
      this(throttled: throttled);

  @override
  ComputerBrowserRestartResponse reason(String? reason) => this(reason: reason);

  @override
  ComputerBrowserRestartResponse cdpEndpoint(String? cdpEndpoint) =>
      this(cdpEndpoint: cdpEndpoint);

  @override
  ComputerBrowserRestartResponse restartedAt(DateTime? restartedAt) =>
      this(restartedAt: restartedAt);

  @override
  ComputerBrowserRestartResponse nextAllowedAt(DateTime? nextAllowedAt) =>
      this(nextAllowedAt: nextAllowedAt);

  @override
  ComputerBrowserRestartResponse auditEventId(String? auditEventId) =>
      this(auditEventId: auditEventId);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ComputerBrowserRestartResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ComputerBrowserRestartResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  ComputerBrowserRestartResponse call({
    Object? computerId = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? restarted = const $CopyWithPlaceholder(),
    Object? throttled = const $CopyWithPlaceholder(),
    Object? reason = const $CopyWithPlaceholder(),
    Object? cdpEndpoint = const $CopyWithPlaceholder(),
    Object? restartedAt = const $CopyWithPlaceholder(),
    Object? nextAllowedAt = const $CopyWithPlaceholder(),
    Object? auditEventId = const $CopyWithPlaceholder(),
  }) {
    return ComputerBrowserRestartResponse(
      computerId: computerId == const $CopyWithPlaceholder()
          ? _value.computerId
          // ignore: cast_nullable_to_non_nullable
          : computerId as String,
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String?,
      restarted: restarted == const $CopyWithPlaceholder()
          ? _value.restarted
          // ignore: cast_nullable_to_non_nullable
          : restarted as bool,
      throttled: throttled == const $CopyWithPlaceholder()
          ? _value.throttled
          // ignore: cast_nullable_to_non_nullable
          : throttled as bool,
      reason: reason == const $CopyWithPlaceholder()
          ? _value.reason
          // ignore: cast_nullable_to_non_nullable
          : reason as String?,
      cdpEndpoint: cdpEndpoint == const $CopyWithPlaceholder()
          ? _value.cdpEndpoint
          // ignore: cast_nullable_to_non_nullable
          : cdpEndpoint as String?,
      restartedAt: restartedAt == const $CopyWithPlaceholder()
          ? _value.restartedAt
          // ignore: cast_nullable_to_non_nullable
          : restartedAt as DateTime?,
      nextAllowedAt: nextAllowedAt == const $CopyWithPlaceholder()
          ? _value.nextAllowedAt
          // ignore: cast_nullable_to_non_nullable
          : nextAllowedAt as DateTime?,
      auditEventId: auditEventId == const $CopyWithPlaceholder()
          ? _value.auditEventId
          // ignore: cast_nullable_to_non_nullable
          : auditEventId as String?,
    );
  }
}

extension $ComputerBrowserRestartResponseCopyWith
    on ComputerBrowserRestartResponse {
  /// Returns a callable class that can be used as follows: `instanceOfComputerBrowserRestartResponse.copyWith(...)` or like so:`instanceOfComputerBrowserRestartResponse.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ComputerBrowserRestartResponseCWProxy get copyWith =>
      _$ComputerBrowserRestartResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ComputerBrowserRestartResponse _$ComputerBrowserRestartResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'ComputerBrowserRestartResponse',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const ['computer_id', 'restarted', 'throttled'],
    );
    final val = ComputerBrowserRestartResponse(
      computerId: $checkedConvert('computer_id', (v) => v as String),
      botId: $checkedConvert('bot_id', (v) => v as String?),
      restarted: $checkedConvert('restarted', (v) => v as bool),
      throttled: $checkedConvert('throttled', (v) => v as bool),
      reason: $checkedConvert('reason', (v) => v as String?),
      cdpEndpoint: $checkedConvert('cdp_endpoint', (v) => v as String?),
      restartedAt: $checkedConvert(
        'restarted_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      nextAllowedAt: $checkedConvert(
        'next_allowed_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      auditEventId: $checkedConvert('audit_event_id', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'computerId': 'computer_id',
    'botId': 'bot_id',
    'cdpEndpoint': 'cdp_endpoint',
    'restartedAt': 'restarted_at',
    'nextAllowedAt': 'next_allowed_at',
    'auditEventId': 'audit_event_id',
  },
);

Map<String, dynamic> _$ComputerBrowserRestartResponseToJson(
  ComputerBrowserRestartResponse instance,
) => <String, dynamic>{
  'computer_id': instance.computerId,
  'bot_id': ?instance.botId,
  'restarted': instance.restarted,
  'throttled': instance.throttled,
  'reason': ?instance.reason,
  'cdp_endpoint': ?instance.cdpEndpoint,
  'restarted_at': ?instance.restartedAt?.toIso8601String(),
  'next_allowed_at': ?instance.nextAllowedAt?.toIso8601String(),
  'audit_event_id': ?instance.auditEventId,
};
