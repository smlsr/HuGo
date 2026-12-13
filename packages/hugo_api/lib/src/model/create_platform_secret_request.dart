//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'create_platform_secret_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class CreatePlatformSecretRequest {
  /// Returns a new [CreatePlatformSecretRequest] instance.
  CreatePlatformSecretRequest({

     this.name,

     this.plane,

     this.provider,

     this.service,

     this.secretValue,

     this.secretRef,

     this.reason,
  });

  @JsonKey(
    
    name: r'name',
    required: false,
    includeIfNull: false,
  )


  final String? name;



      /// Must be `platform_managed` (defaults to `platform_managed`). Tenant BYOK values are rejected with 422.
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



  @JsonKey(
    
    name: r'service',
    required: false,
    includeIfNull: false,
  )


  final String? service;



      /// Write-only plaintext secret sealed immediately with a fresh AES-256-GCM DEK wrapped by KMS (`KMS_KEY_DATA`) under platform AAD.
  @JsonKey(
    
    name: r'secret_value',
    required: false,
    includeIfNull: false,
  )


  final String? secretValue;



      /// Optional external GSM/env secret reference (`gsm:...` or `env:...`).
  @JsonKey(
    
    name: r'secret_ref',
    required: false,
    includeIfNull: false,
  )


  final String? secretRef;



  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;





    @override
    bool operator ==(Object other) => identical(this, other) || other is CreatePlatformSecretRequest &&
      other.name == name &&
      other.plane == plane &&
      other.provider == provider &&
      other.service == service &&
      other.secretValue == secretValue &&
      other.secretRef == secretRef &&
      other.reason == reason;

    @override
    int get hashCode =>
        name.hashCode +
        plane.hashCode +
        provider.hashCode +
        service.hashCode +
        secretValue.hashCode +
        secretRef.hashCode +
        reason.hashCode;

  factory CreatePlatformSecretRequest.fromJson(Map<String, dynamic> json) => _$CreatePlatformSecretRequestFromJson(json);

  Map<String, dynamic> toJson() => _$CreatePlatformSecretRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

