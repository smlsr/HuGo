//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'webhook_endpoint.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class WebhookEndpoint {
  /// Returns a new [WebhookEndpoint] instance.
  WebhookEndpoint({

     this.id,

     this.routineId,

     this.createdAt,

     this.botId,

     this.url,

     this.signatureHeader,

     this.secret,

     this.eventId,

     this.fireId,

     this.fireIds,

     this.blobSha,

     this.attachmentShas,

     this.dispatched,

     this.duplicate,

     this.status,
  });

      /// Webhook endpoint ULID (or inbound email ULID for `receiveInboundEmail`).
  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final String? id;



      /// Owning routine ULID (primary triggered routine ULID on `receiveInboundEmail`).
  @JsonKey(
    
    name: r'routine_id',
    required: false,
    includeIfNull: false,
  )


  final String? routineId;



      /// UTC timestamp when the endpoint was created or the ingress delivery was accepted.
  @JsonKey(
    
    name: r'created_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? createdAt;



      /// Target bot ULID resolved for the routine or inbound email address.
  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



      /// Webhook ingress URL (`POST /api/v1/hooks/{endpointId}`) returned by `getRoutineWebhook` and `rotateRoutineWebhook`.
  @JsonKey(
    
    name: r'url',
    required: false,
    includeIfNull: false,
  )


  final String? url;



      /// HTTP header name used to carry the HMAC-SHA256 request signature (`X-Hugo-Signature`).
  @JsonKey(
    
    name: r'signature_header',
    required: false,
    includeIfNull: false,
  )


  final String? signatureHeader;



      /// Newly generated plaintext HMAC signing secret returned once only on `rotateRoutineWebhook` and never on `getRoutineWebhook` or ingress receipts.
  @JsonKey(
    
    name: r'secret',
    required: false,
    includeIfNull: false,
  )


  final String? secret;



      /// Deterministic event identifier derived from `Idempotency-Key`, delivery/message header, or payload SHA-256 hash.
  @JsonKey(
    
    name: r'event_id',
    required: false,
    includeIfNull: false,
  )


  final String? eventId;



      /// Deterministic 32-character lowercase hex routine fire ID claimed for this delivery.
  @JsonKey(
    
    name: r'fire_id',
    required: false,
    includeIfNull: false,
  )


  final String? fireId;



      /// All deterministic routine fire IDs claimed when an inbound email matches one or more routines.
  @JsonKey(
    
    name: r'fire_ids',
    required: false,
    includeIfNull: false,
  )


  final List<String>? fireIds;



      /// Lowercase 64-character hex SHA-256 digest of the stored raw webhook body or inbound email payload blob.
  @JsonKey(
    
    name: r'blob_sha',
    required: false,
    includeIfNull: false,
  )


  final String? blobSha;



      /// Lowercase 64-character hex SHA-256 digests of stored inbound email attachment blobs.
  @JsonKey(
    
    name: r'attachment_shas',
    required: false,
    includeIfNull: false,
  )


  final List<String>? attachmentShas;



      /// True when a new routine fire was claimed and dispatched (or queued pending); false on replayed deliveries.
  @JsonKey(
    
    name: r'dispatched',
    required: false,
    includeIfNull: false,
  )


  final bool? dispatched;



      /// True when the delivery matched a previously processed `event_id`/`fire_id` and was deduplicated without dispatching a second run.
  @JsonKey(
    
    name: r'duplicate',
    required: false,
    includeIfNull: false,
  )


  final bool? duplicate;



      /// Delivery or routine run status (`dispatched`, `pending`, `duplicate`, `accepted`, `skipped_late`).
  @JsonKey(
    
    name: r'status',
    required: false,
    includeIfNull: false,
  )


  final String? status;





    @override
    bool operator ==(Object other) => identical(this, other) || other is WebhookEndpoint &&
      other.id == id &&
      other.routineId == routineId &&
      other.createdAt == createdAt &&
      other.botId == botId &&
      other.url == url &&
      other.signatureHeader == signatureHeader &&
      other.secret == secret &&
      other.eventId == eventId &&
      other.fireId == fireId &&
      other.fireIds == fireIds &&
      other.blobSha == blobSha &&
      other.attachmentShas == attachmentShas &&
      other.dispatched == dispatched &&
      other.duplicate == duplicate &&
      other.status == status;

    @override
    int get hashCode =>
        id.hashCode +
        routineId.hashCode +
        createdAt.hashCode +
        botId.hashCode +
        url.hashCode +
        signatureHeader.hashCode +
        secret.hashCode +
        eventId.hashCode +
        fireId.hashCode +
        fireIds.hashCode +
        blobSha.hashCode +
        attachmentShas.hashCode +
        dispatched.hashCode +
        duplicate.hashCode +
        status.hashCode;

  factory WebhookEndpoint.fromJson(Map<String, dynamic> json) => _$WebhookEndpointFromJson(json);

  Map<String, dynamic> toJson() => _$WebhookEndpointToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

