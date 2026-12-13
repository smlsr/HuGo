// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_bifrost_circuit_breaker.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformBifrostCircuitBreakerCWProxy {
  PlatformBifrostCircuitBreaker failureThreshold(int? failureThreshold);

  PlatformBifrostCircuitBreaker cooldownSeconds(int? cooldownSeconds);

  PlatformBifrostCircuitBreaker halfOpenMaxCalls(int? halfOpenMaxCalls);

  PlatformBifrostCircuitBreaker state(String? state);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformBifrostCircuitBreaker(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformBifrostCircuitBreaker(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformBifrostCircuitBreaker call({
    int? failureThreshold,
    int? cooldownSeconds,
    int? halfOpenMaxCalls,
    String? state,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformBifrostCircuitBreaker.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformBifrostCircuitBreaker.copyWith.fieldName(...)`
class _$PlatformBifrostCircuitBreakerCWProxyImpl
    implements _$PlatformBifrostCircuitBreakerCWProxy {
  const _$PlatformBifrostCircuitBreakerCWProxyImpl(this._value);

  final PlatformBifrostCircuitBreaker _value;

  @override
  PlatformBifrostCircuitBreaker failureThreshold(int? failureThreshold) =>
      this(failureThreshold: failureThreshold);

  @override
  PlatformBifrostCircuitBreaker cooldownSeconds(int? cooldownSeconds) =>
      this(cooldownSeconds: cooldownSeconds);

  @override
  PlatformBifrostCircuitBreaker halfOpenMaxCalls(int? halfOpenMaxCalls) =>
      this(halfOpenMaxCalls: halfOpenMaxCalls);

  @override
  PlatformBifrostCircuitBreaker state(String? state) => this(state: state);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformBifrostCircuitBreaker(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformBifrostCircuitBreaker(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformBifrostCircuitBreaker call({
    Object? failureThreshold = const $CopyWithPlaceholder(),
    Object? cooldownSeconds = const $CopyWithPlaceholder(),
    Object? halfOpenMaxCalls = const $CopyWithPlaceholder(),
    Object? state = const $CopyWithPlaceholder(),
  }) {
    return PlatformBifrostCircuitBreaker(
      failureThreshold: failureThreshold == const $CopyWithPlaceholder()
          ? _value.failureThreshold
          // ignore: cast_nullable_to_non_nullable
          : failureThreshold as int?,
      cooldownSeconds: cooldownSeconds == const $CopyWithPlaceholder()
          ? _value.cooldownSeconds
          // ignore: cast_nullable_to_non_nullable
          : cooldownSeconds as int?,
      halfOpenMaxCalls: halfOpenMaxCalls == const $CopyWithPlaceholder()
          ? _value.halfOpenMaxCalls
          // ignore: cast_nullable_to_non_nullable
          : halfOpenMaxCalls as int?,
      state: state == const $CopyWithPlaceholder()
          ? _value.state
          // ignore: cast_nullable_to_non_nullable
          : state as String?,
    );
  }
}

extension $PlatformBifrostCircuitBreakerCopyWith
    on PlatformBifrostCircuitBreaker {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformBifrostCircuitBreaker.copyWith(...)` or like so:`instanceOfPlatformBifrostCircuitBreaker.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformBifrostCircuitBreakerCWProxy get copyWith =>
      _$PlatformBifrostCircuitBreakerCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformBifrostCircuitBreaker _$PlatformBifrostCircuitBreakerFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PlatformBifrostCircuitBreaker',
  json,
  ($checkedConvert) {
    final val = PlatformBifrostCircuitBreaker(
      failureThreshold: $checkedConvert(
        'failure_threshold',
        (v) => (v as num?)?.toInt(),
      ),
      cooldownSeconds: $checkedConvert(
        'cooldown_seconds',
        (v) => (v as num?)?.toInt(),
      ),
      halfOpenMaxCalls: $checkedConvert(
        'half_open_max_calls',
        (v) => (v as num?)?.toInt(),
      ),
      state: $checkedConvert('state', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'failureThreshold': 'failure_threshold',
    'cooldownSeconds': 'cooldown_seconds',
    'halfOpenMaxCalls': 'half_open_max_calls',
  },
);

Map<String, dynamic> _$PlatformBifrostCircuitBreakerToJson(
  PlatformBifrostCircuitBreaker instance,
) => <String, dynamic>{
  'failure_threshold': ?instance.failureThreshold,
  'cooldown_seconds': ?instance.cooldownSeconds,
  'half_open_max_calls': ?instance.halfOpenMaxCalls,
  'state': ?instance.state,
};
