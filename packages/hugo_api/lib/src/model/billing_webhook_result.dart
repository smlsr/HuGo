//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'billing_webhook_result.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class BillingWebhookResult {
  /// Returns a new [BillingWebhookResult] instance.
  BillingWebhookResult({

    required  this.received,

    required  this.eventId,

    required  this.eventType,

    required  this.duplicate,

    required  this.creditedMicros,

     this.balanceMicros,

     this.invoiceId,
  });

      /// Always `true` when the webhook signature was verified and handled.
  @JsonKey(
    
    name: r'received',
    required: true,
    includeIfNull: false,
  )


  final bool received;



      /// Unique billing provider webhook event identifier.
  @JsonKey(
    
    name: r'event_id',
    required: true,
    includeIfNull: false,
  )


  final String eventId;



      /// Canonical billing provider event type (e.g. `checkout.session.completed`).
  @JsonKey(
    
    name: r'event_type',
    required: true,
    includeIfNull: false,
  )


  final String eventType;



      /// True when this webhook event was already processed and skipped without re-crediting.
  @JsonKey(
    
    name: r'duplicate',
    required: true,
    includeIfNull: false,
  )


  final bool duplicate;



      /// Micro-dollars credited to the account by this delivery (`0` on duplicate replays or non-credit events).
          // minimum: 0
  @JsonKey(
    
    name: r'credited_micros',
    required: true,
    includeIfNull: false,
  )


  final int creditedMicros;



      /// Account credit balance in micro-dollars after processing.
  @JsonKey(
    
    name: r'balance_micros',
    required: false,
    includeIfNull: false,
  )


  final int? balanceMicros;



      /// Paid invoice ULID created or matched for this webhook event.
  @JsonKey(
    
    name: r'invoice_id',
    required: false,
    includeIfNull: false,
  )


  final String? invoiceId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is BillingWebhookResult &&
      other.received == received &&
      other.eventId == eventId &&
      other.eventType == eventType &&
      other.duplicate == duplicate &&
      other.creditedMicros == creditedMicros &&
      other.balanceMicros == balanceMicros &&
      other.invoiceId == invoiceId;

    @override
    int get hashCode =>
        received.hashCode +
        eventId.hashCode +
        eventType.hashCode +
        duplicate.hashCode +
        creditedMicros.hashCode +
        balanceMicros.hashCode +
        invoiceId.hashCode;

  factory BillingWebhookResult.fromJson(Map<String, dynamic> json) => _$BillingWebhookResultFromJson(json);

  Map<String, dynamic> toJson() => _$BillingWebhookResultToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

