// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'restart_computer_browser_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$RestartComputerBrowserRequestCWProxy {
  RestartComputerBrowserRequest botId(String? botId);

  RestartComputerBrowserRequest reason(String? reason);

  RestartComputerBrowserRequest force(bool? force);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RestartComputerBrowserRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RestartComputerBrowserRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  RestartComputerBrowserRequest call({
    String? botId,
    String? reason,
    bool? force,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfRestartComputerBrowserRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfRestartComputerBrowserRequest.copyWith.fieldName(...)`
class _$RestartComputerBrowserRequestCWProxyImpl
    implements _$RestartComputerBrowserRequestCWProxy {
  const _$RestartComputerBrowserRequestCWProxyImpl(this._value);

  final RestartComputerBrowserRequest _value;

  @override
  RestartComputerBrowserRequest botId(String? botId) => this(botId: botId);

  @override
  RestartComputerBrowserRequest reason(String? reason) => this(reason: reason);

  @override
  RestartComputerBrowserRequest force(bool? force) => this(force: force);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RestartComputerBrowserRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RestartComputerBrowserRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  RestartComputerBrowserRequest call({
    Object? botId = const $CopyWithPlaceholder(),
    Object? reason = const $CopyWithPlaceholder(),
    Object? force = const $CopyWithPlaceholder(),
  }) {
    return RestartComputerBrowserRequest(
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String?,
      reason: reason == const $CopyWithPlaceholder()
          ? _value.reason
          // ignore: cast_nullable_to_non_nullable
          : reason as String?,
      force: force == const $CopyWithPlaceholder()
          ? _value.force
          // ignore: cast_nullable_to_non_nullable
          : force as bool?,
    );
  }
}

extension $RestartComputerBrowserRequestCopyWith
    on RestartComputerBrowserRequest {
  /// Returns a callable class that can be used as follows: `instanceOfRestartComputerBrowserRequest.copyWith(...)` or like so:`instanceOfRestartComputerBrowserRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$RestartComputerBrowserRequestCWProxy get copyWith =>
      _$RestartComputerBrowserRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

RestartComputerBrowserRequest _$RestartComputerBrowserRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('RestartComputerBrowserRequest', json, ($checkedConvert) {
  final val = RestartComputerBrowserRequest(
    botId: $checkedConvert('bot_id', (v) => v as String?),
    reason: $checkedConvert('reason', (v) => v as String?),
    force: $checkedConvert('force', (v) => v as bool?),
  );
  return val;
}, fieldKeyMap: const {'botId': 'bot_id'});

Map<String, dynamic> _$RestartComputerBrowserRequestToJson(
  RestartComputerBrowserRequest instance,
) => <String, dynamic>{
  'bot_id': ?instance.botId,
  'reason': ?instance.reason,
  'force': ?instance.force,
};
