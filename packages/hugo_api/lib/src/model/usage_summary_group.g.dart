// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'usage_summary_group.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$UsageSummaryGroupCWProxy {
  UsageSummaryGroup key(String key);

  UsageSummaryGroup hostedBy(String? hostedBy);

  UsageSummaryGroup billingMode(String? billingMode);

  UsageSummaryGroup eventCount(int eventCount);

  UsageSummaryGroup tokens(UsageTokenCounts tokens);

  UsageSummaryGroup seconds(int? seconds);

  UsageSummaryGroup bytes(int? bytes);

  UsageSummaryGroup providerCostMicros(int providerCostMicros);

  UsageSummaryGroup markupMicros(int markupMicros);

  UsageSummaryGroup billedCostMicros(int billedCostMicros);

  UsageSummaryGroup estimatedProviderCostMicros(
    int estimatedProviderCostMicros,
  );

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UsageSummaryGroup(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UsageSummaryGroup(...).copyWith(id: 12, name: "My name")
  /// ````
  UsageSummaryGroup call({
    String key,
    String? hostedBy,
    String? billingMode,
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

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfUsageSummaryGroup.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfUsageSummaryGroup.copyWith.fieldName(...)`
class _$UsageSummaryGroupCWProxyImpl implements _$UsageSummaryGroupCWProxy {
  const _$UsageSummaryGroupCWProxyImpl(this._value);

  final UsageSummaryGroup _value;

  @override
  UsageSummaryGroup key(String key) => this(key: key);

  @override
  UsageSummaryGroup hostedBy(String? hostedBy) => this(hostedBy: hostedBy);

  @override
  UsageSummaryGroup billingMode(String? billingMode) =>
      this(billingMode: billingMode);

  @override
  UsageSummaryGroup eventCount(int eventCount) => this(eventCount: eventCount);

  @override
  UsageSummaryGroup tokens(UsageTokenCounts tokens) => this(tokens: tokens);

  @override
  UsageSummaryGroup seconds(int? seconds) => this(seconds: seconds);

  @override
  UsageSummaryGroup bytes(int? bytes) => this(bytes: bytes);

  @override
  UsageSummaryGroup providerCostMicros(int providerCostMicros) =>
      this(providerCostMicros: providerCostMicros);

  @override
  UsageSummaryGroup markupMicros(int markupMicros) =>
      this(markupMicros: markupMicros);

  @override
  UsageSummaryGroup billedCostMicros(int billedCostMicros) =>
      this(billedCostMicros: billedCostMicros);

  @override
  UsageSummaryGroup estimatedProviderCostMicros(
    int estimatedProviderCostMicros,
  ) => this(estimatedProviderCostMicros: estimatedProviderCostMicros);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UsageSummaryGroup(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UsageSummaryGroup(...).copyWith(id: 12, name: "My name")
  /// ````
  UsageSummaryGroup call({
    Object? key = const $CopyWithPlaceholder(),
    Object? hostedBy = const $CopyWithPlaceholder(),
    Object? billingMode = const $CopyWithPlaceholder(),
    Object? eventCount = const $CopyWithPlaceholder(),
    Object? tokens = const $CopyWithPlaceholder(),
    Object? seconds = const $CopyWithPlaceholder(),
    Object? bytes = const $CopyWithPlaceholder(),
    Object? providerCostMicros = const $CopyWithPlaceholder(),
    Object? markupMicros = const $CopyWithPlaceholder(),
    Object? billedCostMicros = const $CopyWithPlaceholder(),
    Object? estimatedProviderCostMicros = const $CopyWithPlaceholder(),
  }) {
    return UsageSummaryGroup(
      key: key == const $CopyWithPlaceholder()
          ? _value.key
          // ignore: cast_nullable_to_non_nullable
          : key as String,
      hostedBy: hostedBy == const $CopyWithPlaceholder()
          ? _value.hostedBy
          // ignore: cast_nullable_to_non_nullable
          : hostedBy as String?,
      billingMode: billingMode == const $CopyWithPlaceholder()
          ? _value.billingMode
          // ignore: cast_nullable_to_non_nullable
          : billingMode as String?,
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

extension $UsageSummaryGroupCopyWith on UsageSummaryGroup {
  /// Returns a callable class that can be used as follows: `instanceOfUsageSummaryGroup.copyWith(...)` or like so:`instanceOfUsageSummaryGroup.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$UsageSummaryGroupCWProxy get copyWith =>
      _$UsageSummaryGroupCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

UsageSummaryGroup _$UsageSummaryGroupFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'UsageSummaryGroup',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'key',
            'event_count',
            'tokens',
            'provider_cost_micros',
            'markup_micros',
            'billed_cost_micros',
            'estimated_provider_cost_micros',
          ],
        );
        final val = UsageSummaryGroup(
          key: $checkedConvert('key', (v) => v as String),
          hostedBy: $checkedConvert('hosted_by', (v) => v as String?),
          billingMode: $checkedConvert('billing_mode', (v) => v as String?),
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
        'hostedBy': 'hosted_by',
        'billingMode': 'billing_mode',
        'eventCount': 'event_count',
        'providerCostMicros': 'provider_cost_micros',
        'markupMicros': 'markup_micros',
        'billedCostMicros': 'billed_cost_micros',
        'estimatedProviderCostMicros': 'estimated_provider_cost_micros',
      },
    );

Map<String, dynamic> _$UsageSummaryGroupToJson(UsageSummaryGroup instance) =>
    <String, dynamic>{
      'key': instance.key,
      'hosted_by': ?instance.hostedBy,
      'billing_mode': ?instance.billingMode,
      'event_count': instance.eventCount,
      'tokens': instance.tokens.toJson(),
      'seconds': ?instance.seconds,
      'bytes': ?instance.bytes,
      'provider_cost_micros': instance.providerCostMicros,
      'markup_micros': instance.markupMicros,
      'billed_cost_micros': instance.billedCostMicros,
      'estimated_provider_cost_micros': instance.estimatedProviderCostMicros,
    };
