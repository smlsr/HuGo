//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'publisher_key_info.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PublisherKeyInfo {
  /// Returns a new [PublisherKeyInfo] instance.
  PublisherKeyInfo({

    required  this.id,

    required  this.publisherId,

    required  this.publicKey,

     this.publicKeyPem,

    required  this.fingerprint,

    required  this.revoked,

     this.revokedAt,
  });

      /// Publisher key ULID.
  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



      /// Owning publisher ULID.
  @JsonKey(
    
    name: r'publisher_id',
    required: true,
    includeIfNull: false,
  )


  final String publisherId;



      /// Standard base64-encoded 32-byte Ed25519 public key.
  @JsonKey(
    
    name: r'public_key',
    required: true,
    includeIfNull: false,
  )


  final String publicKey;



      /// PKIX PEM-encoded Ed25519 public key.
  @JsonKey(
    
    name: r'public_key_pem',
    required: false,
    includeIfNull: false,
  )


  final String? publicKeyPem;



      /// Canonical lowercase `sha256:<hex>` fingerprint of the 32-byte Ed25519 public key.
  @JsonKey(
    
    name: r'fingerprint',
    required: true,
    includeIfNull: false,
  )


  final String fingerprint;



      /// True when this signing key has been revoked and can no longer sign new releases.
  @JsonKey(
    
    name: r'revoked',
    required: true,
    includeIfNull: false,
  )


  final bool revoked;



      /// UTC timestamp when the key was revoked.
  @JsonKey(
    
    name: r'revoked_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? revokedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PublisherKeyInfo &&
      other.id == id &&
      other.publisherId == publisherId &&
      other.publicKey == publicKey &&
      other.publicKeyPem == publicKeyPem &&
      other.fingerprint == fingerprint &&
      other.revoked == revoked &&
      other.revokedAt == revokedAt;

    @override
    int get hashCode =>
        id.hashCode +
        publisherId.hashCode +
        publicKey.hashCode +
        publicKeyPem.hashCode +
        fingerprint.hashCode +
        revoked.hashCode +
        revokedAt.hashCode;

  factory PublisherKeyInfo.fromJson(Map<String, dynamic> json) => _$PublisherKeyInfoFromJson(json);

  Map<String, dynamic> toJson() => _$PublisherKeyInfoToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

