// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'checkout_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$CheckoutRequestCWProxy {
  CheckoutRequest amountMicros(int? amountMicros);

  CheckoutRequest currency(String? currency);

  CheckoutRequest successUrl(String? successUrl);

  CheckoutRequest cancelUrl(String? cancelUrl);

  CheckoutRequest metadata(Map<String, String>? metadata);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CheckoutRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CheckoutRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CheckoutRequest call({
    int? amountMicros,
    String? currency,
    String? successUrl,
    String? cancelUrl,
    Map<String, String>? metadata,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfCheckoutRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfCheckoutRequest.copyWith.fieldName(...)`
class _$CheckoutRequestCWProxyImpl implements _$CheckoutRequestCWProxy {
  const _$CheckoutRequestCWProxyImpl(this._value);

  final CheckoutRequest _value;

  @override
  CheckoutRequest amountMicros(int? amountMicros) =>
      this(amountMicros: amountMicros);

  @override
  CheckoutRequest currency(String? currency) => this(currency: currency);

  @override
  CheckoutRequest successUrl(String? successUrl) =>
      this(successUrl: successUrl);

  @override
  CheckoutRequest cancelUrl(String? cancelUrl) => this(cancelUrl: cancelUrl);

  @override
  CheckoutRequest metadata(Map<String, String>? metadata) =>
      this(metadata: metadata);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CheckoutRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CheckoutRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CheckoutRequest call({
    Object? amountMicros = const $CopyWithPlaceholder(),
    Object? currency = const $CopyWithPlaceholder(),
    Object? successUrl = const $CopyWithPlaceholder(),
    Object? cancelUrl = const $CopyWithPlaceholder(),
    Object? metadata = const $CopyWithPlaceholder(),
  }) {
    return CheckoutRequest(
      amountMicros: amountMicros == const $CopyWithPlaceholder()
          ? _value.amountMicros
          // ignore: cast_nullable_to_non_nullable
          : amountMicros as int?,
      currency: currency == const $CopyWithPlaceholder()
          ? _value.currency
          // ignore: cast_nullable_to_non_nullable
          : currency as String?,
      successUrl: successUrl == const $CopyWithPlaceholder()
          ? _value.successUrl
          // ignore: cast_nullable_to_non_nullable
          : successUrl as String?,
      cancelUrl: cancelUrl == const $CopyWithPlaceholder()
          ? _value.cancelUrl
          // ignore: cast_nullable_to_non_nullable
          : cancelUrl as String?,
      metadata: metadata == const $CopyWithPlaceholder()
          ? _value.metadata
          // ignore: cast_nullable_to_non_nullable
          : metadata as Map<String, String>?,
    );
  }
}

extension $CheckoutRequestCopyWith on CheckoutRequest {
  /// Returns a callable class that can be used as follows: `instanceOfCheckoutRequest.copyWith(...)` or like so:`instanceOfCheckoutRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$CheckoutRequestCWProxy get copyWith => _$CheckoutRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

CheckoutRequest _$CheckoutRequestFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'CheckoutRequest',
      json,
      ($checkedConvert) {
        final val = CheckoutRequest(
          amountMicros: $checkedConvert(
            'amount_micros',
            (v) => (v as num?)?.toInt(),
          ),
          currency: $checkedConvert('currency', (v) => v as String?),
          successUrl: $checkedConvert('success_url', (v) => v as String?),
          cancelUrl: $checkedConvert('cancel_url', (v) => v as String?),
          metadata: $checkedConvert(
            'metadata',
            (v) => (v as Map<String, dynamic>?)?.map(
              (k, e) => MapEntry(k, e as String),
            ),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'amountMicros': 'amount_micros',
        'successUrl': 'success_url',
        'cancelUrl': 'cancel_url',
      },
    );

Map<String, dynamic> _$CheckoutRequestToJson(CheckoutRequest instance) =>
    <String, dynamic>{
      'amount_micros': ?instance.amountMicros,
      'currency': ?instance.currency,
      'success_url': ?instance.successUrl,
      'cancel_url': ?instance.cancelUrl,
      'metadata': ?instance.metadata,
    };
