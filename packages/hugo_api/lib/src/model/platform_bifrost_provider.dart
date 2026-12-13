//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_bifrost_provider.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformBifrostProvider {
  /// Returns a new [PlatformBifrostProvider] instance.
  PlatformBifrostProvider({

     this.providerId,

     this.provider,

     this.credentialSource,

     this.health,

     this.fingerprint,

     this.rotatedAt,

     this.plane,

     this.googleBackendMode,

     this.secretId,

     this.secretRef,

     this.version,

     this.kmsKeyVersion,

     this.authMode,

     this.vertexProjectId,

     this.vertexRegion,

     this.circuitState,

     this.revokedAt,

     this.updatedAt,

     this.auditId,
  });

  @JsonKey(
    
    name: r'provider_id',
    required: false,
    includeIfNull: false,
  )


  final String? providerId;



  @JsonKey(
    
    name: r'provider',
    required: false,
    includeIfNull: false,
  )


  final String? provider;



      /// Always `platform_managed` (strictly isolated from `tenant_byok`).
  @JsonKey(
    
    name: r'credential_source',
    required: false,
    includeIfNull: false,
  )


  final String? credentialSource;



      /// Provider pool health (`ok`, `pending_ref`, `degraded`, `revoked`).
  @JsonKey(
    
    name: r'health',
    required: false,
    includeIfNull: false,
  )


  final String? health;



      /// Non-reversible SHA-256 fingerprint prefix or `adc` marker.
  @JsonKey(
    
    name: r'fingerprint',
    required: false,
    includeIfNull: false,
  )


  final String? fingerprint;



  @JsonKey(
    
    name: r'rotated_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? rotatedAt;



      /// Always `platform_managed`.
  @JsonKey(
    
    name: r'plane',
    required: false,
    includeIfNull: false,
  )


  final String? plane;



      /// For Google/Gemini pools, `google_vertex` or `google_ai_studio`.
  @JsonKey(
    
    name: r'google_backend_mode',
    required: false,
    includeIfNull: false,
  )


  final String? googleBackendMode;



      /// Platform secret metadata ID backing this pool (metadata ref only).
  @JsonKey(
    
    name: r'secret_id',
    required: false,
    includeIfNull: false,
  )


  final String? secretId;



      /// Non-sensitive secret reference (`gsm:...`, `env:...`, or `adc://...`).
  @JsonKey(
    
    name: r'secret_ref',
    required: false,
    includeIfNull: false,
  )


  final String? secretRef;



      /// Current active secret revision (e.g. `v1`, `v2`, `adc`, `revoked`).
  @JsonKey(
    
    name: r'version',
    required: false,
    includeIfNull: false,
  )


  final String? version;



      /// KMS key version used to wrap the secret DEK (or `adc`).
  @JsonKey(
    
    name: r'kms_key_version',
    required: false,
    includeIfNull: false,
  )


  final String? kmsKeyVersion;



      /// Authentication mechanism (`adc` or `kms_secret_ref`).
  @JsonKey(
    
    name: r'auth_mode',
    required: false,
    includeIfNull: false,
  )


  final String? authMode;



  @JsonKey(
    
    name: r'vertex_project_id',
    required: false,
    includeIfNull: false,
  )


  final String? vertexProjectId;



  @JsonKey(
    
    name: r'vertex_region',
    required: false,
    includeIfNull: false,
  )


  final String? vertexRegion;



      /// Circuit breaker state for this pool (`closed`, `open`, `half_open`).
  @JsonKey(
    
    name: r'circuit_state',
    required: false,
    includeIfNull: false,
  )


  final String? circuitState;



  @JsonKey(
    
    name: r'revoked_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? revokedAt;



  @JsonKey(
    
    name: r'updated_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? updatedAt;



      /// Immutable platform admin audit row identifier for the latest mutation.
  @JsonKey(
    
    name: r'audit_id',
    required: false,
    includeIfNull: false,
  )


  final String? auditId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformBifrostProvider &&
      other.providerId == providerId &&
      other.provider == provider &&
      other.credentialSource == credentialSource &&
      other.health == health &&
      other.fingerprint == fingerprint &&
      other.rotatedAt == rotatedAt &&
      other.plane == plane &&
      other.googleBackendMode == googleBackendMode &&
      other.secretId == secretId &&
      other.secretRef == secretRef &&
      other.version == version &&
      other.kmsKeyVersion == kmsKeyVersion &&
      other.authMode == authMode &&
      other.vertexProjectId == vertexProjectId &&
      other.vertexRegion == vertexRegion &&
      other.circuitState == circuitState &&
      other.revokedAt == revokedAt &&
      other.updatedAt == updatedAt &&
      other.auditId == auditId;

    @override
    int get hashCode =>
        providerId.hashCode +
        provider.hashCode +
        credentialSource.hashCode +
        health.hashCode +
        fingerprint.hashCode +
        rotatedAt.hashCode +
        plane.hashCode +
        googleBackendMode.hashCode +
        secretId.hashCode +
        secretRef.hashCode +
        version.hashCode +
        kmsKeyVersion.hashCode +
        authMode.hashCode +
        vertexProjectId.hashCode +
        vertexRegion.hashCode +
        circuitState.hashCode +
        revokedAt.hashCode +
        updatedAt.hashCode +
        auditId.hashCode;

  factory PlatformBifrostProvider.fromJson(Map<String, dynamic> json) => _$PlatformBifrostProviderFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformBifrostProviderToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

