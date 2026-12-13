//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'put_platform_bifrost_provider_secret_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PutPlatformBifrostProviderSecretRequest {
  /// Returns a new [PutPlatformBifrostProviderSecretRequest] instance.
  PutPlatformBifrostProviderSecretRequest({

     this.plane,

     this.credentialSource,

     this.googleBackendMode,

     this.secretValue,

     this.secretRef,

     this.vertexProjectId,

     this.vertexRegion,

     this.reason,
  });

      /// Optional guard; if provided must be `platform_managed`.
  @JsonKey(
    
    name: r'plane',
    required: false,
    includeIfNull: false,
  )


  final String? plane;



      /// Optional guard; if provided must be `platform_managed` (never `tenant_byok`).
  @JsonKey(
    
    name: r'credential_source',
    required: false,
    includeIfNull: false,
  )


  final String? credentialSource;



      /// Optional Gemini backend selector (`google_vertex` or `google_ai_studio`) when targeting the `google` provider pool.
  @JsonKey(
    
    name: r'google_backend_mode',
    required: false,
    includeIfNull: false,
  )


  final String? googleBackendMode;



      /// Write-only plaintext API key sealed via KMS envelope encryption under platform AAD.
  @JsonKey(
    
    name: r'secret_value',
    required: false,
    includeIfNull: false,
  )


  final String? secretValue;



      /// Optional external secret reference (`gsm:...`, `env:...`, or `adc://...` for `google_vertex`).
  @JsonKey(
    
    name: r'secret_ref',
    required: false,
    includeIfNull: false,
  )


  final String? secretRef;



      /// Optional Vertex AI GCP project ID override when configuring `google_vertex`.
  @JsonKey(
    
    name: r'vertex_project_id',
    required: false,
    includeIfNull: false,
  )


  final String? vertexProjectId;



      /// Optional Vertex AI region override when configuring `google_vertex`.
  @JsonKey(
    
    name: r'vertex_region',
    required: false,
    includeIfNull: false,
  )


  final String? vertexRegion;



  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PutPlatformBifrostProviderSecretRequest &&
      other.plane == plane &&
      other.credentialSource == credentialSource &&
      other.googleBackendMode == googleBackendMode &&
      other.secretValue == secretValue &&
      other.secretRef == secretRef &&
      other.vertexProjectId == vertexProjectId &&
      other.vertexRegion == vertexRegion &&
      other.reason == reason;

    @override
    int get hashCode =>
        plane.hashCode +
        credentialSource.hashCode +
        googleBackendMode.hashCode +
        secretValue.hashCode +
        secretRef.hashCode +
        vertexProjectId.hashCode +
        vertexRegion.hashCode +
        reason.hashCode;

  factory PutPlatformBifrostProviderSecretRequest.fromJson(Map<String, dynamic> json) => _$PutPlatformBifrostProviderSecretRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PutPlatformBifrostProviderSecretRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

