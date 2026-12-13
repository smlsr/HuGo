//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/browser_runs_on.dart';
import 'package:hugo_api/src/model/browser_credential_source.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'update_browser_backend_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class UpdateBrowserBackendRequest {
  /// Returns a new [UpdateBrowserBackendRequest] instance.
  UpdateBrowserBackendRequest({

    required  this.version,

     this.name,

     this.runsOn,

     this.enabled,

     this.endpointUrl,

     this.config,

     this.credentialSource,

     this.secretRef,

     this.secret,

     this.clearSecret,
  });

          // minimum: 1
  @JsonKey(
    
    name: r'version',
    required: true,
    includeIfNull: false,
  )


  final int version;



  @JsonKey(
    
    name: r'name',
    required: false,
    includeIfNull: false,
  )


  final String? name;



  @JsonKey(
    
    name: r'runs_on',
    required: false,
    includeIfNull: false,
  )


  final BrowserRunsOn? runsOn;



  @JsonKey(
    
    name: r'enabled',
    required: false,
    includeIfNull: false,
  )


  final bool? enabled;



  @JsonKey(
    
    name: r'endpoint_url',
    required: false,
    includeIfNull: false,
  )


  final String? endpointUrl;



  @JsonKey(
    
    name: r'config',
    required: false,
    includeIfNull: false,
  )


  final Map<String, Object?>? config;



  @JsonKey(
    
    name: r'credential_source',
    required: false,
    includeIfNull: false,
  )


  final BrowserCredentialSource? credentialSource;



  @JsonKey(
    
    name: r'secret_ref',
    required: false,
    includeIfNull: false,
  )


  final String? secretRef;



      /// Optional write-only BYOK provider secret replacing the KMS-encrypted ciphertext; never returned.
  @JsonKey(
    
    name: r'secret',
    required: false,
    includeIfNull: false,
  )


  final String? secret;



      /// When true, clears any stored KMS-encrypted BYOK secret on this backend.
  @JsonKey(
    
    name: r'clear_secret',
    required: false,
    includeIfNull: false,
  )


  final bool? clearSecret;





    @override
    bool operator ==(Object other) => identical(this, other) || other is UpdateBrowserBackendRequest &&
      other.version == version &&
      other.name == name &&
      other.runsOn == runsOn &&
      other.enabled == enabled &&
      other.endpointUrl == endpointUrl &&
      other.config == config &&
      other.credentialSource == credentialSource &&
      other.secretRef == secretRef &&
      other.secret == secret &&
      other.clearSecret == clearSecret;

    @override
    int get hashCode =>
        version.hashCode +
        name.hashCode +
        runsOn.hashCode +
        enabled.hashCode +
        endpointUrl.hashCode +
        config.hashCode +
        credentialSource.hashCode +
        secretRef.hashCode +
        secret.hashCode +
        clearSecret.hashCode;

  factory UpdateBrowserBackendRequest.fromJson(Map<String, dynamic> json) => _$UpdateBrowserBackendRequestFromJson(json);

  Map<String, dynamic> toJson() => _$UpdateBrowserBackendRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

