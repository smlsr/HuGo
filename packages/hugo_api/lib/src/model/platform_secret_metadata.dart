//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_secret_metadata.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformSecretMetadata {
  /// Returns a new [PlatformSecretMetadata] instance.
  PlatformSecretMetadata({

     this.id,

     this.name,

     this.plane,

     this.provider,

     this.service,

     this.secretRef,

     this.fingerprint,

     this.version,

     this.kmsKeyVersion,

     this.rotatedAt,

     this.revokedAt,

     this.createdAt,

     this.updatedAt,

     this.health,

     this.auditId,
  });

  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final String? id;



  @JsonKey(
    
    name: r'name',
    required: false,
    includeIfNull: false,
  )


  final String? name;



      /// Always `platform_managed`; tenant/user BYOK keys live exclusively in tenant-scoped `credentials`.
  @JsonKey(
    
    name: r'plane',
    required: false,
    includeIfNull: false,
  )


  final String? plane;



  @JsonKey(
    
    name: r'provider',
    required: false,
    includeIfNull: false,
  )


  final String? provider;



      /// Target platform service consumer (e.g. `bifrost`, `otel-collector`, `hugo-cloud`).
  @JsonKey(
    
    name: r'service',
    required: false,
    includeIfNull: false,
  )


  final String? service;



      /// Non-sensitive external secret manager reference when reference-backed (never plaintext).
  @JsonKey(
    
    name: r'secret_ref',
    required: false,
    includeIfNull: false,
  )


  final String? secretRef;



      /// One-way SHA-256 metadata fingerprint (`sha256:<hex>`).
  @JsonKey(
    
    name: r'fingerprint',
    required: false,
    includeIfNull: false,
  )


  final String? fingerprint;



      /// Active monotonic version number string or `revoked`.
  @JsonKey(
    
    name: r'version',
    required: false,
    includeIfNull: false,
  )


  final String? version;



      /// KMS KEK version that wrapped the per-secret DEK.
  @JsonKey(
    
    name: r'kms_key_version',
    required: false,
    includeIfNull: false,
  )


  final String? kmsKeyVersion;



  @JsonKey(
    
    name: r'rotated_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? rotatedAt;



  @JsonKey(
    
    name: r'revoked_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? revokedAt;



  @JsonKey(
    
    name: r'created_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? createdAt;



  @JsonKey(
    
    name: r'updated_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? updatedAt;



      /// Secret readiness status (`ok`, `pending_ref`, `revoked`).
  @JsonKey(
    
    name: r'health',
    required: false,
    includeIfNull: false,
  )


  final String? health;



      /// Immutable platform admin audit row identifier for the latest mutation.
  @JsonKey(
    
    name: r'audit_id',
    required: false,
    includeIfNull: false,
  )


  final String? auditId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformSecretMetadata &&
      other.id == id &&
      other.name == name &&
      other.plane == plane &&
      other.provider == provider &&
      other.service == service &&
      other.secretRef == secretRef &&
      other.fingerprint == fingerprint &&
      other.version == version &&
      other.kmsKeyVersion == kmsKeyVersion &&
      other.rotatedAt == rotatedAt &&
      other.revokedAt == revokedAt &&
      other.createdAt == createdAt &&
      other.updatedAt == updatedAt &&
      other.health == health &&
      other.auditId == auditId;

    @override
    int get hashCode =>
        id.hashCode +
        name.hashCode +
        plane.hashCode +
        provider.hashCode +
        service.hashCode +
        secretRef.hashCode +
        fingerprint.hashCode +
        version.hashCode +
        kmsKeyVersion.hashCode +
        rotatedAt.hashCode +
        revokedAt.hashCode +
        createdAt.hashCode +
        updatedAt.hashCode +
        health.hashCode +
        auditId.hashCode;

  factory PlatformSecretMetadata.fromJson(Map<String, dynamic> json) => _$PlatformSecretMetadataFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformSecretMetadataToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

