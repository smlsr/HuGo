// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'invoice.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$InvoiceCWProxy {
  Invoice id(String id);

  Invoice periodStart(DateTime periodStart);

  Invoice periodEnd(DateTime periodEnd);

  Invoice totalMicros(int totalMicros);

  Invoice providerRef(String? providerRef);

  Invoice status(String status);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Invoice(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Invoice(...).copyWith(id: 12, name: "My name")
  /// ````
  Invoice call({
    String id,
    DateTime periodStart,
    DateTime periodEnd,
    int totalMicros,
    String? providerRef,
    String status,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfInvoice.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfInvoice.copyWith.fieldName(...)`
class _$InvoiceCWProxyImpl implements _$InvoiceCWProxy {
  const _$InvoiceCWProxyImpl(this._value);

  final Invoice _value;

  @override
  Invoice id(String id) => this(id: id);

  @override
  Invoice periodStart(DateTime periodStart) => this(periodStart: periodStart);

  @override
  Invoice periodEnd(DateTime periodEnd) => this(periodEnd: periodEnd);

  @override
  Invoice totalMicros(int totalMicros) => this(totalMicros: totalMicros);

  @override
  Invoice providerRef(String? providerRef) => this(providerRef: providerRef);

  @override
  Invoice status(String status) => this(status: status);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Invoice(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Invoice(...).copyWith(id: 12, name: "My name")
  /// ````
  Invoice call({
    Object? id = const $CopyWithPlaceholder(),
    Object? periodStart = const $CopyWithPlaceholder(),
    Object? periodEnd = const $CopyWithPlaceholder(),
    Object? totalMicros = const $CopyWithPlaceholder(),
    Object? providerRef = const $CopyWithPlaceholder(),
    Object? status = const $CopyWithPlaceholder(),
  }) {
    return Invoice(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      periodStart: periodStart == const $CopyWithPlaceholder()
          ? _value.periodStart
          // ignore: cast_nullable_to_non_nullable
          : periodStart as DateTime,
      periodEnd: periodEnd == const $CopyWithPlaceholder()
          ? _value.periodEnd
          // ignore: cast_nullable_to_non_nullable
          : periodEnd as DateTime,
      totalMicros: totalMicros == const $CopyWithPlaceholder()
          ? _value.totalMicros
          // ignore: cast_nullable_to_non_nullable
          : totalMicros as int,
      providerRef: providerRef == const $CopyWithPlaceholder()
          ? _value.providerRef
          // ignore: cast_nullable_to_non_nullable
          : providerRef as String?,
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as String,
    );
  }
}

extension $InvoiceCopyWith on Invoice {
  /// Returns a callable class that can be used as follows: `instanceOfInvoice.copyWith(...)` or like so:`instanceOfInvoice.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$InvoiceCWProxy get copyWith => _$InvoiceCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

Invoice _$InvoiceFromJson(Map<String, dynamic> json) => $checkedCreate(
  'Invoice',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'id',
        'period_start',
        'period_end',
        'total_micros',
        'status',
      ],
    );
    final val = Invoice(
      id: $checkedConvert('id', (v) => v as String),
      periodStart: $checkedConvert(
        'period_start',
        (v) => DateTime.parse(v as String),
      ),
      periodEnd: $checkedConvert(
        'period_end',
        (v) => DateTime.parse(v as String),
      ),
      totalMicros: $checkedConvert('total_micros', (v) => (v as num).toInt()),
      providerRef: $checkedConvert('provider_ref', (v) => v as String?),
      status: $checkedConvert('status', (v) => v as String),
    );
    return val;
  },
  fieldKeyMap: const {
    'periodStart': 'period_start',
    'periodEnd': 'period_end',
    'totalMicros': 'total_micros',
    'providerRef': 'provider_ref',
  },
);

Map<String, dynamic> _$InvoiceToJson(Invoice instance) => <String, dynamic>{
  'id': instance.id,
  'period_start': instance.periodStart.toIso8601String(),
  'period_end': instance.periodEnd.toIso8601String(),
  'total_micros': instance.totalMicros,
  'provider_ref': ?instance.providerRef,
  'status': instance.status,
};
