// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'checkout_session.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$CheckoutSessionCWProxy {
  CheckoutSession id(String id);

  CheckoutSession url(String url);

  CheckoutSession amountMicros(int amountMicros);

  CheckoutSession currency(String currency);

  CheckoutSession status(String status);

  CheckoutSession expiresAt(DateTime? expiresAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CheckoutSession(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CheckoutSession(...).copyWith(id: 12, name: "My name")
  /// ````
  CheckoutSession call({
    String id,
    String url,
    int amountMicros,
    String currency,
    String status,
    DateTime? expiresAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfCheckoutSession.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfCheckoutSession.copyWith.fieldName(...)`
class _$CheckoutSessionCWProxyImpl implements _$CheckoutSessionCWProxy {
  const _$CheckoutSessionCWProxyImpl(this._value);

  final CheckoutSession _value;

  @override
  CheckoutSession id(String id) => this(id: id);

  @override
  CheckoutSession url(String url) => this(url: url);

  @override
  CheckoutSession amountMicros(int amountMicros) =>
      this(amountMicros: amountMicros);

  @override
  CheckoutSession currency(String currency) => this(currency: currency);

  @override
  CheckoutSession status(String status) => this(status: status);

  @override
  CheckoutSession expiresAt(DateTime? expiresAt) => this(expiresAt: expiresAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CheckoutSession(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CheckoutSession(...).copyWith(id: 12, name: "My name")
  /// ````
  CheckoutSession call({
    Object? id = const $CopyWithPlaceholder(),
    Object? url = const $CopyWithPlaceholder(),
    Object? amountMicros = const $CopyWithPlaceholder(),
    Object? currency = const $CopyWithPlaceholder(),
    Object? status = const $CopyWithPlaceholder(),
    Object? expiresAt = const $CopyWithPlaceholder(),
  }) {
    return CheckoutSession(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      url: url == const $CopyWithPlaceholder()
          ? _value.url
          // ignore: cast_nullable_to_non_nullable
          : url as String,
      amountMicros: amountMicros == const $CopyWithPlaceholder()
          ? _value.amountMicros
          // ignore: cast_nullable_to_non_nullable
          : amountMicros as int,
      currency: currency == const $CopyWithPlaceholder()
          ? _value.currency
          // ignore: cast_nullable_to_non_nullable
          : currency as String,
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as String,
      expiresAt: expiresAt == const $CopyWithPlaceholder()
          ? _value.expiresAt
          // ignore: cast_nullable_to_non_nullable
          : expiresAt as DateTime?,
    );
  }
}

extension $CheckoutSessionCopyWith on CheckoutSession {
  /// Returns a callable class that can be used as follows: `instanceOfCheckoutSession.copyWith(...)` or like so:`instanceOfCheckoutSession.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$CheckoutSessionCWProxy get copyWith => _$CheckoutSessionCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

CheckoutSession _$CheckoutSessionFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'CheckoutSession',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const ['id', 'url', 'amount_micros', 'currency', 'status'],
    );
    final val = CheckoutSession(
      id: $checkedConvert('id', (v) => v as String),
      url: $checkedConvert('url', (v) => v as String),
      amountMicros: $checkedConvert('amount_micros', (v) => (v as num).toInt()),
      currency: $checkedConvert('currency', (v) => v as String),
      status: $checkedConvert('status', (v) => v as String),
      expiresAt: $checkedConvert(
        'expires_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'amountMicros': 'amount_micros',
    'expiresAt': 'expires_at',
  },
);

Map<String, dynamic> _$CheckoutSessionToJson(CheckoutSession instance) =>
    <String, dynamic>{
      'id': instance.id,
      'url': instance.url,
      'amount_micros': instance.amountMicros,
      'currency': instance.currency,
      'status': instance.status,
      'expires_at': ?instance.expiresAt?.toIso8601String(),
    };
