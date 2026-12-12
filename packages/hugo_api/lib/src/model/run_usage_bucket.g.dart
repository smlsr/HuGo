// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'run_usage_bucket.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$RunUsageBucketCWProxy {
  RunUsageBucket eventCount(int eventCount);

  RunUsageBucket tokens(UsageTokenCounts tokens);

  RunUsageBucket seconds(int? seconds);

  RunUsageBucket bytes(int? bytes);

  RunUsageBucket providerCostMicros(int providerCostMicros);

  RunUsageBucket markupMicros(int markupMicros);

  RunUsageBucket billedCostMicros(int billedCostMicros);

  RunUsageBucket estimatedProviderCostMicros(int estimatedProviderCostMicros);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RunUsageBucket(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RunUsageBucket(...).copyWith(id: 12, name: "My name")
  /// ````
  RunUsageBucket call({
    int eventCount,
    UsageTokenCounts tokens,
    int? seconds,
    int? bytes,
    int providerCostMicros,
    int markupMicros,
    int billedCostMicros,
    int estimatedProviderCostMicros,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfRunUsageBucket.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfRunUsageBucket.copyWith.fieldName(...)`
class _$RunUsageBucketCWProxyImpl implements _$RunUsageBucketCWProxy {
  const _$RunUsageBucketCWProxyImpl(this._value);

  final RunUsageBucket _value;

  @override
  RunUsageBucket eventCount(int eventCount) => this(eventCount: eventCount);

  @override
  RunUsageBucket tokens(UsageTokenCounts tokens) => this(tokens: tokens);

  @override
  RunUsageBucket seconds(int? seconds) => this(seconds: seconds);

  @override
  RunUsageBucket bytes(int? bytes) => this(bytes: bytes);

  @override
  RunUsageBucket providerCostMicros(int providerCostMicros) =>
      this(providerCostMicros: providerCostMicros);

  @override
  RunUsageBucket markupMicros(int markupMicros) =>
      this(markupMicros: markupMicros);

  @override
  RunUsageBucket billedCostMicros(int billedCostMicros) =>
      this(billedCostMicros: billedCostMicros);

  @override
  RunUsageBucket estimatedProviderCostMicros(int estimatedProviderCostMicros) =>
      this(estimatedProviderCostMicros: estimatedProviderCostMicros);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RunUsageBucket(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RunUsageBucket(...).copyWith(id: 12, name: "My name")
  /// ````
  RunUsageBucket call({
    Object? eventCount = const $CopyWithPlaceholder(),
    Object? tokens = const $CopyWithPlaceholder(),
    Object? seconds = const $CopyWithPlaceholder(),
    Object? bytes = const $CopyWithPlaceholder(),
    Object? providerCostMicros = const $CopyWithPlaceholder(),
    Object? markupMicros = const $CopyWithPlaceholder(),
    Object? billedCostMicros = const $CopyWithPlaceholder(),
    Object? estimatedProviderCostMicros = const $CopyWithPlaceholder(),
  }) {
    return RunUsageBucket(
      eventCount: eventCount == const $CopyWithPlaceholder()
          ? _value.eventCount
          // ignore: cast_nullable_to_non_nullable
          : eventCount as int,
      tokens: tokens == const $CopyWithPlaceholder()
          ? _value.tokens
          // ignore: cast_nullable_to_non_nullable
          : tokens as UsageTokenCounts,
      seconds: seconds == const $CopyWithPlaceholder()
          ? _value.seconds
          // ignore: cast_nullable_to_non_nullable
          : seconds as int?,
      bytes: bytes == const $CopyWithPlaceholder()
          ? _value.bytes
          // ignore: cast_nullable_to_non_nullable
          : bytes as int?,
      providerCostMicros: providerCostMicros == const $CopyWithPlaceholder()
          ? _value.providerCostMicros
          // ignore: cast_nullable_to_non_nullable
          : providerCostMicros as int,
      markupMicros: markupMicros == const $CopyWithPlaceholder()
          ? _value.markupMicros
          // ignore: cast_nullable_to_non_nullable
          : markupMicros as int,
      billedCostMicros: billedCostMicros == const $CopyWithPlaceholder()
          ? _value.billedCostMicros
          // ignore: cast_nullable_to_non_nullable
          : billedCostMicros as int,
      estimatedProviderCostMicros:
          estimatedProviderCostMicros == const $CopyWithPlaceholder()
          ? _value.estimatedProviderCostMicros
          // ignore: cast_nullable_to_non_nullable
          : estimatedProviderCostMicros as int,
    );
  }
}

extension $RunUsageBucketCopyWith on RunUsageBucket {
  /// Returns a callable class that can be used as follows: `instanceOfRunUsageBucket.copyWith(...)` or like so:`instanceOfRunUsageBucket.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$RunUsageBucketCWProxy get copyWith => _$RunUsageBucketCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

RunUsageBucket _$RunUsageBucketFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'RunUsageBucket',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'event_count',
            'tokens',
            'provider_cost_micros',
            'markup_micros',
            'billed_cost_micros',
            'estimated_provider_cost_micros',
          ],
        );
        final val = RunUsageBucket(
          eventCount: $checkedConvert('event_count', (v) => (v as num).toInt()),
          tokens: $checkedConvert(
            'tokens',
            (v) => UsageTokenCounts.fromJson(v as Map<String, dynamic>),
          ),
          seconds: $checkedConvert('seconds', (v) => (v as num?)?.toInt()),
          bytes: $checkedConvert('bytes', (v) => (v as num?)?.toInt()),
          providerCostMicros: $checkedConvert(
            'provider_cost_micros',
            (v) => (v as num).toInt(),
          ),
          markupMicros: $checkedConvert(
            'markup_micros',
            (v) => (v as num).toInt(),
          ),
          billedCostMicros: $checkedConvert(
            'billed_cost_micros',
            (v) => (v as num).toInt(),
          ),
          estimatedProviderCostMicros: $checkedConvert(
            'estimated_provider_cost_micros',
            (v) => (v as num).toInt(),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'eventCount': 'event_count',
        'providerCostMicros': 'provider_cost_micros',
        'markupMicros': 'markup_micros',
        'billedCostMicros': 'billed_cost_micros',
        'estimatedProviderCostMicros': 'estimated_provider_cost_micros',
      },
    );

Map<String, dynamic> _$RunUsageBucketToJson(RunUsageBucket instance) =>
    <String, dynamic>{
      'event_count': instance.eventCount,
      'tokens': instance.tokens.toJson(),
      'seconds': ?instance.seconds,
      'bytes': ?instance.bytes,
      'provider_cost_micros': instance.providerCostMicros,
      'markup_micros': instance.markupMicros,
      'billed_cost_micros': instance.billedCostMicros,
      'estimated_provider_cost_micros': instance.estimatedProviderCostMicros,
    };
