//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'checkout_session.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class CheckoutSession {
  /// Returns a new [CheckoutSession] instance.
  CheckoutSession({

    required  this.id,

    required  this.url,

    required  this.amountMicros,

    required  this.currency,

    required  this.status,

     this.expiresAt,
  });

      /// Billing provider checkout session identifier.
  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



      /// Hosted checkout URL returned by the billing provider.
  @JsonKey(
    
    name: r'url',
    required: true,
    includeIfNull: false,
  )


  final String url;



      /// Credit top-up amount in micro-dollars.
          // minimum: 1
  @JsonKey(
    
    name: r'amount_micros',
    required: true,
    includeIfNull: false,
  )


  final int amountMicros;



      /// Lowercase ISO currency code.
  @JsonKey(
    
    name: r'currency',
    required: true,
    includeIfNull: false,
  )


  final String currency;



      /// Checkout session status (e.g. `open`).
  @JsonKey(
    
    name: r'status',
    required: true,
    includeIfNull: false,
  )


  final String status;



      /// Session expiry timestamp if supplied by the billing provider.
  @JsonKey(
    
    name: r'expires_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? expiresAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is CheckoutSession &&
      other.id == id &&
      other.url == url &&
      other.amountMicros == amountMicros &&
      other.currency == currency &&
      other.status == status &&
      other.expiresAt == expiresAt;

    @override
    int get hashCode =>
        id.hashCode +
        url.hashCode +
        amountMicros.hashCode +
        currency.hashCode +
        status.hashCode +
        expiresAt.hashCode;

  factory CheckoutSession.fromJson(Map<String, dynamic> json) => _$CheckoutSessionFromJson(json);

  Map<String, dynamic> toJson() => _$CheckoutSessionToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

