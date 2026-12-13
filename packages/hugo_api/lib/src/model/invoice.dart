//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'invoice.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class Invoice {
  /// Returns a new [Invoice] instance.
  Invoice({

    required  this.id,

    required  this.periodStart,

    required  this.periodEnd,

    required  this.totalMicros,

     this.providerRef,

    required  this.status,
  });

      /// Canonical 26-character Crockford ULID of the invoice.
  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



      /// Inclusive billing period start timestamp.
  @JsonKey(
    
    name: r'period_start',
    required: true,
    includeIfNull: false,
  )


  final DateTime periodStart;



      /// Exclusive billing period end timestamp.
  @JsonKey(
    
    name: r'period_end',
    required: true,
    includeIfNull: false,
  )


  final DateTime periodEnd;



      /// Invoice total in micro-dollars (`1,000,000 = $1.00 USD`).
  @JsonKey(
    
    name: r'total_micros',
    required: true,
    includeIfNull: false,
  )


  final int totalMicros;



      /// Billing provider reference or webhook event identifier.
  @JsonKey(
    
    name: r'provider_ref',
    required: false,
    includeIfNull: false,
  )


  final String? providerRef;



      /// Invoice lifecycle status (`open`, `paid`, `void`, `uncollectible`).
  @JsonKey(
    
    name: r'status',
    required: true,
    includeIfNull: false,
  )


  final String status;





    @override
    bool operator ==(Object other) => identical(this, other) || other is Invoice &&
      other.id == id &&
      other.periodStart == periodStart &&
      other.periodEnd == periodEnd &&
      other.totalMicros == totalMicros &&
      other.providerRef == providerRef &&
      other.status == status;

    @override
    int get hashCode =>
        id.hashCode +
        periodStart.hashCode +
        periodEnd.hashCode +
        totalMicros.hashCode +
        providerRef.hashCode +
        status.hashCode;

  factory Invoice.fromJson(Map<String, dynamic> json) => _$InvoiceFromJson(json);

  Map<String, dynamic> toJson() => _$InvoiceToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

