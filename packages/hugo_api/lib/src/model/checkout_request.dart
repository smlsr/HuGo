//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'checkout_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class CheckoutRequest {
  /// Returns a new [CheckoutRequest] instance.
  CheckoutRequest({

     this.amountMicros,

     this.currency,

     this.successUrl,

     this.cancelUrl,

     this.metadata,
  });

      /// Positive credit top-up amount in micro-dollars (`1,000,000 = $1.00 USD`). Required.
          // minimum: 1
  @JsonKey(
    
    name: r'amount_micros',
    required: false,
    includeIfNull: false,
  )


  final int? amountMicros;



      /// Lowercase 3-letter ISO currency code (defaults to `usd`).
  @JsonKey(
    
    name: r'currency',
    required: false,
    includeIfNull: false,
  )


  final String? currency;



      /// Redirect URL after checkout completes.
  @JsonKey(
    
    name: r'success_url',
    required: false,
    includeIfNull: false,
  )


  final String? successUrl;



      /// Redirect URL if the user cancels checkout.
  @JsonKey(
    
    name: r'cancel_url',
    required: false,
    includeIfNull: false,
  )


  final String? cancelUrl;



      /// Optional non-secret string key/value metadata attached to the checkout session.
  @JsonKey(
    
    name: r'metadata',
    required: false,
    includeIfNull: false,
  )


  final Map<String, String>? metadata;





    @override
    bool operator ==(Object other) => identical(this, other) || other is CheckoutRequest &&
      other.amountMicros == amountMicros &&
      other.currency == currency &&
      other.successUrl == successUrl &&
      other.cancelUrl == cancelUrl &&
      other.metadata == metadata;

    @override
    int get hashCode =>
        amountMicros.hashCode +
        currency.hashCode +
        successUrl.hashCode +
        cancelUrl.hashCode +
        metadata.hashCode;

  factory CheckoutRequest.fromJson(Map<String, dynamic> json) => _$CheckoutRequestFromJson(json);

  Map<String, dynamic> toJson() => _$CheckoutRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

