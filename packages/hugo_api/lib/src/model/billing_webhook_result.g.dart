// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'billing_webhook_result.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BillingWebhookResultCWProxy {
  BillingWebhookResult received(bool received);

  BillingWebhookResult eventId(String eventId);

  BillingWebhookResult eventType(String eventType);

  BillingWebhookResult duplicate(bool duplicate);

  BillingWebhookResult creditedMicros(int creditedMicros);

  BillingWebhookResult balanceMicros(int? balanceMicros);

  BillingWebhookResult invoiceId(String? invoiceId);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BillingWebhookResult(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BillingWebhookResult(...).copyWith(id: 12, name: "My name")
  /// ````
  BillingWebhookResult call({
    bool received,
    String eventId,
    String eventType,
    bool duplicate,
    int creditedMicros,
    int? balanceMicros,
    String? invoiceId,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBillingWebhookResult.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBillingWebhookResult.copyWith.fieldName(...)`
class _$BillingWebhookResultCWProxyImpl
    implements _$BillingWebhookResultCWProxy {
  const _$BillingWebhookResultCWProxyImpl(this._value);

  final BillingWebhookResult _value;

  @override
  BillingWebhookResult received(bool received) => this(received: received);

  @override
  BillingWebhookResult eventId(String eventId) => this(eventId: eventId);

  @override
  BillingWebhookResult eventType(String eventType) =>
      this(eventType: eventType);

  @override
  BillingWebhookResult duplicate(bool duplicate) => this(duplicate: duplicate);

  @override
  BillingWebhookResult creditedMicros(int creditedMicros) =>
      this(creditedMicros: creditedMicros);

  @override
  BillingWebhookResult balanceMicros(int? balanceMicros) =>
      this(balanceMicros: balanceMicros);

  @override
  BillingWebhookResult invoiceId(String? invoiceId) =>
      this(invoiceId: invoiceId);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BillingWebhookResult(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BillingWebhookResult(...).copyWith(id: 12, name: "My name")
  /// ````
  BillingWebhookResult call({
    Object? received = const $CopyWithPlaceholder(),
    Object? eventId = const $CopyWithPlaceholder(),
    Object? eventType = const $CopyWithPlaceholder(),
    Object? duplicate = const $CopyWithPlaceholder(),
    Object? creditedMicros = const $CopyWithPlaceholder(),
    Object? balanceMicros = const $CopyWithPlaceholder(),
    Object? invoiceId = const $CopyWithPlaceholder(),
  }) {
    return BillingWebhookResult(
      received: received == const $CopyWithPlaceholder()
          ? _value.received
          // ignore: cast_nullable_to_non_nullable
          : received as bool,
      eventId: eventId == const $CopyWithPlaceholder()
          ? _value.eventId
          // ignore: cast_nullable_to_non_nullable
          : eventId as String,
      eventType: eventType == const $CopyWithPlaceholder()
          ? _value.eventType
          // ignore: cast_nullable_to_non_nullable
          : eventType as String,
      duplicate: duplicate == const $CopyWithPlaceholder()
          ? _value.duplicate
          // ignore: cast_nullable_to_non_nullable
          : duplicate as bool,
      creditedMicros: creditedMicros == const $CopyWithPlaceholder()
          ? _value.creditedMicros
          // ignore: cast_nullable_to_non_nullable
          : creditedMicros as int,
      balanceMicros: balanceMicros == const $CopyWithPlaceholder()
          ? _value.balanceMicros
          // ignore: cast_nullable_to_non_nullable
          : balanceMicros as int?,
      invoiceId: invoiceId == const $CopyWithPlaceholder()
          ? _value.invoiceId
          // ignore: cast_nullable_to_non_nullable
          : invoiceId as String?,
    );
  }
}

extension $BillingWebhookResultCopyWith on BillingWebhookResult {
  /// Returns a callable class that can be used as follows: `instanceOfBillingWebhookResult.copyWith(...)` or like so:`instanceOfBillingWebhookResult.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BillingWebhookResultCWProxy get copyWith =>
      _$BillingWebhookResultCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

BillingWebhookResult _$BillingWebhookResultFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'BillingWebhookResult',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'received',
        'event_id',
        'event_type',
        'duplicate',
        'credited_micros',
      ],
    );
    final val = BillingWebhookResult(
      received: $checkedConvert('received', (v) => v as bool),
      eventId: $checkedConvert('event_id', (v) => v as String),
      eventType: $checkedConvert('event_type', (v) => v as String),
      duplicate: $checkedConvert('duplicate', (v) => v as bool),
      creditedMicros: $checkedConvert(
        'credited_micros',
        (v) => (v as num).toInt(),
      ),
      balanceMicros: $checkedConvert(
        'balance_micros',
        (v) => (v as num?)?.toInt(),
      ),
      invoiceId: $checkedConvert('invoice_id', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'eventId': 'event_id',
    'eventType': 'event_type',
    'creditedMicros': 'credited_micros',
    'balanceMicros': 'balance_micros',
    'invoiceId': 'invoice_id',
  },
);

Map<String, dynamic> _$BillingWebhookResultToJson(
  BillingWebhookResult instance,
) => <String, dynamic>{
  'received': instance.received,
  'event_id': instance.eventId,
  'event_type': instance.eventType,
  'duplicate': instance.duplicate,
  'credited_micros': instance.creditedMicros,
  'balance_micros': ?instance.balanceMicros,
  'invoice_id': ?instance.invoiceId,
};
